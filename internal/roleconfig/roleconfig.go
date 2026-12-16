// Package roleconfig —— server / client 两种角色的隐私配置解析与校验。
//
// 设计约束（重构后）：
//   - **两个角色、两份 JSON、两个结构体**，互不复用：
//     server.json 归跑隧道的那台机器；client.json 归沙箱。
//   - **client 不许知道隧道内部细节**：它的目标入口只能是本机环回（127.0.0.1[/localhost]），
//     真实目标机地址、转发目标、server 端凭据一律不出现在 client.json 里。
//   - `remote_port` 由 server 权威定义；client 只跟随并校验。
package roleconfig

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// 固定别名：ssh config 里的 Host 名，不由 JSON 指定。
const (
	TargetAlias  = "target"
	TransitAlias = "transit"
	GithubAlias  = "github"
)

// DefaultRemoteRoot 是 arena sync 省略远端路径时的默认值（/tmp 下，防止 --delete 误伤）。
const DefaultRemoteRoot = "/tmp/arena"

// ---------------------------------------------------------------------------
// server 端
// ---------------------------------------------------------------------------

// ServerSecrets 是 server.json 的根结构：跑隧道的机器需要的一切。
type ServerSecrets struct {
	// ArenaVersion 是程序版本（如 "0.2.1"），主.次版本（x.y）必须与导入它的 arena 一致（见 CheckVersion）。
	// JSON 里只保留这一个版本字段，没有 schema。
	ArenaVersion string       `json:"arena_version"`
	SSHKeys      []SSHKey     `json:"ssh_keys"`
	Transit      TransitHost  `json:"transit"`   // 建隧道：ssh -R 到中转机
	Forward      ForwardSpec  `json:"forward"`   // 转发什么、监听哪个端口（权威）
	HostKeys     []TransitKey `json:"host_keys"` // 只允许 alias=transit
}

// TransitHost 是连中转机的信息（建隧道 + 人工只读排查用）。
type TransitHost struct {
	Host string `json:"host"`
	Port int    `json:"port"` // 默认 22
	User string `json:"user"`
	Key  string `json:"key"`
}

// ForwardSpec 决定中转机上的入口端口与要转发的真实目标。
type ForwardSpec struct {
	RemotePort  int    `json:"remote_port"`  // 中转机 127.0.0.1:<remote_port>（client 必须跟随）
	LocalTarget string `json:"local_target"` // 真实目标，如 localhost:22 或 <内网IP>:22
}

// TransitKey 只描述中转机主机公钥。
type TransitKey struct {
	KeyType     string `json:"key_type"`
	KeyB64      string `json:"key_b64"`
	Fingerprint string `json:"fingerprint"`
}

// ParseServer 解析并校验 server.json。
func ParseServer(data []byte) (*ServerSecrets, error) {
	var s ServerSecrets
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("JSON 解析失败：%w", err)
	}
	if err := checkRole(data, "server"); err != nil {
		return nil, err
	}
	if s.ArenaVersion == "" {
		return nil, fmt.Errorf("缺少必需字段：arena_version（程序版本）")
	}
	if len(s.SSHKeys) == 0 {
		return nil, fmt.Errorf("缺少必需字段：ssh_keys")
	}
	for _, kv := range []struct{ name, val string }{
		{"transit.host", s.Transit.Host}, {"transit.user", s.Transit.User}, {"transit.key", s.Transit.Key},
		{"forward.local_target", s.Forward.LocalTarget},
	} {
		if kv.val == "" {
			return nil, fmt.Errorf("缺少必需字段：%s", kv.name)
		}
	}
	if s.Transit.Port == 0 {
		s.Transit.Port = 22
	}
	if s.Forward.RemotePort < 1 || s.Forward.RemotePort > 65535 {
		return nil, fmt.Errorf("forward.remote_port 不合法：%d", s.Forward.RemotePort)
	}
	if !strings.Contains(s.Forward.LocalTarget, ":") {
		return nil, fmt.Errorf("forward.local_target 应形如 host:port（实际 %q）", s.Forward.LocalTarget)
	}
	for _, hk := range s.HostKeys {
		if hk.KeyB64 == "" {
			return nil, fmt.Errorf("host_keys 缺少 key_b64")
		}
		if err := checkFingerprint(hk.KeyType, hk.KeyB64, hk.Fingerprint); err != nil {
			return nil, err
		}
	}
	return &s, nil
}

// DecodeKeys 解码 server 端密钥并做私钥↔公钥配对校验。
func (s *ServerSecrets) DecodeKeys() ([]DecodedKey, error) { return decodeKeys(s.SSHKeys) }

// TunnelLine 返回 `ssh -R` 参数片段（不写主机名，供手工排障复制）。
func (s *ServerSecrets) TunnelLine() string {
	return fmt.Sprintf("127.0.0.1:%d:%s", s.Forward.RemotePort, s.Forward.LocalTarget)
}

// ---------------------------------------------------------------------------
// client 端
// ---------------------------------------------------------------------------

