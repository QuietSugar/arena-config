# USAGE —— arena 完整手册

> **只想要最短路径？**
> - client 端（沙箱、要连目标机干活）：看 **[CLIENT.md](CLIENT.md)**
> - server 端（跑隧道的那台）：看 **[SERVER.md](SERVER.md)**
>
> 本文是两者的合集与进阶内容（备份恢复、排障细节、安全纪律）。

> 给人也给 agent：只看这篇就能把环境跑起来、把日常工作做完。
> 每条命令都遵循同一契约：**退出码 0 = 成功 / 1 = 业务失败 / 2 = 用法错误**，
> 全部支持 `--json` 结构化输出（供程序消费）。想改代码请看 [AGENTS.md](AGENTS.md)。

> **角色约定（先认清你是谁）**：如果你当前是**使用者**——只把这套工具当工具用——
> 那么对仓库**只读不改**：可以查看任何文件来理解它的行为，但**不要修改源码**；
> 只用构建好的二进制，**不本地构建**；源码仅作问题排查时的参考。
> 只有明确承担**维护者**角色时，才动手改代码（规矩见 [AGENTS.md](AGENTS.md)）。
>
> **发现问题和改进诉求（文档链接失效、命令报错、行为与文档不符、想要的能力）**：
> **提醒用户**即可，一两句话写清现象与期望。不要自行提交到 GitHub Issues
> （本环境没有可用的 GitHub 凭据）。

## 1. 安装 arena

空沙箱唯一要做的预置（需要能访问 GitHub）：

```bash
curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh | sh
```

- 装到 `~/bin/arena`（跨沙箱快照保留），自动完成 sha256 校验
- 本仓库为**公开仓**，匿名下载即可；若你 fork 成了私有部署，给脚本一个有读权限的
  token（`export GITHUB_TOKEN=<有读权限的 token>`）即可
- 指定版本：`ARENA_VERSION=v0.3.0`；指定目录：`ARENA_INSTALL_DIR=...`
- 无 Release 时（开发期）：克隆仓库后 `go build -o bin/arena ./cmd/arena`

## 2. 第一次使用

**先认清你的角色**——两端各有一份配置，互不复用（各有独立文档：[CLIENT.md](CLIENT.md) / [SERVER.md](SERVER.md)）：

| 角色 | 在哪台机器 | 命令 | 需要什么 | 专文 |
|---|---|---|---|---|
| **server** | 能连到目标机、也能出网到中转机 22 的那台 | `arena import-server` | `server.json`（中转机登录 + 真实转发目标 + 权威端口） | [SERVER.md](SERVER.md) |
| **client** | 沙箱 | `arena import-client` | `client.json`（目标入口永远是 127.0.0.1:端口） | [CLIENT.md](CLIENT.md) |

```bash
# client（沙箱里）
arena import-client --from-json /path/to/client.json   # 或 --from-stdin
arena env                                               # 环境概况（不输出任何机密内容）
arena check

# server（跑隧道的那台）
arena import-server --from-json /path/to/server.json
arena server tunnel start      # start|stop|restart|status|run
arena server doctor            # 隧道健康 / 疑似假死（本地判断，不碰中转机）
```

> - **client 看不到隧道内部**：client.json 的 `target.hostname` 必须是 `127.0.0.1`，
>   真实目标机地址只存在于 server.json —— 解析层会直接拒绝非环回值。
> - **端口由 server 决定**：`server.json.forward.remote_port` ↔ `client.json.target.port`。
> - 从老的单份 `secrets.json` 迁移：`bash scripts/migrate-role-secrets.sh <旧文件> <输出目录>`。
> - sync 省略远端路径时默认落到 `/tmp/arena`（安全默认，`--delete` 也只动这里）。

导入会做：校验 JSON 并解码密钥（含配对校验）→ 打印**写盘计划**（有冲突则整体不写）→
落密钥 → 把 ssh 配置写进 arena 受管区块 → 把主机公钥合并进 known_hosts →
写派生配置 → 启用 pre-commit 钩子 → 自安装到 `~/bin`。

