![StarsCode](docs/assets/hero.svg)

**StarsCode 是本机优先的多 Agent 编程工作台，让不同的 Agent 分工梳理需求、实现功能和审查代码。**

[English](README.md) · [Wiki](docs/wiki/README.md) · [下载](https://github.com/yyZe0122/StarsCode/releases) · [更新日志](docs/history/changelog/) · [安全说明](SECURITY.md)

## 核心能力

- **多个 Agent 协作。** 用原生 Agent 直连模型 API，接入官方编程 Agent 或可信的本机 ACP 程序。在任务树里跟踪每个子任务，在对话旁查看 Git 差异。
- **复用群星工作流。** 从预设开始，或在[群星画布](docs/wiki/installation.md#管理工作流模板)上连接角色。每一步都可以指定模型或自动选模，还能设置任务依赖、审查返工路径和可选的人工确认。
- **在同一条对话中换 Agent。** 无角色模板的普通对话支持文字交接。发送前可以[预览、筛选和更正共享资料](docs/wiki/installation.md#管理共享资料)，附件不转交。获准的主 Agent 可只读查回资料片段。
- **管理提示词、权限与用量。** [按模型编写提示词](docs/wiki/skills.md#模型提示词)，按[角色](docs/wiki/configuration.md#角色模板)限制工具权限。按需刷新 [Codex 和 Antigravity 的配额](docs/wiki/installation.md#用量与配额)，查看模型调用次数和缓存命中率。用量访问默认开启，可按实例关闭，后台不轮询配额。
- **轻量桌面与终端接力。** Windows 桌面端复用系统 WebView2，默认深色，提供 6 套深浅配色，支持及时自动保存和 `Ctrl+K` 快速跳转。关窗后任务继续运行，在同一台机器上用相同账户和配置即可[从终端 TUI 接手](docs/wiki/usage.md#跨端续聊与接管)。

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

派发需要 `Task` 权限。通用 ACP 子任务须共享工作区、不绑定角色模板，且父调用未强制按需审批。两类 ACP 和 Antigravity CLI 都要求合并后的规则为空。Antigravity CLI 仅支持文字，需现场批准的操作会被拒绝。[查看引擎能力与限制](docs/wiki/architecture.md#core-driver-注册与能力)

## 本机运行与权限边界

本机 Go Core 按需启动，负责调度任务和保存会话，空闲后自动退出。StarsCode 不提供远程控制入口，不经云端中转，也不上报使用统计。官方 Agent 的运行环境按实例隔离，使用隔离登录时，凭据也按实例分开。你选用的模型、Agent 和联网工具可能向各自的服务发送任务数据。指定的[压缩模型](docs/wiki/configuration.md#交接时的压缩)可能收到筛选后的片段并单独计费。[安全与隐私说明](SECURITY.md)

**Codex、Claude Code、Kimi Code 和 Antigravity CLI 默认请求完全授权。** 它们可能以当前系统账号执行命令、写入工作区外的文件。发送任务前，可在[官方连接权限](docs/wiki/configuration.md#官方连接权限)中按实例切换为“按需审批”，由官方程序决定何时询问。只有原生 Agent 的 `plan` 模式强制只读。通用 ACP 程序自行管理权限。

## 下载与安装

[最新正式版 · v2.1.0](https://github.com/yyZe0122/StarsCode/releases/tag/v2.1.0) · [Windows x64 桌面安装包（未签名）](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode-desktop_2.1.0_windows_amd64_unsigned.exe)

| 终端版 | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_arm64.tar.gz) |

安装前请核对 [SHA-256 校验值](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/checksums.txt)。本页介绍当前源码中的能力。首次配置见[安装指南](docs/wiki/installation.md)，体验最新桌面功能可[从源码构建](docs/wiki/installation.md#从源码构建)。

## 文档与社区

[Wiki](docs/wiki/README.md) · [更新日志](docs/history/changelog/) · [参与贡献](CONTRIBUTING.md) · [安全说明](SECURITY.md) · [Apache-2.0 许可](LICENSE)
