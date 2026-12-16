# `~/.ssh` 写盘规则：arena 只维护自己的那一份

> 来源：issue #24。适用于 `arena import-client` / `arena import-server`（`--force`，别名 `--overwrite`）。
> 代码：`cmd/arena/sshown.go`；测试：`sshown_test.go`、`import_ownership_test.go`、`roleconfig_test.go`。

**一句话**：`~/.ssh` 是用户的家。arena 只写、只改、只删**自己的**那一份；
别人的密钥、别人的 Host 段、别人信任的主机，一个字都不动。想覆盖别人的东西，必须显式 `--force`，
并且旧文件先备份。

## 1. 总览

| 文件 | arena 做什么 | 遇到别人的内容 |
|---|---|---|
| `~/.ssh/<ssh_keys[].name>`（私钥/公钥） | 不存在才新建；内容相同则不动 | 同名但**内容不同** → **整个导入拒绝**（见 §2） |
| `~/.ssh/config`（client） / `~/.ssh/server-config`（server） | 只写 `# >>> arena-managed` … `# <<< arena-managed` 之间的**受管区块** | 区块外原样保留；撞了 arena 的别名 → 拒绝（见 §3） |
| `~/.ssh/known_hosts`（client） / `known_hosts.server`（server） | 只增改**带 `arena-managed` 标记**的行 | 别人对同一主机记录了另一把公钥 → 视为指纹变了，拒绝（见 §4） |
| 权限（`arena bootstrap`） | 只收紧 arena 自己的私钥 | 用户的其它文件**不碰** |
| `~/.bashrc` | 早就是 `begin/end` 标记块 | 不变 |

通用规矩：

- **先规划、再落盘**。导入先算出每个文件怎么处理（新建 / 更新 / 不变 / 强制 / 拒绝），整份打印出来；
  **只要有一项冲突，一个字都不写**（连 `~/.ssh` 目录权限都不动），并逐项说明原因和办法。
- 落盘是原子的（同目录临时文件 + rename），中途失败不会留下截断的半个文件。
- 目标是符号链接（dotfiles 管理工具常见）时，写到链接指向的真实文件上，**不把链接换成普通文件**。
- 读不到既有文件时宁可不写，也不会当成"空文件"覆盖。
- 重复导入是幂等的：第二次导入，`~/.ssh` 下一个字节都不变。

## 2. 密钥写盘规则

先看计划里的 `[新建] / [不变] / [强制] / [拒绝]`，规则如下：

| 目标路径当前状态 | 默认 | 加 `--force` |
|---|---|---|
| 不存在 | 新建（私钥 600、公钥 644，按 JSON 里的 `mode`） | 同左 |
| 已存在，内容与 JSON 相同 | 不改内容；只把过宽的权限**收紧**（不放宽） | 同左 |
| 已存在，内容不同 | **拒绝**，整个导入不写任何文件 | 先备份旧文件为 `<名>.arena-bak-<时间>`（权限 600），再覆盖 |
| 是符号链接且内容不同 / 是目录 / 读不了 | **拒绝** | **仍然拒绝**（没法安全地备份或替换） |

**推荐命名**：把 JSON 里的密钥放进 arena 命名空间——`arena_*` 或 `*_arena`，例如 `id_ed25519_arena`
（`transit.key` / `target.key` / `github.key` 同步改成同名）。这样永远不会撞上用户自己的 `id_ed25519`，
也不需要 `--force`。`arena bootstrap` / `arena check` 按 `ssh -G` 找 IdentityFile，不依赖文件名。

备份文件里是**私钥副本**：权限 600，arena 不会自动删除，确认无用后请自行删除；不要提交进任何仓库。

## 3. ssh 配置：受管区块

arena 渲染出来的 Host 段被一对标记包住，写进你的 `config`：

```
# >>> arena-managed（import-client）>>> 本区块由 arena 维护，重跑导入会整块重写；区块之外的内容 arena 一律不动
… Host target / Host transit /（可选）Host github …
# <<< arena-managed（import-client）<<<
```

- **位置**：已有区块 → 原地替换；没有 → 插在第一条 `Host`/`Match` 之前（没有则追加到末尾），
  这样文件开头你的全局选项/`Include` 仍留在最前面；你的 `Host *` 排在 arena 之后。
