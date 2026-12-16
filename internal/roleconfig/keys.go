package roleconfig

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
)

// CheckPair 校验私钥可解析，且其推导出的公钥与给定的 .pub 内容一致（类型 + 密钥体）。
func CheckPair(privName string, priv, pub []byte) error {
	raw, err := ssh.ParseRawPrivateKey(priv)
	if err != nil {
		return fmt.Errorf("%s 不是可解析的私钥：%w", privName, err)
	}
	s, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return fmt.Errorf("%s 无法转换为签名器：%w", privName, err)
	}
	derivedType := s.PublicKey().Type()
	derivedB64 := base64.StdEncoding.EncodeToString(s.PublicKey().Marshal())

	fields := strings.Fields(string(pub))
	if len(fields) < 2 {
		return fmt.Errorf("%s.pub 内容不是合法的公钥行", privName)
	}
	if fields[0] != derivedType || fields[1] != derivedB64 {
		return fmt.Errorf("%s 与 %s.pub 不配对 —— 多半是 JSON 里弄混了", privName, privName)
	}
	return nil
}

// CheckExpectedPubkey 校验私钥文件推导出的公钥 blob 是否与期望值一致（bootstrap 自检用）。
func CheckExpectedPubkey(privPath, expectedB64 string) error {
	priv, err := os.ReadFile(privPath)
	if err != nil {
		return fmt.Errorf("读私钥 %s 失败：%w", privPath, err)
	}
	raw, err := ssh.ParseRawPrivateKey(priv)
	if err != nil {
		return fmt.Errorf("%s 不是可解析的私钥：%w", privPath, err)
	}
	s, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return fmt.Errorf("%s 无法转换为签名器：%w", privPath, err)
	}
	got := base64.StdEncoding.EncodeToString(s.PublicKey().Marshal())
	if got != expectedB64 {
		return fmt.Errorf("私钥与预期公钥不匹配（%s）—— 不要自己生成新密钥；确认导入的是正确的那份 client.json", privPath)
	}
	return nil
}

// Entry 是一行 known_hosts 的（主机名, 密钥类型, 密钥体）。
type Entry struct {
	Name    string
	KeyType string
	KeyB64  string
	Label   string // 仅用于提示信息（target / transit）；提示里不打印真实主机名
}

// FingerprintOf 计算 key_b64 的 SHA256 指纹（与 ssh-keygen -lf 的 SHA256: 形态一致）。
func FingerprintOf(keyB64 string) (string, error) {
	blob, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil {
		return "", fmt.Errorf("主机公钥 base64 解码失败：%w", err)
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}

// RandomSalt 生成 20 字节随机盐（OPENSSH known_hosts 哈希的盐长）。
func RandomSalt() []byte {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand 不可恢复
	}
	return b
}

// HashName 把主机名哈希成 OPENSSH 的 |1|salt|mac 形态：
// mac = HMAC-SHA1(key=salt, message=hostname)，两段均按标准 base64（带 padding）编码
// —— 与 ssh-keygen -H 逐字节一致。
func HashName(name string, salt []byte) string {
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(name))
	return "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" +
		base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Render 生成 known_hosts 文件内容（主机名全部哈希）。
func Render(entries []Entry) string {
	var sb strings.Builder
	for _, e := range entries {
		sb.WriteString(HashName(e.Name, RandomSalt()))
		sb.WriteString(" " + e.KeyType + " " + e.KeyB64 + "\n")
	}
	return sb.String()
}

// BuildClientEntries 把 client 的 host_keys 按固定别名映射成 known_hosts 行名：
//   - target  → [target.hostname]:port
//   - transit → [transit.host]:port（22 省略）
func BuildClientEntries(c *ClientSecrets) []Entry {
	var out []Entry
	for _, hk := range c.HostKeys {
		var name string
		switch hk.Alias {
		case TargetAlias:
			name = c.TargetHostName()
		case TransitAlias:
			name = c.TransitHostName()
		default:
			continue
		}
		out = append(out, Entry{Name: name, KeyType: hk.KeyType, KeyB64: hk.KeyB64, Label: hk.Alias})
	}
	return out
}

// BuildServerEntries 把 server 的主机公钥映射成 known_hosts 行名（只有中转机）。
func BuildServerEntries(s *ServerSecrets) []Entry {
	var out []Entry
	for _, hk := range s.HostKeys {
		out = append(out, Entry{Name: s.TransitHostName(), KeyType: hk.KeyType, KeyB64: hk.KeyB64, Label: TransitAlias})
	}
	return out
}

// TransitHostName 返回中转机在 known_hosts 里的行名。
func (s *ServerSecrets) TransitHostName() string {
	return BracketName(s.Transit.Host, s.Transit.Port)
}

// KnownHostsMarker 是 arena 写进 known_hosts 行尾的注释字段（ssh 不使用注释字段）。
// 它是「这一行是 arena 写的」的所有权标记：只有带它的行，arena 才会自行替换。
const KnownHostsMarker = "arena-managed"

