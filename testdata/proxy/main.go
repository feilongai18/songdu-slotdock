// Disposable CONNECT endpoint for the offline Docker integration test.
// Serves a fixed synthetic exit address. It does not dial any external host.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "check-isolation" {
		checkIsolation()
		return
	}
	if secret := os.Getenv("SLOTDOCK_KEY"); secret != "" {
		if os.Getenv("MAKE_MARKER") == "1" {
			if err := os.WriteFile("/data/marker", []byte("slotdock-proof"), 0600); err != nil {
				panic(err)
			}
		}
		var checker *http.Client
		if raw := os.Getenv("MOCK_ROOT"); raw != "" {
			ca, e := base64.StdEncoding.DecodeString(raw)
			if e != nil {
				panic(e)
			}
			trust := x509.NewCertPool()
			trust.AppendCertsFromPEM(ca)
			checker = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: trust}}}
			if c, err := net.DialTimeout("tcp", os.Getenv("MOCK_FORBIDDEN")+":8123", time.Second); err == nil {
				c.Close()
				panic("unexpected direct route to the controlled test proxy")
			}
		}
		http.ListenAndServe(":9000", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ready" {
				fmt.Fprint(w, "ok")
				return
			}
			if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+secret {
				w.WriteHeader(403)
				return
			}
			if checker != nil {
				res, err := checker.Get("https://model.example/mock")
				if err != nil {
					w.WriteHeader(502)
					return
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					w.WriteHeader(502)
					return
				}
			}
			buf, _ := io.ReadAll(r.Body)
			const reply = `{"id":"mock-docker","choices":[{"message":{"role":"assistant","content":"docker-ok"}}],"usage":{"total_tokens":15}}`
			if strings.Contains(string(buf), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", reply)
				w.(http.Flusher).Flush()
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, reply)
		}))
		return
	}
	cert, err := tls.LoadX509KeyPair("/fixture.crt", "/fixture.key")
	if err != nil {
		panic(err)
	}
	go serveSocks(cert)
	http.ListenAndServe(":8123", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "api.ipify.org:443" && r.Host != "model.example:443" {
			w.WriteHeader(403)
			return
		}
		c, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "HTTP/1.1 200 OK\r\n\r\n")
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
		defer tc.Close()
		if tc.Handshake() != nil {
			return
		}
		var b [4096]byte
		tc.Read(b[:])
		fmt.Fprint(tc, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 12\r\n\r\n203.0.113.10")
	}))
}
