package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

type policy struct {
	Requests int
	Audit    int
	Enabled  bool
}

// RFC 6238 compatible 6-digit codes. The operator provisions the seed out of band.
func otpCode(secret string, tick int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(secret, "=")))
	if err != nil || len(key) < 20 {
		return ""
	}
	mac := hmac.New(sha1.New, key)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(tick))
	mac.Write(b[:])
	digest := mac.Sum(nil)
	pos := digest[len(digest)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(digest[pos:])&0x7fffffff)%1000000)
}
func (s *Center) otpOK(code string) bool {
	secret := os.Getenv("SLOTDOCK_TOTP_SECRET")
	if secret == "" {
		return true
	}
	if len(code) != 6 {
		return false
	}
	tick := time.Now().Unix() / 30
	for _, t := range []int64{tick, tick - 1, tick + 1} {
		if subtle.ConstantTimeCompare([]byte(otpCode(secret, t)), []byte(code)) != 1 {
			continue
		}
		result, e := s.db.Exec("insert into meta(id,val) values('otp_tick',?) on conflict(id) do update set val=excluded.val where cast(meta.val as integer)<cast(excluded.val as integer)", t)
		if e != nil {
			return false
		}
		n, e := result.RowsAffected()
		return e == nil && n == 1
	}
	return false
}
func (s *Center) readPolicy() policy {
	p := policy{Requests: 30, Audit: 180}
	var raw string
	if s.db.QueryRow("select val from meta where id='retention'").Scan(&raw) == nil {
		json.Unmarshal([]byte(raw), &p)
	}
	return p
}
func (s *Center) policyHandler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.readPolicy()
	if r.Method == "POST" {
		var body struct {
			Policy  policy
			Confirm bool
		}
		if decode(w, r, &body) != nil || !body.Confirm {
			fail(w, 400, "必须确认范围")
			return
		}
		v := body.Policy
		if v.Requests < 1 || v.Requests > 3650 || v.Audit < 1 || v.Audit > 3650 {
			fail(w, 400, "保留天数应在 1 至 3650")
			return
		}
		if err := s.auditIntent(Change{Action: "调整记录归档策略"}, Item{ID: "retention", Status: pack(p)}); err != nil {
			fail(w, 503, "不能写入审计")
			return
		}
		if _, err := s.db.Exec("insert or replace into meta values('retention',?)", pack(v)); err != nil {
			fail(w, 500, "无法更新设置")
			return
		}
		s.log("audit", "记录归档策略", "ok", pack(v), Item{})
		p = v
	}
	var backupAt int64
	var staleCalls, staleAudit int
	s.db.QueryRow("select coalesce(max(updated),0) from items where kind='backups' and status='ok'").Scan(&backupAt)
	s.db.QueryRow("select count(*) from items where kind='calls' and updated<?", now()-int64(p.Requests)*86400000).Scan(&staleCalls)
	s.db.QueryRow("select count(*) from items where kind='audit' and updated<?", now()-int64(p.Audit)*86400000).Scan(&staleAudit)
	respond(w, 200, map[string]any{"policy": p, "version": buildVersion, "protocol": wireVersion, "lastBackup": backupAt, "staleCalls": staleCalls, "staleAudit": staleAudit, "mfa": os.Getenv("SLOTDOCK_TOTP_SECRET") != "", "publish": s.canPublish(), "oauth": s.oauthAllowed("codex")})
}
func (s *Center) retentionQuery(kind, archive string) (string, []any) {
	if kind != "calls" && kind != "audit" {
		return "", nil
	}
	p := s.readPolicy()
	if !p.Enabled {
		return "", nil
	}
	cutoff := p.Requests
	if kind == "audit" {
		cutoff = p.Audit
	}
	cmp := ">="
	if archive == "1" {
		cmp = "<"
	}
	return " and updated" + cmp + "?", []any{now() - int64(cutoff)*86400000}
}
func (s *Center) availableModel(i Item, model string, protocols []string) bool {
	if !slicesStatus(i.Status, "ready", "running", "paused", "stopped", "isolated") || i.Mode != "api" {
		return false
	}
	for _, m := range i.Models {
		if m != model {
			continue
		}
		for _, p := range protocols {
			if hasProof(i, m, p, false) {
				return true
			}
		}
	}
	return false
}
func (s *Center) requiredAuth(r *http.Request) bool {
	if s.lab {
		return true
	}
	c, e := r.Cookie("sd_session")
	if e != nil {
		return false
	}
	t, ok := s.sessions[c.Value]
	return ok && t.After(time.Now())
}
