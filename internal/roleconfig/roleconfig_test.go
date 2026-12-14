package roleconfig

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

const serverJSON = `{
  "schema": "arena-server/1",
  "ssh_keys": [{"name": "id_ed25519", "kind": "private", "mode": "600", "data_b64": "LS0tLS1CRUdJTiBPUEVOU1NIIFBSSVZBVEUgS0VZLS0tLS0="}],
  "transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"},
  "forward": {"remote_port": 2224, "local_target": "192.168.1.50:22"},
  "host_keys": [{"key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}]
}`

const clientJSON = `{
  "schema": "arena-client/1",
  "ssh_keys": [{"name": "id_ed25519", "kind": "private", "mode": "600", "data_b64": "LS0tLS1CRUdJTiBPUEVOU1NIIFBSSVZBVEUgS0VZLS0tLS0="}],
  "transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"},
  "target": {"hostname": "127.0.0.1", "port": 2224, "user": "dev", "key": "id_ed25519"},
  "host_keys": [
    {"alias": "target", "key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="},
    {"alias": "transit", "key_type": "ssh-ed25519", "key_b64": "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="}
  ]
}`

func TestParseServer(t *testing.T) {
	s, err := ParseServer([]byte(serverJSON))
	if err != nil {
		t.Fatalf("合法 server.json 应通过：%v", err)
	}
	if s.Transit.Port != 22 {
		t.Errorf("transit.port 未给时应默认 22，实际 %d", s.Transit.Port)
	}
	if s.Forward.RemotePort != 2224 || s.Forward.LocalTarget != "192.168.1.50:22" {
		t.Errorf("forward 解析不对：%+v", s.Forward)
	}
	if strings.Contains(string(mustJSON(s)), "diag") {
		t.Error("diag 机制已废弃，不应出现在解析结果里")
	}
	if got := s.TunnelLine(); got != "127.0.0.1:2224:192.168.1.50:22" {
		t.Errorf("TunnelLine = %q", got)
	}
}

func TestParseServerRejects(t *testing.T) {
	cases := map[string]string{
		"schema 是 client":  strings.Replace(serverJSON, "arena-server/1", "arena-client/1", 1),
		"缺 local_target":   strings.Replace(serverJSON, `"local_target": "192.168.1.50:22"`, `"local_target": ""`, 1),
		"端口为 0":            strings.Replace(serverJSON, `"remote_port": 2224`, `"remote_port": 0`, 1),
		"local_target 无冒号": strings.Replace(serverJSON, "192.168.1.50:22", "192.168.1.50", 1),
		"指纹不符":             strings.Replace(serverJSON, `"key_b64": "AQE`, `"fingerprint": "SHA256:wrong", "key_b64": "AQE`, 1),
	}
	for name, js := range cases {
		if _, err := ParseServer([]byte(js)); err == nil {
			t.Errorf("%s：应报错但通过", name)
		}
	}
}

func TestParseClient(t *testing.T) {
	c, err := ParseClient([]byte(clientJSON))
	if err != nil {
		t.Fatalf("合法 client.json 应通过：%v", err)
	}
	if c.Target.Port != 2224 {
		t.Errorf("target.port = %d", c.Target.Port)
	}
	if got := c.TargetHostName(); got != "[127.0.0.1]:2224" {
		t.Errorf("TargetHostName = %q", got)
	}
	if c.Tooling.DefaultRemoteRoot != DefaultRemoteRoot {
		t.Errorf("tooling 缺省应为 %s", DefaultRemoteRoot)
	}
	if c.HasGithub() {
		t.Error("未提供 github 时不应认为有 deploy key")
	}
}

// client 不许知道隧道内部细节：target.hostname 必须是本机环回。
func TestParseClientRejectsRealTargetIP(t *testing.T) {
	bad := strings.Replace(clientJSON, `"hostname": "127.0.0.1"`, `"hostname": "192.168.1.50"`, 1)
	_, err := ParseClient([]byte(bad))
	if err == nil {
		t.Fatal("target.hostname 是真实 IP 时必须拒绝")
	}
	if !strings.Contains(err.Error(), "环回") {
		t.Errorf("错误信息应说明必须是环回：%v", err)
	}
}

func TestParseClientRejects(t *testing.T) {
	cases := map[string]string{
		"schema 是 server":     strings.Replace(clientJSON, "arena-client/1", "arena-server/1", 1),
		"端口为 0":               strings.Replace(clientJSON, `"port": 2224`, `"port": 0`, 1),
		"host_keys alias 非法":  strings.Replace(clientJSON, `"alias": "transit"`, `"alias": "diag"`, 1),
		"缺 transit.host":      strings.Replace(clientJSON, `"host": "203.0.113.10", "user": "root"`, `"host": "", "user": "root"`, 1),
		"host_keys 缺 key_b64": strings.Replace(clientJSON, `"key_b64": "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="`, `"key_b64": ""`, 1),
	}
	for name, js := range cases {
		if _, err := ParseClient([]byte(js)); err == nil {
			t.Errorf("%s：应报错但通过", name)
		}
	}
}

