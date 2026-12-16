// import-client —— 把 client.json 变成沙箱里可用的环境（详见下方 runImportClient）。
//
// 用法：
//
//	arena import-client                        # 读 ~/.arena-secrets/client.json
//	arena import-client --from-json FILE
//	cat client.json | arena import-client --from-stdin
//	arena import-client --check                # 导入后顺带连通性检查
//	arena import-client --force                # 允许覆盖 ~/.ssh 里已有的同名不同内容文件（先备份）
//	arena import-client --strict-version       # arena_version 要求与程序版本完全一致（默认只比基础版本）
//	arena import-client --print-schema
//
// 写 ~/.ssh 的规则（issue #24，详见 sshown.go）：只维护 arena 自己的那一份 ——
// 密钥遇到「同名不同内容」整个导入拒绝；ssh config 只写受管区块；known_hosts 只增改自己的条目。
//
// 退出码：0 成功 / 1 失败（JSON/校验/渲染错误/写盘冲突）/ 2 用法错误。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

func runImportClient(args []string) int {
	var fromJSON, repoRoot string
	var fromStdin, doCheck, force, strictVersion bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--from-json":
			i++
			if i >= len(args) {
				fmt.Fprintln(os.Stderr, "--from-json 需要文件路径参数")
				return 2
			}
			fromJSON = args[i]
		case "--from-stdin":
			fromStdin = true
		case "--check":
			doCheck = true
		case "--force", "--overwrite": // #24 里两个名字都出现过，等价
			force = true
		case "--strict-version":
			strictVersion = true
		case "--repo-root":
			i++
			if i >= len(args) {
				fmt.Fprintln(os.Stderr, "--repo-root 需要目录参数")
				return 2
			}
			repoRoot = args[i]
		case "--print-schema":
			fmt.Println(clientSchemaDoc)
			return 0
		case "-h", "--help":
			fmt.Println("用法：arena import-client [--from-json FILE | --from-stdin] [--check] [--repo-root DIR] [--force] [--strict-version]")
			fmt.Println("  --force  ~/.ssh 里已有同名但内容不同的文件时允许覆盖（旧文件先备份；别名 --overwrite）；默认整体拒绝、不写任何文件。")
			fmt.Println("  --strict-version  要求 JSON 的 arena_version 与程序版本完全一致（默认只比基础版本：0.2.1-dev 与 0.2.1 互通）。")
			fmt.Println("退出码：0 成功 / 1 失败 / 2 用法错误。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "import-client：未知参数 %s\n", args[i])
			return 2
		}
	}

	data, err := readRoleSecrets("client.json", fromJSON, fromStdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	// 第一道门：JSON 的 arena_version 与程序版本按基础版本比较（--strict-version 则要求完全一致）；
	// 版本不符的 JSON，结构上的报错没有意义，所以在解析之前就拒绝。
	note, err := roleconfig.CheckVersion(data, version, strictVersion)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	if note != "" {
		mark(cWarn, "提示", note)
	}
	c, err := roleconfig.ParseClient(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	ok := func(m string) { mark(cOK, "OK", m) }

	// 1) 密钥：全部解码 + 配对校验通过后，才进入写盘规划
	keys, err := c.DecodeKeys()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	sshDir := filepath.Join(os.Getenv("HOME"), ".ssh")

	// 2) ssh config 区块内容（GitHub 段可选）
	cfg, err := renderIf(sshConfigTmpl, "GITHUB", c.HasGithub(), clientConfigSubs(c, sshDir))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 渲染 ssh config：%v\n", err)
		return 1
	}

	// 3) 先规划、再落盘（issue #24）：密钥不覆盖、config 只写受管区块、known_hosts 只增改自己的条目。
	//    计划整份打印；任何一项冲突则一个字都不写。
	items := planKeyFiles(sshDir, keys, force)
	items = append(items, planSSHConfig(sshConfigSpec{
		Path: filepath.Join(sshDir, "config"), What: "ssh 配置", Role: "import-client", Body: cfg,
		Aliases:       clientAliases(c),
		LegacyAliases: []string{roleconfig.TargetAlias, roleconfig.TransitAlias, roleconfig.GithubAlias},
		Expects:       clientExpects(c), Force: force,
	}))
	entries := roleconfig.BuildClientEntries(c)
	if len(entries) == 0 {
		mark(cWarn, "WARN", "client.json 未提供 host_keys → 跳过 known_hosts（StrictHostKeyChecking yes 将拒绝连接）")
	} else {
		items = append(items, planKnownHosts(filepath.Join(sshDir, "known_hosts"), "known_hosts", entries, force))
	}
	if err := reviewPlan(items); err != nil {
		return 1 // 冲突：原因与处理办法已打印；此前没有任何写入（连目录权限都没动）
	}
	mustMkdirAll(sshDir, 0o700)
	if err := commitPlan(items); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	ok(fmt.Sprintf("~/.ssh 写盘完成（密钥 %d 个；ssh 配置只写 arena 受管区块；known_hosts 只增改自己的条目）", len(keys)))

	// 4) 派生配置（只放 client 需要的东西；不含任何隧道内部细节）
	secDir := filepath.Join(os.Getenv("HOME"), ".arena-secrets")
	mustMkdirAll(secDir, 0o700)
	write600(filepath.Join(secDir, "client.json"), string(data))
	// 旧版本的 secrets.json 是"一份通吃"的格式，已停用；留着会误导，一并清掉。
	_ = os.Remove(filepath.Join(secDir, "secrets.json"))
	write600(filepath.Join(secDir, "env.sh"), clientEnvSh(c, repoRoot))
	patterns := c.DerivedSecretPatterns()
	write600(filepath.Join(secDir, "secret-patterns"),
		"# 由 arena import-client 生成 —— 每行一个 ERE，供 hooks/pre-commit 与 arena scan 读取\n"+
			strings.Join(patterns, "\n")+"\n")
	ok("写入 ~/.arena-secrets/（client.json / env.sh / secret-patterns）")

	// 5) 仓库相关：AGENTS.local.md + 钩子
	if root := resolveRepoRoot(repoRoot); root == "" {
		mark(cWarn, "WARN", "未指定 --repo-root 且当前目录不像本仓库 → 跳过 AGENTS.local.md 渲染与钩子启用")
	} else {
		ag, err := render(agentsLocalTmpl, clientAgentsSubs(c))
		if err != nil {
			fmt.Fprintf(os.Stderr, "[FAIL] 渲染 AGENTS.local.md：%v\n", err)
			return 1
		}
		write600(filepath.Join(root, "AGENTS.local.md"), ag)
		ok("渲染 AGENTS.local.md（含真实主机信息，已被 gitignore）")
		hook := filepath.Join(root, "hooks", "pre-commit")
		if _, err := os.Stat(hook); err == nil {
			_ = os.Chmod(hook, 0o755)
			if _, err := runGit(root, "config", "core.hooksPath", "hooks"); err != nil {
				mark(cWarn, "WARN", "设置 core.hooksPath 失败（在仓库外？）")
			} else {
				ok("pre-commit 钩子已启用（core.hooksPath=hooks）")
			}
		}
	}

	// 6) ~/.ssh 收尾
	cmDir := filepath.Join(sshDir, "cm")
	mustMkdirAll(cmDir, 0o700)
	cleanStaleSockets(cmDir)

	// 7) .bashrc 快捷变量 + 8) 自安装
	writeBashrcBlock(c.Target.Key)
	if err := selfInstall(); err != nil {
		mark(cWarn, "WARN", fmt.Sprintf("自安装到 ~/bin 失败：%v", err))
	} else {
		ok("已安装 arena → ~/bin/")
	}

	fmt.Println()
	fmt.Println("✅ client 导入完成。目标机：ssh " + roleconfig.TargetAlias)
	if !c.HasGithub() {
		fmt.Println("   ℹ️ 未提供 github：跳过 deploy key 与 origin 重建。需要 git push 时补上 github 块再导入。")
	}
	fmt.Println("   默认远端同步路径：" + c.Tooling.DefaultRemoteRoot + "（arena sync 省略路径时使用）")
	fmt.Printf("   目标入口：%s:%d（由 server 端决定；真实目标机在 server 侧，client 不需要知道）\n",
		c.Target.Hostname, c.Target.Port)
	if doCheck {
		fmt.Println()
		fmt.Println("== 连通性检查 ==")
		return runCheck(nil)
	}
	return 0
}

