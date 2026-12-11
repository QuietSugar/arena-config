// server —— server 端（跑隧道的那台机器）的子命令组。
//
//	arena server tunnel start|stop|restart|status|run
//	arena server doctor [--json]
//
// tunnel 负责维持"目标机 sshd ←→ 中转机 127.0.0.1:<remote_port>"的反向隧道；
// doctor 在中转机上只跑**白名单只读命令**（A 模型），绝不改任何东西。
//
// 配置来自 ~/.arena-secrets/server.env（arena import-server 生成），
// 也可用环境变量临时覆盖 ARENA_SERVER_* 系列。
//
// 退出码：0 成功 / 1 失败 / 2 用法错误。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuietSugar/arena-config/internal/roleconfig"
)

// serverCfg 是 tunnel 需要的最小配置集合。
type serverCfg struct {
	TransitHost string
	TransitPort int
	TransitUser string
	TransitKey  string
	RemotePort  int
	LocalTarget string
	DiagUser    string
}

func loadServerCfg() serverCfg {
	c := serverCfg{TransitPort: 22}
	b, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".arena-secrets", "server.env"))
	if err == nil {
		m := map[string]string{}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
			k, v, ok := strings.Cut(line, "=")
			if ok && k != "" {
				m[k] = strings.Trim(strings.TrimSpace(v), `'"`)
			}
		}
		get := func(k, def string) string {
			if v := m[k]; v != "" {
				return v
			}
			return def
		}
		c.TransitHost = get("ARENA_SERVER_TRANSIT_HOST", "")
		c.TransitPort = atoiOr(get("ARENA_SERVER_TRANSIT_PORT", ""), 22)
		c.TransitUser = get("ARENA_SERVER_TRANSIT_USER", "")
		c.TransitKey = get("ARENA_SERVER_TRANSIT_KEY", "")
		c.RemotePort = atoiOr(get("ARENA_SERVER_REMOTE_PORT", ""), 0)
		c.LocalTarget = get("ARENA_SERVER_LOCAL_TARGET", "")
		c.DiagUser = get("ARENA_SERVER_DIAG_USER", "")
	}
	// 环境变量覆盖（便于临时排障）
	if v := os.Getenv("ARENA_SERVER_TRANSIT_HOST"); v != "" {
		c.TransitHost = v
	}
	if v := os.Getenv("ARENA_SERVER_REMOTE_PORT"); v != "" {
		c.RemotePort = atoiOr(v, c.RemotePort)
	}
	if v := os.Getenv("ARENA_SERVER_LOCAL_TARGET"); v != "" {
		c.LocalTarget = v
	}
	return c
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func serverPIDPath(port int) string {
	return filepath.Join(os.Getenv("HOME"), ".cache", "arena", fmt.Sprintf("tunnel-%d.pid", port))
}

func serverLogPath(port int) string {
	return filepath.Join(os.Getenv("HOME"), ".cache", "arena", "log", fmt.Sprintf("tunnel-%d.log", port))
}

// isOurTunnel 用 /proc 校验该 pid 确实是我们这条隧道（端口 + 转发参数都匹配）。
func isOurTunnel(pid int, port int) bool {
	if pid <= 0 {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		if err := syscall.Kill(pid, 0); err != nil {
			return false
		}
		out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "args=").Output()
		if err != nil {
			return false
		}
		b = out
	}
	cmd := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
	first, _, _ := strings.Cut(cmd, " ")
	if filepath.Base(first) != "ssh" {
		return false
	}
	return strings.Contains(cmd, fmt.Sprintf("-R 127.0.0.1:%d:", port))
}

func currentTunnelPID(port int) (int, bool) {
	b, err := os.ReadFile(serverPIDPath(port))
	if err != nil {
		return 0, false
	}
	if pid := atoiOr(strings.TrimSpace(string(b)), 0); isOurTunnel(pid, port) {
		return pid, true
	}
	_ = os.Remove(serverPIDPath(port))
	// PID 文件丢失/过期（例如隧道由 `arena server tunnel run` 前台常驻拉起，
	// 或 shell 版脚本管着）：按端口在进程表里找出真正的 ssh。
	return findTunnelByPort(port)
}

