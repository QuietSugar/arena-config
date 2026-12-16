# SERVER 快速开始（跑隧道的那台机器）

> server 端负责一件事：**把目标机的 sshd 推到中转机上**，让 client 经中转机跳进来。
> 本文是 server 端**唯一需要读**的文档；client 端请看 [CLIENT.md](CLIENT.md)。
>
> 术语：**server** = 跑反向隧道的这台（**不一定等于目标机**：目标为本机时二者合一）；
> **目标机** = 被访问的那台；**中转机** = 只做转发的跳板；**client** = 沙箱里使用通道的角色。
> `target` / `transit` 只是 ssh 别名。

```
client(沙箱) ──SSH/22 ProxyJump──> 中转机 ──127.0.0.1:<remote_port>──> 目标机 sshd
                                       ▲
                              server 端执行 ssh -R 建的反向隧道
```

server 跑在**能连到目标机、也能出网到中转机 22** 的那台机器上
（目标机就是本机时 `local_target=localhost:22`；目标是局域网另一台就填 `<IP>:22`）。

---

## 0. 你要准备什么

| # | 需要 | 说明 |
|---|---|---|
| 1 | 能访问 GitHub | 装 `arena` 二进制 |
| 2 | 能出网到**中转机 22** | 建反向隧道 |
| 3 | 能连到**目标机** | `local_target` 那个地址 |
| 4 | **一份 `server.json`** | 唯一机密载体，含中转机登录与真实目标，**不要贴进对话** |

---

## 1. 三步起隧道

```bash
# ① 装 arena
curl -fsSL https://raw.githubusercontent.com/QuietSugar/arena-config/master/scripts/install-arena.sh | sh
export PATH="$HOME/bin:$PATH"

# ② 导入 server.json
arena import-server --from-json /path/to/server.json

# ③ 起隧道并确认
arena server tunnel start
arena server tunnel status     # 期望 running (127.0.0.1:<port> -> <local_target>)
```

> **JSON 与程序版本匹配**：`server.json` 里的 `"arena_version"` 与 `arena version` 的输出只比主.次版本（`x.y`）：
> `0.2.2` 与 `0.2.3-dev`、`0.2.9` 互通，`0.2.x` 与 `0.3.x` 不通（补丁号和 `-dev` 后缀不参与；没有"完全一致"开关），
> 不匹配导入会直接拒绝（"版本不匹配"）。

启动时会提示 `client.json 的 target.port 必须等于 <port>` —— 这是**唯一需要和 client 对齐的值**。

> **导入不会覆盖你 `~/.ssh` 里已有的东西**：先打印写盘计划，同名但内容不同的密钥会整个拒绝
> （推荐把 JSON 里的密钥取名 `arena_*` / `*_arena`；确认可替换再加 `--force`，旧文件先备份）；
> `server-config` 只写 arena 受管区块，`known_hosts.server` 只增改自己的那一条。规则见 [docs/ssh-ownership.md](docs/ssh-ownership.md)。

---

## 2. 让它常驻（推荐 systemd）

```ini
# ~/.config/systemd/user/arena-tunnel.service
[Unit]
Description=arena 反向隧道（server 端）
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%h/bin/arena server tunnel run
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now arena-tunnel
systemctl --user status arena-tunnel
loginctl enable-linger "$USER"     # 不登录也常驻
```

**交给 systemd 管时不要再用 `arena server tunnel start`**（会重复起、抢端口）。

### 关机不会留残留

`ExecStop` 会在关机/注销前排空隧道：有 control socket 时发 `-O exit`，
否则给 ssh 进程发 TERM（ssh 会先发断连通知）。中转机的 sshd 收到后立即回收会话、释放端口。

> 没有 `ExecStop` 时，本机若"断网式"关机，中转机收不到断连，sshd 会把端口留成
> `CLOSE-WAIT` 的孤儿 —— 下次开机**永远绑不上**（`remote port forwarding failed for listen port …`）。

