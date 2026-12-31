package main

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func testCenter(t *testing.T, lab bool) *Center {
	t.Helper()
	s, e := openCenter(t.TempDir(), lab)
	if e != nil {
		t.Fatal(e)
	}
	if lab {
		s.seed()
	}
	t.Cleanup(func() { s.db.Close() })
	return s
}
func request(s *Center, path, method, body, token, session string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-SlotDock", "1")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if session != "" {
		r.Header.Set("X-Session-ID", session)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	return w
}
func changeForTest(t *testing.T, s *Center, c Change) (Item, string) {
	t.Helper()
	w := request(s, "/console/change", "POST", pack(c), "", "")
	if w.Code >= 300 {
		t.Fatalf("action %s: %d %s", c.Action, w.Code, w.Body.String())
	}
	var res struct {
		Item  Item
		Token string
	}
	if json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatal("invalid response")
	}
	if res.Item.Kind == "tasks" {
		for n := 0; n < 80; n++ {
			v, _, _ := s.get(res.Item.ID)
			if v.Status == "ok" {
				i, _, _ := s.get(v.Target)
				return i, ""
			}
			if v.Status == "error" {
				t.Fatal(v.Note)
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("task timeout")
	}
	return res.Item, res.Token
}
func testKey(t *testing.T, s *Center, id, model string) (Item, string) {
	return changeForTest(t, s, Change{Action: "create", Item: Item{Kind: "keys", Name: "test-" + random(5), Models: []string{model}, Protocols: protocols, Target: id, Limit: 6}})
}
func TestCompleteConsoleLifecycle(t *testing.T) {
	s := testCenter(t, true)
	step := func(i Item, action string) Item {
		v, _ := changeForTest(t, s, Change{Action: action, Item: i})
		return v
	}
	p := step(Item{Kind: "proxies", Name: "extra-proxy", Scheme: "socks5", Host: "example.com", Port: 1080}, "create")
	p.Node = "lab-node-0"
	p = step(step(p, "proxy"), "approve")
	tpl := step(Item{Kind: "templates", Name: "New gateway", Mode: "api", Version: "1", Image: "example/bridge:1.0", Hosts: []string{"api.example.com"}, Path: "/health", Protocols: protocols, Arch: "multi", Port: 9000}, "create")
	tpl.Proxy = p.ID
	tpl = step(step(tpl, "trial"), "publish")
	i := step(Item{Kind: "instances", Name: "Test instance", Node: p.Node, Template: tpl.ID, Proxy: p.ID, CPU: 1, Memory: 256, Models: []string{"demo"}, Limit: 3}, "create")
	i = step(step(step(i, "deploy"), "verify"), "enable")
	k, token := testKey(t, s, i.ID, "demo")
	if token == "" {
		t.Fatal("no secret")
	}
	for _, p := range protocols {
		w := request(s, p, "POST", `{"model":"demo"}`, token, "")
		if w.Code != 200 {
			t.Fatalf("gateway status %d: %s", w.Code, w.Body.String())
		}
	}
	if w := request(s, protocols[0], "POST", `{"model":"demo","stream":true}`, token, ""); !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal("stream not completed")
	}
	if w := request(s, protocols[0], "POST", `{"model":"other"}`, token, ""); w.Code != 403 {
		t.Fatal("unauthorized model")
	}
	step(i, "pause")
	if w := request(s, protocols[0], "POST", `{"model":"demo"}`, token, ""); w.Code != 503 {
		t.Fatal("fixed key switched")
	}
	step(k, "revoke")
	if w := request(s, "/v1/models", "GET", "", token, ""); w.Code != 401 {
		t.Fatal("revoked key")
	}
}
func TestSessionPlacement(t *testing.T) {
	s := testCenter(t, true)
	g, _ := changeForTest(t, s, Change{Action: "create", Item: Item{Kind: "groups", Name: "backend", Members: []string{"lab-instance-1", "lab-instance-4"}}})
	_, token := testKey(t, s, g.ID, "gpt-codex")
	const body = `{"model":"gpt-codex"}`
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request(s, protocols[0], "POST", body, token, "same")
			if w.Code != 200 {
				t.Error(w.Code)
			}
		}()
	}
	wg.Wait()
	rows := s.match("calls", "name=? and json_extract(data,'$.Mask')=?", "gpt-codex", mask(token))
	if len(rows) != 2 || rows[0].Target != rows[1].Target {
		t.Fatal("session split")
	}
	i, b, _ := s.get(rows[0].Target)
	i.Status = "stopped"
	s.save(i, b)
	if request(s, protocols[0], "POST", body, token, "same").Code != 503 {
		t.Error("moved bound session")
	}
	if request(s, protocols[0], "POST", body, token, "fresh").Code != 200 {
		t.Error("new session cannot switch")
	}
}
func TestCredentialPrivacyAndPaging(t *testing.T) {
	s := testCenter(t, true)
	c := Change{Action: "create", RequestID: random(8), Item: Item{Kind: "proxies", Name: "testproxy", Scheme: "http", Host: "proxy.example", Port: 8035}, Secret: Secrets{Pass: random(16), User: "user"}}
	a, _ := changeForTest(t, s, c)
	b, _ := changeForTest(t, s, c)
	if a.ID != b.ID {
		t.Fatal("idempotence failure")
	}
	for _, path := range []string{"/console/list/proxies", "/console/list/audit"} {
		if strings.Contains(request(s, path, "GET", "", "", "").Body.String(), c.Secret.Pass) {
			t.Fatal("plaintext credential")
		}
	}
	w := request(s, "/console/list/calls?page=2&pageSize=15", "GET", "", "", "")
	var page struct {
		Rows  []Item
		Count int
	}
	json.Unmarshal(w.Body.Bytes(), &page)
	if len(page.Rows) != 15 || page.Count != 120 {
		t.Fatal("pagination")
	}
}
func TestTemplatePolicy(t *testing.T) {
	base := Item{Image: "my/review:1.2", Arch: "arm64", Version: "2", Mode: "run"}
	if validateTemplate(base) != nil {
		t.Fatal("valid template rejected")
	}
	for _, mount := range []string{"/", "../data", "/data/../etc", "/data,src=/etc"} {
		i := base
		i.Mount = mount
		if validateTemplate(i) == nil {
			t.Fatal("unsafe volume path")
		}
	}
	i := base
	i.Image = "my/review:latest"
	if validateTemplate(i) == nil {
		t.Fatal("mutable tag")
	}
}
func TestPrivateConsole(t *testing.T) {
	s := testCenter(t, false)
	if request(s, "/console/list/keys", "GET", "", "", "").Code != 401 {
		t.Fatal("unexpected access")
	}
	if request(s, "/console/overview", "GET", "", "", "").Code != 401 {
		t.Fatal("unexpected admin")
	}
	if request(s, "/v1/models", "GET", "", "", "").Code != 401 {
		t.Fatal("unexpected gateway")
	}
}
func TestNodeChannel(t *testing.T) {
	if os.Getenv("SD_SOCKET_TEST") != "1" {
		t.Skip("uses loopback")
	}
	s := testCenter(t, false)
	srv := httptest.NewServer(s.routes())
	defer srv.Close()
	n, secret, join, e := s.makeItem(Change{Item: Item{Kind: "nodes", Name: "test-node"}})
	if e != nil {
		t.Fatal(e)
	}
	s.save(n, secret)
	key := random(32)
	msg := pack(map[string]any{"Token": key, "Info": heartbeat{Arch: "arm64", CPU: 2, Memory: 2048}})
	if request(s, "/node/join", "POST", msg, join, "").Code != 200 {
		t.Fatal("join")
	}
	if request(s, "/node/join", "POST", msg, join, "").Code != 403 {
		t.Fatal("invite reused")
	}
	n, secret, _ = s.get(n.ID)
	n.Status = "online"
	s.save(n, secret)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	link, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/node/link", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + key}}})
	if e != nil {
		t.Fatal(e)
	}
	defer link.CloseNow()
	go func() {
		var j Job
		if wsjson.Read(ctx, link, &j) == nil && j.Op == "call" {
			wsjson.Write(ctx, link, Result{Code: 200})
			link.Write(ctx, websocket.MessageBinary, []byte("abc"))
			link.Write(ctx, websocket.MessageText, []byte("done"))
		}
	}()
	var value string
	r, e := s.rpc(ctx, n.ID, Job{Op: "call"}, func(_ Result, b []byte) error { value += string(b); return nil })
	if e != nil || r.Code != 200 || value != "abc" {
		t.Fatal("bridge", r, e)
	}
}

