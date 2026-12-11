// import —— 把一份 secrets.json 变成可用环境（原 bash 版 scripts/arena-import.sh 已退役，功能并入本命令）。
//
// 职责与旧 bash 版一致：写密钥（带配对校验）、渲染 ssh config、生成 known_hosts
// （主机名哈希）、env.sh / secret-patterns / AGENTS.local.md、启用 pre-commit 钩子、
// 自安装到 ~/bin。模板内嵌于二进制，无需克隆仓库。
//
// 用法：
//
//	arena import                      # 读 ~/.arena-secrets/secrets.json
//	arena import --from-json FILE
//	echo '<json>' | arena import --from-stdin
//	ARENA_SECRETS='<json>' arena import
//	arena import --check              # 导入后顺带跑连通性检查
//	arena import --print-schema       # 打印 JSON 结构说明
//	arena import --repo-root DIR      # 指定仓库根（渲染 AGENTS.local.md、启用钩子）；
//	                                  # 缺省在 cwd 长得像本仓库时用 cwd，否则跳过并提示
//
// 退出码：0 = 成功；1 = 失败（JSON/校验/渲染错误）；2 = 用法错误。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuietSugar/arena-config/internal/secrets"
)

const schemaDoc = `secrets.json 结构（arena-secrets/1，单目标）

{
  "schema": "arena-secrets/1",
  "ssh_keys":  [ { "name": "id_ed25519", "kind": "private|public",
                   "mode": "600", "data_b64": "<base64>" } ],
  "hosts": {
    "target":  { "hostname", "port", "user", "key" },          // 必填
    "transit": { "host", "user", "key" },                       // 必填
    "github":  { "ssh_host", "port", "user", "key", "clone_url" } // 可选
  },
  "host_keys": [ { "alias": "target|transit|github", "key_type", "key_b64",
                   "fingerprint", "hostname"?, "port"? } ],
  "tooling": {                                                   // 整块可选
    "default_remote_root": "/tmp/arena",   // 省略即 /tmp/arena
    "secret_patterns":     [ "<ERE>", ... ], // 省略时由 transit 地址推导
    "expected_pubkey":     "<base64>",      // 可选，bootstrap 用来校验私钥
    "sync_alias":          "<已废弃，忽略>"
  }
}

规则：
  * 别名固定：target / transit / github —— host_keys[].alias 只能取这三个值，
    自定义别名（旧格式）会被**明确拒绝**（不静默丢弃），报错里带改法
  * hosts.*.key 会被校验：必须等于某个 ssh_keys[].name，否则导不进去
  * "单目标"= 同一时刻只连一个；换机器改 hosts.target / host_keys / tunnel.env 后重新导入
  * hosts.github 整块缺省 = 不配置 deploy key（导入会提示"需要时补上"）
  * host_keys[].hostname/port 仅对 alias=target 生效：同机多隧道时给另一台目标机钉扎指纹
  * 含换行 / 需要字节精确的内容（私钥、公钥、主机公钥）→ base64，放 data_b64 / key_b64
  * 标量（IP、域名、端口、用户名）→ 明文；fingerprint 仅用于校验，不能反推公钥
  * **严格模式**：只接受上面这些字段。旧格式字段（wstunnel、sync_alias、自定义 alias）
    会被明确拒绝并给出改法；注释性字段请统一放进顶层 "annotations": { ... }
  * 逃生门：导出 ARENA_IMPORT_STRICT=0 可放宽为"忽略未知字段"（不推荐）

⚠️ base64 不是加密，只保证字节精确。整个 JSON 是明文，泄漏即全部泄漏。`

