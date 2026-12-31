package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestA01ReservationAndHistory(t *testing.T) {
	s := testCenter(t, true)
	exit := s.match("proxies", "status='approved' and not exists(select 1 from items x where x.kind='instances' and json_extract(x.data,'$.Proxy')=items.id) limit 1")[0]
	c := Change{RequestID: random(18), Action: "create", Item: Item{Kind: "instances", Name: "new", Node: "auto", Memory: 512, CPU: 1, Limit: 2, Models: []string{"demo"}, Template: "cliproxy", Provider: "codex", Proxy: exit.ID}}
	a, _ := changeForTest(t, s, c)
	b, _ := changeForTest(t, s, c)
	if a.ID != b.ID || len(s.match("instances", "name='new'")) != 1 {
		t.Fatal("duplicated instance")
	}
	w := request(s, "/console/related/"+exit.ID+"?pageSize=5", "GET", "", "", "")
	if !strings.Contains(w.Body.String(), a.ID) {
		t.Fatal("missing link")
	}
	c = Change{Action: "bind", Item: a, Secret: Secrets{Upstream: random(24)}}
	a, _ = changeForTest(t, s, c)
	if request(s, "/console/list/instances", "GET", "", "", "").Code != 200 {
		t.Fatal("listing")
	}
	if request(s, "/console/change", "POST", pack(Change{Action: "bind", Item: a, Secret: Secrets{Upstream: random(24)}}), "", "").Code != 409 {
		t.Fatal("second identity")
	}
}
func TestA03A10A11(t *testing.T) {
	s := testCenter(t, true)
	i, b, _ := s.get("lab-instance-5")
	i.Verified = false
	i.Status = "running"
	i.Desired = "running"
	i.Auto = true
	s.save(i, b)
	i, b, _ = s.get(i.ID)
	if postOp(s, "enable", i).Code != 409 {
		t.Fatal("enabled without verification")
	}
	count := 0
	s.tests = func(c context.Context, node string, j Job, f streamFunc) (Result, error) {
		switch j.Op {
		case "check":
			return Result{}, fmt.Errorf("not running")
		case "state":
			return Result{Report: "exited/exited"}, nil
		case "restart":
			count++
			return Result{IP: i.IP}, nil
		}
		return labCall(c, j, f)
	}
	s.probeOne(t.Context(), i)
	if count != 1 {
		t.Fatal("no restart")
	}
	i, b, _ = s.get(i.ID)
	i.Status = "stopped"
	i.Desired = "stopped"
	s.save(i, b)
	i, _, _ = s.get(i.ID)
	s.probeOne(t.Context(), i)
	if count != 1 {
		t.Fatal("manual stop ignored")
	}
	s.tests = nil
	i, b, _ = s.get(i.ID)
	i.Status = "stopped"
	s.save(i, b)
	next := waitTask(t, s, postOp(s, "rebuild", Item{ID: i.ID}), "ok")
	if next.ID != i.ID || next.Status != "stopped" || next.Runtime == i.Runtime || next.Proxy != i.Proxy {
		t.Fatal("rebuild")
	}
}
func TestB06AndB10TokensAndToolPairing(t *testing.T) {
	s := testCenter(t, true)
	_, key := testKey(t, s, "lab-instance-5", "claude-sonnet")
	s.tests = func(ctx context.Context, n string, j Job, f streamFunc) (Result, error) {
		if strings.Contains(string(j.Body), "private-demo-prompt") == false {
			return Result{}, fmt.Errorf("body lost")
		}
		out := Result{Code: 200, Content: "text/event-stream"}
		for _, msg := range []string{": heartbeat\n\n", `data: {"choices":[{"delta":{"tool_calls":[{"id":"call-pair","function":{"name":"echo"}}]}}]}` + "\n\n", `data: {"choices":[],"usage":{"prompt_tokens":13,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":8}}}` + "\n\n", "data: [DONE]\n\n"} {
			if err := f(out, []byte(msg)); err != nil {
				return out, err
			}
		}
		return out, nil
	}
	r := request(s, protocols[0], "POST", `{"model":"claude-sonnet","stream":true,"messages":[{"role":"user","content":"private-demo-prompt"}],"tools":[{"type":"function","function":{"name":"echo"}}]}`, key, "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "call-pair") || !strings.HasSuffix(r.Body.String(), "[DONE]\n\n") {
		t.Fatal("tool order lost")
	}
	rec, _, _ := s.get(r.Header().Get("X-Request-ID"))
	if !rec.Metered || rec.Input != 13 || rec.Output != 7 || rec.Cache != 8 || rec.Used != 20 || strings.Contains(pack(rec), "private-demo-prompt") {
		t.Fatal("token attribution")
	}
}
func TestB12TamperAndStale(t *testing.T) {
	s := testCenter(t, true)
	if postOp(s, "create", Item{Kind: "instances", Name: "tamper", Template: "cliproxy", Image: "unapproved:v1"}).Code != 400 {
		t.Fatal("overrode approved template")
	}
	v, _, _ := s.get("lab-instance-5")
	old := v
	v.Comment = "note"
	if postOp(s, "rename", v).Code != 200 || postOp(s, "pause", old).Code != 409 {
		t.Fatal("stale write")
	}
}
func TestLimitCooldownAndMask(t *testing.T) {
	s := testCenter(t, true)
	_, token := testKey(t, s, "lab-instance-5", "claude-sonnet")
	s.tests = func(context.Context, string, Job, streamFunc) (Result, error) {
		return Result{Code: 429, Retry: "53"}, nil
	}
	w := request(s, protocols[0], "POST", `{"model":"claude-sonnet"}`, token, "")
	if w.Code != 429 || w.Header().Get("Retry-After") != "53" || s.modelLimit("lab-instance-5", "claude-sonnet") < now()+51000 {
		t.Fatal("bad retry")
	}
}
func TestC04DigestAndRegistry(t *testing.T) {
	s := testCenter(t, true)
	secret := random(24)
	r, _ := changeForTest(t, s, Change{Action: "create", Item: Item{Kind: "registries", Name: "trusted", Host: "registry.example.org"}, Secret: Secrets{User: "robot", Pass: secret}})
	tmpl := Item{Kind: "templates", Name: "example", Image: "registry.example.org/demo:1", Registry: r.ID, Mode: "api", Arch: "multi", Port: 8200, Version: "1", Path: "/ready", Hosts: []string{"api.example.org"}, Protocols: protocols}
	if postOp(s, "create", tmpl).Code != 409 {
		t.Fatal("unapproved registry")
	}
	if postOp(s, "approveRegistry", r).Code != 200 {
		t.Fatal("approve")
	}
	tpl, _ := changeForTest(t, s, Change{Action: "create", Item: tmpl})
	p := Job{Template: tpl}
	if e := s.attachRegistry(&p); e != nil || p.RegistrySecret != secret {
		t.Fatal("private pull")
	}
	if strings.Contains(pack(p.Instance)+pack(p.Template)+pack(p.Credential), secret) {
		t.Fatal("leaked registry auth")
	}
	if strings.Contains(request(s, "/console/list/registries", "GET", "", "", "").Body.String(), secret) {
		t.Fatal("public auth leak")
	}
}
func TestD01D03D04(t *testing.T) {
	s := testCenter(t, true)
	n := newItem("nodes", "other", "online")
	n.CPU = 2
	n.Memory = 1024
	n.Disk = 2048
	n.Arch = "amd64"
	n.Seen = now()
	n.Label = "qa"
	s.save(n, Secrets{})
	proxy := newItem("proxies", "exit", "approved")
	proxy.Node = n.ID
	tpl := Item{ID: "demo", Arch: "arm64"}
	x := Item{Node: n.ID, CPU: 1, Memory: 1024, Disk: 4096}
	if _, err := s.place(x, tpl, proxy); err == nil {
		t.Fatal("arch")
	}
	tpl.Arch = n.Arch
	if _, err := s.place(x, tpl, proxy); err == nil {
		t.Fatal("disk")
	}
	x.Disk = 256
	if _, err := s.place(x, tpl, proxy); err != nil {
		t.Fatal(err)
	}
	s.db.Exec("insert into leases values(?,?,?,?,?,?,?)", "x", n.ID, "p", 1, 512, 128, "y")
	if _, err := s.place(x, tpl, proxy); err == nil {
		t.Fatal("oversold capacity")
	}
	expired := newItem("nodes", "old", "invited")
	expired.Expires = now() - 10
	token := random(32)
	s.save(expired, Secrets{Hash: hash(token)})
	if request(s, "/node/join", "POST", pack(map[string]any{"Token": random(33)}), token, "").Code != 403 {
		t.Fatal("expired invitation")
	}
}
func TestD06D10(t *testing.T) {
	s := testCenter(t, true)
	g, _ := changeForTest(t, s, Change{Action: "create", Item: Item{Kind: "groups", Name: "lab-pool", Members: []string{"lab-instance-1", "lab-instance-4"}}})
	other, b, _ := s.get("lab-instance-4")
	other.Node = "lab-node-0"
	s.save(other, b)
	_, fixed := testKey(t, s, "lab-instance-1", "gpt-codex")
	_, mixed := testKey(t, s, g.ID, "gpt-codex")
	node, nb, _ := s.get("lab-node-1")
	node.Status = "offline"
	s.save(node, nb)
	call := func(k string) int { return request(s, protocols[0], "POST", `{"model":"gpt-codex"}`, k, "").Code }
	if call(fixed) != 503 || call(mixed) != 200 {
		t.Fatal("offline node")
	}
	old := newItem("tasks", "old", "error")
	old.Target = other.ID
	old.Generation = 0
	old.Node = "lab-node-1"
	if s.recoverTask(t.Context(), old) == nil {
		t.Fatal("stale node allowed")
	}
}
func TestSecurityAndReleasePolicy(t *testing.T) {
	s := testCenter(t, false)
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	if otpCode(secret, 1) != "287082" {
		t.Fatal("OTP reference")
	}
	t.Setenv("SLOTDOCK_TOTP_SECRET", secret)
	code := otpCode(secret, time.Now().Unix()/30)
	if !s.otpOK(code) || s.otpOK(code) {
		t.Fatal("replay")
	}
	addr := netip.MustParseAddr("192.168.52.5")
	if outbound.ProxyAddress(addr, 8000) {
		t.Fatal("private open")
	}
	t.Setenv("SLOTDOCK_PRIVATE_PROXIES", "192.168.52.0/24:8000")
	if !outbound.ProxyAddress(addr, 8000) || outbound.ProxyAddress(addr, 8001) {
		t.Fatal("scope")
	}
	f := filepath.Join(t.TempDir(), "version-check")
	body := []byte("#!/bin/sh\necho slotdock-node-v1\n")
	if os.WriteFile(f, body, 0700) != nil {
		t.Fatal("write")
	}
	if compatible(t.Context(), f, fmt.Sprintf("%x", sha256.Sum256(body))) != nil || compatible(t.Context(), f, strings.Repeat("0", 64)) == nil {
		t.Fatal("upgrade verification")
	}
}
func TestPolicyArchive(t *testing.T) {
	s := testCenter(t, true)
	c := request(s, "/console/settings", "POST", `{"Confirm":true,"Policy":{"Audit":1,"Requests":1,"Enabled":true}}`, "", "")
	if c.Code != 200 {
		t.Fatal(c.Code)
	}
	s.db.Exec("update items set updated=1 where kind='calls'")
	read := request(s, "/console/list/calls?archived=1", "GET", "", "", "")
	var l struct{ Count int }
	json.Unmarshal(read.Body.Bytes(), &l)
	if l.Count != 120 {
		t.Fatal("archive visibility")
	}
}
