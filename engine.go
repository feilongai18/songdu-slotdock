package main

import (
	"archive/tar"

	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type engine struct {
	transport         http.RoundTripper
	relay, image, dir string
	roots             []byte
	mu                sync.Mutex
}

func docker(ctx context.Context, input io.Reader, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = input
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	out, e := cmd.Output()
	if e != nil {
		return "", problem("Docker %s 执行失败，检查节点权限、镜像及资源", args[0])
	}
	return strings.TrimSpace(string(out)), nil
}
func run(ctx context.Context, args ...string) (string, error) { return docker(ctx, nil, nil, args...) }
func (rt *engine) info(ctx context.Context) (heartbeat, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	v, e := run(ctx, "info", "--format", "{{.Architecture}} {{.NCPU}} {{.MemTotal}}")
	if e != nil {
		return heartbeat{}, e
	}
	var h heartbeat
	if _, e = fmt.Sscan(v, &h.Arch, &h.CPU, &h.Memory); e != nil {
		return h, e
	}
	if h.Arch == "aarch64" {
		h.Arch = "arm64"
	}
	if h.Arch == "x86_64" {
		h.Arch = "amd64"
	}
	h.Memory /= 1024 * 1024
	var fs syscall.Statfs_t
	if syscall.Statfs(rt.dir, &fs) == nil {
		h.Disk = int64(fs.Bavail) * int64(fs.Bsize) / (1 << 20)
	}
	return h, nil
}
func archiveFile(path string, data []byte, mode int64) *bytes.Reader {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	w.WriteHeader(&tar.Header{Name: path, Mode: mode, Size: int64(len(data))})
	w.Write(data)
	w.Close()
	return bytes.NewReader(b.Bytes())
}
func (rt *engine) setup(ctx context.Context) error {
	if len(rt.roots) == 0 {
		for _, file := range []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/cert.pem"} {
			if data, err := os.ReadFile(file); err == nil && bytes.Contains(data, []byte("BEGIN CERTIFICATE")) {
				rt.roots = data
				break
			}
		}
		if len(rt.roots) == 0 {
			return errors.New("未找到系统 CA 证书包")
		}
	}
	b, e := os.ReadFile(rt.relay)
	if e != nil {
		return errors.New("未找到 Linux 出口服务文件")
	}
	tag := "slotdock-local/relay:" + hash(string(b))[:16]
	if _, err := run(ctx, "image", "inspect", tag); err != nil {
		if _, err = docker(ctx, archiveFile("relay", b, 0555), nil, "import", "-", tag); err != nil {
			return err
		}
	}
	rt.image = tag
	return nil
}

var resourceID = regexp.MustCompile("^[a-zA-Z0-9_-]{12,32}$")
var imageID = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

