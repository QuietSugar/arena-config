# AGENTS.md —— 在这个仓库里开发前先读（开发文档）

> **本文件面向开发者（大概率是 AI agent）**：仓库规则、架构、代码组织、构建验证。
> 使用手册见 [USAGE.md](USAGE.md)（安装/日常操作/排障），产品介绍见 [README.md](README.md)。
>
> **本仓库是公开仓，里面没有任何机密**（真实主机、密钥、路径前缀都不在），
> 它们只在运行时交给你的 `server.json` / `client.json` 里。
> 本文件是通用规则与项目说明；导入机密后还会渲染出 `AGENTS.local.md`
> （环境专属规则，含真实主机信息，已被 gitignore）。**两者冲突时以 `AGENTS.local.md` 为准。**

---

## 1. 项目概述

**arena-config** 是一个 Go 单二进制工具（`arena`）+ 两个零依赖 shell 底线文件：
在沙箱里安全地操作一台 NAT 后面的目标机 —— 建立连接、同步代码、跑远端脚本，
同时保证**机密永不进入这个仓库**。公开仓只含源码、模板（占位符）和文档；
所有私密值由用户在开工时提供 `client.json` / `server.json`，分别由 `arena import-client` / `arena import-server` 渲染成可用环境。

模型一句话：**目标机主动建反向隧道连到中转机，中转机只做转发，沙箱经 SSH 跳板（22）连进去。**

```
你的沙箱 ──SSH/22（ProxyJump）──> 中转机(sshd) ──> 目标机 sshd
                                             （127.0.0.1:2222 反向隧道，
                                               由目标机主动建立）
```

- **目标机**在 NAT 后面，公网无法直连；它的 `ssh -R 2222:localhost:22 root@<中转机>`
  把本机 22 端口映射为中转机上的 `127.0.0.1:2222`。
- **中转机**只做转发。我们在它上面没有任何操作权限，也不需要有 —— 其上无任何我们的组件。
- **沙箱 → 中转机需要出网 22**（ProxyJump）。不能出 22 的环境不可用本工具。

## 2. 技术栈与依赖

- **主体是 bash 脚本仓库**（救场类工具：导入、自检、同步、钩子），无 Makefile 类构建系统；
  核心操作全部在 **Go 单二进制 `arena`**（cmd/arena，子命令式），单测齐全；shell 只剩两个零依赖底线文件（pre-commit 钩子、install-arena.sh）。
- 语言：bash + **Go**（单二进制 `arena`，`cmd/arena/`）；两份 JSON 的解析/校验/渲染在
  `internal/roleconfig`，模板内嵌二进制（go:embed），空沙箱无需克隆仓库即可导入。
  Go 部分仅依赖 golang.org/x/crypto（构建期拉取，发布物为静态二进制），`go build -o bin/arena ./cmd/arena` 即可构建。
- 依赖（沙箱侧）：`bash`（pre-commit 钩子与 install-arena.sh）、`rsync`、`git`、`curl`、OpenSSH 客户端；
  arena 本体为静态 Go 二进制，无运行时依赖；
  开发/构建 Go 工具需 Go 1.23+（沙箱里通常预装，缺失时按 README「环境假设」从官方下载）。
  目标机侧无需安装任何东西；中转机侧只需标准 sshd，无任何我们的组件。
- 许可：MIT（见 `LICENSE`）。

## 3. 代码组织

| 路径 | 职责 |
|---|---|
| `scripts/install-arena.sh` | **冷启动入口**：从 GitHub Release 下载 `arena` 二进制并做 sha256 校验，装到 `~/bin` |
| `scripts/tunnel-reverse.sh` | **server 端备用**：只做 `ssh -R` 启停/看护；正式入口是 `arena server tunnel`，本脚本保留给无二进制场景 |
| `cmd/arena/` | **Go 单二进制**（构建产物 `bin/arena`，走 GitHub Release 分发）：`import` 建环境 / `bootstrap` 自检修复 / `check` 连通判定 / `scan` 泄露审计 / `probe` 出网探测 / `sync` 代码同步 / `env` 环境概况 / `version` 程序版本（`arena version [--json]`）。两个入口互不复用：`import-server`（server.json → 中转机 SSH/隧道参数/只读诊断）、`import-client`（client.json → 密钥、ssh config、known_hosts、派生配置、`AGENTS.local.md`）。`arena server tunnel start|stop|status|run` 管隧道，`arena server doctor` 做中转机只读诊断 |
| `internal/roleconfig/` | **两套互不复用的角色配置**：`ServerSecrets`(server.json) / `ClientSecrets`(client.json)，各自的解析校验、密钥配对、known_hosts 哈希（与 ssh-keygen -H 逐字节一致） |
| `arena scan` | **泄露审计**：工作区 + git 全历史 + 不可达对象 + 敏感文件名 + 提交元数据（`--remote` 顺带查远端） |
| `hooks/pre-commit` | 提交前拦截机密（敏感文件名 + 通用特征 + 本环境专属模式） |
| `cmd/arena/templates/` | 带 `{{占位符}}` 的 ssh config 与 AGENTS.local 模板（go:embed 内嵌进二进制），由 `arena import-client` 用 client.json 渲染 |
| `CLIENT.md` / `SERVER.md` | **两端各自的唯一入口文档**（使用者视角：一个链接 + 一份 json 就能开工） |
| `docs/` | `architecture.md`（链路怎么搭、怎么排障）、`file-sync-workflow.md`（rsync 工作流与踩坑）、`secrets-handling.md`（机密存取与泄漏处置） |

