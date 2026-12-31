package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (s *Center) monitor(ctx context.Context) {
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.mu.Lock()
			for token, expiry := range s.sessions {
				if time.Now().After(expiry) {
					delete(s.sessions, token)
				}
			}
			targets := s.match("instances", "status in ('running','ready','isolated','paused')")
			s.mu.Unlock()
			for _, i := range targets {
				go s.probeOne(ctx, i)
			}
		}
	}
}
func (s *Center) probeOne(ctx context.Context, i Item) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	t, _, e := s.get(i.Template)
	if e != nil {
		return
	}
	if t.Quarantine || i.Ticket != "" {
		return
	}
	out, err := s.rpc(ctx, i.Node, Job{Op: "check", Template: t, Instance: i}, nil)
	if err != nil && i.Auto && i.Desired == "running" && !i.Permanent && (i.Status != "isolated" || i.Reason == "resume") {
		state, er := s.rpc(ctx, i.Node, Job{Op: "state", Instance: i}, nil)
		if er == nil && state.Report == "exited/exited" {
			s.mu.Lock()
			curr, _, _ := s.get(i.ID)
			allowed := curr.Updated == i.Updated && curr.Desired == "running" && curr.Generation == i.Generation
			s.mu.Unlock()
			if allowed {
				out, err = s.rpc(ctx, i.Node, Job{Op: "restart", Template: t, Instance: i}, nil)
			}
		}
	}
	identityFailed := false
	if err == nil && i.Auth == "oauth" && i.Identity != "" {
		_, sec, _ := s.get(i.ID)
		err = s.checkIdentity(ctx, i, sec)
		identityFailed = err != nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	after, b, e := s.get(i.ID)
	if e != nil || after.Updated != i.Updated {
		return
	}
	if err != nil || out.IP != i.IP {
		after.Status = "isolated"
		after.Note = "节点、容器或出口异常，请复测"
		after.Attempts = 0
		if identityFailed || out.IP != "" && out.IP != i.IP || err != nil && strings.Contains(err.Error(), "隔离") {
			after.Permanent = true
			after.Verified = false
		}
		if i.Status == "ready" && !after.Permanent {
			after.Reason = "resume"
		}
		if after.Permanent && !i.Permanent {
			after.Reason = "policy"
			after.Note = "身份、网络策略或出口变化，请人工核对"
			go s.isolateRuntime(i)
		}
		if i.Status != "isolated" {
			s.log("audit", "自动隔离", "error", i.Name, i)
			s.cancelKey(i.ID)
		}
	} else {
		after.Checked = now()
		if i.Status != "isolated" {
			s.db.Exec("update items set data=json_set(data,'$.Checked',?) where id=? and updated=?", after.Checked, i.ID, i.Updated)
			return
		}
		if after.Status == "isolated" {
			after.Note = "检查已恢复，需要手动确认"
			after.Attempts++
			if after.Attempts >= 2 && after.Reason == "resume" && !after.Permanent && after.Verified {
				after.Status = "ready"
				after.Reason = ""
				after.Note = ""
			}
		}
	}
	s.save(after, b)
}
func (s *Center) ready(i Item) bool {
	n, _, e := s.get(i.Node)
	tpl, _, te := s.get(i.Template)
	if i.Template != "" && (te != nil || tpl.Quarantine) {
		return false
	}
	return e == nil && s.live(n) && s.hasChannel(n) && i.Status == "ready" && i.Verified && now()-i.Checked < 90000 && i.Mode == "api" && i.Expires <= now()
}
func (s *Center) cancelKey(id string) {
	for _, cancel := range s.cancels[id] {
		cancel()
	}
}
func actionName(op string) string {
	names := map[string]string{"trial": "模板试运行", "deploy": "部署实例", "check": "复测", "stop": "停止", "restart": "启动", "proxy": "出口检测", "verify": "推理验证", "archive": "归档", "approve": "批准", "publish": "发布", "pause": "暂停", "enable": "启用", "disable": "停用", "retire": "退役", "rotate": "轮换", "revoke": "撤销", "create": "创建", "maintenance": "维护", "release": "解除隔离", "bind": "绑定账号"}
	if names[op] != "" {
		return names[op]
	}
	return fmt.Sprint(op)
}
