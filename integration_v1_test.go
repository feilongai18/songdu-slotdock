package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestEnrollmentMTLS(t *testing.T) {
	if os.Getenv("SD_SOCKET_TEST") != "1" {
		t.Skip("requires loopback")
	}
	s := testCenter(t, false)
	srv := httptest.NewUnstartedServer(s.routes())
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	defer srv.Close()
	p := x509.NewCertPool()
	p.AddCert(srv.Certificate())
	cert, e := nodeCertificate(t.TempDir(), "client.pem")
	if e != nil {
		t.Fatal(e)
	}
	other, e := nodeCertificate(t.TempDir(), "other.pem")
	if e != nil {
		t.Fatal(e)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: p}}
	ordinary := &http.Client{Transport: tr}
	alternate := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{other}, RootCAs: p}}}
	post := func(client *http.Client, url, token string, obj any) int {
		req, _ := http.NewRequest("POST", srv.URL+url, bytes.NewBufferString(pack(obj)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		r, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		return r.StatusCode
	}
	n, sec, invite, e := s.makeItem(Change{Item: Item{Kind: "nodes", Name: "mtls"}})
	if e != nil {
		t.Fatal(e)
	}
	s.save(n, sec)
	h := heartbeat{Arch: "amd64", Memory: 1000, CPU: 2}
	key := random(32)
	if post(ordinary, "/node/join", invite, map[string]any{"Info": h, "Token": key}) != 200 {
		t.Fatal("join")
	}
	if post(alternate, "/node/pulse", key, h) != 403 {
		t.Fatal("untrusted certificate")
	}
	n, sec, _ = s.get(n.ID)
	n.Status = "online"
	s.save(n, sec)
	c, _, e := websocket.Dial(t.Context(), "wss"+strings.TrimPrefix(srv.URL, "https")+"/node/link", &websocket.DialOptions{HTTPClient: ordinary, HTTPHeader: http.Header{"Authorization": []string{"Bearer " + key}}})
	if e != nil {
		t.Fatal(e)
	}
	c.CloseNow()
	for j := range 100 {
		s.mu.Lock()
		alive := s.hasChannel(n)
		s.mu.Unlock()
		if !alive {
			break
		}
		if j == 99 {
			t.Fatal("dead channel in pool")
		}
		time.Sleep(time.Millisecond * 5)
	}
	if post(ordinary, "/node/pulse", key, h) != 200 {
		t.Fatal("heartbeat should be independent")
	}
	n, sec, _ = s.get(n.ID)
	n.Auto = true
	s.save(n, sec)
	if post(ordinary, "/node/rotate", key, map[string]any{"Certificate": other.Certificate[0]}) != 200 {
		t.Fatal("rotate")
	}
	if post(ordinary, "/node/pulse", key, h) != 403 || post(alternate, "/node/pulse", key, h) != 200 {
		t.Fatal("stale client cert accepted")
	}
}
func TestD08D11(t *testing.T) {
	s := testCenter(t, true)
	key, token := testKey(t, s, "lab-instance-1", "gpt-codex")
	_ = key
	n, _, _ := s.get("lab-node-1")
	if postOp(s, "retire", n).Code != 409 {
		t.Fatal("retired occupied node")
	}
	if postOp(s, "maintenance", n).Code != 200 {
		t.Fatal("maintenance")
	}
	if r := request(s, protocols[0], "POST", `{"model":"gpt-codex"}`, token, ""); r.Code != 503 {
		t.Fatal("maintenance route")
	}
	if postOp(s, "enable", n).Code != 200 {
		t.Fatal("resume")
	}
	i, _, _ := s.get("lab-instance-1")
	if i.Status != "isolated" {
		t.Fatal("not rechecked")
	}
	s.probeOne(t.Context(), i)
	i, _, _ = s.get(i.ID)
	s.probeOne(t.Context(), i)
	i, _, _ = s.get(i.ID)
	if i.Status != "ready" {
		t.Fatal("not restored")
	}
	fresh, _ := changeForTest(t, s, Change{Action: "create", Item: Item{Name: "new-machine", Kind: "nodes"}})
	if postOp(s, "retire", fresh).Code != 200 {
		t.Fatal("empty node not retired")
	}
}
func TestC05C10(t *testing.T) {
	s := testCenter(t, true)
	tpl := Item{Kind: "templates", Name: "runtime", Image: "example/test:1", Version: "1", Mode: "run", Arch: "multi"}
	item, _ := changeForTest(t, s, Change{Action: "create", Item: tpl})
	p := s.match("proxies", "not exists(select 1 from items a where a.kind='instances' and json_extract(a.data,'$.Proxy')=items.id) limit 1")[0]
	item.Proxy = p.ID
	item = waitTask(t, s, postOp(s, "trial", item), "ok")
	tpl.ID = item.ID
	tpl.Path = "/probe"
	if postOp(s, "editTemplate", tpl).Code != 409 {
		t.Fatal("accepted probe without a port")
	}
	tpl.Port = 9000
	edited, _ := changeForTest(t, s, Change{Action: "editTemplate", Item: tpl})
	if edited.Verified || edited.Digest != "" || edited.Status != "draft" || postOp(s, "publish", edited).Code != 409 {
		t.Fatal("invalidated test approval")
	}
	normal, _, _ := s.get("lab-template")
	if postOp(s, "disable", normal).Code != 200 {
		t.Fatal("disable")
	}
	if postOp(s, "remove", Item{ID: normal.ID}).Code != 409 {
		t.Fatal("removed in use template")
	}
}
func TestB03B06(t *testing.T) {
	s := testCenter(t, true)
	group, _ := changeForTest(t, s, Change{Action: "create", Item: Item{Kind: "groups", Name: "twogate", Members: []string{"lab-instance-1", "lab-instance-4"}}})
	_, key := testKey(t, s, group.ID, "gpt-codex")
	for _, p := range protocols[:3] {
		r := request(s, p, "POST", `{"model":"gpt-codex","stream":true}`, key, "sess")
		if r.Code != 200 || !strings.Contains(r.Body.String(), "[DONE]") {
			t.Fatal("stream")
		}
	}
	records := s.match("calls", "json_extract(data,'$.Mask')=?", mask(key))
	group.Members = slices.DeleteFunc(group.Members, func(m string) bool { return m == records[0].Target })
	if postOp(s, "members", group).Code != 200 {
		t.Fatal("group update")
	}
	if request(s, protocols[0], "POST", `{"model":"gpt-codex"}`, key, "sess").Code != 409 {
		t.Fatal("session crossed boundary")
	}
}
func TestA09(t *testing.T) {
	s := testCenter(t, true)
	a := s.match("proxies", "status='approved' limit 1")[0]
	p := newItem("proxies", "same-ip", "tested")
	p.IP = a.IP
	s.save(p, Secrets{})
	if postOp(s, "approve", p).Code != 409 {
		t.Fatal("duplicate IP")
	}
	i, _, _ := s.get("lab-instance-1")
	s.tests = func(ctx context.Context, node string, j Job, f streamFunc) (Result, error) {
		return Result{IP: "203.0.113.88"}, nil
	}
	s.probeOne(t.Context(), i)
	i, _, _ = s.get(i.ID)
	if !i.Permanent || i.Status != "isolated" || i.Verified {
		t.Fatal("IP drift")
	}
}
func TestStatistics(t *testing.T) {
	s := testCenter(t, true)
	for _, by := range []string{"model", "node", "template", "instance", "key"} {
		r := request(s, "/console/metrics?by="+by+"&page=1&pageSize=2", "GET", "", "", "")
		var page struct{ Rows []map[string]any }
		if json.Unmarshal(r.Body.Bytes(), &page) != nil || r.Code != 200 || len(page.Rows) > 2 {
			t.Fatal(by, r.Code)
		}
	}
}
func TestA02Race(t *testing.T) {
	s := testCenter(t, true)
	p := s.match("proxies", "not exists(select 1 from items a where a.kind='instances' and json_extract(a.data,'$.Proxy')=items.id) limit 1")[0]
	done := make(chan int, 2)
	for k := range 2 {
		go func() {
			done <- postOp(s, "create", Item{Kind: "instances", Name: fmt.Sprint("race", k), Template: "cliproxy", Node: p.Node, Proxy: p.ID, CPU: 1, Memory: 128, Mode: "api", Provider: "claude", Limit: 1, Models: []string{"x"}}).Code
		}()
	}
	a, b := <-done, <-done
	if a+b != 609 || a == b {
		t.Fatal(a, b)
	}
}

func TestAdminPollingDoesNotExtendSession(t *testing.T) {
	s := testCenter(t, false)
	token := random(18)
	deadline := time.Now().Add(time.Minute)
	s.sessions[token] = deadline
	r := httptest.NewRequest("GET", "http://localhost/console/overview", nil)
	r.AddCookie(&http.Cookie{Name: "sd_session", Value: token})
	r.Header.Set("X-SlotDock-Poll", "1")
	if !s.signed(r) || s.sessions[token] != deadline {
		t.Fatal("poll changed expiry")
	}
	r.Header.Del("X-SlotDock-Poll")
	if !s.signed(r) || !s.sessions[token].After(deadline) {
		t.Fatal("interactive request didn't renew")
	}
}
