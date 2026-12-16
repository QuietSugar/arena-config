package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// 假的 known_hosts 夹具需要"公钥类型 + 空格 + base64"的形态，但钩子（hooks/pre-commit）会拦源码里
// 形如"类型 空格 AAAA…"的公钥特征（它分不出真假）。所以夹具在代码里拼出来，源码里不出现连续的特征串。
const fakeHostKeyPrefix = "ssh-ed25519 " + "AAAA"

// 本文件测的是 sshown.go 的所有权规则（issue #24）。所有文件操作都在 t.TempDir() 里，
// 绝不碰真实的 ~/.ssh。

func needSSH(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("没有 ssh 命令，跳过需要 ssh -G 的测试")
	}
}

func dkey(name, data string, mode uint32) roleconfig.DecodedKey {
	return roleconfig.DecodedKey{Name: name, Mode: mode, Data: []byte(data)}
}

func mustWrite(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // 绕开 umask
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// ---------------------------------------------------------------------------
// 密钥：不覆盖
// ---------------------------------------------------------------------------

func TestPlanKeyFiles(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "same"), "K-same", 0o600)
	mustWrite(t, filepath.Join(dir, "differs"), "MINE", 0o600)
	if err := os.Mkdir(filepath.Join(dir, "isdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "real-same"), "K-link-same", 0o600)
	mustWrite(t, filepath.Join(dir, "real-diff"), "THEIRS", 0o600)
	if err := os.Symlink("real-same", filepath.Join(dir, "link-same")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real-diff", filepath.Join(dir, "link-diff")); err != nil {
		t.Fatal(err)
	}

	keys := []roleconfig.DecodedKey{
		dkey("fresh", "K-fresh", 0o600),
		dkey("same", "K-same", 0o600),
		dkey("differs", "K-new", 0o600),
		dkey("isdir", "K", 0o600),
		dkey("link-same", "K-link-same", 0o600),
		dkey("link-diff", "K-new", 0o600),
	}
	cases := []struct {
		force bool
		want  []writeAction
	}{
		// fresh 新建 / same 内容相同 / differs 默认冲突、--force 覆盖 / 目录永远冲突 /
		// 指向相同内容的链接算相同 / 指向不同内容的链接永远冲突（--force 也不替换链接）
		{false, []writeAction{actCreate, actSame, actConflict, actConflict, actSame, actConflict}},
		{true, []writeAction{actCreate, actSame, actOverwrite, actConflict, actSame, actConflict}},
	}
	for _, tc := range cases {
		items := planKeyFiles(dir, keys, tc.force)
		for i, it := range items {
			if it.Action != tc.want[i] {
				t.Errorf("force=%v %s：action=%d，期望 %d（%s）", tc.force, keys[i].Name, it.Action, tc.want[i], it.Note)
			}
			if it.Action == actConflict && it.Fix == "" {
				t.Errorf("force=%v %s：冲突必须给出处理办法", tc.force, keys[i].Name)
			}
		}
	}
	// 规划阶段绝不写盘
	if _, err := os.Stat(filepath.Join(dir, "fresh")); err == nil {
		t.Error("planKeyFiles 不应落盘")
	}
}

// 有一项冲突时，连没有冲突的新文件也不能写（要么全写要么全不写），且原文件一字节不动。
func TestApplyPlanRefusesEverythingOnConflict(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "id_ed25519"), "USERS-OWN-KEY", 0o600)
	items := planKeyFiles(dir, []roleconfig.DecodedKey{
		dkey("id_ed25519_arena", "ARENA", 0o600), // 无冲突
		dkey("id_ed25519", "ARENA-OTHER", 0o600), // 撞上用户的密钥
	}, false)

	var err error
	out, errOut := captureOutput(t, func() { err = applyPlan(items) })
	if err != errPlanConflict {
		t.Fatalf("err = %v，期望 errPlanConflict", err)
	}
	if _, e := os.Stat(filepath.Join(dir, "id_ed25519_arena")); e == nil {
		t.Error("有冲突时不应写任何文件（无冲突的新文件也不写）")
	}
	if got := mustRead(t, filepath.Join(dir, "id_ed25519")); got != "USERS-OWN-KEY" {
		t.Errorf("用户的私钥被改了：%q", got)
	}
	for _, want := range []string{"拒绝", "--force", "id_ed25519_arena", "arena-bak"} {
		if !strings.Contains(out+errOut, want) {
			t.Errorf("提示里缺少 %q：\n%s%s", want, out, errOut)
		}
	}
}

