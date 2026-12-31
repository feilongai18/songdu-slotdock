package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
)

func proofKey(model, route string, stream bool) string {
	k := model + " " + route
	if stream {
		k += " SSE"
	}
	return k
}
func hasProof(i Item, model, route string, stream bool) bool {
	return i.Verified && (len(i.Proof) == 0 || i.Proof[proofKey(model, route, stream)] == "ok")
}

type streamState struct{ End, Failed, Payload bool }

func (st *streamState) observe(raw []byte) {
	line := strings.TrimSpace(string(raw))
	if line == "[DONE]" {
		st.End = true
		return
	}
	var e struct {
		Type    string
		Error   any
		Choices []json.RawMessage
	}
	if json.Unmarshal(raw, &e) != nil {
		st.Failed = true
		return
	}
	if e.Error != nil || slicesStatus(e.Type, "error", "response.failed", "response.incomplete") {
		st.Failed = true
	}
	if e.Type == "response.completed" || e.Type == "message_stop" {
		st.End = true
	}
	if len(e.Choices) > 0 || strings.Contains(e.Type, "delta") || e.Type == "response.completed" || e.Type == "message_start" {
		st.Payload = true
	}
}
func (s *Center) verifyCapabilities(ctx context.Context, j Job) (map[string]string, error) {
	if e := s.checkIdentity(ctx, j.Instance, j.Credential); e != nil {
		return nil, e
	}
	proof := map[string]string{}
	successes := 0
	before := Result{}
	if !s.lab {
		var e error
		before, e = s.rpc(ctx, j.Instance.Node, Job{Op: "proof", Instance: j.Instance}, nil)
		if e != nil {
			return proof, problem("无法检查出口活动")
		}
	}
	for _, model := range j.Instance.Models {
		for _, route := range j.Instance.Protocols {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			k := proofKey(model, route, false)
			if e := s.testCapability(ctx, j, model, route, false, false); e != nil {
				proof[k] = e.Error()
				continue
			}
			proof[k] = "ok"
			if route == protocols[3] {
				continue
			}
			successes++
			sk := proofKey(model, route, true)
			if e := s.testCapability(ctx, j, model, route, true, false); e == nil {
				proof[sk] = "ok"
			} else {
				proof[sk] = e.Error()
			}
			if j.Template.Tools {
				if e := s.testCapability(ctx, j, model, route, false, true); e != nil {
					proof[k+" tools"] = e.Error()
				} else {
					proof[k+" tools"] = "ok"
				}
			}
		}
	}
	if successes == 0 {
		return proof, problem("没有模型通过推理验证")
	}
	if !s.lab {
		after, e := s.rpc(ctx, j.Instance.Node, Job{Op: "proof", Instance: j.Instance}, nil)
		if e != nil || after.Offset <= before.Offset {
			return proof, problem("未观测到上游代理流量，禁止启用")
		}
		proof["出口活动"] = "已核验"
	}
	return proof, nil
}
func (s *Center) testCapability(ctx context.Context, j Job, model, route string, stream, tool bool) error {
	j.Op = "call"
	j.Path = route
	j.Version = "2023-06-01"
	data := map[string]any{"model": model, "max_tokens": 24, "messages": []any{map[string]any{"role": "user", "content": "Reply OK"}}}
	if route == protocols[1] {
		data = map[string]any{"model": model, "max_output_tokens": 64, "input": "Reply OK"}
	}
	if route == protocols[3] {
		delete(data, "max_tokens")
	}
	if stream {
		data["stream"] = true
	}
	if tool {
		schema := map[string]any{"type": "object", "properties": map[string]any{}}
		desc := map[string]any{"name": "confirm_ok", "parameters": schema}
		choice := map[string]any{"type": "function", "name": "confirm_ok"}
		if route == protocols[0] {
			desc = map[string]any{"type": "function", "function": desc}
			choice = map[string]any{"type": "function", "function": map[string]any{"name": "confirm_ok"}}
		}
		if route == protocols[1] {
			desc["type"] = "function"
		}
		if route == protocols[2] {
			desc = map[string]any{"name": "confirm_ok", "input_schema": schema}
			choice["type"] = "tool"
		}
		data["tools"] = []any{desc}
		data["tool_choice"] = choice
	}
	j.Body = []byte(pack(data))
	var buf bytes.Buffer
	res, err := s.rpc(ctx, j.Instance.Node, j, func(_ Result, b []byte) error {
		if buf.Len()+len(b) > 2<<20 {
			return problem("响应超限")
		}
		buf.Write(b)
		return nil
	})
	if err != nil || res.Code/100 != 2 {
		return problem("调用失败 (%d)", res.Code)
	}
	if stream {
		var state streamState
		for _, line := range bytes.Split(buf.Bytes(), []byte("\n")) {
			if bytes.HasPrefix(line, []byte("data:")) {
				state.observe(line[5:])
			}
		}
		if !state.Payload || state.Failed || !state.End {
			return problem("流式响应无有效终止事件")
		}
		return nil
	}
	var doc map[string]any
	if json.Unmarshal(buf.Bytes(), &doc) != nil || doc["error"] != nil {
		return problem("响应格式不匹配")
	}
	if route == protocols[3] {
		if _, ok := doc["input_tokens"].(float64); !ok {
			return problem("未返回计数")
		}
		return nil
	}
	field := map[string]string{protocols[0]: "choices", protocols[1]: "output", protocols[2]: "content"}[route]
	items, _ := doc[field].([]any)
	if len(items) == 0 {
		return problem("响应缺少有效内容")
	}
	if tool && (!strings.Contains(buf.String(), "confirm_ok") || !strings.Contains(buf.String(), "call") && !strings.Contains(buf.String(), "tool_use")) {
		return problem("工具标识缺失")
	}
	return nil
}