func inspect(ctx context.Context, name, field string) string {
	v, _ := run(ctx, "inspect", "-f", field, name)
	return v
}
func owned(ctx context.Context, name, id string) bool {
	return inspect(ctx, name, `{{index .Config.Labels "slotdock.instance"}}`) == id
}
func copyIn(ctx context.Context, name, path, file string, data []byte) error {
	_, e := docker(ctx, archiveFile(file, data, 0600), nil, "cp", "-", name+":"+path)
	return e
}
func (rt *engine) execute(ctx context.Context, j Job, stream streamFunc) (Result, error) {
	i := j.Instance
	var result Result
	if j.Op == "ping" {
		h, er := rt.info(ctx)
		return Result{Report: pack(h)}, er
	}
	if j.Op == "proxy" {
		p, e := j.Proxy.Pin(ctx)
		if e != nil {
			return result, e
		}
		result.IP, e = p.Check(ctx)
		return result, e
	}
	if !resourceID.MatchString(i.ID) {
		return result, errors.New("invalid instance")
	}
	app := "sd-" + i.ID
	side := app + "-exit"
	if j.Op == "identity" || j.Op == "oauth" {
		return rt.oauth(ctx, j, side)
	}
	if slices.Contains([]string{"export", "read-part", "write-part", "discard-stage"}, j.Op) {
		return rt.volume(ctx, j)
	}
	if j.Op == "proof" {
		if !owned(ctx, side, i.ID) {
			return result, problem("出口容器不存在")
		}
		v, e := run(ctx, "exec", side, "/relay", "stats")
		if e != nil {
			return result, e
		}
		result.Offset, e = strconv.Atoi(v)
		return result, e
	}
	if j.Op == "logs" {
		return rt.logSummary(ctx, i)
	}
	if j.Op == "state" {
		return runtimeState(ctx, i)
	}
	if j.Op == "call" {
		return rt.call(ctx, j, side, stream)
	}
	if j.Op == "check" {
		return probe(ctx, i.ID, side, j.Template.Path)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if j.Op == "fence" {
		return result, fencePair(ctx, i)
	}
	if !slices.Contains([]string{"deploy", "trial", "stop", "restart", "archive"}, j.Op) {
		return result, errors.New("未知节点动作")
	}
	if j.Op == "stop" || j.Op == "archive" {
		return result, fencePair(ctx, i)
	}
	if j.Op == "restart" {
		for _, k := range []string{side, app} {
			if !owned(ctx, k, i.ID) {
				return result, errors.New("需先部署实例")
			}
			if _, e := run(ctx, "start", k); e != nil {
				return result, e
			}
		}
		return awaitProbe(ctx, i.ID, side, j.Template.Path)
	}
	t := j.Template
	if err := validateTemplate(t); err != nil {
		return result, err
	}
	proxy, e := j.Proxy.Pin(ctx)
	if e != nil {
		return result, e
	}
	return rt.start(ctx, j, proxy)
}

func (rt *engine) start(ctx context.Context, j Job, proxy outbound.Proxy) (Result, error) {
	var result Result
	i, t := j.Instance, j.Template
	app := "sd-" + i.ID
	side, network := app+"-exit", app+"-net"
	if j.Op == "trial" {
		defer cleanupTrial(i.ID, app, side, network)
	}
	image := t.Image
	if imageID.MatchString(t.Digest) {
		image = t.Digest
	}
	digest, e := run(ctx, "image", "inspect", "-f", "{{.Id}}", image)
	if e != nil {
		if e = pullImage(ctx, j); e != nil {
			return result, e
		}
		digest, e = run(ctx, "image", "inspect", "-f", "{{.Id}}", t.Image)
	}
	if e != nil || !imageID.MatchString(digest) || (t.Digest != "" && digest != t.Digest) {
		return result, errors.New("镜像摘要与批准版本不同")
	}
	if t.Builtin && t.Digest == "" && j.Op != "trial" {
		return result, errors.New("内置镜像需先试运行锁定版本")
	}
	for _, v := range []string{app, side} {
		if inspect(ctx, v, "{{.Id}}") != "" {
			return result, errors.New("已有容器，请核对后启动，拒绝覆盖")
		}
	}
	label := "slotdock.instance=" + i.ID
	if _, e = run(ctx, "network", "create", "--internal", "--ipv6=false", "--label", label, "--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated", network); e != nil {
		return result, e
	}
	success := false
	defer func() {
		if !success {
			c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			stopPair(c, i.ID, app, side)
		}
	}()
	secret := random(24)
	hosts := append([]string{"api.ipify.org"}, t.Hosts...)
	if i.Auth == "oauth" && i.Provider == "codex" {
		hosts = append(hosts, "auth.openai.com", "chatgpt.com", "accounts.openai.com")
	}
	conf := outbound.Config{Proxy: proxy, Hosts: hosts, Target: fmt.Sprintf("%s:%d", app, t.Port), Secret: secret}
	if _, e = run(ctx, "create", "--name", side, "--label", label, "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "64m", "--pids-limit", "48", "-e", "SSL_CERT_FILE=/roots.pem", rt.image, "/relay"); e != nil {
		return result, e
	}
	if e = copyIn(ctx, side, "/", "roots.pem", rt.roots); e != nil {
		return result, e
	}
	if e = copyIn(ctx, side, "/", "config", []byte(pack(conf))); e != nil {
		return result, e
	}
	if _, e = run(ctx, "network", "connect", "--alias", "egress", network, side); e != nil {
		return result, e
	}
	if _, e = run(ctx, "start", side); e != nil {
		return result, e
	}
	if ip, err := run(ctx, "exec", side, "/relay", "check"); err != nil || ip != i.IP {
		return result, errors.New("实际出口与批准地址不一致")
	}
	proxyURL := "http://sd:" + secret + "@egress:3128"
	args := []string{"create", "--name", app, "--label", label, "--network", network, "--dns", "127.0.0.1", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "256", "--memory", fmt.Sprintf("%dm", i.Memory), "--cpus", fmt.Sprint(i.CPU)}
	if t.Mount != "" {
		if _, e = run(ctx, "volume", "create", "--label", label, app+"-data"); e != nil {
			return result, e
		}
		args = append(args, "--mount", "type=volume,src="+app+"-data,dst="+t.Mount)
	}
	env := []string{}
	add := func(k, v string) { env = append(env, k+"="+v) }
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		add(k, proxyURL)
	}
	if !t.Builtin {
		add("SLOTDOCK_KEY", j.Credential.Local)
		add("UPSTREAM_API_KEY", j.Credential.Upstream)
		for _, p := range t.Params {
			v := i.Values[p.Name]
			if p.Type == "secret" {
				v = j.Credential.Vars[p.Name]
			}
			add(p.Name, v)
		}
		if t.Entry != "" {
			args = append(args, "--entrypoint", t.Entry)
		}
	}
	for _, value := range env {
		if strings.ContainsAny(value, "\x00\r\n") {
			return result, problem("环境参数不可换行")
		}
	}
	args = append(args, "--env-file", "/dev/stdin", digest)
	if t.Builtin {
		args = append(args, "./CLIProxyAPI", "-config", "/CLIProxyAPI/config.yaml", "-local-model")
	} else {
		for _, arg := range t.Args {
			value, er := expandArgument(t, arg, i.Values)
			if er != nil {
				return result, er
			}
			args = append(args, value)
		}
	}
	if _, e = docker(ctx, strings.NewReader(strings.Join(env, "\n")+"\n"), nil, args...); e != nil {
		return result, e
	}
	if t.Builtin {
		if e = copyIn(ctx, app, "/CLIProxyAPI", "config.yaml", cpaConfig(i, j.Credential, proxyURL)); e != nil {
			return result, e
		}
	}
	if j.Snapshot != "" {
		if e = rt.restoreVolume(ctx, j, app); e != nil {
			return result, e
		}
	}
	if _, e = run(ctx, "start", app); e != nil {
		return result, e
	}
	if t.TTL > 0 && t.TTL <= 600 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(t.TTL)*time.Second)
		defer cancel()
	}
	result, e = awaitProbe(ctx, i.ID, side, t.Path)
	if e == nil {
		result.Report = "容器启动、健康检查、出口核验通过"
	}
	result.Digest = digest
	if e == nil && j.Op == "trial" {
		e = rt.trialCheck(ctx, j, &result)
	}
	success = e == nil
	return result, e
}
func stopPair(ctx context.Context, id string, names ...string) error {
	for _, name := range names {
		if !owned(ctx, name, id) {
			continue
		}
		if _, err := run(ctx, "stop", "-t", "10", name); err != nil {
			return err
		}
	}
	return nil
}