func TestPlacementAndReservation(t *testing.T) {
	s := testCenter(t, true)
	p := s.match("proxies", "not exists(select 1 from items a where a.kind='instances' and json_extract(a.data,'$.Proxy')=items.id) limit 1")[0]
	n := newItem("nodes", "free", "online")
	n.CPU = 12
	n.Memory = 16384
	n.Arch = "arm64"
	n.Seen = now()
	if err := s.save(n, Secrets{}); err != nil {
		t.Fatal(err)
	}
	if _, e := s.db.Exec("insert into exits values (?,?,?,?)", p.ID, n.ID, p.IP, now()); e != nil {
		t.Fatal(e)
	}
	a := Item{Name: "placed", Kind: "instances", Node: "auto", Template: "cliproxy", Provider: "claude", Models: []string{"claude-sonnet"}, Limit: 2, CPU: 1, Memory: 512, Proxy: p.ID}
	i, _ := changeForTest(t, s, Change{Action: "create", Item: a})
	if i.Node != n.ID {
		t.Fatal("should choose the verified host with the most free memory")
	}
	a.Name = "duplicate"
	w := request(s, "/console/change", "POST", pack(Change{Action: "create", Item: a}), "", "")
	if w.Code != 409 {
		t.Fatal("proxy double allocation")
	}
	w = request(s, "/console/list/proxies?status=free", "GET", "", "", "")
	if strings.Contains(w.Body.String(), p.ID) {
		t.Fatal("reserved proxy was shown as free")
	}
}

func TestLocalBootstrapLoginLogout(t *testing.T) {
	s := testCenter(t, false)
	adminPass := random(22)
	send := func(method, path, pass string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(pack(map[string]string{"Password": pass})))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "127.0.0.1:5001"
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		return w
	}
	res := send("POST", "/console/session", adminPass, nil)
	if res.Code != 200 || len(res.Result().Cookies()) != 1 {
		t.Fatal("setup failed", res.Code)
	}
	cookie := res.Result().Cookies()[0]
	if send("GET", "/console/overview", "", cookie).Code != 200 {
		t.Fatal("session unusable")
	}
	if send("POST", "/console/logout", "", cookie).Code != 200 || send("GET", "/console/overview", "", cookie).Code != 401 {
		t.Fatal("session not revoked")
	}
	if send("POST", "/console/session", random(22), nil).Code != 401 || send("POST", "/console/session", adminPass, nil).Code != 200 {
		t.Fatal("login")
	}
}
