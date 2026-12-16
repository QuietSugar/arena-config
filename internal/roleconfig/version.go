package roleconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
func SplitVersion(v string) (base, suffix string) {
	v = NormalizeVersion(v)
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		return v[:i], v[i:]
	}
	return v, ""
}

// versionRE 认 x.y 或 x.y.z（还可以更多段），后面可带 -预发布 / +构建元数据后缀。
var versionRE = regexp.MustCompile(`^(\d+)\.(\d+)(?:\.\d+)*(?:[-+].*)?$`)

// MajorMinor 取出版本号的前两段（主.次）：
//
//	"0.2.3-dev" → (0, 2)    "v0.2" → (0, 2)    "0.10.0" → (0, 10)
//
// 不是 x.y[.z…][-后缀] 的形式（"nightly"、"0.2.x"、"1"）则 ok=false。
// issue #24 定稿的比较口径：JSON 与程序**只比这两段**，补丁号与后缀都不参与。
func MajorMinor(v string) (major, minor int, ok bool) {
	m := versionRE.FindStringSubmatch(NormalizeVersion(v))
	if m == nil {
		return 0, 0, false
	}
	ma, err1 := strconv.Atoi(m[1])
	mi, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return ma, mi, true
}

// versionProbe 只读出与版本相关的两个字段，不关心 JSON 的其余结构。
type versionProbe struct {
	ArenaVersion *string         `json:"arena_version"`
	Schema       json.RawMessage `json:"schema"`
}

// CheckVersion 是导入的第一道门：JSON 里的 arena_version 必须与程序版本兼容（issue #24-C）。
//
// 比较口径（issue「版本比较最终方案」：只比 MAJOR.MINOR）：只比版本号的前两段 x.y，
// 补丁号（第三段）和 -dev / -rc1 之类的后缀都不参与：
//
//	PATCH  修 bug / 小改，不破坏兼容   → 只升第三段，JSON 不用动
//	MINOR  不兼容的结构 / 行为变化     → 升第二段，JSON 的 arena_version 要同步到新的 x.y
//	MAJOR  0.x 阶段暂不涉及
//
//	JSON        程序        结果
//	0.2.2       0.2.3-dev   ✅
//	0.2.2       0.2.9       ✅
//	0.2         0.2.9       ✅（JSON 里只写 x.y 也行）
//	0.2.2       0.3.0       ❌（JSON 比程序旧）
//	0.3.0       0.2.9       ❌（JSON 比程序新）
//
// 没有"要求完全一致"的开关（--strict-version 已按 issue 定稿移除）。其余约定不变：
//   - 缺字段 / x.y 不同 / 还留着旧的 schema 字段，都**明确报错**，不猜、不自动改写 JSON；
//   - 判别"兼容还是不兼容"的标准：改了 JSON 的结构 = 不兼容 → 发版时升 MINOR 并同步 JSON（见 docs/release.md）。
//
// 它在 ParseServer / ParseClient 之前调用：版本不符的 JSON，结构上的报错没有意义。
func CheckVersion(data []byte, programVersion string) error {
	var p versionProbe
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("JSON 解析失败：%w", err)
	}
	prog := NormalizeVersion(programVersion)
	progBase, _ := SplitVersion(prog)

	if p.ArenaVersion == nil || strings.TrimSpace(*p.ArenaVersion) == "" {
		msg := fmt.Sprintf("JSON 缺少 \"arena_version\" 字段（程序版本；本程序是 %s）。", prog)
		if len(p.Schema) > 0 {
			msg += fmt.Sprintf("\n  这是旧格式（含 \"schema\": %s）：新格式不再有 schema，只保留一个版本字段。\n"+
				"  改法：删掉 schema 那一行，加上 \"arena_version\": \"%s\"（只比主.次版本 x.y，补丁号与 -dev 后缀不计；此后只有 x.y 变了才需要同步 JSON）。", p.Schema, progBase)
		} else {
			msg += fmt.Sprintf("\n  改法：加上 \"arena_version\": \"%s\"（只比主.次版本 x.y，补丁号与 -dev 后缀不计）。", progBase)
		}
		return errors.New(msg)
	}

	got := NormalizeVersion(*p.ArenaVersion)
	gotMajor, gotMinor, gotOK := MajorMinor(got)
	progMajor, progMinor, progOK := MajorMinor(prog)
	if !gotOK || !progOK || gotMajor != progMajor || gotMinor != progMinor {
		return versionMismatch(got, prog)
	}
	if len(p.Schema) > 0 {
		return fmt.Errorf(`JSON 里还留着旧的 "schema": %s 字段：新格式只保留 "arena_version"，删掉 schema 那一行`, p.Schema)
	}
	return nil
}

func versionMismatch(jsonVer, progVer string) error {
	jMajor, jMinor, jOK := MajorMinor(jsonVer)
	pMajor, pMinor, pOK := MajorMinor(progVer)
	which := ""
	rule := "JSON 与程序只比主.次版本（x.y）——补丁号和 -dev 之类的后缀不参与比较（程序版本见 arena version）"
	if jOK && pOK {
		if jMajor > pMajor || (jMajor == pMajor && jMinor > pMinor) {
			which = "JSON 比程序新（程序该升级了）。"
		} else {
			which = "JSON 比程序旧（JSON 该更新了）。"
		}
		rule += fmt.Sprintf("；这里 JSON 是 %d.%d，程序是 %d.%d", jMajor, jMinor, pMajor, pMinor)
	}
	head := fmt.Sprintf("版本不匹配：JSON 的 arena_version 是 %q，本程序是 %q。%s", jsonVer, progVer, which)
	jBase, _ := SplitVersion(jsonVer)
	pBase, _ := SplitVersion(progVer)
	install := "换成与 JSON 同 x.y 的程序（见发版页面）"
	if jOK && strings.Count(jBase, ".") >= 2 {
		// JSON 写了完整的 x.y.z：那就是 JSON 提供者在用的版本，可以直接当 tag 用
		install = fmt.Sprintf("换成与 JSON 同 x.y 的程序：ARENA_VERSION=v%s 重新运行安装脚本", jBase)
	}
	return fmt.Errorf("%s\n  %s。两种解法，任选其一：\n"+
		"    ① %s；\n"+
		"    ② 让 JSON 的提供者把 arena_version 同步成 %q（只要 x.y 一致，写 x.y 也行；若两个 x.y 之间 JSON 结构有变化，见发版说明）。\n"+
		"  arena 不会自动改写 JSON。", head, rule, install, pBase)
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
