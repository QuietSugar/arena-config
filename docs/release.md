# 版本发布流程

推 tag 即发布：`release.yml`（GitHub Actions + GoReleaser）自动构建四平台二进制、
算出 `checksums.txt`、创建 Release。**无需本地构建或手工上传资产。**

## 版本号约定

- 仓库根的 **`VERSION`** 文件是版本号的唯一来源。版本号 `x.y.z` 的含义（issue #24 定稿）：
  - **PATCH（`z`）**：修 bug / 小改，不破坏兼容 → 只升这里，**JSON 的 `arena_version` 不用动**；
  - **MINOR（`y`）**：**不兼容**的结构 / 行为变化 → 升这里，并把私有仓 JSON 的 `arena_version` 同步到新的 `x.y`；
  - **MAJOR（`x`）**：0.x 阶段暂不涉及。
  - 判别标准：**改了 JSON 的结构 = 不兼容 → 升 MINOR**。
- JSON 与程序**只比 `x.y`**（见下文"版本比较规则"），所以发 PATCH 版时 JSON 一个字都不用改。
- master 上的 `VERSION` **带 `-dev`**，表示"正在开发、还没发布的下一个版本"（已发布 `0.2.2` 之后是 `0.2.3-dev`）。
  `-dev` 只是展示标记：防止本地构建冒充已发布的版本，**不参与版本匹配**。
- **发版 = 定号并去掉 `-dev` 发出去，然后立刻为下一个版本加回 `-dev`**。平时的提交一律不碰 `VERSION`（不提前 bump）；
  它只出现在两种提交里：**发版准备**（定号、去掉 `-dev`）和**升到下一个开发版**（发版验证通过之后）。
- 带 `-dev` 的 `VERSION` 发不出去：`release.yml` 会拒绝（tag 必须等于 `v` + `VERSION`，且 `VERSION` 不能带 `-dev`）。

## 发版清单

以 `0.2.3-dev` 为例：

1. **确认 master 就绪**：CI 是绿的，代码是自洽的。
2. **定这次发什么号**——自问"这次有没有改 JSON 的结构 / 不兼容的行为？"
   - 没有 → PATCH：`0.2.3-dev` → `0.2.3`，JSON 不用动；
   - 有 → MINOR：`0.2.3-dev` → `0.3.0`（补丁号归零），JSON 的 `arena_version` 要同步到 `0.3`（第 8 步）。
   - **这一步不能省**：JSON 与程序只比 `x.y`，改了结构却只升 PATCH，旧 JSON 会被新程序当成兼容、读错。
3. **发版准备提交：定号、去掉 `-dev`（最容易漏的一步）**：
   - **`VERSION`** 文件（仓库根，不带 `v`）改成第 2 步定的号。
     二进制的 `arena --version` / `arena version` 读它（编译时嵌入），
     server.json / client.json 里的 `arena_version` 的 `x.y` 必须与它一致。
   - 还有写给"自动解析失败的人"看的**硬编码示例**，必须同步改成新 tag：
     - `scripts/install-arena.sh` 头部注释的 `ARENA_VERSION` 示例（约第 8 行）
     - `scripts/install-arena.sh` 解析失败报错里的提示（`ARENA_VERSION=vX.Y.Z ...`）
     - `USAGE.md` 安装一节、`CLIENT.md` 快速开始里的 `ARENA_VERSION=vX.Y.Z` 示例
   - 漏改示例时 `go test ./...` 会红（`TestVersionExamplesMatchVersionFile`：发版提交上示例必须 == `VERSION`）。
   - 提交标题沿用历史：`发布 v0.2.3 准备：…（#release）`。
4. **推送 master，等 CI 绿**——`release.yml` 自己不跑测试，CI 是发布前唯一的测试关口。
5. 打 tag 并推送（annotated tag，带 `v` 前缀，必须等于 `v` + `VERSION` 的内容，
   否则 `release.yml` 第一步就失败、不会发版）：

   ```bash
   git tag -a v0.2.3 -m "v0.2.3：<一句话要点>"   # = "v" + VERSION 文件的内容
   git push origin v0.2.3                        # 只推这一个 tag
   ```

6. 等 Actions 跑完后验证（**别只信 Release 页面**——资产齐全不等于用户装得上；
   `release.yml` 构建完会用 `workflow_call` 直接调 `release-smoke.yml`，
   在 ubuntu 的干净 runner 上真的装一次；也可手动：
   `gh workflow run release-smoke.yml -f tag=vX.Y.Z`）：
   - Release 页面：不是预发布，资产齐全：`arena_X.Y.Z_{linux,darwin}_{amd64,arm64}.tar.gz` + `checksums.txt`；
     `releases/latest` 指向新 tag
   - 匿名走一遍真实安装路径（装到临时目录，别覆盖 `~/bin/arena`）：

     ```bash
     curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh \
       | ARENA_INSTALL_DIR="$(mktemp -d)" sh
     ```

   - `arena --version` 应输出新版本号（发布构建没有 `-dev` 后缀；`release-smoke.yml` 会做精确比较）。
7. **升到下一个开发版（验证通过之后，别提前）**：`VERSION` 改成**下一个 PATCH 的 `-dev`**（刚发 `0.2.3` → `0.2.4-dev`；
   刚发 `0.3.0` → `0.3.1-dev`），提交（标题如 `开发 v0.2.4：VERSION 改为 0.2.4-dev（#release）`）并推送。
   第 3 步列的 `ARENA_VERSION` 示例**不动**——它们指向最近一次已发布的版本（此时是 `v0.2.3`）。
   发布流程读的是 tag 指向的提交，不受这个提交影响。这里不预判下一次要不要升 MINOR：到发版时再按第 2 步定。
