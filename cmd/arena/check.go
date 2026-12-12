// check —— 判断目标机是否可达（Go 版，移植自 scripts/target-check.sh）。
//
// 契约（与 bash 版一致）：只根据 ssh 自己的报错判断，不登录中转机、
// 不改 ssh 选项、不重试别的端口。
// 退出码：0 = 可达；1 = 不可达（报错原文已打印 / 已进 JSON）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type checkResult struct {
	Alias     string   `json:"alias"`
	Reachable bool     `json:"reachable"`
	Info      []string `json:"info,omitempty"`
	SSHError  string   `json:"ssh_error,omitempty"`
	Category  string   `json:"category,omitempty"`
	Advice    string   `json:"advice,omitempty"`
}

func runCheck(args []string) int {
	jsonOut := false
	for _, a := range args {
		switch a {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Println("用法：arena check [--json]")
			fmt.Println("经 ProxyJump 通道判定目标机可达性。退出码：0 可达 / 1 不可达 / 2 用法错误。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "check：未知参数 %s\n", a)
			return 2
		}
	}

	s := loadSettings()
	res := checkResult{Alias: s.target}

	out, err := sshRun(s.target, 60, "echo CONNECTED; hostname; whoami")
	if err == nil && strings.Contains(out, "CONNECTED") {
		res.Reachable = true
		res.Info = infoLines(out)
		if jsonOut {
			emitJSON(res)
		} else {
			fmt.Printf("== 通道：%s（ProxyJump 经中转机 22）==\n", s.target)
			mark(cOK, "OK", "可达："+strings.Join(res.Info, " "))
		}
		return 0
	}

	res.SSHError = strings.TrimRight(out, "\n")
	res.Category, res.Advice = classifyWithProbe(out, s)
	if jsonOut {
		emitJSON(res)
	} else {
		fmt.Printf("== 通道：%s（ProxyJump 经中转机 22）==\n", s.target)
		fmt.Println("  ssh 报错原文：")
		for _, l := range strings.Split(res.SSHError, "\n") {
			fmt.Println("        " + l)
		}
		fmt.Println()
		mark(cFail, "FAIL", res.Advice)
	}
	return 1
}

// classify 把 ssh 报错映射成（类别, 该对用户说的话），与 bash 版同一张表。
// classify 只为兼容旧调用保留：不传配置时端口未知，给通用说法（不再写死 2222）。
func classify(stderr, transit string) (string, string) {
	return classifyWith(stderr, settings{transit: transit})
}

func classifyWith(stderr string, s settings) (string, string) {
	transit := s.transit
	switch {
	case containsAny(stderr, "Connection refused", "Connection closed", "banner exchange", "kex_exchange"):
		// probeTransit 只在 runCheck 的 classifyWithProbe 里置位：
		// 纯 classify（单测、给别的调用方复用）保持零副作用、不发起任何网络请求。
		return "tunnel", tunnelAdvice(transit, s.tunnelRemotePort(), s.probeTransit)
	case containsAny(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED", "Host key verification failed"):
		return "hostkey", `主机指纹与 known_hosts 不符。**停下来问用户**：可能对方重装，也可能有人在中间。
        绝对不要 ssh-keygen -R，也不要关 StrictHostKeyChecking。`
	case containsAny(stderr, "Permission denied"):
		return "auth", `认证失败 —— 检查私钥是否完整（重新运行 arena import-client 导入 client.json），
        以及服务端是否还有对应的 authorized_keys。私钥权限过宽（组/其他人可读）也会被拒。`
	case containsAny(stderr, "Could not resolve hostname", "No such file or directory"):
		return "config", "ssh 配置或依赖缺失 —— 先运行 arena import-client 导入 client.json。"
	default:
		return "unknown", "未知错误（见上面的原文）。不要自行猜测或绕路，把原文交给用户。"
	}
}

// classifyWithProbe 与 classifyWith 相同，但会额外探测中转机响应速度，
// 用来区分"隧道断了"还是"中转机/链路本身慢"。代价是可能多等几秒，只在 runCheck 里用。
func classifyWithProbe(stderr string, s settings) (string, string) {
	s.probeTransit = transitTooSlow(s)
	return classifyWith(stderr, s)
}

// transitTooSlow 用一条极轻量命令测中转机响应：宿主机 ssh 能在几秒内返回就说明是"隧道问题"，
// 返回极慢或超时则说明中转机本身/链路有问题 —— 这时建议重建隧道是误导。
//
// 只连中转机（BackboxJump 的跳板），不登录目标机、不在中转机上执行任何操作：
// 用的是显式别名 + BatchMode，失败即放弃（不影响主流程）。
func transitTooSlow(s settings) bool {
	if s.transit == "" || s.transit == "<中转机>" {
		return false
	}
	alias := s.transitAlias
	if alias == "" {
		alias = "transit"
	}
	start := time.Now()
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", alias, "true")
	if err := cmd.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return time.Since(start) > 8*time.Second
	case <-time.After(12 * time.Second):
		_ = cmd.Process.Kill()
		return true
	}
}

// infoLines 提取成功输出里的 hostname/whoami 行（去掉 CONNECTED 与空行）。
func infoLines(out string) []string {
	var ls []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && l != "CONNECTED" {
			ls = append(ls, l)
		}
	}
	return ls
}

func emitJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println(string(b))
}

// tunnelAdvice 生成"重建反向隧道"的处置建议。
//
// 关键：`ssh -R <远端端口>:localhost:22` 里的**远端端口**必须与已导入配置的
// hosts.target.port 一致（中转机上监听的端口），否则照抄会开到错端口、照样连不上。
// 之前这里写死 2222，target 端口是 2224 时就给出了错命令。
func tunnelAdvice(transit string, remotePort int, slow bool) string {
	if slow {
		lead := `登记端口超时 —— 中转机本身能连上（TCP 22 可达），但 "ssh transit true" 迟迟不返回。
        这说明中转机负载/带宽异常，"端口没在听"只是一个可能原因（此时重建隧道也未必有效）。
        建议顺序：① 让用户看中转机是否卡住；② 再在 server 端 arena server tunnel restart；
        ③ 仍不通再查换目标机。不要自己找绕路方案，也不要在中转机上乱改。`
		if remotePort > 0 {
			return fmt.Sprintf(`%s
        （若确需重建隧道：ssh -R %d:localhost:22 root@%s）`, lead, remotePort, transit)
		}
		return lead
	}
	if remotePort <= 0 {
		// 配置里读不到端口：不猜具体数字，给通用说法
		return fmt.Sprintf(`连不上 —— 多半是反向隧道断了。
        请用户在内网机器重建反向隧道：ssh -R <中转机监听端口>:localhost:22 root@%s
        （监听端口取自 client.json 的 target.port，由 server.json 的 forward.remote_port 决定）
        修好后重试即可；不要自己找绕路方案，也不要去中转机上排查。`, transit)
	}
	return fmt.Sprintf(`连不上 —— 多半是反向隧道断了。
        请用户在内网机器执行：ssh -R %d:localhost:22 root@%s
        （%d = client.json 的 target.port，即中转机上的监听端口；由 server 端的 forward.remote_port 决定）
        修好后重试即可；不要自己找绕路方案，也不要去中转机上排查。`, remotePort, transit, remotePort)
}
