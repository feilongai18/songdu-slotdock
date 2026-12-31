package main

import (
	"errors"
	"slices"
	"strings"
)

func (s *Center) renewKey(i *Item, b Secrets, c Change) (Secrets, error) {
	key := strings.TrimSpace(c.Secret.Upstream)
	if i.Auth == "oauth" || i.Mode != "api" || b.Upstream == "" || key == "" || !c.Confirm || key == b.Upstream || c.Expected != i.Mask {
		return b, errors.New("续期必须核对原凭据掩码，并确认属于同一账号")
	}
	if e := s.checkTrialKeys(c); e != nil {
		return b, e
	}
	b.Upstream = key
	b.Hash = hash("account:" + key)
	i.Mask = mask(key)
	return b, nil
}
func (s *Center) modelPolicy(i *Item, c Change) error {
	if i.Kind != "instances" || i.Mode != "api" || !i.Verified || !c.Confirm {
		return errors.New("请先完成推理验证")
	}
	keep := c.Item.Checks
	if len(keep) == 0 || !validateModels(keep) {
		return errors.New("请至少选择一个模型")
	}
	for _, model := range keep {
		if !s.availableModel(*i, model, i.Protocols) {
			return problem("模型 %s 未验证", model)
		}
	}
	i.Checks = keep
	return nil
}
func permits(i Item, model string) bool {
	return len(i.Checks) == 0 || slices.Contains(i.Checks, model)
}
func (s *Center) keyScope(key Item, m payload, route string) bool {
	for _, i := range s.candidates(key) {
		if i.Status != "archived" && permits(i, m.Model) && slices.Contains(i.Models, m.Model) && slices.Contains(i.Protocols, route) {
			if i.Verified && !hasProof(i, m.Model, route, m.Stream) {
				continue
			}
			return true
		}
	}
	return false
}
func (s *Center) budget(node Item) int64 {
	if node.Disk <= 0 {
		return 0
	}
	var reserved int64
	s.db.QueryRow("select coalesce(sum(json_extract(data,'$.Disk')),0) from items where kind='instances' and json_extract(data,'$.Node')=?", node.ID).Scan(&reserved)
	var staged int64
	s.db.QueryRow("select coalesce(sum(disk),0) from leases where node=?", node.ID).Scan(&staged)
	return max(0, node.Disk-reserved-staged)
}
func (s *Center) auditChange(op string, before, after Item, task string) {
	rec := newItem("audit", actionName(op)+" · "+after.Name, "ok")
	rec.Started = now()
	rec.Owner = "admin"
	rec.Target = after.ID
	rec.Template = after.Template
	rec.Node = after.Node
	rec.Proxy = after.Proxy
	rec.Generation = after.Generation
	rec.IP = after.IP
	rec.Ticket = task
	summary := func(i Item) string {
		if i.ID == "" {
			return "新建"
		}
		return strings.Join([]string{i.Status, i.Version, i.Node, i.IP, i.Mask}, " ")
	}
	rec.Note = strings.TrimSpace(summary(before)) + " → " + strings.TrimSpace(summary(after))
	s.save(rec, Secrets{})
}

func uniqueNames(vals []string) []string {
	out := []string{}
	for _, v := range vals {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
func (s *Center) groupModels(g Item) []string {
	var names []string
	for _, id := range g.Members {
		i, _, err := s.get(id)
		if err != nil || i.Status == "archived" {
			continue
		}
		for _, m := range i.Models {
			if permits(i, m) && s.availableModel(i, m, i.Protocols) {
				names = append(names, m)
			}
		}
	}
	return uniqueNames(names)
}
func (s *Center) hasLease(node string) bool {
	var n int
	if s.db.QueryRow("select count(*) from leases where node=?", node).Scan(&n) != nil || n > 0 {
		return true
	}
	return len(s.match("tasks", "status in ('working','uncertain') and json_extract(data,'$.Node')=? limit 1", node)) > 0
}
