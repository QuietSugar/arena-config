#!/usr/bin/env bash
# migrate-role-secrets.sh —— 把旧的单份 secrets.json 拆成 server.json + client.json
#
# 旧的 arena import 用一份 secrets.json 通吃两端；重构后分成两份互不复用的角色配置：
#   server.json（server 端：中转机登录 + 真实转发目标 + 权威端口，可含只读诊断账号）
#   client.json（client 端：只经中转机跳到 127.0.0.1:<端口>，永远看不到真实目标机）
#
# 用法：
#   bash scripts/migrate-role-secrets.sh <旧 secrets.json> <输出目录>
#
# 行为：
#   - 生成 <输出目录>/server.json 与 <输出目录>/client.json（权限 600）
#   - 旧文件不删除，原样保留（建议自己移到 ~/backups/）
#   - local_target 默认沿用旧配置里"看起来像目标机"的地址，拆完请人工核对
#
# 退出码：0 = 生成成功；1 = 输入不可用/字段缺失；2 = 用法错误。
set -u

usage() {
  sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
}

[ $# -eq 2 ] || usage
SRC="$1"
OUT="$2"

[ -r "$SRC" ] || { echo "读不到输入：$SRC" >&2; exit 1; }

command -v python3 >/dev/null 2>&1 || { echo "需要 python3 做 JSON 解析" >&2; exit 1; }

# JSON 里只保留一个版本字段 arena_version，取本仓库根的 VERSION 文件（与程序版本同源）
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ARENA_VERSION="$(tr -d '[:space:]' < "${ROOT}/VERSION" 2>/dev/null)"
[ -n "${ARENA_VERSION}" ] || { echo "读不到 ${ROOT}/VERSION，无法确定 arena_version" >&2; exit 1; }
export ARENA_VERSION

mkdir -p "$OUT" || exit 1
umask 077

python3 - "$SRC" "$OUT" <<'PY'
import json, os, sys

src_path, out_dir = sys.argv[1], sys.argv[2]
arena_version = os.environ["ARENA_VERSION"]
d = json.load(open(src_path))

def die(msg):
    print("FAIL: " + msg, file=sys.stderr)
    sys.exit(1)

hosts = d.get("hosts") or {}
tgt = hosts.get("target") or {}
tr = hosts.get("transit") or {}
if not tgt or not tr:
    die("旧 JSON 缺 hosts.target / hosts.transit")

keys = d.get("ssh_keys") or []
if not keys:
    die("旧 JSON 缺 ssh_keys")

# 按 alias 拆主机公钥（旧格式用 alias 名匹配 target/transit）
hks = d.get("host_keys") or []
def pick(alias_candidates):
    for hk in hks:
        if hk.get("alias") in alias_candidates:
            return hk
    return None

t_key = pick(("target", tgt.get("alias", "target")))
s_key = pick(("transit", tr.get("alias", "transit")))
if not t_key or not s_key:
    die("host_keys 里找不到 target / transit 的主机公钥")

port = tgt.get("port")
if not port:
    die("hosts.target.port 缺失")

# 真实目标：旧配置的 lan_ip（内网地址）优先；只有 hostname 不是环回时才用它。
def is_loopback(h):
    return (h or "").lower() in ("", "127.0.0.1", "localhost", "::1")

if tgt.get("lan_ip"):
    local_target = "%s:22" % tgt["lan_ip"]
elif not is_loopback(tgt.get("hostname")):
    local_target = "%s:%d" % (tgt["hostname"], port)
else:
    local_target = "localhost:22"

server = {
    "arena_version": arena_version,
    "ssh_keys": keys,
    "transit": {
        "host": tr.get("host") or tr.get("hostname") or "",
        "port": tr.get("port") or 22,
        "user": tr.get("user") or "",
        "key": tr.get("key") or "",
    },
    "forward": {
        "remote_port": port,
        "local_target": local_target,
    },
    "host_keys": [{
        "key_type": s_key.get("key_type", ""),
        "key_b64": s_key.get("key_b64", ""),
        "fingerprint": s_key.get("fingerprint", ""),
    }],
}

client = {
    "arena_version": arena_version,
    "ssh_keys": keys,
    "transit": server["transit"],
    "target": {
        "hostname": "127.0.0.1",
        "port": port,
        "user": tgt.get("user") or "",
        "key": tgt.get("key") or "",
    },
    "host_keys": [
        {"alias": "target", **{k: t_key.get(k, "") for k in ("key_type", "key_b64", "fingerprint")}},
        {"alias": "transit", **{k: s_key.get(k, "") for k in ("key_type", "key_b64", "fingerprint")}},
    ],
}

# 可选：github 块
gh = hosts.get("github")
if gh:
    client["github"] = {
        "ssh_host": gh.get("ssh_host", ""),
        "port": gh.get("port", 0),
        "user": gh.get("user", ""),
        "key": gh.get("key", ""),
        "clone_url": gh.get("clone_url", ""),
    }

tooling = d.get("tooling") or {}
if tooling.get("default_remote_root"):
    client.setdefault("tooling", {})["default_remote_root"] = tooling["default_remote_root"]
if tooling.get("secret_patterns"):
    client.setdefault("tooling", {})["secret_patterns"] = tooling["secret_patterns"]
if tooling.get("expected_pubkey"):
    client.setdefault("tooling", {})["expected_pubkey"] = tooling["expected_pubkey"]

for name, obj in (("server.json", server), ("client.json", client)):
    p = os.path.join(out_dir, name)
    with open(p, "w") as f:
        json.dump(obj, f, ensure_ascii=False, indent=2)
        f.write("\n")
    os.chmod(p, 0o600)
    print("written: " + p)

print("\n注意：server.json 的 forward.local_target 已按旧配置推断为 %s，" % local_target)
print("      若旧配置里 target.hostname 就是真实目标（如 192.168.x.x），请手动改成 <IP>:22。")
PY
rc=$?
[ "$rc" -eq 0 ] || exit 1

echo
echo "完成。下一步："
echo "  server 端：arena import-server --from-json $OUT/server.json"
echo "  client 端：arena import-client --from-json $OUT/client.json"
echo "arena_version = ${ARENA_VERSION}（取自本仓库的 VERSION 文件）"
case "${ARENA_VERSION}" in
  *-*)
    echo "  版本号带后缀（开发版/候选版）：只有基础版本同为 ${ARENA_VERSION%%-*} 的程序会放行（它自己带不带后缀都行）。"
    echo "  给已发布的程序用，请改成它 arena version 的输出（或从对应的发布 tag 检出本仓库再运行本脚本）。"
    ;;
esac
echo "旧文件未删除：${SRC}（建议移到 ~/backups/）"
