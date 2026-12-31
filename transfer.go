package main

import (
	"context"
	"time"
)

func (s *Center) stage(r *revisionPlan, v string) error {
	r.Task.Stage = v
	return s.save(r.Task, Secrets{})
}
func (s *Center) makeSnapshot(ctx context.Context, r *revisionPlan) (Item, error) {
	i := r.Before
	snap := newItem("snapshots", i.Name+" · "+random(5), "ok")
	snap.Target = i.ID
	snap.Node = i.Node
	snap.Template = i.Template
	snap.Proxy = i.Proxy
	snap.Generation = i.Generation
	snap.IP = i.IP
	snap.Version = i.Version
	snap.Runtime = i.Runtime
	snap.Digest = i.Digest
	snap.Label = i.Name
	if e := s.captureVolume(ctx, r.From, &snap); e != nil {
		return snap, e
	}
	if e := s.sealedState(snap.ID, i); e != nil {
		return snap, e
	}
	return snap, s.save(snap, Secrets{})
}
func (s *Center) mustStop(ctx context.Context, j Job) error {
	_, err := s.rpc(ctx, j.Instance.Node, Job{Instance: j.Instance, Op: "fence"}, nil)
	return err
}
func (s *Center) checkAndRun(ctx context.Context, j Job, validate bool) (i Item, e error) {
	i = j.Instance
	result, e := s.rpc(ctx, i.Node, j, nil)
	if e != nil {
		return i, e
	}
	if result.IP != i.IP {
		return i, problem("出口变化")
	}
	i.Checked = now()
	i.Status = "running"
	i.Desired = "running"
	if validate && i.Mode == "api" {
		if i.Auth == "oauth" {
			if e = s.checkIdentity(ctx, i, j.Credential); e != nil {
				return i, e
			}
		}
		i.Proof, e = s.verifyCapabilities(ctx, j)
		if e != nil {
			return i, e
		}
		i.Verified = true
	}
	return i, nil
}
func (s *Center) executePlan(r revisionPlan) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	old, next := r.Before, r.After
	current := old
	sourceDown, targetTried, unknown := false, false, false
	err := func() error {
		res, e := s.rpc(ctx, next.Node, Job{Op: "proxy", Proxy: r.To.Proxy, Instance: next}, nil)
		if e != nil || res.IP != next.IP && !s.lab {
			return problem("目标出口预检失败")
		}
		if e = s.stage(&r, "等待请求排空"); e != nil {
			return e
		}
		if e = s.drain(ctx, old.ID); e != nil {
			return e
		}
		if e = s.stage(&r, "源端停机确认"); e != nil {
			return e
		}
		if e = s.mustStop(ctx, r.From); e != nil {
			unknown = true
			return problem("无法确认源端停机，禁止切换")
		}
		sourceDown = true
		if e = s.stage(&r, "加密备份与完整性校验"); e != nil {
			return e
		}
		snap, e := s.makeSnapshot(ctx, &r)
		if e != nil {
			return e
		}
		if r.Action == "snapshot" {
			current.Previous = snap.ID
			return nil
		}
		// For CPA the mounted directory contains live OAuth material only. Keep the just-fenced copy.
		if r.Restore.ID != "" && !r.To.Template.Builtin {
			snap = r.Restore
		}
		if e = s.stage(&r, "传输卷并启动目标"); e != nil {
			return e
		}
		if e = s.sendVolume(ctx, snap, &r.To); r.To.Snapshot != "" {
			defer s.discardStage(next, r.To.Snapshot)
		}
		if e != nil {
			return e
		}
		targetTried = true
		verified, e := s.checkAndRun(ctx, r.To, old.Verified || r.Action == "rekey")
		if e != nil {
			return e
		}
		if old.Status == "ready" {
			verified.Status = "ready"
		} else if old.Status == "paused" {
			verified.Status = "paused"
		}
		if old.Status == "stopped" {
			if e = s.mustStop(ctx, r.To); e != nil {
				return e
			}
			verified.Status = "stopped"
			verified.Desired = "stopped"
		}
		verified.Previous = snap.ID
		current = verified
		return nil
	}()
	recovery, end := context.WithTimeout(context.Background(), 3*time.Minute)
	defer end()
	if err != nil && targetTried && s.mustStop(recovery, r.To) != nil {
		unknown = true
	}
	if sourceDown && (err != nil || r.Action == "snapshot") && !unknown && old.Status != "stopped" {
		r.From.Op = "restart"
		restored, e := s.checkAndRun(recovery, r.From, old.Verified)
		if e != nil {
			unknown = true
			err = problem("源端恢复未通过验证")
		} else {
			current.Checked = restored.Checked
			current.Proof = restored.Proof
			if err != nil {
				current.Note = "目标未通过，已恢复原版本"
				if r.Action == "reproxy" {
					current.Status = "paused"
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	actual, _, e := s.get(old.ID)
	if e != nil || actual.Ticket != r.Task.ID || actual.Generation != old.Generation {
		return
	}
	r.Task.Status = "ok"
	r.Task.Stage = "完成"
	r.Task.Latency = int(now() - r.Task.Started)
	if err != nil {
		r.Task.Status = "error"
		r.Task.Note = err.Error()
		if r.Action == "reproxy" && current.Status == "ready" {
			current.Status = "paused"
		}
	}
	if unknown {
		current = old
		current.Ticket = r.Task.ID
		current.Stage = "待核对"
		current.Permanent = true
		current.Status = "isolated"
		current.Verified = false
		current.Reason = "uncertain"
		current.Note = "停机或恢复结果不明，必须核对两端"
		r.Task.Status = "uncertain"
		r.Task.Stage = "待核对"
	} else {
		current.Ticket = ""
		current.Stage = ""
	}
	credentials := r.From.Credential
	if err == nil && r.Action == "rekey" {
		credentials = r.To.Credential
	}
	if s.save(current, credentials) != nil {
		r.Task.Status = "uncertain"
		r.Task.Note = "提交失败，保留资源预留"
		unknown = true
	}
	if !unknown {
		s.db.Exec("delete from leases where job=?", r.Task.ID)
	}
	s.save(r.Task, Secrets{})
	s.log("audit", r.Task.Name, r.Task.Status, r.Task.Note, current)
}