8. **同步 JSON 的版本字段（只有 MINOR / `x.y` 变了才需要；不在本仓库里）**：`server.json` / `client.json` 里的
   `"arena_version"` 改成新的 `x.y`（可以写完整的 `0.3.0`，也可以只写 `0.3`；它们在私有仓 `…/data/config/arena/` 里，本仓库够不着）。
   `arena import-server` / `import-client` 会拿它和程序版本比 `x.y`，**不一致直接拒绝**（"版本不匹配"）；
   所以跨 `x.y` 升级程序之前先确认 JSON 已经同步，否则新版装好了却导不进环境。
   若这次发版改动了 JSON 的**结构**，在发版说明里写明改了什么。PATCH 版这一步直接跳过。

## 版本号从哪来

- 二进制里的版本来自仓库根的 **`VERSION` 文件**（`version.go` 用 `go:embed` 编译时嵌入）。
  不再靠 GoReleaser 的 ldflags 注入版本号，所以本地 `go build` 出来的二进制和发布版报的版本一致：
  master 上是 `arena 0.2.3-dev`，`v0.2.3` 的发布版是 `arena 0.2.3`。`release.yml` 在构建前校验 tag == `v` + `VERSION`。
- ldflags 里只剩一个 `-X main.releaseBuild=true`：它**不是版本号**，只标记"发布构建"——
  只有发布构建才会自更新（`arena bootstrap` 覆盖 `~/bin/arena`），开发者本地构建的二进制不会去换掉已安装的发布版。
  `arena version --json` 的 `release_build` 字段能看出是哪一种。
- **本地构建不会冒充已发布的版本**：master 上的 `VERSION` 自带 `-dev`，所以本地 `go build`、测试二进制报 `0.2.3-dev`；
  发布构建没有后缀。兜底：`VERSION` 若不带后缀（发版准备提交上），非发布构建仍会补 `-dev`（`buildVersion`）；
  已带后缀的（`-dev`、`-rc1`）原样返回，不叠加。
- **版本比较规则**（`import-server` / `import-client`，issue #24 定稿「只比 MAJOR.MINOR」）：
  JSON 的 `arena_version` 与程序版本都只取前两段 `x.y` 来比；相同 → 放行（补丁号、`-dev` / `-rc1` 等后缀都不参与），
  不同 → `版本不匹配`，一个文件都不写。**没有 `--strict-version`**；旧 JSON 缺 `arena_version` 仍拒绝。

  | JSON | 程序 | 结果 |
  |---|---|---|
  | `0.2.2` | `0.2.3-dev` | ✅ |
  | `0.2.2` | `0.2.9` | ✅ |
  | `0.2` | `0.2.9` | ✅（JSON 里只写 `x.y` 也行） |
  | `0.2.2` | `0.3.0` | ❌（JSON 比程序旧） |
  | `0.3.0` | `0.2.9` | ❌（JSON 比程序新） |
  | `0.2.9` | `0.3.1-dev` | ❌（`-dev` 不参与匹配，救不了） |

  这条规则下，"兼容"完全靠发版时的定号纪律（清单第 2 步）：**改了 JSON 结构却只升 PATCH，旧 JSON 会被新程序当成兼容、被读错**。
- 需要手改的另有清单第 3 步列出的**文档/脚本示例**，它们存在的意义是：
  自动解析 latest 失败的网络里，用户照抄示例也能装上当前版本。版本不一致 = 装到旧版。
  所以示例永远指向**最近一次已发布**的 tag，不是 `VERSION`（开发期 `VERSION` 是 `-dev`，那个 tag 还不存在）。
- **历史**：v0.2.2 及更早按更严的旧口径发布（比完整的 `x.y.z`、忽略后缀，且带 `--strict-version` 开关），
  所以给它们用的 JSON 要写 `0.2.2` 这样的完整版本号；**v0.3.0 起**才按 `x.y` 比较、且没有 `--strict-version`。
  - 0.2 → 0.3 是 MINOR 升级（也是新口径的第一次发布）：JSON 的 `arena_version` 要同步成 `0.3.0`（或只写 `0.3`）。
    v0.3.x 读不了 `0.2.x` 的 JSON（`x.y` 不同）；v0.2.x 的程序也读不了 `0.3.0`（旧口径要求完全相同的 `x.y.z`）。
    所以两边（server / client）的程序都升到 v0.3.x 之后再改 JSON，或者改完 JSON 立刻升程序。
  - 另外 v0.2.2 里 JSON 的 `schema` → `arena_version` 是不兼容变化，按现在的口径本应升 MINOR；
    已发布的 tag 不改，之后按现在的口径走。

## 规则

- 只从 master 打 tag；tag 只前进不复用（已推送的 tag 要改内容，只能升版本号）。
- 发版顺序不能乱：**先改示例并推送（CI 绿），再打 tag，验证通过后再升到下一个 `-dev`**——否则 Release 里的报错提示还在指旧版。
- **改了 JSON 结构就升 MINOR；只修 bug 才升 PATCH。**
- `-dev` 的版本不发布；发布候选可以用 `-rc1` 之类的后缀（此时 tag 必须是 `v` + 带后缀的 `VERSION`）。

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
