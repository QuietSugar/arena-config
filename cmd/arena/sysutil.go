package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// 本文件的系统侧小工具：目录/权限/自安装/仓库识别。

func itoa(n int) string { return strconv.Itoa(n) }

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func mustMkdirAll(dir string, mode os.FileMode) {
	if err := os.MkdirAll(dir, mode); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 建目录 %s：%v\n", dir, err)
		os.Exit(1)
	}
	_ = os.Chmod(dir, mode)
}

// write600 写文件并压成 600（无论如何都私密）。
func write600(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 写 %s：%v\n", path, err)
		os.Exit(1)
	}
	_ = os.Chmod(path, 0o600)
}

// resolveRepoRoot：显式传入优先；否则 cwd 若同时有 AGENTS.md 与 hooks/ 目录，
// 视为仓库根。认不出来返回空串（调用方跳过仓库相关步骤）。
func resolveRepoRoot(flag string) string {
	if flag != "" {
		abs, err := filepath.Abs(flag)
		if err == nil {
			return abs
		}
		return flag
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	if st, err := os.Stat(filepath.Join(cwd, "AGENTS.md")); err == nil && !st.IsDir() {
		if st, err := os.Stat(filepath.Join(cwd, "hooks")); err == nil && st.IsDir() {
			return cwd
		}
	}
	return ""
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.CombinedOutput()
	return string(b), err
}

// cleanStaleSockets 清理 ~/.ssh/cm 下没有进程持有的 socket（与原 bash 逻辑一致）。
func cleanStaleSockets(cmDir string) {
	entries, err := os.ReadDir(cmDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sock") {
			continue
		}
		p := filepath.Join(cmDir, e.Name())
		if st, err := os.Stat(p); err != nil || st.Mode()&os.ModeSocket == 0 {
			continue
		}
		if out, err := exec.Command("pgrep", "-f", "ControlPath="+p).Output(); err != nil || len(bytes.TrimSpace(out)) == 0 {
			_ = os.Remove(p)
		}
	}
}

// normalizeKeyPerms 权限归一：.pub → 644，其余 id_*/github_*/ *_deploy → 600；config/known_hosts → 600。
func normalizeKeyPerms(sshDir string) {
	for _, pat := range []string{"id_*", "*_deploy", "github_*"} {
		matches, _ := filepath.Glob(filepath.Join(sshDir, pat))
		for _, f := range matches {
			st, err := os.Stat(f)
			if err != nil || st.IsDir() {
				continue
			}
			if strings.HasSuffix(f, ".pub") {
				_ = os.Chmod(f, 0o644)
			} else {
				_ = os.Chmod(f, 0o600)
			}
		}
	}
	for _, name := range []string{"config", "known_hosts"} {
		if st, err := os.Stat(filepath.Join(sshDir, name)); err == nil && !st.IsDir() {
			_ = os.Chmod(filepath.Join(sshDir, name), 0o600)
		}
	}
}

// writeSSHConfigChecked 写 ssh 配置之前先落临时文件、用 `ssh -G` 让 ssh 自己解析，
// 通过才替换正式文件 —— 避免渲染出一个 ssh 不认的配置把宿主机的 ssh 用坏。
//
// `ssh` 没有"只校验配置"的命令；`ssh -G <host>` 会把配置完整解析并把结果打出来，
// 遇到非法选项就以非 0 退出（实测："Bad configuration option"）。这是客户端侧能做的校验。
func writeSSHConfigChecked(path, content string) error {
	tmp := path + ".check.tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写临时配置 %s 失败：%w", tmp, err)
	}
	defer os.Remove(tmp)
	out, err := exec.Command("ssh", "-F", tmp, "-G", "localhost").CombinedOutput()
	if err != nil {
		// 解析失败：不动正式文件，把 ssh 的原始报错原样给出
		return fmt.Errorf("ssh 配置校验不通过（%s 未替换）：%s", path, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("ssh -G 没有输出（异常），%s 未替换", path)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败：%w", path, err)
	}
	return os.Chmod(path, 0o600)
}

// mergeKnownHosts 把 entries 合并进 path 指向的 known_hosts（只增改自己的条目）。
//
// 绝不整份覆盖：读不到或读失败时按"空文件"处理（等价于只写自己的条目），
// 其它条目、注释、空行原样保留。宿主机已有的手工信任不受影响。
func mergeKnownHosts(path string, entries []roleconfig.Entry) error {
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		// 读失败就不要写：宁可本次不生效，也不能覆盖掉读不到的内容
		return fmt.Errorf("读取 %s 失败，为避免覆盖已有信任，本次不写入：%w", path, err)
	}
	merged := roleconfig.MergeKnownHosts(string(old), entries)
	if merged == string(old) {
		return nil
	}
	return os.WriteFile(path, []byte(merged), 0o600)
}

