package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"math/big"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDisposableDocker(t *testing.T) {
	dir := os.Getenv("SD_FIXTURES")
	if dir == "" {
		t.Skip("requires disposable Docker host and Linux test binaries")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(5), DNSNames: []string{"api.ipify.org", "model.example"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	derKey, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: derKey})
	bin, e := os.ReadFile(dir + "/fixture")
	if e != nil {
		t.Fatal(e)
	}
	id := random(12)
	fixture := "sd-fixture-" + id
	image, e := docker(ctx, archiveFile("fixture", bin, 0555), nil, "import", "-")
	if e != nil {
		t.Fatal(e)
	}
	defer run(context.Background(), "image", "rm", image)
	if _, e = run(ctx, "create", "--label", "slotdock.instance="+id, "--name", fixture, image, "/fixture"); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if owned(context.Background(), fixture, id) {
			run(context.Background(), "rm", "-f", fixture)
		}
	}()
	if e = copyIn(ctx, fixture, "/", "fixture.crt", pemCert); e != nil {
		t.Fatal(e)
	}
	if e = copyIn(ctx, fixture, "/", "fixture.key", pemKey); e != nil {
		t.Fatal(e)
	}
	if _, e = run(ctx, "start", fixture); e != nil {
		t.Fatal(e)
	}
	ip := inspect(ctx, fixture, "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
	rt := &engine{relay: dir + "/slotdock-relay", roots: pemCert, dir: t.TempDir()}
	if e = rt.setup(ctx); e != nil {
		t.Fatal(e)
	}
	s, e := openCenter(t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	template, _, _ := s.get("cliproxy")
	ref := template.Image
	if os.Getenv("SD_PINNED") != "" {
		ref = "eceasy/cli-proxy-api@sha256:3870eef866a6fcf6ef8724e7c81041f882852abe5f305d78ca7c585718ba21e9"
	}
	template.Digest, e = run(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
	if e != nil {
		t.Fatal(e)
	}
	job := Job{Op: "deploy", Instance: Item{ID: id, CPU: 1, Memory: 384, IP: "203.0.113.10", Provider: "openai-compatibility", Models: []string{"sd-probe"}}, Template: template, Credential: Secrets{Upstream: random(18), Local: random(24)}}
	app := "sd-" + id
	side := app + "-exit"
	defer cleanupTrial(id, app, side, app+"-net")
	proxy := outbound.Proxy{Scheme: "http", Host: ip, Port: 8123}
	result, e := rt.start(ctx, job, proxy)
	if e != nil {
		t.Log("container", inspect(ctx, app, "{{.State.Status}}"), "relay", inspect(ctx, side, "{{.State.Status}}"))
		t.Fatal(e)
	}
	if result.IP != "203.0.113.10" {
		t.Fatal("incorrect exit")
	}
	t.Log("real CLIProxyAPI health and relay IP verified")
	if inspect(ctx, app, "{{len .NetworkSettings.Networks}}") != "1" {
		t.Fatal("unexpected second network")
	}
	if v, e := run(ctx, "network", "inspect", "-f", "{{.Internal}}", app+"-net"); e != nil || v != "true" {
		t.Fatal("network is not internal")
	}
	cmd := fmt.Sprintf("GET /v1/models HTTP/1.1\r\nHost: instance\r\nAuthorization: Bearer %s\r\nConnection: close\r\n\r\n", job.Credential.Local)
	out, e := docker(ctx, bytes.NewBufferString(cmd), nil, "exec", "-i", side, "/relay", "call")
	if e != nil || !bytes.Contains([]byte(out), []byte("sd-probe")) {
		t.Fatalf("model discovery failed: %v, %d bytes", e, len(out))
	}
	t.Run("CustomTemplateOverNode", func(t *testing.T) {
		testDockerGateway(t, s, rt, proxy, image, app)
	})
	if e = fencePair(ctx, job.Instance); e != nil {
		t.Fatal(e)
	}
	testDockerOAuth(t, rt, proxy, template)
	if os.Getenv("SD_EXTENDED") == "1" {
		t.Run("ReleaseGate", func(t *testing.T) { testTrialPolicy(t, rt, proxy, image) })
		t.Run("Agent", func(t *testing.T) { testRealAgent(t, rt) })
	}
	if os.Getenv("SD_PEER_LISTEN") != "" {
		serveTestPeer(t, rt, proxy, image)
	}
	if os.Getenv("SD_PEER_ASSET") != "" || os.Getenv("SD_SAME_HOST") != "" {
		crossTest(t, rt, proxy, image)
	}
	if _, e = rt.execute(ctx, Job{Op: "restart", Instance: job.Instance, Template: template}, nil); e != nil {
		t.Fatal("container must be healthy before disconnect", e)
	}
	if _, e = probe(ctx, id, side, "/healthz"); e != nil {
		t.Fatal("proxy must initially work", e)
	}
	if _, e = run(ctx, "stop", "-t", "1", fixture); e != nil {
		t.Fatal(e)
	}
	if inspect(ctx, app, "{{.State.Running}}") != "true" || inspect(ctx, side, "{{.State.Running}}") != "true" {
		t.Fatal("unexpected stop")
	}
	if _, e = probe(ctx, id, side, "/healthz"); e == nil || !strings.Contains(e.Error(), "出口验证失败") {
		t.Fatal("proxy failure did not block probe")
	}
	t.Log("model discovery and fail-closed proxy verified")
}

func testDockerGateway(t *testing.T, s *Center, rt *engine, p outbound.Proxy, image, peerApp string) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	srv := httptest.NewServer(s.routes())
	defer srv.Close()
	id := random(12)
	app := "sd-" + id
	defer cleanupTrial(id, app, app+"-exit", app+"-net")
	cred := Secrets{Local: random(24), Upstream: random(24)}
	template := Item{Name: "mock", Mode: "api", Image: "slotdock-fixture:test", Digest: image, Entry: "/fixture", Path: "/ready", Port: 9000}
	n := newItem("nodes", "local", "online")
	nodeSecret := random(32)
	i := Item{Kind: "instances", Name: "offline fixture", Status: "ready", Mode: "api", ID: id, Node: n.ID, IP: "203.0.113.10", CPU: 1, Memory: 128, Models: []string{"demo"}, Limit: 2, Verified: true, Protocols: protocols}
	if _, err := rt.start(ctx, Job{Op: "deploy", Instance: i, Template: template, Credential: cred}, p); err != nil {
		t.Fatal(err)
	}
	peerIP := inspect(ctx, peerApp, "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
	if peerIP == "" {
		t.Fatal("test peer unavailable")
	}
	if e := copyIn(ctx, peerApp, "/root/.cli-proxy-api", "slotdock-marker", []byte("fixture-only")); e != nil {
		t.Fatal(e)
	}
	if _, e := run(ctx, "cp", peerApp+":/root/.cli-proxy-api/slotdock-marker", "-"); e != nil {
		t.Fatal("fixture marker", e)
	}
	appID := "sd-" + id
	if inspect(ctx, appID, "{{len .Mounts}}") != "0" {
		t.Fatal("unexpected volume")
	}
	policy, e := run(ctx, "exec", appID, "/fixture", "check-isolation", peerIP, peerApp)
	if e != nil || policy != "isolated" {
		t.Fatal("cross-container access was not blocked", e)
	}
	t.Log("separate volumes, peer DNS, direct TCP/UDP, IPv6 interface and default route verified")
	n.Seen = now()
	i.Checked = now()
	if err := s.save(n, Secrets{Hash: hash(nodeSecret)}); err != nil {
		t.Fatal(err)
	}
	if err := s.save(i, cred); err != nil {
		t.Fatal(err)
	}
	k, secret, token, err := s.makeItem(Change{Item: Item{Kind: "keys", Name: "smoke", Models: i.Models, Protocols: protocols, Limit: 2, Target: id}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.save(k, secret); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		go agentLink(ctx, rt, "ws"+strings.TrimPrefix(srv.URL, "http")+"/node/link", nodeSecret)
	}
	for range 80 {
		s.mu.Lock()
		available := len(s.links[n.ID])
		s.mu.Unlock()
		if available >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, stream := range []bool{false, true} {
		r := request(s, protocols[0], "POST", fmt.Sprintf(`{"model":"demo","stream":%t}`, stream), token, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), "docker-ok") || stream && !strings.Contains(r.Body.String(), "[DONE]") {
			t.Fatalf("stream=%t %d %s", stream, r.Code, r.Body.String())
		}
	}
	t.Log("Authenticated model gateway over node websocket and Docker relay: JSON + SSE")
}

func testDockerOAuth(t *testing.T, rt *engine, proxy outbound.Proxy, tpl Item) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	id := random(12)
	name := "sd-" + id
	j := Job{Op: "deploy", Instance: Item{ID: id, CPU: 1, Memory: 256, Auth: "oauth", Provider: "codex", IP: "203.0.113.10"}, Template: tpl, Credential: Secrets{Admin: random(24), Local: random(24)}}
	defer cleanupTrial(id, name, name+"-exit", name+"-net")
	if _, err := rt.start(ctx, j, proxy); err != nil {
		t.Fatal(err)
	}
	j.Method = "begin"
	out, err := rt.oauth(ctx, j, name+"-exit")
	if err != nil {
		t.Fatal(err)
	}
	var v oauthReply
	if decodeHistory(out.Data, &v) != nil || v.State == "" || !strings.HasPrefix(v.URL, "https://auth.openai.com/") {
		t.Fatal("authorization URL missing")
	}
	j.Credential.State = v.State
	j.Method = "cancel"
	if _, err = rt.oauth(ctx, j, name+"-exit"); err != nil {
		t.Fatal(err)
	}
	t.Log("CLIProxyAPI OAuth start + cancel, without sign-in")
}