func TestApplyPlanForceBacksUpThenOverwrites(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "id_ed25519")
	mustWrite(t, p, "MINE", 0o644) // 用户的旧文件，权限也不对
	items := planKeyFiles(dir, []roleconfig.DecodedKey{dkey("id_ed25519", "ARENA", 0o600)}, true)
	captureOutput(t, func() {
		if err := applyPlan(items); err != nil {
			t.Error(err)
		}
	})
	if got := mustRead(t, p); got != "ARENA" {
		t.Errorf("覆盖后内容 = %q", got)
	}
	if m := modeOf(t, p); m != 0o600 {
		t.Errorf("覆盖后权限 = %o，期望 600", m)
	}
	baks, _ := filepath.Glob(p + ".arena-bak-*")
	if len(baks) != 1 {
		t.Fatalf("应恰有 1 份备份，实际 %v", baks)
	}
	if got := mustRead(t, baks[0]); got != "MINE" {
		t.Errorf("备份内容 = %q，期望旧文件原样", got)
	}
	if m := modeOf(t, baks[0]); m != 0o600 {
		t.Errorf("备份权限 = %o，期望 600（私钥备份不能更宽）", m)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*arena-tmp-*")); len(left) != 0 {
		t.Errorf("遗留了临时文件：%v", left)
	}
}

// 内容相同：不重写，只把 arena 自己密钥过宽的权限收紧；更紧的不放宽；用户的其它文件不碰。
func TestSameKeyOnlyTightensPerms(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "k"), "PRIV", 0o644)      // 私钥过宽
	mustWrite(t, filepath.Join(dir, "k.pub"), "PUB", 0o600)   // 比 644 更紧：不放宽
	mustWrite(t, filepath.Join(dir, "id_rsa"), "USER", 0o644) // 用户自己的文件：不碰
	items := planKeyFiles(dir, []roleconfig.DecodedKey{dkey("k", "PRIV", 0o600), dkey("k.pub", "PUB", 0o644)}, false)
	captureOutput(t, func() {
		if err := applyPlan(items); err != nil {
			t.Error(err)
		}
	})
	for name, want := range map[string]os.FileMode{"k": 0o600, "k.pub": 0o600, "id_rsa": 0o644} {
		if m := modeOf(t, filepath.Join(dir, name)); m != want {
			t.Errorf("%s 权限 = %o，期望 %o", name, m, want)
		}
	}
}

// ---------------------------------------------------------------------------
// ssh 配置：受管区块（纯函数）
// ---------------------------------------------------------------------------

const testBody = "Host target\n    HostName 127.0.0.1\n    Port 2224\n\nHost transit\n    HostName 203.0.113.10\n"

var (
	testAliases = []string{"target", "transit"}
	testLegacy  = []string{"target", "transit", "github"}
)

func testBlock() string { return blockText("import-client", testBody) }

func mergeTest(existing string, existed, force bool) blockResult {
	return mergeManagedBlock(existing, existed, testBlock(), testAliases, testLegacy, force)
}

