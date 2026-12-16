// sshown.go —— 写 ~/.ssh 的「所有权规则」（issue #24）。
//
// 一句话：arena 只维护**自己的那一份**，绝不整份覆盖别人的文件、绝不动别人的条目。
//
//	密钥         已存在且内容不同 → 整个导入拒绝（一个字都不写）；--force 才覆盖，且先备份
//	ssh 配置     只写/替换 "# >>> arena-managed" … "# <<< arena-managed" 之间的受管区块，区块外原样保留
//	known_hosts  只增改带 arena-managed 注释的条目（见 roleconfig.MergeKnownHosts）；
//	             别人已信任同一主机的另一把公钥 → 视为指纹变了，拒绝（--force 才替换，且先备份）
//	权限         只收紧 arena 自己写的文件；用户的其它文件一律不碰
//
// 所有写 ~/.ssh 的代码都必须走这里的「先规划、再落盘」两步（import_ownership_test.go 有测试守着）：
//
//  1. plan*：只读。算出每个文件怎么处理（新建 / 更新 / 不变 / 覆盖 / 冲突），不写任何东西；
//  2. applyPlan：先把计划整份打印出来；有任何冲突就一个字都不写；否则逐项原子落盘（临时文件 + rename）。
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// ---------------------------------------------------------------------------
// 计划模型
// ---------------------------------------------------------------------------

type writeAction int

const (
	actCreate    writeAction = iota // 新建
	actUpdate                       // 只更新自己的那一段，其余内容原样保留
	actSame                         // 已是最新：不写
	actOverwrite                    // --force：备份旧文件后覆盖
	actConflict                     // 冲突：默认拒绝，整个导入一个字都不写
)

// writeItem 是计划里的一项：要对某个路径做什么。
type writeItem struct {
	Path    string
	What    string      // 给人看的名称：私钥 / 公钥 / ssh 配置 / known_hosts
	Action  writeAction //
	Data    []byte      // 落盘的**完整**新内容（actSame / actConflict 时忽略）
	Mode    os.FileMode // 新建文件的权限；更新已有文件时沿用它原来的权限
	Backup  bool        // 落盘前先备份旧文件
	Tighten bool        // 整个文件都是 arena 的（密钥）：内容相同时也把过宽的权限收紧
	Note    string      // 补充说明（冲突原因等）
	Fix     string      // 仅冲突：怎么办
}

var errPlanConflict = errors.New("写盘计划有冲突，未写入任何文件")

func conflictItem(it writeItem, note, fix string) writeItem {
	it.Action, it.Note, it.Fix = actConflict, note, fix
	return it
}

// tilde 把 $HOME 前缀缩写成 ~，让计划输出短一点、好读。
func tilde(p string) string {
	if h := os.Getenv("HOME"); h != "" && (p == h || strings.HasPrefix(p, h+string(filepath.Separator))) {
		return "~" + strings.TrimPrefix(p, h)
	}
	return p
}

// resolveLink 返回符号链接指向的真实路径；不存在或不是链接时原样返回。
// 写文件要落在真实文件上，否则会把用户（比如 dotfiles 管理工具）建的链接换成普通文件。
func resolveLink(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// ---------------------------------------------------------------------------
// 规划：密钥文件
// ---------------------------------------------------------------------------

func keyLabel(name string) string {
	if strings.HasSuffix(name, ".pub") {
		return "公钥"
	}
	return "私钥"
}

// planKeyFiles 规划密钥写盘：
//
//	不存在                → 新建
//	已存在、内容相同      → 不动内容（只收紧过宽的权限）
//	已存在、内容不同      → 冲突（默认拒绝）；--force 则先备份再覆盖
//	符号链接/目录/读不了  → 冲突，且 --force 也不绕过（没法安全地备份或替换）
func planKeyFiles(sshDir string, keys []roleconfig.DecodedKey, force bool) []writeItem {
	items := make([]writeItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, planOneKey(filepath.Join(sshDir, k.Name), k, force))
	}
	return items
}

