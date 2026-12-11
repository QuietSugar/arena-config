// env —— 安全地展示当前环境概况（不输出任何机密字节）。
//
// 给 AI agent 用：把"知道"和"持有"分开。agent 需要知道连哪、用哪个别名、
// 同步默认落到哪，但不应接收私钥、主机公钥原文、PAT 等机密。
// 本命令只读 ~/.arena-secrets/（由 arena import 生成），固定输出以下字段：
//   - ssh 别名（target / transit / github）与"某主机在配置里是否就绪"的布尔值
//   - 同步默认远端根、私钥文件名（不含内容）、host_keys 的数量与别名
//   - 明确标注"是否配置了 GitHub"（决定能否自动重建 origin）
//
// 用法：arena env [--json]
// 退出码：0 = 环境已导入；1 = 未导入（先运行 arena import）；2 = 用法错误。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

type envResult struct {
	Imported         bool     `json:"imported"`
	HasConfig        bool     `json:"has_ssh_config"`
	TargetAlias      string   `json:"target_alias"`
	TransitAlias     string   `json:"transit_alias"`
	HasGithub        bool     `json:"has_github"`
	GithubAlias      string   `json:"github_alias,omitempty"`
	DefaultRemote    string   `json:"default_remote_root"`
	KeyFiles         []string `json:"key_files,omitempty"`         // 仅文件名
	KnownHostsActors []string `json:"known_hosts_roles,omitempty"` // 仅角色别名
	SecretPatterns   int      `json:"secret_patterns_count"`
}

func runEnv(args []string) int {
	jsonOut := false
	for _, a := range args {
		switch a {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Println("用法：arena env [--json]")
			fmt.Println("显示当前环境概况（别名/默认同步路径/密钥文件名），不输出任何机密内容。")
			fmt.Println("退出码：0 已导入 / 1 未导入 / 2 用法错误。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "env：未知参数 %s\n", a)
			return 2
		}
	}

	home := os.Getenv("HOME")
	sshDir := filepath.Join(home, ".ssh")
	secDir := filepath.Join(home, ".arena-secrets")

	res := envResult{
		TargetAlias:  roleconfig.TargetAlias,
		TransitAlias: roleconfig.TransitAlias,
	}
	env := parseExportsFile()
	if v := env["ARENA_DEFAULT_REMOTE_ROOT"]; v != "" {
		res.DefaultRemote = v
	} else {
		res.DefaultRemote = roleconfig.DefaultRemoteRoot
	}
	if b, err := os.ReadFile(filepath.Join(sshDir, "config")); err == nil {
		res.HasConfig = true
		res.HasGithub = envHasGithub(string(b))
		if res.HasGithub {
			res.GithubAlias = roleconfig.GithubAlias
		}
	}
	if st, err := os.Stat(filepath.Join(secDir, "client.json")); err == nil && !st.IsDir() {
		res.Imported = true
	}
	if entries, err := os.ReadDir(sshDir); err == nil {
		for _, e := range entries {
			n := e.Name()
			if strings.HasSuffix(n, ".pub") || e.IsDir() {
				continue
			}
			if strings.HasPrefix(n, "id_") || strings.HasSuffix(n, "_deploy") || n == "github_deploy" {
				res.KeyFiles = append(res.KeyFiles, n)
			}
		}
		sort.Strings(res.KeyFiles)
	}
	if st, err := os.Stat(filepath.Join(sshDir, "known_hosts")); err == nil && !st.IsDir() {
		res.KnownHostsActors = knownHostsActors(res.HasGithub)
	}
	if b, err := os.ReadFile(filepath.Join(secDir, "secret-patterns")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				res.SecretPatterns++
			}
		}
	}

	if jsonOut {
		emitJSON(res)
	} else {
		fmt.Println("== 环境概况（不含任何机密内容）==")
		mark(syncStatusColor(res.Imported), statusTag(res.Imported), importedMsg(res.Imported))
		fmt.Println("  目标机别名：" + res.TargetAlias)
		fmt.Println("  中转机别名：" + res.TransitAlias)
		if res.HasGithub {
			fmt.Println("  GitHub 别名：" + res.GithubAlias + "（origin 可自动重建）")
		} else {
			fmt.Println("  GitHub：未配置（需要 git push 时给 client.json 补上 github 块）")
		}
		fmt.Println("  默认远端同步路径：" + res.DefaultRemote)
		if len(res.KeyFiles) > 0 {
			fmt.Println("  密钥文件名：" + strings.Join(res.KeyFiles, ", "))
		}
		if len(res.KnownHostsActors) > 0 {
			fmt.Println("  known_hosts 已覆盖：" + strings.Join(res.KnownHostsActors, ", "))
		} else {
			fmt.Println("  known_hosts：缺失（StrictHostKeyChecking yes 会拒绝连接）")
		}
		fmt.Println("  本环境专属机密模式串：" + itoa(res.SecretPatterns) + " 条")
		fmt.Println()
		fmt.Println("  提示：私钥、主机公钥原文、PAT 均不在此输出；需要时由供方单独交付。")
	}
	if !res.Imported {
		return 1
	}
	return 0
}

// envHasGithub 判断 ssh config 里是否真的存在 "Host github" 行（避免前缀误判）。
func envHasGithub(cfg string) bool {
	for _, line := range strings.Split(cfg, "\n") {
		if strings.TrimSpace(line) == "Host "+roleconfig.GithubAlias {
			return true
		}
	}
	return false
}

// knownHostsActors 把 known_hosts 的存在情况翻译成角色名（不输出主机名/指纹）。
func knownHostsActors(hasGithub bool) []string {
	out := []string{roleconfig.TargetAlias, roleconfig.TransitAlias}
	if hasGithub {
		out = append(out, roleconfig.GithubAlias)
	}
	return out
}

func importedMsg(ok bool) string {
	if ok {
		return "已导入（~/.arena-secrets/client.json 存在）"
	}
	return "未导入：先运行 arena import-client（client.json 由供方单独交付）"
}

func statusTag(ok bool) string {
	if ok {
		return "OK"
	}
	return "WARN"
}

func syncStatusColor(ok bool) string {
	if ok {
		return cOK
	}
	return cWarn
}
