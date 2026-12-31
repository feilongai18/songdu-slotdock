package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"
)

func (rt *engine) call(ctx context.Context, j Job, side string, stream streamFunc) (Result, error) {
	var res Result
	if !slices.Contains(protocols, j.Path) || !owned(ctx, side, j.Instance.ID) {
		return res, errors.New("调用目标不匹配")
	}
	req, e := http.NewRequest("POST", "http://instance"+j.Path, bytes.NewReader(j.Body))
	if e != nil {
		return res, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+j.Credential.Local)
	if strings.HasPrefix(j.Path, "/v1/messages") {
		req.Header.Set("x-api-key", j.Credential.Local)
	}
	if j.Version != "" {
		req.Header.Set("anthropic-version", j.Version)
	}
	if j.Beta != "" {
		req.Header.Set("anthropic-beta", j.Beta)
	}
	var b bytes.Buffer
	req.Write(&b)
	cancelID := random(16)
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", side, "/relay", "call", cancelID)
	defer func() {
		if ctx.Err() != nil {
			abort, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			run(abort, "exec", side, "/relay", "abort", cancelID)
		}
	}()
	cmd.Stdin = &b
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return res, e
	}
	if e = cmd.Start(); e != nil {
		return res, errors.New("转发失败")
	}
	defer pipe.Close()
	r, e := http.ReadResponse(bufio.NewReader(pipe), req)
	if e != nil {
		cmd.Wait()
		return res, errors.New("实例无响应")
	}
	res.Code = r.StatusCode
	res.Content = r.Header.Get("Content-Type")
	res.Retry = r.Header.Get("Retry-After")
	e = sendBody(r.Body, res, stream)
	r.Body.Close()
	if e != nil {
		cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil {
		return res, errors.New("转发中断")
	}
	return res, e
}
