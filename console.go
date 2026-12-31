package main

import (
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

var kinds = []string{"instances", "templates", "nodes", "proxies", "groups", "keys", "calls", "tasks", "audit", "registries", "snapshots", "backups"}

func (s *Center) list(w http.ResponseWriter, r *http.Request) {
	k := r.PathValue("kind")
	if !slices.Contains(kinds, k) {
		fail(w, 404, "无此模块")
		return
	}
	page, size := pageArgs(r)
	s.listPage(w, r, page, size)
}
func pageArgs(r *http.Request) (int, int) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	page = max(1, min(page, 10000000))
	if size < 1 {
		size = 20
	}
	size = min(size, 200)
	return page, size
}
func (s *Center) listPage(w http.ResponseWriter, r *http.Request, page, size int) {
	q := r.URL.Query()
	k := r.PathValue("kind")
	fragment, args := s.retentionQuery(k, q.Get("archived"))
	where := "1=1" + fragment
	if v := q.Get("status"); v != "" {
		if k == "proxies" && v == "free" {
			where += " and status='approved' and not exists (select 1 from items ref where (ref.kind='instances' and ref.status!='archived' or ref.kind='tasks' and ref.status='working') and json_extract(ref.data,'$.Proxy')=items.id)"
		} else {
			where += " and status=?"
			args = append(args, v)
		}
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		where += " and (instr(lower(name),lower(?))>0 or instr(lower(id),lower(?))>0 or instr(lower(json_extract(data,'$.Label')),lower(?))>0 or instr(lower(json_extract(data,'$.IP')),lower(?))>0)"
		args = append(args, v, v, v, v)
	}
	if v := q.Get("target"); v != "" {
		where += " and json_extract(data,'$.Target')=?"
		args = append(args, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range []string{"Node", "Template", "Proxy", "Owner", "Provider", "Target", "Path"} {
		if v := q.Get(name); v != "" {
			where += " and json_extract(data,'$." + name + "')=?"
			args = append(args, v)
		}
	}
	if k == "calls" {
		if v, e := strconv.ParseInt(q.Get("from"), 10, 64); e == nil {
			where += " and updated>=?"
			args = append(args, v)
		}
		if v, e := strconv.ParseInt(q.Get("until"), 10, 64); e == nil {
			where += " and updated<?"
			args = append(args, v)
		}
	}
	var count int
	s.db.QueryRow("select count(*) from items where kind=? and "+where, append([]any{k}, args...)...).Scan(&count)
	order := map[string]any{"name": "name collate nocase,id", "oldest": "updated,id", "latency": "json_extract(data,\x27$.Latency\x27) desc,id"}[q.Get("sort")]
	if order == nil {
		order = "updated desc,id desc"
	}
	rows := s.match(k, where+" order by "+order.(string)+" limit ? offset ?", append(args, size, (page-1)*size)...)
	for idx := range rows {
		x := &rows[idx]
		x.Active = s.active[x.ID]
		if k == "nodes" {
			_, x.Used, _ = s.capacity(x.ID)
			s.describeNode(x)
			if (x.Status == "online" || x.Status == "locked") && !s.hasChannel(*x) {
				x.Note = "离线：业务通道不可用"
			}
			if (x.Status == "online" || x.Status == "locked") && !s.live(*x) {
				x.Note = "离线：心跳过期"
			}
		}
		if k == "groups" {
			x.Models = s.groupModels(*x)
		}
		if k == "instances" && x.Status == "ready" && !s.ready(*x) {
			x.Note = "节点不可用、冷却中或检测已过期"
		}
	}
	respond(w, 200, map[string]any{"rows": rows, "count": count, "page": page, "pageSize": size})
}
func (s *Center) overview(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := map[string]any{"lab": s.lab, "oauth": s.oauthAllowed("codex")}
	for _, k := range kinds {
		var n int
		s.db.QueryRow("select count(*) from items where kind=? and status not in ('archived','retired','revoked')", k).Scan(&n)
		data[k] = n
	}
	var online, live, count, ok, elapsed, ready int
	minSeen := now() - 30000
	if s.lab {
		minSeen = 0
	}
	s.db.QueryRow("select count(*) from items where kind='nodes' and status in ('online','locked') and json_extract(data,'$.Seen')>=?", minSeen).Scan(&online)
	s.db.QueryRow(`select count(*) from items i join items n on n.id=json_extract(i.data,'$.Node') where i.kind='instances' and i.status='ready' and n.status in ('online','locked') and json_extract(n.data,'$.Seen')>=? and json_extract(i.data,'$.Checked')>? and json_extract(i.data,'$.Expires')<=?`, minSeen, now()-90000, now()).Scan(&ready)
	s.db.QueryRow("select count(*),coalesce(sum(status='ok'),0),coalesce(sum(status!='denied'),0) from items where kind='calls' and updated>=?", now()-86400000).Scan(&count, &ok, &live)
	data["forwarded"] = live
	live = 0
	s.db.QueryRow("select cast(coalesce(avg(json_extract(data,'$.Latency')),0) as integer) from items where kind='calls' and status='ok' and updated>=?", now()-86400000).Scan(&elapsed)
	for _, n := range s.active {
		live += n
	}
	data["online"] = online
	data["ready"] = ready
	data["active"] = live / 2
	data["requests"] = count
	data["success"] = ok
	data["latency"] = elapsed
	bins := [24][2]int{}
	start := now()/3600000 - 23
	rs, err := s.db.Query("select updated/3600000,count(*),sum(status!='ok') from items where kind='calls' and updated>=? group by 1", start*3600000)
	if err == nil {
		for rs.Next() {
			var h int64
			var n, x int
			rs.Scan(&h, &n, &x)
			if h >= start && h < start+24 {
				bins[h-start] = [2]int{n, x}
			}
		}
		rs.Close()
	}
	data["bins"] = bins
	respond(w, 200, data)
}

func (s *Center) change(w http.ResponseWriter, r *http.Request) {
	var c Change
	if validChange(w, r, &c) != nil || len(c.Action) > 32 {
		s.log("audit", "拒绝无效操作", "error", "未声明的字段或模板覆盖", Item{})
		fail(w, 400, "请求无效")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.requiredAuth(r) {
		fail(w, 401, "登录已失效")
		return
	}
	if c.RequestID != "" {
		var id string
		if s.db.QueryRow("select result from ops where token=?", c.RequestID).Scan(&id) == nil {
			i, _, _ := s.get(id)
			respond(w, 200, map[string]any{"item": i, "repeated": true})
			return
		}
	}
	var i, before Item
	var b Secrets
	var e error
	var once string
	if c.Action == "create" {
		i, b, once, e = s.makeItem(c)
	} else {
		i, b, e = s.get(c.Item.ID)
		before = i
		if e == nil && (i.Kind == "instances" && c.Action == "archive" || c.Action == "remove") && i.Status == "archived" {
			respond(w, 200, map[string]any{"item": i})
			return
		}
		if e == nil && i.Kind == "nodes" && i.Stage == "升级中" && now()-i.Started > 900000 {
			i.Status = "locked"
			i.Stage = "升级超时，等待节点核对"
			i.Ticket = ""
		}
		if e == nil && i.Kind == "instances" && i.Ticket != "" {
			e = problem("变更未核对，不允许修改")
		}
		if e == nil {
			e = s.actionGuard(i, c)
		}
		if e == nil && s.authbusy[i.ID] {
			e = problem("授权处理中")
		}
		if e == nil && i.Status == "working" {
			e = problem("任务正在进行")
		}
		if e == nil && c.Item.Updated != 0 && i.Updated != c.Item.Updated && i.Kind != "nodes" {
			e = problem("数据已变化，请刷新")
		}
		if e == nil && c.Action != "rename" {
			if er := s.auditIntent(c, i); er != nil {
				fail(w, 503, "审计不可用，未执行变更")
				return
			}
		}
		if e == nil && s.handleRevision(w, i, b, c) {
			return
		}
		if e == nil {
			if slices.Contains([]string{"proxy", "trial", "verify", "deploy", "stop", "archive", "check", "restart"}, c.Action) {
				task, err := s.schedule(i, b, c)
				if err != nil {
					fail(w, 409, err.Error())
					return
				}
				if c.RequestID != "" {
					s.db.Exec("insert into ops values(?,?)", c.RequestID, task.ID)
				}
				respond(w, 202, map[string]any{"item": task})
				return
			}
			once, e = s.transition(&i, &b, c)
		}
	}
	if e != nil {
		s.log("audit", "变更未通过", "error", "请求已拒绝", i)
		if e == sql.ErrNoRows {
			fail(w, 404, "记录不存在")
		} else {
			fail(w, 409, e.Error())
		}
		return
	}
	if e = s.save(i, b); e != nil {
		fail(w, 409, e.Error())
		return
	}
	if c.RequestID != "" {
		s.db.Exec("insert into ops values(?,?)", c.RequestID, i.ID)
	}
	i, _, _ = s.get(i.ID)
	s.auditChange(c.Action, before, i, "")
	respond(w, 200, map[string]any{"item": i, "token": once})
}
func (s *Center) transition(i *Item, b *Secrets, c Change) (string, error) {
	op := c.Action
	if op == "resumeNode" && i.Kind == "nodes" && i.Status == "retired" && c.Confirm {
		key := "join_" + random(25)
		*b = Secrets{Hash: hash(key)}
		i.Status = "invited"
		i.Identity = ""
		i.Seen = 0
		i.Expires = now() + 600000
		return key, nil
	}
	if op == "recover" {
		return s.extra(i, b, c)
	}
	if i.Status == "archived" || i.Status == "retired" || i.Status == "revoked" {
		if op == "retire" || op == "revoke" {
			return "", nil
		}
		return "", problem("对象已停用")
	}
	usage := func(field string) int {
		var count int
		s.db.QueryRow("select count(*) from items where kind='instances' and status!='archived' and json_extract(data,'$."+field+"')=?", i.ID).Scan(&count)
		return count
	}
	switch i.Kind {
	case "templates":
		if op == "publish" && s.canPublish() && s.releaseSafe(*i) {
			i.Status = "published"
			i.Owner = "admin"
			i.Started = now()
			return "", nil
		}
		if op == "disable" && i.Status == "published" {
			i.Status = "disabled"
			return "", nil
		}
	case "instances":
		switch op {
		case "models":
			return "", s.modelPolicy(i, c)
		case "bind":
			if i.Status == "created" && i.Auth != "oauth" && b.Upstream == "" && c.Secret.Upstream != "" {
				b.Upstream = c.Secret.Upstream
				b.Hash = hash("account:" + b.Upstream)
				i.Mask = mask(b.Upstream)
				return "", nil
			}
		case "enable":
			if i.Verified && i.Mode == "api" && !i.Permanent && slices.Contains([]string{"running", "paused"}, i.Status) && now()-i.Checked < 90000 {
				if s.invalidRelease(*i) && !s.lab {
					return "", problem("模板已被安全隔离或归档")
				}
				i.Status = "ready"
				return "", nil
			}
		case "pause":
			if i.Status == "ready" {
				i.Status = "paused"
				return "", nil
			}
		}
	case "nodes":
		if op == "upgradeAgent" {
			return "", s.scheduleAgentUpgrade(i, c)
		}
		if i.Stage == "升级中" {
			return "", problem("正在升级节点")
		}
		if op == "nodePolicy" {
			if c.Item.ReserveCPU < 0 || c.Item.ReserveMB < 0 || int(c.Item.ReserveCPU) >= i.CPU || int(c.Item.ReserveMB) >= i.Memory {
				return "", problem("预留参数不能为负或超过节点容量")
			}
			i.ReserveCPU = c.Item.ReserveCPU
			i.ReserveMB = c.Item.ReserveMB
			i.Label = c.Item.Label
			i.Hosts = c.Item.Hosts
			return "", nil
		}
		if op == "renewCert" && !s.quiescent(*i) {
			return "", problem("请先等待在途任务结束")
		}
		if op == "renewCert" && b.ClusterCert != "" && c.Confirm {
			i.Auto = true
			return "", nil
		}
		if op == "approve" && i.Status == "pending" {
			i.Status = "online"
			return "", nil
		}
		if op == "pause" && i.Status == "online" {
			i.Status = "locked"
			return "", nil
		}
		if op == "maintenance" && s.live(*i) {
			if s.hasLease(i.ID) {
				return "", problem("请先等待部署或迁移结束")
			}
			i.Status = "maintenance"
			return "", nil
		}
		if op == "enable" && (i.Status == "maintenance" || i.Status == "locked") {
			if i.Status == "maintenance" {
				if !s.hasChannel(*i) {
					return "", problem("业务通道离线")
				}
				for _, v := range s.match("instances", "status='ready' and json_extract(data,'$.Node')=?", i.ID) {
					item, sec, _ := s.get(v.ID)
					item.Checked = 0
					item.Status = "isolated"
					item.Reason = "resume"
					item.Note = "退出维护，等待复检"
					s.save(item, sec)
				}
			}
			i.Status = "online"
			return "", nil
		}
		if op == "retire" {
			if s.hasLease(i.ID) {
				return "", problem("节点有未决迁移、预留或试运行任务")
			}
			if len(s.match("instances", "status='archived' and json_extract(data,'$.Node')=? and json_extract(data,'$.Runtime')<>''", i.ID)) > 0 && !c.Confirm {
				return "", problem("存在已归档卷，需要确认保留原机数据")
			}
			if n := usage("Node"); n > 0 {
				return "", problem("仍关联 %d 个实例", n)
			}
			if s.impact(*i)["jobs"].(int) > 0 {
				return "", problem("节点有未决任务")
			}
			if e := s.block(b.Hash); e != nil {
				return "", e
			}
			i.Status = "retired"
			b.Hash = ""
			return "", nil
		}
	case "proxies":
		if op == "approve" && i.Status == "tested" && i.IP != "" {
			if len(s.match("proxies", "status='approved' and id!=? and json_extract(data,'$.IP')=?", i.ID, i.IP)) > 0 {
				return "", problem("已有代理占用此出口 IP")
			}
			if _, err := s.db.Exec("insert or replace into exits values (?,?,?,?)", i.ID, i.Node, i.IP, i.Checked); err != nil {
				return "", problem("核验记录保存失败")
			}
			i.Status = "approved"
			return "", nil
		}
		if op == "disable" {
			if usage("Proxy") > 0 {
				return "", problem("仍有实例绑定此代理")
			}
			i.Status = "disabled"
			return "", nil
		}
	case "keys", "groups":
		switch op {
		case "disable":
			i.Status = "disabled"
			return "", nil
		case "enable":
			i.Status = "active"
			return "", nil
		case "revoke":
			if i.Kind == "keys" {
				s.cancelKey(i.ID)
				if err := s.block(b.Hash); err != nil {
					return "", err
				}
				if b.OldHash != "" {
					if err := s.block(b.OldHash); err != nil {
						return "", err
					}
				}
				i.Status = "revoked"
				b.Hash = ""
				return "", nil
			}
		case "rotate":
			if i.Kind == "keys" {
				if err := s.block(b.OldHash); err != nil {
					return "", err
				}
				b.OldHash = b.Hash
				if v := c.Item.GraceUntil; v > now() && v < now()+86400000 {
					if _, err := s.db.Exec("insert or replace into alias values(?,?,?)", b.Hash, i.ID, v); err != nil {
						return "", err
					}
					i.GraceUntil = v
				} else if err := s.block(b.Hash); err != nil {
					return "", err
				}
				token := "sk-sd-" + random(27)
				i.Mask = mask(token)
				b.Hash = hash(token)
				return token, nil
			}
		}
	}
	return s.extra(i, b, c)
}