// hostsFieldMatches 判断 known_hosts 行的主机名字段（逗号分隔；明文或 |1|salt|mac 哈希）是否含 name。
// 哈希形式虽然无法反推主机名，但能**正向验证**：用该行的 salt 对候选名算 HMAC-SHA1，与行里的 mac 比较
// （这正是 ssh-keygen -F 的做法）。通配符与否定模式不处理（arena 自己从不写它们）。
func hostsFieldMatches(hosts, name string) bool {
	for _, tok := range strings.Split(hosts, ",") {
		if strings.HasPrefix(tok, "|1|") {
			p := strings.Split(tok, "|") // "", "1", salt, mac
			if len(p) != 4 {
				continue
			}
			salt, err := base64.StdEncoding.DecodeString(p[2])
			if err != nil {
				continue
			}
			if HashName(name, salt) == tok {
				return true
			}
			continue
		}
		if tok == name {
			return true
		}
	}
	return false
}

// khLine 是 known_hosts 里一条可解析的主机行（注释、空行、@revoked / @cert-authority 行不算）。
type khLine struct {
	Hosts, KeyType, KeyB64 string
	Ours                   bool // 行尾带 KnownHostsMarker
}

func parseKnownHostsLine(line string) (khLine, bool) {
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) < 3 || strings.HasPrefix(f[0], "#") || strings.HasPrefix(f[0], "@") {
		return khLine{}, false
	}
	return khLine{Hosts: f[0], KeyType: f[1], KeyB64: f[2], Ours: len(f) >= 4 && f[3] == KnownHostsMarker}, true
}

// KnownHostsClash 描述一条「不是 arena 写的，但与要写的条目同主机、同密钥类型、公钥却不同」的行。
// 它意味着：这台主机的公钥与你之前信任的不一样 —— 对方重装了，或者有人在中间。
type KnownHostsClash struct {
	Line    int    // 行号（从 1 起）
	Label   string // target / transit
	KeyType string
}

// KnownHostsClashes 找出 existing 里所有与 entries 冲突的、非 arena 写的行。
func KnownHostsClashes(existing string, entries []Entry) []KnownHostsClash {
	var out []KnownHostsClash
	for i, line := range strings.Split(existing, "\n") {
		l, ok := parseKnownHostsLine(line)
		if !ok || l.Ours {
			continue
		}
		for _, e := range entries {
			if hostsFieldMatches(l.Hosts, e.Name) && l.KeyType == e.KeyType && l.KeyB64 != e.KeyB64 {
				out = append(out, KnownHostsClash{Line: i + 1, Label: e.Label, KeyType: e.KeyType})
			}
		}
	}
	return out
}

// MergeKnownHosts 把我们负责的那几条主机记录合并进已有 known_hosts 文本。
//
// 规矩：**只增改自己的条目，别人的一行不动**（issue #24）。绝不整份覆盖 ——
// 宿主机上用户手工建立的其他信任不能因为 arena 出问题而丢。
//
// 自己的条目靠行尾的 KnownHostsMarker 注释认出。对每条要写的 entry：
//   - 已有等价行（同主机 + 同类型 + 同公钥；明文或哈希都认，旧版 arena 写的无标记行也算）
//     → 原样保留那一行，不再追加（重复导入因此是幂等的）；
//   - 带标记、同主机、公钥不同（换密钥）→ 删掉旧行，追加新行；
//   - 其余一切 → 原样保留，包括别人写的同主机不同公钥行（那种情况用 KnownHostsClashes 检出，
//     调用方应当拒绝，除非用户明确 --force，那时用 MergeKnownHostsForce）。
//
// 新条目放在文件开头（ssh 以第一匹配为准），其后是原文件的全部其余行。
func MergeKnownHosts(existing string, entries []Entry) string {
	return mergeKnownHosts(existing, entries, false)
}

// MergeKnownHostsForce 与 MergeKnownHosts 相同，但还会删除 KnownHostsClashes 报告的那些别人的行
// （用户已经明确要求，调用方负责在此之前备份整个文件）。
func MergeKnownHostsForce(existing string, entries []Entry) string {
	return mergeKnownHosts(existing, entries, true)
}

func mergeKnownHosts(existing string, entries []Entry, replaceForeign bool) string {
	present := make([]bool, len(entries))
	var body strings.Builder
	for _, line := range strings.SplitAfter(existing, "\n") {
		if dropKnownHostsLine(line, entries, present, replaceForeign) {
			continue
		}
		body.WriteString(line)
	}
	var head strings.Builder
	for i, e := range entries {
		if present[i] {
			continue
		}
		head.WriteString(HashName(e.Name, RandomSalt()))
		head.WriteString(" " + e.KeyType + " " + e.KeyB64 + " " + KnownHostsMarker + "\n")
	}
	return head.String() + body.String()
}

// dropKnownHostsLine 判断这一行是否要被新条目取代；顺便把「已有等价条目」记进 present。
func dropKnownHostsLine(line string, entries []Entry, present []bool, replaceForeign bool) bool {
	l, ok := parseKnownHostsLine(line)
	if !ok {
		return false
	}
	drop, keep := false, false
	for i, e := range entries {
		if !hostsFieldMatches(l.Hosts, e.Name) {
			continue
		}
		switch {
		case l.KeyType == e.KeyType && l.KeyB64 == e.KeyB64:
			present[i] = true
			keep = true
		case l.Ours:
			drop = true // 自己写的、公钥或类型变了：更新
		case replaceForeign && l.KeyType == e.KeyType:
			drop = true // --force：别人的同类型不同公钥行
		}
	}
	return drop && !keep
}
