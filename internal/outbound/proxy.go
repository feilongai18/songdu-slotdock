// Package outbound handles proxy connections. There is no direct transport option.
package outbound

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Proxy struct {
	Scheme, Host, User, Pass string
	Port                     int
}
type Config struct {
	Proxy  Proxy
	Hosts  []string
	Target string
	Secret string
}

func ValidHost(h string) bool {
	if h == "" || len(h) > 253 || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || strings.Contains(h, "..") {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}
func (p Proxy) URL() (*url.URL, error) {
	if p.Scheme != "http" && p.Scheme != "socks5" || !ValidHost(p.Host) || p.Port < 1 || p.Port > 65535 || len(p.User) > 255 || len(p.Pass) > 255 || p.User == "" && p.Pass != "" {
		return nil, errors.New("代理参数无效")
	}
	u := &url.URL{Scheme: p.Scheme, Host: fmt.Sprintf("%s:%d", p.Host, p.Port)}
	if p.User != "" {
		u.User = url.UserPassword(p.User, p.Pass)
	}
	return u, nil
}

// Resolve only the proxy host. Application destination names stay on the proxy.
func ProxyAddress(ip netip.Addr, port int) bool {
	ip = ip.Unmap()
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.String() == "100.100.100.200" || ip.String() == "168.63.129.16" {
		return false
	}
	if !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return true
	}
	for _, v := range strings.Split(os.Getenv("SLOTDOCK_PRIVATE_PROXIES"), ",") {
		prefix, p, ok := strings.Cut(strings.TrimSpace(v), ":")
		if !ok || p != strconv.Itoa(port) {
			continue
		}
		cidr, err := netip.ParsePrefix(prefix)
		if err == nil && cidr.Bits() >= 16 && cidr.Contains(ip) {
			return true
		}
	}
	return false
}
func (p Proxy) Pin(ctx context.Context) (Proxy, error) {
	if _, err := p.URL(); err != nil {
		return p, err
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip4", p.Host)
	if e != nil || len(ips) == 0 {
		return p, errors.New("代理域名解析失败")
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ProxyAddress(ip, p.Port) {
			return p, errors.New("代理地址不在获准范围")
		}
	}
	p.Host = ips[0].Unmap().String()
	return p, nil
}
func (p Proxy) Check(ctx context.Context) (string, error) {
	u, e := p.URL()
	if e != nil {
		return "", e
	}
	tr := &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}
	client := &http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, _ := http.NewRequestWithContext(ctx, "GET", "https://api.ipify.org", nil)
	res, e := client.Do(r)
	if e != nil {
		var cert *tls.CertificateVerificationError
		var netErr net.Error
		switch {
		case errors.As(e, &cert):
			return "", errors.New("出口 TLS 证书验证失败")
		case errors.As(e, &netErr) && netErr.Timeout():
			return "", errors.New("代理连接超时")
		case strings.Contains(strings.ToLower(e.Error()), "auth"):
			return "", errors.New("代理认证失败")
		case strings.Contains(e.Error(), "407"):
			return "", errors.New("代理认证被拒绝")
		default:
			return "", errors.New("代理连接或握手失败")
		}
	}
	defer res.Body.Close()
	v, _ := io.ReadAll(io.LimitReader(res.Body, 100))
	ip, e := netip.ParseAddr(strings.TrimSpace(string(v)))
	if e != nil || res.StatusCode != 200 || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return "", errors.New("出口探测未取得公网地址")
	}
	return ip.String(), nil
}
func (p Proxy) Connect(ctx context.Context, host string) (net.Conn, error) {
	u, e := p.URL()
	if e != nil {
		return nil, e
	}
	c, e := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", u.Host)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	c.SetDeadline(time.Now().Add(12 * time.Second))
	if !ValidHost(host) {
		return nil, errors.New("invalid host")
	}
	if p.Scheme == "http" {
		auth := ""
		if p.User != "" {
			auth = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(p.User+":"+p.Pass)) + "\r\n"
		}
		fmt.Fprintf(c, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n%s\r\n", host, host, auth)
		res, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		if e != nil || res.StatusCode != 200 {
			return nil, errors.New("CONNECT refused")
		}
	} else {
		method := byte(0)
		if p.User != "" {
			method = 2
		}
		read := func(n int) ([]byte, error) { b := make([]byte, n); _, e := io.ReadFull(c, b); return b, e }
		c.Write([]byte{5, 1, method})
		b, e := read(2)
		if e != nil || b[0] != 5 || b[1] != method {
			return nil, errors.New("SOCKS handshake")
		}
		if method == 2 {
			a := append([]byte{1, byte(len(p.User))}, p.User...)
			a = append(a, byte(len(p.Pass)))
			c.Write(append(a, p.Pass...))
			b, e = read(2)
			if e != nil || b[1] != 0 {
				return nil, errors.New("SOCKS auth")
			}
		}
		a := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
		c.Write(append(a, 1, 187))
		b, e = read(4)
		if e != nil || b[0] != 5 || b[1] != 0 {
			return nil, errors.New("SOCKS connect")
		}
		n := 4
		switch b[3] {
		case 1:
		case 4:
			n = 16
		case 3:
			b, e = read(1)
			if e != nil {
				return nil, e
			}
			n = int(b[0])
		default:
			return nil, errors.New("SOCKS address")
		}
		if _, e = read(n + 2); e != nil {
			return nil, e
		}
	}
	c.SetDeadline(time.Time{})
	ok = true
	return c, nil
}
