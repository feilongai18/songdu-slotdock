package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

func (s *Center) schedule(i Item, b Secrets, c Change) (Item, error) {
	op := c.Action
	j := Job{Op: op, Instance: i, Credential: b}
	node := i.Node
	bad := func(msg string) (Item, error) { return Item{}, problem("%s", msg) }
	switch i.Kind {
	case "proxies":
		if len(s.match("tasks", "status='working' and json_extract(data,'$.Proxy')=?", i.ID)) > 0 {
			return bad("出口正在试运行")
		}
		if op != "proxy" || len(s.match("instances", "status!='archived' and json_extract(data,'$.Proxy')=?", i.ID)) > 0 {
			return bad("已绑定的出口请在实例页复测")
		}
		node = c.Item.Node
		j.Proxy = asProxy(i, b)
	case "templates":
		if op != "trial" || i.Status == "disabled" || i.Status == "archived" {
			return bad("请选择未验证模板")
		}
		p, pb, e := s.get(c.Item.Proxy)
		if e != nil || p.Kind != "proxies" || p.Status != "approved" || len(s.match("instances", "status!='archived' and json_extract(data,'$.Proxy')=?", p.ID)) > 0 {
			return bad("试运行需选择未占用且已核对的出口")
		}
		if len(s.match("tasks", "status='working' and json_extract(data,'$.Proxy')=?", p.ID)) > 0 {
			return bad("出口已被预留")
		}
		if !s.lab {
			if e := trialData(i, c); e != nil {
				return bad(e.Error())
			}
			if e := s.checkTrialKeys(c); e != nil {
				return bad(e.Error())
			}
		}
		j.Template = i
		node = p.Node
		if c.Item.Node != "" && c.Item.Node != p.Node {
			return bad("请先在目标节点核验代理")
		}
		n, _, _ := s.get(node)
		if i.Arch != "multi" && n.Arch != i.Arch {
			return bad("架构不匹配")
		}
		if i.Digests[n.Arch] != "" {
			return bad("本架构已验证，请创建新版本")
		}
		j.Template.Digest = ""
		j.Proxy = asProxy(p, pb)
		j.Instance = Item{ID: random(12), IP: p.IP, Proxy: p.ID, Node: node, CPU: 1, Memory: 256, Models: c.Item.Models, Provider: c.Item.Provider, Values: c.Item.Values}
		j.Credential = Secrets{Local: random(24), Upstream: c.Secret.Upstream, Vars: c.Secret.Vars}
		if i.Builtin {
			j.Instance.Provider = "openai-compatibility"
			j.Instance.Models = []string{"probe"}
			j.Credential.Upstream = random(24)
		}
	case "instances":
		if i.Ticket != "" {
			return bad("必须先核对未决任务")
		}
		if i.Status == "archived" || !slices.Contains([]string{"deploy", "stop", "restart", "check", "verify", "archive"}, op) {
			return bad("实例操作无效")
		}
		if s.active[i.ID] > 0 && op != "stop" && op != "archive" {
			return bad("仍有调用在执行，请暂停后等待排空")
		}
		j.Template, _, _ = s.get(i.Template)
		if op == "verify" && (c.Item.Tools || i.Tools) {
			i.Tools = true
			j.Template.Tools = true
		}
		if j.Template.Quarantine && !slicesStatus(op, "archive", "stop") {
			return bad("模板已隔离")
		}
		if op == "deploy" && (i.Status != "created" && i.Status != "error" || j.Template.Status != "published" || i.Mode == "api" && i.Auth != "oauth" && b.Upstream == "" && !s.lab) {
			return bad("请先绑定上游账号并确认模板状态")
		}
		if op == "verify" && i.Auth == "oauth" && b.Account == "" {
			return bad("需先完成授权")
		}
		if op == "verify" && (i.Mode != "api" || i.Status != "running" && i.Status != "paused") {
			return bad("请先启动实例")
		}
		if op == "restart" && i.Status != "stopped" && i.Status != "error" {
			return bad("请先停止实例")
		}
		if op == "check" && (i.Status == "created" || i.Status == "stopped") {
			return bad("须先启动容器")
		}
		p, pb, e := s.get(i.Proxy)
		if e != nil || p.Status != "approved" {
			return bad("代理未批准")
		}
		j.Proxy = asProxy(p, pb)
	default:
		return bad("不支持此操作")
	}
	n, _, _ := s.get(node)
	if !s.live(n) && !(n.Status == "maintenance" && (op == "stop" || op == "archive" || op == "check")) {
		return bad("节点离线或未批准")
	}
	if op == "trial" || op == "deploy" {
		if !imageCompatible(j.Template, n) {
			return bad("节点不允许此模板或架构不匹配")
		}
		if op == "deploy" {
			j.Template.Digest = i.Digest
		}
		if err := s.attachRegistry(&j); err != nil {
			return bad(err.Error())
		}
	}
	if op == "trial" && n.Status != "online" {
		return bad("节点已暂停新增")
	}
	if op == "deploy" && n.Status != "online" {
		return bad("节点已暂停新增")
	}
	task := newItem("tasks", actionName(op)+" · "+i.Name, "working")
	task.Target = i.ID
	task.Generation = i.Generation
	task.Runtime = i.Runtime
	task.Reason = op
	task.Started = now()
	task.Stage = "已排队"
	task.Node = node
	task.Proxy = j.Instance.Proxy
	task.Label = n.Name
	j.TaskID = task.ID
	if c.Force && (op == "stop" || op == "archive") {
		s.cancelKey(i.ID)
	}
	prev := i.Status
	i.Status = "working"
	i.Note = task.Name
	if s.save(i, b) != nil || s.save(task, Secrets{}) != nil {
		return bad("无法创建任务")
	}
	go s.perform(task, i, b, j, prev)
	return task, nil
}
func (s *Center) perform(task, i Item, b Secrets, j Job, prev string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	start := now()
	var r Result
	var err error
	if j.Op == "verify" {
		i.Proof, err = s.verifyCapabilities(ctx, j)
	} else {
		if j.Op == "stop" || j.Op == "archive" {
			err = s.drain(ctx, i.ID)
		}
		if err == nil {
			r, err = s.rpc(ctx, task.Node, j, nil)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	task.Status = "ok"
	task.Stage = "已完成"
	task.Latency = int(now() - start)
	i.Note = ""
	if err == nil && i.Kind == "instances" && r.IP != "" && r.IP != i.IP {
		err = problem("出口地址变化，暂停调用")
	}
	if err != nil {
		task.Status = "error"
		task.Note = err.Error()
		i.Status = "error"
		if (j.Op == "stop" || j.Op == "archive") && strings.Contains(err.Error(), "在途") {
			i.Status = prev
		}
		task.Stage = "未完成"
		i.Note = task.Note
		if j.Op == "verify" {
			i.Status = "running"
			i.Verified = false
		}
		if j.Op == "check" {
			i.Status = "isolated"
			s.cancelKey(i.ID)
		}
	} else {
		switch j.Op {
		case "proxy":
			i.Status = "tested"
			i.Node = task.Node
			i.IP = r.IP
			i.Latency = task.Latency
			i.Checked = now()
		case "trial":
			i.Status = "tested"
			i.Digest = r.Digest
			n, _, _ := s.get(task.Node)
			if i.Digests == nil {
				i.Digests = map[string]string{}
			}
			i.Digests[n.Arch] = r.Digest
			i.Note = r.Report
			i.Models = j.Instance.Models
			i.Node = task.Node
			if len(r.Data) > 0 {
				decodeHistory(r.Data, &i.Proof)
			}
			i.Verified = true
			i.Checked = now()
		case "stop":
			i.Desired = "stopped"
			i.Status = "stopped"
		case "archive":
			s.suspendBindings(i.ID)
			i.Desired = "stopped"
			i.Status = "archived"
			i.Verified = false
			b.Hash = ""
		case "deploy", "restart":
			i.Desired = "running"
			if i.Runtime == "" {
				i.Runtime = i.ID
			}
			i.Status = "running"
			i.Checked = now()
		case "check":
			i.Status = "running"
			i.Checked = now()
			if prev == "ready" {
				i.Status = prev
			}
		case "verify":
			i.Status = "running"
			i.Permanent = false
			i.Reason = ""
			i.Verified = true
			i.Checked = now()
		}
	}
	if s.save(i, b) != nil {
		task.Status = "error"
		task.Note = "状态保存失败"
	}
	if err != nil && strings.Contains(err.Error(), "未返回结果") && i.Kind == "instances" {
		task.Status = "uncertain"
		task.Stage = "待核对"
	}
	s.save(task, Secrets{})
	s.log("audit", task.Name, task.Status, task.Note, i)
}
