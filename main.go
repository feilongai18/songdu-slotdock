package main

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var ui embed.FS

func main() {
	mode := "serve"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		mode = args[0]
		args = args[1:]
	}
	f := flag.NewFlagSet(mode, flag.ExitOnError)
	f.Usage = func() {
		fmt.Fprintf(f.Output(), "Songdu SlotDock · slotdock %s [options]\n", mode)
		f.PrintDefaults()
	}
	address := f.String("listen", "127.0.0.1:8787", "address")
	dir := f.String("data", "./state", "private state directory")
	hub := f.String("center", "http://127.0.0.1:8787", "center URL")
	lab := f.Bool("lab", false, "isolated training environment, without Docker or real upstream")
	cert := f.String("cert", "", "HTTPS certificate")
	key := f.String("key", "", "HTTPS key")
	relay := f.String("relay", "./slotdock-relay", "path to Linux relay matching the Docker host architecture")
	snapshot := f.String("snapshot", "", "encrypted backup ID")
	out := f.String("out", "", "new restore target")
	candidate := f.String("candidate", "", "approved local agent binary")
	sum := f.String("sha256", "", "expected digest")
	f.Parse(args)
	if mode == "protocol" {
		fmt.Println(wireVersion)
		return
	}
	if mode == "restore" {
		if e := restoreBackup(*dir, *snapshot, *out); e != nil {
			log.Fatal(e)
		}
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if mode == "supervise-agent" {
		if err := supervise(ctx, *dir, *hub, *relay, *candidate, *sum); err != nil {
			log.Fatal(err)
		}
		return
	}
	if mode == "agent" {
		if err := agent(ctx, *dir, *hub, *relay); err != nil {
			if errors.Is(err, errSwitch) {
				os.Exit(75)
			}
			if errors.Is(err, errRotate) {
				os.Exit(76)
			}
			log.Fatal(err)
		}
		return
	}
	if mode != "serve" {
		log.Fatal("use serve or agent")
	}
	host, _, err := net.SplitHostPort(*address)
	if err != nil {
		log.Fatal(err)
	}
	if !loop(host) && (*lab || *key == "" || *cert == "") {
		log.Fatal("远端访问要求 HTTPS，演练仅限回环地址")
	}
	if *lab {
		*dir = filepath.Join(*dir, "lab")
	} else {
		*dir = filepath.Join(*dir, "center")
	}
	s, err := openCenter(*dir, *lab)
	if err != nil {
		log.Fatal(err)
	}
	defer s.db.Close()
	if *lab {
		s.seed()
	}
	go s.monitor(ctx)
	go s.periodic(ctx)
	server := &http.Server{TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert}, Addr: *address, Handler: s.routes(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 70 * time.Second, MaxHeaderBytes: 64 << 10}
	go func() { <-ctx.Done(); server.Close() }()
	if *cert != "" {
		log.Printf("Songdu SlotDock https://%s", *address)
		err = server.ListenAndServeTLS(*cert, *key)
	} else {
		log.Printf("Songdu SlotDock http://%s", *address)
		err = server.ListenAndServe()
	}
	if !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
func loop(h string) bool { return h == "localhost" || net.ParseIP(h).IsLoopback() }
func respond(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]any{"error": map[string]string{"message": msg, "type": "slotdock_error"}})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("需要 JSON")
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v)
}
func (s *Center) routes() http.Handler {
	m := http.NewServeMux()
	dir, _ := fs.Sub(ui, "web")
	m.Handle("GET /", http.FileServer(http.FS(dir)))
	m.HandleFunc("GET /console/settings", s.admin(s.policyHandler))
	m.HandleFunc("POST /console/settings", s.admin(s.policyHandler))
	m.HandleFunc("GET /console/session", s.session)
	m.HandleFunc("POST /console/session", s.session)
	m.HandleFunc("POST /console/logout", s.logout)
	m.HandleFunc("POST /node/join", s.join)
	m.HandleFunc("POST /node/rotate", s.rotateCert)
	m.HandleFunc("POST /node/pulse", s.pulse)
	m.HandleFunc("GET /node/link", s.link)
	m.HandleFunc("GET /console/overview", s.admin(s.overview))
	m.HandleFunc("GET /console/list/{kind}", s.admin(s.list))
	m.HandleFunc("POST /console/change", s.admin(s.change))
	s.installV1(m)
	m.HandleFunc("GET /v1/models", s.gateway)
	for _, p := range protocols {
		m.HandleFunc("POST "+p, s.gateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if r.TLS == nil || s.lab {
			h, _, e := net.SplitHostPort(r.Host)
			if e != nil {
				h = r.Host
			}
			if !loop(h) {
				fail(w, 403, "仅允许本地访问")
				return
			}
		}
		if o := r.Header.Get("Origin"); o != "" && strings.HasPrefix(r.URL.Path, "/console/") {
			u, e := url.Parse(o)
			if e != nil || u.Host != r.Host || (r.TLS != nil && u.Scheme != "https") {
				fail(w, 403, "来源不匹配")
				return
			}
		}
		m.ServeHTTP(w, r)
	})
}
func (s *Center) signed(r *http.Request) bool {
	if s.lab {
		return true
	}
	c, e := r.Cookie("sd_session")
	if e != nil {
		return false
	}
	until, ok := s.sessions[c.Value]
	if ok && time.Now().Before(until) {
		if r.Header.Get("X-SlotDock-Poll") != "1" {
			s.sessions[c.Value] = time.Now().Add(30 * time.Minute)
		}
		return true
	}
	return false
}
func (s *Center) admin(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		ok := s.signed(r)
		s.mu.Unlock()
		if !ok {
			fail(w, 401, "请登录管理后台")
			return
		}
		if r.Method == "POST" && r.Header.Get("X-SlotDock") != "1" {
			fail(w, 403, "缺少请求校验")
			return
		}
		fn(w, r)
	}
}
func (s *Center) logout(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, e := r.Cookie("sd_session"); e == nil {
		delete(s.sessions, c.Value)
	}
	respond(w, 200, map[string]any{"lab": s.lab})
}
func (s *Center) session(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pass string
	err := s.db.QueryRow("select val from meta where id='admin'").Scan(&pass)
	if r.Method == "POST" && !s.lab {
		var a struct{ Password, OTP string }
		if decode(w, r, &a) != nil || len(a.Password) < 12 || len(a.Password) > 72 {
			fail(w, 400, "请输入 12 至 72 字节的管理密码")
			return
		}
		if s.attempts >= 6 && time.Since(s.lastAttempt) < time.Minute {
			fail(w, 429, "尝试次数过多，请稍后再试")
			return
		}
		if !s.otpOK(a.OTP) {
			s.attempts++
			s.lastAttempt = time.Now()
			fail(w, 401, "登录校验失败")
			return
		}
		if pass == "" && err != nil {
			h, _, _ := net.SplitHostPort(r.RemoteAddr)
			if !loop(h) {
				fail(w, 403, "请先在服务器本地初始化密码")
				return
			}
			b, e := bcrypt.GenerateFromPassword([]byte(a.Password), 12)
			if e != nil {
				fail(w, 500, "无法保存密码")
				return
			}
			if _, e = s.db.Exec("insert into meta values ('admin',?)", string(b)); e != nil {
				fail(w, 409, "请重新登录")
				return
			}
		} else if bcrypt.CompareHashAndPassword([]byte(pass), []byte(a.Password)) != nil {
			s.attempts++
			s.lastAttempt = time.Now()
			fail(w, 401, "登录失败")
			return
		}
		s.attempts = 0
		t := random(32)
		s.sessions[t] = time.Now().Add(30 * time.Minute)
		http.SetCookie(w, &http.Cookie{Name: "sd_session", Value: t, Path: "/console", Secure: r.TLS != nil, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		respond(w, 200, map[string]any{"signed": true})
		return
	}
	respond(w, 200, map[string]any{"lab": s.lab, "signed": s.signed(r), "setup": pass == "" && !s.lab, "mfa": os.Getenv("SLOTDOCK_TOTP_SECRET") != ""})
}

func problem(format string, v ...any) error { return fmt.Errorf(format, v...) }