func planOneKey(path string, k roleconfig.DecodedKey, force bool) writeItem {
	it := writeItem{Path: path, What: keyLabel(k.Name), Data: k.Data, Mode: os.FileMode(k.Mode).Perm(), Tighten: true}
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		it.Action = actCreate
		return it
	}
	if err != nil {
		return conflictItem(it, fmt.Sprintf("无法检查该路径：%v", err), "先解决该路径的访问问题（--force 也不会绕过）")
	}
	if st.IsDir() {
		return conflictItem(it, "该路径是目录", "请手工处理后重试（--force 也不会替换目录）")
	}
	cur, err := os.ReadFile(path) // 符号链接会被跟随：这里只比较内容
	if err != nil {
		return conflictItem(it, fmt.Sprintf("已存在但读不了：%v", err), "读不到内容就无法判断是不是你自己的密钥，arena 不写（--force 也不会绕过）")
	}
	if bytes.Equal(cur, k.Data) {
		it.Action = actSame
		it.Note = "内容相同，不改"
		return it
	}
	if !st.Mode().IsRegular() {
		return conflictItem(it, "已存在，是符号链接/特殊文件，且内容与 JSON 不同", "请手工处理该路径后重试（--force 也不会替换符号链接）")
	}
	if force {
		it.Action, it.Backup = actOverwrite, true
		it.Note = "内容与 JSON 不同；--force：覆盖前先备份旧文件"
		return it
	}
	return conflictItem(it, "已存在且内容与 JSON 不同（很可能是你自己的密钥）", keyFix(k.Name))
}

func keyFix(name string) string {
	base := strings.TrimSuffix(name, ".pub")
	return fmt.Sprintf("二选一：① 把 JSON 里这把密钥改名到 arena 命名空间（arena_* 或 *_arena，如 %s_arena；"+
		"transit/target/github 的 key 字段同步改）——推荐，永远不会撞上你自己的密钥；"+
		"② 确认旧文件可以被替换：加 --force（旧文件会先备份为 %s.arena-bak-<时间>）", base, name)
}

// ---------------------------------------------------------------------------
// 规划：ssh 配置（受管区块）
// ---------------------------------------------------------------------------

const (
	markBegin = "# >>> arena-managed"
	markEnd   = "# <<< arena-managed"
)

// isLegacyHeaderLine 认出 arena 历史版本整份渲染 ssh 配置时写的首行注释：
//
//	# 由 scripts/arena-import.sh 从 secrets.json 渲染生成 …   （初始版）
//	# 由 arena import 从 secrets.json 渲染生成 …              （v0.1.x）
//	# 由 arena import-client 从 client.json 渲染生成 …        （v0.2.x）
//	# 由 arena import-server 从 server.json 渲染 …            （v0.2.x，server-config）
func isLegacyHeaderLine(t string) bool {
	return strings.HasPrefix(t, "# 由 ") && strings.Contains(t, "arena") && strings.Contains(t, "渲染")
}

// blockText 生成受管区块：起止标记 + 渲染内容。
func blockText(role, body string) string {
	return markBegin + "（" + role + "）>>> 本区块由 arena 维护，重跑导入会整块重写；区块之外的内容 arena 一律不动\n" +
		strings.TrimRight(body, "\n") + "\n" +
		markEnd + "（" + role + "）<<<\n"
}

type blockResult struct {
	Text   string // 合并后的完整文件内容
	Action writeAction
	Note   string
	Fix    string // 仅冲突
	Backup bool
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// sshKeyword 取一行 ssh 配置的关键字（小写）与其余部分；空行/注释返回空。
func sshKeyword(line string) (kw, rest string) {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") {
		return "", ""
	}
	i := strings.IndexAny(t, " \t=")
	if i < 0 {
		return strings.ToLower(t), ""
	}
	return strings.ToLower(t[:i]), strings.TrimLeft(t[i:], " \t=")
}