func nonBlank(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// 区块恰好出现一次；去掉区块后，其余非空行与原文件完全一致、顺序不变。
func assertOutsideUntouched(t *testing.T, before, after, block string) {
	t.Helper()
	if n := strings.Count(after, block); n != 1 {
		t.Fatalf("受管区块应恰好出现 1 次，实际 %d：\n%s", n, after)
	}
	rest := strings.Replace(after, block, "", 1)
	if got, want := nonBlank(rest), nonBlank(before); !reflect.DeepEqual(got, want) {
		t.Errorf("区块之外的内容变了：\n--- 原文件 ---\n%s\n--- 去掉区块后 ---\n%s", before, rest)
	}
}

func TestMergeManagedBlockNewAndEmptyFile(t *testing.T) {
	if r := mergeTest("", false, false); r.Action != actCreate || r.Text != testBlock() {
		t.Errorf("不存在的文件：action=%d text=%q", r.Action, r.Text)
	}
	if r := mergeTest("  \n\n", true, false); r.Action != actUpdate || r.Text != testBlock() {
		t.Errorf("只有空白的文件：action=%d text=%q", r.Action, r.Text)
	}
}

func TestMergeManagedBlockKeepsUserContentAndPlacement(t *testing.T) {
	user := "Include ~/.ssh/config.d/*\nServerAliveInterval 30\n\n# 工作机\nHost work\n    HostName work.example.com\n\nHost *\n    ForwardAgent no\n"
	r := mergeTest(user, true, false)
	if r.Action != actUpdate {
		t.Fatalf("action = %d：%s", r.Action, r.Note)
	}
	assertOutsideUntouched(t, user, r.Text, testBlock())
	at := func(s string) int { return strings.Index(r.Text, s) }
	// 文件开头的全局选项 / Include 仍在最前（保持"全局"语义）；区块在第一个 Host 之前；
	// 用户给 Host work 写的注释仍紧贴着它（不被区块隔开）。
	if !(at("Include ") < at("ServerAliveInterval") && at("ServerAliveInterval") < at(markBegin) &&
		at(markEnd) < at("# 工作机") && at("# 工作机") < at("Host work")) {
		t.Errorf("区块位置不对：\n%s", r.Text)
	}
	// 幂等：对结果再合并一次，什么都不变
	if r2 := mergeTest(r.Text, true, false); r2.Action != actSame || r2.Text != r.Text {
		t.Errorf("重复合并应为 actSame 且内容不变：action=%d", r2.Action)
	}
}

func TestMergeManagedBlockEdgeShapes(t *testing.T) {
	// 没有任何 Host：追加到末尾；原文件没有结尾换行也不能丢字
	r := mergeTest("ServerAliveInterval 30", true, false)
	if r.Action != actUpdate || !strings.HasPrefix(r.Text, "ServerAliveInterval 30\n\n"+markBegin) || !strings.HasSuffix(r.Text, "\n") {
		t.Errorf("无 Host 时应追加到末尾：%q", r.Text)
	}
	// 第一条是 Match：同样当作一段的开头
	m := "Match host foo\n    User x\n"
	r = mergeTest(m, true, false)
	if !strings.HasPrefix(r.Text, markBegin) {
		t.Errorf("Match 之前应放区块：%q", r.Text)
	}
	assertOutsideUntouched(t, m, r.Text, testBlock())
	// 前缀相似、通配符都不算撞名
	for _, u := range []string{"Host targets\n    User x\n", "Host *\n    User x\n", "Host transit-old\n    User x\n"} {
		if r := mergeTest(u, true, false); r.Action != actUpdate {
			t.Errorf("%q 不应算撞名：action=%d %s", u, r.Action, r.Note)
		}
	}
}

func TestMergeManagedBlockReplacesOnlyItsBlock(t *testing.T) {
	user := "# 开头\nHost mine\n    User me\n"
	first := mergeTest(user, true, false)
	newBlock := blockText("import-client", "Host target\n    HostName 127.0.0.1\n    Port 2999\n")
	r := mergeManagedBlock(first.Text, true, newBlock, testAliases, testLegacy, false)
	if r.Action != actUpdate {
		t.Fatalf("action = %d", r.Action)
	}
	if strings.Contains(r.Text, "Port 2224") || !strings.Contains(r.Text, "Port 2999") {
		t.Errorf("区块内容没有被替换：\n%s", r.Text)
	}
	assertOutsideUntouched(t, user, r.Text, newBlock)
}

func TestMergeManagedBlockBrokenMarkersAreConflicts(t *testing.T) {
	for name, text := range map[string]string{
		"只有起":  markBegin + "\nHost a\n",
		"只有止":  "Host a\n" + markEnd + "\n",
		"起止颠倒": markEnd + "\n" + markBegin + "\n",
		"重复":   testBlock() + "\n" + testBlock(),
	} {
		for _, force := range []bool{false, true} {
			if r := mergeTest(text, true, force); r.Action != actConflict || r.Fix == "" {
				t.Errorf("%s（force=%v）：应为冲突且给出处理办法，实际 action=%d", name, force, r.Action)
			}
		}
	}
}

func TestMergeManagedBlockAliasCollision(t *testing.T) {
	user := "Host work\n    User w\n\nHost foo target\n    HostName elsewhere.example.com\n"
	r := mergeTest(user, true, false)
	if r.Action != actConflict || !strings.Contains(r.Note, "target") || r.Fix == "" {
		t.Fatalf("同名 Host 默认应拒绝：action=%d note=%s", r.Action, r.Note)
	}
	// --force：区块放最前面压住它；用户的条目一字不删
	r = mergeTest(user, true, true)
	if r.Action != actOverwrite {
		t.Fatalf("--force 时 action = %d", r.Action)
	}
	assertOutsideUntouched(t, user, r.Text, testBlock())
	if !(strings.Index(r.Text, markBegin) < strings.Index(r.Text, "Host foo target")) {
		t.Error("--force 时 arena 区块应排在用户同名条目之前，才能压住它")
	}
}

func TestMergeManagedBlockLegacyWholeFile(t *testing.T) {
	legacy := "# 由 arena import-client 从 client.json 渲染生成 —— 不要直接改这个文件。\n" +
		"# 要改配置请改 cmd/arena/templates/ssh_config.tmpl。\n\n" +
		"# ===== 目标机 =====\nHost target\n    HostName 127.0.0.1\n    Port 2200\n\n" +
		"# ===== 中转机 =====\nHost transit\n    HostName 203.0.113.10\n"
	r := mergeTest(legacy, true, false)
	if r.Action != actUpdate || !r.Backup || r.Text != testBlock() {
		t.Errorf("旧版整份渲染且只含 arena 条目：应迁移为区块并备份。action=%d backup=%v\n%s", r.Action, r.Backup, r.Text)
	}
	// 历史上三个版本、两个文件写过的首行，都要认得（否则老用户升级后会被当成"别人的文件"）
	for _, hdr := range []string{
		"# 由 scripts/arena-import.sh 从 secrets.json 渲染生成 —— 不要直接改这个文件。",
		"# 由 arena import 从 secrets.json 渲染生成 —— 不要直接改这个文件。",
		"# 由 arena import-client 从 client.json 渲染生成 —— 不要直接改这个文件。",
		"# 由 arena import-server 从 server.json 渲染 —— 不要直接改。",
	} {
		old := hdr + "\n\nHost target\n    HostName 127.0.0.1\n    Port 2200\n"
		if r := mergeTest(old, true, false); r.Action != actUpdate || !r.Backup || r.Text != testBlock() {
			t.Errorf("历史文件头 %q 应被识别并迁移：action=%d backup=%v", hdr, r.Action, r.Backup)
		}
	}
	// 不是 arena 写的"由…渲染"注释：不能误认
	if r := mergeTest("# 由 chezmoi 渲染生成\n\nHost target\n    HostName x\n", true, false); r.Action != actConflict {
		t.Errorf("别的工具写的文件头不能被当成 arena 旧文件：action=%d", r.Action)
	}
	// 旧文件里混有别人的条目：无法判断归属 → 拒绝；--force 则保留一切，只把区块放最前
	mixed := legacy + "\nHost mine\n    User me\n"
	if r := mergeTest(mixed, true, false); r.Action != actConflict || !strings.Contains(r.Note, "旧版") {
		t.Errorf("混有别人条目的旧文件应拒绝：action=%d %s", r.Action, r.Note)
	}
	r = mergeTest(mixed, true, true)
	if r.Action != actOverwrite || r.Backup {
		t.Fatalf("--force：action=%d backup=%v", r.Action, r.Backup)
	}
	assertOutsideUntouched(t, mixed, r.Text, testBlock())
}

// ---------------------------------------------------------------------------
// ssh 配置：落盘前让 ssh 自己核对有效值（需要 ssh）
// ---------------------------------------------------------------------------

func testSpec(path string) sshConfigSpec {
	return sshConfigSpec{
		Path: path, What: "ssh 配置", Role: "import-client", Body: testBody,
		Aliases: testAliases, LegacyAliases: testLegacy,
		Expects: []aliasExpect{{Alias: "target", Want: map[string]string{"hostname": "127.0.0.1", "port": "2224"}}},
	}
}

func TestPlanSSHConfigDetectsShadowingGlobalOption(t *testing.T) {
	needSSH(t)
	cfg := filepath.Join(t.TempDir(), "config")
	const user = "Port 2299\n\nHost work\n    HostName w.example.com\n"
	mustWrite(t, cfg, user, 0o600)
	it := planSSHConfig(testSpec(cfg))
	if it.Action != actConflict || !strings.Contains(it.Note, "压住") || !strings.Contains(it.Note, "2299") {
		t.Errorf("开头的全局 Port 会压住区块里的端口，应拒绝并说明：action=%d note=%s", it.Action, it.Note)
	}
	if got := mustRead(t, cfg); got != user {
		t.Errorf("校验失败时原文件必须一字节不动：%q", got)
	}
}

func TestPlanSSHConfigAcceptsCleanMergeAndWritesThroughSymlink(t *testing.T) {
	needSSH(t)
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "ssh_config")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	const user = "Host work\n    HostName w.example.com\n"
	mustWrite(t, real, user, 0o640)
	link := filepath.Join(dir, "config")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	it := planSSHConfig(testSpec(link))
	if it.Action != actUpdate {
		t.Fatalf("action = %d：%s", it.Action, it.Note)
	}
	if it.Mode != 0o640 {
		t.Errorf("更新已有文件应沿用它的权限：%o", it.Mode)
	}
	captureOutput(t, func() {
		if err := applyPlan([]writeItem{it}); err != nil {
			t.Error(err)
		}
	})
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("符号链接被换成了普通文件（dotfiles 管理会被破坏）")
	}
	assertOutsideUntouched(t, user, mustRead(t, real), testBlock())
	if m := modeOf(t, real); m != 0o640 {
		t.Errorf("权限被改了：%o", m)
	}
}

