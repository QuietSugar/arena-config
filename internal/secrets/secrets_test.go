package secrets

import (
	"encoding/base64"
	"strings"
	"testing"
)

func validJSON(t *testing.T) string {
	t.Helper()
	return `{
	  "schema": "arena-secrets/1",
	  "ssh_keys": [
	    {"name": "id_ed25519", "kind": "private", "mode": "600", "data_b64": "LS0tLS1CRUdJTiBPUEVOU1NIIFBSSVZBVEUgS0VZLS0tLS0="},
	    {"name": "id_ed25519.pub", "kind": "public", "mode": "644", "data_b64": "c3NoLWVkMjU1MTkgQUFBQQ=="}
	  ],
	  "hosts": {
	    "target":  {"hostname": "127.0.0.1", "port": 2222, "user": "dev", "key": "id_ed25519"},
	    "transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"}
	  },
	  "host_keys": [
	    {"alias": "target", "key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}
	  ],
	  "tooling": {"secret_patterns": ["x"], "default_remote_root": "/tmp/x"}
	}`
}

func TestParseValid(t *testing.T) {
	s, err := Parse([]byte(validJSON(t)))
	if err != nil {
		t.Fatalf("合法 JSON 应通过：%v", err)
	}
	if s.Hosts.Target.Hostname != "127.0.0.1" || s.Hosts.Target.Port != 2222 {
		t.Errorf("target 解析不对：%+v", s.Hosts.Target)
	}
	if s.HasGithub() {
		t.Error("未提供 hosts.github 时应视为没有 git 远程")
	}
	if s.Tooling.DefaultRemoteRoot != "/tmp/x" {
		t.Errorf("显式 default_remote_root 应被保留，实际 %q", s.Tooling.DefaultRemoteRoot)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"schema 缺失":     strings.Replace(validJSON(t), `"schema": "arena-secrets/1"`, `"schema": ""`, 1),
		"schema 版本旧":    strings.Replace(validJSON(t), `"arena-secrets/1"`, `"arena-secrets/0"`, 1),
		"无 ssh_keys":    strings.Replace(validJSON(t), `"ssh_keys"`, `"nope_keys"`, 1),
		"target 无 user": strings.Replace(validJSON(t), `"user": "dev"`, `"user": ""`, 1),
		"端口为 0":         strings.Replace(validJSON(t), `"port": 2222`, `"port": 0`, 1),
	}
	for name, js := range cases {
		if _, err := Parse([]byte(js)); err == nil {
			t.Errorf("%s：应报错但通过", name)
		}
	}
	if _, err := Parse([]byte("{broken")); err == nil {
		t.Error("坏 JSON 应报错")
	}
}

