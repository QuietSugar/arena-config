# SERVER 快速开始（跑隧道的那台机器）

> server 端负责一件事：**把目标机的 sshd 推到中转机上**，让 client 经中转机跳进来。
> 本文是 server 端**唯一需要读**的文档；client 端请看 [CLIENT.md](CLIENT.md)。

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
| 5 | （可选）中转机上的只读诊断账号 | `server.json` 的 `diag` 块；没有也能跑隧道，只是 `doctor` 用不了 |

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

启动时会提示 `client.json 的 target.port 必须等于 <port>` —— 这是**唯一需要和 client 对齐的值**。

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
arena server doctor               # 中转机只读诊断（需 server.json 配 diag）
```

隧道身份是 **ControlMaster socket**（`~/.cache/arena/tunnel-<port>.sock`），不是 PID 文件：

| 操作 | 实际执行 |
|---|---|
| `start` | `ssh -M -S <sock> -fN -R 127.0.0.1:<port>:<target> …`（ssh 自己后台化） |
| `status` | `ssh -S <sock> -O check <transit>`（带 3s 超时；无应答 = 假死） |
| `stop` | `ssh -S <sock> -O exit <transit>`；无应答则 SIGTERM → SIGKILL 兜底 |
| `run` | 前台常驻（systemd 用；同样带 `-M -S`，所以 `status` 也能识别） |

好处：不用猜 PID、不会误杀、能在假死时给出明确判断；同一条隧道重复 `start` 天然幂等。

`arena server doctor` 会**先**用 `-O check` 判断隧道本身：
- `Master running (pid=…)` → 隧道健康，再继续诊断中转机
- 进程在但无应答 → **疑似假死**，直接建议 `arena server tunnel restart`
- 没有隧道 → 建议先 `start`

（这一步不需要 diag 账号，没配 diag 时也能用。）

`doctor` 只跑白名单只读命令，绝不改中转机：

- `systemctl is-active sshd`
- `ss -ltn | grep :<remote_port>`（端口在不在听）
- `ss -tn | grep -c :<remote_port>`（有没有实际连接）

**没配 `diag` 时**：只能看 ssh 自身的报错（`~/.cache/arena/log/tunnel-<port>.log`）。

### 中转机侧配合（由管理员一次性做好）

建议给一个大权限受限的诊断账号，在它的 `authorized_keys` 里限制命令：

```text
command="ss -ltn; systemctl is-active sshd",no-port-forwarding,no-agent-forwarding,no-pty <公钥类型> <公钥体> <注释>
```

（`<公钥类型> <公钥体>` 就是诊断账号那把公钥整行；上面的 `command=` 前缀是限制，别漏。）

然后把用户名与私钥名填进 `server.json` 的 `diag` 块，重新 `arena import-server`。

---

## 5. 排障顺序

```bash
arena server tunnel status      # 1. 本机隧道在不在
tail -20 ~/.cache/arena/log/tunnel-*.log   # 2. ssh 自己说了什么
arena server doctor             # 3. 中转机侧端口/sshd（需 diag）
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

- **中转机只做转发**：不装软件、不改配置、不跑业务；诊断也只能走 `diag` 白名单。
- **server.json 是明文**：权限 600，不要贴进对话、不要进公开仓（放私有仓）。
- **真实目标机地址只在 server 端**：`forward.local_target`；client.json 里永远看不到。
- **端口的权威在 server**：`forward.remote_port` 改了必须同步让 client 改 `target.port`。
