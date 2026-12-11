package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// chdirHome 让 runEnv 读到指定的 HOME（env 命令按 $HOME 找 .ssh / .arena-secrets）。
func chdirHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestEnvNotImported(t *testing.T) {
	chdirHome(t)
	if rc := runEnv([]string{"--json"}); rc != 1 {
		t.Errorf("未导入时应返回 1，实际 %d", rc)
	}
}

func TestEnvDetectGithub(t *testing.T) {
	cfg := "Host target\n    HostName 127.0.0.1\n\nHost transit\n    HostName 203.0.113.10\n"
	if envHasGithub(cfg) {
		t.Error("没有 github 块时不应判定为已配置")
	}
	cfg += "\nHost github\n    HostName ssh.github.com\n"
	if !envHasGithub(cfg) {
		t.Error("存在 Host github 块时应判定为已配置")
	}
	if envHasGithub("Host github2\n") {
		t.Error("前缀相同的别名不应误判")
	}
}

func TestEnvImportedWithGithub(t *testing.T) {
	home := chdirHome(t)
	sshDir := filepath.Join(home, ".ssh")
	secDir := filepath.Join(home, ".arena-secrets")
	for _, d := range []string{sshDir, secDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := "Host target\n    HostName 127.0.0.1\n\nHost transit\n    HostName 203.0.113.10\n\nHost github\n    HostName ssh.github.com\n"
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secDir, "client.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "known_hosts"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc := runEnv(nil); rc != 0 {
		t.Errorf("已导入应返回 0，实际 %d", rc)
	}
	if !envHasGithub(cfg) {
		t.Error("应识别出 github")
	}
	_ = roleconfig.GithubAlias
}
