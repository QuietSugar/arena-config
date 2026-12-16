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
	"regexp"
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
		"arena_version": version,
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
		"arena_version": version,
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

// ---------------------------------------------------------------------------
// issue #24-C：版本门。版本不符的 JSON 在任何写盘之前就被拒绝（连计划都不打印）。
// ---------------------------------------------------------------------------

func writeTempJSON(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportRefusesVersionMismatchBeforeAnyWrite(t *testing.T) {
	for _, role := range []string{"client", "server"} {
		t.Run(role, func(t *testing.T) {
			home := isolatedHome(t)
			sshDir := filepath.Join(home, ".ssh")
			if err := os.MkdirAll(sshDir, 0o700); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(sshDir, "id_ed25519"), "MINE", 0o600)
			before := snapshotDir(t, home)

			base := clientJSONFor(t, "id_ed25519_arena", "K")
			imp := doImportClient
			if role == "server" {
				base = serverJSONFor(t, "id_ed25519_arena", "K")
				imp = doImportServer
			}
			orig, err := os.ReadFile(base)
			if err != nil {
				t.Fatal(err)
			}
			bad := strings.Replace(string(orig), `"arena_version":"`+version+`"`, `"arena_version":"9.9.9"`, 1)
			if bad == string(orig) {
				t.Fatalf("夹具里没找到 arena_version：%s", orig)
			}
			rc, out := imp(t, "--from-json", writeTempJSON(t, bad))
			if rc != 1 {
				t.Fatalf("rc = %d，期望 1\n%s", rc, out)
			}
			for _, want := range []string{"版本不匹配", "9.9.9", version, "arena version"} {
				if !strings.Contains(out, want) {
					t.Errorf("提示里缺少 %q：\n%s", want, out)
				}
			}
			if strings.Contains(out, "写盘计划") {
				t.Error("版本门应在规划写盘之前就拒绝")
			}
			if after := snapshotDir(t, home); after != before {
				t.Errorf("版本不符时不应有任何改动：\n%s\n---\n%s", before, after)
			}
		})
	}
}

// 旧格式（只有 schema、没有 arena_version）：明确报错，并告诉人怎么改（issue：由维护者决定，这里选"明确报错"）。
func TestImportOldFormatWithoutVersionIsExplicitError(t *testing.T) {
	home := isolatedHome(t)
	before := snapshotDir(t, home)
	old := `{"schema": "arena-client/1", "ssh_keys": [], "target": {"hostname": "127.0.0.1", "port": 2224}}`
	rc, out := doImportClient(t, "--from-json", writeTempJSON(t, old))
	if rc != 1 {
		t.Fatalf("rc = %d，期望 1\n%s", rc, out)
	}
	// 改法里给的是基础版本（JSON 该写发布版本号，不写 -dev）
	baseVer := strings.SplitN(version, "-", 2)[0]
	for _, want := range []string{`缺少 "arena_version"`, "旧格式", "schema", `"arena_version": "` + baseVer + `"`} {
		if !strings.Contains(out, want) {
			t.Errorf("提示里缺少 %q：\n%s", want, out)
		}
	}
	if after := snapshotDir(t, home); after != before {
		t.Error("旧格式被拒绝时不应写任何东西")
	}
}

// 角色拿错（server.json 喂给 import-client）：版本对了之后，由结构判断并点明。
func TestImportWrongRoleIsExplicitError(t *testing.T) {
	isolatedHome(t)
	rc, out := doImportClient(t, "--from-json", serverJSONFor(t, "id_ed25519_arena", "K"))
	if rc != 1 || !strings.Contains(out, "这是 server.json") {
		t.Errorf("rc=%d，应点明这是 server.json：\n%s", rc, out)
	}
	rc, out = doImportServer(t, "--from-json", clientJSONFor(t, "id_ed25519_arena", "K"))
	if rc != 1 || !strings.Contains(out, "这是 client.json") {
		t.Errorf("rc=%d，应点明这是 client.json：\n%s", rc, out)
	}
}

// `arena version`、`arena --version` 的输出相同，格式固定为 "arena <版本>"
// （release-smoke 会拿 tag 去掉 v 之后与发布构建的输出做精确比较）。
// 版本来自 VERSION 文件；测试二进制不是发布构建，所以带 -dev 后缀（VERSION 自带后缀时原样）。
func TestVersionCommandMatchesVersionFile(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	file := strings.TrimSpace(string(raw))
	wantVer := file
	if !strings.ContainsAny(file, "-+") {
		wantVer += "-dev"
	}
	want := "arena " + wantVer + "\n"
	if version != wantVer {
		t.Fatalf("version = %q，期望 %q（VERSION 文件 = %q；非发布构建 = VERSION + -dev）", version, wantVer, file)
	}
	for _, args := range [][]string{{"--version"}, {"version"}} {
		var rc int
		out, _ := captureOutput(t, func() { rc = dispatch(args) })
		if rc != 0 || out != want {
			t.Errorf("arena %v → rc=%d 输出 %q，期望 %q", args, rc, out, want)
		}
	}
	var rc int
	out, _ := captureOutput(t, func() { rc = runVersion([]string{"--json"}) })
	if rc != 0 || strings.TrimSpace(out) != `{"version":"`+version+`","release_build":false}` {
		t.Errorf("--json 输出 = %q（测试二进制不是 release 构建，release_build 应为 false）", out)
	}
	if rc := runVersion([]string{"--bogus"}); rc != 2 {
		t.Errorf("未知参数应返回 2，实际 %d", rc)
	}
}

