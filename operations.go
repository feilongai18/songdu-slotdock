package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (s *Center) installV1(m *http.ServeMux) {
	m.HandleFunc("POST /console/oauth", s.admin(s.oauthHandler))
	m.HandleFunc("POST /console/operate", s.admin(s.operate))
	m.HandleFunc("GET /console/impact/{id}", s.admin(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i, _, e := s.get(r.PathValue("id"))
		if e != nil {
			fail(w, 404, "对象不存在")
			return
		}
		respond(w, 200, s.impact(i))
	}))
	m.HandleFunc("GET /console/metrics", s.admin(s.metrics))
	m.HandleFunc("GET /console/related/{id}", s.admin(s.related))
}
func (s *Center) operate(w http.ResponseWriter, r *http.Request) {
	var c Change
	if decode(w, r, &c) != nil {
		fail(w, 400, "请求无效")
		return
	}
	if c.Action == "backup" {
		s.mu.Lock()
		defer s.mu.Unlock()
		i, e := s.backup()
		if e != nil {
			fail(w, 500, "备份失败")
			return
		}
		respond(w, 200, i)
		return
	}
	s.mu.Lock()
	i, b, e := s.get(c.Item.ID)
	s.mu.Unlock()
	if e != nil {
		fail(w, 404, "记录不存在")
		return
	}
	if c.Action == "reconcile" && i.Kind == "tasks" && c.Confirm {
		if i.Reason != "" {
			e = s.recoverTask(r.Context(), i)
		} else {
			e = s.reconcile(r.Context(), i)
		}
		if e != nil {
			fail(w, 409, e.Error())
			return
		}
		respond(w, 200, map[string]any{"ok": true})
		return
	}
	if c.Action == "checknode" && i.Kind == "nodes" {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		reply, e := s.rpc(ctx, i.ID, Job{Op: "ping"}, nil)
		if e != nil {
			fail(w, 503, "节点通道不可用")
			return
		}
		respond(w, 200, reply)
		return
	}
	if c.Action == "logs" && i.Kind == "instances" {
		res, e := s.rpc(r.Context(), i.Node, Job{Op: "logs", Instance: i}, nil)
		if e != nil {
			fail(w, 409, "日志不可用")
			return
		}
		respond(w, 200, res)
		return
	}
	if c.Action == "quarantine" && i.Kind == "templates" && c.Confirm {
		s.mu.Lock()
		defer s.mu.Unlock()
		i.Quarantine = true
		i.Status = "disabled"
		if s.save(i, b) != nil {
			fail(w, 500, "无法隔离模板")
			return
		}
		affected := 0
		for _, v := range s.match("instances", "status!='archived' and json_extract(data,'$.Template')=?", i.ID) {
			affected++
			s.cancelKey(v.ID)
			row, sec, _ := s.get(v.ID)
			row.Status = "isolated"
			row.Note = "模板被安全隔离"
			row.Verified = false
			row.Desired = "stopped"
			s.save(row, sec)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				if e := s.mustStop(ctx, Job{Instance: v}); e != nil {
					s.log("audit", "节点未确认停止", "error", v.Name, v)
				}
			}()
		}
		s.log("audit", "安全隔离", "ok", i.Name, i)
		respond(w, 200, map[string]any{"affected": affected})
		return
	}
	fail(w, 400, "操作不允许")
}
func (s *Center) reconcile(ctx context.Context, task Item) error {
	s.mu.Lock()
	var plan revisionPlan
	current, b, e := s.get(task.Target)
	if e != nil || current.Ticket != task.ID || s.readState(task.ID, &plan) != nil || current.Generation != plan.Before.Generation || !slicesStatus(task.Status, "error", "uncertain") || s.retiring[current.ID] {
		s.mu.Unlock()
		return problem("没有可核对的变更")
	}
	s.retiring[current.ID] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.retiring, current.ID); s.mu.Unlock() }()
	if e = s.mustStop(ctx, plan.To); e != nil {
		return problem("目标端未确认停止，保留隔离")
	}
	if e = s.mustStop(ctx, plan.From); e != nil {
		return problem("源端未确认停止，保留隔离")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := plan.Before
	old.Status = "stopped"
	old.Desired = "stopped"
	old.Verified = false
	old.Ticket = ""
	old.Stage = ""
	old.Permanent = false
	old.Reason = ""
	old.Note = "两端已停，保留原版本，等待人工启动"
	if e = s.save(old, b); e != nil {
		return e
	}
	task.Status = "error"
	task.Stage = "已核对"
	s.save(task, Secrets{})
	s.db.Exec("delete from leases where job=?", task.ID)
	s.log("audit", "归属核对", "ok", old.Name, old)
	return nil
}
func (s *Center) metrics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	field := map[string]any{"template": "Template", "node": "Node", "model": "Name", "instance": "Target", "key": "Owner"}[q.Get("by")]
	if field == nil {
		field = "Node"
	}
	from, until := now()-86400000, now()
	if t, e := time.Parse(time.RFC3339, q.Get("from")); e == nil {
		from = t.UnixMilli()
	}
	if t, e := time.Parse(time.RFC3339, q.Get("until")); e == nil {
		until = t.UnixMilli()
	}
	page, size := pageArgs(r)
	sqlText := "with sample as (select json_extract(data,'$." + field.(string) + "') obj, status, json_extract(data,'$.Latency') ms,json_extract(data,'$.Used') tok,json_extract(data,'$.Metered') metered from items where kind='calls' and updated>=? and updated<?), ordered as (select *, row_number() over(partition by obj,status order by ms) rank,count(*) over(partition by obj,status) n from sample) "
	var count int
	s.db.QueryRow(sqlText+"select count(distinct obj) from sample", from, until).Scan(&count)
	rs, e := s.db.Query(sqlText+`select obj,count(*),sum(status='ok'),sum(status='denied'),sum(tok),sum(tok=0 and coalesce(metered,0)=0),coalesce(max(ms) filter(where status='ok' and rank=(n+1)/2),0),coalesce(max(ms) filter(where status='ok' and rank=(95*n+99)/100),0) from ordered where obj is not null group by obj order by count(*) desc,obj limit ? offset ?`, from, until, size, (page-1)*size)
	if e != nil {
		fail(w, 500, "统计不可用")
		return
	}
	defer rs.Close()
	type metric struct {
		Label                                                string
		Requests, Success, Denied, Tokens, Unknown, P50, P95 int
	}
	rows := []metric{}
	for rs.Next() {
		var m metric
		if rs.Scan(&m.Label, &m.Requests, &m.Success, &m.Denied, &m.Tokens, &m.Unknown, &m.P50, &m.P95) == nil {
			rows = append(rows, m)
		}
	}
	rs.Close()
	if field != "Name" {
		for n, m := range rows {
			if i, _, e := s.get(m.Label); e == nil {
				rows[n].Label = i.Name
			}
		}
	}
	respond(w, 200, map[string]any{"rows": rows, "count": count, "page": page, "pageSize": size})
}
func validChange(w http.ResponseWriter, r *http.Request, c *Change) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return problem("需要 JSON")
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(c) != nil {
		return problem("拒绝未声明的字段")
	}
	if c.Action == "create" && c.Item.Kind == "instances" && (c.Item.Image != "" || c.Item.Entry != "" || len(c.Item.Args) > 0 || c.Item.Mount != "" || c.Item.Runtime != "" || c.Item.Digest != "" || c.Item.Builtin) {
		return problem("实例不得覆盖模板运行参数")
	}
	return nil
}