// diag 字段已废弃：旧 JSON 里带着它也不该报错（未知字段被忽略）。
func TestServerIgnoresLegacyDiag(t *testing.T) {
	js := strings.Replace(serverJSON, `"forward":`, `"diag": {"user": "x", "key": "y"},
  "forward":`, 1)
	if _, err := ParseServer([]byte(js)); err != nil {
		t.Errorf("旧 JSON 里的 diag 应被忽略而不是报错：%v", err)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// 两种 schema 不能互相导入：这是"两份配置不混杂"的机制保证。
func TestSchemaNotInterchangeable(t *testing.T) {
	if _, err := ParseClient([]byte(serverJSON)); err == nil {
		t.Error("server.json 不能被当作 client 导入")
	}
	if _, err := ParseServer([]byte(clientJSON)); err == nil {
		t.Error("client.json 不能被当作 server 导入")
	}
}

func TestBuildClientEntries(t *testing.T) {
	c, err := ParseClient([]byte(clientJSON))
	if err != nil {
		t.Fatal(err)
	}
	entries := BuildClientEntries(c)
	if len(entries) != 2 {
		t.Fatalf("应有 target + transit 两条，实际 %d", len(entries))
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
	}
	if !names["[127.0.0.1]:2224"] || !names["203.0.113.10"] {
		t.Errorf("known_hosts 行名不对：%v", names)
	}
	rendered := Render(entries)
	if !strings.Contains(rendered, "|1|") {
		t.Error("Render 应输出哈希后的主机名")
	}
}

func TestDerivedSecretPatterns(t *testing.T) {
	c, err := ParseClient([]byte(clientJSON))
	if err != nil {
		t.Fatal(err)
	}
	got := c.DerivedSecretPatterns()
	if len(got) != 1 || got[0] != `203\.0\.113\.10` {
		t.Errorf("应由 transit 推导模式串（且不含环回），实际 %v", got)
	}
}

func TestBracketName(t *testing.T) {
	if got := BracketName("127.0.0.1", 22); got != "127.0.0.1" {
		t.Errorf("22 端口应省略：%q", got)
	}
	if got := BracketName("127.0.0.1", 2224); got != "[127.0.0.1]:2224" {
		t.Errorf("非 22 端口应加括号：%q", got)
	}
}

func TestHashNameVector(t *testing.T) {
	salt, err := base64.StdEncoding.DecodeString("nsOb6QmX5LHSZCdzRPbqyHGH2HA=")
	if err != nil {
		t.Fatal(err)
	}
	got := HashName("example.com", salt)
	want := "|1|nsOb6QmX5LHSZCdzRPbqyHGH2HA=|mr3xdIyGkIDtTDrjYDG+iegdQPk="
	if got != want {
		t.Errorf("HashName 向量不符：\n got %s\nwant %s", got, want)
	}
}

// 宿主机已有的 known_hosts 内容不能因 arena 出问题而丢：
// 合并时只动自己的条目，其它一律原样保留。
func TestMergeKnownHostsPreservesOthers(t *testing.T) {
	existing := "# 用户自己的注释\n" +
		"example.com <keytype> <keyblob-user-own>\n" +
		"|1|abcdefghijklmnopqrstuv=|FEDCBA9876543210fedcba== <keytype> <keyblob-hashed>\n" +
		"\n" +
		"10.0.0.9 <keytype> <keyblob-other>\n"
	entries := []Entry{
		{Name: "[127.0.0.1]:2224", KeyType: "ssh-ed25519", KeyB64: "<target-key>"},
		{Name: "203.0.113.10", KeyType: "ssh-ed25519", KeyB64: "<transit-key>"},
	}
	got := MergeKnownHosts(existing, entries)

	for _, keep := range []string{
		"# 用户自己的注释",
		"example.com <keytype> <keyblob-user-own>",
		"|1|abcdefghijklmnopqrstuv=|FEDCBA9876543210fedcba== <keytype>",
		"10.0.0.9 <keytype> <keyblob-other>",
	} {
		if !strings.Contains(got, keep) {
			t.Errorf("原有条目被弄丢了：%q\n--- 结果 ---\n%s", keep, got)
		}
	}
	// 自己的两条要在（哈希形式，无法直接比字符串，只验证条数增长与顺序）
	if n := strings.Count(got, "\n"); n < 5 {
		t.Errorf("新条目似乎没写进去（行数 %d）", n)
	}
	if !strings.HasPrefix(got, "|1|") {
		t.Error("新条目应写在文件开头（sshd 以第一匹配为准）")
	}
}

// 同一主机的旧**明文**条目应被新条目取代，避免两套指纹打架；
// 哈希形式无法判断归属，必须原样保留。
func TestMergeKnownHostsReplacesPlainSameHost(t *testing.T) {
	existing := "203.0.113.10 <keytype> <keyblob-old>\n" +
		"203.0.113.11 <keytype> <keyblob-keep>\n"
	got := MergeKnownHosts(existing, []Entry{{Name: "203.0.113.10", KeyType: "ssh-ed25519", KeyB64: "<new-key>"}})
	if strings.Contains(got, "<keyblob-old>") {
		t.Errorf("同一主机的旧明文条目应被替换：\n%s", got)
	}
	if !strings.Contains(got, "203.0.113.11 <keytype> <keyblob-keep>") {
		t.Errorf("其它主机不能被删：\n%s", got)
	}
}

// 空文件/不存在时等价于只写自己的条目。
func TestMergeKnownHostsEmpty(t *testing.T) {
	got := MergeKnownHosts("", []Entry{{Name: "h", KeyType: "<kt>", KeyB64: "X"}})
	if !strings.HasPrefix(got, "|1|") || !strings.HasSuffix(got, " <kt> X\n") {
		t.Errorf("空文件时只应写新条目：%q", got)
	}
}
