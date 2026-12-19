![StarsCode](docs/assets/hero.svg)

**StarsCode 是本机优先的多 Agent 编程工作台，让不同的 Agent 分工梳理需求、实现功能和审查代码。**

[English](README.md) · [Wiki](docs/wiki/README.md) · [下载](https://github.com/yyZe0122/StarsCode/releases) · [更新日志](docs/history/changelog/) · [安全说明](SECURITY.md)

## 核心能力

- **在 [Agent 和群星两个面板](docs/wiki/installation.md#切换工作台)中工作。** Agent 用于日常对话，可连接原生模型 API、官方编程 Agent 或可信的本机 ACP 程序。用“角色”和“子代理”临时调整提示词和子模型，跟踪任务树并查看 Git 差异。
- **在群星运行工作流。** 在“星球角色”管理恒星和行星，在“星链工作流”选用预设或[连接节点](docs/wiki/installation.md#管理工作流模板)。进入“执行台”启动任务、查看产物、处理审批和返工，自动化历史与普通对话分开显示。
- **在同一条对话中换 Agent。** 原连接失效后，若保留了原绑定依据，可选新模型接手普通对话的文字历史。投递结果未知时，须先核实原回执。无角色模板时，发送前可以[预览、筛选和更正共享资料](docs/wiki/installation.md#管理共享资料)，附件不转交。获准的主 Agent 可只读查回资料片段。
- **管理提示词、权限与用量。** [按模型编写提示词](docs/wiki/skills.md#模型提示词)，按[角色](docs/wiki/configuration.md#角色模板)限制工具权限。按需刷新 [Codex 和 Antigravity 的配额](docs/wiki/installation.md#用量与配额)，查看模型调用次数和缓存命中率。用量访问默认开启，可按实例关闭，后台不轮询配额。
- **轻量桌面与终端接力。** Windows 桌面端复用系统 WebView2，默认深色，提供 6 套深浅配色，支持及时自动保存和 `Ctrl+K` 快速跳转。桌面和 TUI 可[按轮次翻阅对话](docs/wiki/installation.md#阅读根输出与历史)，轮次结束后展开“执行过程”即可查看思考和工具记录。关窗后任务继续运行，在同一台机器上用相同账户和配置即可[从终端 TUI 接手](docs/wiki/usage.md#跨端续聊与接管)。
### v2.2.0 平台与工作流能力

- **独立跟随多条会话。** [本机 IPC 2.0](docs/wiki/architecture.md#本机-ipc-线协议) 使用六个能力组，Go、Rust 和 TypeScript 共用[协议契约](protocol/ipc-contract.json)。根树事件分批投递，应用后累计确认。单条订阅积压超限时从快照恢复，同一连接上的其他订阅和命令照常工作。请配套升级客户端和 Core。
- **移除驱动后仍可查看原会话。** [历史重放](docs/wiki/architecture.md#轮次绑定与历史重放)只使用已提交的记录，无需加载当前模型配置或启动后端。续接新轮时若原驱动未注册，Core 返回 `unknown_driver` 并保留原绑定。

- **检查与回滚。** 桌面端可查看本轮 Diff。桌面和 TUI 输入 [`/rewind`](docs/wiki/usage.md#回滚轮次)，选择还原代码、回退对话或两者一起。非 Git 目录仅保护 Native Write/Edit。群星人工门可核对授权产物与行星尝试 Diff，拒绝时可填写返工意见。
- **管理历史与工作目录。** [归档会话](docs/wiki/installation.md#改名与删除会话)会一直保留，直到你恢复或手动永久删除。可以指定本机编辑器路径，也可以[新建独立 Git Worktree](docs/wiki/installation.md#独立工作树)，对照基准检查改动，清理目录后保留分支。
- **管理 MCP。** 在[设置 → 工具与 MCP](docs/wiki/configuration.md#mcp)管理服务和工具过滤规则。`mcp_probe` 可启动本机程序或连接远程服务，只列举已保存服务的工具。

## 群星工作流

![Gemini 编排订单导出任务，Codex 实现，Claude Code 审查。有问题退回 Codex 修改，通过后可由人工确认。](docs/assets/constellation-workflow.svg)

1. **Gemini 梳理验收条件。** 在原生 Agent 的普通对话里，让 Gemini 分析一段[订单筛选录屏](docs/wiki/installation.md#发送短视频与追问)。用整理出的文字要求[启动工作流](docs/wiki/installation.md#启动工作流)，由 Gemini 担任**恒星**并派发任务。导出的 CSV 只能包含当前用户有权查看且符合筛选条件的订单。
2. **Codex 实现并测试。** 第一颗**行星**复用订单列表的权限检查和筛选逻辑，补充并运行测试，把改动路径和测试结果交给审查者。
3. **Claude Code 独立审查。** 要求第二颗行星只审查、不改代码。发现遗漏状态筛选时，退回 Codex 修改。复核通过后，可在人工确认节点查看代码差异、改动摘要和测试结果，再决定是否放行。

## 支持的 Agent 与引擎能力

| Agent | 派发 / 承接子任务 | 群星工作流 | 严格只读 `plan` | 需要审批桥 | 只读查回资料 |
| --- | --- | --- | --- | --- | --- |
| Native API | 是 / 是 | 是 | 是 | 否 | 是 |
| Codex | 是 / 是 | 是 | 否 | 是 | 是 |
| Claude Code | 是 / 是 | 是 | 否 | 是 | 是 |
| [通用 ACP](docs/wiki/configuration.md#通用-acp-程序) | 有条件 / 有条件 | 否 | 否 | 是 | 否 |
| Kimi Code（ACP） | 仅根任务 | 否 | 否 | 是 | 否 |
| Antigravity CLI | 仅根任务 | 否 | 否 | 否 | 否 |

六类 Agent 均支持在普通对话的两轮之间[交接文字](docs/wiki/installation.md#预览与确认交接)。切回旧线程前须核实原会话，通用 ACP 还须协商恢复能力。工作流不支持换 Agent 交接。

派发需要 `Task` 权限。通用 ACP 子任务须共享工作区、不绑定角色模板，且父调用未强制按需审批。两类 ACP 和 Antigravity CLI 可随输入接收附加规则。`chat.max_iterations` 仅限制 Native。Antigravity CLI 仅支持文字，需现场批准的操作会被拒绝。[查看引擎能力与限制](docs/wiki/architecture.md#core-driver-注册与能力)

## 本机运行与权限边界

本机 Go Core 按需启动，负责调度任务和保存会话，空闲后自动退出。StarsCode 不提供远程控制入口，不经云端中转，也不上报使用统计。官方 Agent 的运行环境按实例隔离，使用隔离登录时，凭据也按实例分开。你选用的模型、Agent 和联网工具可能向各自的服务发送任务数据。指定的[压缩模型](docs/wiki/configuration.md#交接时的压缩)可能收到筛选后的片段并单独计费。[安全与隐私说明](SECURITY.md)

**v2.2.0 的普通新对话、手动续聊与群星工作流默认使用 Full Access。** Agent 可以用当前系统账户直接执行命令、写入工作区外的文件。请先确认项目信任范围，按需配置 [`permissions` 的 `deny`、`ask` 规则和官方实例审批](docs/wiki/configuration.md#权限档位与工具规则)。角色与父任务的权限上限、官方强制审批和工作流人工门仍然有效。严格只读可用 Native 的 `--mode plan`。通用 ACP 程序自行管理权限。

**平台存储。** 持久 Core 以 `<config>/platform/v2/core.db` 的 SQLite WAL 六表作为唯一平台存储。Native 保留私有会话 Store，输入、媒体、工作流产物、冻结模板和文件快照分开保存，请备份完整配置目录。若数据库缺失且有旧平台树或路由 JSONL，Core 会拒绝启动并保留原物，不兼容或自动导入旧日志。新建环境请使用独立的 `STARSCODE_HOME`。`--ephemeral` 使用独占 `:memory:` 连接。IPC 客户端在重启或删树后仍可用 [`get_command_receipt`](docs/wiki/architecture.md#跨重启核实写回执) 核实原写请求。未知结果不能自动重发。

## 下载与安装

[最新正式版 · v2.2.0](https://github.com/yyZe0122/StarsCode/releases/tag/v2.2.0) · [发布说明](docs/history/changelog/v2.2.0.md#主要变化) · [Windows x64 桌面安装包（未签名）](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode-desktop_2.2.0_windows_amd64_unsigned.exe)

| 终端版 | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_linux_arm64.tar.gz) |

安装前请核对 [SHA-256 校验值](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/checksums.txt)。首次配置与升级说明见[安装指南](docs/wiki/installation.md)，也可[从源码构建](docs/wiki/installation.md#从源码构建)。

## 文档与社区

[Wiki](docs/wiki/README.md) · [更新日志](docs/history/changelog/) · [参与贡献](CONTRIBUTING.md) · [安全说明](SECURITY.md) · [Apache-2.0 许可](LICENSE)
