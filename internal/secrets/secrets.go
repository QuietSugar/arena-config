package secrets

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Secrets 是 secrets.json 的根结构。wstunnel / sync_alias 等已退役字段不在结构里：
// 出现了会被 rejectUnknownFields 明确拒绝（不静默忽略）。
//
// 单目标化（v2）：别名固定为 target / transit / github，不再从 JSON 读取；
// hosts.github 整块可选（不提供即没有 git 远程）；tooling 整块可选。
type Secrets struct {
	Schema   string    `json:"schema"`
	SSHKeys  []SSHKey  `json:"ssh_keys"`
	Hosts    Hosts     `json:"hosts"`
	HostKeys []HostKey `json:"host_keys"`
	Tooling  Tooling   `json:"tooling"`
}

// 固定别名（单目标）：ssh config 里 Host 行的名字，也是 host_keys 的 alias 取值。
const (
	TargetAlias  = "target"
	TransitAlias = "transit"
	GithubAlias  = "github"
)

// DefaultRemoteRoot 是 arena sync 省略远端路径时的默认值。
// 特意放在 /tmp 下：即使带了 --delete 也只影响这份临时目录，不会误伤真实工作目录。
const DefaultRemoteRoot = "/tmp/arena"

type SSHKey struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // private | public
	Mode    string `json:"mode"` // 八进制字符串，如 "600"
	DataB64 string `json:"data_b64"`
}

type Hosts struct {
	Target  TargetHost  `json:"target"`
	Transit TransitHost `json:"transit"`
	Github  *GithubHost `json:"github,omitempty"` // 可选：nil 表示不配置 GitHub deploy key
}

type TargetHost struct {
	Hostname string `json:"hostname"` // 反向隧道入口（通常是 127.0.0.1）
	Port     int    `json:"port"`
	User     string `json:"user"`
	Key      string `json:"key"`
}

type TransitHost struct {
	Host string `json:"host"`
	User string `json:"user"`
	Key  string `json:"key"`
}