// ClientSecrets 是 client.json 的根结构：沙箱经中转机跳到目标机所需的一切。
// 刻意**不包含**真实目标地址、转发目标与 server 端凭据。
type ClientSecrets struct {
	// ArenaVersion 是程序版本（如 "0.2.1"），主.次版本（x.y）必须与导入它的 arena 一致（见 CheckVersion）。
	ArenaVersion string      `json:"arena_version"`
	SSHKeys      []SSHKey    `json:"ssh_keys"`
	Transit      TransitHost `json:"transit"`
	Target       TargetHost  `json:"target"`    // hostname 必须是本机环回
	HostKeys     []HostKey   `json:"host_keys"` // alias: target | transit
	Github       *GithubHost `json:"github,omitempty"`
	Tooling      Tooling     `json:"tooling"`
}

// TargetHost 是 client 侧看到的目标机入口。
type TargetHost struct {
	Hostname string `json:"hostname"` // 必须是 127.0.0.1 / localhost / ::1
	Port     int    `json:"port"`     // = server.json 的 forward.remote_port
	User     string `json:"user"`
	Key      string `json:"key"`
}

// HostKey 是 client 需要钉扎的主机公钥。
type HostKey struct {
	Alias       string `json:"alias"` // target | transit
	KeyType     string `json:"key_type"`
	KeyB64      string `json:"key_b64"`
	Fingerprint string `json:"fingerprint"`
}