// writeBashrcBlock 幂等写入 PATH/KEY/VL 快捷变量，并让新 shell 自动 source env.sh（由 import-client 调用）。
//
// 两个历史坑一起修：
//   - env.sh 头注释写着"供 shell 里 source"，但从来没人 source 它 —— 那几行等于没生效；
//   - VL 原来用 grep -oP，macOS 的 BSD grep 没有 -P，会静默退化成 "ssh target"。
//
// 幂等靠「块标记」：旧版本写的块会被整块替换（而不是再追加一份），
// 因为标记串随版本变，按老办法只检测"是否已存在"会让老用户永远停在旧块上。
func writeBashrcBlock() {
	rc := filepath.Join(os.Getenv("HOME"), ".bashrc")
	b, err := os.ReadFile(rc)
	if err != nil {
		return
	}
	const begin = "# >>> arena-config：快捷变量（由 arena import-client 写入；重跑 import-client 会整块替换）"
	const end = "# <<< arena-config：快捷变量"
	block := begin + `
export PATH="$HOME/bin:$PATH"          # ~/bin 跨快照保留；/usr/local/bin 会丢
export KEY="$HOME/.ssh/id_ed25519"

# 别名/中转机/默认同步路径由 arena import 写进 env.sh，这里 source 进来；文件不存在就跳过
[ -r "$HOME/.arena-secrets/env.sh" ] && . "$HOME/.arena-secrets/env.sh"
export VL="ssh ${ARENA_TARGET_ALIAS:-target}"
` + end + "\n"

	cur := stripLegacyBlock(string(b))
	if i := strings.Index(cur, begin); i >= 0 {
		rest := cur[i:]
		if j := strings.Index(rest, end); j >= 0 {
			cur = cur[:i] + rest[j+len(end):]
		} else {
			cur = cur[:i] // 老块没有结束标记：它一定是文件末尾那一段
		}
	}
	cur = strings.TrimRight(cur, "\n")
	if cur != "" {
		cur += "\n"
	}
	if !strings.HasSuffix(cur, "\n") && cur != "" {
		cur += "\n"
	}
	f, err := os.OpenFile(rc, os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(cur + block)
}

// legacyBlockMarker 是 v0 时代写的块头（无结束标记、含 grep -oP）。
const legacyBlockMarker = "# arena-config：快捷变量（由 arena import 写入）"

// stripLegacyBlock 删掉老版本追加的整段快捷变量块（从旧标记到文件末尾，
// 因为它当时总是追加在最后）；新块有自己的起止标记，不在此处理。
func stripLegacyBlock(rc string) string {
	i := strings.Index(rc, legacyBlockMarker)
	if i < 0 {
		return rc
	}
	// 新块标记里也包含这段前缀，若命中位置属于新块则不动。
	if j := strings.Index(rc, "# >>> arena-config：快捷变量"); j >= 0 && i > j {
		return rc
	}
	return rc[:i]
}

// selfInstall 把当前可执行文件装到 ~/bin/arena；已有不同版本先备份。
//
// 先问 os.Executable() 拿路径，但它在某些平台上会返回 /proc/self/exe 之类的符号路径，
// 或者当前二进制已被删除/移动；读不到时退回读自身可执行文件（原地覆盖有风险），
// 所以**读失败要如实报告**，不能让 import 在"装不上 arena"的情况下还打 ✅。
func selfInstall() error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位当前可执行文件：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	dst := filepath.Join(os.Getenv("HOME"), "bin", "arena")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	cur, err := os.ReadFile(self)
	if err != nil {
		return fmt.Errorf("读不到当前 arena 二进制（%s）：%w；用 install-arena.sh 重新安装", self, err)
	}
	if len(cur) == 0 {
		return fmt.Errorf("当前 arena 二进制为空（%s）—— 不覆盖已有的 %s", self, dst)
	}
	if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, cur) {
		if err := os.Chmod(dst, 0o755); err != nil {
			return fmt.Errorf("修正执行位失败（%s）：%w", dst, err)
		}
		return nil // 内容已一致，只确保可执行
	}
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, fmt.Sprintf("%s.bak.%d", dst, time.Now().Unix()))
	}
	if err := os.WriteFile(dst, cur, 0o755); err != nil {
		return fmt.Errorf("写入 %s 失败：%w", dst, err)
	}
	// 写完立刻确认：文件在、且可执行位正确（0644 的二进制用户跑不起来）
	st, err := os.Stat(dst)
	if err != nil {
		return fmt.Errorf("安装后 %s 读不到：%w", dst, err)
	}
	if st.Size() != int64(len(cur)) {
		return fmt.Errorf("安装后大小不符：期望 %d，实际 %d", len(cur), st.Size())
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		return fmt.Errorf("设置执行位失败（%s）：%w", dst, err)
	}
	return nil
}

// copyFile 便捷复制（保留内容不保留元数据）。
func copyFile(dst, src string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}
