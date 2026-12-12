# CLIENT 快速开始（沙箱侧）

> 目标：**一个链接 + 一份 `client.json`** 就能开始干活。
> 本文是 client 端**唯一需要读**的文档；server 端请看 [SERVER.md](SERVER.md)。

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

固定版本：`ARENA_VERSION=v0.2.0 curl -fsSL ... | sh`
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
| `banner exchange` 超时 / `kex_exchange_identification` | 反向隧道断了 | **把原话交给用户**，让他到 server 端跑 `arena server tunnel restart`。隧道参数是 server 的职责，client 不碰 |
| `channel 0: open failed: connect failed: Connection refused` | 同上（隧道没在听） | 同上 |
| `Permission denied (publickey)` | 隧道通了，认证失败 | 私钥不完整或权限过宽 → 重新 `arena import-client`；仍失败让用户查 authorized_keys |
| `REMOTE HOST IDENTIFICATION HAS CHANGED` | 主机指纹变了 | **停下问用户**，绝不 `ssh-keygen -R`，也不要关严格校验 |
| `Could not resolve hostname` | 环境没导入 | 先 `arena import-client` |

---

## 4. 安全边界（client 侧）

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

## 6. 补装 rsync（`arena sync` 需要）

先跑 `arena bootstrap` —— 它会自动尝试安装。**沙箱不一定有 apt**，自动装失败时按实际系统手装：

```bash
# 先看是什么系统 / 有什么包管理器
cat /etc/os-release; command -v apt-get dnf yum apk zypper pacman brew

# Debian / Ubuntu / 银河麒麟 / 统信
apt-get update && apt-get install -y rsync

# Fedora / RHEL / CentOS 8+ / Rocky / Alma / openEuler / 麒麟 V10
dnf install -y rsync            # 老一些的用 yum install -y rsync

# Alpine
apk add rsync

# openSUSE / SLES
zypper install -y rsync

# Arch
pacman -S --noconfirm rsync

# macOS
brew install rsync

# 无 root / 无包管理器：确认没有 rsync 后，问用户要一个可执行文件放进 ~/bin
# （静态二进制来源不固定；不要盲信第三方链接，让用户提供可信来源）
command -v rsync || echo "缺 rsync：请用户提供静态可执行文件，或给可用的安装方式"
```

验证：`rsync --version | head -1`。

> ⚠️ **目标机也要装**，否则 `arena sync` 会报 `rsync: command not found`。
> 目标机上装完再回到本机跑 `arena sync status <路径>` 确认。

---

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
  - arena sync 需要 rsync（本机+目标机两端）；缺了先 arena bootstrap，
    失败就按系统手装（apt/dnf/yum/apk/zypper/pacman/brew，见 CLIENT.md 第 6 节）
```
