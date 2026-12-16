package roleconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// NormalizeVersion 去掉空白与一个可选的 v 前缀："v0.2.1" / " 0.2.1 " → "0.2.1"。
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	return strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
}

// SplitVersion 把版本号拆成「基础版本」和「后缀」：
//
//	"v0.2.1-dev" → ("0.2.1", "-dev")      "0.2.1" → ("0.2.1", "")
//
// 后缀从第一个 "-"（预发布，如 -dev / -rc1）或 "+"（构建元数据）起算，含这个起始字符。
// issue #24 定稿的比较规则：只比基础版本，后缀不参与。
func SplitVersion(v string) (base, suffix string) {
	v = NormalizeVersion(v)
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		return v[:i], v[i:]
	}
	return v, ""
}

// CompareVersions 按点分数字比较基础版本（忽略 -预发布 与 +构建元数据）：a<b 返回 -1，a>b 返回 1，相等 0；
// 任何一边不是点分数字则返回 0, false。
func CompareVersions(a, b string) (int, bool) {
	pa, oka := versionParts(a)
	pb, okb := versionParts(b)
	if !oka || !okb {
		return 0, false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

func versionParts(v string) ([]int, bool) {
	v, _ = SplitVersion(v)
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// versionProbe 只读出与版本相关的两个字段，不关心 JSON 的其余结构。
type versionProbe struct {
	ArenaVersion *string         `json:"arena_version"`
	Schema       json.RawMessage `json:"schema"`
}

// CheckVersion 是导入的第一道门：JSON 里的 arena_version 必须与程序版本匹配（issue #24-C）。
//
// 比较规则（issue 定稿）：默认只比「基础版本」——去掉 "-" 之后的后缀再比：
//
//	JSON        程序        结果
//	0.2.1-dev   0.2.1       ✅（开发版，给一行提示）
//	0.2.1       0.2.1-dev   ✅
//	0.2.1-dev   0.2.1-dev   ✅
//	0.2.1       0.2.2       ❌
//	0.2.1-dev   0.2.2-dev   ❌
//	0.2.2       0.2.3-dev   ❌（发版后 master 是下一个版本的 -dev，不读上一版的 JSON）
//
// strict=true（--strict-version）要求完全一致：后缀也必须相同。
//
// 其余约定不变：
//   - JSON 与程序同版本，是为了保证"这份 JSON 的结构程序认得"：结构变更随「下一个版本」走
//     （master 上是 x.y.z-dev，与已发布的上一版基础版本不同，互不放行）；
//   - 缺字段 / 版本不符 / 还留着旧的 schema 字段，都**明确报错**，不猜、不自动改写 JSON。
//
// 它在 ParseServer / ParseClient 之前调用：版本不符的 JSON，结构上的报错没有意义。
// 通过时 note 可能非空（带后缀的开发版提示），由调用方打印一行；err 非空则 note 无意义。
func CheckVersion(data []byte, programVersion string, strict bool) (note string, err error) {
	var p versionProbe
	if err := json.Unmarshal(data, &p); err != nil {
		return "", fmt.Errorf("JSON 解析失败：%w", err)
	}
	prog := NormalizeVersion(programVersion)
	progBase, progSuffix := SplitVersion(prog)

	if p.ArenaVersion == nil || strings.TrimSpace(*p.ArenaVersion) == "" {
		msg := fmt.Sprintf("JSON 缺少 \"arena_version\" 字段（程序版本；本程序是 %s）。", prog)
		if len(p.Schema) > 0 {
			msg += fmt.Sprintf("\n  这是旧格式（含 \"schema\": %s）：新格式不再有 schema，只保留一个版本字段。\n"+
				"  改法：删掉 schema 那一行，加上 \"arena_version\": \"%s\"（此后每次发版，JSON 里的这个值要随版本同步）。", p.Schema, progBase)
		} else {
			msg += fmt.Sprintf("\n  改法：加上 \"arena_version\": \"%s\"（基础版本必须与 arena version 的输出一致，-dev 之类的后缀不计）。", progBase)
		}
		return "", errors.New(msg)
	}

	got := NormalizeVersion(*p.ArenaVersion)
	gotBase, gotSuffix := SplitVersion(got)
	switch {
	case got == prog:
		// 完全一致
	case strict:
		return "", versionMismatch(got, prog, true)
	case gotBase == progBase:
		// 只有后缀不同（0.2.1-dev ↔ 0.2.1）：按基础版本视为一致
	default:
		return "", versionMismatch(got, prog, false)
	}
	if len(p.Schema) > 0 {
		return "", fmt.Errorf(`JSON 里还留着旧的 "schema": %s 字段：新格式只保留 "arena_version"，删掉 schema 那一行`, p.Schema)
	}
	if gotSuffix != "" || progSuffix != "" {
		kind := "带后缀的版本"
		if gotSuffix == "-dev" || progSuffix == "-dev" {
			kind = "开发版"
		}
		if got == prog {
			note = fmt.Sprintf("%s：JSON 与程序的版本都是 %s。", kind, prog)
		} else {
			note = fmt.Sprintf("%s：JSON 的 arena_version 是 %s，本程序是 %s；只有后缀不同，按基础版本 %s 视为一致（要求完全一致请加 --strict-version）。",
				kind, got, prog, progBase)
		}
	}
	return note, nil
}

func versionMismatch(jsonVer, progVer string, strict bool) error {
	jb, _ := SplitVersion(jsonVer)
	pb, _ := SplitVersion(progVer)
	which := ""
	if c, ok := CompareVersions(jb, pb); ok {
		switch {
		case c > 0:
			which = "JSON 比程序新（程序该升级了）。"
		case c < 0:
			which = "JSON 比程序旧（JSON 该更新了）。"
		}
	}
	head := fmt.Sprintf("版本不匹配：JSON 的 arena_version 是 %q，本程序是 %q。%s", jsonVer, progVer, which)
	if strict && jb == pb {
		// 基础版本相同，只是后缀不同：是 --strict-version 把它挡下的
		return fmt.Errorf("%s\n  已加 --strict-version：要求完全一致（-dev 等后缀也必须相同）。\n"+
			"  去掉 --strict-version 则只比基础版本（%s），这两个版本就互通了。", head, pb)
	}
	install := "换成与 JSON 同版本的程序（见发版页面）"
	if _, ok := versionParts(jb); ok {
		install = fmt.Sprintf("换成与 JSON 同版本的程序：ARENA_VERSION=v%s 重新运行安装脚本", jb)
	}
	return fmt.Errorf("%s\n"+
		"  JSON 与程序的基础版本必须一致（-dev 之类的后缀不计；程序版本见 arena version）。两种解法，任选其一：\n"+
		"    ① %s；\n"+
		"    ② 让 JSON 的提供者把 arena_version 同步成 %q（若两个版本之间 JSON 结构有变化，见发版说明）。\n"+
		"  arena 不会自动改写 JSON。", head, install, pb)
}

// checkRole 用结构区分两种 JSON：client.json 有 target，server.json 有 forward。
// （原先靠 schema 字段区分；现在 JSON 里只保留版本字段，所以改看结构。）
func checkRole(data []byte, want string) error {
	var top map[string]json.RawMessage
	_ = json.Unmarshal(data, &top)
	_, hasForward := top["forward"]
	_, hasTarget := top["target"]
	switch {
	case want == "server" && hasTarget && !hasForward:
		return errors.New("这是 client.json（有 target、没有 forward）——import-server 要的是 server.json")
	case want == "client" && hasForward && !hasTarget:
		return errors.New("这是 server.json（有 forward、没有 target）——import-client 要的是 client.json")
	}
	return nil
}
