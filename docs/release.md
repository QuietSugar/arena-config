# 版本发布流程

推 tag 即发布：`release.yml`（GitHub Actions + GoReleaser）自动构建四平台二进制、
算出 `checksums.txt`、创建 Release。**无需本地构建或手工上传资产。**

## 发版清单

1. **确认 master 就绪**：CI 是绿的，代码是自洽的。
2. **改版本号（只有发版时才改，最容易漏的一步）**：
   - **`VERSION`** 文件（仓库根，如 `0.2.2`，不带 `v`）——**版本号的唯一来源**：
     二进制的 `arena --version` / `arena version` 读它（编译时嵌入），
     server.json / client.json 里的 `arena_version` 的基础版本必须与它一致。
   - 还有写给"自动解析失败的人"看的**硬编码示例**，必须同步改成新 tag：
     - `scripts/install-arena.sh` 头部注释的 `ARENA_VERSION` 示例（约第 8 行）
     - `scripts/install-arena.sh` 解析失败报错里的提示（`ARENA_VERSION=vX.Y.Z ...`）
     - `USAGE.md` 安装一节、`CLIENT.md` 快速开始里的 `ARENA_VERSION=vX.Y.Z` 示例
   - 漏改示例时 `go test ./...` 会红（`TestVersionExamplesMatchVersionFile`）。
   - **平时的提交一律不碰 `VERSION`**；它只出现在"发版准备"这一个提交里。
3. 提交并推送 master。
4. 打 tag 并推送（tag 带 `v` 前缀，必须等于 `v` + `VERSION` 的内容，
   否则 `release.yml` 第一步就失败、不会发版）：

   ```bash
   git tag vX.Y.Z        # = "v" + VERSION 文件的内容
   git push origin vX.Y.Z
   ```

5. 等 Actions 跑完后验证（**别只信 Release 页面**——资产齐全不等于用户装得上；
   `release.yml` 构建完会用 `workflow_call` 直接调 `release-smoke.yml`，
   在 ubuntu 的干净 runner 上真的装一次；也可手动：
   `gh workflow run release-smoke.yml -f tag=v0.2.1`）：
   - Release 页面资产齐全：`arena_0.2.1_{linux,darwin}_{amd64,arm64}.tar.gz` + `checksums.txt`
   - 匿名走一遍真实安装路径（装到临时目录，别覆盖 `~/bin/arena`）：

     ```bash
     curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh \
       | ARENA_INSTALL_DIR="$(mktemp -d)" sh
     ```

   - `arena --version` 应输出新版本号（发布构建没有 `-dev` 后缀；`release-smoke.yml` 会做精确比较）。
6. **同步 JSON 的版本字段（发版的最后一步，不在本仓库里）**：`server.json` / `client.json` 里的
   `"arena_version"` 必须改成新版本（它们在私有仓 `…/data/config/arena/` 里，本仓库够不着）。
   `arena import-server` / `import-client` 会拿它和程序版本比基础版本，**不一致直接拒绝**（"版本不匹配"）；
   所以升级程序之前先确认 JSON 已经同步，否则新版装好了却导不进环境。
   若这次发版改动了 JSON 的**结构**，在发版说明里写明改了什么。

## 版本号从哪来

- 二进制里的版本来自仓库根的 **`VERSION` 文件**（`version.go` 用 `go:embed` 编译时嵌入）。
  不再靠 GoReleaser 的 ldflags 注入版本号，所以本地 `go build` 出来的二进制和发布版报的版本一致，
  `vX.Y.Z` 的 `--version` 输出是 `arena X.Y.Z`。`release.yml` 在构建前校验 tag == `v` + `VERSION`。
- ldflags 里只剩一个 `-X main.releaseBuild=true`：它**不是版本号**，只标记"发布构建"——
  只有发布构建才会自更新（`arena bootstrap` 覆盖 `~/bin/arena`），开发者本地构建的二进制不会去换掉已安装的发布版。
  `arena version --json` 的 `release_build` 字段能看出是哪一种。
- **没打 tag 的构建报 `<VERSION>-dev`**：`VERSION` 只在发版时改，两次发版之间 master 上的代码仍是"最近一次发布的版本号"，
  所以非发布构建（本地 `go build`、测试二进制）自动加 `-dev` 后缀，不冒充已发布的版本；发布构建没有后缀。
  若 `VERSION` 文件自己带了后缀（如 `0.2.2-dev`），构建不会再叠加；但**打 tag 时 `VERSION` 必须是不带后缀的版本号**
  （`release.yml` 校验 tag == `v` + `VERSION`，带 `-dev` 的发不出去）。
- **版本比较规则**（`import-server` / `import-client`，issue #24 定稿）：JSON 的 `arena_version` 与程序版本各自去掉第一个 `-` 起的后缀，
  比**基础版本**；基础版本相同 → 放行（后缀不同时提示一行"开发版"），不同 → `版本不匹配`。`--strict-version`（默认关）要求完全一致。

  | JSON | 程序 | 结果 |
  |---|---|---|
  | `0.2.1-dev` | `0.2.1` | ✅ |
  | `0.2.1` | `0.2.1-dev` | ✅ |
  | `0.2.1-dev` | `0.2.1-dev` | ✅ |
  | `0.2.1` | `0.2.2` | ❌ |
  | `0.2.1-dev` | `0.2.2-dev` | ❌ |

  这条规则的代价：master 上若改了 JSON 的**结构**而还没发版，`0.2.1-dev` 的 master 构建与已发布的 `0.2.1`
  基础版本相同、互相放行，但对 JSON 的要求可能不同——这类变更应尽快发版，或在发版说明里写清楚。
- 需要手改的另有上一步列出的**文档/脚本示例**，它们存在的意义是：
  自动解析 latest 失败的网络里，用户照抄示例也能装上当前版本。版本不一致 = 装到旧版。

## 规则

- 只从 master 打 tag；tag 只前进不复用（已推送的 tag 要改内容，只能升版本号）。
- 发版顺序不能乱：**先改示例并推送，再打 tag**——否则 Release 里的报错提示还在指旧版。

## 为什么冒烟不是靠 `release: published` 触发

`release.yml` 用 `GITHUB_TOKEN` 创建 Release，而 **token 产生的事件不会再触发其他
workflow**（GitHub 的老限制）。所以冒烟由 `release.yml` 末尾的 `smoke` job 直接
`workflow_call` 调用；`release-smoke.yml` 里保留 `release: published` 只是兜底
（将来若换成别的身份发布，仍会自动跑）。发完版先看 `release` 这个 run 里有没有
`smoke / install (ubuntu-latest)`，别只看 Release 页面。

## 平台范围

目前只支持 **Linux（amd64/arm64）**。macOS 保留构建产物与安装脚本的兼容性，但不作为
目标平台：CI 只在每周定时/手动时跑一次 macOS 测试，发布冒烟也只验 Linux
（GitHub 的 macos-latest runner 常抢不到机器，会白等十几分钟）。Windows 暂不支持，
`TODO.md` 里挂着，等有真实需求再说。
