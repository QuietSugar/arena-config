// Package arenaconfig 只导出一样东西：程序版本。
//
// 仓库根的 VERSION 文件是版本号的**唯一来源**（issue #24-C）：
//   - 二进制的 `arena --version` / `arena version` 读它（编译时嵌入，不再靠 ldflags 注入）；
//   - server.json / client.json 里的 "arena_version" 与它按「基础版本」比较（去掉 - 后缀），
//     导入时校验，基础版本不一致就拒绝。
//
// 约定（流程见 docs/release.md）：master 上的 VERSION 永远是「正在开发的下一个版本」，带 -dev 后缀
// （如已发布 0.2.2 之后是 0.2.3-dev）。发版 = 去掉 -dev → 推 master → 打 tag（tag 必须等于 v + VERSION）
// → 验证 → 立刻改成再下一个 x.y.z-dev。平时的提交一律不碰它；带 -dev 的 VERSION 发不出去（release.yml 会拒绝）。
//
// 这样 master 上的构建（0.2.3-dev）与已发布的上一版（0.2.2）基础版本不同，互不放行：
// 开发中改了 JSON 的结构，也不会误伤已发布版本的用户。万一 VERSION 忘了带 -dev，
// 非发布构建仍会在 cmd/arena 里补上（见 buildVersion），本地构建绝不冒充已发布的版本。
package arenaconfig

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

// Version 返回 VERSION 文件里的版本号（去掉空白，不带 v 前缀）：master 上如 "0.2.3-dev"，发版提交与 tag 上如 "0.2.3"。
func Version() string { return strings.TrimSpace(versionFile) }