func markerLines(lines []string) (begins, ends []int) {
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, markBegin):
			begins = append(begins, i)
		case strings.HasPrefix(t, markEnd):
			ends = append(ends, i)
		}
	}
	return begins, ends
}

func hasLegacyHeader(text string) bool {
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return isLegacyHeaderLine(t)
		}
	}
	return false
}

// onlyArenaContent：文件里除注释外，只有 arena 自己的 Host 段（没有全局选项、没有 Match、没有别人的 Host）。
func onlyArenaContent(lines []string, arenaAliases []string) bool {
	ok := map[string]bool{}
	for _, a := range arenaAliases {
		ok[a] = true
	}
	inStanza := false
	for _, l := range lines {
		kw, rest := sshKeyword(l)
		switch kw {
		case "":
		case "host":
			ps := strings.Fields(rest)
			if len(ps) == 0 {
				return false
			}
			for _, p := range ps {
				if !ok[strings.Trim(p, `"`)] {
					return false
				}
			}
			inStanza = true
		case "match":
			return false
		default:
			if !inStanza {
				return false // 第一个 Host 之前的是全局选项：不是 arena 写的
			}
		}
	}
	return true
}

// collisions 返回文件里已经被别人定义的 arena 别名（Host 行里出现了同名模式）。
func collisions(lines []string, aliases []string) []string {
	want := map[string]bool{}
	for _, a := range aliases {
		want[a] = true
	}
	seen := map[string]bool{}
	var hit []string
	for _, l := range lines {
		kw, rest := sshKeyword(l)
		if kw != "host" {
			continue
		}
		for _, p := range strings.Fields(rest) {
			p = strings.Trim(p, `"`)
			if want[p] && !seen[p] {
				seen[p] = true
				hit = append(hit, p)
			}
		}
	}
	sort.Strings(hit)
	return hit
}

// firstStanza 返回第一条 Host/Match 所在行（向上吸附紧贴着它的注释行，免得把用户给这一段写的注释隔开）；
// 没有则返回 len(lines)（追加到末尾）。
// 插在它之前：文件开头的全局选项 / Include 仍留在最前面、保持"全局"语义；
// 而 arena 的 Host 段排在用户其它 Host * 之前，ssh 以先出现的值为准。
func firstStanza(lines []string) int {
	for i, l := range lines {
		if kw, _ := sshKeyword(l); kw == "host" || kw == "match" {
			j := i
			for j > 0 && strings.HasPrefix(strings.TrimSpace(lines[j-1]), "#") {
				j--
			}
			return j
		}
	}
	return len(lines)
}