// Only disposable trial resources, never a persistent instance.
func cleanupTrial(id, app, side, network string) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for _, n := range []string{app, side} {
		if owned(ctx, n, id) {
			run(ctx, "rm", "-f", n)
		}
	}
	for _, v := range []struct{ typeName, name string }{{"network", network}, {"volume", app + "-data"}} {
		if val, e := run(ctx, v.typeName, "inspect", "--format", `{{index .Labels "slotdock.instance"}}`, v.name); e == nil && val == id {
			run(ctx, v.typeName, "rm", v.name)
		}
	}
}
func cpaConfig(i Item, b Secrets, proxy string) []byte {
	models := []any{}
	for _, m := range i.Models {
		models = append(models, map[string]string{"name": m, "alias": m})
	}
	provider := i.Provider
	p := map[string]any{"name": "slotdock", "keys": []any{map[string]string{"api-key": b.Upstream}}, "models": models}
	if provider == "openai-compatibility" {
		p["base-url"] = "https://api.openai.com/v1"
	}
	cfg := map[string]any{
		"config-version": 8, "server": map[string]any{"host": "", "port": 8317},
		"access":     map[string]any{"api-keys": []string{b.Local}},
		"management": map[string]any{"disable-control-panel": true},
		"oauth":      map[string]any{"auth-dir": "/root/.cli-proxy-api"},
		"api-keys":   map[string]any{provider: []any{p}},
		"requests":   map[string]any{"proxy-url": proxy},
		"routing":    map[string]any{"retry": map[string]int{"request-retry": 0}},
	}
	if b.Admin != "" {
		cfg["management"] = map[string]any{"disable-control-panel": true, "secret-key": b.Admin, "allow-remote": true}
	}
	if i.Auth == "oauth" {
		delete(cfg, "api-keys")
	}
	return []byte(pack(cfg))
}
func probe(ctx context.Context, id, side, path string) (res Result, e error) {
	if e = checkContainerIsolation(ctx, id); e != nil {
		return res, e
	}
	if !owned(ctx, side, id) || inspect(ctx, "sd-"+id, "{{.State.Running}}") != "true" {
		return res, errors.New("实例未运行")
	}
	res.IP, e = run(ctx, "exec", side, "/relay", "check")
	if e != nil {
		return res, errors.New("出口验证失败")
	}
	if path == "" {
		return res, nil
	}
	req, _ := http.NewRequest("GET", "http://instance"+path, nil)
	var buf bytes.Buffer
	req.Write(&buf)
	out, e := docker(ctx, &buf, nil, "exec", "-i", side, "/relay", "call")
	if e != nil || !strings.HasPrefix(out, "HTTP/1.1 2") {
		return res, errors.New("实例健康检查未通过")
	}
	return res, nil
}
func awaitProbe(ctx context.Context, id, side, path string) (res Result, e error) {
	for range 6 {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(800 * time.Millisecond):
		}
		res, e = probe(ctx, id, side, path)
		if e == nil {
			return res, nil
		}
	}
	return
}
