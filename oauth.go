package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type oauthReply struct {
	URL, State, Status, Identity, Name string
}
type authEntry struct {
	Provider, Name, Email, Account, ID, Status string
	Disabled, Unavailable                      bool
	IDToken                                    struct {
		Account string `json:"chatgpt_account_id"`
	} `json:"id_token"`
}

func (s *Center) oauthAllowed(provider string) bool {
	return provider == "codex" && (s.lab || os.Getenv("SLOTDOCK_OAUTH_CODEX") == "approved")
}
func (rt *engine) manage(ctx context.Context, j Job, side, method, path string, body any, dst any) error {
	if !j.Template.Builtin || j.Instance.Auth != "oauth" || j.Instance.Provider != "codex" || !owned(ctx, side, j.Instance.ID) || j.Credential.Admin == "" {
		return problem("未启用实例授权")
	}
	var input io.Reader
	if body != nil {
		input = strings.NewReader(pack(body))
	}
	req, e := http.NewRequest(method, "http://instance/v8/management/"+path, input)
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+j.Credential.Admin)
	var buf bytes.Buffer
	if e = req.Write(&buf); e != nil {
		return e
	}
	raw, e := docker(ctx, &buf, nil, "exec", "-i", side, "/relay", "call")
	if e != nil {
		return problem("无法访问实例内部管理通道")
	}
	r, e := http.ReadResponse(bufio.NewReader(strings.NewReader(raw)), req)
	if e != nil {
		return problem("无效管理响应")
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return problem("实例拒绝授权操作 (%d)", r.StatusCode)
	}
	if dst != nil && json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst) != nil {
		return problem("无法读取授权响应")
	}
	return nil
}
func uniqueAuth(files []authEntry, provider string) (oauthReply, error) {
	if len(files) != 1 {
		return oauthReply{}, problem("账号数不是 1，已阻止调用")
	}
	v := files[0]
	if v.Provider != provider || v.Disabled || v.Unavailable || v.Status == "error" {
		return oauthReply{}, problem("服务商不匹配或授权不可用")
	}
	raw := v.IDToken.Account
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(v.Email))
	}
	if raw == "" {
		raw = v.Account
	}
	if raw == "" || v.Name == "" {
		return oauthReply{}, problem("未取得稳定账号标识，需人工核验")
	}
	return oauthReply{Identity: hash(provider + ":" + raw), Name: v.Name, Status: "ok"}, nil
}
func (rt *engine) oauth(ctx context.Context, j Job, side string) (Result, error) {
	var reply oauthReply
	var err error
	var files struct{ Files []authEntry }
	state := j.Credential.State
	get := func() error { return rt.manage(ctx, j, side, "GET", "credentials", nil, &files) }
	switch j.Method {
	case "begin":
		if err = get(); err == nil {
			body := map[string]any{"provider": j.Instance.Provider, "is_webui": false}
			if len(files.Files) != 0 {
				if len(files.Files) != 1 || j.Credential.Account == "" {
					return Result{}, problem("已有身份，须先核对账号")
				}
				entry := files.Files[0]
				entry.Unavailable = false
				entry.Status = ""
				entry.Disabled = false
				known, errCheck := uniqueAuth([]authEntry{entry}, j.Instance.Provider)
				if errCheck != nil || known.Identity != j.Credential.Account {
					return Result{}, problem("无法确认原身份")
				}
				body["name"] = entry.Name
			}
			err = rt.manage(ctx, j, side, "POST", "oauth/auth-url", body, &reply)
		}
	case "finish":
		err = rt.manage(ctx, j, side, "POST", "oauth/callback", map[string]any{"provider": j.Instance.Provider, "state": state, "code": j.Query}, nil)
		if err == nil {
			reply.Status = "wait"
		}
	case "cancel":
		err = rt.manage(ctx, j, side, "DELETE", "oauth/session?state="+url.QueryEscape(state), nil, nil)
		reply.Status = "cancelled"
	case "status":
		err = rt.manage(ctx, j, side, "GET", "oauth/status?state="+url.QueryEscape(state), nil, &reply)
		if err == nil && reply.Status == "ok" {
			err = get()
			if err == nil {
				reply, err = uniqueAuth(files.Files, j.Instance.Provider)
			}
		}
	case "identity", "refresh":
		err = get()
		if err == nil {
			reply, err = uniqueAuth(files.Files, j.Instance.Provider)
		}
		if err == nil && j.Method == "refresh" {
			if reply.Identity != j.Credential.Account {
				return Result{}, problem("身份已改变")
			}
			err = rt.manage(ctx, j, side, "POST", "credentials/refresh", map[string]any{"name": reply.Name}, nil)
			if err == nil {
				err = get()
				if err == nil {
					reply, err = uniqueAuth(files.Files, j.Instance.Provider)
				}
			}
		}
	default:
		return Result{}, problem("不支持的授权步骤")
	}
	if err != nil {
		return Result{}, err
	}
	reply.Name = ""
	return Result{Data: []byte(pack(reply))}, nil
}
func (s *Center) authRPC(ctx context.Context, i Item, b Secrets, op, code string) (oauthReply, error) {
	if !s.oauthAllowed(i.Provider) {
		return oauthReply{}, problem("未启用该渠道的授权")
	}
	if s.lab {
		switch op {
		case "begin":
			return oauthReply{State: random(24), Status: "wait"}, nil
		case "finish":
			return oauthReply{Status: "wait"}, nil
		case "cancel":
			return oauthReply{Status: "cancelled"}, nil
		default:
			if op == "status" && b.Device != "submitted" {
				return oauthReply{Status: "wait"}, nil
			}
			return oauthReply{Identity: hash(i.ID + "demo"), Status: "ok"}, nil
		}
	}
	tpl, _, e := s.get(i.Template)
	if e != nil {
		return oauthReply{}, e
	}
	r, e := s.rpc(ctx, i.Node, Job{Op: "oauth", Instance: i, Template: tpl, Credential: Secrets{Admin: b.Admin, Account: b.Account, State: b.State}, Method: op, Query: code}, nil)
	if e != nil {
		return oauthReply{}, e
	}
	var reply oauthReply
	if json.Unmarshal(r.Data, &reply) != nil {
		return reply, problem("节点授权结果异常")
	}
	return reply, nil
}
func (s *Center) checkIdentity(ctx context.Context, i Item, b Secrets) error {
	if i.Auth != "oauth" {
		return nil
	}
	reply, e := s.authRPC(ctx, i, b, "identity", "")
	if e != nil {
		return e
	}
	if reply.Identity == "" || reply.Identity != b.Account {
		return problem("账号身份不一致，请复核")
	}
	return nil
}
func (s *Center) oauthHandler(w http.ResponseWriter, r *http.Request) {
	var c Change
	if decode(w, r, &c) != nil {
		fail(w, 400, "无效授权请求")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, b, e := s.get(c.Item.ID)
	if e != nil || i.Kind != "instances" || i.Auth != "oauth" || !s.oauthAllowed(i.Provider) || !slicesStatus(i.Status, "running", "paused", "isolated", "ready") || s.active[i.ID] > 0 || s.authbusy[i.ID] {
		fail(w, 409, "需要已部署且空闲的 OAuth 实例")
		return
	}
	if i.Ticket != "" || i.Stage == "迁移中" {
		fail(w, 409, "先核对未决任务")
		return
	}
	if now()-i.Checked > 90000 && c.Action != "cancel" {
		fail(w, 409, "出口证据过期，请先复测")
		return
	}
	owner := "local"
	if ck, err := r.Cookie("sd_session"); err == nil {
		owner = hash(ck.Value)
	}
	if c.Action == "begin" && b.Account != "" && !c.Confirm {
		fail(w, 409, "重新授权需要确认原账号")
		return
	}
	if c.Action != "begin" && c.Action != "refresh" && c.Action != "identity" {
		if b.Login != owner || b.State == "" || b.Nonce != c.Expected || i.RestoreUntil < now() && c.Action != "cancel" {
			fail(w, 409, "授权已过期或不属于本次登录")
			return
		}
	}
	var code string
	if c.Action == "finish" {
		redirect, err := url.Parse(c.Callback)
		if err != nil || !loop(redirect.Hostname()) || redirect.Scheme != "http" || redirect.User != nil || redirect.Fragment != "" || redirect.Path != "/auth/callback" || redirect.Port() != "1455" || redirect.Query().Get("state") != b.State || len(redirect.Query()["state"]) != 1 || len(redirect.Query()["code"]) != 1 || redirect.Query().Get("code") == "" || b.Device == "submitted" {
			fail(w, 409, "回调与实例不匹配或已提交")
			return
		}
		code = redirect.Query().Get("code")
	}
	if !slicesStatus(c.Action, "begin", "finish", "cancel", "status", "refresh", "identity") {
		fail(w, 400, "未知授权操作")
		return
	}
	s.authbusy[i.ID] = true
	defer delete(s.authbusy, i.ID)
	i.Status = "paused"
	i.Verified = false
	i.Proof = nil
	if s.save(i, b) != nil {
		fail(w, 500, "无法暂停实例")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	s.mu.Unlock()
	if c.Action == "begin" && b.State != "" {
		_, _ = s.authRPC(ctx, i, b, "cancel", "")
	}
	reply, e := s.authRPC(ctx, i, b, c.Action, code)
	s.mu.Lock()
	if e != nil || reply.Status == "error" {
		i.Status = "isolated"
		i.Note = "授权未完成或身份冲突"
		s.save(i, b)
		s.log("audit", "授权失败", "error", i.Note, i)
		fail(w, 409, i.Note)
		return
	}
	result := map[string]any{"status": reply.Status}
	switch {
	case c.Action == "begin":
		link, err := url.Parse(reply.URL)
		if reply.State == "" || !s.lab && (err != nil || link.Scheme != "https" || link.Hostname() != "auth.openai.com" || link.Query().Get("state") != reply.State) {
			fail(w, 409, "未通过授权链接校验")
			return
		}
		b.State = reply.State
		b.Login = owner
		b.Device = ""
		b.Nonce = random(22)
		i.RestoreUntil = now() + 300000
		result["url"] = reply.URL
		result["nonce"] = b.Nonce
		result["expires"] = i.RestoreUntil
		if s.lab {
			result["sample"] = "http://localhost:1455/auth/callback?code=demo&state=" + reply.State
		}
	case c.Action == "finish":
		b.Device = "submitted"
	case c.Action == "cancel":
		b.State = ""
		b.Login = ""
		b.Nonce = ""
		i.RestoreUntil = 0
		i.Status = "running"
	case reply.Identity != "":
		if b.Account != "" && b.Account != reply.Identity {
			i.Status = "isolated"
			i.Note = "身份不一致，已停用"
			s.save(i, b)
			s.log("audit", "身份冲突", "error", i.Name, i)
			fail(w, 409, "身份不一致，需要人工复核")
			return
		}
		b.Account = reply.Identity
		i.Permanent = false
		b.Hash = hash("identity:" + b.Account)
		i.Identity = mask(reply.Identity)
		i.Mask = i.Identity
		b.State = ""
		b.Nonce = ""
		b.Login = ""
		i.RestoreUntil = 0
		i.Note = "已核验身份，等待推理验证"
		i.Status = "running"
	}
	if e = s.save(i, b); e != nil {
		curr, prior, _ := s.get(i.ID)
		curr.Status = "isolated"
		curr.Note = "身份占用冲突，等待处理"
		s.save(curr, prior)
		fail(w, 409, "身份已被其他实例占用或无法保存")
		return
	}
	if c.Action != "status" || reply.Identity != "" {
		s.log("audit", "账号授权 "+c.Action, "ok", i.Name, i)
	}
	respond(w, 200, result)
}
func slicesStatus(s string, choices ...string) bool {
	for _, v := range choices {
		if s == v {
			return true
		}
	}
	return false
}