// mergeManagedBlock 把受管区块合并进已有文件内容（纯函数，不碰磁盘）。
//
//	已有一对完整标记        → 原地替换区块，区块外原样保留
//	标记残缺/重复           → 冲突（边界不明就不动；--force 也不绕过）
//	旧版整份渲染且只含 arena → 迁移：整份换成区块（旧文件先备份）
//	arena 别名已被别人定义   → 冲突；--force 则把区块放最前，别人的条目原样留着（被压住，不删）
//	其它                    → 区块插在第一条 Host/Match 之前（没有则追加到末尾），其余原样保留
func mergeManagedBlock(existing string, existed bool, block string, aliases, legacyAliases []string, force bool) blockResult {
	lines := splitLines(existing)
	begins, ends := markerLines(lines)
	switch {
	case len(begins) == 1 && len(ends) == 1 && begins[0] < ends[0]:
		out := strings.Join(lines[:begins[0]], "") + block + strings.Join(lines[ends[0]+1:], "")
		if out == existing {
			return blockResult{Text: out, Action: actSame, Note: "受管区块已是最新"}
		}
		return blockResult{Text: out, Action: actUpdate, Note: "只替换 arena 受管区块，区块外的内容原样保留"}
	case len(begins) != 0 || len(ends) != 0:
		return blockResult{Action: actConflict,
			Note: fmt.Sprintf("arena-managed 标记不成对或重复（起 %d 处、止 %d 处）", len(begins), len(ends)),
			Fix:  "边界不明时 arena 不会改动文件：请手工检查该文件里的 arena-managed 标记（删掉残缺的标记或整个区块）后重试（--force 也不会绕过）"}
	}

	if strings.TrimSpace(existing) == "" {
		a := actUpdate
		if !existed {
			a = actCreate
		}
		return blockResult{Text: block, Action: a, Note: "只写 arena 受管区块"}
	}

	hit := collisions(lines, aliases)
	if hasLegacyHeader(existing) && onlyArenaContent(lines, legacyAliases) {
		return blockResult{Text: block, Action: actUpdate, Backup: true,
			Note: "旧版整份渲染的文件（里面只有 arena 的条目）→ 迁移为受管区块；旧文件先备份"}
	}
	if len(hit) > 0 && !force {
		note := "文件里已有同名 Host：" + strings.Join(hit, "、") + "（不是 arena 受管区块里的）"
		if hasLegacyHeader(existing) {
			note += "；该文件是旧版整份渲染的，但里面混有 arena 之外的条目，无法判断哪些是你加的"
		}
		return blockResult{Action: actConflict,
			Note: note,
			Fix: "二选一：① 把你自己的这几个 Host 改个名（arena 的别名是固定的，ssh target / arena sync 都靠它）；" +
				"② 加 --force：arena 区块放在最前面，ssh 以先出现的值为准，所以 arena 的设置会压住你同名的条目——你的条目不会被改动或删除"}
	}

	idx := firstStanza(lines)
	pre := strings.Join(lines[:idx], "")
	if pre != "" && !strings.HasSuffix(pre, "\n") {
		pre += "\n"
	}
	if pre != "" && !strings.HasSuffix(pre, "\n\n") {
		pre += "\n" // 区块前空一行
	}
	post := strings.Join(lines[idx:], "")
	out := pre + block
	if post != "" {
		out += "\n" + post // 区块后空一行，再接用户的内容
	}
	where := "插在第一条 Host/Match 之前"
	if idx == len(lines) {
		where = "追加到文件末尾"
	}
	note := "新增 arena 受管区块（" + where + "；你的内容原样保留）"
	if len(hit) > 0 {
		note += "；⚠️ 你同名的 Host（" + strings.Join(hit, "、") + "）仍在文件里，会被 arena 区块压住（--force）"
	}
	a := actUpdate
	if len(hit) > 0 {
		a = actOverwrite // 显式 opt-in：用户的同名条目被压住
	}
	return blockResult{Text: out, Action: a, Note: note}
}

// aliasExpect：合并后，ssh -G <别名> 的这些有效值必须等于 arena 渲染时的值。
// 否则说明文件里排在区块之前的全局选项压住了 arena 的设置（ssh 以先出现的值为准）。
type aliasExpect struct {
	Alias string
	Want  map[string]string // ssh -G 输出里的「小写选项名 → 期望值」
}

func parseSSHG(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok {
			continue
		}
		if _, dup := m[k]; !dup {
			m[k] = strings.TrimSpace(v)
		}
	}
	return m
}

