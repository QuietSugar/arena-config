// server —— server 端（跑隧道的那台机器）的子命令组。
//
//	arena server tunnel start|stop|restart|status|run
//	arena server doctor [--json]
//
// tunnel 负责维持"目标机 sshd ←→ 中转机 127.0.0.1:<remote_port>"的反向隧道。
//
// **隧道身份 = ControlMaster 的 socket**（不再用 PID 文件猜进程）：
//
//	start  → ssh -M -S <sock> -fNT -R ...（ssh 自己在后台跑，socket 就是句柄）
//	status → ssh -S <sock> -O check（问这条连接活不活，能识别"假死"）
//	stop   → ssh -S <sock> -O exit（让 ssh 自己退出，干净、无竞态）
//	run    → 前台常驻（给 systemd 用，由 systemd 管进程生命周期）
//
// 没有 socket ≠ 隧道不存在：`run` 模式（systemd）的隧道按进程命令行识别。
//
// doctor 在中转机上只跑**白名单只读命令**（A 模型），绝不改任何东西。
//
// 配置来自 ~/.arena-secrets/server.env（arena import-server 生成），也可用
// ARENA_SERVER_* 环境变量临时覆盖。
//
// 退出码：0 成功 / 1 失败 / 2 用法错误。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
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

// serverSocketPath 是 ControlMaster socket（单条隧道的唯一句柄）。
// 路径要短：unix socket 有 ~108 字节上限。
func serverSocketPath(port int) string {
	return filepath.Join(os.Getenv("HOME"), ".cache", "arena", fmt.Sprintf("tunnel-%d.sock", port))
}

func serverLogPath(port int) string {
	return filepath.Join(os.Getenv("HOME"), ".cache", "arena", "log", fmt.Sprintf("tunnel-%d.log", port))
}

// checkSocket 用 `ssh -O check` 问 socket 上的连接是否存活。
// 返回 (存活, 说明)。socket 不存在时直接返回 false。
//
// 必须带超时：主连接**假死**（被 SIGSTOP、或远端不再应答）时 -O check 自己也会
// 一直等下去 —— 那种情况恰恰是我们要识别的，不能让它把调用方挂住。
func checkSocket(c serverCfg) (bool, string) {
	sock := serverSocketPath(c.RemotePort)
	if _, err := os.Stat(sock); err != nil {
		return false, ""
	}
	return checkSocketOnce(c, 3*time.Second)
}

// checkSocketOnce 是 checkSocket 的带超时实现。
func checkSocketOnce(c serverCfg, timeout time.Duration) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh", controlArgs(c, "-O", "check")...).CombinedOutput()
	txt := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return false, "控制连接无应答（超时）—— 疑似假死，建议 arena server tunnel restart"
	}
	if err != nil {
		return false, txt
	}
	return true, txt
}

// controlArgs 拼出"连接已有 control master"的 ssh 参数（-O 子命令共用）。
func controlArgs(c serverCfg, extra ...string) []string {
	base := []string{
		"-S", serverSocketPath(c.RemotePort),
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
		"-o", "IdentityFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
		"-o", "IdentitiesOnly=yes",
		"-p", strconv.Itoa(c.TransitPort),
	}
	base = append(base, extra...)
	base = append(base, c.TransitUser+"@"+c.TransitHost)
	return base
}

// probes 里挂着的是"临时探测用"的 ssh（例如 check 的 -W），它们不该被当成隧道。
// findTunnelByPort 用 -M 作为过滤条件：真正的 master 一定带 -M。

// robustOpts 是"抗孤儿会话"的关键选项。
//
// 为什么孤儿会出现：本机进程被 OOM/强制断电/Wi-Fi 切换瞬间断开时，来不及发
// SSH_MSG_DISCONNECT；中转机 sshd 只能靠 TCP 或自身保活发现对端已死，默认可能要
// 几十分钟甚至数小时，这期间 remote_port 一直被它绑着 —— 新隧道永远
// "remote port forwarding failed"。
//
// 我们能做的都在**本机这一侧**（不改中转机）：
//   - 心跳更密（ServerAliveInterval=10 / CountMax=3 → 30 秒内就能发现对端死掉并退出）
//   - 允许通过不断开的通道继续存活（避免在切换网络时误判）
//   - 断连时一定主动关掉 ssh 会话（ClearAllForwardings 的对称面：不留残端）
func robustOpts() []string {
	return []string{
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=3",
		"-o", "TCPKeepAlive=yes",
	}
}

