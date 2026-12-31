package main

import (
	"context"
	"encoding/json"
	"fmt"

	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func postOp(s *Center, action string, i Item) *httptest.ResponseRecorder {
	return request(s, "/console/change", "POST", pack(Change{Action: action, Confirm: true, Item: i}), "", "")
}
func waitTask(t *testing.T, s *Center, res *httptest.ResponseRecorder, want string) Item {
	t.Helper()
	if res.Code != 202 {
		t.Fatal(res.Code, res.Body.String())
	}
	var out struct{ Item Item }
	json.Unmarshal(res.Body.Bytes(), &out)
	for range 400 {
		time.Sleep(time.Millisecond * 15)
		i, _, _ := s.get(out.Item.ID)
		if i.Status != "working" {
			if i.Status != want {
				t.Fatalf("task %s got=%s want=%s note=%s", i.Name, i.Status, want, i.Note)
			}
			a, _, _ := s.get(i.Target)
			return a
		}
	}
	t.Fatal("task timeout")
	return Item{}
}
func TestA04OAuth(t *testing.T) {
	s := testCenter(t, true)
	a, b, _ := s.get("lab-instance-1")
	a.Auth = "oauth"
	a.Status = "running"
	s.save(a, b)
	post := func(c Change) *httptest.ResponseRecorder {
		return request(s, "/console/oauth", "POST", pack(c), "", "")
	}
	var resp struct{ Sample, Nonce string }
	w := post(Change{Action: "begin", Item: a})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Nonce == "" {
		t.Fatal(w.Code)
	}
	finish := Change{Action: "finish", Expected: resp.Nonce, Item: a, Callback: resp.Sample}
	wrong := finish
	wrong.Callback += "err"
	if post(wrong).Code != 409 || post(finish).Code != 200 || post(finish).Code != 409 {
		t.Fatal("callback ownership")
	}
	finish.Action = "status"
	if post(finish).Code != 200 {
		t.Fatal("status")
	}
	finish.Action = "refresh"
	if post(finish).Code != 200 {
		t.Fatal("refresh")
	}
	if _, err := uniqueAuth([]authEntry{{Name: "a"}, {Name: "b"}}, "codex"); err == nil {
		t.Fatal("two auths accepted")
	}
	a, _, _ = s.get(a.ID)
	if a.Identity == "" || a.Verified {
		t.Fatal("must verify")
	}
}
func TestB04B13(t *testing.T) {
	s := testCenter(t, true)
	k, a := testKey(t, s, "lab-instance-1", "gpt-codex")
	_, b := testKey(t, s, k.Target, "gpt-codex")
	base := map[string]any{"model": "gpt-codex"}
	first := request(s, protocols[1], "POST", pack(base), a, "x")
	var r struct{ ID string }
	json.Unmarshal(first.Body.Bytes(), &r)
	base["previous_response_id"] = r.ID
	if request(s, protocols[1], "POST", pack(base), b, "x").Code != 409 {
		t.Fatal("foreign response allowed")
	}
	if request(s, protocols[1], "POST", pack(base), a, "x").Code != 200 {
		t.Fatal("own response denied")
	}
	s.db.Exec("update bindings set expires=1")
	if request(s, protocols[1], "POST", pack(base), a, "x").Code != 409 {
		t.Fatal("expired session")
	}
}
func TestB05B07(t *testing.T) {
	s := testCenter(t, true)
	k, token := testKey(t, s, "lab-instance-1", "gpt-codex")
	_, b, _ := s.get(k.ID)
	k.Limit = 1
	s.save(k, b)
	ch := make(chan struct{})
	s.tests = func(ctx context.Context, n string, j Job, f streamFunc) (Result, error) {
		close(ch)
		<-ctx.Done()
		return Result{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	goDone := make(chan struct{})
	raw := `{"model":"gpt-codex"}`
	go func() {
		defer close(goDone)
		r := httptest.NewRequestWithContext(ctx, "POST", "http://localhost"+protocols[0], strings.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		s.routes().ServeHTTP(httptest.NewRecorder(), r)
	}()
	<-ch
	if request(s, protocols[0], "POST", raw, token, "").Code != 429 {
		t.Fatal("limit")
	}
	cancel()
	<-goDone
	sent := 0
	s.tests = func(ctx context.Context, n string, j Job, f streamFunc) (Result, error) {
		sent++
		r := Result{Code: 200, Content: "text/event-stream"}
		f(r, []byte("data: {\"choices\":[{}]}\n\n"))
		return r, nil
	}
	w := request(s, protocols[0], "POST", raw, token, "")
	if sent != 1 || !strings.Contains(w.Body.String(), "event: error") || strings.Contains(w.Body.String(), "DONE") {
		t.Fatal("partial stream treated as success")
	}
}
func TestB08B14(t *testing.T) {
	dir := t.TempDir()
	s, e := openCenter(filepath.Join(dir, "center"), true)
	if e != nil {
		t.Fatal(e)
	}
	s.seed()
	k, a := testKey(t, s, "lab-instance-5", "claude-sonnet")
	back, err := s.backup()
	if err != nil {
		t.Fatal(err)
	}
	k.GraceUntil = now() + 60000
	k, b := changeForTest(t, s, Change{Action: "rotate", Item: k})
	call := func(key string) int { return request(s, "/v1/models", "GET", "", key, "").Code }
	if call(a) != 200 || call(b) != 200 {
		t.Fatal("rotation grace")
	}
	changeForTest(t, s, Change{Action: "revoke", Item: k})
	if call(a) != 401 || call(b) != 401 {
		t.Fatal("old access not revoked")
	}
	dest := filepath.Join(dir, "restored")
	if restoreBackup(dir, back.ID, dest) != nil {
		t.Fatal("backup")
	}
	s.db.Close()
	s, e = openCenter(filepath.Join(dest, "center"), false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	if call(a) != 401 || call(b) != 401 {
		t.Fatal("revived old key")
	}
	if request(s, "/console/overview", "GET", "", a, "").Code != 401 {
		t.Fatal("management access")
	}
}
func TestB09C09Rollback(t *testing.T) {
	s := testCenter(t, true)
	i, _, _ := s.get("lab-instance-5")
	fixed, token := testKey(t, s, i.ID, "claude-sonnet")
	old, _, _ := s.get(i.Template)
	nt := old
	nt.ID = random(12)
	nt.Version = "8.1.43"
	nt.Name = "new"
	nt.Digest = "sha256:" + hash("new")
	s.save(nt, Secrets{})
	changed := waitTask(t, s, postOp(s, "upgrade", Item{ID: i.ID, Template: nt.ID}), "ok")
	if changed.Template != nt.ID || changed.Previous == "" || changed.ID != i.ID {
		t.Fatal("upgrade failed")
	}
	restored := waitTask(t, s, postOp(s, "rollback", Item{ID: i.ID, Previous: changed.Previous}), "ok")
	if restored.Template != old.ID || restored.Generation != 3 || restored.ID != fixed.Target {
		t.Fatal("rollback mismatch")
	}
	if request(s, protocols[0], "POST", `{"model":"claude-sonnet"}`, token, "").Code != 200 {
		t.Fatal("lost fixed key")
	}
}
func TestD09FailureFencing(t *testing.T) {
	for _, scenario := range []string{"uncertain-source", "failed-target", "uncertain-target"} {
		t.Run(scenario, func(t *testing.T) {
			s := testCenter(t, true)
			var mu sync.Mutex
			var sequence []string
			s.tests = func(ctx context.Context, node string, j Job, f streamFunc) (Result, error) {
				mu.Lock()
				defer mu.Unlock()
				sequence = append(sequence, node+"/"+j.Op)
				if j.Op == "deploy" || j.Op == "fence" && (scenario == "uncertain-source" || scenario == "uncertain-target" && node == "lab-node-0") {
					return Result{}, fmt.Errorf("test failure")
				}
				if j.Op == "proxy" {
					return Result{IP: j.Instance.IP}, nil
				}
				return labCall(ctx, j, f)
			}
			status := "uncertain"
			if scenario == "failed-target" {
				status = "error"
			}
			i := waitTask(t, s, postOp(s, "migrate", Item{ID: "lab-instance-1", Node: "lab-node-0"}), status)
			mu.Lock()
			defer mu.Unlock()
			order := strings.Join(sequence, ";")
			if i.Node != "lab-node-1" {
				t.Fatal("changed ownership on error")
			}
			if status == "uncertain" && (i.Status != "isolated" || strings.Contains(order, "restart")) {
				t.Fatal(order)
			}
			if status == "error" && (!strings.Contains(order, "lab-node-0/fence;lab-node-1/restart") || i.Status != "ready") {
				t.Fatal(order)
			}
		})
	}
}
func TestB10B11(t *testing.T) {
	s := testCenter(t, true)
	i, _, _ := s.get("lab-instance-1")
	_, token := testKey(t, s, i.ID, "gpt-codex")
	r := request(s, protocols[0], "POST", `{"model":"gpt-codex"}`, token, "")
	key := r.Header().Get("X-Request-ID")
	p := s.match("proxies", "not exists(select 1 from items a where a.kind='instances' and json_extract(a.data,'$.Proxy')=items.id) limit 1")[0]
	a := waitTask(t, s, postOp(s, "reproxy", Item{ID: i.ID, Proxy: p.ID}), "ok")
	record, _, _ := s.get(key)
	if record.IP != i.IP || record.IP == a.IP {
		t.Fatal("changed history")
	}
	waitTask(t, s, postOp(s, "archive", a), "ok")
	if postOp(s, "archive", a).Code != 200 || request(s, "/v1/models", "GET", "", token, "").Code != 401 {
		t.Fatal("archive not idempotent")
	}
	if postOp(s, "recover", Item{ID: i.ID}).Code != 200 {
		t.Fatal("recover")
	}
}
func TestC01C02C03C08(t *testing.T) {
	s := testCenter(t, true)
	for _, body := range []string{`{"Action":"create","Item":{"Kind":"templates","Privileged":true}}`, `{"Action":"create","Item":{"Kind":"instances","Mount":"/etc"}}`, `{"Action":"create","Item":{"Kind":"templates","Network":"host"}}`} {
		if request(s, "/console/change", "POST", body, "", "").Code < 400 {
			t.Fatal("accepted unsafe template")
		}
	}
	base := Item{Kind: "templates", Name: "sample", Image: "example/test:v1", Version: "1", Mode: "run", Arch: "multi"}
	base.Params = []Param{{Name: "KEY", Type: "secret", Default: "should-fail"}}
	if postOp(s, "create", base).Code < 400 {
		t.Fatal("secret")
	}
	base.Params = []Param{{Name: "ZONE", Type: "enum", Default: "other", Choices: []string{"a", "b"}}}
	if postOp(s, "create", base).Code < 400 {
		t.Fatal("invalid enum")
	}
	i, b, _ := s.get("lab-instance-5")
	i.Mode = "run"
	s.save(i, b)
	if postOp(s, "create", Item{Kind: "keys", Name: "bad-key", Target: i.ID, Limit: 1, Models: []string{"xxx"}, Protocols: protocols}).Code < 400 {
		t.Fatal("run-only service")
	}
}
func TestD07Receipt(t *testing.T) {
	rt := &engine{dir: t.TempDir()}
	j := Job{Op: "deploy", TaskID: random(14), Instance: Item{ID: random(12), Generation: 2}}
	file := filepath.Join(rt.dir, "task-"+j.TaskID+".json")
	if os.WriteFile(file, []byte(pack(receipt{Complete: true, Runtime: j.Instance.ID, Kind: j.Op, Generation: 2, Reply: Result{Report: "saved"}})), 0600) != nil {
		t.Fatal("receipt")
	}
	if out, e := rt.dispatch(context.Background(), j, nil); e != nil || out.Report != "saved" {
		t.Fatal("replayed deployment")
	}
	j.Instance.Generation = 1
	if _, e := rt.dispatch(context.Background(), j, nil); e == nil {
		t.Fatal("stale task accepted")
	}
}

func TestUncertainTransferReconciliation(t *testing.T) {
	s := testCenter(t, true)
	s.tests = func(ctx context.Context, node string, j Job, stream streamFunc) (Result, error) {
		if j.Op == "fence" {
			return Result{}, fmt.Errorf("missing ack")
		}
		return labCall(ctx, j, stream)
	}
	v := waitTask(t, s, postOp(s, "migrate", Item{ID: "lab-instance-1", Node: "lab-node-0"}), "uncertain")
	if v.Ticket == "" || v.Status != "isolated" {
		t.Fatal("lost uncertain state")
	}
	for _, a := range []string{"enable", "restart", "check", "bind", "archive", "migrate"} {
		if postOp(s, a, v).Code != 409 {
			t.Fatal("allowed operation while ownership is unknown", a)
		}
	}
	task, _, _ := s.get(v.Ticket)
	if e := s.reconcile(t.Context(), task); e == nil {
		t.Fatal("lost stop acknowledgement")
	}
	s.tests = nil
	if e := s.reconcile(t.Context(), task); e != nil {
		t.Fatal(e)
	}
	a, _, _ := s.get(v.ID)
	if a.Ticket != "" || a.Verified || a.Status != "stopped" || s.reserved(a.Proxy) {
		t.Fatal("recovery must leave source stopped and release lease")
	}
}