// verifySSHConfig 把合并后的内容落到**临时目录**的临时文件，让 ssh 自己解析：
// ① 语法（ssh -G localhost，非 0 即不认）；② 关键别名的有效值与 arena 的预期一致。
// 通过才允许替换正式文件，所以校验失败时正式文件一个字节都没动。
func verifySSHConfig(content string, expects []aliasExpect) error {
	f, err := os.CreateTemp("", "arena-sshcfg-*.conf")
	if err != nil {
		return fmt.Errorf("写临时配置失败：%w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return fmt.Errorf("写临时配置失败：%w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("写临时配置失败：%w", err)
	}
	out, err := exec.Command("ssh", "-F", tmp, "-G", "localhost").CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh 配置校验不通过（合并后的内容 ssh 不认；原文件未改动）：%s", strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "" {
		return errors.New("ssh -G 没有输出（异常），原文件未改动")
	}
	var bad []string
	for _, ex := range expects {
		o, err := exec.Command("ssh", "-F", tmp, "-G", ex.Alias).CombinedOutput()
		if err != nil {
			return fmt.Errorf("ssh -G %s 失败（原文件未改动）：%s", ex.Alias, strings.TrimSpace(string(o)))
		}
		got := parseSSHG(string(o))
		keys := make([]string, 0, len(ex.Want))
		for k := range ex.Want {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !strings.EqualFold(got[k], ex.Want[k]) {
				bad = append(bad, fmt.Sprintf("%s 的 %s 实际是 %q，arena 区块要的是 %q", ex.Alias, k, got[k], ex.Want[k]))
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("你的 ssh 配置里排在 arena 区块之前的全局选项压住了 arena 的设置（原文件未改动）：\n      %s\n"+
			"      把这些全局选项挪进 Host * 段（放在文件靠后的位置），再重试", strings.Join(bad, "\n      "))
	}
	return nil
}

type sshConfigSpec struct {
	Path          string
	What          string
	Role          string   // import-client / import-server
	Body          string   // 渲染好的 Host 段
	Aliases       []string // 本次要定义的别名（用来发现撞名）
	LegacyAliases []string // 旧版整份渲染时可能出现的 arena 别名（用来认旧文件）
	Expects       []aliasExpect
	Force         bool
}

// planSSHConfig 规划 ssh 配置文件的写入：只动受管区块，其余内容原样带过去。
func planSSHConfig(sp sshConfigSpec) writeItem {
	it := writeItem{Path: sp.Path, What: sp.What, Mode: 0o600}
	real := resolveLink(sp.Path)
	cur, err := os.ReadFile(real)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return conflictItem(it, fmt.Sprintf("读不了既有文件：%v", err), "读不到内容就无法保证不覆盖你的配置，arena 不写（--force 也不会绕过）")
	}
	if existed {
		if st, err := os.Stat(real); err == nil {
			it.Mode = st.Mode().Perm()
		}
	}
	res := mergeManagedBlock(string(cur), existed, blockText(sp.Role, sp.Body), sp.Aliases, sp.LegacyAliases, sp.Force)
	it.Action, it.Note, it.Fix, it.Backup = res.Action, res.Note, res.Fix, res.Backup
	if res.Action == actConflict || res.Action == actSame {
		return it
	}
	it.Data = []byte(res.Text)
	if err := verifySSHConfig(res.Text, sp.Expects); err != nil {
		return conflictItem(it, err.Error(), "按上面的提示改完再重试（--force 不能绕过这一项校验）")
	}
	return it
}

// ---------------------------------------------------------------------------
// 规划：known_hosts
// ---------------------------------------------------------------------------

// planKnownHosts 规划 known_hosts 的写入：只增改 arena 自己的条目（合并规则见 roleconfig.MergeKnownHosts）。
//
//	读不到既有文件        → 冲突（宁可不写，也不能冒着覆盖已有信任的风险）
//	别人已信任另一把公钥  → 冲突：这台主机的公钥与你之前信任的不一样（对方重装了，或有人在中间），
//	                       先确认；--force 才替换那几行，且先备份整个文件
func planKnownHosts(path, what string, entries []roleconfig.Entry, force bool) writeItem {
	it := writeItem{Path: path, What: what, Mode: 0o600}
	real := resolveLink(path)
	cur, err := os.ReadFile(real)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return conflictItem(it, fmt.Sprintf("读不了既有文件：%v", err), "为避免覆盖已有信任，arena 不写（--force 也不会绕过）；先解决读取问题")
	}
	if existed {
		if st, err := os.Stat(real); err == nil {
			it.Mode = st.Mode().Perm()
		}
	}
	clashes := roleconfig.KnownHostsClashes(string(cur), entries)
	if len(clashes) > 0 && !force {
		var parts []string
		for _, c := range clashes {
			parts = append(parts, fmt.Sprintf("第 %d 行（%s 的 %s）", c.Line, c.Label, c.KeyType))
		}
		return conflictItem(it,
			"已有不是 arena 写的行，记录的是另一把公钥："+strings.Join(parts, "、")+
				" —— 与 JSON 里的主机公钥不同",
			"这意味着该主机的指纹变了：可能是对方重装了，也可能有人在中间。先向 JSON 的提供者确认哪个对；"+
				"确认 JSON 才是对的，再加 --force（只替换这几行，整个文件先备份）。在此之前 arena 不会改动你的 known_hosts")
	}
	merged := roleconfig.MergeKnownHosts(string(cur), entries)
	if len(clashes) > 0 {
		merged = roleconfig.MergeKnownHostsForce(string(cur), entries)
		it.Backup = true
	}
	it.Data = []byte(merged)
	switch {
	case !existed:
		it.Action = actCreate
		it.Note = fmt.Sprintf("写入 arena 自己的 %d 条（带 %s 标记）", len(entries), roleconfig.KnownHostsMarker)
	case merged == string(cur):
		it.Action = actSame
		it.Note = "arena 的条目已在，不改"
	case len(clashes) > 0:
		it.Action = actOverwrite
		it.Note = fmt.Sprintf("--force：替换 %d 行别人写的、公钥不同的旧条目，其余行原样保留；旧文件先备份", len(clashes))
	default:
		it.Action = actUpdate
		it.Note = "只增改 arena 自己的条目，其余行原样保留"
	}
	return it
}

