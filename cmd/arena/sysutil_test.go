package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readRC(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// bashrc 追加块必须：① 幂等；② 真的 source env.sh（否则 env.sh 永远不生效）；
// ③ 不再出现只 GNU grep 才支持的 -P；④ 不动用户原有内容。
func TestWriteBashrcBlockIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("alias ll='ls -l'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeBashrcBlock()
	first := readRC(t, home)
	writeBashrcBlock()
	writeBashrcBlock()
	third := readRC(t, home)

	if first != third {
		t.Errorf("重复运行改动了 .bashrc：\n--- 第一次 ---\n%s\n--- 第三次 ---\n%s", first, third)
	}
	if n := strings.Count(third, ">>> arena-config：快捷变量"); n != 1 {
		t.Errorf("块开始标记出现 %d 次，期望 1 次", n)
	}
	if n := strings.Count(third, "<<< arena-config：快捷变量"); n != 1 {
		t.Errorf("块结束标记出现 %d 次，期望 1 次", n)
	}
	if !strings.Contains(third, `[ -r "$HOME/.arena-secrets/env.sh" ] && . "$HOME/.arena-secrets/env.sh"`) {
		t.Error("缺少自动 source env.sh 的行")
	}
	if strings.Contains(third, "grep -oP") {
		t.Error("仍在用 BSD grep 不支持的 -oP")
	}
	if !strings.Contains(third, "alias ll='ls -l'") {
		t.Error("原有内容被破坏")
	}
}

// 老版本写的块（旧的守卫串、无结束标记、含 grep -oP）必须被整块替换，而不是叠加。
func TestWriteBashrcBlockMigratesLegacyBlock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := "alias ll='ls'\n\n# arena-config：快捷变量（由 arena import 写入）\n" +
		"export PATH=\"$HOME/bin:$PATH\"\nexport KEY=~/.ssh/id_ed25519\n" +
		"export VL=\"ssh $(grep -oP \"ARENA_TARGET_ALIAS=.\\K[^\\x27]+\" ~/.arena-secrets/env.sh 2>/dev/null || echo target)\"\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	writeBashrcBlock()
	got := readRC(t, home)
	if strings.Contains(got, "grep -oP") {
		t.Errorf("旧 VL 行没被替换：\n%s", got)
	}
	if strings.Contains(got, "# arena-config：快捷变量（由 arena import 写入）") {
		t.Errorf("旧块没被删掉：\n%s", got)
	}
	if n := strings.Count(got, ">>> arena-config：快捷变量"); n != 1 {
		t.Errorf("新块开始标记出现 %d 次：\n%s", n, got)
	}
	if !strings.Contains(got, "alias ll='ls'") {
		t.Error("旧块之外的内容被破坏")
	}
	if !strings.Contains(got, ">>> arena-config") {
		t.Error("新块未写入")
	}
}
