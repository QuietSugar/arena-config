#!/usr/bin/env bash
# tunnel-reverse.sh —— 反向隧道守护脚本（起 / 停 / 查 / 重启 / 前台保持）
#
# 把"隧道入口"推到中转机（B）的 127.0.0.1:<REMOTE_PORT>：
#   目标机 sshd:22  ←──  B 127.0.0.1:<REMOTE_PORT>  ←──  沙箱经 ProxyJump 进来
# 脚本跑在"能连到 LOCAL_TARGET、也能出网到中转机 22"的机器上即可：
#   LOCAL_TARGET=localhost:22            → 就是本机
#   LOCAL_TARGET=<局域网主机IP>:22      → 本机替局域网里的另一台机器转发
#
# 用法（任意位置执行，脚本会自己找配置）：
#   tunnel-reverse.sh start     # 起隧道（幂等；已运行则直接成功退出）
#   tunnel-reverse.sh stop      # 停隧道（只杀验证过的自家进程，PID 复用不误杀）
#   tunnel-reverse.sh restart   # 停 + 起
#   tunnel-reverse.sh status    # running / stopped（校验进程身份，不只看 PID 文件）
#   tunnel-reverse.sh run       # 前台常驻（给 systemd/supervisor 用；退出即隧道断）
#   tunnel-reverse.sh config    # 显示生效配置（不显示密钥）
#   tunnel-reverse.sh watch start|stop|status
#                               # 看护：断了自动重连（start 时 ENABLE_WATCH=1 会自动拉起）
#
# 配置查找顺序（先找到的生效，后面的不再读）：
#   1) $ARENA_TUNNEL_ENV 指向的文件
#   2) $HOME/.config/arena/tunnel.env（本机固定配置，推荐）
#   3) 脚本同目录/tunnel.env（私有仓里随脚本一起分发时用）
#   4) 都不存在 → 用下面的默认值（B_HOST 是占位符，必须覆盖）
# 以上任意来源为"文件"时，文件必须带 fixed 值；命令行/环境变量仍可临时覆盖。
#
# 可配置项：
#   B_USER / B_HOST      中转机登录（默认 root@<中转机>）
#   REMOTE_PORT          中转机环回端口（默认 2222；同机多隧道必须错开）
#   LOCAL_TARGET         被转发目标（默认 localhost:22；转发局域网机器填 <IP>:22）
#   PIDFILE / LOGFILE    状态与日志路径（默认 $HOME/.cache/arena/tunnel-<端口>.pid
#                        与 $HOME/.cache/arena/log/tunnel-<端口>.log）
#   SSH_OPTS             追加给 ssh 的额外选项（可选）
#   ENABLE_WATCH         1 = start 后自动拉起看护进程，隧道断了自动重连（默认 0）
#   WATCH_INTERVAL       看护轮询间隔秒（默认 10）
#   HANGUP_MAX           连续多少次"进程还在但端口不通"判定为假死并重启（默认 3）
#
# 退出码：0 = 成功（含幂等命中）；1 = 失败（起不来/状态异常/stop 时停不下来）；2 = 用法错误。
set -u

usage_exit() {
  # 头部注释到 `set -u` 为止（不写死行号：注释一改，帮助就会截断或带上代码）
  sed -n "2,$(($(grep -n '^set -u' "$0" | head -1 | cut -d: -f1) - 1))p" "$0" | sed 's/^# \{0,1\}//'
  exit 2
}

# ---- 1) 读配置（只读第一个存在的） ----
TUNNEL_ENV="${ARENA_TUNNEL_ENV:-}"
if [ -n "$TUNNEL_ENV" ]; then
  [ -f "$TUNNEL_ENV" ] || { echo "ARENA_TUNNEL_ENV 指向的文件不存在：$TUNNEL_ENV" >&2; exit 1; }
else
  # 重构后 server 端的配置由 arena import-server 写到 ~/.arena-secrets/server.env；
  # 前两项保留给迁移期/手写配置。
  for cand in "$HOME/.config/arena/tunnel.env" "$(dirname "$0")/tunnel.env" \
              "$HOME/.arena-secrets/server.env"; do
    [ -f "$cand" ] && { TUNNEL_ENV="$cand"; break; }
  done