func runImport(args []string) int {
	var fromJSON, repoRoot string
	var fromStdin, doCheck bool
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
		case "--print-schema":
			fmt.Println(schemaDoc)
			return 0
		case "--repo-root":
			i++
			if i >= len(args) {
				fmt.Fprintln(os.Stderr, "--repo-root 需要目录参数")
				return 2
			}
			repoRoot = args[i]
		case "-h", "--help":
			fmt.Println("用法：arena import [--from-json FILE | --from-stdin] [--check] [--repo-root DIR]")
			fmt.Println("退出码：0 成功 / 1 失败 / 2 用法错误。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "import：未知参数 %s\n", args[i])
			return 2
		}
	}

	data, err := readSecrets(fromJSON, fromStdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	s, err := parseSecretsStrict(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	ok := func(m string) { mark(cOK, "OK", m) }

	// 1) 密钥：先全部解码+校验，通过后才落盘
	keys, err := s.DecodeKeys()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	sshDir := filepath.Join(os.Getenv("HOME"), ".ssh")
	mustMkdirAll(sshDir, 0o700)
	for _, k := range keys {
		p := filepath.Join(sshDir, k.Name)
		if err := os.WriteFile(p, k.Data, os.FileMode(k.Mode)); err != nil {
			fmt.Fprintf(os.Stderr, "[FAIL] 写 %s 失败：%v\n", p, err)
			return 1
		}
	}
	ok(fmt.Sprintf("写入 %d 个密钥文件", len(keys)))
	provided := map[string]bool{}
	for _, sk := range s.SSHKeys {
		provided[sk.Name] = true
	}
	for _, sk := range s.SSHKeys {
		if sk.Kind == "private" && provided[sk.Name+".pub"] {
			ok(fmt.Sprintf("%s ↔ %s.pub 配对正确", sk.Name, sk.Name))
		}
	}

	// 2) ssh config
	cfg, err := renderIf(sshConfigTmpl, "GITHUB", s.HasGithub(), sshConfigSubs(s, sshDir))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 渲染 ssh config：%v\n", err)
		return 1
	}
	write600(filepath.Join(sshDir, "config"), cfg)
	ok("渲染 ~/.ssh/config")

	// 3) known_hosts（主机名哈希）
	entries, err := s.BuildEntries()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	if len(entries) == 0 {
		mark(cWarn, "WARN", "JSON 未提供 host_keys → 跳过 known_hosts（StrictHostKeyChecking yes 将拒绝连接）")
	} else {
		write600(filepath.Join(sshDir, "known_hosts"), secrets.Render(entries))
		ok(fmt.Sprintf("生成 known_hosts（%d 台主机，主机名已哈希）", len(entries)))
	}

	// 4) 派生配置
	secDir := filepath.Join(os.Getenv("HOME"), ".arena-secrets")
	mustMkdirAll(secDir, 0o700)
	write600(filepath.Join(secDir, "secrets.json"), string(data))
	write600(filepath.Join(secDir, "env.sh"), envSh(s, repoRoot))
	patterns := s.DerivedSecretPatterns()
	write600(filepath.Join(secDir, "secret-patterns"),
		"# 由 arena import 生成 —— 每行一个 ERE，供 hooks/pre-commit 与 arena scan 读取\n"+strings.Join(patterns, "\n")+"\n")
	ok("写入 ~/.arena-secrets/（secrets.json / env.sh / secret-patterns）")

	// 5) 仓库相关：AGENTS.local.md + 钩子（需 --repo-root 或 cwd 可识别）
	root := resolveRepoRoot(repoRoot)
	if root == "" {
		mark(cWarn, "WARN", "未指定 --repo-root 且当前目录不像本仓库 → 跳过 AGENTS.local.md 渲染与钩子启用")
	} else {
		ag, err := render(agentsLocalTmpl, agentsLocalSubs(s, sshDir))
		if err != nil {
			fmt.Fprintf(os.Stderr, "[FAIL] 渲染 AGENTS.local.md：%v\n", err)
			return 1
		}
		write600(filepath.Join(root, "AGENTS.local.md"), ag)
		ok("渲染 AGENTS.local.md（含真实主机信息，已被 gitignore）")
		hook := filepath.Join(root, "hooks", "pre-commit")
		if _, err := os.Stat(hook); err == nil {
			_ = os.Chmod(hook, 0o755)
			if out, err := runGit(root, "config", "core.hooksPath", "hooks"); err != nil {
				_ = out
				mark(cWarn, "WARN", "设置 core.hooksPath 失败（在仓库外？）")
			} else {
				ok("pre-commit 钩子已启用（core.hooksPath=hooks）")
			}
		}
	}

	// 6) ~/.ssh 收尾：cm 目录、陈旧 socket、权限归一
	cmDir := filepath.Join(sshDir, "cm")
	mustMkdirAll(cmDir, 0o700)
	cleanStaleSockets(cmDir)
	normalizeKeyPerms(sshDir)

	// 7) .bashrc 快捷变量（幂等）
	writeBashrcBlock()

	// 8) 自安装到 ~/bin/arena
	if err := selfInstall(); err != nil {
		mark(cWarn, "WARN", fmt.Sprintf("自安装到 ~/bin 失败：%v", err))
	} else {
		ok("已安装 arena → ~/bin/")
	}

	fmt.Println()
	fmt.Println("✅ 导入完成。目标机：ssh " + secrets.TargetAlias)
	if !s.HasGithub() {
		fmt.Println("   ℹ️ 未提供 hosts.github：跳过 GitHub deploy key 与 origin 重建。")
		fmt.Println("      需要 git push / arena bootstrap 自动重建 origin 时，请补上 hosts.github 再运行 arena import。")
	}
	fmt.Println("   默认远端同步路径：" + s.Tooling.DefaultRemoteRoot + "（arena sync 省略路径时使用；也可每次显式指定）")
	if root != "" {
		fmt.Println("   环境规则：" + filepath.Join(root, "AGENTS.local.md") + "（含真实主机信息，已被 gitignore）")
	}
	if doCheck {
		fmt.Println()
		fmt.Println("== 连通性检查 ==")
		return runCheck(nil)
	}
	return 0
}