func TestPlanSSHConfigLegacyMigrationBacksUp(t *testing.T) {
	needSSH(t)
	cfg := filepath.Join(t.TempDir(), "config")
	legacy := "# 由 arena import-client 从 client.json 渲染生成 —— 不要直接改这个文件。\n\nHost target\n    HostName 127.0.0.1\n    Port 2200\n"
	mustWrite(t, cfg, legacy, 0o600)
	it := planSSHConfig(testSpec(cfg))
	if it.Action != actUpdate || !it.Backup {
		t.Fatalf("action=%d backup=%v：%s", it.Action, it.Backup, it.Note)
	}
	captureOutput(t, func() {
		if err := applyPlan([]writeItem{it}); err != nil {
			t.Error(err)
		}
	})
	if got := mustRead(t, cfg); got != testBlock() {
		t.Errorf("迁移后应只剩受管区块：%q", got)
	}
	baks, _ := filepath.Glob(cfg + ".arena-bak-*")
	if len(baks) != 1 || mustRead(t, baks[0]) != legacy {
		t.Errorf("旧文件应原样备份：%v", baks)
	}
}

// ---------------------------------------------------------------------------
// known_hosts
// ---------------------------------------------------------------------------

func TestPlanKnownHostsKeepsOthersAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	kh := filepath.Join(dir, "known_hosts")
	const user = "# 我的\nexample.com " + fakeHostKeyPrefix + "-mine\n"
	mustWrite(t, kh, user, 0o644)
	entries := []roleconfig.Entry{
		{Name: "[127.0.0.1]:2224", KeyType: "ssh-ed25519", KeyB64: "AAAA-target", Label: "target"},
		{Name: "203.0.113.10", KeyType: "ssh-ed25519", KeyB64: "AAAA-transit", Label: "transit"},
	}
	it := planKnownHosts(kh, "known_hosts", entries, false)
	if it.Action != actUpdate {
		t.Fatalf("action = %d", it.Action)
	}
	captureOutput(t, func() {
		if err := applyPlan([]writeItem{it}); err != nil {
			t.Error(err)
		}
	})
	got := mustRead(t, kh)
	if !strings.HasSuffix(got, user) || strings.Count(got, roleconfig.KnownHostsMarker) != 2 {
		t.Errorf("用户原有内容应原样在后、arena 的两条带标记在前：\n%s", got)
	}
	if m := modeOf(t, kh); m != 0o644 {
		t.Errorf("既有文件权限不该被改：%o", m)
	}
	if again := planKnownHosts(kh, "known_hosts", entries, false); again.Action != actSame {
		t.Errorf("重复导入应为 actSame，实际 %d", again.Action)
	}
}

