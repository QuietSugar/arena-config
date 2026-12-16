# CLIENT 快速开始（沙箱侧）

> 目标：**一个链接 + 一份 `client.json`** 就能开始干活。
> 本文是 client 端**唯一需要读**的文档；server 端请看 [SERVER.md](SERVER.md)。
>
> 术语：**client** = 沙箱里这个角色（沙箱是它所在的环境）；**server** = 跑隧道的那台机器；
> **目标机** = 你要连的那台；**中转机** = 只做转发的跳板。`target` / `transit` 只是 ssh 别名。

---

## 0. 你要准备什么

| # | 需要 | 说明 |
|---|---|---|
| 1 | 能访问 GitHub | 只为装 `arena` 二进制（Release + sha256 校验，匿名即可） |
| 2 | **出网 22** | 到中转机 22（ProxyJump 必需）——不能出 22 的环境不可用 |
| 3 | **一份 `client.json`** | 唯一机密载体，由供方单独交付，**不要贴进对话/工单** |

**不需要**：git clone、Go、目标机地址、隧道参数、server 端任何凭据。

> `arena sync`（同步代码）需要 **rsync**，且**本机与目标机两端都要有**。
> 只是 `ssh target` / `arena check` 的话不需要。装法见第 7 节。

---

## 1. 三步起环境

```bash
# ① 装 arena（唯一预置；装到 ~/bin，跨快照保留）
curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh | sh
export PATH="$HOME/bin:$PATH"

# ② 导入 client.json（两种方式，任选）
arena import-client --from-json /path/to/client.json
#   或：cat client.json | arena import-client --from-stdin

# ③ 一条命令确认就绪
arena check      # 期望：[OK] 可达：<目标机> <用户>
```

固定版本：`ARENA_VERSION=v0.3.0 curl -fsSL ... | sh`
> **JSON 与程序版本匹配**：`client.json` 里的 `"arena_version"` 与 `arena version` 的输出只比主.次版本（`x.y`）：
> `0.2.2` 与 `0.2.3-dev`、`0.2.9` 互通，`0.2.x` 与 `0.3.x` 不通（补丁号和 `-dev` 后缀不参与；没有"完全一致"开关），
> 不匹配导入会直接拒绝（"版本不匹配"）；看版本：`arena version`。
指定目录：`ARENA_INSTALL_DIR=...`

> 若 `arena` 报 `Permission denied`（快照恢复后执行位被剥）：
> `chmod 755 "$HOME/bin/arena" && "$HOME/bin/arena" bootstrap`

---

## 2. 日常能干什么

| 要做什么 | 命令 |
|---|---|
| 直连目标机 | `ssh target` |
| 目标机通不通 | `arena check [--json]` |
| 环境概况（不含机密） | `arena env [--json]` |
| 拉远端代码（改前先拉） | `arena sync pull <远端路径>` |

> **连接复用**：`~/.ssh/config` 里 target 已开 `ControlMaster auto`（socket 在 `~/.ssh/cm/`），
> 第一次握手后，后续 `ssh` / `arena check` / `arena sync` 都复用同一条连接，快很多；
> 空闲 10 分钟才回收。想看连接状态：`ssh -O check target`；主动释放：`ssh -O exit target`。
>
> ⚠️ **切换 client 套（重新 import 另一份 client.json）前**：别名仍是 `target`，
> ControlMaster socket（`~/.ssh/cm/target.sock`）可能还挂着旧目标的连接 → 先
> `ssh -O exit target`，或删掉 `~/.ssh/cm/*.sock`（`import-client` 目前不会自动清）。
| 看 push 会改什么（**必看**） | `arena sync diff <远端路径>` |
| 推回去 | `arena sync push <远端路径>` |
| 在远端跑本地脚本 | `arena sync run ./script.sh [参数...]` |
| 远端执行一条命令 | `arena sync ssh '<命令>'` |
| 提交前查机密 | `arena scan [--remote]` |
| 出网能力 | `arena probe [--json]` |

固定循环：`pull → 本地改 → diff → push → sync ssh 验证`。
省略远端路径时会落到安全默认 `/tmp/arena`（`--delete` 也只动这里）。
**建议每次显式传路径**，避免误伤。

---

## 3. 连不上时怎么办

`arena check` 会把 ssh 报错原文列出来，并给出"该找谁、修什么"。**不要自己改 ssh 选项、换端口、找绕路。**

| ssh 报错 | 含义 | 做法 |
|---|---|---|
| `banner exchange` 超时 / `kex_exchange_identification` | 反向隧道断了 | **把原话交给用户**，让他到 server 端跑 `arena server tunnel restart`（断网后通常会自动重连，等十几秒再试）。隧道参数是 server 的职责，client 不碰 |
| `channel 0: open failed: connect failed: Connection refused` | 同上（隧道没在听） | 同上 |
| `Permission denied (publickey)` | 隧道通了，认证失败 | 私钥不完整或权限过宽 → 重新 `arena import-client`；仍失败让用户查 authorized_keys |
| `REMOTE HOST IDENTIFICATION HAS CHANGED` | 主机指纹变了 | **停下问用户**，绝不 `ssh-keygen -R`，也不要关严格校验 |
| `Could not resolve hostname` | 环境没导入 | 先 `arena import-client` |

---

## 4. 安全边界（client 侧）

### arena 只维护 `~/.ssh` 里自己的那一份，**不会覆盖你已有的东西**

