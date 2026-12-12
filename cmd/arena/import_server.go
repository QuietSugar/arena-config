// import-server —— 把 server.json 变成 server 端可用的环境。
//
// server 端是"跑隧道的那台机器"：它把目标机 sshd 推到中转机，并负责隧道/诊断。
// 它只知道自己需要的：中转机登录、要转发的本地目标、监听端口（权威值）、可选只读诊断账号。
// **它不接收任何 client 侧凭据**（client 的私钥、同步路径等）。
//
// 用法：
//
//	arena import-server                        # 读 ~/.arena-secrets/server.json
//	arena import-server --from-json FILE
//	arena import-server --check                # 导入后自检（跑一次隧道连通性）
//	arena import-server --print-schema
//
// 退出码：0 成功 / 1 失败（JSON/校验/渲染错误）/ 2 用法错误。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

func runImportServer(args []string) int {
	var fromJSON string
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
			fmt.Println(serverSchemaDoc)
			return 0
		case "-h", "--help":
			fmt.Println("用法：arena import-server [--from-json FILE | --from-stdin] [--check]")
			fmt.Println("退出码：0 成功 / 1 失败 / 2 用法错误。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "import-server：未知参数 %s\n", args[i])
			return 2
		}
	}

	data, err := readRoleSecrets("server.json", fromJSON, fromStdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	s, err := roleconfig.ParseServer(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	ok := func(m string) { mark(cOK, "OK", m) }

	// 1) 密钥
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

	// 2) ssh config（只含中转机与可选的只读诊断账号）
	mustMkdirAll(filepath.Join(os.Getenv("HOME"), ".arena-secrets"), 0o700)
	write600(filepath.Join(sshDir, "server-config"),
		serverSSHConfig(s, sshDir))
	ok("渲染 ~/.ssh/server-config（中转机 + 可选诊断账号）")

	// 3) known_hosts：只钉扎中转机（目标机是 client 的事）
	if entries := roleconfig.BuildServerEntries(s); len(entries) == 0 {
		mark(cWarn, "WARN", "server.json 未提供 host_keys → 跳过 known_hosts（StrictHostKeyChecking yes 会拒绝连接）")
	} else {
		write600(filepath.Join(sshDir, "known_hosts.server"), roleconfig.Render(entries))
		ok(fmt.Sprintf("生成 known_hosts.server（%d 台主机，主机名已哈希）", len(entries)))
	}

	// 4) 派生配置：写进 ~/.arena-secrets/server.env（隧道脚本读它）
	secDir := filepath.Join(os.Getenv("HOME"), ".arena-secrets")
	write600(filepath.Join(secDir, "server.json"), string(data))
	write600(filepath.Join(secDir, "server.env"), serverEnv(s))
	write600(filepath.Join(secDir, "secret-patterns"),
		"# 由 arena import-server 生成 —— 每行一个 ERE\n"+
			strings.Join(serverPatterns(s), "\n")+"\n")
	ok("写入 ~/.arena-secrets/（server.json / server.env / secret-patterns）")

	fmt.Println()
	fmt.Printf("✅ server 导入完成。隧道：127.0.0.1:%d → %s（经 %s@%s）\n",
		s.Forward.RemotePort, s.Forward.LocalTarget, s.Transit.User, s.Transit.Host)
	fmt.Println("   下一步：arena server tunnel start（或 systemd 拉 arena server tunnel run）")
	fmt.Printf("   ⚠️ client.json 的 target.port 必须等于 %d（由 server 决定）\n", s.Forward.RemotePort)
	if s.Diag == nil {
		fmt.Println("   ℹ️ 未配置 diag：arena server doctor 将只能看 ssh 自身报错")
	}
	if doCheck {
		fmt.Println()
		fmt.Println("== server 自检 ==")
		return runServer([]string{"doctor"})
	}
	return 0
}

// serverSSHConfig 生成 server 端专用 ssh config（独立文件，不污染 client 的 ~/.ssh/config）。
func serverSSHConfig(s *roleconfig.ServerSecrets, sshDir string) string {
	var b strings.Builder
	b.WriteString("# 由 arena import-server 从 server.json 渲染 —— 不要直接改。\n")
	b.WriteString("# 与 client 的 ~/.ssh/config 相互独立：server 只知道中转机。\n\n")
	b.WriteString("Host " + roleconfig.TransitAlias + "\n")
	b.WriteString("    HostName " + s.Transit.Host + "\n")
	b.WriteString("    Port " + itoa(s.Transit.Port) + "\n")
	b.WriteString("    User " + s.Transit.User + "\n")
	b.WriteString("    IdentityFile " + filepath.Join(sshDir, s.Transit.Key) + "\n")
	b.WriteString("    IdentitiesOnly yes\n    BatchMode yes\n    ConnectTimeout 15\n")
	// 不写 SessionType none：需要 OpenSSH >= 9.5，8.x 中转机会卡在会话建立（永不返回）。
	b.WriteString("    StrictHostKeyChecking yes\n    ServerAliveInterval 30\n")
	if d := s.Diag; d != nil {
		b.WriteString("\n# 只读诊断账号（A 模型）：仅用于 arena server doctor 的白名单命令\n")
		b.WriteString("Host " + roleconfig.DiagAlias + "\n")
		b.WriteString("    HostName " + s.Transit.Host + "\n")
		b.WriteString("    Port " + itoa(s.Transit.Port) + "\n")
		b.WriteString("    User " + d.User + "\n")
		b.WriteString("    IdentityFile " + filepath.Join(sshDir, d.Key) + "\n")
		b.WriteString("    IdentitiesOnly yes\n    BatchMode yes\n    ConnectTimeout 15\n")
		b.WriteString("    StrictHostKeyChecking yes\n")
	}
	return b.String()
}

func serverEnv(s *roleconfig.ServerSecrets) string {
	lines := []string{
		"# 由 arena import-server 生成 —— 供 tunnel-reverse.sh 读取",
		"export ARENA_SERVER_MODE=1",
		"export ARENA_SERVER_TRANSIT_HOST=" + bashQuote(s.Transit.Host),
		"export ARENA_SERVER_TRANSIT_PORT=" + bashQuote(itoa(s.Transit.Port)),
		"export ARENA_SERVER_TRANSIT_USER=" + bashQuote(s.Transit.User),
		"export ARENA_SERVER_TRANSIT_KEY=" + bashQuote(s.Transit.Key),
		"export ARENA_SERVER_REMOTE_PORT=" + bashQuote(itoa(s.Forward.RemotePort)),
		"export ARENA_SERVER_LOCAL_TARGET=" + bashQuote(s.Forward.LocalTarget),
	}
	if d := s.Diag; d != nil {
		lines = append(lines, "export ARENA_SERVER_DIAG_USER="+bashQuote(d.User))
	}
	return strings.Join(lines, "\n") + "\n"
}

func serverPatterns(s *roleconfig.ServerSecrets) []string {
	out := []string{}
	if s.Transit.Host != "" {
		out = append(out, regexp.QuoteMeta(s.Transit.Host))
	}
	return out
}

// bashQuote 单引号包裹；值里含单引号时退化为双引号加转义。
func bashQuote(v string) string {
	if !strings.Contains(v, "'") {
		return "'" + v + "'"
	}
	return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`
}