**arena 只维护 `~/.ssh` 里自己的那一份**：你已有的同名密钥、你自己的 Host 段、你信任的主机一律不动。
遇到「同名但内容不同」的密钥，整个导入会拒绝；推荐在 JSON 里把密钥取名 `arena_*` / `*_arena`
（如 `id_ed25519_arena`），确认旧文件可以被替换时才加 `--force`（旧文件先备份）。
规则全文：[docs/ssh-ownership.md](docs/ssh-ownership.md)。

### JSON 里的版本字段 `arena_version`

`server.json` / `client.json` 顶层只保留**一个**版本字段（没有 `schema`）：

```json
{ "arena_version": "0.3.0", ... }
```

- 导入时**先比对**它与程序版本（`arena version` 的输出，不含 `arena ` 前缀）。**只比 `MAJOR.MINOR`（前两段 `x.y`）**，
  补丁号（第三段）和 `-dev` 之类的后缀都不参与比较：

  | JSON 的 `arena_version` | 程序版本 | 结果 |
  |---|---|---|
  | `0.2.2` | `0.2.3-dev` | ✅ |
  | `0.2.2` | `0.2.9` | ✅ |
  | `0.2` | `0.2.9` | ✅（JSON 里只写 `x.y` 也行） |
  | `0.2.2` | `0.3.0` | ❌ `版本不匹配`（JSON 比程序旧） |
  | `0.3.0` | `0.2.9` | ❌ `版本不匹配`（JSON 比程序新） |
  | `0.2.9` | `0.3.1-dev` | ❌ `版本不匹配`（`-dev` 不参与匹配，救不了） |

- 缺失、`x.y` 不一致、或还留着旧的 `schema` 字段，都直接拒绝（`版本不匹配`），一个文件都不写；arena 不会自动改写 JSON。
  没有"要求完全一致"的开关（`--strict-version` 已移除）。
- **什么时候要改 JSON**（版本号 `x.y.z`）：
  - 补丁号 `z`：修 bug / 小改，不破坏兼容 → 只升这里，**JSON 不用动**；
  - 次版本 `y`：JSON 结构或行为有**不兼容**的变化 → 升这里，**JSON 的 `arena_version` 要同步到新的 `x.y`**；
  - 主版本 `x`：0.x 阶段暂不涉及。
- `-dev` 只是展示标记（"开发中、没发布"）：`arena version` 原样输出（如 `0.2.3-dev`），
  `arena version --json` 的 `release_build` 字段区分发布构建与本地构建；它不参与版本匹配。
- 跨 `x.y` 升级程序（如 0.2.x → 0.3.x）之前，先让 JSON 的提供者把 `arena_version` 同步成新的 `x.y`，
  否则新版装好了却导不进环境（流程见 [docs/release.md](docs/release.md)）。
- **从旧格式迁移**（只有 `"schema": "arena-client/1"` 的 JSON）：删掉 `schema` 那一行，
  加上 `"arena_version": "<arena version 的输出>"`。两个版本之间 JSON 结构有变化时，发版说明会写明。
- 看自己程序的版本：`arena version`（或 `arena --version`）。
在仓库目录里跑还会渲染出 `AGENTS.local.md`（环境专属规则）。

### 从旧格式迁移（自定义 alias → 固定 target / transit / github）

**本工具不兼容旧版 JSON，也不做自动改写**：导入采用**严格模式**——只要出现当前 schema
不认识的字段（自定义别名、已退役的 `wstunnel` / `sync_alias`、拼错的字段名），
就直接报错退出（退出码 1），不会落盘半套环境。报错会逐条指出字段与改法：

```
[FAIL] json 含当前 schema 不认识的字段（本工具不兼容旧格式，也不做自动改写）：
  tooling.sync_alias —— 不是当前 schema 的字段；单目标化后别名固定为 target，删掉这一行即可
  wstunnel —— 不是当前 schema 的字段；wss/443 主通道已移除，整段删掉即可
```

需要的自由备注可以放进顶层 `"annotations": { ... }`（无任何语义，工具不读）。
确实要临时放行（例如 JSON 还有别的工具在用）时：`ARENA_IMPORT_STRICT=0 arena import-client ...`，
它会先打一行 WARN 说明放宽了校验——这只是逃生门，不是默认行为。

常见改法：