运行时派生文件（全部**不进仓库**，由 `.gitignore` 排除）：`AGENTS.local.md`、`server.json`、`client.json`、
`~/.arena-secrets/`（client.json、server.json、server.env、env.sh、secret-patterns）、`~/.ssh/config`、`~/.ssh/server-config`、`~/.ssh/known_hosts`、`~/.ssh/known_hosts.server`。

## 4. 开工三步

开发与使用的共同前置（完整用法与排障见 [USAGE.md](USAGE.md)）。

> **快照恢复前置**：若已安装的 arena 自身因缺执行位而报 `Permission denied`，
> 先在 shell 执行 `chmod 755 "$HOME/bin/arena"`，再运行下面的 arena 命令。
> 自定义安装目录要换成实际路径；缺执行位时 `bootstrap` 与 `--help` 都无法启动，
> 完整步骤见[快照恢复急救](USAGE.md#快照恢复急救)。

维护者每次开工先扫一眼 [Issues](https://github.com/QuietSugar/arena-config/issues)
——使用者的改进诉求可能在那边（使用者环境无 GitHub 凭据，多数会直接口头反馈）。

```bash
arena import-client --from-json /path/to/client.json   # client 端（沙箱）
arena import-server --from-json /path/to/server.json   # server 端（跑隧道的那台）
arena bootstrap                                        # 沙箱被回收过就自检修复
arena check                                            # 确认连通
```

导入后 `ssh <目标机别名>`、`arena sync` 即可用，`AGENTS.local.md` 会被渲染出来。

## 5. 硬规则

### ① 中转机是 TRANSIT ONLY（只读允许，但只能由 agent 手工执行）

**程序**不得在中转机上执行任何命令（`arena` / 脚本里不写、也不调用往中转机发命令的逻辑）。
需要看中转机状态时，**agent 自己**跑 `ssh -F ~/.ssh/server-config transit '<只读命令>'`：
允许 `cat/ls/ss/uptime/df/journalctl -n`；禁止改配置、重启服务、装软件、端口扫描、拷回文件。

**client 侧（沙箱）一律不许登录中转机**：`transit` 别名只允许被 `ProxyJump` 使用，
不读改它的文件、不做端口扫描 / 指纹探测 / `ssh-keyscan`、不在上面排查 —— 只有流量穿过。
**server 侧**可交互式只读（见上段），但同样不许改动。

### ② 目标机连不上时，只报告，不绕路

只看 ssh 自己的报错，把原文交给用户，并给出对应处置（具体命令见 `AGENTS.local.md`）：

| ssh 报错 | 含义 |
|---|---|
| `banner exchange` 超时 / `kex_exchange_identification` | 反向隧道断了，需要用户在内网机器重建（`ssh -R <hosts.target.port>:localhost:22 root@<中转机>` —— **端口必须取配置里的实际值**，不是固定 2222） |
| `channel 0: open failed: connect failed: Connection refused` | 同上，反向隧道没在监听 |
| `Permission denied (publickey)` | 隧道通了，是认证问题（查私钥 / authorized_keys） |
| `REMOTE HOST IDENTIFICATION HAS CHANGED` | 主机指纹变了 → **停下问用户**，绝不 `ssh-keygen -R` |

**不要**为了让命令跑通去改 ssh 选项、换端口、找别的路径。等用户修好，然后重试。

### ③ 主机指纹

`known_hosts` 由 `arena import-client` 从 client.json 里的主机**公钥**生成（主机名哈希），
`StrictHostKeyChecking yes` 一直开着。指纹变了 = 要么对方重装，要么有人在中间。
**停下，报告，等用户决定。** 不要 `-o StrictHostKeyChecking=no`，不要删 known_hosts。

### ③½ 双角色模型与私密数据放置

**server 端与 client 端各一份 JSON、各一个命令、各一个结构体，互不复用。**

| 角色 | 在哪台机器 | 命令 | 配置 | 知道什么 |
|---|---|---|---|---|
| **server** | 能连到目标机、也能出网到中转机的那台 | `arena import-server` / `arena server tunnel …` | `server.json` | 中转机登录、**真实转发目标** `local_target`、**权威端口** `remote_port`、可选只读诊断账号 |
| **client** | 沙箱 | `arena import-client` | `client.json` | 中转机、`target.hostname`（**必须是 127.0.0.1**）、`target.port`、两把主机公钥 |

- **client 绝不知道隧道内部**：`ParseClient` 直接拒绝非环回的 `target.hostname`；真实目标机只在 server.json。
- **端口由 server 定**：`server.json.forward.remote_port` 是权威值，`client.json.target.port` 必须与之一致。
- **混用由结构挡住**：client.json 有 `target`、server.json 有 `forward`；拿错的那份会被解析层拒绝，并点明"这是 server.json / client.json"。
- **JSON 只有一个版本字段**：`"arena_version"`（`x.y.z` 或 `x.y`，与 `arena version` 的输出同形），**没有 `schema`**。`import-server` / `import-client` 在解析之前
  先把它与程序版本（`arena version` 的输出）比对，**只比 `MAJOR.MINOR`（前两段 `x.y`）**——补丁号与 `-dev` 等后缀不参与：
  `0.2.2` 与 `0.2.3-dev`、`0.2.9` 互通，`0.2.x` 与 `0.3.x` 不通；**没有 `--strict-version`**。缺失 / `x.y` 不一致 / 还留着旧的 `schema` 一律拒绝（"版本不匹配"）。
  兼容的判别：**改了 JSON 结构（或不兼容的行为）= 不兼容 → 发版时升 MINOR 并同步私有仓 JSON 的 `arena_version`**；只修 bug 才升 PATCH，JSON 不用动。
  版本号的唯一来源是仓库根的 **`VERSION`** 文件（编译时嵌入）：master 上永远是**下一个版本的 `-dev`**（如已发布 `0.2.2` 之后是 `0.2.3-dev`），
  `-dev` 只是展示标记（本地构建不冒充已发布版本），不参与匹配；发版时定号并去掉 `-dev` → 打 tag → 立刻为下一个版本加回 `-dev`，平时的提交一律不碰；
  带 `-dev` 的 `VERSION` 发不出去（`release.yml` 拒绝）。发布构建没有后缀；发版顺序与 JSON 同步见 [docs/release.md](docs/release.md)。
- **两份配置都放私有仓** `…/data/config/arena/{server,client}.json`；公开仓只放模板。
- `arena sync` 省略远端路径时落 `/tmp/arena`（故意选 /tmp，防止 `--delete` 误伤真实目录）。
- `arena env` 只输出非机密概况（别名/默认路径/有无 GitHub）。
- 老的单份 `secrets.json` 已废弃；拆分用 `scripts/migrate-role-secrets.sh`。

### ③¾ `~/.ssh` 只维护 arena 自己的那一份（所有权规则）

`arena import-client` / `import-server` 写 `~/.ssh` 下的**任何**文件，都必须走 `cmd/arena/sshown.go`
的「先规划、再落盘」（`plan*` → `reviewPlan` → `commitPlan`），不得直接 `os.WriteFile`
（`TestImportersDoNotWriteFilesDirectly` 守着）。只增改自己负责的部分，别人的原样保留；读取失败时宁可不写。
理由：宿主机上用户手工建立的 SSH 密钥、配置、信任不能因为 arena 出问题而丢。

| 文件 | 规则 |
|---|---|
| 密钥 | 同名**不同内容** → 整个导入拒绝、一个字都不写；`--force` 才覆盖，且先备份；符号链接/目录永远拒绝；`config`、`known_hosts`、`authorized_keys` 等 ssh 保留名不得当密钥名。推荐密钥名用 `arena_*` / `*_arena` |
| `config` / `server-config` | 只写 `# >>> arena-managed` … `# <<< arena-managed` 受管区块，区块外原样保留；写前用 `ssh -G` 核对合并后的有效值 |
| `known_hosts` / `known_hosts.server` | 经 `roleconfig.MergeKnownHosts`：只增改带 `arena-managed` 标记的行（client: target/transit；server: transit）；别人对同一主机记录了另一把公钥 = 指纹变了 → 拒绝，`--force` 才替换 |
| 权限 | `arena bootstrap` 只收紧 arena 自己的私钥（按 `ssh -G` 的 IdentityFile 认），不碰 `~/.ssh` 里别的文件 |

`import-server` 另用独立文件 `server-config` / `known_hosts.server`，与 client 的完全隔离。
细则与理由见 [docs/ssh-ownership.md](docs/ssh-ownership.md)。

### ④ 代码同步用 arena sync，不要用 ssh 写文件

```bash
arena sync pull  <远端路径>    # 改文件前先拉
# 本地编辑
arena sync diff  <远端路径>    # 推送前必看
arena sync push  <远端路径>
```

直接用 ssh 往远端写文件时，嵌套引号会被本地和远端两层 shell 各解析一次，很容易出错。
详见 `docs/file-sync-workflow.md`。

### ⑤ 永远不要提交私密信息

这是公开仓。真实 IP、域名、内网段、路径前缀、任何密钥都不得进入提交。
三道防线：`.gitignore`（本环境专属文件）→ `hooks/pre-commit`（文件名 + 通用特征 +
本环境专属模式，模式串来自 `~/.arena-secrets/secret-patterns`）→ `arena scan`（含全历史）。
万一误提交：**视为已泄露**，先轮换密钥与路径前缀，再处理仓库（删分支 ≠ 删数据，
详见 `docs/secrets-handling.md`）。

## 6. 构建与验证

没有构建步骤。改动脚本后的验证方式（按顺序）：

```bash
# 1. 语法检查（仅剩的 shell 文件）
for f in scripts/*.sh hooks/pre-commit; do bash -n "$f"; done

# 1b. Go 部分：格式 / 静态检查 / 单测 / 构建
gofmt -l ./cmd ./internal            # 无输出 = 格式 OK
go vet ./... && go test ./...
go build -o bin/arena ./cmd/arena    # bin/ 已被 gitignore

# 2. 不带机密的功能自测
arena import-client --print-schema     # 应打印 client schema 说明
arena import-server --print-schema     # 应打印 server schema 说明
arena probe                             # 不需要任何私钥，可直接跑

# 3. 提交前 / 推送前必跑（全历史泄露审计，退出码 = 问题数）
arena scan
arena scan --remote            # 顺带看远端分支

# 4. 钩子生效性自查（沙箱快照会静默丢掉 .git/config → 钩子失效）
git config core.hooksPath                       # 应输出 hooks；空输出 = 没在跑，先跑 arena bootstrap
```

环境级验证需要 secrets.json 已导入：`arena bootstrap`（自检修复）、
`arena check`（连通性）、`arena sync status`（同步状态）。

## 7. 代码风格与约定

- 所有脚本是 bash，头部注释块写清**用途、用法、退出码语义**；`usage()` 从头注释提取（`sed -n ... "$0"`）。
- 严格模式：主流程脚本 `set -euo pipefail`，容错型自检脚本 `set -u`（如 hooks/pre-commit）。
- 输出统一用彩色助手函数：`ok`（绿）/ `warn`（黄）/ `bad|die`（红），消息用中文。
- 仓库内**绝不出现真实主机信息**：模板和脚本一律用 `{{占位符}}` 或从 `~/.arena-secrets/env.sh` 运行时派生
  （如 arena sync 的 `SSH_HOST` 取 `DCUPSYNC_HOST > ARENA_TARGET_ALIAS > target`）。
- `arena sync` 里的 rsync 参数（`--no-perms --no-owner --no-group --checksum`）和排除项是踩坑后的固化结论，
  改动前先读 `docs/file-sync-workflow.md` 第 2 节；`rsync -e` 里**绝不能带主机名**。
- 沙箱是会话制的，写代码时记住：只有 `$HOME`（含 `~/bin`、`~/.ssh`、`~/.arena-secrets`）跨会话保留；
  快照会丢 `.git/config`、剥离可执行位（只 `chmod +x` 即可，别误判成缺失去重装）、丢已装软件；
  不要把持久化文件放 `/usr/local/bin` 或叫 `.arena` 的目录（在平台排除名单里）。
- 提交信息用中文（参考 git log 里的既有风格）。

## 8. 文档索引

- [USAGE.md](USAGE.md) — **使用手册**（安装/导入/日常/排障；给人也给 agent）
- [README.md](README.md) — 产品介绍（作用与能力，不含开发内容）
- `docs/architecture.md` — 单通道链路的完整设计、安全性质、从零重建步骤
- `docs/file-sync-workflow.md` — arena sync 用法、rsync 参数依据、顺序陷阱、连接复用、远端 git 注意事项
- `docs/secrets-handling.md` — secrets.json 模型、三道防线、已知的坑、泄漏处置流程
- `docs/ssh-ownership.md` — **`~/.ssh` 写盘规则**（密钥不覆盖、ssh 配置受管区块、known_hosts 只增改自己的行、`--force` 语义）
- `docs/release.md` — **版本发布流程**（推 tag 自动发版；发版时必改的三处默认版本号示例）
