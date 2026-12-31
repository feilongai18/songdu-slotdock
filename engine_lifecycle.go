package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func pullImage(ctx context.Context, j Job) error {
	if j.Registry == "" || j.RegistrySecret == "" {
		_, e := run(ctx, "pull", j.Template.Image)
		return e
	}
	if !strings.HasPrefix(j.Template.Image, j.Registry+"/") {
		return errors.New("仓库地址不匹配")
	}
	d, e := os.MkdirTemp("", "sd-pull-")
	if e != nil {
		return e
	}
	file := filepath.Join(d, "config.json")
	defer os.Remove(d)
	defer os.Remove(file)
	auth := base64.StdEncoding.EncodeToString([]byte(j.Username + ":" + j.RegistrySecret))
	config := map[string]any{"auths": map[string]any{j.Registry: map[string]any{"auth": auth}}}
	if e = os.WriteFile(file, []byte(pack(config)), 0600); e != nil {
		return e
	}
	_, e = run(ctx, "--config", d, "pull", j.Template.Image)
	if e != nil {
		return errors.New("镜像拉取失败，请核对仓库权限与摘要")
	}
	return nil
}
func containerState(ctx context.Context, id, name string) (string, error) {
	row, e := run(ctx, "container", "ls", "-a", "--filter", "name=^/"+name+"$", "--format", "{{.Names}}")
	if e != nil {
		return "", e
	}
	if row == "" {
		return "absent", nil
	}
	if row != name || !owned(ctx, name, id) {
		return "", problem("容器归属不明")
	}
	v, e := run(ctx, "inspect", "--format", "{{.State.Status}}", name)
	return v, e
}
func runtimeState(ctx context.Context, i Item) (Result, error) {
	k := "sd-" + i.ID
	a, e := containerState(ctx, i.ID, k)
	if e != nil {
		return Result{}, e
	}
	b, e := containerState(ctx, i.ID, k+"-exit")
	if e != nil {
		return Result{}, e
	}
	return Result{Report: a + "/" + b}, nil
}
func fencePair(ctx context.Context, i Item) error {
	app := "sd-" + i.ID
	for _, name := range []string{app, app + "-exit"} {
		state, e := containerState(ctx, i.ID, name)
		if e != nil {
			return e
		}
		if state == "absent" || state == "exited" || state == "created" {
			continue
		}
		if _, e = run(ctx, "stop", "-t", "10", name); e != nil {
			return e
		}
		st, e := containerState(ctx, i.ID, name)
		if e != nil || st != "exited" {
			return problem("无法确认容器已停止")
		}
	}
	return nil
}

// Diagnostics reveal only bounded categories; arbitrary application text can contain secrets.
func (rt *engine) logSummary(ctx context.Context, i Item) (Result, error) {
	app := "sd-" + i.ID
	if !owned(ctx, app, i.ID) {
		return Result{}, problem("实例归属不匹配")
	}
	text, _ := run(ctx, "logs", "--tail", "100", app)
	var summaries []string
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		category := "普通日志"
		for _, k := range []string{"timeout", "error", "warn", "fatal", "panic", "unauthorized", "denied", "start", "listening", "info"} {
			if strings.Contains(strings.ToLower(line), k) {
				category = k
				break
			}
		}
		summaries = append(summaries, category)
	}
	stats, _ := run(ctx, "stats", "--no-stream", "--format", "CPU {{.CPUPerc}}  内存 {{.MemUsage}}  网络 {{.NetIO}}", app)
	return Result{Report: fmt.Sprintf("%s · 最近 %d 条日志的分类（原文已隐藏）\n%s\n%s", time.Now().Format(time.RFC3339), len(summaries), stats, strings.Join(summaries, " · "))}, nil
}