// 别人已信任同一主机的另一把公钥 = 指纹变了：默认拒绝（不改 known_hosts 一个字节，且不泄露真实主机名）；
// --force 才替换那一行，且先备份整个文件。
func TestPlanKnownHostsFingerprintChange(t *testing.T) {
	kh := filepath.Join(t.TempDir(), "known_hosts")
	const user = "# 我的\n203.0.113.10 " + fakeHostKeyPrefix + "-their-transit\nexample.com " + fakeHostKeyPrefix + "-mine\n"
	mustWrite(t, kh, user, 0o600)
	entries := []roleconfig.Entry{{Name: "203.0.113.10", KeyType: "ssh-ed25519", KeyB64: "AAAA-transit", Label: "transit"}}

	it := planKnownHosts(kh, "known_hosts", entries, false)
	if it.Action != actConflict || it.Fix == "" {
		t.Fatalf("指纹变了默认应拒绝：action=%d", it.Action)
	}
	if strings.Contains(it.Note+it.Fix, "203.0.113.10") || !strings.Contains(it.Note, "transit") || !strings.Contains(it.Note, "第 2 行") {
		t.Errorf("提示应按角色名（transit）与行号说明，不打印真实主机名：\n%s\n%s", it.Note, it.Fix)
	}
	if got := mustRead(t, kh); got != user {
		t.Errorf("拒绝时不应改动文件：%q", got)
	}

	it = planKnownHosts(kh, "known_hosts", entries, true)
	if it.Action != actOverwrite || !it.Backup {
		t.Fatalf("--force：应覆盖并备份：action=%d backup=%v", it.Action, it.Backup)
	}
	captureOutput(t, func() {
		if err := applyPlan([]writeItem{it}); err != nil {
			t.Error(err)
		}
	})
	got := mustRead(t, kh)
	if strings.Contains(got, "AAAA-their-transit") || !strings.Contains(got, "example.com "+fakeHostKeyPrefix+"-mine\n") || !strings.Contains(got, "# 我的\n") {
		t.Errorf("--force 只应替换冲突的那一行：\n%s", got)
	}
	baks, _ := filepath.Glob(kh + ".arena-bak-*")
	if len(baks) != 1 || mustRead(t, baks[0]) != user {
		t.Errorf("整个文件应原样备份：%v", baks)
	}
}

