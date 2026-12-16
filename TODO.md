# TODO —— 当期不做、后续可能做

> 每个 Phase 开工前先扫一眼这里。做完一项勾一项。

- [x] `arena import --merge`：已被 #24 取代——导入**默认就是合并式**：`config` 只写受管区块、`known_hosts` 只增改自己的行、
  同名异内容的密钥整体拒绝（改名进 `arena_*`/`*_arena` 命名空间，或显式 `--force` 并先备份），不再有"手工挪移-拼回"。规则见 [docs/ssh-ownership.md](docs/ssh-ownership.md)
  （没有采用 `Include` 方案：受管区块直接放在 `config` 里，不要求用户改自己的 ssh 配置结构）
- [ ] `arena sync` 原生 SFTP 实现：去掉 rsync 运行时依赖（rsync 参数语义见 docs/file-sync-workflow.md 第 2 节，移植时逐条对齐）
- [ ] `arena scan` 机密熵值/相似度检测：补纯模式串匹配抓不住的漏
- [x] `arena scan` 元数据检查对 rebase 过敏：改为**提交者比作者晚 >24h（`ARENA_SCAN_METADATA_SKEW_HOURS` 可调）才算问题**；amend/rebase 的正常偏差只提示不计入退出码；时间倒流仍一律报
- [ ] 主通道（wss/443）若复活，分层诊断代码从 git 历史捞回（最后存在于 `cmd/target-check` @ 7e49aef 的父提交）
- [ ] USAGE.md「严格模式」一节（`ARENA_IMPORT_STRICT=0`、"json 含当前 schema 不认识的字段"）与代码不符：`ec07492` 加入严格解码，角色拆分（`bc027d6`）后代码里已没有，
  现在多余字段被静默忽略（`TestServerIgnoresLegacyDiag` 还依赖这一点）。二选一：恢复严格解码并补测试，或删掉这一节。（#24 实现时发现，未改动）
- [ ] `arena update` 独立子命令（当前自我更新内嵌在 `arena bootstrap` 里）
- [x] `bootstrap` 装 rsync 只认 apt-get（CI 含 macOS 的 `test (macos-latest)` 没走到这条，但真在 mac 上跑就必失败）：改为 Linux 自动挑 apt/dnf/yum/apk、macOS 走 brew，没有 sudo 时直接跑，包管理器缺失时给出可照做的安装命令（含单测）
- [x] shell-gate 增加"变量名后紧跟多字节字符"检查（v0.1.4 的 macOS 安装失败即由此引起；已用 bash 3.2 语义反例验证能抓到）
- [ ] macOS 支持（**暂缓**：非目标平台，CI 里 macOS 测试改为每周定时跑；恢复成 PR 必跑时把 `ci.yml` 的 `test-macos` 合回 matrix、`release-smoke.yml` 的矩阵加回 `macos-latest`）
- [ ] Windows 构建（**暂缓**：当前环境用不到，等有真实需求再做）：GoReleaser 加 `GOOS=windows`，install 脚本补 PowerShell 版
- [ ] secrets.json 多 profile 支持（如 prod/staging 多环境一份 JSON 切换）
- [ ] pre-commit 薄封装化：`arena scan --staged`（等 arena 二进制在各沙箱普及后再替换 bash 版钩子）
- [x] CI 增加端到端冒烟：`.github/workflows/release-smoke.yml` —— Release 发布后与手动 dispatch 时，在干净的 Linux runner 上解析 tag、断言四个资产可下载、匿名跑 `install-arena.sh`、校验 `--version` 与 `probe --json`