fi
if [ -n "$TUNNEL_ENV" ]; then
  # 记下命令行/环境里显式给过的值：配置文件不得覆盖它们（否则
  # `REMOTE_PORT=2210 ./tunnel-reverse.sh start` 会静默变成文件里的端口）。
  _env_B_USER="${B_USER-}"; _env_B_HOST="${B_HOST-}"
  _env_REMOTE_PORT="${REMOTE_PORT-}"; _env_LOCAL_TARGET="${LOCAL_TARGET-}"
  # shellcheck disable=SC1090
  . "$TUNNEL_ENV"
  [ -n "$_env_B_USER" ] && B_USER="$_env_B_USER"
  [ -n "$_env_B_HOST" ] && B_HOST="$_env_B_HOST"
  [ -n "$_env_REMOTE_PORT" ] && REMOTE_PORT="$_env_REMOTE_PORT"
  [ -n "$_env_LOCAL_TARGET" ] && LOCAL_TARGET="$_env_LOCAL_TARGET"
  # server.env 用的是 ARENA_SERVER_* 前缀，映射到本脚本的变量名（仍不覆盖显式环境变量）。
  [ -n "${ARENA_SERVER_TRANSIT_HOST-}" ] && [ -z "$_env_B_HOST" ] && B_HOST="$ARENA_SERVER_TRANSIT_HOST"
  [ -n "${ARENA_SERVER_TRANSIT_PORT-}" ] && [ -z "${B_PORT-}" ] && B_PORT="$ARENA_SERVER_TRANSIT_PORT"
  [ -n "${ARENA_SERVER_TRANSIT_USER-}" ] && [ -z "$_env_B_USER" ] && B_USER="$ARENA_SERVER_TRANSIT_USER"
  [ -n "${ARENA_SERVER_REMOTE_PORT-}" ] && [ -z "$_env_REMOTE_PORT" ] && REMOTE_PORT="$ARENA_SERVER_REMOTE_PORT"
  [ -n "${ARENA_SERVER_LOCAL_TARGET-}" ] && [ -z "$_env_LOCAL_TARGET" ] && LOCAL_TARGET="$ARENA_SERVER_LOCAL_TARGET"
fi

B_USER="${B_USER:-root}"
B_HOST="${B_HOST:-<中转机>}"
REMOTE_PORT="${REMOTE_PORT:-2222}"
LOCAL_TARGET="${LOCAL_TARGET:-localhost:22}"
PIDFILE="${PIDFILE:-$HOME/.cache/arena/tunnel-${REMOTE_PORT}.pid}"
LOGFILE="${LOGFILE:-$HOME/.cache/arena/log/tunnel-${REMOTE_PORT}.log}"

# 配置来源标识：stop/status 靠"同样的配置"找到同一个 PID 文件。
if [ -z "${TUNNEL_ENV}" ]; then
  CONFIG_SRC="内置默认值（未找到 tunnel.env）"
else
  CONFIG_SRC="$TUNNEL_ENV"
fi

# ---- 2) 判定进程身份 ----
# 防止 PID 复用把无辜进程当成隧道（status 误判 / stop 误杀）。判据是"命令行里
# 同时出现 -R 127.0.0.1:<端口>:<目标>" 这两个脚本自己拼出来的片段。
# Linux 读 /proc/<pid>/cmdline（NUL 分隔、最准）；macOS 没有 /proc，退回 ps。
_TARGET_PORT="${REMOTE_PORT}"
proc_cmdline() {
  local pid="$1"
  if [ -r "/proc/$pid/cmdline" ]; then
    # 交给子 shell 打开文件：进程恰好在判断与打开之间消失时，重定向失败由**子 shell**
    # 报错并被 2>/dev/null 吞掉（在当前 shell 里做重定向，`2>/dev/null` 拦不住它）。
    sh -c 'tr "\0" " " < "$1"' _ "/proc/$pid/cmdline" 2>/dev/null
  else
    ps -p "$pid" -o args= 2>/dev/null
  fi
}
is_our_tunnel() {
  local pid="$1"
  [ -n "$pid" ] || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  local cmd
  cmd="$(proc_cmdline "$pid")"
  # 可执行文件可能是 /usr/bin/ssh（setsid 直接 exec），所以按 basename 匹配。
  case "$cmd" in
    ssh\ *|*/ssh\ *) ;;   # 继续检查转发参数
    *) return 1 ;;
  esac
  case "$cmd" in
    *"-R 127.0.0.1:${_TARGET_PORT}:"*) return 0 ;;
    *) return 1 ;;
  esac
}

