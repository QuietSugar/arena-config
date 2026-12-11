# 版本发布流程

推 tag 即发布：`release.yml`（GitHub Actions + GoReleaser）自动构建四平台二进制、
算出 `checksums.txt`、创建 Release。**无需本地构建或手工上传资产。**

## 发版清单

1. **确认 master 就绪**：CI 是绿的，代码是自洽的。
2. **改默认版本号（最容易漏的一步）**：仓库里有三处写给"自动解析失败的人"看的
   硬编码示例，发版时必须改成新 tag：
   - `scripts/install-arena.sh` 头部注释的 `ARENA_VERSION` 示例（约第 8 行）
   - `scripts/install-arena.sh` 解析失败报错里的提示（`ARENA_VERSION=vX.Y.Z ...`）
   - `USAGE.md` 安装一节里的 `ARENA_VERSION=vX.Y.Z` 示例
3. 提交并推送 master。
4. 打 tag 并推送（tag 带 `v` 前缀）：

   ```bash
   git tag v0.2.0
   git push origin v0.2.0
   ```

5. 等 Actions 跑完后验证（**别只信 Release 页面**——资产齐全不等于用户装得上；
   `release.yml` 构建完会用 `workflow_call` 直接调 `release-smoke.yml`，
   在 ubuntu 的干净 runner 上真的装一次；也可手动：
   `gh workflow run release-smoke.yml -f tag=v0.2.0`）：
   - Release 页面资产齐全：`arena_0.2.0_{linux,darwin}_{amd64,arm64}.tar.gz` + `checksums.txt`
   - 匿名走一遍真实安装路径（装到临时目录，别覆盖 `~/bin/arena`）：

     ```bash
     curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh \
       | ARENA_INSTALL_DIR="$(mktemp -d)" sh
     ```

   - `arena --version` 应输出新版本号。

## 版本号从哪来

- 二进制里的版本**不用手改**：`main.go` 的 `var version = "dev"` 由 GoReleaser
  构建时注入（`.goreleaser.yaml` 的 `-X main.version={{ .Version }}`），
  `.Version` 取自 tag（去掉 `v`），所以 `v0.2.0` 的 `--version` 输出是 `arena 0.2.0`。
- 需要手改的永远只有上一步列出的**文档/脚本示例**，它们存在的意义是：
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
