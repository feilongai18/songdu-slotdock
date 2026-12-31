package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Enrollment pins the client's public key to its unique invitation. TLS
// proves possession on every HTTPS request. The node also verifies the server.
func nodeCertificate(dir, file string) (tls.Certificate, error) {
	path := filepath.Join(dir, file)
	if _, e := os.Stat(path); os.IsNotExist(e) {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return tls.Certificate{}, e
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "Songdu SlotDock agent"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(90 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		der, e := x509.CreateCertificate(rand.Reader, template, template, pub, key)
		if e != nil {
			return tls.Certificate{}, e
		}
		raw, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return tls.Certificate{}, e
		}
		body := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})...)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return tls.Certificate{}, e
		}
		_, e = f.Write(body)
		f.Close()
		if e != nil {
			return tls.Certificate{}, e
		}
	}
	return tls.LoadX509KeyPair(path, path)
}
func pin(r *http.Request) (string, int64) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		return "", 0
	}
	c := r.TLS.PeerCertificates[0]
	if time.Now().Before(c.NotBefore) || time.Now().After(c.NotAfter) {
		return "", 0
	}
	return hash(string(c.RawSubjectPublicKeyInfo)), c.NotAfter.UnixMilli()
}
func (s *Center) rotateCert(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, b, ok := s.nodeAuth(r)
	var msg struct{ Certificate []byte }
	if !ok || r.TLS == nil || !n.Auto || decode(w, r, &msg) != nil {
		fail(w, 403, "请先批准证书更新")
		return
	}
	cert, e := x509.ParseCertificate(msg.Certificate)
	if e != nil || cert.NotAfter.Before(time.Now()) || cert.NotBefore.After(time.Now()) {
		fail(w, 400, "证书无效")
		return
	}
	b.ClusterCert = hash(string(cert.RawSubjectPublicKeyInfo))
	n.Identity = b.ClusterCert[:16]
	n.Expires = cert.NotAfter.UnixMilli()
	n.Auto = false
	if s.save(n, b) != nil {
		fail(w, 500, "更新失败")
		return
	}
	s.log("audit", "轮换节点证书", "ok", n.Name, n)
	respond(w, 200, n)
}

type first struct {
	out Result
	err error
}
type channel struct {
	conn   *websocket.Conn
	answer chan first
	start  chan struct{}
	closed chan struct{}
	pin    string
}

func (s *Center) hold(c *channel, id string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	go func() {
		var r Result
		err := wsjson.Read(context.Background(), c.conn, &r)
		c.answer <- first{r, err}
		if err != nil {
			close(c.closed)
		}
	}()
	for {
		select {
		case <-c.start:
			return
		case <-c.closed:
			return
		case <-ticker.C:
			ping, stop := context.WithTimeout(ctx, 6*time.Second)
			err := c.conn.Ping(ping)
			stop()
			if err != nil {
				c.conn.CloseNow()
				return
			}
		}
	}
}
func (s *Center) getChannel(ctx context.Context, pool chan *channel, identity string) (*channel, error) {
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		select {
		case p := <-pool:
			select {
			case <-p.closed:
				continue
			default:
			}
			if p.pin != identity {
				p.conn.CloseNow()
				continue
			}
			close(p.start)
			return p, nil
		case <-timer.C:
			return nil, problem("没有可用节点通道")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
func (s *Center) hasChannel(n Item) bool {
	if s.lab || s.tests != nil {
		return true
	}
	pool := s.links[n.ID]
	for count := len(pool); count > 0; count-- {
		select {
		case p := <-pool:
			select {
			case <-p.closed:
				continue
			default:
			}
			select {
			case pool <- p:
				return true
			default:
				p.conn.CloseNow()
				return true
			}
		default:
			return false
		}
	}
	return false
}