- **区块外一个字不动**。想改 arena 的配置请改 JSON 再重导入，不要手改区块（下次导入会被重写）。
- **标记残缺或重复** → 拒绝（边界不明就不动，`--force` 也不绕过）：手工检查后再导。
- **别名被占用**：文件里别人已经定义了 `Host target` / `transit` / `github` → 拒绝。
  要么把你自己的 Host 改个名（arena 的别名是固定的），要么 `--force`：arena 区块放最前面，
  ssh 以先出现的值为准，所以 arena 的设置会压住你同名的条目——你的条目不会被改动或删除。
- **旧版整份渲染的文件**（v0.2.x 及以前，首行是 `# 由 arena … 渲染生成`，且里面**只有** arena 的条目）
  → 自动迁移成受管区块，旧文件先备份为 `config.arena-bak-<时间>`。
  若里面混有你自己加的条目，arena 无法判断归属 → 拒绝（`--force` 则保留一切、只把区块放最前）。
- **落盘前让 ssh 自己核对**：合并后的内容写到临时文件，用 `ssh -F <临时> -G target|transit` 检查
  ① 语法 ② 关键值（HostName/Port/User/ProxyJump/StrictHostKeyChecking）与 arena 预期一致。
  不一致说明你排在区块之前的**全局选项**压住了 arena 的设置（如开头写了 `Port 2299`），
  此时拒绝且原文件不动；把那些全局选项挪进 `Host *` 段再导入即可。`--force` 不能绕过这项校验。

## 4. known_hosts：只增改自己的行

- arena 写的每一行行尾带注释字段 `arena-managed`（ssh 不使用注释字段）——这是"这行是我写的"的标记。
  主机名仍然是哈希形态。
- **识别"自己的/等价的"行**：同主机 + 同密钥类型 + 同公钥即视为已存在，**不再追加**（旧版 arena 写的无标记哈希行也认，
  所以升级后重复导入不会再堆出重复行）。主机名哈希无法反推，但可正向验证（对候选名按该行的 salt 算 HMAC-SHA1，与行内值比较，
  即 `ssh-keygen -F` 的做法）。
- **带标记的行换公钥** → 替换（这是 arena 自己的行）。
- **别人写的、同主机同类型但公钥不同的行** = 这台主机的指纹和你之前信任的不一样：
  可能是对方重装了，也可能有人在中间。**拒绝**，提示按角色名（target / transit）和行号说明，**不打印真实主机名**。
  先向 JSON 的提供者确认哪个对；确认 JSON 才是对的，再 `--force`——只替换那几行，整个文件先备份。
  （这与 AGENTS.md ③ 一致：指纹变了，停下问人，不自作主张。）
- 其余行（注释、空行、别的主机、`@revoked` / `@cert-authority`、同主机不同类型的行）一律原样保留。
- 既有文件的权限不改；新建的 600。

## 5. `arena bootstrap` 的权限处理

只收紧 arena 自己的私钥：用 `ssh -G target|transit|github` 取这几个**确实在配置里定义了**的别名的 `IdentityFile`，
过宽的（group/other 有权限）改成 600，并如实报告。没定义的别名，ssh 会给出一串默认私钥（`id_rsa`、`id_ed25519` …）——
那是用户自己的，arena 无权动，所以不看。`~/.ssh` 目录本身仍确保 700（沙箱快照恢复后常见 755）。

## 6. 给开发者

- 新增任何写 `~/.ssh` 的代码，必须走 `sshown.go`：`plan*`（只读）→ `reviewPlan`（打印、检出冲突）→ `commitPlan`（落盘）。
  `TestImportersDoNotWriteFilesDirectly` 会拦住在 `import_*.go` 里直接 `os.WriteFile` 的写法。
- 测试一律用 `t.Setenv("HOME", t.TempDir())`，**绝不碰真实的 `~/.ssh`**（`isolatedHome` 会断言路径在临时目录下）。
  注意 OpenSSH 读配置用的是 passwd 里的家目录而不是 `$HOME`，所以凡是要跑 `ssh -G` 的地方，
  都用 `-F <文件>` 显式指定配置；要模拟 `ssh -G` 的场景就注入假的 `sshG`（见 `arenaKeyFiles`）。
