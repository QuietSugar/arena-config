package main

// clientSchemaDoc 是 arena import-client --print-schema 的输出（只写字段名，不含任何真实值）。
const clientSchemaDoc = `client.json 结构（顶层只有一个版本字段 arena_version，没有 schema）

{
  "arena_version": "<x.y.z 或 x.y：主.次版本与 arena version 的输出一致>",
  "ssh_keys": [
    { "name": "id_ed25519_arena",     "kind": "private", "mode": "600", "data_b64": "<base64>" },
    { "name": "id_ed25519_arena.pub", "kind": "public",  "mode": "644", "data_b64": "<base64>" }
  ],
  "transit": { "host": "<中转机>", "port": 22, "user": "<登录用户>", "key": "id_ed25519_arena" },
  "target":  { "hostname": "127.0.0.1", "port": <remote_port>, "user": "<目标机用户>", "key": "id_ed25519_arena" },
  "host_keys": [
    { "alias": "target",  "key_type": "ssh-ed25519", "key_b64": "<目标机 host key>", "fingerprint": "SHA256:..." },
    { "alias": "transit", "key_type": "ssh-ed25519", "key_b64": "<中转机 host key>", "fingerprint": "SHA256:..." }
  ],
  "github":  { "ssh_host", "port", "user", "key", "clone_url" },   // 可选
  "tooling": { "default_remote_root": "/tmp/arena",                // 可选
               "secret_patterns": ["<ERE>"],                       // 可选，缺省由地址推导
               "expected_pubkey": "<base64>" }                     // 可选
}

规则：
  * arena_version 与本程序版本（arena version 的输出，不含 "arena " 前缀）只比「主.次版本」x.y——补丁号和 -dev 之类的后缀不参与：
      JSON 0.2.2 / 程序 0.2.3-dev ✅    JSON 0.2.2 / 程序 0.2.9 ✅    JSON 0.2 / 程序 0.2.9 ✅    JSON 0.2.2 / 程序 0.3.0 ❌
    缺失 / x.y 不一致 / 还留着旧的 schema 字段，导入一律拒绝（"版本不匹配"），且不写任何文件；arena 不会自动改写 JSON
  * 只修 bug（补丁号变了）JSON 不用动；x.y 变了（不兼容的结构 / 行为变化）才要把 arena_version 同步成新的 x.y（见 docs/release.md）
  * target.hostname 必须是 127.0.0.1 / localhost —— 真实目标机是 server 端的秘密
  * target.port 必须等于 server.json 的 forward.remote_port（由 server 决定）
  * host_keys 只接受 alias = target / transit

~/.ssh 写盘规则（只维护 arena 自己的那一份，详见 docs/ssh-ownership.md）：
  * 推荐把 ssh_keys[].name 放进 arena 命名空间（arena_* 或 *_arena，如 id_ed25519_arena），
    transit.key / target.key 同步改 —— 永远不会撞上你自己的 id_ed25519
  * ~/.ssh 里已有同名但内容不同的文件 → 整个导入拒绝、一个字都不写；确认可替换再加 --force（旧文件先备份）
  * 密钥名不能是 config / known_hosts / authorized_keys 等 ssh 保留名
  * ~/.ssh/config 只写 arena-managed 受管区块；known_hosts 只增改带 arena-managed 标记的行

⚠️ base64 不是加密；整份 JSON 是明文，泄漏即全部泄漏。`

// serverSchemaDoc 是 arena import-server --print-schema 的输出。
const serverSchemaDoc = `server.json 结构（顶层只有一个版本字段 arena_version，没有 schema）

{
  "arena_version": "<x.y.z 或 x.y：主.次版本与 arena version 的输出一致>",
  "ssh_keys": [
    { "name": "id_ed25519_arena",     "kind": "private", "mode": "600", "data_b64": "<base64>" },
    { "name": "id_ed25519_arena.pub", "kind": "public",  "mode": "644", "data_b64": "<base64>" }
  ],
  "transit": { "host": "<中转机>", "port": 22, "user": "<登录用户>", "key": "id_ed25519_arena" },
  "forward": { "remote_port": 2224, "local_target": "localhost:22" },   // 或 <内网IP>:22
  "host_keys": [
    { "key_type": "ssh-ed25519", "key_b64": "<中转机 host key>", "fingerprint": "SHA256:..." }
  ]
}

规则：
  * arena_version 与本程序版本（arena version 的输出，不含 "arena " 前缀）只比「主.次版本」x.y——补丁号和 -dev 之类的后缀不参与：
      JSON 0.2.2 / 程序 0.2.3-dev ✅    JSON 0.2.2 / 程序 0.2.9 ✅    JSON 0.2 / 程序 0.2.9 ✅    JSON 0.2.2 / 程序 0.3.0 ❌
    缺失 / x.y 不一致 / 还留着旧的 schema 字段，导入一律拒绝（"版本不匹配"），且不写任何文件；arena 不会自动改写 JSON
  * 只修 bug（补丁号变了）JSON 不用动；x.y 变了（不兼容的结构 / 行为变化）才要把 arena_version 同步成新的 x.y（见 docs/release.md）
  * forward.remote_port 是权威值，client.json 的 target.port 必须与之一致
  * forward.local_target 是真实目标（client 永远看不到）
  * 中转机排查只允许 agent 交互式只读（ssh transit），程序不得在中转机上执行命令

~/.ssh 写盘规则（只维护 arena 自己的那一份，详见 docs/ssh-ownership.md）：
  * 推荐把 ssh_keys[].name 放进 arena 命名空间（arena_* 或 *_arena，如 id_ed25519_arena），
    transit.key 同步改 —— 永远不会撞上你自己的 id_ed25519
  * ~/.ssh 里已有同名但内容不同的文件 → 整个导入拒绝、一个字都不写；确认可替换再加 --force（旧文件先备份）
  * 密钥名不能是 config / known_hosts / authorized_keys 等 ssh 保留名
  * ~/.ssh/server-config 只写 arena-managed 受管区块；known_hosts.server 只增改带 arena-managed 标记的行

⚠️ base64 不是加密；整份 JSON 是明文，泄漏即全部泄漏。`
