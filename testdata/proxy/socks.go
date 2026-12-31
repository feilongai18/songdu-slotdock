package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

func serveSocks(cert tls.Certificate) {
	l, e := net.Listen("tcp", ":8124")
	if e != nil {
		panic(e)
	}
	for {
		sock, e := l.Accept()
		if e != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			c.SetDeadline(time.Now().Add(10 * time.Second))
			read := func(n int) string {
				b := make([]byte, n)
				if _, e := io.ReadFull(c, b); e != nil {
					return ""
				}
				return string(b)
			}
			if read(3) != "\x05\x01\x02" {
				return
			}
			c.Write([]byte{5, 2})
			if read(1) != "\x01" {
				return
			}
			field := func() string {
				s := read(1)
				if s == "" {
					return ""
				}
				return read(int(s[0]))
			}
			if field() != "sd" || field() != "fixture" {
				c.Write([]byte{1, 1})
				return
			}
			c.Write([]byte{1, 0})
			if read(4) != "\x05\x01\x00\x03" {
				return
			}
			host := field()
			if host != "api.ipify.org" && host != "model.example" || read(2) != "\x01\xbb" {
				return
			}
			c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
			defer tc.Close()
			var b [4096]byte
			n, e := tc.Read(b[:])
			if e != nil || !strings.HasPrefix(string(b[:n]), "GET ") {
				return
			}
			fmt.Fprint(tc, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 12\r\n\r\n203.0.113.10")
		}(sock)
	}
}
