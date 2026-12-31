package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The append-only ledger lives outside a database snapshot. A missing or
// unreadable history always suspends previously issued credentials.
func (s *Center) ledger() string { return filepath.Join(s.dir, "revocations.log") }
func (s *Center) initSafety() error {
	_, e := s.db.Exec(`create table if not exists blocked(fingerprint text primary key);
 create table if not exists history(id text primary key, stamp integer, sealed blob);
 create table if not exists alias(fingerprint text primary key, owner text, expires integer);
 create table if not exists channels(node text, arch text, digest text, template text, primary key(node,template));`)
	if e != nil {
		return e
	}
	var mark string
	_ = s.db.QueryRow("select val from meta where id='ledger'").Scan(&mark)
	file, err := os.Open(s.ledger())
	intact := false
	if err == nil {
		defer file.Close()
		scan := bufio.NewScanner(file)
		if scan.Scan() && scan.Text() == mark && mark != "" {
			intact = true
			for scan.Scan() {
				v := scan.Text()
				if len(v) != 64 {
					intact = false
					break
				}
				if _, e = s.db.Exec("insert or ignore into blocked values(?)", v); e != nil {
					return e
				}
			}
			if scan.Err() != nil {
				intact = false
			}
		}
	}
	if !intact {
		// Never silently trust an old backup's active keys.
		if _, e = s.db.Exec("insert or ignore into blocked select lookup from items where kind in ('keys','nodes') and lookup<>'';insert or ignore into blocked select fingerprint from alias"); e != nil {
			return e
		}
		mark = random(24)
		if err == nil {
			return errors.New("撤销账本不匹配，已拒绝启动；请使用恢复命令生成隔离副本")
		}
		if !os.IsNotExist(err) {
			return err
		}
		if e = os.WriteFile(s.ledger(), []byte(mark+"\n"), 0600); e != nil {
			return e
		}
		_, e = s.db.Exec("insert or replace into meta values('ledger',?)", mark)
		if e != nil {
			return e
		}
	}
	_, e = s.db.Exec(`update items set status='revoked',data=json_set(data,'$.Status','revoked') where kind='keys' and lookup in(select fingerprint from blocked);
 update items set status='retired',data=json_set(data,'$.Status','retired') where kind='nodes' and lookup in(select fingerprint from blocked)`)
	return e
}
func (s *Center) block(fp string) error {
	if fp == "" {
		return nil
	}
	f, e := os.OpenFile(s.ledger(), os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return problem("撤销账本不可写")
	}
	defer f.Close()
	if _, e = f.WriteString(fp + "\n"); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	_, e = s.db.Exec("insert or ignore into blocked values(?)", fp)
	return e
}
func (s *Center) lookupKey(token string) (Item, Secrets, error) {
	if !strings.HasPrefix(token, "sk-sd-") {
		return Item{}, Secrets{}, sql.ErrNoRows
	}
	fp := hash(token)
	var id string
	e := s.db.QueryRow(`select id from items where kind='keys' and (lookup=? or id in (select owner from alias where fingerprint=? and expires>?)) and not exists(select 1 from blocked where fingerprint=?)`, fp, fp, now(), fp).Scan(&id)
	if e != nil {
		return Item{}, Secrets{}, e
	}
	return s.get(id)
}
func (s *Center) backup() (Item, error) {
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	t := newItem("backups", time.Now().UTC().Format("2006-01-02 15:04:05")+" UTC · "+random(3), "ok")
	dir := filepath.Join(s.dir, "backups")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return t, e
	}
	draft := filepath.Join(dir, t.ID+".partial")
	if _, e := s.db.Exec("vacuum into ?", draft); e != nil {
		return t, e
	}
	b, e := os.ReadFile(draft)
	if e != nil {
		return t, e
	}
	t.Digest = hash(string(b))
	t.Used = len(b)
	enc := s.box.Seal(nil, nil, b, []byte(t.ID))
	if e = os.WriteFile(filepath.Join(dir, t.ID+".sdb"), enc, 0600); e != nil {
		return t, e
	}
	if e = os.Remove(draft); e != nil {
		return t, e
	}
	t.Note = "加密元数据快照，不含独立主密钥或外部卷"
	if e = s.save(t, Secrets{}); e != nil {
		return t, e
	}
	s.log("audit", "备份管理数据", "ok", t.Name, t)
	return t, nil
}
func restoreBackup(dir, id, out string) error {
	if !resourceID.MatchString(id) || out == "" {
		return errors.New("指定 --snapshot 与未使用的 --out 目录")
	}
	src := filepath.Join(dir, "center")
	key, e := os.ReadFile(filepath.Join(src, "master.key"))
	if e != nil {
		return e
	}
	box, e := newBox(key)
	if e != nil {
		return e
	}
	b, e := os.ReadFile(filepath.Join(src, "backups", id+".sdb"))
	if e != nil {
		return e
	}
	data, e := box.Open(nil, nil, b, []byte(id))
	if e != nil {
		return errors.New("无法校验快照")
	}
	if e = os.Mkdir(out, 0700); e != nil {
		return e
	}
	dest := filepath.Join(out, "center")
	if e = os.Mkdir(dest, 0700); e != nil {
		return e
	}
	for _, part := range []struct {
		name  string
		bytes []byte
	}{{"master.key", key}, {"store.db", data}} {
		if e = os.WriteFile(filepath.Join(dest, part.name), part.bytes, 0600); e != nil {
			return e
		}
	}
	// A restore never re-enables pre-restore API keys or node tokens.
	db, e := sql.Open("sqlite", filepath.Join(dest, "store.db"))
	if e != nil {
		return e
	}
	defer db.Close()
	var ok string
	if e = db.QueryRow("pragma integrity_check").Scan(&ok); e != nil || ok != "ok" {
		return problem("完整性检查未通过")
	}
	_, e = db.Exec(`update items set status='isolated',data=json_set(data,'$.Status','isolated','$.Verified',json('false'),'$.Desired','stopped','$.Note','恢复后待核验') where kind='instances' and status!='archived';
 update items set status='disabled', data=json_set(data,'$.Status','disabled') where kind='groups'`)
	if e != nil {
		return e
	}
	fmt.Println("已写入新的隔离目录。恢复启动会封存所有旧密钥和节点令牌。")
	return nil
}
func (s *Center) periodic(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			var last int64
			s.db.QueryRow("select coalesce(max(updated),0) from items where kind='backups'").Scan(&last)
			if now()-last >= 86400000 {
				if _, e := s.backup(); e != nil {
					s.log("audit", "定时备份失败", "error", "检查可用空间", Item{})
				}
			}
			s.mu.Unlock()
		}
	}
}
func (s *Center) impact(i Item) map[string]any {
	var fixed, members, jobs int
	s.db.QueryRow(`select count(*) from items where kind='keys' and status!='revoked' and (json_extract(data,'$.Target')=? or json_extract(data,'$.Target') in(select g.id from items g,json_each(g.data,'$.Members') m where g.kind='groups' and m.value=?))`, i.ID, i.ID).Scan(&fixed)
	s.db.QueryRow(`select count(*) from items where kind='instances' and status!='archived' and ? in(json_extract(data,'$.Template'),json_extract(data,'$.Node'),json_extract(data,'$.Proxy'))`, i.ID).Scan(&members)
	s.db.QueryRow("select count(*) from items where kind='tasks' and status='working' and json_extract(data,'$.Node')=?", i.ID).Scan(&jobs)
	return map[string]any{"keys": fixed, "members": members, "active": s.active[i.ID], "jobs": jobs}
}
func (s *Center) extra(i *Item, b *Secrets, c Change) (string, error) {
	v := c.Item
	switch c.Action {
	case "rename":
		if len([]rune(strings.TrimSpace(v.Name))) < 2 || len(v.Name) > 128 || !slices.Contains([]string{"instances", "nodes", "proxies", "groups", "keys"}, i.Kind) {
			return "", problem("请检查名称")
		}
		i.Name = strings.TrimSpace(v.Name)
		i.Comment = v.Comment
	case "members":
		if i.Kind != "groups" {
			return "", problem("请选择分组")
		}
		g, _, _, err := s.makeItem(Change{Item: Item{Kind: "groups", Name: i.Name, Members: v.Members}})
		if err != nil {
			return "", err
		}
		if i.Provider != g.Provider {
			return "", problem("不能跨服务商替换成员")
		}
		i.Members = g.Members
	case "approveRegistry", "disableRegistry":
		if i.Kind != "registries" {
			return "", problem("无效仓库")
		}
		i.Status = "active"
		if c.Action == "disableRegistry" {
			i.Status = "disabled"
		}
	case "editTemplate", "editProxy":
		desired := map[string]any{"editTemplate": "templates", "editProxy": "proxies"}[c.Action]
		if i.Kind != desired || i.Builtin || i.Kind == "templates" && i.Status == "published" {
			return "", problem("发布版本只允许复制，不允许原地修改")
		}
		if i.Kind == "proxies" && s.impact(*i)["members"].(int) > 0 {
			return "", problem("使用中的代理请通过更换出口操作")
		}
		if i.Kind == "templates" && i.Digest != "" && i.Status != "tested" {
			return "", problem("已验证版本不可直接覆盖")
		}
		c.Item.Kind = i.Kind
		if c.Secret.Pass == "" && c.Action == "editProxy" && !c.Force {
			c.Secret.Pass = b.Pass
			c.Secret.User = b.User
		}
		n, sec, _, err := s.makeItem(c)
		if err != nil {
			return "", err
		}
		n.ID = i.ID
		n.Updated = i.Updated
		*i = n
		*b = sec
	case "recover":
		if i.Status == "archived" && slices.Contains([]string{"templates", "proxies"}, i.Kind) {
			if i.Kind == "templates" {
				i.Status = "disabled"
			} else {
				i.Status = "unchecked"
			}
			return "", nil
		}
		if i.Kind != "instances" || i.Status != "archived" {
			return "", problem("只能恢复归档实例")
		}
		p, _, err := s.get(i.Proxy)
		if err != nil || p.Status != "approved" {
			return "", problem("请先核验代理")
		}
		if b.Upstream != "" {
			b.Hash = hash("account:" + b.Upstream)
		} else if b.Account != "" {
			b.Hash = hash("identity:" + b.Account)
		}
		i.Status = "stopped"
		if i.Runtime == "" {
			i.Status = "created"
		}
		i.Desired = "stopped"
		i.Verified = false
		i.Proof = nil
		i.Note = "已恢复，需重新核验并手动授权"
	case "remove":
		if i.Kind != "templates" && i.Kind != "proxies" || i.Builtin {
			return "", problem("禁止移除此类型")
		}
		if s.impact(*i)["members"].(int) > 0 {
			return "", problem("仍有实例引用")
		}
		if i.Kind == "templates" && len(s.match("snapshots", "json_extract(data,'$.Template')=?", i.ID)) > 0 {
			return "", problem("仍被快照引用")
		}
		if !c.Confirm {
			return "", problem("需要确认归档")
		}
		i.Status = "archived"
	default:
		return "", problem("当前状态不允许此操作")
	}
	return "", nil
}
func (s *Center) reserved(id string) bool {
	var n int
	e := s.db.QueryRow("select count(*) from leases where proxy=?", id).Scan(&n)
	return e != nil || n > 0
}
func decodeHistory(b []byte, dst any) error { return json.Unmarshal(b, dst) }