// readRoleSecrets 按优先级取 JSON：--from-json > --from-stdin > 默认文件。
func readRoleSecrets(defaultName, fromJSON string, fromStdin bool) ([]byte, error) {
	switch {
	case fromJSON != "":
		b, err := os.ReadFile(fromJSON)
		if err != nil {
			return nil, fmt.Errorf("找不到 %s：%s", defaultName, fromJSON)
		}
		return b, nil
	case fromStdin:
		b, err := io.ReadAll(os.Stdin)
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("标准输入为空或读取失败")
		}
		return b, nil
	default:
		p := filepath.Join(os.Getenv("HOME"), ".arena-secrets", defaultName)
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf(`找不到 %s：%s

三选一：
  1) 保存为 %s（权限 600）
  2) arena import-client --from-json /path/to/%s
  3) cat %s | arena import-client --from-stdin

格式说明：arena import-client --print-schema`, defaultName, p, p, defaultName, defaultName)
		}
		return b, nil
	}
}

func clientConfigSubs(c *roleconfig.ClientSecrets, sshDir string) []kv {
	subs := []kv{
		{"SSH_DIR", sshDir},
		{"TARGET_ALIAS", roleconfig.TargetAlias},
		{"TARGET_HOSTNAME", c.Target.Hostname},
		{"TARGET_PORT", itoa(c.Target.Port)},
		{"TARGET_USER", c.Target.User},
		{"TARGET_HOST_KEY_ALIAS", c.TargetHostName()},
		{"TARGET_KEY", c.Target.Key},
		{"TRANSIT_ALIAS", roleconfig.TransitAlias},
		{"TRANSIT_HOST", c.Transit.Host},
		{"TRANSIT_PORT", itoa(c.Transit.Port)},
		{"TRANSIT_USER", c.Transit.User},
		{"TRANSIT_KEY", c.Transit.Key},
	}
	if g := c.Github; g != nil {
		subs = append(subs,
			kv{"GITHUB_ALIAS", roleconfig.GithubAlias},
			kv{"GITHUB_SSH_HOST", g.SSHHost},
			kv{"GITHUB_PORT", itoa(g.Port)},
			kv{"GITHUB_USER", g.User},
			kv{"GITHUB_KEY", g.Key},
		)
	}
	return subs
}

