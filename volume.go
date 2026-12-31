package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

const blockSize = 2 << 20
const maxVolume = 2 << 30

func (rt *engine) volPath(id string) (string, error) {
	if !resourceID.MatchString(id) || rt.dir == "" {
		return "", problem("无效的卷传输任务")
	}
	return filepath.Join(rt.dir, "volume-"+id+".gz"), nil
}
func checkArchive(f *os.File) error {
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	gz, e := gzip.NewReader(f)
	if e != nil {
		return e
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var size int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			_, e = io.Copy(io.Discard, gz)
			return e
		}
		if e != nil {
			return e
		}
		name := path.Clean(h.Name)
		if strings.HasPrefix(name, "../") || name == ".." || path.IsAbs(name) || h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg || h.Mode&06000 != 0 {
			return problem("快照只接受卷内普通文件或目录")
		}
		size += h.Size
		if size > maxVolume {
			return problem("卷超过 2 GiB 的单次迁移上限")
		}
	}
}
func (rt *engine) volume(ctx context.Context, j Job) (res Result, e error) {
	p, e := rt.volPath(j.Snapshot)
	if e != nil {
		return res, e
	}
	if j.Op == "discard-stage" {
		e = os.Remove(p)
		if os.IsNotExist(e) {
			e = nil
		}
		return res, e
	}
	if j.Part < 0 || j.Part > 2048 {
		return res, problem("无效分片")
	}
	switch j.Op {
	case "export":
		app := "sd-" + j.Instance.ID
		if !owned(ctx, app, j.Instance.ID) || inspect(ctx, app, "{{.State.Running}}") != "false" || j.Template.Mount == "" || !pathPattern.MatchString(j.Template.Mount) {
			return res, problem("源容器未确认停止或卷路径无效")
		}
		f, er := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if er != nil {
			return res, er
		}
		defer f.Close()
		h := sha256.New()
		gz := gzip.NewWriter(io.MultiWriter(f, h))
		cmd := exec.CommandContext(ctx, "docker", "cp", app+":"+j.Template.Mount+"/.", "-")
		cmd.Stdout = gz
		if er = cmd.Run(); er != nil {
			return res, problem("源数据卷读取失败")
		}
		if er = gz.Close(); er != nil {
			return res, er
		}
		st, er := f.Stat()
		if er != nil {
			return res, er
		}
		if er = checkArchive(f); er != nil {
			return res, er
		}
		res.Digest = hex.EncodeToString(h.Sum(nil))
		res.Offset = (int(st.Size()) + blockSize - 1) / blockSize
	case "read-part":
		f, er := os.Open(p)
		if er != nil {
			return res, er
		}
		defer f.Close()
		buf := make([]byte, blockSize)
		n, er := f.ReadAt(buf, int64(j.Part)*blockSize)
		if er != nil && er != io.EOF || n == 0 {
			return res, problem("源分片读取失败")
		}
		res.Data = buf[:n]
	case "write-part":
		if len(j.Body) > blockSize || len(j.Body) == 0 {
			return res, problem("无效分片")
		}
		flags := os.O_WRONLY
		if j.Part == 0 {
			flags |= os.O_CREATE | os.O_EXCL
		}
		f, er := os.OpenFile(p, flags, 0600)
		if er != nil {
			return res, er
		}
		defer f.Close()
		if _, er = f.WriteAt(j.Body, int64(j.Part)*blockSize); er != nil {
			return res, er
		}
	default:
		return res, problem("无效卷操作")
	}
	return res, nil
}
func (rt *engine) restoreVolume(ctx context.Context, j Job, app string) error {
	p, e := rt.volPath(j.Snapshot)
	if e != nil {
		return e
	}
	f, e := os.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil || hex.EncodeToString(h.Sum(nil)) != j.Checksum {
		return problem("目标数据卷摘要不匹配")
	}
	if e = checkArchive(f); e != nil {
		return e
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	gz, e := gzip.NewReader(f)
	if e != nil {
		return e
	}
	defer gz.Close()
	_, e = docker(ctx, gz, nil, "cp", "-", app+":"+j.Template.Mount+"/")
	return e
}
func (s *Center) blockPath(id string, n int) string {
	return filepath.Join(s.dir, "volumes", fmt.Sprintf("%s.%05d.enc", id, n))
}
func (s *Center) captureVolume(ctx context.Context, j Job, snap *Item) error {
	if j.Template.Mount == "" || s.lab {
		return nil
	}
	if e := os.MkdirAll(filepath.Join(s.dir, "volumes"), 0700); e != nil {
		return e
	}
	cmd := Job{Op: "export", Template: j.Template, Instance: j.Instance, Snapshot: snap.ID}
	defer s.discardStage(j.Instance, snap.ID)
	r, e := s.rpc(ctx, j.Instance.Node, cmd, nil)
	if e != nil {
		return e
	}
	if r.Offset < 1 || r.Offset > 2048 {
		return problem("无效卷大小")
	}
	cmd.Op = "read-part"
	h := sha256.New()
	for n := 0; n < r.Offset; n++ {
		cmd.Part = n
		part, e := s.rpc(ctx, j.Instance.Node, cmd, nil)
		if e != nil {
			return e
		}
		h.Write(part.Data)
		encrypted := s.box.Seal(nil, nil, part.Data, []byte(fmt.Sprintf("%s:%d", snap.ID, n)))
		if e = os.WriteFile(s.blockPath(snap.ID, n), encrypted, 0600); e != nil {
			return e
		}
		snap.Used += len(part.Data)
	}
	if hex.EncodeToString(h.Sum(nil)) != r.Digest {
		return problem("源快照校验失败")
	}
	snap.Score = r.Digest
	snap.Limit = r.Offset
	return nil
}
func (s *Center) discardStage(i Item, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15e9)
	defer cancel()
	s.rpc(ctx, i.Node, Job{Op: "discard-stage", Instance: i, Snapshot: id}, nil)
}
func (s *Center) sendVolume(ctx context.Context, snap Item, j *Job) error {
	if snap.Limit <= 0 || s.lab {
		return nil
	}
	if j.Template.Mount == "" {
		return problem("目标模板没有持久目录")
	}
	j.Snapshot = random(16)
	j.Checksum = snap.Score
	for n := 0; n < snap.Limit; n++ {
		block, e := os.ReadFile(s.blockPath(snap.ID, n))
		if e != nil {
			return problem("找不到快照分片")
		}
		plain, e := s.box.Open(nil, nil, block, []byte(fmt.Sprintf("%s:%d", snap.ID, n)))
		if e != nil {
			return problem("快照认证失败")
		}
		if _, e = s.rpc(ctx, j.Instance.Node, Job{Op: "write-part", Instance: j.Instance, Snapshot: j.Snapshot, Part: n, Body: plain}, nil); e != nil {
			return e
		}
	}
	return nil
}
