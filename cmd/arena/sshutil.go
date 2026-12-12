package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 输出配色（与 bash 版一致）。
const (
	cOK    = "\033[32m"
	cFail  = "\033[31m"
	cWarn  = "\033[33m"
	cReset = "\033[0m"
)

func mark(color, tag, msg string) {
	fmt.Printf("  %s[%s]%s %s\n", color, tag, cReset, msg)
}

// sshRun 在指定别名上执行一条命令，返回合并输出。超时被杀，按失败处理。
func sshRun(alias string, timeoutSec int, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "ssh", alias, cmd).CombinedOutput()
	return string(b), err
}

type settings struct {
	target  string
	transit string
	// transitAlias 是 ssh config 里的中转机别名（探测中转机响应速度用）。
	transitAlias string
	// probeTransit 为真时 tunnelAdvice 才用"中转机慢"这一分支（由 classifyWithProbe 置位）。
	probeTransit bool
	// targetPort 是 hosts.target.port：中转机上监听的端口（反向隧道入口）。
	// 0 表示"配置里读不到"，调用方应给通用说法而不是猜一个数字。
	targetPort int
}

// tunnelRemotePort 返回重建反向隧道该用的远端端口；读不到时返回 0。
func (s settings) tunnelRemotePort() int { return s.targetPort }

// loadSettings 从 ~/.arena-secrets/env.sh 读取别名与中转机（缺省值与 bash 版一致）。
func loadSettings() settings {
	s := settings{target: "target", transit: "<中转机>", transitAlias: "transit"}
	b, err := os.ReadFile(os.Getenv("HOME") + "/.arena-secrets/env.sh")
	if err != nil {
		return s
	}
	m := parseExports(string(b))
	if v := m["ARENA_TARGET_ALIAS"]; v != "" {
		s.target = v
	}
	if v := m["ARENA_TRANSIT_HOST"]; v != "" {
		s.transit = v
	}
	if v := m["ARENA_TARGET_PORT"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			s.targetPort = n
		}
	}
	// env.sh 里没有端口时（老版本生成的 env.sh），回退读 client.json。
	// 只读端口这一个字段，绝不把密钥内容带进内存里的其他位置。
	if s.targetPort == 0 {
		s.targetPort = targetPortFromSecrets()
	}
	return s
}

// targetPortFromSecrets 从 ~/.arena-secrets/secrets.json 读 hosts.target.port。
// 读不到或解析失败都返回 0（调用方据此退化到通用说法），不报错、不影响主流程。
func targetPortFromSecrets() int {
	p := filepath.Join(os.Getenv("HOME"), ".arena-secrets", "client.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	var doc struct {
		Hosts struct {
			Target struct {
				Port int `json:"port"`
			} `json:"target"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return 0
	}
	if doc.Hosts.Target.Port < 0 || doc.Hosts.Target.Port > 65535 {
		return 0
	}
	return doc.Hosts.Target.Port
}

// parseExports 解析 env.sh 里的 export KEY='VALUE' 行。
func parseExports(txt string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		k, v, found := strings.Cut(line, "=")
		if !found || k == "" || strings.ContainsAny(k, " \t") {
			continue
		}
		m[k] = strings.Trim(strings.TrimSpace(v), `'"`)
	}
	return m
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
