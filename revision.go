package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

type revisionPlan struct {
	Before, After, Task, Restore Item
	From, To                     Job
	Action                       string
}

func (s *Center) drain(ctx context.Context, id string) error {
	deadline := time.NewTimer(120 * time.Second)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		n := s.active[id]
		s.mu.Unlock()
		if n == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return problem("仍有在途请求，未执行停机")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func (s *Center) suspendBindings(id string) {
	for _, k := range s.match("keys", "status='active' and json_extract(data,'$.Target')=?", id) {
		a, b, e := s.get(k.ID)
		if e == nil {
			a.Status = "disabled"
			s.save(a, b)
		}
	}
	for _, g := range s.match("groups", "exists(select 1 from json_each(items.data,'$.Members') where value=?)", id) {
		g.Members = slices.DeleteFunc(g.Members, func(m string) bool { return m == id })
		if len(g.Members) == 0 {
			g.Status = "disabled"
		}
		s.save(g, Secrets{})
	}
}
func (s *Center) attachRegistry(j *Job) error {
	if j.Template.Registry == "" {
		if !j.Template.Builtin && !s.lab {
			return problem("模板未关联批准仓库")
		}
		return nil
	}
	r, b, e := s.get(j.Template.Registry)
	if e != nil || r.Kind != "registries" || r.Status != "active" || !strings.HasPrefix(j.Template.Image, r.Host+"/") {
		return problem("仓库未批准")
	}
	j.Registry = r.Host
	j.Username = b.User
	j.RegistrySecret = b.RegistryPass
	return nil
}
func (s *Center) sealedState(id string, v any) error {
	cipher := s.box.Seal(nil, nil, []byte(pack(v)), []byte(id))
	_, e := s.db.Exec("insert or replace into history values(?,?,?)", id, now(), cipher)
	return e
}
func (s *Center) readState(id string, v any) error {
	var box []byte
	if e := s.db.QueryRow("select sealed from history where id=?", id).Scan(&box); e != nil {
		return e
	}
	data, e := s.box.Open(nil, nil, box, []byte(id))
	if e != nil {
		return e
	}
	return json.Unmarshal(data, v)
}
func (s *Center) jobFor(i Item, b Secrets) (j Job, e error) {
	j = Job{Instance: i, Credential: b, Op: "deploy"}
	t, _, e := s.get(i.Template)
	if e != nil || t.Kind != "templates" || t.Quarantine {
		return j, problem("模板不可用")
	}
	p, pb, e := s.get(i.Proxy)
	if e != nil || p.Status != "approved" || p.IP != i.IP {
		return j, problem("原代理已变更或未批准")
	}
	t.Digest = i.Digest
	if i.Tools {
		t.Tools = true
	}
	j.Template = t
	j.Proxy = asProxy(p, pb)
	return j, s.attachRegistry(&j)
}
func (s *Center) plan(i Item, b Secrets, c Change) (r revisionPlan, e error) {
	r.Before = i
	r.After = i
	if i.Ticket != "" || i.Stage == "待核对" {
		return r, problem("实例尚有未决变更")
	}
	r.Action = c.Action
	old, err := s.jobFor(i, b)
	if err != nil {
		return r, err
	}
	r.From = old
	a := &r.After
	v := c.Item
	if !slices.Contains([]string{"running", "paused", "stopped", "ready", "isolated"}, i.Status) || i.Runtime == "" && !s.lab {
		return r, problem("请先部署实例并确认运行状态")
	}
	if c.Action == "rollback" {
		snap, _, err := s.get(v.Previous)
		if err != nil || snap.Kind != "snapshots" || snap.Target != i.ID || snap.Status != "ok" {
			return r, problem("快照不可用或不属于本实例")
		}
		var from Item
		if s.readState(snap.ID, &from) != nil || from.ID != i.ID {
			return r, problem("快照核对失败")
		}
		if i.Auth != from.Auth || i.Identity != from.Identity {
			return r, problem("账号身份已变化，禁止还原")
		}
		r.Restore = snap
		*a = from
		// Snapshot metadata must never roll back a key rotation or expand model access.
		a.Mask = i.Mask
		a.Identity = i.Identity
		a.Checks = i.Checks
		a.RestoreUntil = 0
		a.Auth = i.Auth
		a.Name = i.Name
	}
	if c.Action == "migrate" {
		a.Node = v.Node
		if a.Node == i.Node {
			return r, problem("请指定另一台主机")
		}
	}
	if c.Action == "reproxy" || c.Action == "migrate" && v.Proxy != "" {
		p, _, e := s.get(v.Proxy)
		if e != nil || p.Kind != "proxies" || p.Status != "approved" {
			return r, problem("出口无效")
		}
		a.Proxy = p.ID
		a.IP = p.IP
	}
	if c.Action == "upgrade" {
		nt, _, e := s.get(v.Template)
		if e != nil || nt.Kind != "templates" || nt.Status != "published" || nt.Mode != i.Mode || nt.Builtin != old.Template.Builtin || nt.ID == i.Template {
			return r, problem("请选择兼容的另一发布版本")
		}
		if !nt.Builtin && strings.Split(nt.Image, ":")[0] != strings.Split(old.Template.Image, ":")[0] {
			return r, problem("镜像仓库不同，不允许传递账号数据")
		}
		if (nt.Mount == "") != (old.Template.Mount == "") {
			return r, problem("新旧版本持久目录不匹配")
		}
		a.Template = nt.ID
		a.Digest = nt.Digest
		a.Image = nt.Image
		a.Version = nt.Version
		a.Protocols = nt.Protocols
		for _, p := range nt.Params {
			if p.Required && a.Values[p.Name] == "" && b.Vars[p.Name] == "" {
				return r, problem("缺少新模板参数 %s", p.Name)
			}
		}
	}
	if c.Action == "resize" {
		if v.CPU < 1 || v.Memory < 64 || v.Limit < 1 || v.Limit > 100 {
			return r, problem("资源参数不正确")
		}
		a.CPU = v.CPU
		a.Memory = v.Memory
		a.Limit = v.Limit
	}
	n, _, e := s.get(a.Node)
	if e != nil || !s.live(n) || n.Status != "online" && a.Node != i.Node {
		return r, problem("目标节点不可用")
	}
	cpu, mem, _ := s.capacity(a.Node)
	if a.Node == i.Node {
		cpu -= i.CPU
		mem -= i.Memory
	}
	if cpu+a.CPU > n.CPU-int(n.ReserveCPU) || mem+a.Memory > n.Memory-int(n.ReserveMB) {
		return r, problem("目标资源不足")
	}
	a.Label = n.Name
	a.Region = n.Region
	a.Generation = i.Generation + 1
	a.Runtime = random(14)
	a.Proof = nil
	a.Verified = false
	a.Status = "running"
	a.Stage = ""
	a.Note = ""
	if a.Template != i.Template || a.Node != i.Node {
		t, _, _ := s.get(a.Template)
		if len(t.Digests) > 0 && t.Digests[n.Arch] == "" {
			return r, problem("目标架构未验证")
		}
		if t.Digests[n.Arch] != "" {
			a.Digest = t.Digests[n.Arch]
		}
	}
	if c.Action == "rekey" {
		b, e = s.renewKey(a, b, c)
		if e != nil {
			return r, e
		}
	}
	r.To, e = s.jobFor(*a, b)
	if e != nil {
		return r, e
	}
	if !imageCompatible(r.To.Template, n) || a.Disk > 0 && n.Disk > 0 && a.Disk > s.budget(n) {
		return r, problem("目标架构未支持")
	}
	if a.Proxy != i.Proxy && s.reserved(a.Proxy) {
		return r, problem("目标代理有未完成的变更")
	}
	if a.Proxy != i.Proxy && len(s.match("instances", "status<>'archived' and json_extract(data,'$.Proxy')=?", a.Proxy)) > 0 {
		return r, problem("目标出口已占用")
	}
	if a.Proxy != i.Proxy && len(s.match("tasks", "status='working' and json_extract(data,'$.Proxy')=?", a.Proxy)) > 0 {
		return r, problem("目标出口正在使用")
	}
	return r, nil
}
func (s *Center) handleRevision(w http.ResponseWriter, i Item, b Secrets, c Change) bool {
	names := map[string]string{"rekey": "更换同账号密钥", "upgrade": "升级", "rollback": "回退", "migrate": "计划迁移", "rebuild": "重建", "reproxy": "更换出口", "resize": "调整资源", "snapshot": "实例备份"}
	title, ok := names[c.Action]
	if !ok {
		return false
	}
	if !c.Confirm || i.Kind != "instances" {
		fail(w, 409, "须确认停机、备份及验证范围")
		return true
	}
	if len(s.match("tasks", "status='uncertain' and json_extract(data,'$.Target')=?", i.ID)) > 0 {
		fail(w, 409, "须先核对未决变更")
		return true
	}
	plan, e := s.plan(i, b, c)
	if e != nil {
		fail(w, 409, e.Error())
		return true
	}
	if _, e = s.backup(); e != nil {
		fail(w, 500, "无法完成变更前备份")
		return true
	}
	task := newItem("tasks", title+" · "+i.Name, "working")
	task.Target = i.ID
	task.Proxy = plan.After.Proxy
	task.Node = plan.After.Node
	task.Label = plan.After.Label
	task.Started = now()
	task.Stage = "预检"
	task.Runtime = plan.After.Runtime
	plan.Task = task
	cpu, mem := plan.After.CPU, plan.After.Memory
	if i.Node == plan.After.Node {
		cpu = max(cpu-i.CPU, 0)
		mem = max(mem-i.Memory, 0)
	}
	if _, e = s.db.Exec("insert into leases values(?,?,?,?,?,?,?)", i.ID, task.Node, task.Proxy, cpu, mem, plan.After.Disk, task.ID); e != nil {
		fail(w, 409, "该实例仍有未完成的变更")
		return true
	}
	i.Status = "working"
	i.Stage = task.Name
	i.Ticket = task.ID
	if s.sealedState(task.ID, plan) != nil || s.save(task, Secrets{}) != nil || s.save(i, b) != nil {
		fail(w, 500, "无法写入变更任务")
		return true
	}
	if c.RequestID != "" {
		s.db.Exec("insert into ops values(?,?)", c.RequestID, task.ID)
	}
	if c.Force {
		s.cancelKey(i.ID)
	}
	go s.executePlan(plan)
	respond(w, 202, map[string]any{"item": task})
	return true
}
