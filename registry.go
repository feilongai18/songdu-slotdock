package main

import (
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
)

type Change struct {
	Force, Confirm                  bool
	Expected, Callback, Code, State string
	Action                          string
	Item                            Item
	Secret                          Secrets
	RequestID                       string
}

var imagePattern = regexp.MustCompile("^[a-z0-9][a-z0-9._/-]{0,160}(:[A-Za-z0-9][A-Za-z0-9_.-]{0,80}|@sha256:[a-f0-9]{64})$")
var paramPattern = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,63}$")
var modelPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9:._/-]{0,120}$")
var pathPattern = regexp.MustCompile("^/[a-zA-Z0-9/_.-]{0,128}$")

func validateTemplate(t Item) error {
	if t.Mode == "api" && len(t.Protocols) == 1 && t.Protocols[0] == protocols[3] {
		return problem("计数接口不能单独作为推理协议")
	}
	if t.TTL < 0 || t.TTL > 600 {
		return problem("启动时限上限 600 秒")
	}
	if !imagePattern.MatchString(t.Image) || strings.HasSuffix(t.Image, ":latest") || strings.Contains(t.Image, "..") {
		return problem("请使用固定版本的镜像地址")
	}
	if t.Builtin && (!strings.HasPrefix(t.Image, "eceasy/cli-proxy-api:v8.") || t.ID != "cliproxy" && t.Target != "cliproxy") {
		return problem("内置模板不可编辑")
	}
	if t.Mode != "api" && t.Mode != "run" || t.Version == "" || !slices.Contains([]string{"arm64", "amd64", "multi"}, t.Arch) {
		return problem("请检查模板版本、架构与模式")
	}
	if t.Port < 0 || t.Port > 65535 || t.Path != "" && t.Port == 0 {
		return problem("端口或探针配置无效")
	}
	if t.Mode == "api" && (t.Port < 1 || t.Port > 65535 || t.Path == "" || len(t.Protocols) == 0 || len(t.Hosts) == 0) {
		return problem("网关服务需要端口、探针、协议和上游域名")
	}
	for _, endpoint := range t.Protocols {
		if !slices.Contains(protocols, endpoint) {
			return problem("不支持的协议")
		}
	}
	for _, h := range t.Hosts {
		if !outbound.ValidHost(h) || strings.ToLower(h) != h {
			return problem("请逐项输入小写域名")
		}
	}
	for _, p := range []string{t.Path, t.Mount, t.Entry} {
		if p != "" && (!pathPattern.MatchString(p) || path.Clean(p) != p || p == "/") {
			return problem("路径需为规范绝对路径")
		}
	}
	if t.Mount == "/var/run/docker.sock" || strings.HasPrefix(t.Mount, "/proc/") || strings.HasPrefix(t.Mount, "/sys/") || strings.HasPrefix(t.Mount, "/dev/") {
		return problem("禁止挂载系统控制路径")
	}
	if len(t.Params) > 30 || len(t.Args) > 40 {
		return problem("参数过多")
	}
	seen := map[string]bool{}
	for _, p := range t.Params {
		if strings.ContainsAny(p.Default, "\x00\r\n") || strings.Contains(p.Default, "$"+"{") {
			return problem("参数默认值禁止动态引用")
		}
		if p.Type == "enum" {
			if len(p.Choices) == 0 || p.Default != "" && !slices.Contains(p.Choices, p.Default) {
				return problem("枚举选项或默认值无效")
			}
			p.Type = "text"
		}
		if !paramPattern.MatchString(p.Name) || seen[p.Name] || strings.Contains(p.Name, "PROXY") || strings.HasPrefix(p.Name, "SLOTDOCK") || p.Name == "UPSTREAM_API_KEY" || !slices.Contains([]string{"text", "secret", "number", "boolean"}, p.Type) || p.Type == "secret" && p.Default != "" {
			return problem("请检查参数名、保留字段、类型或敏感默认值")
		}
		seen[p.Name] = true
	}
	for _, arg := range t.Args {
		if _, e := expandArgument(t, arg, nil); e != nil {
			return e
		}
	}
	return nil
}
func validateModels(models []string) bool {
	if len(models) == 0 || len(models) > 50 {
		return false
	}
	for _, m := range models {
		if !modelPattern.MatchString(m) {
			return false
		}
	}
	return true
}
func (s *Center) makeItem(c Change) (Item, Secrets, string, error) {
	v := c.Item
	v.Name = strings.TrimSpace(v.Name)
	if len([]rune(v.Name)) < 2 || len([]rune(v.Name)) > 64 {
		return Item{}, Secrets{}, "", problem("名称应为 2 至 64 字")
	}
	i := newItem(v.Kind, v.Name, "active")
	var secret Secrets
	var once string
	bad := func(msg string) (Item, Secrets, string, error) { return Item{}, Secrets{}, "", problem("%s", msg) }
	switch v.Kind {
	case "registries":
		i.Host = strings.ToLower(strings.TrimSpace(v.Host))
		if !outbound.ValidHost(i.Host) || i.Host == "localhost" {
			return bad("请填写仓库域名")
		}
		i.Label = v.Label
		i.Status = "pending"
		secret.User = c.Secret.User
		secret.RegistryPass = c.Secret.Pass
	case "templates":
		i.Version = v.Version
		i.Registry = v.Registry
		i.Comment = v.Comment
		i.TTL = v.TTL
		i.Tools = v.Tools
		i.Target = v.Target
		if i.Registry != "" {
			reg, _, er := s.get(i.Registry)
			if er != nil || reg.Kind != "registries" || reg.Status != "active" || !strings.HasPrefix(v.Image, reg.Host+"/") {
				return bad("镜像和批准的仓库不匹配")
			}
		}
		if !s.lab && i.Registry == "" && !(v.Builtin && strings.HasPrefix(v.Image, "eceasy/cli-proxy-api:v8.")) {
			return bad("请先登记并批准可信镜像仓库")
		}
		if v.Builtin && strings.HasPrefix(v.Image, "eceasy/cli-proxy-api:") {
			i.Builtin = true
			i.Target = "cliproxy"
			i.Mount = "/root/.cli-proxy-api"
		}
		i.Name = v.Name + " · " + v.Version
		i.Image = v.Image
		i.Mode = v.Mode
		i.Arch = v.Arch
		i.Entry = v.Entry
		i.Args = v.Args
		i.Port = v.Port
		i.Mount = v.Mount
		i.Path = v.Path
		i.Hosts = v.Hosts
		i.Protocols = v.Protocols
		i.Params = v.Params
		i.Status = "draft"
		if i.Builtin {
			i.Mount = "/root/.cli-proxy-api"
			i.Path = "/healthz"
			i.Port = 8317
			i.Mode = "api"
		}
		if e := validateTemplate(i); e != nil {
			return bad(e.Error())
		}
	case "nodes":
		if v.ReserveCPU < 0 || v.ReserveMB < 0 {
			return bad("预留资源不能为负")
		}
		i.Region = v.Region
		i.ReserveCPU = v.ReserveCPU
		i.ReserveMB = v.ReserveMB
		i.Hosts = v.Hosts
		i.Label = v.Label
		i.Expires = now() + 600000
		i.Status = "invited"
		once = "join_" + random(25)
		secret.Hash = hash(once)
		if s.lab {
			i.Status = "online"
			i.CPU = 4
			i.Memory = 8192
			i.Arch = "arm64"
			i.Seen = now()
			once = ""
		}
	case "proxies":
		i.Host = v.Host
		i.Port = v.Port
		i.Scheme = v.Scheme
		i.Region = v.Region
		i.Status = "unchecked"
		secret.User = c.Secret.User
		secret.Pass = c.Secret.Pass
		p := asProxy(i, secret)
		if _, e := p.URL(); e != nil {
			return bad(e.Error())
		}
		if ip, e := netip.ParseAddr(v.Host); e == nil && !outbound.ProxyAddress(ip, v.Port) {
			return bad("代理地址不在获准范围")
		}
	case "groups":
		if len(v.Members) == 0 || len(v.Members) > 100 {
			return bad("请选择 1 至 100 个组成员")
		}
		for _, id := range v.Members {
			m, _, e := s.get(id)
			if e != nil || m.Kind != "instances" || m.Mode != "api" || m.Status == "archived" {
				return bad("组内存在无效实例")
			}
			if i.Provider != "" && i.Provider != m.Provider {
				return bad("服务商必须一致")
			}
			i.Provider = m.Provider
		}
		i.Members = uniqueNames(v.Members)
	case "keys":
		t, _, e := s.get(v.Target)
		if e != nil || t.Kind != "instances" && t.Kind != "groups" || t.Mode == "run" || t.Status == "archived" {
			return bad("请选择合法的网关实例或分组")
		}
		if !validateModels(v.Models) || v.Limit < 1 || v.Limit > 1000 {
			return bad("模型或并发范围无效")
		}
		i.Target = t.ID
		i.Label = t.Name
		if !s.lab {
			for _, model := range v.Models {
				found := false
				for _, member := range s.candidates(i) {
					if s.availableModel(member, model, v.Protocols) && permits(member, model) {
						found = true
						break
					}
				}
				if !found {
					return bad("部分模型尚未通过授权和协议验证")
				}
			}
		}
		i.Models = v.Models
		i.Protocols = v.Protocols
		i.Limit = v.Limit
		i.Expires = v.Expires
		if i.Expires != 0 && i.Expires <= now() {
			return bad("过期时间无效")
		}
		if len(i.Protocols) == 0 {
			return bad("请选择协议")
		}
		for _, p := range i.Protocols {
			if !slices.Contains(protocols, p) {
				return bad("无效协议")
			}
		}
		once = "sk-sd-" + random(27)
		secret.Hash = hash(once)
		i.Mask = mask(once)
	case "instances":
		t, _, err := s.get(v.Template)
		if err != nil || t.Kind != "templates" || t.Status != "published" || t.Digest == "" {
			return bad("须先完成模板试运行并发布")
		}
		p, _, err := s.get(v.Proxy)
		if err != nil || p.Kind != "proxies" || p.Status != "approved" || p.IP == "" {
			return bad("请选择已核对 IP 的代理")
		}
		if len(s.match("tasks", "status='working' and json_extract(data,'$.Proxy')=?", p.ID)) > 0 {
			return bad("代理正在试运行，请等待完成")
		}
		if s.reserved(p.ID) {
			return bad("出口已被变更任务预留")
		}
		if v.Memory < 64 || v.CPU < 1 || v.Limit < 1 || v.Limit > 100 {
			return bad("至少 1 核、64 MiB，并发 1 至 100")
		}
		n, e := s.place(v, t, p)
		if e != nil {
			return bad(e.Error())
		}
		if !s.lab && !s.hasChannel(n) {
			return bad("目标节点业务通道不在线")
		}
		if !s.lab && !t.Builtin && t.Mode == "api" {
			for _, model := range v.Models {
				if !slices.Contains(t.Models, model) {
					return bad("模型未通过此模板的试运行")
				}
			}
		}
		if t.Mode == "api" && !validateModels(v.Models) {
			return bad("请选择有效模型")
		}
		if t.Builtin && !slices.Contains([]string{"openai-compatibility", "claude", "gemini", "codex"}, v.Provider) {
			return bad("上游渠道无效")
		}
		i.Node = n.ID
		i.Region = n.Region
		i.Label = n.Name
		i.Memory = v.Memory
		i.CPU = v.CPU
		i.Limit = v.Limit
		i.Proxy = p.ID
		i.IP = p.IP
		i.Template = t.ID
		if i.Digest == "" {
			i.Digest = t.Digest
		}
		i.Mode = t.Mode
		i.Provider = v.Provider
		if v.Disk < 0 {
			return bad("磁盘预算无效")
		}
		i.Disk = v.Disk
		i.Auto = v.Auto
		i.Comment = v.Comment
		i.Desired = "stopped"
		i.Generation = 1
		i.Auth = v.Auth
		if i.Auth == "" {
			i.Auth = "api"
		}
		if i.Auth != "api" && (i.Auth != "oauth" || !t.Builtin || !s.oauthAllowed(i.Provider)) {
			return bad("此渠道未开放 OAuth，请使用官方授权的 API Key")
		}
		if i.Auth == "oauth" && c.Secret.Upstream != "" {
			return bad("不可同时配置两种凭证")
		}
		secret.Admin = random(32)
		if d := t.Digests[n.Arch]; d != "" {
			i.Digest = d
		}
		i.Status = "created"
		i.Image = t.Image
		i.Version = t.Version
		i.Protocols = t.Protocols
		i.Models = v.Models
		i.Values = map[string]string{}
		secret.Vars = map[string]string{}
		for _, param := range t.Params {
			val := v.Values[param.Name]
			if val == "" {
				val = param.Default
			}
			if param.Type == "secret" {
				val = c.Secret.Vars[param.Name]
			}
			if param.Required && val == "" {
				return bad("缺少参数 " + param.Name)
			}
			if val != "" && param.Type == "enum" && !slices.Contains(param.Choices, val) {
				return bad("枚举值无效")
			}
			if val != "" && param.Type == "number" {
				if _, err := strconv.Atoi(val); err != nil {
					return bad("数字参数错误")
				}
			}
			if val != "" && param.Type == "boolean" && val != "true" && val != "false" {
				return bad("布尔参数错误")
			}
			if param.Type == "secret" {
				secret.Vars[param.Name] = val
			} else {
				i.Values[param.Name] = val
			}
		}
		secret.Local = random(32)
		if v.Provider == "" {
			i.Provider = "custom"
		}
		if c.Secret.Upstream != "" {
			secret.Upstream = c.Secret.Upstream
			secret.Hash = hash("account:" + c.Secret.Upstream)
			i.Mask = mask(c.Secret.Upstream)
		}
	default:
		return bad("未知类型")
	}
	return i, secret, once, nil
}
func asProxy(i Item, b Secrets) outbound.Proxy {
	return outbound.Proxy{Host: i.Host, Port: i.Port, Scheme: i.Scheme, User: b.User, Pass: b.Pass}
}
