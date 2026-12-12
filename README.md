# arena-config

在沙箱里安全地操作一台 NAT 后面的目标机：连接、同步代码、跑远端脚本，
同时保证**机密永不进入这个仓库**。

```
沙箱 ──SSH/22──> 中转机（ProxyJump 转发）──> 目标机 sshd
```

术语：**client** = 沙箱里的角色；**server** = 跑隧道的那台（不一定等于目标机）；
**目标机** = 被访问的机器；**中转机** = 只做转发的跳板。详见 [docs/architecture.md](docs/architecture.md#0-术语表全文统一用这些词)。

**两端各一份配置、互不复用**：client 端（沙箱）拿 `client.json`，server 端（跑隧道的那台）拿
`server.json`。快速开始：[CLIENT.md](CLIENT.md) / [SERVER.md](SERVER.md)。

## 它能做什么

- **建立连接**：server 与 client 各一份 `server.json` / `client.json`，各自导入即成环境——密钥、ssh 配置、主机指纹校验，
  之后 `ssh <别名>` 直接可用。中转机零部署、零权限要求，流量只穿过不落地。
- **保持可用**：沙箱被平台回收（丢 git 配置、剥执行位、卸软件）后，
  `arena bootstrap` 修复环境并自我更新到最新版本。若 arena 自身也丢了执行位，
  必须先按[快照恢复急救](USAGE.md#快照恢复急救)从 shell 恢复权限，再启动它。
- **同步代码**：`arena sync` 在沙箱与目标机之间双向同步代码树，
  支持先拉后改、干跑预览、推脚本到远端执行（免嵌套引号地狱）。
- **跑远端脚本**：本地写好脚本，`arena sync run` 推到目标机执行，结束自动清理。
- **守住机密**：三层防线（gitignore → 提交钩子 → 全历史审计）保证真实主机、
  密钥、路径前缀永不进入这个公开仓库；`arena scan` 可随时审计
  工作区、全部历史乃至悬空对象。
- **诊断网络**：`arena probe` 探测出网能力，`arena check` 判定连通性并把
  ssh 的原始报错翻译成"该找谁修、修什么"。

## 形态

单一静态二进制 `arena`（Go，从 GitHub Release 下载，sha256 校验），
模板内嵌其中——**空沙箱里只需要这一个二进制 + 一份 client.json**，
无需克隆仓库、无需安装任何运行时依赖。它的主要使用者是 AI agent：
每个命令都有稳定退出码（0 成功 / 1 业务失败 / 2 用法错误）和 `--json` 结构化输出。

## 安全模型

- 公开仓零机密：所有私密值只在运行时以 `server.json` / `client.json` 明文交给工具，用完落在
  本机 `~/.arena-secrets/`（权限 600）与 `~/.ssh/`，绝不进 git。
- 主机指纹由 json 里的主机公钥生成并哈希进 known_hosts，
  `StrictHostKeyChecking yes` 常开；指纹变了宁可停下问人，也不盲连。
- 中转机是 TRANSIT ONLY：只允许流量穿过。**程序不在中转机上执行命令**；
  需要看它的状态时，由 agent 自己 `ssh -F ~/.ssh/server-config transit <只读命令>`，
  只读（`cat/ls/ss/uptime/journalctl -n`），不改配置、不重启服务。
- 万一误提交机密：**视为已泄露**——先轮换密钥与路径前缀，再处理仓库
  （删分支不等于删数据）。

## 文档

| 给谁 | 文档 | 内容 |
|---|---|---|
| **client 端**（沙箱） | [CLIENT.md](CLIENT.md) | 一个链接 + 一份 `client.json` 就能开工：安装、导入、日常操作、排障 |
| **server 端**（跑隧道的那台） | [SERVER.md](SERVER.md) | 装 arena、起隧道、systemd 常驻、只读诊断、排障 |
| 两者都想要 | [USAGE.md](USAGE.md) | 完整手册（含角色分流、备份恢复、进阶） |
| **开发者**（AI agent） | [AGENTS.md](AGENTS.md) | 仓库规则、架构、代码组织、构建与验证 |
| 想深入 | [docs/](docs) | 架构设计、同步工作流与踩坑、机密处置流程、[版本发布流程](docs/release.md) |

> **角色约定**：以使用者身份工作时对仓库**只读不改**——只用构建好的二进制，
> 可以查看源码理解行为，发现问题（链接失效、命令报错、行为与文档不符）
> **提醒用户**即可（一两句话写清现象与期望），不要自行提交 GitHub Issues；
> 只有承担维护者角色（源码编辑、构建、发布）才改代码，规矩见 [AGENTS.md](AGENTS.md)。

## 依赖与许可

沙箱侧只需：`bash`、`rsync`、`git`、OpenSSH、`curl`（装 arena 用）。arena 本体为静态二进制，无运行时依赖。
目标机与中转机侧零安装。MIT，见 [LICENSE](LICENSE)。
