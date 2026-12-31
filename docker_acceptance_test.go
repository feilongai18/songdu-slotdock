package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testTrialPolicy(t *testing.T, rt *engine, p outbound.Proxy, img string) {
	for _, send := range []bool{false, true} {
		t.Run(fmt.Sprintf("outbound_%v", send), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			tpl := fixtureTemplate(img)
			tpl.Params = []Param{{Name: "MOCK_ROOT", Type: "secret"}, {Name: "MOCK_FORBIDDEN", Type: "secret"}}
			i := Item{ID: random(12), CPU: 1, Memory: 120, IP: "203.0.113.10", Models: []string{"offline"}}
			secret := Secrets{Local: random(20), Upstream: random(24), Vars: map[string]string{}}
			if send {
				secret.Vars["MOCK_ROOT"] = base64.StdEncoding.EncodeToString(rt.roots)
				secret.Vars["MOCK_FORBIDDEN"] = p.Host
			}
			result, e := rt.start(ctx, Job{Op: "trial", Instance: i, Template: tpl, Credential: secret}, p)
			if send && (e != nil || !strings.Contains(string(result.Data), "SSE")) {
				t.Fatal("valid proxy proof rejected", e)
			}
			if !send && (e == nil || !strings.Contains(e.Error(), "代理流量")) {
				t.Fatal("unverified proxy usage accepted", e)
			}
			if owned(ctx, "sd-"+i.ID, i.ID) || owned(ctx, "sd-"+i.ID+"-exit", i.ID) {
				t.Fatal("trial residue")
			}
		})
	}
}
func testRealAgent(t *testing.T, rt *engine) {
	ctx, stop := context.WithTimeout(t.Context(), 25*time.Second)
	defer stop()
	s := testCenter(t, false)
	n, b, token, e := s.makeItem(Change{Item: Item{Kind: "nodes", Name: "real-node"}})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.save(n, b); e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(s.routes())
	defer srv.Close()
	t.Setenv("SLOTDOCK_JOIN", token)
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- agent(ctx, dir, srv.URL, rt.relay) }()
	for ctx.Err() == nil {
		select {
		case e := <-done:
			t.Fatal("agent stopped", e)
		default:
		}
		s.mu.Lock()
		i, sec, _ := s.get(n.ID)
		if i.Status == "pending" {
			i.Status = "online"
			s.save(i, sec)
		}
		ready := s.hasChannel(i)
		s.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	out, e := s.rpc(ctx, n.ID, Job{Op: "ping"}, nil)
	if e != nil || !strings.Contains(out.Report, "Arch") {
		t.Fatal("registration did not produce a working node", e)
	}
	stop()
	<-done
	t.Log("registry, approval, heartbeat, WebSocket pool, Docker info passed")
}