# arena_target_port：arena 认为 target 用的是哪个端口（ssh -G 解析 ~/.ssh/config，
# 回退到 ~/.arena-secrets/secrets.json 的 hosts.target.port）。
# 隧道端口必须与它一致，否则沙箱经 ProxyJump 会连到没人监听的入口。
arena_target_port() {
  local port
  port="$(ssh -G "${ARENA_PROBE_ALIAS:-target}" 2>/dev/null | awk 'tolower($1)=="port"{print $2; exit}')"
  if [ -n "$port" ]; then echo "$port"; return 0; fi
  local p="${HOME}/.arena-secrets/secrets.json"
  [ -r "$p" ] || return 1
  tr -d '\n' <"$p" | sed -n 's/.*"target"[^}]*"port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p'
}

# port_listening：中转机侧的 127.0.0.1:<REMOTE_PORT> 现在有没有 sshd 在听。
# 用 -W 走同一个 ProxyJump 通道发一个 ssh 级 ping：ExitOnForwardFailure 会先把
# 转发失败报出来（否则 -W 会一路跑到目标机）。成功 = 0。
port_listening() {
  local alias="${ARENA_PROBE_ALIAS:-target}" out
  out="$(ssh -o BatchMode=yes -o ConnectTimeout=8 -o ExitOnForwardFailure=yes \
        -W 127.0.0.1:1 "${alias}" true 2>&1)"
  # -W 连不上 127.0.0.1:1 是正常的（Channel open failure），但不该是"转发失败"。
  case "$out" in
    *"remote port forwarding failed"*) return 1 ;;
    *) return 0 ;;
  esac
}

current_pid() {
  [ -f "$PIDFILE" ] || return 1
  local pid
  pid="$(cat "$PIDFILE" 2>/dev/null)"
  is_our_tunnel "$pid" && { echo "$pid"; return 0; }
  rm -f "$PIDFILE"   # 残留 PID 文件，清理掉
  return 1
}

# ssh 的可执行路径（`exec` 成 ssh 时要绝对路径，否则会被当成外部命令查找失败）。
SSH_BIN="$(command -v ssh 2>/dev/null || echo /usr/bin/ssh)"

ssh_cmd() {
  # shellcheck disable=SC2086
  "$SSH_BIN" -N \
    -o ServerAliveInterval=30 \
    -o ServerAliveCountMax=3 \
    -o ExitOnForwardFailure=yes \
    -o BatchMode=yes \
    ${SSH_OPTS:-} \
    -R "127.0.0.1:${REMOTE_PORT}:${LOCAL_TARGET}" \
    "${B_USER}@${B_HOST}"
}

precheck() {
  if [ "$B_HOST" = "<中转机>" ] || [ -z "$B_HOST" ]; then
    echo "缺 B_HOST：请配置 $HOME/.config/arena/tunnel.env 或传 B_HOST=... （当前配置来源：${CONFIG_SRC}）" >&2
    return 1
  fi
  # 隧道端口必须与 arena 的 target 端口一致（配套关系：tunnel.env ↔ secrets.json / ssh config）。
  local want
  if want="$(arena_target_port)" && [ -n "$want" ] && [ "$want" != "$REMOTE_PORT" ]; then
    echo "端口不一致：隧道 REMOTE_PORT=${REMOTE_PORT}，而 arena 的 target 端口是 ${want}。" >&2
    echo "  两者必须相同：改 tunnel.env 的 REMOTE_PORT，或重新导入 secrets.json（hosts.target.port）。" >&2
    return 1
  fi
  return 0
}

