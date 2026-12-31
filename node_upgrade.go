package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The server can approve an offer but cannot supply a path, binary, command,
// download URL or environment to a host. Only a local operator can stage it.
const wireVersion = "slotdock-node-v1"

var buildVersion = "1.0.0"
var errSwitch = errors.New("activate staged agent")
var errRotate = errors.New("restart after certificate rotation")

func fileSHA(file string) (string, error) {
	f, e := os.Open(file)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func compatible(ctx context.Context, binary, digest string) error {
	if !filepath.IsAbs(binary) || len(digest) != 64 {
		return errors.New("节点升级必须指定绝对路径和文件摘要")
	}
	fi, e := os.Lstat(binary)
	if e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0022 != 0 {
		return errors.New("候选文件不可信或可被其他用户修改")
	}
	sum, e := fileSHA(binary)
	if e != nil || sum != digest {
		return errors.New("候选文件校验失败")
	}
	sub, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, e := exec.CommandContext(sub, binary, "protocol").Output()
	if e != nil || strings.TrimSpace(string(raw)) != wireVersion {
		return errors.New("节点控制协议不兼容")
	}
	return nil
}
func supervise(ctx context.Context, dir, hub, relay, candidate, sum string) error {
	original, e := os.Executable()
	if e != nil {
		return e
	}
	if e = compatible(ctx, candidate, sum); e != nil {
		return e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	dir, e = filepath.Abs(dir)
	if e != nil {
		return e
	}
	live := filepath.Join(dir, "active-build")
	active, _ := os.ReadFile(live)
	next := string(active) == sum
	rollback := false
	for ctx.Err() == nil {
		exe := original
		offer := sum
		running := ""
		signal := filepath.Join(dir, "ready-"+random(15))
		if next {
			exe = candidate
			offer = ""
			running = sum
		}
		if rollback {
			offer = ""
		}
		sub, cancel := context.WithCancel(ctx)
		command := exec.CommandContext(sub, exe, "agent", "--data", dir, "--relay", relay, "--center", hub)
		command.Stdout = os.Stdout
		command.Stderr = os.Stderr
		command.Env = append(os.Environ(), "SD_OFFER="+offer, "SD_RUNNING="+running, "SD_READY="+signal, "SD_ROLLBACK="+fmt.Sprint(rollback))
		if e := command.Start(); e != nil {
			cancel()
			if next {
				next = false
				rollback = true
				continue
			}
			return e
		}
		done := make(chan error, 1)
		go func() { done <- command.Wait() }()
		accepted := !next
		tick := time.NewTicker(time.Second)
		deadline := time.Now().Add(60 * time.Second)
	monitor:
		for {
			select {
			case <-ctx.Done():
				cancel()
				<-done
				tick.Stop()
				return nil
			case err := <-done:
				cancel()
				tick.Stop()
				if ctx.Err() != nil {
					return nil
				}
				if command.ProcessState.ExitCode() == 76 {
					break monitor
				}
				if !next && offer != "" && command.ProcessState.ExitCode() == 75 {
					if compatible(ctx, candidate, sum) != nil {
						rollback = true
					} else {
						next = true
					}
					break monitor
				}
				if next && !accepted {
					next = false
					rollback = true
					break monitor
				}
				return err
			case <-tick.C:
				if accepted {
					continue
				}
				result, _ := os.ReadFile(signal)
				if string(result) == sum {
					if e = os.WriteFile(live+".new", []byte(sum), 0600); e == nil {
						e = os.Rename(live+".new", live)
					}
					accepted = e == nil
					os.Remove(signal)
					if accepted {
						continue
					}
				}
				if time.Now().After(deadline) {
					cancel()
					<-done
					tick.Stop()
					next = false
					rollback = true
					break monitor
				}
			}
		}
	}
	return nil
}
func (s *Center) observeRelease(n *Item, h heartbeat) {
	n.Version = h.Version
	n.Offer = h.Offer
	if n.Stage == "升级中" {
		if h.Rollback {
			n.Status = "locked"
			n.Stage = "已回退"
			n.Note = "节点升级未完成，已回退并暂停新增"
			s.log("audit", "节点自动回退", "error", n.Name, *n)
		} else if n.Ticket != "" && h.Build == n.Ticket && s.hasChannel(*n) && h.Protocol == wireVersion {
			n.Status = "locked"
			n.Stage = "升级成功"
			n.Note = "请复核后恢复新增"
			s.log("audit", "节点升级", "ok", n.Name, *n)
		}
	}
	if n.Expires > 0 && n.Expires-now() < 7*86400000 && n.Identity != "" {
		n.Note = "节点证书即将过期，请在维护窗口轮换"
	}
}
func (s *Center) scheduleAgentUpgrade(n *Item, c Change) error {
	if n.Kind != "nodes" || n.Status != "maintenance" || !s.quiescent(*n) || n.Offer == "" || n.Offer != c.Expected || !c.Confirm || n.Stage == "升级中" {
		return problem("须在节点本机预置候选文件，进入维护并等待排空")
	}
	if len(s.match("nodes", "json_extract(data,'$.Stage')='升级中'")) > 0 {
		return problem("已有节点正在升级")
	}
	n.Stage = "升级中"
	n.Ticket = n.Offer
	n.Started = now()
	return nil
}
