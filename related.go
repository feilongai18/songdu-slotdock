package main

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *Center) related(w http.ResponseWriter, r *http.Request) {
	page, limit := pageArgs(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	target := r.PathValue("id")
	i, _, err := s.get(target)
	if err != nil {
		fail(w, 404, "对象不存在")
		return
	}
	var where string
	switch i.Kind {
	case "nodes", "templates", "proxies":
		key := map[string]string{"nodes": "Node", "templates": "Template", "proxies": "Proxy"}[i.Kind]
		where = "kind='instances' and status!='archived' and json_extract(data,'$." + key + "')=?1"
	case "groups", "instances":
		where = `kind='keys' and status!='revoked' and (json_extract(data,'$.Target')=?1 or json_extract(data,'$.Target') in(select g.id from items g,json_each(g.data,'$.Members') m where g.kind='groups' and m.value=?1))`
	case "registries":
		where = "kind='templates' and status!='archived' and json_extract(data,'$.Registry')=?1"
	default:
		fail(w, 400, "此对象没有可查看的下级关系")
		return
	}
	var count int
	if s.db.QueryRow("select count(*) from items where "+where, target).Scan(&count) != nil {
		fail(w, 500, "无法核对关联对象")
		return
	}
	rs, e := s.db.Query("select id,name,status from items where "+where+" order by name,id limit ?2 offset ?3", target, limit, (page-1)*limit)
	if e != nil {
		fail(w, 500, "读取影响范围失败")
		return
	}
	defer rs.Close()
	type association struct {
		ID, Name, Status string
		Active           int
	}
	rows := []association{}
	for rs.Next() {
		var x association
		if rs.Scan(&x.ID, &x.Name, &x.Status) == nil {
			x.Active = s.active[x.ID]
			rows = append(rows, x)
		}
	}
	respond(w, 200, map[string]any{"rows": rows, "count": count, "page": page, "pageSize": limit})
}
func (s *Center) tryRequest(r *http.Request) bool {
	// Privileged changes require the authenticated management channel.
	return r.Method == http.MethodPost && r.Header.Get("X-SlotDock") == "1" && s.requiredAuth(r)
}
func (s *Center) actionGuard(i Item, c Change) error {
	if s.lab {
		return nil
	}
	if slicesStatus(c.Action, "archive", "remove", "revoke", "retire", "recover", "members", "rotate", "approveRegistry", "upgradeAgent", "quarantine", "stop", "verify", "trial", "deploy", "refresh", "maintenance") && !c.Confirm {
		return problem("请先确认对象和影响范围")
	}
	if c.Force && !c.Confirm {
		return problem("强制操作须再次确认")
	}
	if i.Kind == "instances" && slicesStatus(c.Action, "deploy", "restart", "check", "verify", "bind", "archive") && i.Ticket != "" {
		return problem("请先核对未完成的运行变更")
	}
	if i.Kind == "nodes" && c.Action == "retire" && !s.live(i) && i.Status != "invited" && i.Status != "pending" && i.Status != "maintenance" {
		return problem("离线节点须先核对资源，不能直接退役")
	}
	return nil
}
func (s *Center) invalidRelease(i Item) bool {
	t, _, e := s.get(i.Template)
	return e != nil || t.Quarantine || t.Status == "archived"
}
func (s *Center) describeNode(n *Item) {
	if !s.live(*n) || !s.hasChannel(*n) {
		return
	}
	cpu, mem, _ := s.capacity(n.ID)
	n.Score = strings.Join([]string{
		"可用 CPU " + strconv.Itoa(max(n.CPU-cpu-int(n.ReserveCPU), 0)),
		"可用内存 " + strconv.Itoa(max(n.Memory-mem-int(n.ReserveMB), 0)) + " MiB",
		"可用磁盘 " + strconv.FormatInt(s.budget(*n), 10) + " MiB",
	}, " · ")
}
