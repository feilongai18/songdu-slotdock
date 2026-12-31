package main

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

func trialData(t Item, c Change) error {
	if !t.Builtin && t.Mode == "api" && (!validateModels(c.Item.Models) || c.Secret.Upstream == "") {
		return problem("试运行需要测试模型和本次专用测试密钥")
	}
	for _, p := range t.Params {
		value := c.Item.Values[p.Name]
		if p.Type == "secret" {
			value = c.Secret.Vars[p.Name]
		}
		if value == "" {
			value = p.Default
		}
		if value == "" && p.Required {
			return problem("缺少参数 %s", p.Name)
		}
		if value != "" {
			switch p.Type {
			case "boolean":
				if !slicesStatus(value, "true", "false") {
					return problem("无效布尔参数")
				}
			case "enum":
				if !slices.Contains(p.Choices, value) {
					return problem("无效枚举")
				}
			case "number":
				if _, e := strconv.Atoi(value); e != nil {
					return problem("无效数字")
				}
			}
		}
	}
	return nil
}
func (rt *engine) trialCheck(ctx context.Context, j Job, out *Result) error {
	if j.Template.Builtin || j.Template.Mode == "run" {
		return nil
	}
	local := &Center{tests: func(c context.Context, node string, j Job, stream streamFunc) (Result, error) {
		return rt.execute(c, j, stream)
	}}
	j.Instance.Mode = "api"
	j.Instance.Protocols = j.Template.Protocols
	proof, e := local.verifyCapabilities(ctx, j)
	if e != nil {
		return e
	}
	for _, p := range j.Instance.Protocols {
		for _, m := range j.Instance.Models {
			k := proofKey(m, p, false)
			if proof[k] != "ok" || j.Template.Tools && p != protocols[3] && proof[k+" tools"] != "ok" {
				return problem("声明能力未通过测试，请修订后重试")
			}
		}
	}
	out.Data = []byte(pack(proof))
	out.Report += "；声明接口与出口活动核验通过"
	return nil
}
func imageCompatible(t Item, n Item) bool {
	if t.Arch != "multi" && n.Arch != t.Arch {
		return false
	}
	if len(n.Hosts) > 0 && !slices.Contains(n.Hosts, t.ID) {
		return false
	}
	return true
}
func (s *Center) auditIntent(c Change, i Item) error {
	if s.lab && i.ID == "" {
		return nil
	}
	key := i.ID
	if key == "" {
		key = c.Item.Kind
	}
	rec := newItem("audit", "申请 · "+actionName(c.Action), "ok")
	rec.Owner = "admin"
	rec.Target = key
	rec.Template = i.Template
	rec.Node = i.Node
	rec.Proxy = i.Proxy
	rec.Note = "原状态 " + i.Status + " · 归属版本 " + strconv.FormatInt(i.Generation, 10)
	rec.Started = now()
	return s.save(rec, Secrets{})
}
func (s *Center) canPublish() bool {
	// The server administrator can limit this installation to execution only.
	return s.lab || os.Getenv("SLOTDOCK_DISABLE_PUBLISH") != "1"
}
func (s *Center) releaseSafe(i Item) bool {
	if i.Kind != "templates" || i.Status == "archived" || i.Quarantine || i.Verified == false || i.Digest == "" {
		return false
	}
	if s.lab || i.Builtin {
		return true
	}
	r, _, e := s.get(i.Registry)
	return e == nil && r.Kind == "registries" && r.Status == "active" && strings.HasPrefix(i.Image, r.Host+"/")
}
func (s *Center) quiescent(n Item) bool {
	if s.active[n.ID] > 0 {
		return false
	}
	for _, i := range s.match("instances", "status!='archived' and json_extract(data,'$.Node')=?", n.ID) {
		if s.active[i.ID] > 0 || i.Status == "working" {
			return false
		}
	}
	return true
}
func (s *Center) checkTrialKeys(c Change) error {
	if c.Secret.Upstream == "" {
		return nil
	}
	var n int
	if s.db.QueryRow("select count(*) from items where lookup=?", hash("account:"+c.Secret.Upstream)).Scan(&n) != nil || n != 0 {
		return problem("请使用未绑定正式实例的试运行密钥")
	}
	return nil
}
func withTimeout(ctx context.Context, ttl int64) (context.Context, context.CancelFunc) {
	if ttl < 1 || ttl > 600 {
		ttl = 60
	}
	return context.WithTimeout(ctx, time.Duration(ttl)*time.Second)
}
