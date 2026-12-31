package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type counters struct {
	Total      *int64 `json:"total_tokens"`
	Input      *int64 `json:"input_tokens"`
	Prompt     *int64 `json:"prompt_tokens"`
	Output     *int64 `json:"output_tokens"`
	Completion *int64 `json:"completion_tokens"`
	Read       *int64 `json:"cache_read_input_tokens"`
	Details    *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	PromptDetails *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}
type responseEvent struct {
	ID       string
	Type     string
	Response *responseEvent
	Message  *responseEvent
	Usage    *counters
}

func (s *Center) accountEvent(log *Item, raw []byte, keyID string) {
	var event responseEvent
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	if event.Response != nil {
		event = *event.Response
	}
	if event.Message != nil && event.Type == "message_start" {
		event = *event.Message
	}
	if event.ID != "" && len(event.ID) <= 512 && log.Path == protocols[1] {
		s.db.Exec("insert or ignore into bindings values(?,?,?)", binder(keyID, "response", event.ID), log.Target, now()+3600000)
	}
	u := event.Usage
	if u == nil || log.Path == protocols[3] {
		return
	}
	if u.Prompt != nil {
		u.Input = u.Prompt
	}
	if u.Completion != nil {
		u.Output = u.Completion
	}
	if u.Input != nil && *u.Input >= 0 {
		log.Input = *u.Input
		log.KnownIn = true
	}
	if u.Output != nil && *u.Output >= 0 {
		log.Output = *u.Output
		log.KnownOut = true
	}
	if u.Details != nil {
		u.Read = u.Details.Cached
	}
	if u.PromptDetails != nil {
		u.Read = u.PromptDetails.Cached
	}
	if u.Read != nil && *u.Read >= 0 {
		log.Cache = *u.Read
		log.KnownCache = true
	}
	if u.Total != nil && *u.Total >= 0 {
		log.Used = int(*u.Total)
		log.Metered = true
	} else if log.KnownIn && log.KnownOut {
		log.Used = int(log.Input + log.Output)
		log.Metered = true
	}
}
func cooldown(retry string) int64 {
	if seconds, e := strconv.Atoi(retry); e == nil && seconds >= 0 {
		return int64(min(seconds, 86400)) * 1000
	}
	if ts, e := http.ParseTime(retry); e == nil && ts.After(time.Now()) {
		return min(time.Until(ts).Milliseconds(), 86400000)
	}
	return 60000
}
func (s *Center) modelLimit(id, model string) int64 {
	var until int64
	s.db.QueryRow("select expires from cooldowns where owner=? and model=?", id, model).Scan(&until)
	return until
}
func (s *Center) rejectModel(w http.ResponseWriter, path, id string, code int, msg string) {
	if strings.HasPrefix(path, "/v1/messages") {
		errorType := map[int]string{400: "invalid_request_error", 401: "authentication_error", 403: "permission_error", 409: "invalid_request_error", 413: "request_too_large", 429: "rate_limit_error", 503: "overloaded_error"}[code]
		if errorType == "" {
			errorType = "api_error"
		}
		respond(w, code, map[string]any{"type": "error", "error": map[string]any{"type": errorType, "message": msg}, "request_id": id})
	} else {
		respond(w, code, map[string]any{"error": map[string]any{"message": msg, "type": "slotdock_error", "code": fmt.Sprintf("http_%d", code)}, "request_id": id})
	}
}
