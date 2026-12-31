package outbound

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
)

func TestConnect(t *testing.T) {
	if os.Getenv("SD_SOCKET_TEST") != "1" {
		t.Skip("requires loopback")
	}
	for _, kind := range []string{"http", "socks5"} {
		t.Run(kind, func(t *testing.T) {
			server, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer server.Close()
			p := Proxy{Scheme: kind, Host: "127.0.0.1", Port: server.Addr().(*net.TCPAddr).Port, User: "a", Pass: "b"}
			go func() {
				c, e := server.Accept()
				if e != nil {
					return
				}
				defer c.Close()
				want := func(b []byte) bool {
					buf := make([]byte, len(b))
					_, err := io.ReadFull(c, buf)
					return err == nil && bytes.Equal(buf, b)
				}
				if kind == "http" {
					req, e := http.ReadRequest(bufio.NewReader(c))
					if e != nil || req.Method != "CONNECT" || req.Host != "model.example:443" || req.Header.Get("Proxy-Authorization") != "Basic YTpi" {
						return
					}
					fmt.Fprint(c, "HTTP/1.1 200 OK\r\n\r\n")
				} else {
					if !want([]byte{5, 1, 2}) {
						return
					}
					c.Write([]byte{5, 2})
					if !want([]byte{1, 1, 'a', 1, 'b'}) {
						return
					}
					c.Write([]byte{1, 0})
					if !want(append(append([]byte{5, 1, 0, 3, 13}, "model.example"...), 1, 187)) {
						return
					}
					c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
				}
				if want([]byte("ping")) {
					fmt.Fprint(c, "pong")
				}
			}()
			conn, e := p.Connect(t.Context(), "model.example")
			if e != nil {
				t.Fatal(e)
			}
			defer conn.Close()
			fmt.Fprint(conn, "ping")
			out, _ := io.ReadAll(conn)
			if string(out) != "pong" {
				t.Fatal("relay error")
			}
		})
	}
}
func TestNoLocalOrDirect(t *testing.T) {
	for _, p := range []Proxy{{Scheme: "direct", Host: "example.org", Port: 443}, {Scheme: "http", Host: "127.0.0.1", Port: 80}, {Scheme: "socks5", Host: "169.254.169.254", Port: 80}} {
		if _, e := p.Pin(t.Context()); e == nil {
			t.Fatal("not blocked")
		}
	}
}

func TestWrongProxyPassword(t *testing.T) {
	if os.Getenv("SD_SOCKET_TEST") != "1" {
		t.Skip("requires loopback")
	}
	for _, kind := range []string{"http", "socks5"} {
		t.Run(kind, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan bool, 1)
			go func() {
				conn, e := listener.Accept()
				if e != nil {
					done <- false
					return
				}
				defer conn.Close()
				if kind == "http" {
					req, er := http.ReadRequest(bufio.NewReader(conn))
					if er != nil || req.Header.Get("Proxy-Authorization") == "" {
						done <- false
						return
					}
					fmt.Fprint(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
				} else {
					buf := make([]byte, 3)
					if _, er := io.ReadFull(conn, buf); er != nil {
						done <- false
						return
					}
					conn.Write([]byte{5, 2})
					if _, er := io.ReadFull(conn, make([]byte, 5)); er != nil {
						done <- false
						return
					}
					conn.Write([]byte{1, 1})
				}
				done <- true
			}()
			p := Proxy{Scheme: kind, Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "a", Pass: "b"}
			c, e := p.Connect(t.Context(), "model.example")
			if e == nil {
				c.Close()
				t.Fatal("rejected credentials accepted")
			}
			if !<-done {
				t.Fatal("auth exchange not performed")
			}
		})
	}
}
