package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// 端到端：真的跑 runImportClient / runImportServer，但 HOME 指向临时目录。
// 绝不碰真实的 ~/.ssh —— 这正是 #24 要杜绝的事故，测试自己更不能犯。

func isolatedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if !strings.HasPrefix(home, os.TempDir()) {
		t.Fatalf("测试 HOME 不在临时目录下：%s", home)
	}
	t.Setenv("HOME", home)
	return home
}

// captureOutput 临时接管 stdout / stderr（边跑边读，避免管道写满卡死）。
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	re, we, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = wo, we
	outC, errC := make(chan string, 1), make(chan string, 1)
	go func() { b, _ := io.ReadAll(ro); outC <- string(b) }()
	go func() { b, _ := io.ReadAll(re); errC <- string(b) }()
	func() {
		defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
		fn()
	}()
	wo.Close()
	we.Close()
	return <-outC, <-errC
}

// snapshotDir 把目录树（相对路径 + 类型 + 权限 + 内容摘要）压成一个字符串，用来断言"一个字节都没变"。
func snapshotDir(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		line := fmt.Sprintf("%s %s %04o", rel, info.Mode().Type(), info.Mode().Perm())
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			line += " " + hex.EncodeToString(sum[:8])
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func clientJSONFor(t *testing.T, keyName, keyData string) string {
	t.Helper()
	doc := map[string]any{
		"schema": "arena-client/1",
		"ssh_keys": []any{map[string]any{
			"name": keyName, "kind": "private", "mode": "600",
			"data_b64": base64.StdEncoding.EncodeToString([]byte(keyData)),
		}},
		"transit": map[string]any{"host": "203.0.113.10", "user": "root", "key": keyName},
		"target":  map[string]any{"hostname": "127.0.0.1", "port": 2224, "user": "dev", "key": keyName},
		"host_keys": []any{
			map[string]any{"alias": "target", "key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="},
			map[string]any{"alias": "transit", "key_type": "ssh-ed25519", "key_b64": "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="},
		},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "client.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func serverJSONFor(t *testing.T, keyName, keyData string) string {
	t.Helper()
	doc := map[string]any{
		"schema": "arena-server/1",
		"ssh_keys": []any{map[string]any{
			"name": keyName, "kind": "private", "mode": "600",
			"data_b64": base64.StdEncoding.EncodeToString([]byte(keyData)),
		}},
		"transit":   map[string]any{"host": "203.0.113.10", "user": "root", "key": keyName},
		"forward":   map[string]any{"remote_port": 2224, "local_target": "192.168.1.50:22"},
		"host_keys": []any{map[string]any{"key_type": "ssh-ed25519", "key_b64": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func doImportClient(t *testing.T, args ...string) (rc int, out string) {
	t.Helper()
	o, e := captureOutput(t, func() { rc = runImportClient(args) })
	return rc, o + e
}

func doImportServer(t *testing.T, args ...string) (rc int, out string) {
	t.Helper()
	o, e := captureOutput(t, func() { rc = runImportServer(args) })
	return rc, o + e
}

// 核心场景（issue #24 标题）：用户自己已有 ~/.ssh/id_ed25519，JSON 里的密钥也叫这个名字
// → 必须拒绝，且什么都不改（连 ~/.arena-secrets 都不建、~/.ssh 目录权限都不动）。
func TestImportClientRefusesToOverwriteForeignKey(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(sshDir, "id_ed25519"), "USERS-OWN-PRIVATE-KEY", 0o600)
	mustWrite(t, filepath.Join(sshDir, "config"), "Host mine\n    HostName mine.example.com\n", 0o600)
	before := snapshotDir(t, home)

	rc, out := doImportClient(t, "--from-json", clientJSONFor(t, "id_ed25519", "ARENA-PRIVATE-KEY"))
	t.Logf("用户看到的输出：\n%s", out)
	if rc != 1 {
		t.Fatalf("退出码 = %d，期望 1\n%s", rc, out)
	}
	if after := snapshotDir(t, home); after != before {
		t.Errorf("拒绝导入时不应有任何改动：\n--- 之前 ---\n%s\n--- 之后 ---\n%s", before, after)
	}
	for _, want := range []string{"拒绝", "未写", "id_ed25519", "--force", "id_ed25519_arena", "没有写任何文件"} {
		if !strings.Contains(out, want) {
			t.Errorf("提示里缺少 %q：\n%s", want, out)
		}
	}
}

// 密钥改用 arena 命名空间后可以导入：用户的密钥、config、known_hosts 里别人的内容原样保留；
// 重复导入是幂等的（~/.ssh 下一个字节都不变）。
func TestImportClientKeepsUserFilesAndIsIdempotent(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const (
		userKey = "USERS-OWN-PRIVATE-KEY"
		userKH  = "# 我自己信任的\nexample.com " + fakeHostKeyPrefix + "-mine\n"
	)
	// Include 指向临时 HOME 内、并不存在的目录：ssh 会安静地忽略，也不会去读真实 home 里的东西
	userCfg := "Include " + filepath.Join(sshDir, "config.d") + "/*\nServerAliveInterval 30\n\n# 工作机\nHost work\n    HostName work.example.com\n\nHost *\n    ForwardAgent no\n"
	mustWrite(t, filepath.Join(sshDir, "id_ed25519"), userKey, 0o600)
	mustWrite(t, filepath.Join(sshDir, "config"), userCfg, 0o600)
	mustWrite(t, filepath.Join(sshDir, "known_hosts"), userKH, 0o644)
	jsonPath := clientJSONFor(t, "id_ed25519_arena", "ARENA-PRIVATE-KEY")

	rc, out := doImportClient(t, "--from-json", jsonPath)
	t.Logf("用户看到的输出（首次导入）：\n%s", out)
	if rc != 0 {
		t.Fatalf("导入失败 rc=%d\n%s", rc, out)
	}
	if got := mustRead(t, filepath.Join(sshDir, "id_ed25519")); got != userKey {
		t.Errorf("用户自己的私钥被改了：%q", got)
	}
	if got := mustRead(t, filepath.Join(sshDir, "id_ed25519_arena")); got != "ARENA-PRIVATE-KEY" {
		t.Errorf("arena 的密钥没写对：%q", got)
	}
	if m := modeOf(t, filepath.Join(sshDir, "id_ed25519_arena")); m != 0o600 {
		t.Errorf("arena 私钥权限 = %o", m)
	}
	cfg := mustRead(t, filepath.Join(sshDir, "config"))
	assertOutsideUntouched(t, userCfg, cfg, blockText("import-client", renderedClientBody(t, jsonPath)))
	kh := mustRead(t, filepath.Join(sshDir, "known_hosts"))
	if !strings.HasSuffix(kh, userKH) || strings.Count(kh, "arena-managed") != 2 {
		t.Errorf("known_hosts：用户内容应原样在后，arena 两条带标记在前：\n%s", kh)
	}
	if m := modeOf(t, filepath.Join(sshDir, "known_hosts")); m != 0o644 {
		t.Errorf("known_hosts 既有权限被改了：%o", m)
	}
	// ssh 眼里的有效配置：arena 的别名生效，且不影响用户自己的 Host
	sshG := func(alias string) map[string]string {
		o, err := exec.Command("ssh", "-F", filepath.Join(sshDir, "config"), "-G", alias).Output()
		if err != nil {
			t.Fatalf("ssh -G %s 失败：%v", alias, err)
		}
		return parseSSHG(string(o))
	}
	if g := sshG("target"); g["port"] != "2224" || g["user"] != "dev" || g["hostname"] != "127.0.0.1" || g["stricthostkeychecking"] != "true" {
		t.Errorf("ssh -G target 不符合预期：port=%q user=%q hostname=%q stricthostkeychecking=%q",
			g["port"], g["user"], g["hostname"], g["stricthostkeychecking"])
	}
	if g := sshG("work"); g["hostname"] != "work.example.com" || g["forwardagent"] != "no" || g["serveraliveinterval"] != "30" {
		t.Errorf("用户自己的 Host work / Host * / 全局选项受影响了：hostname=%q forwardagent=%q serveraliveinterval=%q",
			g["hostname"], g["forwardagent"], g["serveraliveinterval"])
	}

	// 幂等：再导入一次，~/.ssh 下一个字节都不变
	snap := snapshotDir(t, sshDir)
	rc, out = doImportClient(t, "--from-json", jsonPath)
	t.Logf("用户看到的输出（重复导入）：\n%s", out)
	if rc != 0 {
		t.Fatalf("重复导入失败 rc=%d\n%s", rc, out)
	}
	if after := snapshotDir(t, sshDir); after != snap {
		t.Errorf("重复导入改动了 ~/.ssh：\n--- 之前 ---\n%s\n--- 之后 ---\n%s", snap, after)
	}
}

// renderedClientBody 复现导入时渲染进区块的内容（用与 import-client 相同的函数）。
func renderedClientBody(t *testing.T, jsonPath string) string {
	t.Helper()
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	c, err := roleconfig.ParseClient(data)
	if err != nil {
		t.Fatal(err)
	}
	body, err := renderIf(sshConfigTmpl, "GITHUB", c.HasGithub(), clientConfigSubs(c, filepath.Join(os.Getenv("HOME"), ".ssh")))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestImportClientForceBacksUpForeignKey(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(sshDir, "id_ed25519"), "MINE", 0o600)

	rc, out := doImportClient(t, "--from-json", clientJSONFor(t, "id_ed25519", "ARENA-PRIVATE-KEY"), "--force")
	if rc != 0 {
		t.Fatalf("--force 导入失败 rc=%d\n%s", rc, out)
	}
	if got := mustRead(t, filepath.Join(sshDir, "id_ed25519")); got != "ARENA-PRIVATE-KEY" {
		t.Errorf("--force 后内容 = %q", got)
	}
	baks, _ := filepath.Glob(filepath.Join(sshDir, "id_ed25519.arena-bak-*"))
	if len(baks) != 1 || mustRead(t, baks[0]) != "MINE" {
		t.Errorf("旧密钥应被原样备份：%v", baks)
	}
	if !strings.Contains(out, "备份") {
		t.Errorf("输出应告知备份位置：\n%s", out)
	}
}

// --overwrite 是 --force 的别名（issue #24 里两个名字都出现过）。
func TestImportOverwriteIsAliasOfForce(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(sshDir, "id_ed25519"), "MINE", 0o600)
	if rc, out := doImportClient(t, "--from-json", clientJSONFor(t, "id_ed25519", "ARENA-PRIVATE-KEY"), "--overwrite"); rc != 0 {
		t.Fatalf("--overwrite 导入失败 rc=%d\n%s", rc, out)
	}
	if got := mustRead(t, filepath.Join(sshDir, "id_ed25519")); got != "ARENA-PRIVATE-KEY" {
		t.Errorf("--overwrite 后内容 = %q", got)
	}
	if baks, _ := filepath.Glob(filepath.Join(sshDir, "id_ed25519.arena-bak-*")); len(baks) != 1 {
		t.Errorf("--overwrite 同样要先备份：%v", baks)
	}
}

// 老版本（v0.2.x）整份渲染的 ~/.ssh/config：整个文件都是 arena 写的 → 迁移成受管区块，旧文件先备份。
func TestImportClientMigratesLegacyConfig(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := "# 由 arena import-client 从 client.json 渲染生成 —— 不要直接改这个文件。\n\nHost target\n    HostName 127.0.0.1\n    Port 2200\n\nHost transit\n    HostName 203.0.113.10\n"
	mustWrite(t, filepath.Join(sshDir, "config"), legacy, 0o600)

	if rc, out := doImportClient(t, "--from-json", clientJSONFor(t, "id_ed25519_arena", "K")); rc != 0 {
		t.Fatalf("rc=%d\n%s", rc, out)
	}
	cfg := mustRead(t, filepath.Join(sshDir, "config"))
	if strings.Count(cfg, markBegin) != 1 || strings.Contains(cfg, "Port 2200") || strings.Count(cfg, "Host target") != 1 {
		t.Errorf("迁移后应只有一份新区块、旧的 2200 端口不应残留：\n%s", cfg)
	}
	baks, _ := filepath.Glob(filepath.Join(sshDir, "config.arena-bak-*"))
	if len(baks) != 1 || mustRead(t, baks[0]) != legacy {
		t.Errorf("旧 config 应原样备份：%v", baks)
	}
}

func TestImportServerRefusesForeignKeyAndKeepsOwnership(t *testing.T) {
	needSSH(t)
	home := isolatedHome(t)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(sshDir, "id_ed25519"), "MINE", 0o600)
	before := snapshotDir(t, home)

	rc, out := doImportServer(t, "--from-json", serverJSONFor(t, "id_ed25519", "ARENA-SERVER-KEY"))
	if rc != 1 {
		t.Fatalf("rc = %d，期望 1\n%s", rc, out)
	}
	if after := snapshotDir(t, home); after != before {
		t.Errorf("import-server 拒绝时不应有任何改动：\n%s\n---\n%s", before, after)
	}

	// 换成 arena 命名空间的名字：成功；server-config 只有受管区块，known_hosts.server 带标记
	mustWrite(t, filepath.Join(sshDir, "server-config"), "Host mine\n    User me\n", 0o600)
	if rc, out := doImportServer(t, "--from-json", serverJSONFor(t, "id_ed25519_arena", "ARENA-SERVER-KEY")); rc != 0 {
		t.Fatalf("rc=%d\n%s", rc, out)
	}
	sc := mustRead(t, filepath.Join(sshDir, "server-config"))
	if !strings.Contains(sc, "Host mine\n    User me\n") || strings.Count(sc, markBegin) != 1 || !strings.Contains(sc, "Host transit") {
		t.Errorf("server-config 应保留用户内容并只多出一个受管区块：\n%s", sc)
	}
	if kh := mustRead(t, filepath.Join(sshDir, "known_hosts.server")); !strings.Contains(kh, "arena-managed") {
		t.Errorf("known_hosts.server 的 arena 条目应带标记：\n%s", kh)
	}
	if got := mustRead(t, filepath.Join(sshDir, "id_ed25519")); got != "MINE" {
		t.Errorf("用户的密钥被改了：%q", got)
	}
}

// 守门测试：两个导入命令不许绕过「先规划、再落盘」直接写文件。
// 新增写 ~/.ssh 的代码请走 sshown.go（plan* → reviewPlan → commitPlan）。
func TestImportersDoNotWriteFilesDirectly(t *testing.T) {
	for _, f := range []string{"import_client.go", "import_server.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, banned := range []string{"os.WriteFile(", "os.Create(", "os.OpenFile(", "write600(filepath.Join(sshDir"} {
			if strings.Contains(src, banned) {
				t.Errorf("%s 里出现了 %s：写 ~/.ssh 必须走 sshown.go 的计划/落盘（见 AGENTS.md ③¾）", f, banned)
			}
		}
	}
}
