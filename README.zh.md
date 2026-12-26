![StarsCode 多智能体协作编程工作台](docs/assets/starscode-workbench.zh.png)

**在 StarsCode，每个模型都能单独设置提示词。** 直连模型和官方编程 Agent 在同一个本地工作台里协作，从实现到审查，各用一套指令。

[English](README.md) · [Windows x64 桌面版（含终端）](https://github.com/yyZe0122/StarsCode/releases/latest) · [仅用终端](docs/wiki/installation.md#包管理器) · [快速上手](docs/wiki/installation.md#下载) · [文档](docs/wiki/README.md)

## GUI 和 TUI 怎么选

| 场景 | 桌面图形界面（GUI） | 交互式终端（TUI） |
| --- | --- | --- |
| 使用环境 | Windows x64，适合同时查看对话、任务树和项目改动 | Windows、macOS、Linux，适合键盘操作和 SSH 会话 |
| 跟进任务 | 收起侧栏可留出阅读空间。上翻或选中文字时，[流式回复](docs/wiki/installation.md#阅读根输出与历史)暂停自动滚动 | [搜索命令](docs/wiki/usage.md#命令搜索与终端偏好)，按项目查找待办，逐级[审阅子任务和差异](docs/wiki/usage.md#审阅记录和差异) |
| 编排群星 | 在[可缩放画布](docs/wiki/configuration.md#编辑工作流图)上拖动节点、连接步骤，查看并行分支 | 用键盘[编辑节点、端口和连线](docs/wiki/usage.md#编辑星链图)，在执行图中核对交付 |
| 添加媒体 | [粘贴截图或拖入图片](docs/wiki/installation.md#发送图片)，也可选择短视频 | 输入[图片或短视频的文件路径](docs/wiki/usage.md#普通对话媒体)，核对后上传 |

**同一任务可以换端继续。** 例如，在桌面启动星链，关窗后到终端查看进度、处理审批。两端需在同一台机器上使用同一系统账户、配置目录和配套版本，并连接到同一个[持久 Core](docs/wiki/usage.md#跨端续聊与接管)。脚本和自动化可使用[命令行接口（CLI）](docs/wiki/usage.md#cli)。

## 按模型和项目定制提示词

每个模型的[全局提示词](docs/wiki/skills.md#模型提示词)可以跨项目复用，各项目还能为它追加指令。例如，审查模型平时标出问题代码和复现步骤，到了支付项目再重点排查重复扣款。

![支付项目示例。开发模型先复现问题、做最小修改，另测超时重试。审查模型标出文件、行号和复现步骤，另查重复扣款。](docs/assets/model-prompts.zh.svg)

新开对话、切换模型或分派子任务时，StarsCode 会自动匹配对应指令。发送前可在本机预览，事后还能[按轮次查看规则来源](docs/wiki/installation.md#核对本轮模型与规则)，了解哪些内容被覆盖或截断。

## 原生 Agent 与子代理协作

**StarsCode 原生 Agent 通过 API 直连模型。** 它可以只读探索代码库、评估改动影响，也可以直接修改文件、执行命令和运行测试。[项目规则与技能](docs/wiki/skills.md)让团队惯例随项目生效，[MCP](docs/wiki/tools.md#mcp) 可以接入更多工具。

- **从截图和录屏定位问题。** 支持视觉输入的模型可以结合[界面截图](docs/wiki/installation.md#发送图片)和项目代码排查问题，Gemini API 还支持分析[短视频](docs/wiki/installation.md#发送短视频与追问)中的操作过程。
- **多个子代理并行工作。** 在 Agent 模式下，主 Agent 可以同时安排子代理排查前端、后端和测试，再汇总各自的发现。
- **长任务接着做。** [任务记录](docs/wiki/installation.md#查看任务记录)按会话独立保存。压缩上下文后，原生 Agent 可以重新查看你的要求、已完成的步骤和接下来的计划。
- **同一模型，多种角色。** [角色模板](docs/wiki/configuration.md#角色模板)分别保存职责、提示词、模型和工具权限。开发者可以改代码，审查者专注于找问题。
- **复用常用分工。** 主任务、子任务、网页检索、压缩和绘图可分别选用模型。在[桌面端](docs/wiki/installation.md#新建线程与发送下一轮)和[终端](docs/wiki/usage.md#本轮选项与常用组合)都能只调整一轮，或将常用的模型和角色[设为项目默认组合](docs/wiki/configuration.md#常用组合)。

![并行分工示例。前端和后端子代理各自检查上传字段，主 Agent 汇总结果，发现字段名不一致。](docs/assets/agent-delegation.zh.svg)

## 官方 Agent 也能加入分工

StarsCode 集成了 [Codex、Claude Code、Kimi Code 和 Antigravity CLI](docs/wiki/configuration.md#官方-agent-实例)，也支持[兼容 ACP 的编程助手](docs/wiki/configuration.md#通用-acp-程序)。原生 Agent、Codex 和 Claude Code 可以[互相分派子任务](docs/wiki/tools.md#普通任务分派)。在新会话里，获准分派的 Codex、Claude Code 和通用 ACP 程序还能一次分派多项互不依赖的子任务。你可以在任务树里逐项查看进度，也可以单独取消其中一项。

切换 Agent 时，可以[预览和筛选要交接的文字](docs/wiki/installation.md#预览与确认交接)。如果接手方无法恢复原会话，或切回时无法核实原线程，你可以确认新开后端线程，带着选定的需求、进展和审查意见在同一条 StarsCode 对话里继续。

<details>
<summary>示例 · 三个 Agent 接力修复搜索结果乱序</summary>

![跨 Agent 接力示例。原生 Agent 定位搜索结果乱序，Codex 修复，Claude Code 验证。交接文字可预览和筛选。](docs/assets/agent-handoff.zh.svg)

</details>

## 群星 · 自定义多 Agent 工作流

在[桌面端](docs/wiki/installation.md#启动工作流)和[交互式终端](docs/wiki/usage.md#终端群星工作台)都能编排和运行星链。选好项目或 Git 工作树，从[六套预设](docs/wiki/configuration.md#从群星预设新建)开始，或自定义角色、模型和步骤之间的连接。你可以跨项目查看进度、核对交付并处理审批，也可以在运行中[补充要求](docs/wiki/installation.md#给星链补充要求)，无需打断当前步骤。

恒星负责分派任务、核对行星交付的证据，并逐项说明哪些要求已经核实、哪些还有待验证。你可以选择是否向恒星共享行星简报和文本产物。开启严格验收后，如果证据不足，由你决定是否接受缺口。

例如，审查行星可以把需要修改的代码退回开发环节。你也可以在交付前加入人工验收。

![自定义工作流示例，包含规划、开发、审查、返工和可选的人工验收。](docs/assets/constellation-workflow.zh.svg)

## 两端都能完成的开发任务

- **调整进行中的任务。** [连接官方 Agent 或直连 API](docs/wiki/usage.md#在终端添加和管理连接) 后，可以在[桌面端](docs/wiki/installation.md#运行中发送引导)或[终端](docs/wiki/usage.md#运行控制与回执)补充要求。两端都会显示当前会话支持的投递方式，方便你判断能否引导本轮或排队等下一轮。
- **并行尝试不同方案。** 在[桌面端](docs/wiki/installation.md#独立工作树)或[终端](docs/wiki/usage.md#终端工作树)创建独立 Git 工作树，让不同分支上的任务各用一份工作目录，互不覆盖未提交的修改。
- **从改动发起讨论。** 在[桌面端](docs/wiki/installation.md#查看项目改动)或[终端](docs/wiki/usage.md#审阅记录和差异)把 Git 差异中的一行连同文件名和行号引用到草稿。代码和对话可以[分别回退或一起回退](docs/wiki/usage.md#回滚轮次)。
- **跨项目跟进任务。** 用[桌面端的待办与失败清单](docs/wiki/installation.md#待办与失败清单)或[终端会话目录](docs/wiki/usage.md#跨项目会话目录)跟进已加载会话中的提问、审批和失败任务。
- **核对用量与费用。** 在[桌面端](docs/wiki/installation.md#查看逐轮用量)或[终端](docs/wiki/usage.md#终端用量与配额)按轮查看主任务和子任务的模型、Token 与缓存用量。按模型汇总时，服务商上报的费用和按公开价格估算的费用分开显示。

本机 Core 按需启动，空闲后自动退出。桌面端复用 Windows 的 WebView2。[查看并行任务内存实测](docs/wiki/faq.md#桌面内存占用)

## 安装 StarsCode

- **Windows x64 桌面版。** [桌面安装包](docs/wiki/installation.md#windows-桌面安装包)包含图形界面和配套的 `starscode.exe`（TUI、CLI 和本机 Core），无需另装终端版。安装器不改 `PATH`。
- **只用终端。** Windows 首选 [Scoop](docs/wiki/installation.md#包管理器)，macOS 和支持此 cask 的 Linux 系统首选 [Homebrew](docs/wiki/installation.md#包管理器)。也可以用[安装脚本](docs/wiki/installation.md#下载发布包的安装器)或[终端压缩包](docs/wiki/installation.md#终端压缩包)。

[首次启动](docs/wiki/installation.md#首次启动) · [常见问题](docs/wiki/faq.md) · [安全说明](SECURITY.md) · [参与贡献](CONTRIBUTING.md) · [Apache-2.0](LICENSE)