// GithubHost 可选：沙箱里用 deploy key 走 443。
type GithubHost struct {
	SSHHost  string `json:"ssh_host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Key      string `json:"key"`
	CloneURL string `json:"clone_url"`
}

// Tooling 是 client 侧的可选派生配置。
type Tooling struct {
	SecretPatterns    []string `json:"secret_patterns,omitempty"`
	DefaultRemoteRoot string   `json:"default_remote_root,omitempty"`
	ExpectedPubkey    string   `json:"expected_pubkey,omitempty"`
}

// loopbackHosts 是 client 唯一允许的目标入口。
var loopbackHosts = map[string]bool{"127.0.0.1": true, "localhost": true, "::1": true}

// ParseClient 解析并校验 client.json。
func ParseClient(data []byte) (*ClientSecrets, error) {
	var c ClientSecrets
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("JSON 解析失败：%w", err)
	}
	if err := checkRole(data, "client"); err != nil {
		return nil, err
	}
	if c.ArenaVersion == "" {
		return nil, fmt.Errorf("缺少必需字段：arena_version（程序版本）")
	}
	if len(c.SSHKeys) == 0 {
		return nil, fmt.Errorf("缺少必需字段：ssh_keys")
	}
	for _, kv := range []struct{ name, val string }{
		{"transit.host", c.Transit.Host}, {"transit.user", c.Transit.User}, {"transit.key", c.Transit.Key},
		{"target.hostname", c.Target.Hostname}, {"target.user", c.Target.User}, {"target.key", c.Target.Key},
	} {
		if kv.val == "" {
			return nil, fmt.Errorf("缺少必需字段：%s", kv.name)
		}
	}
	if c.Transit.Port == 0 {
		c.Transit.Port = 22
	}
	// 核心约束：client 不许知道隧道内部细节 —— 目标入口只能是本机环回。
	if !loopbackHosts[strings.ToLower(c.Target.Hostname)] {
		return nil, fmt.Errorf("target.hostname 必须是本机环回（127.0.0.1 / localhost），实际 %q。"+
			"真实目标机地址属于 server 端的隧道内部细节，不得出现在 client.json", c.Target.Hostname)
	}
	if c.Target.Port < 1 || c.Target.Port > 65535 {
		return nil, fmt.Errorf("target.port 不合法：%d（应等于 server.json 的 forward.remote_port）", c.Target.Port)
	}
	if g := c.Github; g != nil {
		if g.SSHHost == "" || g.User == "" || g.Key == "" || g.Port == 0 {
			return nil, fmt.Errorf("github 块字段不全（ssh_host/port/user/key）")
		}
	}
	for _, hk := range c.HostKeys {
		if hk.Alias != TargetAlias && hk.Alias != TransitAlias {
			return nil, fmt.Errorf("host_keys.alias 只能是 target 或 transit，实际 %q", hk.Alias)
		}
		if hk.KeyB64 == "" {
			return nil, fmt.Errorf("host_keys[%s] 缺少 key_b64", hk.Alias)
		}
		if err := checkFingerprint(hk.KeyType, hk.KeyB64, hk.Fingerprint); err != nil {
			return nil, err
		}
	}
	if c.Tooling.DefaultRemoteRoot == "" {
		c.Tooling.DefaultRemoteRoot = DefaultRemoteRoot
	}
	return &c, nil
}

// DecodeKeys 解码 client 端密钥并做私钥↔公钥配对校验。
func (c *ClientSecrets) DecodeKeys() ([]DecodedKey, error) { return decodeKeys(c.SSHKeys) }

// HasGithub 报告 client 是否配置了 deploy key。
func (c *ClientSecrets) HasGithub() bool { return c.Github != nil }

// KeyOf 返回指定 alias 的主机公钥（找不到返回零值）。
func (c *ClientSecrets) KeyOf(alias string) (HostKey, bool) {
	for _, hk := range c.HostKeys {
		if hk.Alias == alias {
			return hk, true
		}
	}
	return HostKey{}, false
}

// HostName 返回 known_hosts 里该入口的行名：[host]:port（22 端口省略）。
func (c *ClientSecrets) TargetHostName() string { return BracketName(c.Target.Hostname, c.Target.Port) }

// TransitHostName 返回中转机在 known_hosts 里的行名。
func (c *ClientSecrets) TransitHostName() string {
	return BracketName(c.Transit.Host, c.Transit.Port)
}

// DerivedSecretPatterns 返回提交前要拦截的模式串（显式优先，否则由地址推导）。
func (c *ClientSecrets) DerivedSecretPatterns() []string {
	var out []string
	for _, p := range c.Tooling.SecretPatterns {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) > 0 {
		return dedupe(out)
	}
	add := func(v string) {
		if v != "" && !loopbackHosts[strings.ToLower(v)] {
			out = append(out, regexp.QuoteMeta(v))
		}
	}
	add(c.Transit.Host)
	if g := c.Github; g != nil {
		add(g.SSHHost)
	}
	return dedupe(out)
}

// ---------------------------------------------------------------------------
// 共用的小工具（密钥与指纹，两个角色都需要；不涉及角色的字段结构）
// ---------------------------------------------------------------------------

// SSHKey 是一把待落盘的密钥。
type SSHKey struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // private | public
	Mode    string `json:"mode"` // 八进制字符串，如 "600"
	DataB64 string `json:"data_b64"`
}

// DecodedKey 是一份已解码、已校验的密钥。
type DecodedKey struct {
	Name string
	Mode uint32
	Data []byte
}

func decodeKeys(keys []SSHKey) ([]DecodedKey, error) {
	byName := map[string][]byte{}
	for _, k := range keys {
		if err := ValidateKeyName(k.Name); err != nil {
			return nil, err
		}
		b, err := base64.StdEncoding.DecodeString(k.DataB64)
		if err != nil {
			return nil, fmt.Errorf("密钥 %s 的 base64 解码失败：%w", k.Name, err)
		}
		byName[k.Name] = b
	}
	for _, k := range keys {
		if k.Kind != "private" {
			continue
		}
		if pub, ok := byName[k.Name+".pub"]; ok {
			if err := CheckPair(k.Name, byName[k.Name], pub); err != nil {
				return nil, err
			}
		}
	}
	out := make([]DecodedKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, DecodedKey{Name: k.Name, Mode: parseMode(k.Mode, k.Kind), Data: byName[k.Name]})
	}
	return out, nil
}

// ValidateKeyName 拒绝路径穿越（含 "/" 或以 "." 开头）和 ssh 保留文件名（config / known_hosts / authorized_keys …）。
func ValidateKeyName(name string) error {
	if name == "" || strings.HasPrefix(name, ".") || strings.Contains(name, "/") {
		return fmt.Errorf("密钥名不合法：%s", name)
	}
	// ssh 自己的控制文件与 arena 管理的其它文件不是密钥：哪怕 --force 也不许当密钥写（issue #24）
	if reservedKeyNames[strings.TrimSuffix(name, ".pub")] {
		return fmt.Errorf("密钥名 %q 是 ssh 的保留文件名（不能当密钥写，否则会覆盖 ~/.ssh 里的同名控制文件）；"+
			"请改成 arena_* 或 *_arena 之类的名字", name)
	}
	return nil
}

// reservedKeyNames 是 ~/.ssh 下 ssh 自己使用、或 arena 另行管理的文件/目录名。
var reservedKeyNames = map[string]bool{
	"config": true, "server-config": true,
	"known_hosts": true, "known_hosts2": true, "known_hosts.server": true,
	"authorized_keys": true, "authorized_keys2": true,
	"environment": true, "rc": true, "cm": true,
}

// BracketName 生成 ssh 的 host 标识：22 端口省略端口号，否则 [host]:port。
func BracketName(host string, port int) string {
	if port == 22 || port == 0 {
		return host
	}
	return fmt.Sprintf("[%s]:%d", host, port)
}

func parseMode(mode, kind string) uint32 {
	if mode == "" {
		if kind == "public" {
			return 0o644
		}
		return 0o600
	}
	var m uint32
	fmt.Sscanf(mode, "%o", &m)
	if m == 0 {
		m = 0o600
	}
	return m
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

func checkFingerprint(keyType, keyB64, want string) error {
	if want == "" {
		return nil
	}
	got, err := FingerprintOf(keyB64)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("key_b64 与 fingerprint 不符（声明 %s，实际 %s）—— JSON 内部不自洽", want, got)
	}
	return nil
}