// clientAliases 是本次导入要在 ~/.ssh/config 里定义的别名（用来发现撞名）。
func clientAliases(c *roleconfig.ClientSecrets) []string {
	a := []string{roleconfig.TargetAlias, roleconfig.TransitAlias}
	if c.HasGithub() {
		a = append(a, roleconfig.GithubAlias)
	}
	return a
}

// clientExpects 是合并后 ssh -G 必须给出的有效值；不一致说明前面的全局选项压住了 arena 区块。
func clientExpects(c *roleconfig.ClientSecrets) []aliasExpect {
	return []aliasExpect{
		{Alias: roleconfig.TargetAlias, Want: map[string]string{
			"hostname": c.Target.Hostname, "port": itoa(c.Target.Port), "user": c.Target.User,
			"proxyjump": roleconfig.TransitAlias, "stricthostkeychecking": "true",
		}},
		{Alias: roleconfig.TransitAlias, Want: map[string]string{
			"hostname": c.Transit.Host, "port": itoa(c.Transit.Port), "user": c.Transit.User,
			"stricthostkeychecking": "true",
		}},
	}
}

func clientAgentsSubs(c *roleconfig.ClientSecrets) []kv {
	base := filepath.Base(strings.TrimRight(c.Tooling.DefaultRemoteRoot, "/"))
	if base == "." || base == "/" || base == "" {
		base = "sync"
	}
	return append(clientConfigSubs(c, filepath.Join(os.Getenv("HOME"), ".ssh")),
		kv{"DEFAULT_REMOTE_ROOT", c.Tooling.DefaultRemoteRoot},
		kv{"SYNC_BASENAME", base},
	)
}

func clientEnvSh(c *roleconfig.ClientSecrets, repoRoot string) string {
	lines := []string{
		"# 由 arena import-client 生成 —— 供 shell 里 source",
		"export ARENA_TARGET_ALIAS=" + bashQuote(roleconfig.TargetAlias),
		"export ARENA_TRANSIT_HOST=" + bashQuote(c.Transit.Host),
		"export ARENA_TARGET_PORT=" + bashQuote(itoa(c.Target.Port)),
		"export ARENA_CLIENT_MODE=1",
		"export DCUPSYNC_HOST=" + bashQuote(roleconfig.TargetAlias),
		"export ARENA_DEFAULT_REMOTE_ROOT=" + bashQuote(c.Tooling.DefaultRemoteRoot),
	}
	if g := c.Github; g != nil {
		lines = append(lines, "export ARENA_ORIGIN_URL="+bashQuote(g.CloneURL))
	}
	if exp := c.Tooling.ExpectedPubkey; exp != "" {
		lines = append(lines, "export ARENA_EXPECTED_PUBKEY="+bashQuote(exp))
	}
	if root := resolveRepoRoot(repoRoot); root != "" {
		lines = append(lines, "export ARENA_REPO_ROOT="+bashQuote(root))
	}
	return strings.Join(lines, "\n") + "\n"
}
