package main

// Lab traffic never leaves this process. It uses a separate database and
// cannot enroll physical nodes. Sample records exist only in that database.
import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func (s *Center) seed() {
	if !s.lab {
		return
	}
	if _, err := s.db.Exec("insert into meta values('lab','yes')"); err != nil {
		s.mu.Lock()
		for _, i := range s.match("instances", "status='ready'") {
			_, b, _ := s.get(i.ID)
			i.Checked = now()
			s.save(i, b)
		}
		s.mu.Unlock()
		return
	}
	t, _, _ := s.get("cliproxy")
	t.Digest = "sha256:" + hash(t.Image)
	t.Status = "published"
	t.Verified = true
	s.save(t, Secrets{})
	t2 := t
	t2.ID = "lab-template"
	t2.Name = "OpenAI Bridge"
	t2.Builtin = false
	t2.Port = 8080
	t2.Version = "1.0"
	t2.Image = "lab.example/bridge:1.0"
	t2.Digest = "sha256:" + hash(t2.Image)
	s.save(t2, Secrets{})
	names := []string{"sg-edge-01", "tokyo-02", "us-west-01"}
	regions := []string{"新加坡", "东京", "旧金山"}
	for j, name := range names {
		n := newItem("nodes", name, "online")
		n.ID = fmt.Sprintf("lab-node-%d", j)
		n.Seen = now()
		n.Region = regions[j]
		n.Arch = "arm64"
		n.Memory = 8192
		n.CPU = 8
		s.save(n, Secrets{})
	}
	apps := []string{"Claude · 产品组", "Codex · 客户端", "Gemini · 图像", "GPT · 数据分析", "Codex · 研发二组", "Claude · 研发一组"}
	for a := 0; a < 8; a++ {
		n, _, _ := s.get(fmt.Sprintf("lab-node-%d", a%3))
		p := newItem("proxies", fmt.Sprintf("%s %02d", n.Region, a+1), "approved")
		p.Scheme = "socks5"
		if a%2 != 0 {
			p.Scheme = "http"
		}
		p.Node = n.ID
		p.Region = n.Region
		p.Host = "egress.example"
		p.IP = fmt.Sprintf("203.0.113.%d", a+10)
		p.Port = 1080
		p.Latency = 42 + a*7
		p.Checked = now()
		s.save(p, Secrets{})
		if a >= 6 {
			continue
		}
		i := newItem("instances", apps[a], "ready")
		i.ID = fmt.Sprintf("lab-instance-%d", a)
		i.Node = n.ID
		i.Label = n.Name
		i.Region = n.Region
		i.Proxy = p.ID
		i.IP = p.IP
		i.Template = t.ID
		i.Image = t.Image
		i.Digest = t.Digest
		i.Version = t.Version
		if a == 3 {
			i.Template = t2.ID
			i.Image = t2.Image
			i.Digest = t2.Digest
			i.Version = t2.Version
		}
		i.Mode = "api"
		i.CPU = 1
		i.Memory = 512
		i.Limit = 4
		i.Protocols = protocols
		i.Provider = []string{"claude", "codex", "gemini", "openai-compatibility", "codex", "claude"}[a]
		i.Models = []string{[]string{"claude-sonnet", "gpt-codex", "gemini-flash", "gpt-chat", "gpt-codex", "claude-sonnet"}[a]}
		i.Runtime = i.ID
		i.Auth = "api"
		i.Desired = "running"
		i.Generation = 1
		i.Verified = true
		i.Checked = now()
		i.Mask = "演练账号"
		if a == 2 {
			i.Status = "paused"
		}
		if a == 0 {
			i.Status = "stopped"
		}
		s.save(i, Secrets{Local: random(16)})
		for m := 0; m < 20; m++ {
			req := newItem("calls", i.Models[0], "ok")
			req.Node = n.ID
			req.IP = i.IP
			req.Label = i.Name + " · 演练"
			req.Target = i.ID
			req.Path = protocols[0]
			req.Code = 200
			req.Latency = 400 + (m*343+a*62)%1600
			req.Used = 1300 + 121*m
			if a == 2 && m == 12 {
				req.Status = "error"
				req.Code = 503
				req.Note = "演练 · 节点超时"
			}
			s.save(req, Secrets{})
			s.db.Exec("update items set updated=?1,data=json_set(data,\x27$.Updated\x27,?1) where id=?2", now()-int64((m*m*157+a*137+11*m)%1430)*60000, req.ID)
		}
	}
	s.log("audit", "初始化演练环境", "ok", "样例数据与正式环境分开保存", t)
}
func labCall(ctx context.Context, j Job, stream streamFunc) (Result, error) {
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-time.After(50 * time.Millisecond):
	}
	out := Result{Code: 200, IP: j.Instance.IP, Digest: "sha256:" + hash(j.Template.Image), Content: "application/json"}
	if j.Op == "ping" {
		out.Report = "演练节点在线"
	}
	if j.Op == "state" {
		out.Report = "running/running"
	}
	if j.Op == "logs" {
		out.Report = "演练容器 · 无真实日志"
	}
	if j.Op == "proxy" {
		out.IP = fmt.Sprintf("198.51.100.%d", int(hash(j.Instance.ID)[0])%200+1)
	}
	if j.Op != "call" {
		return out, nil
	}
	var p payload
	json.Unmarshal(j.Body, &p)
	token := "resp_" + random(9)
	text := "演练响应 · " + j.Instance.Name
	result := map[string]any{"id": token, "model": p.Model, "usage": map[string]int{"total_tokens": 12}}
	switch j.Path {
	case "/v1/responses":
		result["output"] = []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": text}}}}
	case "/v1/messages":
		result["content"] = []any{map[string]any{"type": "text", "text": text}}
	case "/v1/messages/count_tokens":
		result["input_tokens"] = 9
	default:
		result["choices"] = []any{map[string]any{"message": map[string]any{"role": "assistant", "content": text}}}
	}
	if p.Stream {
		out.Content = "text/event-stream"
		if j.Path == protocols[1] {
			result["type"] = "response.completed"
		}
		if j.Path == protocols[2] {
			result["type"] = "message_start"
		}
		if err := stream(out, []byte("data: "+pack(result)+"\n\n")); err != nil {
			return out, err
		}
		return out, stream(out, []byte("data: [DONE]\n\n"))
	}
	return out, stream(out, []byte(pack(result)))
}
