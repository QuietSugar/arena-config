package main

import (
	_ "embed" // go:embed 指令要求（即使只嵌入字符串）
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 模板打进二进制：arena import-client 无需克隆仓库即可渲染环境（空沙箱场景）。
// 模板用 {{占位符}} 风格，按序做字符串替换（与旧 python 实现同构）。

//go:embed templates/ssh_config.tmpl
var sshConfigTmpl string

//go:embed templates/AGENTS.local.md.tmpl
var agentsLocalTmpl string

// 占位符里不许出现真实主机信息：本文件只写占位符名。
var leftoverRe = regexp.MustCompile(`\{\{(\w+)\}\}`)

type kv struct{ k, v string }

// renderIf 渲染"可选块"：区块以 "{{KEY_START}}" 与 "{{KEY_END}}" 标记（各自成行），
// 整块保留或整块删除，随后再按 subs 替换其余占位符。用于 client.json 的 github 这类可选块。
func renderIf(tmpl, key string, keep bool, subs []kv) (string, error) {
	startMark := "{{" + key + "_START}}"
	endMark := "{{" + key + "_END}}"
	if !strings.Contains(tmpl, startMark) || !strings.Contains(tmpl, endMark) {
		return "", fmt.Errorf("模板缺少可选块标记 %s / %s", startMark, endMark)
	}
	// 先整行摘除纯标记行（比较时用哨兵，因为标记随后会被占位符替换掉），
	// 同时用哨兵行记下区间的起止位置。
	startSentinel := "\x00" + key + "_START"
	endSentinel := "\x00" + key + "_END"
	isMarkLine := func(line, mark, sentinel string) bool {
		return strings.TrimSpace(strings.ReplaceAll(line, mark, sentinel)) == sentinel
	}
	var kept strings.Builder
	for _, line := range strings.SplitAfter(tmpl, "\n") {
		switch {
		case isMarkLine(line, startMark, startSentinel):
			kept.WriteString(startSentinel + "\n")
		case isMarkLine(line, endMark, endSentinel):
			kept.WriteString(endSentinel + "\n")
		default:
			kept.WriteString(line)
		}
	}
	tmpl = kept.String()

	var out strings.Builder
	inBlock := false
	for _, line := range strings.SplitAfter(tmpl, "\n") {
		switch strings.TrimSuffix(line, "\n") {
		case startSentinel:
			inBlock = true
		case endSentinel:
			inBlock = false
		default:
			if !inBlock || keep {
				out.WriteString(line)
			}
		}
	}
	return render(out.String(), subs)
}

// render 按序替换 {{KEY}}；有剩余占位符即报错，防止半成品配置被使用。
func render(tmpl string, subs []kv) (string, error) {
	out := tmpl
	for _, p := range subs {
		out = strings.ReplaceAll(out, "{{"+p.k+"}}", p.v)
	}
	if left := leftoverRe.FindAllStringSubmatch(out, -1); left != nil {
		set := map[string]bool{}
		for _, m := range left {
			set[m[1]] = true
		}
		keys := make([]string, 0, len(set))
		for k := range set {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return "", fmt.Errorf("模板有未替换的占位符：%v", keys)
	}
	return out, nil
}