### 中转机侧的一次性配置（关键）

**客户端侧做不了这件事**：本机断网后心跳发不出去，中转机必须**自己**发现客户端已死。
在中转机 `/etc/ssh/sshd_config` 加 2 行（在第一个 `Match` 之前）：

```sshconfig
ClientAliveInterval 15     # 每 15 秒探测一次客户端
ClientAliveCountMax 3       # 连续 3 次无响应（≈45 秒）→ 回收该会话、释放 remote_port
```

```bash
sudo sshd -t && sudo systemctl reload sshd    # reload（非 restart）：平滑生效
sudo sshd -T | grep -i clientalive            # 期望 15 / 3
```

> 该配置只对**新连接**生效；正在运行的旧会话仍按旧参数。已存在的孤儿需要 `kill <那个 sshd pid>` 一次。
> 默认值 `ClientAliveInterval 0` = **永不探测**，这正是孤儿会话长期占着端口的根因。

**已验证（2026-12-15）**：本机 `iptables DROP` 到中转机 55 秒（无 FIN）后撤除
→ 中转机 sshd 自动回收会话（2224 释放）→ 本机 `run` 10 秒内重连成功。
之前没有这两行时，同样的操作会留下孤儿、`run` 重试 878 次仍不通，必须人工 kill。

> ⚠️ 仍是极端情况：**强制断电/内核崩溃**时两边都跑不了代码，只能等 sshd 的 TCP keepalive 超时。
> 有效性需长期观察：偶发残留时先看 `sshd -T | grep clientalive` 是否仍为 15/3。

### 为什么会出现孤儿，以及能自愈到什么程度

**根因**：`ssh -R` 的端口是**中转机上的 sshd 进程**持有的。本机进程如果没走到
"主动断开"（断网、Wi-Fi 切换、OOM、强制断电），中转机 sshd 只能自己发现"对端没了"。

**本机能做的（都已内置，不需要改中转机）**：

| 手段 | 效果 |
|---|---|
| `ServerAliveInterval=10` + `ServerAliveCountMax=3` + `TCPKeepAlive=yes` | 网络抖动/断网时，**30 秒内**本机 ssh 就判定断线并退出、发断连，中转机立即释放端口 |
| systemd `ExecStop=arena server shutdown` | 正常关机/注销/停服务时主动断连 |
| `run` 退出码 3 + `RestartPreventExitStatus=3` | 端口被占时不无限重启，日志写明处理办法 |

**终止顺序是重点**：`stop` / `shutdown` 都**先发 `-O cancel -R <host:port:target>`**
（SSH 协议层的 `cancel-tcpip-forward`，让中转机立刻放开端口），**再** `-O exit` 关连接。
反过来先杀进程就会留下孤儿 —— 之前的残留都是这个顺序导致的。

**协议层清理**：`arena server close` 可借一条临时控制连接，按"与 `-R` 完全相同的参数"
发 `-O cancel`。cancel 只撤销**本连接自己申请的**转发，不会误伤别人的端口。

**仍无法自愈的场景**：本机被强制断电 / 内核崩溃，任何用户态代码都跑不了。那种情况只能等
中转机 sshd 自己超时，或人工清理（这也是唯一需要动中转机的情形）。

> 判断是否属于这个场景：`arena server tunnel run` 会打印
> `端口 <p> 在中转机上已被占用 —— 多半是上一次会话的孤儿` 并给出在中转机上的只读排查命令。
需要时用 `systemctl --user restart arena-tunnel`。

---

## 3. 无 arena 二进制的备用方式

`scripts/tunnel-reverse.sh` 保留为纯 shell 路径，能直接读 `~/.arena-secrets/server.env`：

```bash
bash scripts/tunnel-reverse.sh start|stop|restart|status|config
ARENA_TUNNEL_ENV=/path/to/tunnel.env bash scripts/tunnel-reverse.sh start   # 手写配置
```

