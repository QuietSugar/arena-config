package main

// clientSchemaDoc 是 arena import-client --print-schema 的输出（只写字段名，不含任何真实值）。
const clientSchemaDoc = `client.json 结构（arena-client/1）

{
  "schema": "arena-client/1",
  "ssh_keys": [
    { "name": "id_ed25519",     "kind": "private", "mode": "600", "data_b64": "<base64>" },
    { "name": "id_ed25519.pub", "kind": "public",  "mode": "644", "data_b64": "<base64>" }
  ],
  "transit": { "host": "<中转机>", "port": 22, "user": "<登录用户>", "key": "id_ed25519" },
  "target":  { "hostname": "127.0.0.1", "port": <remote_port>, "user": "<目标机用户>", "key": "id_ed25519" },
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
  * target.hostname 必须是 127.0.0.1 / localhost —— 真实目标机是 server 端的秘密
  * target.port 必须等于 server.json 的 forward.remote_port（由 server 决定）
  * host_keys 只接受 alias = target / transit

⚠️ base64 不是加密；整份 JSON 是明文，泄漏即全部泄漏。`

// serverSchemaDoc 是 arena import-server --print-schema 的输出。
const serverSchemaDoc = `server.json 结构（arena-server/1）

{
  "schema": "arena-server/1",
  "ssh_keys": [
    { "name": "id_ed25519",     "kind": "private", "mode": "600", "data_b64": "<base64>" },
    { "name": "id_ed25519.pub", "kind": "public",  "mode": "644", "data_b64": "<base64>" }
  ],
  "transit": { "host": "<中转机>", "port": 22, "user": "<登录用户>", "key": "id_ed25519" },
  "forward": { "remote_port": 2224, "local_target": "localhost:22" },   // 或 <内网IP>:22
  "host_keys": [
    { "key_type": "ssh-ed25519", "key_b64": "<中转机 host key>", "fingerprint": "SHA256:..." }
  ]
}

规则：
  * forward.remote_port 是权威值，client.json 的 target.port 必须与之一致
  * forward.local_target 是真实目标（client 永远看不到）
  * 中转机排查只允许 agent 交互式只读（ssh transit），程序不得在中转机上执行命令

⚠️ base64 不是加密；整份 JSON 是明文，泄漏即全部泄漏。`