// 发布构建报 VERSION 原样；开发构建带 -dev；VERSION 自带后缀时不再叠加。
func TestBuildVersion(t *testing.T) {
	for _, tc := range []struct {
		file    string
		release bool
		want    string
	}{
		{"0.2.1", true, "0.2.1"},
		{"0.2.1", false, "0.2.1-dev"},
		{"0.2.2-rc1", true, "0.2.2-rc1"},
		{"0.2.2-rc1", false, "0.2.2-rc1"},
		{"0.2.2+b5", false, "0.2.2+b5"},
	} {
		if got := buildVersion(tc.file, tc.release); got != tc.want {
			t.Errorf("buildVersion(%q, release=%v) = %q，期望 %q", tc.file, tc.release, got, tc.want)
		}
	}
}

// issue #24 定稿：-dev 后缀不挡导入（按基础版本比，并提示"开发版"）；
// --strict-version 才要求完全一致；基础版本不同，带不带 -dev 都拒绝。
func TestImportDevSuffixAndStrictVersion(t *testing.T) {
	needSSH(t)
	base := strings.SplitN(version, "-", 2)[0] // 测试二进制是 <VERSION>-dev
	if base == version {
		t.Fatalf("测试二进制应是开发构建（带后缀），实际 version = %q", version)
	}
	for _, role := range []string{"client", "server"} {
		for _, tc := range []struct {
			name    string
			jsonVer string
			extra   []string
			wantRC  int
			want    []string // 输出必须包含
			notWant []string // 输出不应包含
		}{
			{"JSON 与程序同为开发版", version, nil, 0, []string{"开发版"}, nil},
			{"JSON 无后缀、程序带 -dev：互通并提示", base, nil, 0, []string{"开发版", "基础版本 " + base}, nil},
			{"--strict-version：后缀不同被挡下", base, []string{"--strict-version"}, 1, []string{"版本不匹配", "--strict-version", "后缀也必须相同"}, []string{"写盘计划"}},
			{"--strict-version：完全一致通过", version, []string{"--strict-version"}, 0, []string{"开发版"}, []string{"版本不匹配"}},
			{"基础版本不同：都带 -dev 也拒绝", "9.9.9-dev", nil, 1, []string{"版本不匹配", "9.9.9-dev", version}, []string{"写盘计划", "已加 --strict-version"}},
		} {
			t.Run(role+"/"+tc.name, func(t *testing.T) {
				home := isolatedHome(t)
				var jsonPath string
				imp := doImportClient
				if role == "server" {
					jsonPath, imp = serverJSONFor(t, "id_ed25519_arena", "K"), doImportServer
				} else {
					jsonPath = clientJSONFor(t, "id_ed25519_arena", "K")
				}
				orig, err := os.ReadFile(jsonPath)
				if err != nil {
					t.Fatal(err)
				}
				doc := strings.Replace(string(orig), `"arena_version":"`+version+`"`, `"arena_version":"`+tc.jsonVer+`"`, 1)
				if tc.jsonVer != version && doc == string(orig) {
					t.Fatalf("夹具里没找到 arena_version：%s", orig)
				}
				before := snapshotDir(t, home)
				rc, out := imp(t, append([]string{"--from-json", writeTempJSON(t, doc)}, tc.extra...)...)
				if rc != tc.wantRC {
					t.Fatalf("rc = %d，期望 %d\n%s", rc, tc.wantRC, out)
				}
				for _, w := range tc.want {
					if !strings.Contains(out, w) {
						t.Errorf("输出缺少 %q：\n%s", w, out)
					}
				}
				for _, w := range tc.notWant {
					if strings.Contains(out, w) {
						t.Errorf("输出不应包含 %q：\n%s", w, out)
					}
				}
				if tc.wantRC != 0 {
					if after := snapshotDir(t, home); after != before {
						t.Errorf("被拒绝时不应有任何改动：\n%s\n---\n%s", before, after)
					}
				}
			})
		}
	}
}

// VERSION 是版本号的唯一来源：仓库里写给人照抄的 ARENA_VERSION=vX.Y.Z 示例必须与它一致。
// （这是发版清单"改三处示例"的机器兜底；CLIENT.md 曾因为清单没列它而停在旧版本。）
func TestVersionExamplesMatchVersionFile(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	want := "ARENA_VERSION=v" + strings.TrimSpace(string(raw))
	re := regexp.MustCompile(`ARENA_VERSION=v[0-9][0-9A-Za-z.\-]*`)
	files := []string{"scripts/install-arena.sh", "USAGE.md", "CLIENT.md", "SERVER.md", "README.md"}
	found := 0
	for _, f := range files {
		b, err := os.ReadFile("../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllString(string(b), -1) {
			found++
			if m != want {
				t.Errorf("%s 里的示例 %s 与 VERSION 不一致（应为 %s）：发版时要和 VERSION 一起改", f, m, want)
			}
		}
	}
	if found == 0 {
		t.Error("一个示例都没找到：这个测试失效了（文件改名或示例写法变了？）")
	}
}
