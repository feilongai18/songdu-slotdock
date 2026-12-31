// This process runs only in a dedicated network sidecar. The workload has
// no external Docker network. The controller sends requests over docker exec.
package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
)

func main() {
	var c outbound.Config
	b, e := os.ReadFile("/config")
	if e != nil || json.Unmarshal(b, &c) != nil || c.Secret == "" {
		os.Exit(2)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "stats":
			r, e := http.NewRequest("GET", "http://127.0.0.1:3128/events", nil)
			if e != nil {
				os.Exit(2)
			}
			r.Header.Set("X-Relay-Key", c.Secret)
			resp, e := (&http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}).Do(r)
			if e != nil || resp.StatusCode != 200 {
				os.Exit(3)
			}
			defer resp.Body.Close()
			io.Copy(os.Stdout, resp.Body)
		case "check":
			proxy := outbound.Proxy{Scheme: "http", Host: "127.0.0.1", Port: 3128, User: "sd", Pass: c.Secret}
			ip, e := proxy.Check(context.Background())
			if e != nil {
				os.Exit(3)
			}
			fmt.Print(ip)
		case "abort":
			if len(os.Args) != 3 || strings.ContainsAny(os.Args[2], "/.") {
				return
			}
			c, e := net.DialTimeout("unix", "/c-"+os.Args[2], time.Second)
			if e == nil {
				c.Close()
			}
			return
		case "call":
			r, e := http.ReadRequest(bufio.NewReader(os.Stdin))
			if e != nil {
				os.Exit(2)
			}
			if len(os.Args) == 3 && !strings.ContainsAny(os.Args[2], "/.") {
				listener, err := net.Listen("unix", "/c-"+os.Args[2])
				if err != nil {
					os.Exit(8)
				}
				defer listener.Close()
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				r = r.WithContext(ctx)
				go func() {
					if c, e := listener.Accept(); e == nil {
						c.Close()
						cancel()
					}
				}()
			}
			r.RequestURI = ""
			r.URL = &url.URL{Scheme: "http", Host: c.Target, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
			r.Host = c.Target
			res, e := (&http.Transport{DisableCompression: true, ResponseHeaderTimeout: 120 * time.Second}).RoundTrip(r)
			if e != nil {
				os.Exit(4)
			}
			defer res.Body.Close()
			fmt.Printf("HTTP/1.1 %d Response\r\nContent-Type: %s\r\nRetry-After: %s\r\nConnection: close\r\n\r\n", res.StatusCode, res.Header.Get("Content-Type"), res.Header.Get("Retry-After"))
			if _, err := io.Copy(os.Stdout, res.Body); err != nil {
				os.Exit(5)
			}
		}
		return
	}
	var events atomic.Int64
	server := &http.Server{Addr: ":3128", ReadHeaderTimeout: 6 * time.Second, MaxHeaderBytes: 8192, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/events" && strings.HasPrefix(r.RemoteAddr, "127.0.0.1:") && r.Header.Get("X-Relay-Key") == c.Secret {
			fmt.Fprint(w, events.Load())
			return
		}
		r.Header.Set("Authorization", r.Header.Get("Proxy-Authorization"))
		user, pw, valid := r.BasicAuth()
		host, port, err := net.SplitHostPort(r.Host)
		host = strings.ToLower(host)
		if r.Method != "CONNECT" || err != nil || !valid || user != "sd" || subtle.ConstantTimeCompare([]byte(c.Secret), []byte(pw)) != 1 || port != "443" || !slices.Contains(c.Hosts, host) {
			http.Error(w, "blocked", 403)
			return
		}
		upstream, e := c.Proxy.Connect(r.Context(), host)
		if e != nil {
			http.Error(w, "proxy unavailable", 502)
			return
		}
		defer upstream.Close()
		down, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			return
		}
		defer down.Close()
		fmt.Fprint(down, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() {
			var buf [32768]byte
			for {
				n, e := rw.Reader.Read(buf[:])
				if n > 0 {
					written, er := upstream.Write(buf[:n])
					if host != "api.ipify.org" && written > 0 {
						events.Add(1)
					}
					if er != nil {
						break
					}
				}
				if e != nil {
					break
				}
			}
			upstream.Close()
		}()
		io.Copy(down, upstream)
	})}
	if server.ListenAndServe() != nil {
		os.Exit(1)
	}
}
