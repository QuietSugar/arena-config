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
		out = append(out, Entry{Name: name, KeyType: hk.KeyType, KeyB64: hk.KeyB64})
	}
	return out
}

// BuildServerEntries 把 server 的主机公钥映射成 known_hosts 行名（只有中转机）。
func BuildServerEntries(s *ServerSecrets) []Entry {
	var out []Entry
	for _, hk := range s.HostKeys {
		out = append(out, Entry{Name: s.TransitHostName(), KeyType: hk.KeyType, KeyB64: hk.KeyB64})
	}
	return out
}

// TransitHostName 返回中转机在 known_hosts 里的行名。
func (s *ServerSecrets) TransitHostName() string {
	return BracketName(s.Transit.Host, s.Transit.Port)
}