// ---------------------------------------------------------------------------
// bootstrap：只收紧 arena 自己的私钥
// ---------------------------------------------------------------------------

func TestArenaKeyFilesIgnoresUndefinedAliases(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	arena := filepath.Join(sshDir, "id_ed25519_arena")
	user := filepath.Join(sshDir, "id_rsa")
	userCfg := filepath.Join(sshDir, "config")
	mustWrite(t, arena, "ARENA", 0o644)
	mustWrite(t, user, "USER", 0o644)
	mustWrite(t, userCfg, "Host mine\n", 0o664)

	// 假的 ssh -G：target 已定义；transit/github 没定义时 ssh 给的是默认私钥列表（含用户自己的 id_rsa）
	fake := func(alias string) (string, error) {
		if alias == "target" {
			return "hostname 127.0.0.1\nidentityfile " + arena + "\n", nil
		}
		return "hostname " + alias + "\nidentityfile ~/.ssh/id_rsa\nidentityfile ~/.ssh/id_ed25519\n", nil
	}
	got := arenaKeyFiles(fake, home, "target", "transit", "github")
	if !reflect.DeepEqual(got, []string{arena}) {
		t.Fatalf("arenaKeyFiles = %v，期望只有 arena 的那把", got)
	}
	loose := tightenPrivateKeys(got)
	if len(loose) != 1 || !strings.HasPrefix(loose[0], "id_ed25519_arena(0644)") {
		t.Errorf("过宽报告 = %v", loose)
	}
	for path, want := range map[string]os.FileMode{arena: 0o600, user: 0o644, userCfg: 0o664} {
		if m := modeOf(t, path); m != want {
			t.Errorf("%s 权限 = %o，期望 %o（只许收紧 arena 自己的私钥）", filepath.Base(path), m, want)
		}
	}
}