do_start() {
  precheck || return 1
  if pid=$(current_pid); then
    echo "already running (pid $pid, port $REMOTE_PORT)"
    return 0
  fi
  # umask：中转机不允许 root 登录时，ssh 会以子进程身份把日志改成 600，这里统一放宽到 644
  umask 022
  mkdir -p "$(dirname "$PIDFILE")" "$(dirname "$LOGFILE")"
  : >"$LOGFILE"   # 每次 start 清空旧日志，失败时看到的是这次的原因
  # 不能用 shell 的 $! / $$（非交互 bash 会给后台任务套包装层，pid 会错位）。
  # 用 setsid 自己把 ssh 拉成独立会话：$! 就是 setsid 自己（它原地 exec，
  # 进程号保持不变），之后也能稳定 kill 整组。
  # shellcheck disable=SC2086
  setsid "$SSH_BIN" -N -E "$LOGFILE" \
    -o ServerAliveInterval=30 -o ServerAliveCountMax=3 \
    -o ExitOnForwardFailure=yes -o BatchMode=yes \
    ${SSH_OPTS:-} -R "127.0.0.1:${REMOTE_PORT}:${LOCAL_TARGET}" "${B_USER}@${B_HOST}" \
    </dev/null >/dev/null 2>&1 &
  _pid=$!
  echo "$_pid" > "$PIDFILE"
  sleep 2   # 等转发建立；端口被占时 ExitOnForwardFailure 会让 ssh 快速退出
  if pid=$(current_pid); then
    echo "tunnel started (pid $pid, 127.0.0.1:${REMOTE_PORT} -> ${LOCAL_TARGET} via ${B_USER}@${B_HOST})"
    echo "config: $CONFIG_SRC"
    echo "log: $LOGFILE"
    if [ "${ENABLE_WATCH:-0}" = "1" ]; then do_start_watch; fi
    return 0
  fi
  rm -f "$PIDFILE"
  echo "failed to start; last log lines:" >&2
  tail -5 "$LOGFILE" >&2 2>/dev/null || true
  echo "（常见原因：REMOTE_PORT 在中转机上被占 / 到中转机的 SSH 认证失败 / 出网 22 不通）" >&2
  return 1
}

do_stop() {
  if pid=$(current_pid); then
    kill "$pid" 2>/dev/null
    for _ in 1 2 3 4 5; do is_our_tunnel "$pid" || break; sleep 1; done
    is_our_tunnel "$pid" && kill -9 "$pid" 2>/dev/null
    sleep 0.2
    if is_our_tunnel "$pid"; then
      echo "failed to stop pid $pid (port $REMOTE_PORT)" >&2
      return 1
    fi
    echo "tunnel stopped (was pid $pid, port $REMOTE_PORT)"
  else
    echo "not running (port $REMOTE_PORT)"
  fi
  rm -f "$PIDFILE"
  return 0
}

do_status() {
  if pid=$(current_pid); then
    echo "running (pid $pid, 127.0.0.1:${REMOTE_PORT} -> ${LOCAL_TARGET} via ${B_USER}@${B_HOST})"
    return 0
  fi
  echo "stopped (port $REMOTE_PORT)"
  return 1
}

# ---- 看护：隧道断了就重连 ----
watch_pidfile() { echo "${PIDFILE%.pid}.watch.pid"; }

current_watch_pid() {
  local f; f="$(watch_pidfile)"
  [ -f "$f" ] || return 1
  local pid; pid="$(cat "$f" 2>/dev/null)"
  [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null || { rm -f "$f"; return 1; }
  # 确认是看护进程本身（不是被复用 PID 的无辜进程）
  case "$(proc_cmdline "$pid")" in
    *tunnel-reverse.sh*__watch*) echo "$pid"; return 0 ;;
  esac
  rm -f "$f"; return 1
}

