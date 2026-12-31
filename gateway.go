package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

type payload struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Tools    []json.RawMessage
	Previous string `json:"previous_response_id"`
}

func (s *Center) candidates(key Item) (items []Item) {
	target, _, err := s.get(key.Target)
	if err != nil {
		return
	}
	if target.Kind == "instances" {
		return []Item{target}
	}
	if target.Kind != "groups" || target.Status != "active" {
		return
	}
	for _, id := range target.Members {
		i, _, err := s.get(id)
		if err == nil && i.Kind == "instances" {
			items = append(items, i)
		}
	}
	return
}
func binder(k, kind, v string) string {
	if v == "" {
		return ""
	}
	return hash(k + "\x00" + kind + "\x00" + v)
}
func (s *Center) binding(token string) (string, bool) {
	if token == "" {
		return "", true
	}
	var dest string
	var exp int64
	e := s.db.QueryRow("select target,expires from bindings where token=?", token).Scan(&dest, &exp)
	if e != nil {
		return "", false
	}
	return dest, exp >= now()
}
func (s *Center) selectInstance(key Item, m payload, session, path string) (Item, int, string) {
	a := binder(key.ID, "session", session)
	b := binder(key.ID, "response", m.Previous)
	id, valid := s.binding(a)
	if id != "" && !valid {
		return Item{}, 409, "会话已过期，请使用新编号"
	}
	if b != "" {
		prev, ok := s.binding(b)
		if !ok || id != "" && id != prev {
			return Item{}, 409, "历史响应归属不匹配"
		}
		id = prev
	}
	if s.active[key.ID] >= key.Limit {
		return Item{}, 429, "密钥并发已满"
	}
	var selected []Item
	ratio := 2.0
	seen := false
	busy := false
	for _, i := range s.candidates(key) {
		if !permits(i, m.Model) {
			continue
		}
		if id != "" && i.ID != id {
			continue
		}
		seen = true
		if (len(m.Tools) > 0 && len(i.Proof) > 0 && i.Proof[proofKey(m.Model, path, false)+" tools"] != "ok") || !hasProof(i, m.Model, path, m.Stream) || !s.ready(i) || !slices.Contains(i.Models, m.Model) || !slices.Contains(i.Protocols, path) {
			continue
		}
		if s.active[i.ID] >= i.Limit {
			busy = true
			continue
		}
		if s.modelLimit(i.ID, m.Model) > now() {
			busy = true
			continue
		}
		score := float64(s.active[i.ID]) / float64(i.Limit)
		if score < ratio {
			selected = nil
			ratio = score
		}
		if score == ratio {
			selected = append(selected, i)
		}
	}
	if len(selected) == 0 {
		if id != "" && !seen {
			return Item{}, 409, "会话绑定已失效"
		}
		if busy {
			return Item{}, 429, "实例并发已满"
		}
		return Item{}, 503, "无可用的授权实例"
	}
	i := selected[s.seq%len(selected)]
	s.seq++
	if a != "" {
		_, err := s.db.Exec("insert into bindings values(?,?,?) on conflict(token) do update set expires=excluded.expires", a, i.ID, now()+3600000)
		if err != nil {
			return Item{}, 503, "无法确认会话归属"
		}
	}
	return i, 0, ""
}
func (s *Center) gateway(w http.ResponseWriter, r *http.Request) {
	started := now()
	id := random(12)
	w.Header().Set("X-Request-ID", id)
	token := bearer(r)
	x := r.Header.Get("x-api-key")
	if x != "" && token != "" && x != token {
		s.rejectModel(w, r.URL.Path, id, 400, "密钥冲突")
		return
	}
	if token == "" {
		token = x
	}
	var body []byte
	var q payload
	if r.Method == "POST" {
		var e error
		body, e = io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if e != nil {
			s.rejectModel(w, r.URL.Path, id, 413, "请求过大")
			return
		}
		if json.Unmarshal(body, &q) != nil || q.Model == "" {
			s.rejectModel(w, r.URL.Path, id, 400, "请指定模型")
			return
		}
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.mu.Lock()
	key, _, e := s.lookupKey(token)
	logItem := newItem("calls", q.Model, "error")
	logItem.ID = id
	logItem.Path = r.URL.Path
	reject := func(code int, msg string) {
		logItem.Code = code
		logItem.Note = msg
		logItem.Name = "拒绝请求"
		logItem.Started = started
		logItem.Owner = key.ID
		logItem.Status = "denied"
		s.save(logItem, Secrets{})
		s.mu.Unlock()
		s.rejectModel(w, r.URL.Path, id, code, msg)
	}
	if e != nil || key.Kind != "keys" || key.Status != "active" || key.Expires > 0 && key.Expires <= now() {
		reject(401, "调用密钥无效")
		return
	}
	logItem.Mask = key.Mask
	logItem.Label = key.Name
	if r.Method == "GET" {
		data := []any{}
		for _, m := range key.Models {
			for _, i := range s.candidates(key) {
				approved := false
				for _, route := range key.Protocols {
					if slices.Contains(i.Protocols, route) && hasProof(i, m, route, false) {
						approved = true
						break
					}
				}
				if permits(i, m) && approved && i.Status != "archived" && slices.Contains(i.Models, m) {
					data = append(data, map[string]any{"id": m, "object": "model", "owned_by": "slotdock"})
					break
				}
			}
		}
		s.mu.Unlock()
		respond(w, 200, map[string]any{"object": "list", "data": data})
		return
	}
	if len(r.Header.Get("X-Session-ID")) > 256 || len(q.Previous) > 512 {
		reject(400, "会话标识过长")
		return
	}
	if !slices.Contains(key.Models, q.Model) || !slices.Contains(key.Protocols, r.URL.Path) {
		reject(403, "模型或协议未授权")
		return
	}
	if !s.keyScope(key, q, r.URL.Path) {
		reject(403, "模型能力已停用或不在授权范围")
		return
	}
	i, code, msg := s.selectInstance(key, q, r.Header.Get("X-Session-ID"), r.URL.Path)
	if code > 0 {
		reject(code, msg)
		return
	}
	_, b, e := s.get(i.ID)
	if e != nil {
		reject(503, "实例凭证不可读")
		return
	}
	for _, k := range []string{i.ID, key.ID} {
		s.active[k]++
		if s.cancels[k] == nil {
			s.cancels[k] = map[string]context.CancelFunc{}
		}
		s.cancels[k][id] = cancel
	}
	s.mu.Unlock()
	var response bytes.Buffer
	sent := false
	logItem.Target = i.ID
	logItem.Node = i.Node
	logItem.Template = i.Template
	logItem.Proxy = i.Proxy
	logItem.IP = i.IP
	logItem.Digest = i.Digest
	logItem.Generation = i.Generation
	logItem.Runtime = i.Runtime
	logItem.Started = started
	logItem.Checked = i.Checked
	logItem.Owner = key.ID
	logItem.Version = i.Version
	logItem.Route = "固定实例"
	if key.Target != i.ID {
		logItem.Route = "授权分组"
	}
	if q.Previous != "" || r.Header.Get("X-Session-ID") != "" {
		logItem.Route += " · 会话绑定"
	}
	logItem.Label = i.Name + " · " + key.Name
	job := Job{Op: "call", Instance: i, Credential: Secrets{Local: b.Local}, Body: body, Path: r.URL.Path, Version: r.Header.Get("anthropic-version"), Beta: r.Header.Get("anthropic-beta")}
	var flow streamState
	var tail []byte
	record := func(raw []byte) { s.accountEvent(&logItem, raw, key.ID) }
	outStream := func(head Result, chunk []byte) error {
		if head.Code/100 != 2 {
			return nil
		}
		if strings.HasPrefix(head.Content, "text/event-stream") {
			if !sent {
				logItem.Streaming = true

				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Accel-Buffering", "no")
				w.WriteHeader(200)
				sent = true
			}
			tail = append(tail, chunk...)
			for {
				line, rem, ok := bytes.Cut(tail, []byte("\n"))
				if !ok {
					break
				}
				if bytes.HasPrefix(line, []byte("data:")) {
					if logItem.FirstMS == 0 && len(bytes.TrimSpace(line[5:])) > 0 && !bytes.Contains(line, []byte("ping")) {
						logItem.FirstMS = max(1, now()-started)
					}
					flow.observe(line[5:])
					record(line[5:])
				}
				tail = rem
			}
			if len(tail) > 2<<20 {
				tail = nil
			}
			if _, err := w.Write(chunk); err != nil {
				return err
			}
			return http.NewResponseController(w).Flush()
		}
		if response.Len()+len(chunk) > 32<<20 {
			return problem("响应过大")
		}
		response.Write(chunk)
		return nil
	}
	var res Result
	var err error
	if i.Auth == "oauth" {
		err = s.checkIdentity(ctx, i, b)
		if err != nil {
			res.Code = 403
		}
	}
	if err == nil {
		res, err = s.rpc(ctx, i.Node, job, outStream)
	}
	if sent && bytes.HasPrefix(tail, []byte("data:")) {
		flow.observe(tail[5:])
		record(tail[5:])
	}
	if sent && (!flow.End || flow.Failed) {
		err = problem("上游未正常结束")
	}
	logItem.Code = res.Code
	logItem.Latency = int(now() - started)
	if err != nil || res.Code/100 != 2 || (!sent && !json.Valid(response.Bytes())) {
		code := 502
		if res.Code == 429 && res.Retry != "" {
			w.Header().Set("Retry-After", res.Retry)
		}
		if res.Code == 429 || res.Code == 400 || res.Code == 413 || res.Code == 504 {
			code = res.Code
		}
		logItem.Note = "节点或上游异常"
		if err != nil {
			logItem.Note = "请求中断"
		}
		if ctx.Err() != nil {
			logItem.Note = "客户端断开或调用取消"
		}
		logItem.Used = 0
		logItem.Metered = false
		logItem.Code = code
		if !sent {
			s.rejectModel(w, r.URL.Path, id, code, logItem.Note)
		} else {
			fmt.Fprint(w, "\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"stream interrupted\"}}\n\n")
		}
	} else {
		if !sent {
			record(response.Bytes())
			logItem.FirstMS = int64(logItem.Latency)
			w.Header().Set("Content-Type", "application/json")
			w.Write(response.Bytes())
		}
		logItem.Status = "ok"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range []string{i.ID, key.ID} {
		s.active[k]--
		delete(s.cancels[k], id)
	}
	if res.Code == 429 || res.Code == 401 || res.Code == 403 {
		current, sec, e := s.get(i.ID)
		if e == nil && current.Status == "ready" {
			if res.Code == 429 {
				until := now() + cooldown(res.Retry)
				s.db.Exec("insert or replace into cooldowns values (?,?,?)", i.ID, q.Model, until)
				current.Note = "模型限流 " + q.Model
			} else {
				current.Status = "isolated"
				current.Verified = false
				current.Note = "实例或上游鉴权失败"
			}
			s.save(current, sec)
		}
	}
	s.save(logItem, Secrets{})
}