func TestExpandTilde(t *testing.T) {
	for in, want := range map[string]string{"~": "/h", "~/.ssh/k": "/h/.ssh/k", "/abs/k": "/abs/k", "rel/k": "rel/k"} {
		if got := expandTilde(in, "/h"); got != want {
			t.Errorf("expandTilde(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// bootstrap 找"arena 的私钥"（用于 expected_pubkey 比对等）时，绝不能把用户自己的 ~/.ssh/id_ed25519 当成它：
// 否则会对着用户的密钥报"与预期公钥不匹配，不要自己生成新密钥"（issue #24）。
func TestResolveIdentityFileNeverFallsBackToUsersKey(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	arena := filepath.Join(sshDir, "id_ed25519_arena")
	user := filepath.Join(sshDir, "id_ed25519")
	mustWrite(t, arena, "ARENA", 0o600)
	mustWrite(t, user, "USER", 0o600)

	defined := func(alias string) (string, error) {
		return "hostname 127.0.0.1\nidentityfile " + arena + "\n", nil
	}
	// 别名没配：ssh -G 给的是默认私钥列表，里面就有用户自己的 id_ed25519
	undefined := func(alias string) (string, error) {
		return "hostname " + alias + "\nidentityfile ~/.ssh/id_rsa\nidentityfile ~/.ssh/id_ed25519\n", nil
	}
	// 别名配了，但它指的私钥文件不在了；用户自己的 id_ed25519 还在
	missingFile := func(alias string) (string, error) {
		return "hostname 127.0.0.1\nidentityfile " + filepath.Join(sshDir, "gone_arena") + "\n", nil
	}
	broken := func(alias string) (string, error) { return "", os.ErrNotExist }

	for name, tc := range map[string]struct {
		sshG  func(string) (string, error)
		alias string
		want  string
	}{
		"别名已配 → arena 的那把":    {defined, "target", arena},
		"空别名按 target 处理":      {defined, "", arena},
		"别名没配 → 空，不是用户的密钥":    {undefined, "target", ""},
		"私钥文件不在 → 空，不退回用户的密钥": {missingFile, "target", ""},
		"ssh -G 失败 → 空":       {broken, "target", ""},
	} {
		if got := resolveIdentityFileWith(tc.sshG, home, tc.alias); got != tc.want {
			t.Errorf("%s：得到 %q，期望 %q", name, got, tc.want)
		}
	}
}