// parseSecretsStrict 默认走严格模式（不认识的字段=报错）。
// 只有显式设置 ARENA_IMPORT_STRICT=0 才放宽 —— 那是给"JSON 里还有别的工具在用、
// 暂时不能删字段"的协作场景留的逃生门，不作为默认行为。
func parseSecretsStrict(data []byte) (*secrets.Secrets, error) {
	if v := strings.TrimSpace(os.Getenv("ARENA_IMPORT_STRICT")); v == "0" {
		mark(cWarn, "WARN", "ARENA_IMPORT_STRICT=0：忽略未知字段（默认是严格模式）")
		return secrets.ParseLenient(data)
	}
	return secrets.Parse(data)
}

// readSecrets 按优先级取 JSON：--from-json > --from-stdin > $ARENA_SECRETS > 默认文件。
func readSecrets(fromJSON string, fromStdin bool) ([]byte, error) {
	switch {
	case fromJSON != "":
		b, err := os.ReadFile(fromJSON)
		if err != nil {
			return nil, fmt.Errorf("找不到 secrets.json：%s", fromJSON)
		}
		return b, nil
	case fromStdin:
		b, err := io.ReadAll(os.Stdin)
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("标准输入为空或读取失败")
		}
		return b, nil
	case os.Getenv("ARENA_SECRETS") != "":
		return []byte(os.Getenv("ARENA_SECRETS")), nil
	default:
		p := filepath.Join(os.Getenv("HOME"), ".arena-secrets", "secrets.json")
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf(`找不到 secrets.json：%s

请把私密数据 JSON 交给本工具，三选一：
  1) 保存为 %s（权限 600）
  2) arena import --from-json /path/to/secrets.json
  3) echo '<json>' | arena import --from-stdin

格式说明：arena import --print-schema`, p, p)
		}
		return b, nil
	}
}

func sshConfigSubs(s *secrets.Secrets, sshDir string) []kv {
	t, tr := s.Hosts.Target, s.Hosts.Transit
	subs := []kv{
		{"SSH_DIR", sshDir},
		{"TARGET_ALIAS", secrets.TargetAlias},
		{"TARGET_HOSTNAME", t.Hostname},
		{"TARGET_PORT", itoa(t.Port)},
		{"TARGET_USER", t.User},
		{"TARGET_HOST_KEY_ALIAS", s.TargetKeyAlias()},
		{"TARGET_KEY", t.Key},
		{"TRANSIT_ALIAS", secrets.TransitAlias},
		{"TRANSIT_HOST", tr.Host},
		{"TRANSIT_USER", tr.User},
		{"TRANSIT_KEY", tr.Key},
	}
	if g := s.Hosts.Github; g != nil {
		subs = append(subs,
			kv{"GITHUB_ALIAS", secrets.GithubAlias},
			kv{"GITHUB_SSH_HOST", g.SSHHost},
			kv{"GITHUB_PORT", itoa(g.Port)},
			kv{"GITHUB_USER", g.User},
			kv{"GITHUB_KEY", g.Key},
		)
	}
	return subs
}

// bracketHost 生成 host_key_alias / known_hosts 里的主机名：22 端口省略端口号。
func bracketHost(host string, port int) string {
	if port == 22 {
		return host
	}
	return "[" + host + "]:" + itoa(port)
}

func agentsLocalSubs(s *secrets.Secrets, sshDir string) []kv {
	base := filepath.Base(strings.TrimRight(s.Tooling.DefaultRemoteRoot, "/"))
	if base == "." || base == "/" || base == "" {
		base = "sync"
	}
	return append(sshConfigSubs(s, sshDir),
		kv{"DEFAULT_REMOTE_ROOT", s.Tooling.DefaultRemoteRoot},
		kv{"SYNC_BASENAME", base},
	)
}

func envSh(s *secrets.Secrets, repoRoot string) string {
	lines := []string{
		"# 由 arena import 生成 —— 供 shell 里 source",
		"export ARENA_TARGET_ALIAS=" + bashQuote(secrets.TargetAlias),
		"export ARENA_TRANSIT_HOST=" + bashQuote(s.Hosts.Transit.Host),
		"export ARENA_TARGET_PORT=" + bashQuote(itoa(s.Hosts.Target.Port)),
		"export DCUPSYNC_HOST=" + bashQuote(secrets.TargetAlias),
		"export ARENA_DEFAULT_REMOTE_ROOT=" + bashQuote(s.Tooling.DefaultRemoteRoot),
	}
	if g := s.Hosts.Github; g != nil {
		lines = append(lines, "export ARENA_ORIGIN_URL="+bashQuote(g.CloneURL))
	}
	if exp := s.Tooling.ExpectedPubkey; exp != "" {
		lines = append(lines, "export ARENA_EXPECTED_PUBKEY="+bashQuote(exp))
	}
	if root := resolveRepoRoot(repoRoot); root != "" {
		lines = append(lines, "export ARENA_REPO_ROOT="+bashQuote(root))
	}
	return strings.Join(lines, "\n") + "\n"
}

// bashQuote 单引号包裹；值里含单引号时退化为双引号加转义。
func bashQuote(v string) string {
	if !strings.Contains(v, "'") {
		return "'" + v + "'"
	}
	return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`
}
