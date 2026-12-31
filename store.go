package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Only non-sensitive metadata is serialized for console lists.
type Item struct {
	KnownIn, KnownOut, KnownCache                                                                                            bool
	Offer                                                                                                                    string
	Runtime, Auth, Identity, Desired, Previous, Stage, Ticket, Owner, Reason, Registry, Comment                              string
	Generation, TTL, FirstMS, Input, Output, Cache, Disk, ReserveCPU, ReserveMB, Attempts, Started, RestoreUntil, GraceUntil int64
	Score, Route                                                                                                             string
	Auto, Streaming, Metered, Tools, Quarantine, Trial, Permanent                                                            bool
	Digests, Proof                                                                                                           map[string]string
	Checks                                                                                                                   []string
	ID, Kind, Name, Status, Note                                                                                             string
	Updated                                                                                                                  int64
	Version, Template, Image, Arch, Digest, Mode, Path, Mount, Entry, Provider, Region                                       string
	Args, Hosts, Protocols, Models, Members                                                                                  []string
	Params                                                                                                                   []Param
	Values                                                                                                                   map[string]string
	Node, Proxy, Target, Scheme, Host, IP, Mask, Label                                                                       string
	Port, CPU, Memory, Limit, Latency, Code                                                                                  int
	Checked, Seen, Expires                                                                                                   int64
	Verified, Builtin                                                                                                        bool
	Used, Active                                                                                                             int
}
type Param struct {
	Name, Type, Default string
	Required            bool
	Choices             []string
}
type Secrets struct {
	Admin, Login, Device, State, Account, OldHash, RegistryPass, ClusterCert, Nonce string
	User, Pass, Upstream, Local, Token, Hash                                        string
	Vars                                                                            map[string]string
}
type Center struct {
	dir         string
	archiveMu   sync.Mutex
	retiring    map[string]bool
	tests       func(context.Context, string, Job, streamFunc) (Result, error)
	slots       map[string]chan struct{}
	authbusy    map[string]bool
	processID   string
	db          *sql.DB
	box         cipher.AEAD
	mu          sync.Mutex
	lab         bool
	sessions    map[string]time.Time
	lastAttempt time.Time
	attempts    int
	links       map[string]chan *channel
	active      map[string]int
	cancels     map[string]map[string]context.CancelFunc
	seq         int
}

