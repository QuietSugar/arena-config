package main

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// 非 macOS 上没有 brew 时，必须给出可照做的提示，而不是一个空错误。
func TestTryInstallRsyncErrorIsActionable(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS 上走 brew 分支，另一条路径在 Linux CI 覆盖")
	}
	// 在 PATH 里放一个必然失败、但"存在"的包管理器，避免真的装软件。
	dir := t.TempDir()
	writeFakePM(t, dir, "apt-get", "exit 1")
	t.Setenv("PATH", dir)
	err := tryInstallRsync()
	if err == nil {
		t.Fatal("假包管理器应当失败")
	}
	msg := err.Error()
	if strings.Contains(msg, "command not found") {
		t.Errorf("错误信息不该只是命令缺失：%s", msg)
	}
	if !strings.Contains(msg, "rsync") {
		t.Errorf("错误信息应提到 rsync：%s", msg)
	}
}

func writeFakePM(t *testing.T, dir, name, body string) {
	t.Helper()
	p := dir + "/" + name
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
