package roleconfig

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const serverJSON = `{
  "arena_version": "0.2.1",
  "ssh_keys": [{"name": "id_ed25519", "kind": "private", "mode": "600", "data_b64": "LS0tLS1CRUdJTiBPUEVOU1NIIFBSSVZBVEUgS0VZLS0tLS0="}],
  "transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"},
  "forward": {"remote_port": 2224, "local_target": "192.168.1.50:22"},
  "host_keys": [{"key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}]
}`

const clientJSON = `{
  "arena_version": "0.2.1",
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
		"缺 arena_version":  strings.Replace(serverJSON, `"arena_version": "0.2.1",`, "", 1),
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
		"缺 arena_version":     strings.Replace(clientJSON, `"arena_version": "0.2.1",`, "", 1),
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

// 两种 JSON 不能互相导入：这是"两份配置不混杂"的机制保证。
// 原先靠 schema 字段区分；JSON 里只保留版本字段之后，改看结构（client 有 target，server 有 forward），
// 并且错误信息要直接点明"这是另一个角色的文件"。
func TestRolesNotInterchangeable(t *testing.T) {
	_, err := ParseClient([]byte(serverJSON))
	if err == nil || !strings.Contains(err.Error(), "这是 server.json") {
		t.Errorf("server.json 不能被当作 client 导入，且应点明角色：%v", err)
	}
	_, err = ParseServer([]byte(clientJSON))
	if err == nil || !strings.Contains(err.Error(), "这是 client.json") {
		t.Errorf("client.json 不能被当作 server 导入，且应点明角色：%v", err)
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

// 空文件/不存在时等价于只写自己的条目。
func TestMergeKnownHostsEmpty(t *testing.T) {
	got := MergeKnownHosts("", []Entry{{Name: "h", KeyType: "<kt>", KeyB64: "X"}})
	if !strings.HasPrefix(got, "|1|") || !strings.HasSuffix(got, " <kt> X "+KnownHostsMarker+"\n") {
		t.Errorf("空文件时只应写新条目，且带所有权标记：%q", got)
	}
}

func khEntries() []Entry {
	return []Entry{
		{Name: "[127.0.0.1]:2224", KeyType: "ssh-ed25519", KeyB64: "<target-key>", Label: "target"},
		{Name: "203.0.113.10", KeyType: "ssh-ed25519", KeyB64: "<transit-key>", Label: "transit"},
	}
}

// 重复导入必须幂等：第二次合并不再追加，文件一个字节都不变。
func TestMergeKnownHostsIsIdempotent(t *testing.T) {
	const user = "# 我的\nexample.com ssh-ed25519 <mine>\n"
	first := MergeKnownHosts(user, khEntries())
	if got := strings.Count(first, KnownHostsMarker); got != 2 {
		t.Fatalf("第一次应写 2 条带标记的行，实际 %d：\n%s", got, first)
	}
	if again := MergeKnownHosts(first, khEntries()); again != first {
		t.Errorf("重复合并改动了文件：\n--- 第一次 ---\n%s\n--- 第二次 ---\n%s", first, again)
	}
}

// 旧版 arena 写的是哈希行、没有标记：只要主机 + 类型 + 公钥都相同，就认作已存在，不再追加第二份。
func TestMergeKnownHostsRecognizesLegacyHashedLine(t *testing.T) {
	e := khEntries()
	legacy := HashName(e[1].Name, []byte("0123456789abcdefghij")) + " ssh-ed25519 <transit-key>\n"
	got := MergeKnownHosts(legacy, e)
	if !strings.HasSuffix(got, legacy) {
		t.Errorf("旧版哈希行应原样保留在后：\n%s", got)
	}
	if n := strings.Count(got, "\n"); n != 2 { // 旧的 transit 1 行 + 新追加的 target 1 行
		t.Errorf("transit 已有等价行，不应再追加：共 %d 行\n%s", n, got)
	}
}

// 自己写的（带标记）行，换公钥时被替换；哈希行靠正向验证认出是同一台主机；别人的行不受牵连。
func TestMergeKnownHostsReplacesOwnOnKeyChange(t *testing.T) {
	e := khEntries()
	mine := HashName(e[0].Name, RandomSalt()) + " ssh-ed25519 <old-target-key> " + KnownHostsMarker + "\n"
	other := HashName("other.example.com", RandomSalt()) + " ssh-ed25519 <other-key>\n"
	got := MergeKnownHosts(mine+other, e)
	if strings.Contains(got, "<old-target-key>") {
		t.Errorf("自己写的旧行应被替换：\n%s", got)
	}
	if !strings.Contains(got, other) {
		t.Errorf("别人的行必须原样保留：\n%s", got)
	}
	if !strings.Contains(got, "<target-key> "+KnownHostsMarker) {
		t.Errorf("新公钥没写进去：\n%s", got)
	}
}

// issue #24 / AGENTS ③：别人写的、同主机同类型但公钥不同的行 = 指纹变了。
// 默认绝不动它（MergeKnownHosts）；调用方用 KnownHostsClashes 检出并拒绝；--force 才用 MergeKnownHostsForce 替换。
func TestKnownHostsForeignClashIsNeverSilentlyReplaced(t *testing.T) {
	e := khEntries()
	// 明文
	plain := "203.0.113.10 ssh-ed25519 <their-transit-key>\n"
	// 哈希、无标记
	hashed := HashName("[127.0.0.1]:2224", []byte("0123456789abcdefghij")) + " ssh-ed25519 <their-target-key>\n"
	// 同主机但密钥类型不同：不算冲突
	otherType := "203.0.113.10 ssh-rsa <their-rsa-key>\n"
	unrelated := "203.0.113.11 ssh-ed25519 <unrelated>\n"
	existing := "# 头\n" + plain + hashed + otherType + unrelated

	clashes := KnownHostsClashes(existing, e)
	if len(clashes) != 2 {
		t.Fatalf("应检出 2 处冲突（明文 transit、哈希 target），实际 %v", clashes)
	}
	labels := map[string]int{}
	for _, c := range clashes {
		labels[c.Label]++
		if c.Line < 2 {
			t.Errorf("行号不对：%+v", c)
		}
	}
	if labels["transit"] != 1 || labels["target"] != 1 {
		t.Errorf("冲突应分别指向 transit / target：%v", labels)
	}

	// 默认合并：别人的行一行都不能少
	got := MergeKnownHosts(existing, e)
	for _, keep := range []string{plain, hashed, otherType, unrelated, "# 头\n"} {
		if !strings.Contains(got, keep) {
			t.Errorf("默认合并丢了别人的行 %q：\n%s", keep, got)
		}
	}
	// --force：只替换冲突的那两行；同主机不同类型、无关主机、注释都保留
	forced := MergeKnownHostsForce(existing, e)
	for _, gone := range []string{"<their-transit-key>", "<their-target-key>"} {
		if strings.Contains(forced, gone) {
			t.Errorf("--force 应替换冲突行（%s）：\n%s", gone, forced)
		}
	}
	for _, keep := range []string{otherType, unrelated, "# 头\n"} {
		if !strings.Contains(forced, keep) {
			t.Errorf("--force 不该动非冲突行 %q：\n%s", keep, forced)
		}
	}
	// 自己的带标记行不算「别人的冲突」
	own := HashName("203.0.113.10", RandomSalt()) + " ssh-ed25519 <old> " + KnownHostsMarker + "\n"
	if c := KnownHostsClashes(own, e); len(c) != 0 {
		t.Errorf("arena 自己写的行换公钥不算冲突：%v", c)
	}
}

// 其它不会被当成主机行的东西：@revoked / @cert-authority / 空行 / 只有两个字段的残行，一律原样保留。
func TestMergeKnownHostsLeavesMarkersAndJunkAlone(t *testing.T) {
	junk := "@revoked 203.0.113.10 ssh-ed25519 <revoked-key>\n" +
		"@cert-authority *.example.com ssh-ed25519 <ca>\n\n" +
		"203.0.113.10 ssh-ed25519\n"
	got := MergeKnownHosts(junk, khEntries())
	if !strings.HasSuffix(got, junk) {
		t.Errorf("特殊行/残行应原样保留：\n%s", got)
	}
	if c := KnownHostsClashes(junk, khEntries()); len(c) != 0 {
		t.Errorf("特殊行/残行不应报冲突：%v", c)
	}
}

func TestHostsFieldMatches(t *testing.T) {
	salt := []byte("0123456789abcdefghij")
	h := HashName("203.0.113.10", salt)
	for _, tc := range []struct {
		hosts, name string
		want        bool
	}{
		{"203.0.113.10", "203.0.113.10", true},
		{"a.example.com,203.0.113.10", "203.0.113.10", true},
		{"203.0.113.100", "203.0.113.10", false},
		{h, "203.0.113.10", true},
		{h, "203.0.113.11", false},
		{"|1|!!!|bad", "203.0.113.10", false}, // 坏的哈希串：不匹配，不 panic
		{"|1|onlytwo", "203.0.113.10", false},
	} {
		if got := hostsFieldMatches(tc.hosts, tc.name); got != tc.want {
			t.Errorf("hostsFieldMatches(%q, %q) = %v，期望 %v", tc.hosts, tc.name, got, tc.want)
		}
	}
}

// 密钥名只能是密钥：路径穿越、隐藏文件、ssh 控制文件名（含 .pub 变体）一律拒绝。
func TestValidateKeyName(t *testing.T) {
	for _, bad := range []string{
		"", ".hidden", "../x", "a/b", "/etc/passwd",
		"config", "server-config", "known_hosts", "known_hosts.server", "authorized_keys", "authorized_keys.pub", "cm", "environment", "rc",
	} {
		if err := ValidateKeyName(bad); err == nil {
			t.Errorf("ValidateKeyName(%q) 应拒绝", bad)
		}
	}
	for _, good := range []string{"id_ed25519", "id_ed25519.pub", "id_ed25519_arena", "arena_main", "github_deploy", "myconfig"} {
		if err := ValidateKeyName(good); err != nil {
			t.Errorf("ValidateKeyName(%q) 不应拒绝：%v", good, err)
		}
	}
}

// ---------------------------------------------------------------------------
// issue #24-C：JSON 与程序版本一致
// ---------------------------------------------------------------------------

func TestCheckVersion(t *testing.T) {
	ok := `{"arena_version": "0.2.1", "ssh_keys": []}`
	for name, tc := range map[string]struct {
		json, prog string
		wantErr    []string // 错误信息必须包含的片段；空 = 应通过
	}{
		"一致":                 {ok, "0.2.1", nil},
		"JSON 带 v 前缀也认":      {`{"arena_version": "v0.2.1"}`, "0.2.1", nil},
		"程序带 v 前缀也认":         {ok, "v0.2.1", nil},
		"JSON 比程序新":          {`{"arena_version": "0.3.0"}`, "0.2.1", []string{"版本不匹配", `"0.3.0"`, `"0.2.1"`, "JSON 比程序新", "ARENA_VERSION=v0.3.0"}},
		"JSON 比程序旧":          {`{"arena_version": "0.2.0"}`, "0.2.1", []string{"版本不匹配", "JSON 比程序旧", "同步成"}},
		"版本串无法比较大小":          {`{"arena_version": "nightly"}`, "0.2.1", []string{"版本不匹配", `"nightly"`}},
		"完全没有版本字段":           {`{"ssh_keys": []}`, "0.2.1", []string{`缺少 "arena_version"`, `"arena_version": "0.2.1"`}},
		"版本为空串":              {`{"arena_version": ""}`, "0.2.1", []string{`缺少 "arena_version"`}},
		"开发版程序：提示里给基础版本":     {`{"ssh_keys": []}`, "0.2.1-dev", []string{`缺少 "arena_version"`, `"arena_version": "0.2.1"`}},
		"旧格式：只有 schema":      {`{"schema": "arena-client/1"}`, "0.2.1", []string{"旧格式", `"schema": "arena-client/1"`, "删掉 schema", `"arena_version": "0.2.1"`}},
		"版本对但还留着 schema":     {`{"schema": "arena-server/1", "arena_version": "0.2.1"}`, "0.2.1", []string{`"schema"`, "删掉 schema"}},
		"JSON 语法错":           {`{"arena_version": `, "0.2.1", []string{"JSON 解析失败"}},
		"arena_version 类型不对": {`{"arena_version": 2}`, "0.2.1", []string{"JSON 解析失败"}},
	} {
		_, err := CheckVersion([]byte(tc.json), tc.prog, false)
		if len(tc.wantErr) == 0 {
			if err != nil {
				t.Errorf("%s：应通过，实际 %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s：应报错但通过", name)
			continue
		}
		for _, want := range tc.wantErr {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s：错误信息缺少 %q：\n%v", name, want, err)
			}
		}
	}
}

// issue #24「版本比较规则（定稿）」：允许 -dev 差异，按基础版本比较。
// 前五行与 issue 里的示例表逐行对应，不要随手改。
func TestCheckVersionDevSuffixRules(t *testing.T) {
	for _, tc := range []struct {
		jsonVer, prog string
		strict        bool
		wantNote      string   // 通过时 note 必须包含的片段；空 = 不应有任何提示
		wantErr       []string // 非空 = 应拒绝，且错误信息包含这些片段
	}{
		// ---- issue 示例表（默认模式）----
		{"0.2.1-dev", "0.2.1", false, "开发版", nil},
		{"0.2.1", "0.2.1-dev", false, "开发版", nil},
		{"0.2.1-dev", "0.2.1-dev", false, "开发版", nil},
		{"0.2.1", "0.2.2", false, "", []string{"版本不匹配", "JSON 比程序旧"}},
		{"0.2.1-dev", "0.2.2-dev", false, "", []string{"版本不匹配", "JSON 比程序旧", `"0.2.1-dev"`, `"0.2.2-dev"`}},
		// ---- 发版后 master 是「下一个版本-dev」：不读上一版的 JSON，也不让下一版的 JSON 进已发布的程序 ----
		{"0.2.2", "0.2.3-dev", false, "", []string{"版本不匹配", "JSON 比程序旧"}},
		{"0.2.3-dev", "0.2.2", false, "", []string{"版本不匹配", "JSON 比程序新"}},
		{"0.2.3", "0.2.3-dev", false, "开发版", nil},
		// ---- 没有后缀：不应有任何提示 ----
		{"0.2.1", "0.2.1", false, "", nil},
		{"v0.2.1", "0.2.1", false, "", nil},
		// ---- --strict-version：完全一致才行 ----
		{"0.2.1", "0.2.1", true, "", nil},
		{"v0.2.1", "0.2.1", true, "", nil},
		{"0.2.1-dev", "0.2.1-dev", true, "开发版", nil},
		{"0.2.1-dev", "0.2.1", true, "", []string{"版本不匹配", "--strict-version", "后缀也必须相同"}},
		{"0.2.1", "0.2.1-dev", true, "", []string{"版本不匹配", "--strict-version", "后缀也必须相同"}},
		{"0.2.1", "0.2.2", true, "", []string{"版本不匹配", "JSON 比程序旧"}},
		// ---- 其它后缀同样只比基础版本；提示不把 -rc1 叫成"开发版" ----
		{"0.2.1-rc1", "0.2.1", false, "带后缀的版本", nil},
		{"0.2.1+build5", "0.2.1", false, "带后缀的版本", nil},
		{"0.2.1", "0.2.1-rc1", false, "带后缀的版本", nil},
		// ---- 比的是数字而不是字符串；JSON 更新时点明方向 ----
		{"0.10.0-dev", "0.9.0", false, "", []string{"JSON 比程序新", "ARENA_VERSION=v0.10.0"}},
		// ---- 基础版本无法解析：不猜 ----
		{"nightly-dev", "0.2.1-dev", false, "", []string{"版本不匹配", `"nightly-dev"`}},
	} {
		name := fmt.Sprintf("JSON %s / 程序 %s / strict=%v", tc.jsonVer, tc.prog, tc.strict)
		data := fmt.Sprintf(`{"arena_version": %q}`, tc.jsonVer)
		note, err := CheckVersion([]byte(data), tc.prog, tc.strict)
		if len(tc.wantErr) == 0 {
			if err != nil {
				t.Errorf("%s：应通过，实际 %v", name, err)
				continue
			}
			if tc.wantNote == "" && note != "" {
				t.Errorf("%s：不应有提示，实际 %q", name, note)
			}
			if tc.wantNote != "" && !strings.Contains(note, tc.wantNote) {
				t.Errorf("%s：提示应包含 %q，实际 %q", name, tc.wantNote, note)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s：应拒绝但通过了（note=%q）", name, note)
			continue
		}
		for _, want := range tc.wantErr {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s：错误信息缺少 %q：\n%v", name, want, err)
			}
		}
		// 只有"基础版本相同、后缀不同"才是 --strict-version 挡下的；基础版本不同时不该把锅甩给它
		jb, _ := SplitVersion(tc.jsonVer)
		pb, _ := SplitVersion(tc.prog)
		if blamedStrict := strings.Contains(err.Error(), "已加 --strict-version"); blamedStrict != (tc.strict && jb == pb) {
			t.Errorf("%s：是否归因于 --strict-version 不对（归因=%v）：\n%v", name, blamedStrict, err)
		}
	}

	// 版本通过了，旧的 schema 字段照样拒绝（带不带后缀都一样）
	for _, v := range []string{"0.2.1", "0.2.1-dev"} {
		data := fmt.Sprintf(`{"arena_version": %q, "schema": "arena-client/1"}`, v)
		if _, err := CheckVersion([]byte(data), "0.2.1", false); err == nil || !strings.Contains(err.Error(), "删掉 schema") {
			t.Errorf("JSON %s：留着 schema 应拒绝并说明怎么改：%v", v, err)
		}
	}
}

func TestSplitVersion(t *testing.T) {
	for _, tc := range []struct{ in, base, suffix string }{
		{"0.2.1", "0.2.1", ""},
		{"v0.2.1", "0.2.1", ""},
		{"0.2.1-dev", "0.2.1", "-dev"},
		{"v0.2.1-dev", "0.2.1", "-dev"},
		{" 0.2.1-rc1 ", "0.2.1", "-rc1"},
		{"0.2.1+build5", "0.2.1", "+build5"},
		{"0.2.1-rc1+b5", "0.2.1", "-rc1+b5"},
		{"nightly", "nightly", ""},
		{"", "", ""},
	} {
		base, suffix := SplitVersion(tc.in)
		if base != tc.base || suffix != tc.suffix {
			t.Errorf("SplitVersion(%q) = (%q, %q)，期望 (%q, %q)", tc.in, base, suffix, tc.base, tc.suffix)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.2.1", "0.2.1", 0, true},
		{"0.2.1", "0.3.0", -1, true},
		{"0.10.0", "0.9.9", 1, true}, // 按数字比，不是按字符串
		{"1.0", "1.0.0", 0, true},
		{"v1.2.3", "1.2.3", 0, true},
		{"0.2.1-rc1", "0.2.1", 0, true}, // 预发布后缀不参与大小
		{"nightly", "0.2.1", 0, false},
		{"", "0.2.1", 0, false},
	} {
		got, ok := CompareVersions(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CompareVersions(%q, %q) = %d,%v 期望 %d,%v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

// 解析层对 arena_version 缺失同样兜底（即使有人绕过 CheckVersion 直接调 ParseXxx）。
func TestParseRequiresArenaVersion(t *testing.T) {
	for name, parse := range map[string]func() error{
		"server": func() error {
			_, err := ParseServer([]byte(strings.Replace(serverJSON, `"arena_version": "0.2.1",`, "", 1)))
			return err
		},
		"client": func() error {
			_, err := ParseClient([]byte(strings.Replace(clientJSON, `"arena_version": "0.2.1",`, "", 1)))
			return err
		},
	} {
		if err := parse(); err == nil || !strings.Contains(err.Error(), "arena_version") {
			t.Errorf("%s：缺 arena_version 应报错并点名该字段：%v", name, err)
		}
	}
}