func random(size int) string {
	b := make([]byte, size)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func hash(x string) string { b := sha256.Sum256([]byte(x)); return hex.EncodeToString(b[:]) }
func now() int64           { return time.Now().UnixMilli() }
func newItem(k, name, status string) Item {
	return Item{Kind: k, ID: random(12), Name: name, Status: status}
}
func pack(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return string(b)
}

var protocols = []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/messages/count_tokens"}

func newBox(k []byte) (cipher.AEAD, error) {
	a, e := aes.NewCipher(k)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCMWithRandomNonce(a)
}
func openCenter(dir string, lab bool) (*Center, error) {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, "master.key")
	k, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if _, e := os.Stat(filepath.Join(dir, "store.db")); e == nil {
			return nil, problem("主密钥缺失，停止加载")
		}
		k = []byte(random(24))
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(k)
		f.Close()
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "store.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;PRAGMA busy_timeout=4000;
 create table if not exists leases(target text primary key,node text,proxy text,cpu integer,memory integer,disk integer,job text);
 create table if not exists meta(id text primary key,val text);
 create table if not exists items(id text primary key,kind text,name text collate nocase,status text,updated integer,data text,sealed blob,lookup text);
 create index if not exists ix_list on items(kind,status,updated);
 create unique index if not exists ix_title on items(kind,name) where kind not in ('calls','audit','tasks') and status<>'archived';
 create unique index if not exists ix_lookup on items(lookup) where lookup<>'';
 create unique index if not exists ix_owner on items(json_extract(data,'$.Proxy')) where kind='instances' and status<>'archived';
 create table if not exists cooldowns(owner text,model text,expires integer,primary key(owner,model));
 create table if not exists bindings(token text primary key,target text,expires integer);
 create table if not exists ops(token text primary key,result text);
 create table if not exists exits(proxy text,node text,address text,checked integer,primary key(proxy,node));
 `)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Center{dir: dir, processID: random(12), authbusy: map[string]bool{}, retiring: map[string]bool{}, slots: map[string]chan struct{}{}, db: db, box: box, lab: lab, sessions: map[string]time.Time{}, links: map[string]chan *channel{}, active: map[string]int{}, cancels: map[string]map[string]context.CancelFunc{}}
	if _, _, e := s.get("cliproxy"); e == sql.ErrNoRows {
		t := Item{ID: "cliproxy", Name: "CLIProxyAPI", Kind: "templates", Version: "8.1.42", Image: "eceasy/cli-proxy-api:v8.1.42", Mode: "api", Path: "/healthz", Port: 8317, Status: "published", Builtin: true, Arch: "multi", Hosts: []string{"api.openai.com", "api.anthropic.com", "generativelanguage.googleapis.com"}, Protocols: protocols}
		t.Status = "draft"
		t.Mount = "/root/.cli-proxy-api"
		if err = s.save(t, Secrets{}); err != nil {
			return nil, err
		}
	}
	if err = s.initSafety(); err != nil {
		db.Close()
		return nil, err
	}
	// In-flight control operations interrupted by restart require reconciliation.
	for _, k := range []string{"instances", "templates", "tasks"} {
		for _, i := range s.match(k, "status='working'") {
			v, b, e := s.get(i.ID)
			if e == nil {
				v.Status = "error"
				if k == "instances" {
					v.Status = "isolated"
					v.Verified = false
				}
				v.Note = "中心重启，需重新核验"
				s.save(v, b)
			}
		}
	}
	return s, nil
}
func (s *Center) save(i Item, b Secrets) error {
	i.Updated = max(now(), i.Updated+1)
	if i.Kind == "calls" && i.Started > 0 {
		i.Updated = i.Started
	}
	sealed := s.box.Seal(nil, nil, []byte(pack(b)), []byte(i.ID))
	_, e := s.db.Exec(`insert into items values(?,?,?,?,?,?,?,?) on conflict(id) do update set name=excluded.name,status=excluded.status,updated=excluded.updated,data=excluded.data,sealed=excluded.sealed,lookup=excluded.lookup`, i.ID, i.Kind, i.Name, i.Status, i.Updated, pack(i), sealed, b.Hash)
	if e != nil {
		if strings.Contains(e.Error(), "UNIQUE") {
			return problem("名称、凭证或出口已被占用")
		}
		return problem("保存失败")
	}
	return nil
}
func (s *Center) get(id string) (i Item, b Secrets, e error) {
	var data, enc []byte
	e = s.db.QueryRow("select data,sealed from items where id=?", id).Scan(&data, &enc)
	if e != nil {
		return
	}
	if e = json.Unmarshal(data, &i); e != nil {
		return
	}
	var v []byte
	v, e = s.box.Open(nil, nil, enc, []byte(id))
	if e == nil {
		e = json.Unmarshal(v, &b)
	}
	return
}
func (s *Center) byHash(value string) (Item, Secrets, error) {
	var id string
	e := s.db.QueryRow("select id from items where lookup=?", hash(value)).Scan(&id)
	if e != nil {
		return Item{}, Secrets{}, e
	}
	return s.get(id)
}
func (s *Center) match(k, where string, args ...any) []Item {
	list := []Item{}
	rs, e := s.db.Query("select data from items where kind=? and "+where, append([]any{k}, args...)...)
	if e != nil {
		return list
	}
	defer rs.Close()
	for rs.Next() {
		var v []byte
		var i Item
		if rs.Scan(&v) == nil && json.Unmarshal(v, &i) == nil {
			list = append(list, i)
		}
	}
	return list
}
func (s *Center) log(kind, name, status, note string, i Item) {
	a := newItem(kind, name, status)
	a.Target = i.ID
	a.Note = note
	a.Node = i.Node
	a.Template = i.Template
	a.Proxy = i.Proxy
	a.Generation = i.Generation
	a.Digest = i.Digest
	a.Runtime = i.Runtime
	a.IP = i.IP
	a.Owner = "admin"
	s.save(a, Secrets{})
}
func (s *Center) capacity(id string) (cpu, mem, count int) {
	s.db.QueryRow(`select coalesce(sum(json_extract(data,'$.CPU')),0),coalesce(sum(json_extract(data,'$.Memory')),0),count(*) from items where kind='instances' and status!='archived' and json_extract(data,'$.Node')=?`, id).Scan(&cpu, &mem, &count)
	var moreCPU, moreMem int
	s.db.QueryRow("select coalesce(sum(cpu),0),coalesce(sum(memory),0) from leases where node=?", id).Scan(&moreCPU, &moreMem)
	cpu += moreCPU
	mem += moreMem
	return
}
func mask(v string) string {
	if len(v) < 9 {
		return "••••"
	}
	return fmt.Sprintf("•••• %s", v[len(v)-4:])
}