// ---------------------------------------------------------------------------
// 落盘
// ---------------------------------------------------------------------------

func planTag(a writeAction) (tag, color string) {
	switch a {
	case actCreate:
		return "新建", cOK
	case actUpdate:
		return "更新", cOK
	case actSame:
		return "不变", cOK
	case actOverwrite:
		return "强制", cWarn
	default:
		return "拒绝", cFail
	}
}

func printPlan(items []writeItem) {
	fmt.Println("== 写盘计划（先看清再动手；任何一项冲突则整体不写）==")
	anyConflict := false
	for _, it := range items {
		anyConflict = anyConflict || it.Action == actConflict
	}
	for _, it := range items {
		tag, color := planTag(it.Action)
		line := it.What + " " + tilde(it.Path)
		if it.Note != "" {
			line += "（" + it.Note + "）"
		}
		// 有冲突时整体不写：别让"新建/更新"字样误导人以为已经写了
		if anyConflict && it.Action != actConflict && it.Action != actSame {
			tag, color = "未写", cWarn
			line += "（本次整体不写）"
		}
		mark(color, tag, line)
	}
}

// reviewPlan 打印计划；有冲突则打印逐项原因与处理办法，返回 errPlanConflict。
// 它不写任何东西 —— 调用方在它通过之后才可以建目录、改权限、落盘（冲突时零副作用）。
func reviewPlan(items []writeItem) error {
	printPlan(items)
	n := 0
	for _, it := range items {
		if it.Action == actConflict {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	fmt.Fprintf(os.Stderr, "\n[FAIL] %d 处冲突 —— 本次导入没有写任何文件。逐项说明：\n", n)
	for _, it := range items {
		if it.Action == actConflict {
			fmt.Fprintf(os.Stderr, "  • %s %s\n    原因：%s\n    处理：%s\n", it.What, tilde(it.Path), it.Note, it.Fix)
		}
	}
	return errPlanConflict
}

// commitPlan 逐项落盘（reviewPlan 通过之后才调用）。
func commitPlan(items []writeItem) error {
	for _, it := range items {
		if err := applyItem(it); err != nil {
			return err
		}
	}
	return nil
}

// applyPlan = reviewPlan + commitPlan。
func applyPlan(items []writeItem) error {
	if err := reviewPlan(items); err != nil {
		return err
	}
	return commitPlan(items)
}

func applyItem(it writeItem) error {
	switch it.Action {
	case actSame:
		if it.Tighten {
			tightenPerm(it.Path, it.Mode)
		}
		return nil
	case actCreate, actUpdate, actOverwrite:
		if it.Backup {
			bak, err := backupFile(it.Path)
			if err != nil {
				return fmt.Errorf("备份 %s 失败，未覆盖：%w", it.Path, err)
			}
			mark(cWarn, "备份", tilde(it.Path)+" → "+tilde(bak))
		}
		if err := atomicWrite(it.Path, it.Data, it.Mode); err != nil {
			return fmt.Errorf("写 %s 失败：%w", it.Path, err)
		}
		if it.Tighten {
			tightenPerm(it.Path, it.Mode)
		}
	}
	return nil
}

// atomicWrite 先写同目录的临时文件（0600 起步，写完再设成目标权限），再 rename 到位：
// 中途失败/断电不会留下截断的半个文件。目标是符号链接时写到真实文件上，不把链接换掉。
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	path = resolveLink(path)
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".arena-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// backupFile 把 path 复制到同目录的 <path>.arena-bak-<时间戳>（0600，绝不覆盖已有备份）。
func backupFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405")
	for i := 1; i <= 100; i++ {
		bak := fmt.Sprintf("%s.arena-bak-%s", path, stamp)
		if i > 1 {
			bak = fmt.Sprintf("%s-%d", bak, i)
		}
		f, err := os.OpenFile(bak, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			os.Remove(bak)
			return "", err
		}
		if err := f.Close(); err != nil {
			os.Remove(bak)
			return "", err
		}
		return bak, nil
	}
	return "", errors.New("备份文件名冲突次数过多")
}

// tightenPerm 只收紧、不放宽：去掉 want 之外的权限位（比如私钥的 group/other 位）。
func tightenPerm(path string, want os.FileMode) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	if cur := st.Mode().Perm(); cur&^want != 0 {
		_ = os.Chmod(path, cur&want)
	}
}