type GithubHost struct {
	SSHHost  string `json:"ssh_host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Key      string `json:"key"`
	CloneURL string `json:"clone_url"`
}

type HostKey struct {
	Alias       string `json:"alias"` // target | transit | github
	KeyType     string `json:"key_type"`
	KeyB64      string `json:"key_b64"`
	Fingerprint string `json:"fingerprint"` // 仅校验用；可为空
	// Hostname / Port 仅对 alias=target 生效：显式覆盖 hosts.target 的入口地址，
	// 用于同机多隧道（不同 REMOTE_PORT 指向不同机器）时各自钉扎指纹。
	Hostname string `json:"hostname,omitempty"`
	Port     int    `json:"port,omitempty"`
}

// Tooling 是可选的派生配置；整块缺省时由 hosts 推导。
type Tooling struct {
	// SecretPatterns 显式模式串（ERE）；缺省时由 hosts 里的 IP/域名自动推导。
	SecretPatterns []string `json:"secret_patterns,omitempty"`
	// DefaultRemoteRoot 缺省时用 DefaultRemoteRoot（/tmp/arena）。路径每次也可在命令行指定。
	DefaultRemoteRoot string `json:"default_remote_root,omitempty"`
	// ExpectedPubkey 可选：若给出，bootstrap 会校验私钥推导出的公钥与之相符。
	// 缺省时 bootstrap 退回"私钥可解析"检查（导入时的私钥↔.pub 配对校验仍然生效）。
	ExpectedPubkey string `json:"expected_pubkey,omitempty"`
}

var schemaRe = regexp.MustCompile(`^arena-secrets/\d+$`)

// retiredFields 是"以前合法、现在退役"的字段：报错时要解释怎么改，而不是只说"不认识"。
var retiredFields = map[string]string{
	"wstunnel":           "wss/443 主通道已移除，整段删掉即可（本工具只走 SSH/22 + 反向隧道）",
	"tooling.sync_alias": "单目标化后别名固定为 target，删掉这一行即可（sync 不再读它）",
	"sync_alias":         "单目标化后别名固定为 target，删掉这一行即可",
}

// annotations 是无语义的自由注解块，允许出现（不想逼用户删掉自己的备注）。
var annotationsAllowed = map[string]bool{"annotations": true}

func rejectUnknownFields(data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("JSON 解析失败：%w", err)
	}
	var bad []string
	walkUnknown(v, "", &bad)
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	lines := make([]string, 0, len(bad))
	for _, path := range bad {
		msg := fmt.Sprintf("  %s —— 不是当前 schema 的字段", path)
		for key, hint := range retiredFields {
			if path == key || strings.HasSuffix(path, "."+key) {
				msg += "；" + hint
				break
			}
		}
		lines = append(lines, msg)
	}
	return fmt.Errorf("secrets.json 含当前 schema 不认识的字段（本工具不兼容旧格式，也不做自动改写）：\n%s\n"+
		"对照 `arena import --print-schema` 改掉即可；确认无误后重新导入。", strings.Join(lines, "\n"))
}

// walkUnknown 递归找出不在结构定义里的字段路径（数组用 [] 表示）。
func walkUnknown(v any, prefix string, bad *[]string) {
	switch x := v.(type) {
	case map[string]any:
		allowed := structFields(prefix)
		for k, child := range x {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			if prefix == "" && annotationsAllowed[k] {
				continue
			}
			if allowed != nil && !allowed[k] {
				*bad = append(*bad, path)
				continue
			}
			walkUnknown(child, path, bad)
		}
	case []any:
		for _, child := range x {
			walkUnknown(child, prefix+"[]", bad)
		}
	}
}

// structFields 返回某层允许的 JSON 字段名；未定义的层（如 tooling 内自由键）返回 nil 表示不检查。
func structFields(prefix string) map[string]bool {
	set := func(names ...string) map[string]bool {
		m := make(map[string]bool, len(names))
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	switch prefix {
	case "":
		return set("schema", "ssh_keys", "hosts", "host_keys", "tooling")
	case "ssh_keys[]":
		return set("name", "kind", "mode", "data_b64")
	case "hosts":
		return set("target", "transit", "github")
	case "hosts.target":
		return set("hostname", "port", "user", "key")
	case "hosts.transit":
		return set("host", "user", "key")
	case "hosts.github":
		return set("ssh_host", "port", "user", "key", "clone_url")
	case "host_keys[]":
		return set("alias", "key_type", "key_b64", "fingerprint", "hostname", "port")
	case "tooling":
		return set("secret_patterns", "default_remote_root", "expected_pubkey")
	}
	return nil
}

// Parse 解析并校验 secrets.json；返回的 Secrets 可直接用于后续派生。
//
// 严格模式（默认）：**只接受当前 schema 的字段**。旧格式（自定义 alias、
// 已退役的 wstunnel / sync_alias、拼错的字段名）一律带着改法报错，
// 绝不静默忽略 —— 静默忽略的后果是"导入成功但环境是坏的"。
// 唯一的豁免名单是 annotations（自由注解，无任何语义）。
// 需要放行额外的协作字段时用 ParseLenient（对应 ARENA_IMPORT_STRICT=0）。
func Parse(data []byte) (*Secrets, error) { return parse(data, true) }

// ParseLenient 与 Parse 相同，但忽略未知字段（仅供显式选择宽松模式的调用方使用）。
func ParseLenient(data []byte) (*Secrets, error) { return parse(data, false) }

func parse(data []byte, strict bool) (*Secrets, error) {
	var s Secrets
	if strict {
		if err := rejectUnknownFields(data); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("JSON 解析失败：%w", err)
	}
	if !schemaRe.MatchString(s.Schema) {
		return nil, fmt.Errorf("schema 字段不合法：%q（应为 arena-secrets/1）", s.Schema)
	}
	if s.Schema != "arena-secrets/1" {
		return nil, fmt.Errorf("schema 主版本不支持：%s（本工具支持 arena-secrets/1）", s.Schema)
	}
	if len(s.SSHKeys) == 0 {
		return nil, fmt.Errorf("缺少必需字段：ssh_keys")
	}
	t := s.Hosts.Target
	for _, kv := range []struct{ name, val string }{
		{"hosts.target.hostname", t.Hostname}, {"hosts.target.user", t.User},
		{"hosts.target.key", t.Key},
		{"hosts.transit.host", s.Hosts.Transit.Host},
		{"hosts.transit.user", s.Hosts.Transit.User}, {"hosts.transit.key", s.Hosts.Transit.Key},
	} {
		if kv.val == "" {
			return nil, fmt.Errorf("缺少必需字段：%s", kv.name)
		}
	}
	if t.Port == 0 {
		return nil, fmt.Errorf("缺少必需字段：hosts.target.port")
	}
	if g := s.Hosts.Github; g != nil {
		for _, kv := range []struct{ name, val string }{
			{"hosts.github.ssh_host", g.SSHHost}, {"hosts.github.user", g.User},
			{"hosts.github.key", g.Key},
		} {
			if kv.val == "" {
				return nil, fmt.Errorf("缺少必需字段：%s", kv.name)
			}
		}
		if g.Port == 0 {
			return nil, fmt.Errorf("缺少必需字段：hosts.github.port")
		}
	}
	if s.Tooling.DefaultRemoteRoot == "" {
		s.Tooling.DefaultRemoteRoot = DefaultRemoteRoot
	}
	if err := s.validateRefs(); err != nil {
		return nil, err
	}
	return &s, nil
}

// validateRefs 校验 JSON 内部引用自洽。这些错误以前要到很久以后才暴露：
// hosts.*.key 指向不存在的 key → ssh 报 "identity file not accessible"；
// host_keys[].alias 写成旧格式的自定义别名 → 条目被静默丢弃 → known_hosts 为空 →
// 一律报 "Host key verification failed"。**不兼容旧格式，不等于可以静默降级**：
// 这里在导入时就带着改法报错，绝不落盘半套环境。
func (s *Secrets) validateRefs() error {
	names := map[string]bool{}
	for _, k := range s.SSHKeys {
		names[k.Name] = true
	}
	type keyRef struct{ path, name string }
	refs := []keyRef{
		{"hosts.target.key", s.Hosts.Target.Key},
		{"hosts.transit.key", s.Hosts.Transit.Key},
	}
	if g := s.Hosts.Github; g != nil {
		refs = append(refs, keyRef{"hosts.github.key", g.Key})
	}
	for _, r := range refs {
		if !names[r.name] {
			return fmt.Errorf("%s 指向不存在的密钥 %q —— ssh_keys 里只有：%s；"+
				"请改成其中一个名字（文件名必须与 ssh_keys[].name 完全一致）",
				r.path, r.name, strings.Join(sortedNames(names), ", "))
		}
	}
	for i, hk := range s.HostKeys {
		switch hk.Alias {
		case TargetAlias, TransitAlias, GithubAlias:
			continue
		}
		hint := ""
		if hk.Alias == "" {
			hint = "（该字段缺失）"
		}
		return fmt.Errorf("host_keys[%d].alias = %q 不是合法别名%s —— 单目标模型只接受 "+
			"target / transit / github，不再支持自定义别名；"+
			"旧格式请改写：目标机条目用 \"alias\": \"target\"（目标机换了机器时，另加 hostname/port 指定入口）",
			i, hk.Alias, hint)
	}
	return nil
}

func sortedNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TargetKeyAlias 返回 target 主机公钥对应的 known_hosts 主机名：
// 优先用 host_keys 里显式给出的 hostname/port（同机多隧道时钉扎另一台机器），
// 否则用 hosts.target。ssh config 的 HostKeyAlias 与 known_hosts 行名都取自这里。
func (s *Secrets) TargetKeyAlias() string {
	t := s.Hosts.Target
	host, port := t.Hostname, t.Port
	for _, hk := range s.HostKeys {
		if hk.Alias != TargetAlias {
			continue
		}
		if hk.Hostname != "" {
			host = hk.Hostname
		}
		if hk.Port != 0 {
			port = hk.Port
		}
		break
	}
	return BracketName(host, port)
}

// BracketName 生成 ssh 的 host 标识：22 端口省略端口号，否则 [host]:port。
func BracketName(host string, port int) string {
	if port == 22 {
		return host
	}
	return fmt.Sprintf("[%s]:%d", host, port)
}

// HasGithub 报告是否配置了 GitHub deploy key。
func (s *Secrets) HasGithub() bool { return s.Hosts.Github != nil }

// DerivedSecretPatterns 返回用于 pre-commit / arena scan 的模式串：
// 显式给出的优先；否则从 hosts 里的地址自动推导（regexp.QuoteMeta 转义）。
func (s *Secrets) DerivedSecretPatterns() []string {
	var out []string
	for _, p := range s.Tooling.SecretPatterns {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) > 0 {
		return dedupe(out)
	}
	add := func(v string) {
		if v != "" {
			out = append(out, regexp.QuoteMeta(v))
		}
	}
	add(s.Hosts.Transit.Host)
	if g := s.Hosts.Github; g != nil {
		add(g.SSHHost)
	}
	return dedupe(out)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Decode 解码 base64 内容（字节精确）。
func (k *SSHKey) Decode() ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(k.DataB64)
	if err != nil {
		return nil, fmt.Errorf("密钥 %s 的 base64 解码失败：%w", k.Name, err)
	}
	return b, nil
}

// ValidateKeyName 拒绝路径穿越：含 "/" 或以 "." 开头的名字不允许。
func ValidateKeyName(name string) error {
	if name == "" || strings.HasPrefix(name, ".") || strings.Contains(name, "/") {
		return fmt.Errorf("密钥名不合法：%s", name)
	}
	return nil
}
