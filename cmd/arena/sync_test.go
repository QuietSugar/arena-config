package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShQuoteLiteral(t *testing.T) {
	cases := []string{
		"plain",
		"with space",
		"a$HOME",
		"`whoami`",
		"back\\slash",
		`double"quote`,
		"single'quote",
		"both'\"quotes",
		"", // 空串也必须保留为一个参数
	}
	for _, in := range cases {
		got := shQuote(in)
		if !strings.HasPrefix(got, "'") || !strings.HasSuffix(got, "'") {
			t.Errorf("shQuote(%q) 未用单引号包围：%s", in, got)
		}
		// 双引号包裹会带来 $ ` \ 展开，绝不允许退化成那种形式。
		if strings.HasPrefix(got, `"`) {
			t.Errorf("shQuote(%q) 退化成了双引号：%s", in, got)
		}
	}
}

// 真的让 bash 解析一次：参数必须原样回来（不展开、不丢空格、不拆参数）。
func TestShQuoteRoundTripThroughBash(t *testing.T) {
	args := []string{"a b", "$HOME", "`id`", `\n`, "x'y", "plain", "", "--flag=$X"}
	var quoted []string
	for _, a := range args {
		quoted = append(quoted, shQuote(a))
	}
	// 远端脚本：把收到的每个参数打印成 <arg>（等价于传上去的那份脚本）。
	dir := t.TempDir()
	script := filepath.Join(dir, "echo-args.sh")
	if err := os.WriteFile(script, []byte("for a in \"$@\"; do printf '<%s>\\n' \"$a\"; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", shQuote(script)+" "+strings.Join(quoted, " "))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash 解析失败：%v", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != len(args) {
		t.Fatalf("参数个数 %d，期望 %d：%q", len(lines), len(args), out)
	}
	for i, want := range args {
		if lines[i] != "<"+want+">" {
			t.Errorf("第 %d 个参数 = %q，期望 %q（整体输出 %q）", i, lines[i], "<"+want+">", out)
		}
	}
}

func TestRemoteRunCmdCleansUp(t *testing.T) {
	cmd := remoteRunCmd("/tmp/.arena_sync_run_1_s.sh", []string{"--days", "20"})
	for _, want := range []string{"bash '/tmp/.arena_sync_run_1_s.sh'", "rc=$?", "rm -f '/tmp/.arena_sync_run_1_s.sh'", "exit $rc"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("远端命令缺少 %q：%s", want, cmd)
		}
	}
}