两条路管同一条隧道时**只保留一个**（PID 文件相同，会互相抢）。

---

## 4. 诊断

```bash
arena server tunnel status        # 用 ControlMaster socket 问"这条连接还活着吗"
arena server doctor               # 本地判断：隧道健康 / 疑似假死
```

隧道身份是 **ControlMaster socket**（`~/.cache/arena/tunnel-<port>.sock`），不是 PID 文件：

| 操作 | 实际执行 |
|---|---|
| `start` | `ssh -M -S <sock> -fN -R 127.0.0.1:<port>:<target> …`（ssh 自己后台化） |
| `status` | `ssh -S <sock> -O check <transit>`（带 3s 超时；无应答 = 假死） |
| `stop` | `ssh -S <sock> -O exit <transit>`；无应答则 SIGTERM → SIGKILL 兜底 |
| `run` | 前台常驻（systemd 用；同样带 `-M -S`，所以 `status` 也能识别） |

好处：不用猜 PID、不会误杀、能在假死时给出明确判断；同一条隧道重复 `start` 天然幂等。

`arena server doctor` 只用 `-O check` 判断隧道本身：
- `Master running (pid=…)` → 隧道健康
- 进程在但无应答 → **疑似假死**，建议 `arena server tunnel restart`
- 没有隧道 → 建议先 `start`

`doctor` **不会**在中转机上执行任何命令；它会打印要看的命令，由 agent 自己 ssh 进去只读查看。

`doctor` 只跑白名单只读命令，绝不改中转机：

- `systemctl is-active sshd`
- `ss -ltn | grep :<remote_port>`（端口在不在听）
- `ss -tn | grep -c :<remote_port>`（有没有实际连接）

### 中转机怎么查（agent 手工只读）

程序**不**在中转机上执行命令。需要看中转机侧时，由**agent 自己** ssh 进去只读查看：

```bash
ssh -F ~/.ssh/server-config transit 'uptime; systemctl is-active sshd'
ssh -F ~/.ssh/server-config transit 'ss -ltn | grep :2224; ss -tn | grep -c :2224'
```

允许：`cat` / `ls` / `ss` / `uptime` / `df` / `journalctl -n` 这类只读查看。
禁止：改配置、重启服务、装东西、做端口扫描、把文件拷回。

---

## 5. 排障顺序

```bash
arena server tunnel status      # 1. 本机隧道在不在
tail -20 ~/.cache/arena/log/tunnel-*.log   # 2. ssh 自己说了什么
arena server doctor             # 3. 隧道是否假死（本地判断）
arena server tunnel restart     # 4. 依次试重启
```

常见现象：

| 现象 | 含义 |
|---|---|
| `remote port forwarding failed for listen port <p>` | 中转机上 `<p>` 已被占（可能上一轮会话没断干净） |
| `Permission denied (publickey)` | 中转机认证失败（`server.json` 的 transit.key 或中转机 authorized_keys） |
| `Connection refused` / 超时 | 出网 22 不通，或中转机不可达 |
| `status` 报 `stopped` 但进程还在 | 用 `arena server tunnel stop` 清掉（会一并收尾进程表里的残留） |
| 隧道"活着"但 `arena check` 连不上 | 先看目标机本身在不在（`ping` / `ssh <target>`）；目标机离线时隧道再正常也没用 |

---

## 6. 安全边界

- **中转机只做转发**：不装软件、不改配置、不跑业务。程序不在上面执行命令；只在 agent 交互式只读排查时登录。
- **server.json 是明文**：权限 600，不要贴进对话、不要进公开仓（放私有仓）。
- **真实目标机地址只在 server 端**：`forward.local_target`；client.json 里永远看不到。
- **端口的权威在 server**：`forward.remote_port` 改了必须同步让 client 改 `target.port`。
