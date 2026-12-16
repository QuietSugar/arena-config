// Package arenaconfig 只导出一样东西：程序版本。
//
// 仓库根的 VERSION 文件是版本号的**唯一来源**（issue #24-C）：
//   - 二进制的 `arena --version` / `arena version` 读它（编译时嵌入，不再靠 ldflags 注入）；
//   - server.json / client.json 里的 "arena_version" 与它按「基础版本」比较（去掉 - 后缀），
//     导入时校验，基础版本不一致就拒绝；
//   - 只在**打 tag 时**改它：改 VERSION → 推 master → 打 tag → 同步私有仓里 JSON 的 arena_version。
//     平时的提交一律不碰它（流程见 docs/release.md）。
//
// 因此两次发版之间 master 上的代码，VERSION 仍是「最近一次发布的版本号」。为了不冒充已发布的版本，
// 开发构建（非发布构建）在 cmd/arena 里报 "<VERSION>-dev"（见 buildVersion）；按基础版本比较时两者互通。
package arenaconfig

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

// Version 返回 VERSION 文件里的版本号（去掉空白，不带 v 前缀），如 "0.2.1"。
func Version() string { return strings.TrimSpace(versionFile) }