func TestValidateKeyName(t *testing.T) {
	for _, bad := range []string{"../x", "a/b", ".hidden", ""} {
		if err := ValidateKeyName(bad); err == nil {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
	for _, good := range []string{"id_ed25519", "github_deploy", "key-with-dash"} {
		if err := ValidateKeyName(good); err != nil {
			t.Errorf("%q 应通过：%v", good, err)
		}
	}
}

func TestBuildEntriesLookupRules(t *testing.T) {
	s, err := Parse([]byte(validJSON(t)))
	if err != nil {
		t.Fatal(err)
	}
	// target → [hostname]:port
	entries, err := s.BuildEntries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "[127.0.0.1]:2222" {
		t.Errorf("target 行名不对：%+v", entries)
	}
	// transit → host；github → [ssh_host]:port（仅当配置了 github）
	s.HostKeys = append(s.HostKeys,
		HostKey{Alias: "transit", KeyType: "ssh-ed25519", KeyB64: "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="},
		HostKey{Alias: "github", KeyType: "ssh-ed25519", KeyB64: "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="})
	entries, _ = s.BuildEntries()
	if len(entries) != 2 {
		t.Errorf("未配置 github 时应忽略 github 主机公钥，实际：%+v", entries)
	}
	s.Hosts.Github = &GithubHost{SSHHost: "ssh.github.com", Port: 443, User: "git", Key: "id_ed25519"}
	entries, _ = s.BuildEntries()
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
	}
	for _, want := range []string{"[127.0.0.1]:2222", "203.0.113.10", "[ssh.github.com]:443"} {
		if !names[want] {
			t.Errorf("缺行名 %q，实际：%v", want, names)
		}
	}
}

func TestFingerprintMismatch(t *testing.T) {
	js := strings.Replace(validJSON(t),
		`"host_keys": [
	    {"alias": "target", "key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}
	  ]`,
		`"host_keys": [
	    {"alias": "target", "key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=", "fingerprint": "SHA256:wrongwrongwrong"}
	  ]`, 1)
	s, err := Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildEntries(); err == nil || !strings.Contains(err.Error(), "不自洽") {
		t.Errorf("fingerprint 不符应报不自洽：%v", err)
	}
}

// TestHashNameVector 是 ssh-keygen -H 的实测向量（salt 固定）：
//
//	echo "<host> ssh-ed25519 <blob>" | ssh-keygen -H
//
// 输出首 token 必须为下述值 —— 钉死算法、盐长与 base64 padding。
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

func TestDerivedSecretPatterns(t *testing.T) {
	s, err := Parse([]byte(validJSON(t)))
	if err != nil {
		t.Fatal(err)
	}
	s.Tooling.SecretPatterns = nil
	got := s.DerivedSecretPatterns()
	if len(got) != 1 || got[0] != "203\\.0\\.113\\.10" {
		t.Errorf("应从 transit.host 推导模式串，实际：%v", got)
	}
	s.Tooling.SecretPatterns = []string{"explicit", "explicit"}
	if got := s.DerivedSecretPatterns(); len(got) != 1 || got[0] != "explicit" {
		t.Errorf("显式模式串应优先并去重，实际：%v", got)
	}
}

func TestParseGithubOptional(t *testing.T) {
	js := strings.Replace(validJSON(t), `"github":  {`, `"github":  {`, 1)
	g := `,
	    "github":  {"ssh_host": "ssh.github.com", "port": 443, "user": "git", "key": "id_ed25519"}`
	js = strings.Replace(js, `"transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"}`,
		`"transit": {"host": "203.0.113.10", "user": "root", "key": "id_ed25519"}`+g, 1)
	s, err := Parse([]byte(js))
	if err != nil {
		t.Fatalf("含 github 的 JSON 应通过：%v", err)
	}
	if !s.HasGithub() || s.Hosts.Github.Port != 443 {
		t.Errorf("github 块解析不对：%+v", s.Hosts.Github)
	}
	// github 块存在但缺字段 → 报错（不是静默跳过）
	bad := strings.Replace(js, `"port": 443`, `"port": 0`, 1)
	if _, err := Parse([]byte(bad)); err == nil {
		t.Error("github 块存在但端口为 0 应报错")
	}
}

func TestDefaultRemoteRootFallback(t *testing.T) {
	js := strings.Replace(validJSON(t), `"tooling": {"secret_patterns": ["x"], "default_remote_root": "/tmp/x"}`, `"tooling": {}`, 1)
	s, err := Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if s.Tooling.DefaultRemoteRoot != DefaultRemoteRoot {
		t.Errorf("缺省时应用 %s，实际 %q", DefaultRemoteRoot, s.Tooling.DefaultRemoteRoot)
	}
}

// 不兼容旧格式，但必须"报错"而不是静默降级为半套环境。
func TestParseRejectsLegacyAlias(t *testing.T) {
	js := strings.Replace(validJSON(t), `"alias": "target"`, `"alias": "my-custom-target"`, 1)
	_, err := Parse([]byte(js))
	if err == nil {
		t.Fatal("自定义 alias 应被拒绝")
	}
	msg := err.Error()
	for _, want := range []string{"my-custom-target", "target", "transit", "github"} {
		if !strings.Contains(msg, want) {
			t.Errorf("报错应提到 %q 以指导改写，实际：%s", want, msg)
		}
	}
}

func TestParseRejectsEmptyAlias(t *testing.T) {
	js := strings.Replace(validJSON(t), `{"alias": "target", `, `{"alias": "", `, 1)
	if _, err := Parse([]byte(js)); err == nil {
		t.Fatal("空 alias 应被拒绝")
	}
}

func TestParseRejectsDanglingKeyRef(t *testing.T) {
	for _, field := range []string{`"user": "dev", "key": "id_ed25519"`, `"user": "root", "key": "id_ed25519"`} {
		js := strings.Replace(validJSON(t), field, strings.Replace(field, `"id_ed25519"`, `"id_does_not_exist"`, 1), 1)
		_, err := Parse([]byte(js))
		if err == nil {
			t.Fatalf("指向不存在密钥应被拒绝：%s", field)
		}
		if !strings.Contains(err.Error(), "id_does_not_exist") || !strings.Contains(err.Error(), "id_ed25519") {
			t.Errorf("报错应同时给出错误值与可用名字，实际：%s", err)
		}
	}
}

func TestParseGithubKeyRefOptional(t *testing.T) {
	// 未配置 github 时，不需要 github 的密钥存在于 ssh_keys
	if _, err := Parse([]byte(validJSON(t))); err != nil {
		t.Fatalf("未配置 github 不应因缺少其密钥而报错：%v", err)
	}
}

// 严格模式：旧格式字段必须被拒绝，而且报错要说清怎么改。
func TestParseStrictRejectsLegacyFields(t *testing.T) {
	cases := map[string]struct {
		json string
		want string
	}{
		"wstunnel 段": {
			strings.Replace(validJSON(t), `"hosts": {`, `"wstunnel": {"host": "x"}, "hosts": {`, 1),
			"wstunnel",
		},
		"tooling.sync_alias": {
			strings.Replace(validJSON(t), `"tooling": {`, `"tooling": {"sync_alias": "old", `, 1),
			"sync_alias",
		},
		"根层 sync_alias": {
			strings.Replace(validJSON(t), `"hosts": {`, `"sync_alias": "old", "hosts": {`, 1),
			"sync_alias",
		},
		"拼错的字段": {
			strings.Replace(validJSON(t), `"hostname"`, `"host_name"`, 1),
			"host_name",
		},
		"hosts 里的自定义别名": {
			strings.Replace(validJSON(t), `"target":  {`, `"my-vm":  {`, 1),
			"hosts.my-vm",
		},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.json))
		if err == nil {
			t.Errorf("%s：严格模式应拒绝", name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：报错应提到 %q，实际：%s", name, c.want, err)
		}
		if !strings.Contains(err.Error(), "--print-schema") {
			t.Errorf("%s：报错应指向 --print-schema 方便对照，实际：%s", name, err)
		}
	}
}

func TestParseStrictAllowsAnnotations(t *testing.T) {
	js := strings.Replace(validJSON(t), `"hosts": {`, `"annotations": {"owner": "ops", "note": "任意备注"}, "hosts": {`, 1)
	if _, err := Parse([]byte(js)); err != nil {
		t.Fatalf("annotations 是允许的自由注解块：%v", err)
	}
}

func TestParseLenientIgnoresUnknown(t *testing.T) {
	js := strings.Replace(validJSON(t), `"hosts": {`, `"legacy_extra": 1, "hosts": {`, 1)
	if _, err := Parse([]byte(js)); err == nil {
		t.Error("严格模式应拒绝未知字段")
	}
	if _, err := ParseLenient([]byte(js)); err != nil {
		t.Errorf("宽松模式应忽略未知字段：%v", err)
	}
}