// ---------------------------------------------------------------------------
// bootstrap：只收紧 arena 自己的私钥
// ---------------------------------------------------------------------------

func expandTilde(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// arenaKeyFiles 返回 arena 自己的别名（target / transit / github）在 ssh 配置里指定的私钥文件。
//
// 只认「别名确实在配置里定义了」的：没定义的别名，ssh -G 会给出一串默认私钥
// （~/.ssh/id_rsa、id_ed25519 …），那是用户自己的，arena 无权动。
// sshG 可注入（测试用假的 ssh -G 输出）。
func arenaKeyFiles(sshG func(alias string) (string, error), home string, aliases ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range aliases {
		if a == "" {
			continue
		}
		txt, err := sshG(a)
		if err != nil {
			continue
		}
		defined := false
		var files []string
		for _, l := range strings.Split(txt, "\n") {
			if v, ok := strings.CutPrefix(l, "hostname "); ok && !strings.EqualFold(strings.TrimSpace(v), a) {
				defined = true
			}
			if v, ok := strings.CutPrefix(l, "identityfile "); ok {
				files = append(files, expandTilde(strings.TrimSpace(v), home))
			}
		}
		if !defined {
			continue
		}
		for _, f := range files {
			if seen[f] {
				continue
			}
			if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// tightenPrivateKeys 把给定私钥文件的过宽权限收紧到 600，返回修之前就过宽的那些（"文件名(权限)"）。
func tightenPrivateKeys(files []string) []string {
	var loose []string
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		if p := st.Mode().Perm(); p&0o077 != 0 {
			loose = append(loose, fmt.Sprintf("%s(%04o)", filepath.Base(f), p))
			_ = os.Chmod(f, 0o600)
		}
	}
	return loose
}
