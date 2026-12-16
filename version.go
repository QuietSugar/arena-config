// Package arenaconfig 只导出一样东西：程序版本。
//
// 仓库根的 VERSION 文件是版本号的**唯一来源**（issue #24-C）：
//   - 二进制的 `arena --version` / `arena version` 读它（编译时嵌入，不再靠 ldflags 注入）；
//   - server.json / client.json 里的 "arena_version" 与它只比「主.次版本」x.y（补丁号与 -dev 等后缀不参与），
//     导入时校验，x.y 不一致就拒绝。
//
// 版本号 x.y.z：PATCH（z）= 修 bug / 小改，JSON 不用动；MINOR（y）= 不兼容的结构 / 行为变化，
// JSON 的 arena_version 要同步到新的 x.y（判别标准：改了 JSON 结构 = 不兼容）。
//
// 约定（流程见 docs/release.md）：master 上的 VERSION 永远是「正在开发的下一个版本」，带 -dev 后缀
// （如已发布 0.2.2 之后是 0.2.3-dev）；-dev 只是展示标记（本地构建不冒充已发布版本），不参与匹配。
// 发版 = 定号并去掉 -dev → 推 master → 打 tag（tag 必须等于 v + VERSION）→ 验证 → 立刻为下一个版本加回 -dev。
// 平时的提交一律不碰它；带 -dev 的 VERSION 发不出去（release.yml 会拒绝）。
// 万一 VERSION 忘了带 -dev，非发布构建仍会在 cmd/arena 里补上（见 buildVersion）。
package arenaconfig

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

// Version 返回 VERSION 文件里的版本号（去掉空白，不带 v 前缀）：master 上如 "0.2.3-dev"，发版提交与 tag 上如 "0.2.3"。
func Version() string { return strings.TrimSpace(versionFile) }