```
arena import-client  →  密钥：同名但内容不同 → 整个导入拒绝（--force 才覆盖，旧文件先备份）
                        ~/.ssh/config：只写 arena-managed 受管区块，区块外原样保留
                        ~/.ssh/known_hosts：只增改 target / transit 两条（行尾带 arena-managed 标记）
arena import-server  →  同样的规则，作用于 server-config 与 known_hosts.server（独立文件，不碰 client 的）
```

- 导入先把「写盘计划」整份打印出来（`[新建] / [更新] / [不变] / [拒绝]`）；**只要有一项冲突，一个字都不写**；
- **密钥命名**：推荐在 JSON 里把密钥取名 `arena_*` 或 `*_arena`（如 `id_ed25519_arena`，`transit.key` / `target.key` 同步改），
  永远不会撞上你自己的 `id_ed25519`；
- 其它主机、注释、空行**原样保留**；读不到既有文件时**宁可不写**，也不会整份覆盖；
- 别人已信任同一主机的**另一把**公钥 = 指纹变了：拒绝，**停下问用户**，确认 JSON 才对再 `--force`；
- `arena bootstrap` 只收紧 arena 自己的私钥权限，不碰 `~/.ssh` 里的其它文件；
- 完整规则：[docs/ssh-ownership.md](docs/ssh-ownership.md)。

- **client 不知道隧道内部**：`client.json` 的 `target.hostname` 只能是 `127.0.0.1`/`localhost`；
  真实目标机地址只存在于 server 端。解析层会直接拒绝非环回值。
- **不要读** `~/.ssh/`、`~/.arena-secrets/`（里面有私钥与明文配置）。
- **中转机是纯转发**：不登录、不探测、不在上面排查（`ssh transit` 别名只给 ProxyJump 用）。
- 需要知道"连哪、默认同步到哪"就跑 `arena env`，它**只输出非机密概况**。
- 发现问题和改进诉求：**提醒用户**即可，一两句话写清现象与期望（本环境无 GitHub 凭据，不要自行提 issue）。

---

## 5. 快照被回收之后

沙箱被平台回收会丢 `.git/config`、剥执行位、卸载软件。恢复：

```bash
chmod 755 "$HOME/bin/arena" 2>/dev/null   # 只在报 Permission denied 时需要
arena bootstrap                           # 修 git 配置/权限/工具/自更新，并检查连通
```

`bootstrap` 会顺手修正 `~/.arena-secrets`（700/600）与过宽的私钥权限。
若 `arena` 二进制本身没了，重跑第 1 步的安装命令即可。

---

## 6. 补装 rsync（`arena sync` 需要，**不需要 root**）

`arena sync` 需要 rsync，**本机与目标机两端都要有**。

> **给 agent**：这一节是你自己执行的步骤，按下面的顺序做，不要跳过、不要猜包地址。
> 核心思路：**没有 root / 没有 sudo 时，不用装系统包** —— 下载发行版官方包，
> 只解出 `usr/bin/rsync` 这一个可执行文件放进 `~/bin`，不碰系统目录。

```bash
mkdir -p "$HOME/bin"

# 先看系统（决定用哪个包）与架构
. /etc/os-release; echo "$ID $VERSION_ID $(uname -m)"

case "$(uname -m)" in x86_64) A=amd64 ;; aarch64) A=arm64 ;; *) A=$(uname -m) ;; esac

# ① Ubuntu / Debian（换 $REL 为 22.04/24.04/bookworm 等）
BASE="https://mirrors.aliyun.com/ubuntu/pool/main/r/rsync"
curl -fsSL "$BASE/" | grep -oE "rsync_[0-9.a-z+~-]+_${A}\.deb" | sort -u | tail -1 > /tmp/rsync.pkg
(cd /tmp && curl -fsSLO "$BASE/$(cat /tmp/rsync.pkg)" && ar x "$(cat /tmp/rsync.pkg)" data.tar.* && \
  tar xf data.tar.* ./usr/bin/rsync && install -m 755 ./usr/bin/rsync "$HOME/bin/rsync")

# ② 其它发行版：从官方镜像下 .rpm/.apk 再解包（同样只取可执行文件）
#    openSUSE/Fedora/RHEL : rpm2cpio rsync-*.rpm | cpio -idmv ./usr/bin/rsync
#    Alpine               : tar xzf rsync-*.apk ./usr/bin/rsync
#    Arch                 : bsdtar xf rsync-*.pkg.tar.zst usr/bin/rsync

# ③ 有 sudo 才走这条路（没有就跳过，用上面的解包法）
if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
  sudo apt-get update && sudo apt-get install -y rsync
fi
```

验证：`rsync --version | head -1`

> - 只解 `usr/bin/rsync`：不装服务、不写 `/etc`、不需要 root。
> - **目标机也一样要装**（用同样的办法）。`arena sync` 现在会先检查远端，缺了会直接告诉你。

## 7. 给 AI agent 的最小提示

```text
环境已由 arena import-client 配好。可用命令：
  ssh target
  arena check                      # 连不通先跑它，把 ssh 原文交给用户
  arena sync pull|diff|push <远端路径>
  arena sync run <本地脚本> [参数]
  arena sync ssh '<命令>'
  arena env --json                 # 概况（不含机密）
规则：
  - 远端路径尽量显式传；省略时落 /tmp/arena
  - 连不上/指纹变化：停下把原话交给人，不改 ssh 选项、不 ssh-keygen -R
  - 不要读 ~/.ssh/ 与 ~/.arena-secrets/
  - arena sync 需要 rsync（本机+目标机两端）。没有 root 也能装：
    下载发行版官方 .deb/.rpm/.apk，只解出 usr/bin/rsync 放进 ~/bin
    （具体命令见 CLIENT.md 第 6 节）
```