do_watch_loop() {
  local interval="${WATCH_INTERVAL:-10}" max="${HANGUP_MAX:-3}" fails=0 pid
  echo "watch: 看护启动（间隔 ${interval}s，连续 ${max} 次假死即重启）" >&2
  while :; do
    sleep "$interval"
    if ! pid=$(current_pid); then
      echo "watch: 隧道不在，重新拉起" >&2
      do_start >/dev/null 2>&1 || echo "watch: 拉起失败，稍后重试" >&2
      fails=0
      continue
    fi
    if port_listening; then
      fails=0
    else
      fails=$((fails+1))
      echo "watch: 端口不通（第 ${fails}/${max} 次）" >&2
      if [ "$fails" -ge "$max" ]; then
        echo "watch: 判定假死，重启隧道" >&2
        do_stop >/dev/null 2>&1
        do_start >/dev/null 2>&1
        fails=0
      fi
    fi
  done
}

do_watch_status() {
  local pid
  if pid=$(current_watch_pid); then echo "watch: running (pid $pid)"; return 0; fi
  echo "watch: 未运行（隧道本身不自动重连）"
  return 1
}

do_start_watch() {
  if pid=$(current_watch_pid); then
    echo "watch: already running (pid $pid)"
    return 0
  fi
  setsid bash "${BASH_SOURCE[0]:-$0}" __watch </dev/null >>"${LOGFILE%.log}.watch.log" 2>&1 &
  local wpid=$!
  echo "$wpid" > "$(watch_pidfile)"
  sleep 0.5
  if kill -0 "$wpid" 2>/dev/null; then
    echo "watch started (pid $wpid, 间隔 ${WATCH_INTERVAL:-10}s)"
    return 0
  fi
  rm -f "$(watch_pidfile)"
  echo "watch 启动失败" >&2
  return 1
}

do_stop_watch() {
  local pid
  if pid=$(current_watch_pid); then
    kill "$pid" 2>/dev/null
    for _ in 1 2 3 4 5; do kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
    kill -9 "$pid" 2>/dev/null
    echo "watch stopped (was pid $pid)"
  else
    echo "watch: 未运行"
  fi
  rm -f "$(watch_pidfile)"
  return 0
}

do_config() {
  echo "配置来源：$CONFIG_SRC"
  echo "B_USER       = $B_USER"
  echo "B_HOST       = $B_HOST"
  echo "REMOTE_PORT  = $REMOTE_PORT"
  echo "LOCAL_TARGET = $LOCAL_TARGET"
  echo "PIDFILE      = $PIDFILE"
  echo "LOGFILE      = $LOGFILE"
  if pid=$(current_pid); then
    echo "状态         = running (pid $pid)"
  else
    echo "状态         = stopped"
  fi
  local want; want="$(arena_target_port 2>/dev/null)"
  if [ -z "$want" ]; then
    echo "arena 端口    = 未导入（先 arena import）"
  elif [ "$want" = "$REMOTE_PORT" ]; then
    echo "arena 端口    = ${want}（与隧道一致 ✔）"
  else
    echo "arena 端口    = ${want}（与隧道 ${REMOTE_PORT} 不一致 ✘）"
  fi
  if wpid=$(current_watch_pid); then echo "看护         = running (pid $wpid)"; else echo "看护         = 未运行"; fi
  return 0
}

case "${1:-}" in
  start)   do_start ;;
  stop)    do_stop_watch; do_stop ;;
  restart) do_stop; do_start ;;
  status)  do_status ;;
  config)  do_config ;;
  watch)
    case "${2:-start}" in
      start)  do_start; [ $? -eq 0 ] || exit 1; do_start_watch ;;
      stop)   do_stop_watch ;;
      status) do_watch_status ;;
      *) echo "usage: $0 watch {start|stop|status}" >&2; exit 2 ;;
    esac
    ;;
  __watch) do_watch_loop ;;
  run)
    precheck || exit 1
    if pid=$(current_pid); then
      echo "already running (pid $pid, port $REMOTE_PORT)" >&2
      exit 0
    fi
    echo "前台运行（Ctrl-C 结束），配置：$CONFIG_SRC" >&2
    echo $$ > "$PIDFILE"
    trap 'rm -f "$PIDFILE"' EXIT
    ssh_cmd
    ;;
  -h|--help|help) usage_exit ;;
  *) echo "usage: $0 {start|stop|restart|status|config|run|watch}" >&2; exit 2 ;;
esac
