package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type receipt struct {
	Kind, Runtime string
	Generation    int64
	Complete      bool
	Reply         Result
}

func (rt *engine) dispatch(ctx context.Context, j Job, stream streamFunc) (Result, error) {
	if j.TaskID == "" || !slicesStatus(j.Op, "deploy", "trial", "archive", "stop", "restart") {
		return rt.execute(ctx, j, stream)
	}
	if !resourceID.MatchString(j.TaskID) {
		return Result{}, problem("无效任务编号")
	}
	name := filepath.Join(rt.dir, "task-"+j.TaskID+".json")
	entry := receipt{Kind: j.Op, Runtime: j.Instance.ID, Generation: j.Instance.Generation}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if os.IsExist(err) {
		var old receipt
		data, e := os.ReadFile(name)
		if e != nil || json.Unmarshal(data, &old) != nil || old.Runtime != entry.Runtime || old.Kind != entry.Kind || old.Generation != entry.Generation {
			return Result{}, problem("任务归属不匹配")
		}
		if !old.Complete {
			return Result{}, problem("任务已接收，需核对实际状态")
		}
		if old.Reply.Err != "" {
			return old.Reply, errors.New(old.Reply.Err)
		}
		return old.Reply, nil
	}
	if err != nil {
		return Result{}, err
	}
	_, err = file.WriteString(pack(entry))
	file.Close()
	if err != nil {
		return Result{}, err
	}
	// A lost reply must not trigger a second container. Persist the final
	// result even when the controller connection was lost during creation.
	result, err := rt.execute(ctx, j, stream)
	entry.Complete = true
	entry.Reply = result
	if err != nil {
		entry.Reply.Err = err.Error()
	}
	if e := os.WriteFile(name+".tmp", []byte(pack(entry)), 0600); e != nil {
		return Result{}, e
	}
	if e := os.Rename(name+".tmp", name); e != nil {
		return Result{}, e
	}
	return result, err
}
func (s *Center) recoverTask(ctx context.Context, task Item) error {
	s.mu.Lock()
	i, b, e := s.get(task.Target)
	if e != nil || i.Kind != "instances" || i.Ticket != "" || i.Generation != task.Generation || i.Node != task.Node || i.Runtime != task.Runtime || i.Status == "working" {
		s.mu.Unlock()
		return problem("实例已发生变化，拒绝处理旧结果")
	}
	s.mu.Unlock()
	result, err := s.rpc(ctx, i.Node, Job{Op: "state", Instance: i}, nil)
	if err != nil {
		return err
	}
	t, _, _ := s.get(i.Template)
	if result.Report == "running/running" {
		ctx, cancel := context.WithTimeout(ctx, time.Second*20)
		defer cancel()
		out, e := s.rpc(ctx, i.Node, Job{Op: "check", Instance: i, Template: t}, nil)
		if e != nil || out.IP != i.IP {
			return problem("端点或出口无法核验")
		}
		i.Checked = now()
		i.Status = "running"
		if i.Runtime == "" {
			i.Runtime = i.ID
		}
		i.Desired = "running"
	} else if result.Report == "exited/exited" {
		i.Status = "stopped"
		i.Desired = "stopped"
	} else if result.Report == "absent/absent" && task.Reason == "deploy" {
		i.Status = "created"
	} else {
		return problem("状态不一致，保持隔离")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	curr, _, err := s.get(i.ID)
	if err != nil || curr.Updated != i.Updated {
		return problem("状态已更新")
	}
	i.Verified = false
	i.Note = "已重新核对容器，需重新验证"
	if e = s.save(i, b); e != nil {
		return e
	}
	task.Stage = "已核对"
	task.Status = "error"
	task.Note = "已按节点真实状态核对，未重放"
	s.save(task, Secrets{})
	s.log("audit", "节点断联核对", "ok", i.Name, i)
	return nil
}