// tunnelArgs 生成建隧道用的 ssh 参数（不含二进制名）。
// -M/-S 打开控制连接；-f 自身后台化；-N 不收会话。
func tunnelArgs(c serverCfg) []string {
	base := []string{
		"-M", "-S", serverSocketPath(c.RemotePort),
		"-fN",
	}
	args := append(base, robustOpts()...)
	args = append(args,
		"-o", "ExitOnForwardFailure=yes",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
		"-o", "IdentityFile="+filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
		"-o", "IdentitiesOnly=yes",
		"-o", "ControlPersist=no",
		"-p", strconv.Itoa(c.TransitPort),
		"-R", fmt.Sprintf("127.0.0.1:%d:%s", c.RemotePort, c.LocalTarget),
		c.TransitUser+"@"+c.TransitHost,
	)
	return args
}

// findTunnelByPort 在进程表里找**真正的隧道进程**：
//   - 有 control socket 的：`ssh -M -S <sock> ... -R 127.0.0.1:<port>:`
//   - run 模式（systemd）：`ssh -M -S ... -N ... -R ...`
//
// 必须带 -M，否则会把 `ssh -S <sock> -O check` 这种一次性客户端当成隧道。
func findTunnelByPort(port int) (int, bool) {
	needle := fmt.Sprintf("-R 127.0.0.1:%d:", port)
	match := func(cmd string) bool {
		cmd = strings.TrimSpace(cmd)
		if !strings.Contains(cmd, needle) || strings.Contains(cmd, " -O ") {
			return false
		}
		// run 模式没有 -M（不需要控制连接），所以这里不要求 -M；
		// 但要排除 -O 一次性客户端与本程序自身。
		first, _, _ := strings.Cut(cmd, " ")
		return filepath.Base(first) == "ssh"
	}
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			pid := atoiOr(e.Name(), 0)
			if pid <= 0 || pid == os.Getpid() {
				continue
			}
			if b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")); err == nil {
				cmd := strings.ReplaceAll(string(b), "\x00", " ")
				if match(cmd) {
					return pid, true
				}
			}
		}
		return 0, false
	}
	if out, err := exec.Command("pgrep", "-f", needle).Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if pid := atoiOr(line, 0); pid > 0 {
				return pid, true
			}
		}
	}
	return 0, false
}

// findAllByPort 找出所有"带 -R 127.0.0.1:<port>:" 的 ssh 进程（不论有没有 -M）。
// stop 用它清理上一轮留下的、socket 之外仍绑着端口的残留。
func findAllByPort(port int) []int {
	needle := fmt.Sprintf("-R 127.0.0.1:%d:", port)
	var out []int
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			pid := atoiOr(e.Name(), 0)
			if pid <= 0 || pid == os.Getpid() {
				continue
			}
			b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
			if err != nil {
				continue
			}
			cmd := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
			first, _, _ := strings.Cut(cmd, " ")
			if filepath.Base(first) == "ssh" && strings.Contains(cmd, needle) && !strings.Contains(cmd, " -O ") {
				out = append(out, pid)
			}
		}
	}
	return out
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

func doTunnelStart(c serverCfg) int {
	if err := serverPrecheck(c); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	// 已有存活的控制连接 → 幂等
	if alive, _ := checkSocket(c); alive {
		mark(cOK, "OK", fmt.Sprintf("already running (control socket: %s)", serverSocketPath(c.RemotePort)))
		return 0
	}
	// 没有 socket 但进程表里有一条（systemd 的 run 模式）→ 也算已运行
	if pid, ok := findTunnelByPort(c.RemotePort); ok {
		mark(cOK, "OK", fmt.Sprintf("already running (pid %d, 由 arena server tunnel run / systemd 管理)", pid))
		return 0
	}

	logPath := serverLogPath(c.RemotePort)
	mustMkdirAll(filepath.Dir(logPath), 0o700)
	mustMkdirAll(filepath.Dir(serverSocketPath(c.RemotePort)), 0o700)
	_ = os.Remove(logPath)
	_ = os.Remove(serverSocketPath(c.RemotePort)) // 残留 socket 先清掉

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[FAIL] 找不到 ssh")
		return 1
	}
	// -E 让 ssh 自己写日志；-f 由 ssh 自己 daemonize，Ctrl-C/终端关闭都不影响
	args := append([]string{"-E", logPath}, tunnelArgs(c)...)
	cmd := exec.Command(sshBin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Run(); err != nil {
		mark(cFail, "FAIL", "隧道没起来；日志尾部：")
		if b, err := os.ReadFile(logPath); err == nil {
			for _, l := range tailLines(string(b), 6) {
				fmt.Println("        " + l)
			}
		} else {
			fmt.Println("        （无日志）")
		}
		fmt.Println("   常见原因：remote_port 在中转机上被占 / 到中转机认证失败 / 出网 22 不通")
		return 1
	}
	// -f 已后台化，进程退出即代表"控制连接已建立"
	if alive, out := checkSocket(c); alive {
		mark(cOK, "OK", fmt.Sprintf("tunnel started: 127.0.0.1:%d -> %s via %s@%s",
			c.RemotePort, c.LocalTarget, c.TransitUser, c.TransitHost))
		fmt.Println("   control: " + serverSocketPath(c.RemotePort))
		fmt.Println("   日志：" + logPath)
		return 0
	} else if out != "" {
		fmt.Println("   -O check 输出：" + out)
	}
	mark(cFail, "FAIL", "ssh 已退出但控制连接没能确认存活")
	return 1
}

func tailLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// cancelForward 通过 control master 主动撤销**那一条**远端转发（SSH 协议层的
// cancel-tcpip-forward）。这是"让中转机立刻放开端口"的正规手段：不杀进程、不等超时、
// 也不需要在中转机上做任何操作。
//
// 用法要点：-O cancel 的参数必须与当初 -R 的**完整参数**一致（host:port:target），
// 只给端口不认（实测报 "forwarding request failed: port not forwarded"）。
func cancelForward(c serverCfg) bool {
	_, err := runWithTimeout(5*time.Second, "ssh",
		append(controlArgs(c, "-O", "cancel"), "-R", fmt.Sprintf("127.0.0.1:%d:%s", c.RemotePort, c.LocalTarget))...)
	return err == nil
}

// withTempMaster 借一条临时控制连接（不带转发），用于没有现成 socket 时的
// cancel / 探测；用完关掉。
func withTempMaster(c serverCfg, fn func(masterArgs []string) error) error {
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("arena-tmp-%d.sock", c.RemotePort))
	_ = os.Remove(sock)
	defer os.Remove(sock)
	master := []string{
		"-M", "-S", sock,
		"-fN",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
		"-o", "IdentityFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
		"-o", "IdentitiesOnly=yes",
		"-o", "ControlPersist=no",
		"-p", strconv.Itoa(c.TransitPort),
		c.TransitUser + "@" + c.TransitHost,
	}
	if _, err := runWithTimeout(10*time.Second, "ssh", master...); err != nil {
		return err
	}
	args := []string{
		"-S", sock,
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
		"-o", "IdentityFile=" + filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
		"-o", "IdentitiesOnly=yes",
		"-p", strconv.Itoa(c.TransitPort),
	}
	err := fn(args)
	exit := append(append([]string{}, args...), "-O", "exit", c.TransitUser+"@"+c.TransitHost)
	_, _ = runWithTimeout(5*time.Second, "ssh", exit...)
	return err
}

// doTunnelClose 在不杀任何进程的前提下释放中转机端口：
// 借一条临时 master，按"与 -R 完全相同的参数"发 -O cancel。
// cancel 只能撤销**本连接自己申请**的转发，所以不会误伤别人的端口（安全）；
// 对本程序自己的残留场景有效。
func doTunnelClose(c serverCfg) int {
	ok := false
	_ = withTempMaster(c, func(masterArgs []string) error {
		if _, err := runWithTimeout(5*time.Second, "ssh",
			append(masterArgs, "-O", "cancel", "-R",
				fmt.Sprintf("127.0.0.1:%d:%s", c.RemotePort, c.LocalTarget))...); err == nil {
			ok = true
		}
		return nil
	})
	if ok {
		mark(cOK, "OK", fmt.Sprintf("已撤销转发：127.0.0.1:%d（中转机端口已放开）", c.RemotePort))
		return 0
	}
	mark(cWarn, "WARN", fmt.Sprintf("没有可撤销的转发（端口 %d 不是由本会话申请的，或中转机上的残留已超出协议可撤销范围）", c.RemotePort))
	return 1
}