| 旧写法 | 改成 | 说明 |
|---|---|---|
| `host_keys[].alias`: 自定义名（如 `my-vm`） | `"alias": "target"` | 别名只认 `target` / `transit` / `github` |
| `hosts.target` / `host_keys` 里区分多台机器 | 目标机条目可加 `"hostname"` / `"port"` | 用它们指向另一台机器（同机多隧道时钉扎不同指纹） |
| `hosts.<自定义>.key`: 不存在的密钥名 | 与本文件 `ssh_keys[].name` 完全一致 | 写错以前只会在 `ssh` 时报 `identity file not accessible` |

改完重新 `arena import-client` 即可（重复导入是幂等的：arena 自己的那份被更新，你的内容不动）。
仍然不通就按[下一节](#4-连不上时怎么办)读 ssh 原文。

```bash
arena check     # 期望：[OK] 可达：<主机名> <用户>
```

## 3. 日常速查

### 快照恢复急救

如果 `~/bin/arena` 文件还在，但快照恢复后执行位被剥掉（例如变成 `0644`），
运行它会在**本地启动阶段**报 `Permission denied`。此时连 `arena bootstrap`
和 `arena bootstrap --help` 也无法启动，不能指望二进制先运行再修复自己。

**标准首步：先由系统 shell 恢复 arena 的执行位，成功后再启动 bootstrap。**
默认安装位置直接执行：

```sh
chmod 755 "$HOME/bin/arena" && "$HOME/bin/arena" bootstrap
```

- 恢复执行位不依赖 arena 已可执行，也不需要 Go、下载或重装。使用完整路径，
  即使 `~/bin` 尚未加入 `PATH` 也能启动；双引号保留路径中的空格。
- **自定义安装目录**：若安装时设置了 `ARENA_INSTALL_DIR`，将命令中两处路径
  换成实际的 arena 文件路径，并保留双引号；只修改该二进制，不要批量修改密钥权限。
- **文件确实不存在**时，这条命令会失败并停止；按[安装步骤](#1-安装-arena)重新安装，
  不要把“丢执行位”和“丢文件”混为一谈。
- `chmod` 本身不联网；后续 `bootstrap` 仍会修 git 配置/工具权限、自更新并检查目标机连通。
  可在命令末尾追加 `--no-self-update` 跳过自更新，但它**不是离线模式**。
- 这里的本地启动失败不同于 SSH 的 `Permission denied (publickey)`；后者仍按
  [SSH 排障表](#4-连不上时怎么办)处理，不要靠改二进制权限解决认证问题。

### 常用命令

| 要做什么 | 命令 |
|---|---|
| 目标机通不通 | `arena check [--json]` |
| 环境概况（无需保密） | `arena env [--json]` |
| server：起/停隧道 | `arena server tunnel start\|stop\|restart\|status` |
| server：隧道健康判断 | `arena server doctor` |
| 沙箱被回收后恢复 | [先恢复 arena 自身执行位](#快照恢复急救)，再运行 `arena bootstrap` |
| 把远端代码拉下来 | `arena sync pull [远端路径]`（省略路径默认 `/tmp/arena`） |
| 看 push 会改什么 | `arena sync diff [远端路径]`（**push 前必看**） |
| 推回去 | `arena sync push [远端路径]` |
| 在远端跑本地脚本 | `arena sync run ./script.sh [参数...]`（免引号地狱，推荐） |
| 远端执行一条命令 | `arena sync ssh '<命令>'` |
| 两端文件对比 | `arena sync status [远端路径]` |
| 提交/推送前审计 | `arena scan [--remote]`（工作区+全历史+悬空对象查机密；amend/rebase 过的历史不再误报） |
| 看网络通不通外网 | `arena probe [--json]` |
| 看程序版本（JSON 的 `arena_version` 该写什么） | `arena version [--json]`（同 `arena --version`） |
| 查看任何命令用法 | `arena <命令> --help` |

改代码的固定循环（顺序不能乱）：

```bash
arena sync pull <路径>     # 1. 先拉
#   2. 本地改
arena sync diff <路径>     # 3. 干跑确认
arena sync push <路径>     # 4. 推回
arena sync ssh 'cd <路径> && <验证命令>'   # 5. 远端验证
```

注意：`push` 默认不删远端文件；镜像式同步要显式 `push --delete`，且务必先 `diff`。
远端跑过构建之后（会自动重写 option/session/build 等文件），**必须先 pull 再改**。

## 4. 连不上时怎么办

`arena check` 只如实转述 ssh 的报错，并对照下表给出处置——**不要自己改 ssh
选项、换端口、找别的路径**，修好后再重试：

| ssh 报错 | 含义 | 给谁修 |
|---|---|---|
| `banner exchange` 超时 / `kex_exchange_identification` / `Connection closed` | 反向隧道断了 | 内网机器执行 `bash scripts/tunnel-reverse.sh start`（真实值自动读同目录 `tunnel.env`，模板在私有仓；也可 `ARENA_TUNNEL_ENV=...` 指定） |
| `channel 0: open failed: connect failed: Connection refused` | 同上，反向隧道没在监听 | 同上：`bash scripts/tunnel-reverse.sh start` |
| `Permission denied (publickey)` | 通道通，认证失败 | 查私钥是否完整 / 服务端 authorized_keys |
| `REMOTE HOST IDENTIFICATION HAS CHANGED` | 主机指纹变了 | **停下来问目标机管理员**（可能重装，也可能被中间人），绝不 `ssh-keygen -R` |
| `Could not resolve hostname` | 环境没导入 | 先 `arena import-client`（client 端）/ `arena import-server`（server 端） |

使用纪律（任何时候都成立）：

- 中转机是 TRANSIT ONLY：只让流量经 `ssh <目标别名>` 穿过，不登录、不探测、不在上面排查。
- `arena sync` 写远端走 rsync/脚本上传，**不要**用 ssh 重定向写文件（嵌套引号必翻车）。
- `arena sync` 需要 **rsync，且本机与目标机两端都要有**。缺了先 `arena bootstrap`（自动装）；
  **没有 root/sudo 也能装**：下载发行版官方包、只解出 `usr/bin/rsync` 放进 `~/bin`，
  见 [CLIENT.md](CLIENT.md#6-补装-rsyncarena-sync-需要不需要-root)。
- 机密只走 `server.json` / `client.json` → `arena import-server` / `import-client` 一条路；怀疑泄漏立刻 `arena scan` 并见
  [docs/secrets-handling.md](docs/secrets-handling.md)。

## 5. 其他场景

- **换 json（轮换密钥/换环境）**：直接重新 `arena import-server` / `import-client`，幂等更新 arena 自己的派生文件。
  密钥内容变了（同名但不同）会被**拒绝**，不会悄悄覆盖：换一个 `arena_*` / `*_arena` 名字，或确认后加 `--force`（旧文件先备份）。
  **client 端换了目标（重新 import 另一份 client.json）时**，先 `ssh -O exit target` 或删掉
  `~/.ssh/cm/*.sock`：ControlPath 按别名 `target` 生成，旧 ControlMaster 会把连接复用到旧目标。
- **known_hosts 里多出几条非 ed25519 的条目**：正常，不是指纹变了。json 只钉扎
  ed25519 一把；若你环境的 ssh 配置启用了 `UpdateHostKeys`，连接成功后 OpenSSH 会让服务端
  用已信任的密钥跨签证明其他类型密钥（ecdsa/rsa 等）再学入文件。严格校验仍锚在钉扎的
  ed25519 上，学入的条目删不得也用不着 `ssh-keygen -R`。
- **目标机会不会堆积很多沙箱残留**：不会，所以没有提供清理命令。实测足迹：
  每个**不同密钥**环境只在目标机 `~/.ssh/authorized_keys` 加一行（约 128 B，
  1000 个不同环境也才 ~125 KB；克隆沙箱共用同一密钥对则一行不加）；
  `sync run` 的临时脚本结束自清，ssh 中断漏掉的也在 /tmp 里随重启清除；
  连接日志由系统 logrotate/journald 轮转封顶。
  唯一会长期增长的是 authorized_keys 里的**死环境陈旧公钥**——那是凭证卫生问题
  而非磁盘问题：退役某个环境时，由目标机管理员手工删掉对应公钥行，
  工具和 agent 都不要代劳（除非管理员明确要求）。
- **想知道 JSON 各字段含义**：`arena import-client --print-schema` / `arena import-server --print-schema`。
- **离线/内网环境**：本工具假定 GitHub 可达（下载二进制与 Release 更新）；不具备时
  改为在联网机器构建好二进制后拷贝进来。
- **开发/贡献**：见 [AGENTS.md](AGENTS.md)；产品能力介绍见 [README.md](README.md)。
