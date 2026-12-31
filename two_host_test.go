package main

// This harness is only compiled by go test. It exercises the production
// gateway and migration coordinator over a private Termark connection.
// The remote fixture accepts only the generated workload in a private socket.
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type peerResult struct {
	Result Result
	Chunks [][]byte
	Error  string
}
type testRuntime struct {
	rt        *engine
	proxy     outbound.Proxy
	image     string
	resources map[string]bool
}

func (p *testRuntime) clean() {
	for id := range p.resources {
		n := "sd-" + id
		cleanupTrial(id, n, n+"-exit", n+"-net")
	}
}
func (p *testRuntime) run(ctx context.Context, j Job) (v peerResult) {
	id := j.Instance.ID
	if j.Instance.Runtime != "" {
		id = j.Instance.Runtime
		j.Instance.ID = id
	}
	if !resourceID.MatchString(id) {
		v.Error = "invalid fixture id"
		return
	}
	if j.Op == "proxy" {
		v.Result.IP = "203.0.113.10"
		return
	}
	var err error
	if j.Op == "deploy" {
		j.Template = fixtureTemplate(p.image)
		j.Template.Params = append(j.Template.Params, Param{Name: "MOCK_ROOT", Type: "secret"}, Param{Name: "MOCK_FORBIDDEN", Type: "secret"})
		j.Credential.Vars = map[string]string{"MOCK_ROOT": base64.StdEncoding.EncodeToString(p.rt.roots), "MOCK_FORBIDDEN": p.proxy.Host}
		p.resources[id] = true
		v.Result, err = p.rt.start(ctx, j, p.proxy)
	} else if !p.resources[id] && !slicesStatus(j.Op, "write-part", "discard-stage") {
		v.Error = "not a fixture"
	} else if j.Op == "marker" {
		if _, e := run(ctx, "container", "inspect", "sd-"+id); e != nil {
			v.Error = "target missing"
			return
		}
		out, e := run(ctx, "cp", "sd-"+id+":/data/marker", "-")
		if e != nil || !strings.Contains(out, "slotdock-proof") {
			v.Error = "volume marker missing"
		}
	} else if slicesStatus(j.Op, "call", "proof", "check", "fence", "state", "read-part", "write-part", "export", "discard-stage", "restart") {
		j.Template = fixtureTemplate(p.image)
		v.Result, err = p.rt.execute(ctx, j, func(_ Result, b []byte) error { v.Chunks = append(v.Chunks, bytes.Clone(b)); return nil })
	} else {
		v.Error = "unknown test action"
	}
	if err != nil {
		v.Error = err.Error()
	}
	return
}
func fixtureTemplate(digest string) Item {
	return Item{ID: "fixture-template", Kind: "templates", Name: "cross", Status: "published", Mode: "api", Image: "fixture/local:v1", Hosts: []string{"model.example"}, Digest: digest, Arch: "multi", Path: "/ready", Port: 9000, Entry: "/fixture", Params: []Param{{Name: "MAKE_MARKER", Type: "text"}}, Mount: "/data", Protocols: []string{protocols[0]}, Builtin: false}
}
func serveTestPeer(t *testing.T, rt *engine, p outbound.Proxy, image string) {
	socket := filepath.Join(os.Getenv("SD_PEER_LISTEN"), "peer.sock")
	ls, e := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer ls.Close()
	ls.SetDeadline(time.Now().Add(25 * time.Minute))
	p.Scheme = "socks5"
	p.Port = 8124
	p.User = "sd"
	p.Pass = "fixture"
	peer := testRuntime{rt, p, image, map[string]bool{}}
	defer peer.clean()
	t.Log("peer ready on private unix socket")
	for {
		c, e := ls.Accept()
		if e != nil {
			return
		}
		c.SetDeadline(time.Now().Add(time.Minute))
		var j Job
		if json.NewDecoder(io.LimitReader(c, 6<<20)).Decode(&j) != nil {
			c.Close()
			continue
		}
		if j.Op == "end" {
			json.NewEncoder(c).Encode(peerResult{})
			c.Close()
			return
		}
		json.NewEncoder(c).Encode(peer.run(t.Context(), j))
		c.Close()
	}
}
func TestRelayPeerRequest(t *testing.T) {
	if os.Getenv("SD_PEER_CLIENT") == "" {
		t.Skip("test helper")
	}
	c, e := net.Dial("unix", "peer.sock")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	data, e := io.ReadAll(base64.NewDecoder(base64.StdEncoding, os.Stdin))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Write(data); e != nil {
		t.Fatal(e)
	}
	buf, e := io.ReadAll(c)
	if e != nil {
		t.Fatal(e)
	}
	fmt.Println(base64.StdEncoding.EncodeToString(buf))
}
func sendPeer(ctx context.Context, j Job) (peerResult, error) {
	dir := os.Getenv("SD_PEER_DIR")
	asset := os.Getenv("SD_PEER_ASSET")
	if !regexp.MustCompile("^/tmp/slotdock-v1-[a-z0-9]+$").MatchString(dir) {
		return peerResult{}, errors.New("invalid temporary path")
	}
	cmd := exec.CommandContext(ctx, "termark", "exec", asset, "--timeout", "60", "--stdin", "--json")
	cmd.Stdin = strings.NewReader("cd " + dir + " && SD_PEER_CLIENT=1 ./tests -test.run '^TestRelayPeerRequest$' <<'SDTEST'\n" + base64.StdEncoding.EncodeToString([]byte(pack(j))) + "\nSDTEST\n")
	data, err := cmd.Output()
	if err != nil {
		return peerResult{}, fmt.Errorf("Termark relay failed: %w", err)
	}
	var response struct{ Output string }
	if e := json.Unmarshal(data, &response); e != nil {
		return peerResult{}, e
	}
	var r peerResult
	fields := strings.Fields(response.Output)
	if len(fields) == 0 {
		return r, errors.New("no Termark response")
	}
	b, e := base64.StdEncoding.DecodeString(fields[0])
	if e != nil {
		return r, e
	}
	return r, json.Unmarshal(b, &r)
}
func crossTest(t *testing.T, rt *engine, p outbound.Proxy, image string) {
	ctx := t.Context()
	source := &testRuntime{rt, p, image, map[string]bool{}}
	other := &testRuntime{rt, outbound.Proxy{Host: p.Host, Scheme: "socks5", Port: 8124, User: "sd", Pass: "fixture"}, image, map[string]bool{}}
	defer source.clean()
	defer other.clean()
	remote := os.Getenv("SD_PEER_ASSET") != ""
	if remote {
		defer sendPeer(ctx, Job{Op: "end"})
	}
	s := testCenter(t, false)
	s.tests = func(ctx context.Context, node string, j Job, stream streamFunc) (Result, error) {
		var r peerResult
		var err error
		if node == "source" {
			r = source.run(ctx, j)
		} else if remote {
			r, err = sendPeer(ctx, j)
		} else {
			r = other.run(ctx, j)
		}
		if err != nil {
			return Result{}, err
		}
		if r.Error != "" {
			return r.Result, errors.New(r.Error)
		}
		for _, b := range r.Chunks {
			if err := stream(r.Result, b); err != nil {
				return r.Result, err
			}
		}
		return r.Result, nil
	}
	tpl := fixtureTemplate(image)
	tpl.Registry = "fixture-reg"
	tpl.Image = "fixture/local:v1"
	exit := Item{ID: "demoexit", Kind: "proxies", Name: "fixture", IP: "203.0.113.10", Status: "approved"}
	for _, i := range []Item{tpl, exit, {Kind: "registries", ID: "fixture-reg", Name: "fixture", Host: "fixture", Status: "active"}, {ID: "source", Kind: "nodes", Name: "source", Status: "online", Seen: now(), CPU: 2, Memory: 1024}, {ID: "target", Kind: "nodes", Name: "target", Status: "online", Seen: now(), CPU: 2, Memory: 1024}} {
		if e := s.save(i, Secrets{}); e != nil {
			t.Fatal(e)
		}
	}
	id := random(12)
	i := Item{ID: id, Runtime: id, Generation: 1, Label: "source", Kind: "instances", Name: "migration fixture", Mode: "api", Template: tpl.ID, IP: exit.IP, Node: "source", Proxy: exit.ID, Models: []string{"demo"}, Protocols: tpl.Protocols, Verified: true, CPU: 1, Memory: 128, Limit: 2, Status: "ready", Checked: now(), Digest: image}
	b := Secrets{Local: random(24), Upstream: random(22)}
	bootstrap := i
	bootstrap.Values = map[string]string{"MAKE_MARKER": "1"}
	if _, e := s.rpc(ctx, "source", Job{Op: "deploy", Instance: bootstrap, Credential: b}, nil); e != nil {
		t.Fatal("source", e)
	}
	if e := s.save(i, b); e != nil {
		t.Fatal(e)
	}
	key, secret, token, e := s.makeItem(Change{Item: Item{Kind: "keys", Name: "key", Target: id, Models: i.Models, Protocols: i.Protocols, Limit: 1}})
	if e != nil || s.save(key, secret) != nil {
		t.Fatal("key")
	}
	call := func() {
		w := request(s, protocols[0], "POST", `{"model":"demo","stream":true}`, token, "migration")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") {
			t.Fatalf("gateway %d %s", w.Code, w.Body.String())
		}
	}
	call()
	plan, err := s.plan(i, b, Change{Action: "migrate", Item: Item{Node: "target"}})
	if err != nil {
		t.Fatal(err)
	}
	plan.Task = newItem("tasks", "move", "working")
	plan.Task.Started = now()
	i.Ticket = plan.Task.ID
	i.Status = "working"
	s.save(i, b)
	s.executePlan(plan)
	after, _, _ := s.get(id)
	task, _, _ := s.get(plan.Task.ID)
	if after.Node != "target" || after.Status != "ready" || after.Generation != 2 {
		t.Fatalf("migration failed: %s %s %s", after.Status, task.Note, after.Note)
	}
	if _, e = s.rpc(ctx, "target", Job{Op: "marker", Instance: after}, nil); e != nil {
		t.Fatal(e)
	}
	call()
	t.Logf("migration physical_remote=%v same key, encrypted volume marker, SSE OK", remote)
}