func doTunnelStop(c serverCfg) int {
	sock := serverSocketPath(c.RemotePort)
	hadMaster := false
	if _, err := os.Stat(sock); err == nil {
		hadMaster = true
		// 关键顺序：先 cancel 转发（让中转机立刻放开端口），再 exit 关闭连接。
		// 反过来（先杀进程/先 exit）就来不及取消，端口会被中转机 sshd 绑到它自己超时。
		if !cancelForward(c) {
			fmt.Println("   -O cancel 未确认（继续 exit）")
		}
		exitOut, exitErr := runWithTimeout(8*time.Second, "ssh", controlArgs(c, "-O", "exit")...)
		out, err := exitOut, exitErr
		if err != nil {
			fmt.Printf("   -O exit 输出：%s\n", strings.TrimSpace(string(out)))
		}
		_ = os.Remove(sock)
	}
	// 假死时 -O exit 也可能无应答：兜底直接把 master 杀掉（SIGTERM → 仍不退就 SIGKILL）
	if pid, ok := findTunnelByPort(c.RemotePort); ok {
		_ = syscallKill(pid)
		for i := 0; i < 20; i++ {
			if _, still := findTunnelByPort(c.RemotePort); !still {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if p, still := findTunnelByPort(c.RemotePort); still {
			_ = syscallKill9(p)
			time.Sleep(300 * time.Millisecond)
		}
	}
	// 兜底②：上一轮可能留下"没有 -M 的 -R"进程（例如旧版启动方式、或 sshd 残留），
	// 它们同样绑着中转机的端口，一并收掉。
	for _, pid := range findAllByPort(c.RemotePort) {
		_ = syscallKill(pid)
		time.Sleep(200 * time.Millisecond)
		if _, still := os.Stat(fmt.Sprintf("/proc/%d", pid)); still == nil {
			_ = syscallKill9(pid)
		}
	}
	// 兜底：run 模式（systemd）拉起的隧道没有 socket，按进程表收尾
	if pid, ok := findTunnelByPort(c.RemotePort); ok {
		_ = syscallKill(pid)
		for i := 0; i < 30; i++ {
			if _, still := findTunnelByPort(c.RemotePort); !still {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if p, still := findTunnelByPort(c.RemotePort); still {
			_ = syscallKill9(p)
			time.Sleep(300 * time.Millisecond)
		}
		if p, still := findTunnelByPort(c.RemotePort); still {
			mark(cFail, "FAIL", fmt.Sprintf("停不掉 pid %d（可能是 systemd 拉起的：用 systemctl --user stop arena-tunnel）", p))
			return 1
		}
		mark(cOK, "OK", fmt.Sprintf("tunnel stopped (was pid %d, port %d)", pid, c.RemotePort))
		return 0
	}
	alive, _ := checkSocket(c)
	if alive {
		mark(cFail, "FAIL", "控制连接仍在")
		return 1
	}
	if hadMaster {
		mark(cOK, "OK", fmt.Sprintf("tunnel stopped (control socket closed, port %d)", c.RemotePort))
		return 0
	}
	mark(cWarn, "WARN", fmt.Sprintf("not running (port %d)", c.RemotePort))
	return 0
}

func doTunnelStatus(c serverCfg) int {
	if alive, out := checkSocket(c); alive {
		mark(cOK, "OK", fmt.Sprintf("running (control socket ok) 127.0.0.1:%d -> %s via %s@%s",
			c.RemotePort, c.LocalTarget, c.TransitUser, c.TransitHost))
		return 0
	} else if out != "" {
		fmt.Println("   control check: " + out)
	}
	if pid, ok := findTunnelByPort(c.RemotePort); ok {
		// 进程在但控制连接无应答：这是假死，不能报"running"让人放心。
		if _, sockErr := os.Stat(serverSocketPath(c.RemotePort)); sockErr == nil {
			mark(cFail, "FAIL", fmt.Sprintf("疑似假死：进程在（pid %d）但控制连接无应答 —— 建议 arena server tunnel restart", pid))
			return 1
		}
		mark(cOK, "OK", fmt.Sprintf("running (pid %d, 由 arena server tunnel run / systemd 管理) 127.0.0.1:%d -> %s",
			pid, c.RemotePort, c.LocalTarget))
		return 0
	}
	mark(cWarn, "WARN", fmt.Sprintf("stopped (port %d)", c.RemotePort))
	return 1
}

// doTunnelRun 前台常驻（给 systemd 用）：ssh 退出即返回其退出码。
// systemd 管进程生命周期，这里不需要 -f / control socket；但为了 status/doctor
// 能识别，仍然给它一个 socket（-M -S 不带 -f）。
// doTunnelRun 前台常驻（给 systemd 用）。
//
// 关键：**自己在内部重试**，不把"重试"交给 systemd 的 Restart=。
// 原因：网络波动/断网后，中转机上的端口会被上一轮 sshd 会话绑住一段时间（靠
// ServerAlive 发现对端死亡，最多 ~30 秒；极端情况更长）。此时 ssh 立刻退出（255 或
// "remote port forwarding failed"）。若交给 systemd，它要么无限刷（旧行为），要么
// 被 RestartPreventExitStatus 永久停下（新的死法）。这里自己做有退避的重试：
//
//   - 端口被占：每 15 秒重试一次，最多等 5 分钟（覆盖残留自愈窗口）
//   - 其它网络错误：每 5 秒重试，指数退避到 60 秒
//   - 连跑 10 秒以上视为"这次成功了"，退避重置
//
// 只有被 signal 停止（systemd stop / 关机 ExecStop 不清这里）或超过总重试窗口才返回。
func doTunnelRun(c serverCfg) int {
	if err := serverPrecheck(c); err != nil {
		fmt.Fprintf(os.Stderr, "[FAIL] %v\n", err)
		return 1
	}
	if pid, ok := findTunnelByPort(c.RemotePort); ok && pid != os.Getpid() {
		fmt.Fprintf(os.Stderr, "already running (pid %d, port %d)\n", pid, c.RemotePort)
		return 0
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[FAIL] 找不到 ssh")
		return 1
	}
	backoff := 5 * time.Second
	const maxBackoff = 15 * time.Second // 断网/换网络很常见，封顶别太大（原 60s 空窗太长）
	mustMkdirAll(filepath.Dir(serverSocketPath(c.RemotePort)), 0o700)

	for attempt := 1; ; attempt++ {
		args := []string{"-N"}
		args = append(args, robustOpts()...)
		args = append(args,
			"-o", "ExitOnForwardFailure=yes",
			"-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=yes",
			"-o", "UserKnownHostsFile="+filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts.server"),
			"-o", "IdentityFile="+filepath.Join(os.Getenv("HOME"), ".ssh", c.TransitKey),
			"-o", "IdentitiesOnly=yes",
			"-p", strconv.Itoa(c.TransitPort),
			"-R", fmt.Sprintf("127.0.0.1:%d:%s", c.RemotePort, c.LocalTarget),
			c.TransitUser+"@"+c.TransitHost,
		)
		cmd := exec.Command(sshBin, args...)
		var errBuf strings.Builder
		cmd.Stdout = os.Stdout
		cmd.Stderr = io.MultiWriter(os.Stderr, &errBuf)
		started := time.Now()
		fmt.Fprintf(os.Stderr, "arena-tunnel: 第 %d 次尝试建立隧道（端口 %d）\n", attempt, c.RemotePort)
		err = cmd.Run()
		_ = os.Remove(serverSocketPath(c.RemotePort))

		if err == nil && time.Since(started) > 10*time.Second {
			// 正常结束（什么时候发生？一般是被 signal 或对端主动关闭），重新开始
			fmt.Fprintln(os.Stderr, "arena-tunnel: 连接自然结束，重连")
			backoff = 5 * time.Second
			time.Sleep(backoff)
			continue
		}
		if err != nil {
			// 这次连接活了多久（上次成功→本次失败）：>30s 说明它曾稳定工作过，
			// 这次断开多半是本机断网/Wi-Fi 切换 → 网络恢复后要尽快重连，退避重置 2 秒。
			ran := time.Since(started)
			if ran > 30*time.Second {
				backoff = 2 * time.Second
			}

			if strings.Contains(errBuf.String(), "remote port forwarding failed") {
				backoff = 15 * time.Second
			}
			if strings.Contains(errBuf.String(), "remote port forwarding failed") && attempt == 1 {
				fmt.Fprintf(os.Stderr, `
端口 %d 正被上一轮的会话占着（网络波动/断网时来不及撤销，中转机 sshd 要等它
自己的心跳超时才放开，通常 30 秒内）。这里会自己等它释放后重连，不需要手动 kill；
若 5 分钟以上仍不通，请在中转机上只读排查：ss -ltnp | grep :%d
`, c.RemotePort, c.RemotePort)
			}
			fmt.Fprintf(os.Stderr, "arena-tunnel: 隧道断了（%v，持续 %s），%s 后重试\n",
				err, ran.Round(time.Second), backoff)
			time.Sleep(backoff)
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
			continue
		}
		// 立刻返回但无错误（罕见）：也重试
		fmt.Fprintln(os.Stderr, "arena-tunnel: 隧道立即结束，5 秒后重试")
		backoff = 5 * time.Second
		time.Sleep(backoff)
	}
}

// exitCodePortBusy：远端端口被占（多半是上一轮 sshd 会话残留）。
// 配合 systemd 的 RestartPreventExitStatus，避免无限重启刷日志。
const exitCodePortBusy = 3

// doTunnelShutdown 在**系统关机/注销前**主动收掉隧道：
// 发 SSH_MSG_DISCONNECT，让中转机的 sshd 立刻回收会话、释放端口。
// 不做这一步时，本机断网式关机，sshd 会留成半关闭的孤儿，把端口占住直到超时。
func doTunnelShutdown(c serverCfg) int {
	if alive, _ := checkSocket(c); alive {
		cancelForward(c) // 先撤销转发，再断连接（顺序很重要）
		_, _ = runWithTimeout(5*time.Second, "ssh", controlArgs(c, "-O", "exit")...)
	}
	// 没有 control master 时（例如 run 模式），直接给 ssh 进程发 TERM：
	// ssh 收到 TERM 会先发断连通知再退出，sshd 也会立刻释放转发。
	for _, pid := range findAllByPort(c.RemotePort) {
		_ = syscallKill(pid)
	}
	for i := 0; i < 20; i++ {
		if len(findAllByPort(c.RemotePort)) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0
}

// runServer 分发 arena server <sub>。
func runServer(args []string) int {
	if len(args) == 0 {
		fmt.Println("用法：arena server <tunnel|doctor> ...")
		fmt.Println("  tunnel start|stop|restart|status|run")
		fmt.Println("  doctor              隧道健康/疑似假死（本地判断）")
		fmt.Println("  shutdown            关机前主动断开隧道（让中转机立刻释放端口）")
		fmt.Println("  close               撤销中转机上的转发（不杀进程，协议层 cancel）")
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
	case "shutdown":
		return doTunnelShutdown(c)
	case "close":
		return doTunnelClose(c)
	case "-h", "--help":
		fmt.Println("用法：arena server <tunnel|doctor> ...")
		return 0
	default:
		fmt.Fprintf(os.Stderr, "server：未知子命令 %s\n", args[0])
		return 2
	}
}

// doServerDoctor 只做**本地**判断：这条隧道活着吗、是不是假死。
//
// 它**不会**在中转机上执行任何命令——按纪律，中转机只允许 agent 以交互方式
// 只读查看（ssh transit），程序不得替 agent 远程执行命令。
// 需要看中转机侧（sshd 状态 / 端口监听 / 连接数）时，由 agent 自己 ssh 进去看，
// 用下面 printTransitHints 给出的命令。
func doServerDoctor(c serverCfg, args []string) int {
	tunnelOK := false
	if alive, out := checkSocket(c); alive {
		mark(cOK, "OK", "隧道：控制连接存活（"+strings.TrimSpace(out)+"）")
		tunnelOK = true
	} else if pid, ok := findTunnelByPort(c.RemotePort); ok {
		mark(cFail, "FAIL", fmt.Sprintf("疑似假死：进程在（pid %d）但控制连接无应答 —— 建议 arena server tunnel restart", pid))
	} else {
		mark(cFail, "FAIL", fmt.Sprintf("没有运行中的隧道（端口 %d）—— 先 arena server tunnel start", c.RemotePort))
	}

	// 中转机侧的命令只做提示，不由本程序执行。
	fmt.Println()
	fmt.Println("中转机侧请" + "**由 agent 自己**" + " ssh 进去只读查看（程序不会代跑）：")
	fmt.Printf("    ssh -F ~/.ssh/server-config transit 'uptime; systemctl is-active sshd'\n")
	fmt.Printf("    ssh -F ~/.ssh/server-config transit \"ss -ltn | grep :%d; ss -tn | grep -c :%d\"\n",
		c.RemotePort, c.RemotePort)
	fmt.Println("  规则：只读（cat/ls/ss/uptime/journalctl -n），不改配置、不重启服务。")

	if tunnelOK {
		return 0
	}
	return 1
}

// runWithTimeout 跑一条命令，超时即杀并返回 (输出, 超时错误)。
func runWithTimeout(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("超时（%s）", timeout)
	}
	return out, err
}

// syscallKill 发 SIGTERM（跨平台可用：os.FindProcess + Signal）。
func syscallKill(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(os.Interrupt) // = SIGTERM
}

// syscallKill9 强制结束（假死/收了 SIGTERM 不退时用）。
func syscallKill9(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