// findTunnelByPort 在进程表里找 "ssh ... -R 127.0.0.1:<port>:..." 的进程：
// 先扫 /proc，失败（macOS 无 /proc）再退回 pgrep。找到就补写 PID 文件。
func findTunnelByPort(port int) (int, bool) {
	needle := fmt.Sprintf("-R 127.0.0.1:%d:", port)
	consider := func(pid int, cmd string) bool {
		// 进程名可能是 "ssh" 或绝对路径 "/usr/bin/ssh"：按 basename 判断即可。
		if !strings.Contains(cmd, needle) {
			return false
		}
		first, _, _ := strings.Cut(strings.TrimSpace(cmd), " ")
		if filepath.Base(first) != "ssh" {
			return false
		}
		_ = os.WriteFile(serverPIDPath(port), []byte(strconv.Itoa(pid)), 0o644)
		return true
	}
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			pid := atoiOr(e.Name(), 0)
			if pid <= 0 {
				continue
			}
			if b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")); err == nil {
				if consider(pid, strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))) {
					return pid, true
				}
			}
		}
		return 0, false
	}
	if out, err := exec.Command("pgrep", "-f", needle).Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			pid := atoiOr(line, 0)
			if pid <= 0 || !isOurTunnel(pid, port) {
				continue
			}
			_ = os.WriteFile(serverPIDPath(port), []byte(strconv.Itoa(pid)), 0o644)
			return pid, true
		}
	}
	return 0, false
}

func serverPrecheck(c serverCfg) error {
	if c.TransitHost == "" || c.TransitUser == "" {
		return fmt.Errorf("缺中转机配置：先运行 arena import-server（或设置 ARENA_SERVER_TRANSIT_HOST）")
	}
	if c.RemotePort < 1 || c.RemotePort > 65535 {
		return fmt.Errorf("RemotePort 不合法：%d", c.RemotePort)
	}
	if c.LocalTarget == "" {
		return fmt.Errorf("LocalTarget 为空（形如 localhost:22 或 <内网IP>:22）")
	}
	return nil
}

// tunnelArgs 生成 ssh 参数（不含二进制名）。
func tunnelArgs(c serverCfg) []string {
	return []string{
		"-N",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
		"-o", "IdentityFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
		"-o", "IdentitiesOnly=yes",
		"-R", fmt.Sprintf("127.0.0.1:%d:%s", c.RemotePort, c.LocalTarget),
		c.TransitUser + "@" + c.TransitHost,
	}
}

func doTunnelStart(c serverCfg) int {
	if err := serverPrecheck(c); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	if pid, ok := currentTunnelPID(c.RemotePort); ok {
		mark(cOK, "OK", fmt.Sprintf("already running (pid %d, port %d)", pid, c.RemotePort))
		return 0
	}
	logPath := serverLogPath(c.RemotePort)
	mustMkdirAll(filepath.Dir(logPath), 0o700)
	mustMkdirAll(filepath.Dir(serverPIDPath(c.RemotePort)), 0o700)
	_ = os.Remove(logPath)

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[FAIL] 找不到 ssh")
		return 1
	}
	args := append([]string{}, tunnelArgs(c)...)
	// -E 让 ssh 自己写日志（重定向会让被杀的进程占住 fd）
	args = append([]string{"-E", logPath}, args...)
	cmd := exec.Command(sshBin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // 独立会话：不随终端/父进程退出
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 启动 ssh 失败：%v\n", err)
		return 1
	}
	pid := cmd.Process.Pid
	_ = os.WriteFile(serverPIDPath(c.RemotePort), []byte(strconv.Itoa(pid)), 0o644)
	time.Sleep(2 * time.Second)

	if p, ok := currentTunnelPID(c.RemotePort); ok {
		mark(cOK, "OK", fmt.Sprintf("tunnel started (pid %d, 127.0.0.1:%d -> %s via %s@%s)",
			p, c.RemotePort, c.LocalTarget, c.TransitUser, c.TransitHost))
		fmt.Println("   日志：" + logPath)
		return 0
	}
	_ = os.Remove(serverPIDPath(c.RemotePort))
	mark(cFail, "FAIL", "隧道没起来；日志尾部：")
	if b, err := os.ReadFile(logPath); err == nil {
		for _, l := range tailLines(string(b), 5) {
			fmt.Println("        " + l)
		}
	} else {
		fmt.Println("        （无日志）")
	}
	fmt.Println("   常见原因：remote_port 在中转机上被占 / 到中转机认证失败 / 出网 22 不通")
	return 1
}

func tailLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func doTunnelStop(c serverCfg) int {
	pid, ok := currentTunnelPID(c.RemotePort)
	if !ok {
		mark(cWarn, "WARN", fmt.Sprintf("not running (port %d)", c.RemotePort))
		_ = os.Remove(serverPIDPath(c.RemotePort))
		return 0
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 50; i++ {
		if !isOurTunnel(pid, c.RemotePort) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if isOurTunnel(pid, c.RemotePort) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		time.Sleep(200 * time.Millisecond)
	}
	if isOurTunnel(pid, c.RemotePort) {
		mark(cFail, "FAIL", fmt.Sprintf("停不掉 pid %d", pid))
		return 1
	}
	_ = os.Remove(serverPIDPath(c.RemotePort))
	mark(cOK, "OK", fmt.Sprintf("tunnel stopped (was pid %d, port %d)", pid, c.RemotePort))
	return 0
}

func doTunnelStatus(c serverCfg) int {
	pid, ok := currentTunnelPID(c.RemotePort)
	if ok {
		mark(cOK, "OK", fmt.Sprintf("running (pid %d, 127.0.0.1:%d -> %s via %s@%s)",
			pid, c.RemotePort, c.LocalTarget, c.TransitUser, c.TransitHost))
		return 0
	}
	mark(cWarn, "WARN", fmt.Sprintf("stopped (port %d)", c.RemotePort))
	return 1
}

// doTunnelRun 前台常驻（给 systemd 用）：ssh 退出即返回其退出码。
func doTunnelRun(c serverCfg) int {
	if err := serverPrecheck(c); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	if pid, ok := currentTunnelPID(c.RemotePort); ok {
		fmt.Fprintf(os.Stderr, "already running (pid %d, port %d)\n", pid, c.RemotePort)
		return 0
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[FAIL] 找不到 ssh")
		return 1
	}
	cmd := exec.Command(sshBin, tunnelArgs(c)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] 启动 ssh 失败：%v\n", err)
		return 1
	}
	// 记录 ssh 子进程的 pid（run 模式由 systemd 托管，PID 文件仅供 status 参考）
	_ = os.WriteFile(serverPIDPath(c.RemotePort), []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
	err = cmd.Wait()
	_ = os.Remove(serverPIDPath(c.RemotePort))
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}

// runServer 分发 arena server <sub>。
func runServer(args []string) int {
	if len(args) == 0 {
		fmt.Println("用法：arena server <tunnel|doctor> ...")
		fmt.Println("  tunnel start|stop|restart|status|run")
		fmt.Println("  doctor [--json]     中转机只读诊断（白名单命令）")
		return 2
	}
	c := loadServerCfg()
	switch args[0] {
	case "tunnel":
		if len(args) < 2 {
			fmt.Println("用法：arena server tunnel start|stop|restart|status|run")
			return 2
		}
		switch args[1] {
		case "start":
			return doTunnelStart(c)
		case "stop":
			return doTunnelStop(c)
		case "restart":
			if rc := doTunnelStop(c); rc != 0 {
				return rc
			}
			return doTunnelStart(c)
		case "status":
			return doTunnelStatus(c)
		case "run":
			return doTunnelRun(c)
		default:
			fmt.Fprintf(os.Stderr, "server tunnel：未知子命令 %s\n", args[1])
			return 2
		}
	case "doctor":
		return doServerDoctor(c, args[1:])
	case "-h", "--help":
		fmt.Println("用法：arena server <tunnel|doctor> ...")
		return 0
	default:
		fmt.Fprintf(os.Stderr, "server：未知子命令 %s\n", args[0])
		return 2
	}
}

// doctorAllowed 是 A 模型白名单：只读、只针对本隧道相关。
var doctorAllowed = []struct{ label, cmd string }{
	{"中转机 sshd 状态", "systemctl is-active sshd"},
	{"监听端口", "ss -ltn | grep -E ':PORT\\b' || true"},
	{"连接数", "ss -tn | grep -c ':PORT\\b' || true"},
}

func doServerDoctor(c serverCfg, args []string) int {
	if c.DiagUser == "" {
		mark(cWarn, "WARN", "未配置 diag 账号：无法在中转机上做只读诊断（只能看 ssh 自身报错）")
		return 1
	}
	alias := roleconfig.DiagAlias
	hostCfg := filepath.Join(os.Getenv("HOME"), ".ssh", "server-config")
	for _, a := range doctorAllowed {
		cmd := strings.ReplaceAll(a.cmd, "PORT", strconv.Itoa(c.RemotePort))
		out, err := exec.Command("ssh", "-F", hostCfg, alias, cmd).CombinedOutput()
		status := "ok"
		if err != nil {
			status = "fail"
		}
		fmt.Printf("  [%s] %s: %s\n", status, a.label, strings.TrimSpace(string(out)))
	}
	// 再自检本地隧道进程
	return doTunnelStatus(c)
}
