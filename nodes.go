package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type Job struct {
	RequestID, Snapshot, Checksum, Method, Query, Dst, TaskID, Registry, Username, RegistrySecret string
	Part                                                                                          int
	Op                                                                                            string
	Instance, Template                                                                            Item
	Credential                                                                                    Secrets
	Proxy                                                                                         outbound.Proxy
	Path, Version, Beta                                                                           string
	Body                                                                                          []byte
}
type Result struct {
	Retry                    string
	Data                     []byte
	Offset                   int
	Report                   string
	Err, IP, Digest, Content string
	Code                     int
}
type heartbeat struct {
	Version, Protocol, Offer, Build string
	Rollback                        bool
	Arch                            string
	CPU, Memory                     int
	Disk                            int64
}
type streamFunc func(Result, []byte) error

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}
func (s *Center) join(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var a struct {
		Token string
		Info  heartbeat
	}
	if s.lab || decode(w, r, &a) != nil || len(a.Token) < 32 {
		fail(w, 403, "登记失败")
		return
	}
	n, _, e := s.byHash(bearer(r))
	if e != nil || n.Kind != "nodes" || n.Status != "invited" || n.Expires < now() {
		fail(w, 403, "登记凭证无效")
		return
	}
	n.Arch = a.Info.Arch
	n.Memory = a.Info.Memory
	n.CPU = a.Info.CPU
	n.Disk = a.Info.Disk
	n.Status = "pending"
	n.Seen = now()
	n.Mask = hash(a.Token)[:12]
	identity, until := pin(r)
	if r.TLS != nil && identity == "" {
		fail(w, 403, "缺少节点证书")
		return
	}
	if identity != "" {
		n.Identity = identity[:16]
		n.Expires = until
	} else {
		n.Expires = 0
	}
	if s.save(n, Secrets{Hash: hash(a.Token), ClusterCert: identity}) != nil {
		fail(w, 409, "节点冲突")
		return
	}
	s.log("audit", "节点等待确认", "ok", n.Name, n)
	respond(w, 200, n)
}
func (s *Center) nodeAuth(r *http.Request) (Item, Secrets, bool) {
	n, b, e := s.byHash(bearer(r))
	fp, _ := pin(r)
	return n, b, !s.lab && fp == b.ClusterCert && (r.TLS == nil || fp != "") && e == nil && n.Kind == "nodes" && n.Status != "retired" && n.Status != "invited"
}
func (s *Center) pulse(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, b, ok := s.nodeAuth(r)
	var h heartbeat
	if !ok || decode(w, r, &h) != nil || h.Arch != n.Arch {
		fail(w, 403, "节点未认证")
		return
	}
	if h.Protocol != "" && h.Protocol != wireVersion {
		fail(w, 409, "节点版本不兼容")
		return
	}
	s.observeRelease(&n, h)
	n.Seen = now()
	n.CPU = h.CPU
	n.Disk = h.Disk
	n.Memory = h.Memory
	if s.save(n, b) != nil {
		fail(w, 500, "保存心跳失败")
		return
	}
	respond(w, 200, n)
}
func (s *Center) link(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n, _, ok := s.nodeAuth(r)
	if !ok || n.Status == "pending" {
		s.mu.Unlock()
		fail(w, 403, "节点未批准")
		return
	}
	pool := s.links[n.ID]
	if pool == nil {
		pool = make(chan *channel, 32)
		s.links[n.ID] = pool
	}
	s.mu.Unlock()
	c, e := websocket.Accept(w, r, nil)
	if e != nil {
		return
	}
	c.SetReadLimit(24 << 20)
	fp, _ := pin(r)
	p := &channel{conn: c, answer: make(chan first, 1), start: make(chan struct{}), closed: make(chan struct{}), pin: fp}
	select {
	case pool <- p:
		go s.hold(p, n.ID)
	default:
		c.CloseNow()
	}
}
func (s *Center) live(n Item) bool {
	return n.Kind == "nodes" && (n.Status == "online" || n.Status == "locked") && (s.lab || now()-n.Seen <= 30000)
}
func (s *Center) rpc(ctx context.Context, node string, j Job, stream streamFunc) (Result, error) {
	if s.tests != nil {
		return s.tests(ctx, node, j, stream)
	}
	if j.Instance.Runtime != "" {
		j.Instance.ID = j.Instance.Runtime
	}
	if s.lab {
		return labCall(ctx, j, stream)
	}
	s.mu.Lock()
	n, identity, _ := s.get(node)
	pool := s.links[node]
	s.mu.Unlock()
	if !s.live(n) && !(n.Status == "maintenance" && (slices.Contains([]string{"stop", "archive", "check", "export", "read-part", "discard-stage", "state", "fence", "restart", "logs"}, j.Op))) {
		return Result{}, errors.New("节点不在线")
	}
	p, err := s.getChannel(ctx, pool, identity.ClusterCert)
	if err != nil {
		return Result{}, err
	}
	c := p.conn
	defer c.CloseNow()
	if e := wsjson.Write(ctx, c, j); e != nil {
		return Result{}, errors.New("节点写入失败")
	}
	var out Result
	select {
	case v := <-p.answer:
		if v.err != nil {
			return out, errors.New("节点未返回结果")
		}
		out = v.out
	case <-ctx.Done():
		return out, ctx.Err()
	}
	if out.Err != "" {
		return out, errors.New(out.Err)
	}
	if j.Op == "call" {
		for {
			typ, b, e := c.Read(ctx)
			if e != nil {
				return out, errors.New("节点流中断")
			}
			if typ == websocket.MessageText {
				if string(b) != "done" {
					return out, errors.New("上游中断")
				}
				break
			}
			if e = stream(out, b); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}
func agent(ctx context.Context, dir, hub, relay string) error {
	hub = strings.TrimSuffix(hub, "/")
	u, e := url.Parse(hub)
	if e != nil || u.User != nil || u.Host == "" || !(u.Scheme == "https" || u.Scheme == "http" && loop(u.Hostname())) {
		return errors.New("节点仅连接 HTTPS 中心或本地回环地址")
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	rt := &engine{relay: relay, dir: dir}
	h, e := rt.info(ctx)
	if e != nil {
		return e
	}
	if e = rt.setup(ctx); e != nil {
		return e
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if u.Scheme == "https" {
		pair, err := nodeCertificate(dir, "client.pem")
		if err != nil {
			return err
		}
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}}
		log.Printf("节点证书指纹 %s", hash(string(pair.Leaf.RawSubjectPublicKeyInfo))[:16])
	}
	rt.transport = transport
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(path, key string, obj any) (n Item, e error) {
		req, e := http.NewRequestWithContext(ctx, "POST", hub+"/node/"+path, bytes.NewBufferString(pack(obj)))
		if e != nil {
			return n, e
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, e := client.Do(req)
		if e != nil {
			return n, e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return n, problem("中心拒绝节点请求 (%d)", res.StatusCode)
		}
		e = json.NewDecoder(res.Body).Decode(&n)
		return
	}
	f := filepath.Join(dir, "node.key")
	b, err := os.ReadFile(f)
	token := string(b)
	if os.IsNotExist(err) {
		invite := os.Getenv("SLOTDOCK_JOIN")
		if invite == "" {
			return errors.New("首次登记需要 SLOTDOCK_JOIN")
		}
		token = random(32)
		if _, e = send("join", invite, map[string]any{"Token": token, "Info": h}); e != nil {
			return e
		}
		if e = os.WriteFile(f, []byte(token), 0600); e != nil {
			return e
		}
	} else if err != nil {
		return err
	}
	log.Printf("请在后台核对节点指纹 %s", hash(token)[:12])
	running := false
	for ctx.Err() == nil {
		h, e = rt.info(ctx)
		if e == nil {
			h.Version = buildVersion
			h.Protocol = wireVersion
			h.Offer = os.Getenv("SD_OFFER")
			h.Build = os.Getenv("SD_RUNNING")
			h.Rollback = os.Getenv("SD_ROLLBACK") == "true"
			n, err := send("pulse", token, h)
			if err == nil && n.Stage == "升级中" && h.Offer != "" && h.Offer == n.Ticket {
				return errSwitch
			}
			if err == nil && h.Build != "" && n.Stage == "升级成功" && n.Ticket == h.Build && os.Getenv("SD_READY") != "" {
				if e := os.WriteFile(os.Getenv("SD_READY"), []byte(h.Build), 0600); e != nil {
					return e
				}
				os.Unsetenv("SD_READY")
			}
			if err == nil && n.Auto && u.Scheme == "https" {
				newPair, er := nodeCertificate(dir, "next.pem")
				if er != nil {
					return er
				}
				if _, er = send("rotate", token, map[string]any{"Certificate": newPair.Certificate[0]}); er != nil {
					return er
				}
				if er = os.Rename(filepath.Join(dir, "next.pem"), filepath.Join(dir, "client.pem")); er != nil {
					return er
				}
				if os.Getenv("SD_READY") != "" {
					return errRotate
				}
				log.Print("新节点证书已生效，请重启节点服务")
				return nil
			}
			if err == nil && n.Status != "pending" && !running {
				running = true
				for range 12 {
					go agentLink(ctx, rt, "ws"+strings.TrimPrefix(hub, "http")+"/node/link", token)
				}
				log.Printf("节点 %s 已连接", n.ID)
			} else if err != nil {
				log.Print(err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(8 * time.Second):
		}
	}
	return nil
}
func agentLink(ctx context.Context, rt *engine, endpoint, token string) {
	for ctx.Err() == nil {
		conn, _, e := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: &http.Client{Transport: rt.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}}})
		if e != nil {
			time.Sleep(3 * time.Second)
			continue
		}
		processJob(ctx, rt, conn)
	}
}
func processJob(ctx context.Context, rt *engine, c *websocket.Conn) {
	defer c.CloseNow()
	c.SetReadLimit(24 << 20)
	var job Job
	if wsjson.Read(ctx, c, &job) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	go func() { _, _, _ = c.Read(ctx); cancel() }()
	started := false
	send := func(res Result, b []byte) error {
		if !started {
			started = true
			if err := wsjson.Write(ctx, c, res); err != nil {
				return err
			}
		}
		return c.Write(ctx, websocket.MessageBinary, b)
	}
	res, e := rt.dispatch(ctx, job, send)
	if !started {
		if e != nil {
			res.Err = e.Error()
		}
		wsjson.Write(ctx, c, res)
	} else {
		marker := "done"
		if e != nil {
			marker = "interrupted"
		}
		c.Write(ctx, websocket.MessageText, []byte(marker))
	}
}
func sendBody(r io.Reader, res Result, stream streamFunc) error {
	b := make([]byte, 16384)
	for {
		n, e := r.Read(b)
		if n > 0 {
			if x := stream(res, b[:n]); x != nil {
				return x
			}
		}
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return fmt.Errorf("读取上游失败")
		}
	}
}
