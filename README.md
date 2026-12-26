![StarsCode multi-agent coding workbench](docs/assets/starscode-workbench.png)

**StarsCode gives each model its own prompt.** Models connected via API and official coding agents work together in one local workbench, each with instructions tailored to the work it does.

[简体中文](README.zh.md) · [Windows x64 desktop + terminal](https://github.com/yyZe0122/StarsCode/releases/latest) · [Terminal only](docs/wiki/installation.md#包管理器) · [Quick start](docs/wiki/installation.md#下载) · [Documentation](docs/wiki/README.md)

## GUI or TUI?

| Task | Desktop GUI | Interactive terminal (TUI) |
| --- | --- | --- |
| Where to work | Windows x64. See the conversation, task tree and project changes side by side. | Windows, macOS and Linux. Work from the keyboard, including over SSH. |
| Following a task | Collapse the sidebar for more reading space. Scroll up or select text to [pause automatic scrolling](docs/wiki/installation.md#阅读根输出与历史) while a reply streams in. | [Search commands](docs/wiki/usage.md#命令搜索与终端偏好), find pending items by project, and [inspect subtasks and diffs](docs/wiki/usage.md#审阅记录和差异). |
| Building a Stars workflow | Drag nodes, connect steps and see parallel branches on a [zoomable canvas](docs/wiki/configuration.md#编辑工作流图). | [Edit nodes, ports and connections](docs/wiki/usage.md#编辑星链图) with the keyboard, then review results in the execution graph. |
| Adding media | [Paste a screenshot or drag in images](docs/wiki/installation.md#发送图片), or select a short video. | Enter the [path to an image or short video](docs/wiki/usage.md#普通对话媒体) and review it before uploading. |

**Pick up the same task in either interface.** For example, start a workflow on the desktop, close the window, then follow progress and handle approvals in the terminal. Use matching versions on the same machine, under the same OS account and configuration directory, so both connect to the same [persistent local Core](docs/wiki/usage.md#跨端续聊与接管). For scripts and automation, use the [command-line interface (CLI)](docs/wiki/usage.md#cli).

## Prompts by model and project

Each model keeps its [global prompt](docs/wiki/skills.md#模型提示词) across projects. Individual repositories can add their own instructions. A review model might always cite the affected code and steps to reproduce a bug, then also check for duplicate charges in a payments project.

![Payments example. Model A reproduces bugs and makes minimal fixes, with extra tests for timeout retries. Model B cites files, lines and reproduction steps, with an extra check for duplicate charges.](docs/assets/model-prompts.svg)

StarsCode applies the right prompt when a chat starts, a model changes or a subagent takes on a task. Preview instructions locally before sending, then [review their sources by turn](docs/wiki/installation.md#核对本轮模型与规则) to see what was overridden or trimmed.

## The native agent and its subagents

**The StarsCode native agent connects directly to model APIs.** It can explore a repository in read-only mode to assess the impact of a change, or edit files, run commands and test the result. [Project rules and skills](docs/wiki/skills.md) capture team conventions, and [MCP](docs/wiki/tools.md#mcp) adds external tools.

- **Debugging from screenshots and recordings.** Vision models can compare [UI screenshots](docs/wiki/installation.md#发送图片) with the code behind them. The Gemini API also supports [short videos](docs/wiki/installation.md#发送短视频与追问) of the steps that led to a bug.
- **Parallel subagents.** In Agent mode, the lead agent can send subagents to investigate the frontend, backend and tests in parallel, then bring their findings together.
- **Pick up long tasks where you left off.** [Task notebooks](docs/wiki/installation.md#查看任务记录) are scoped to individual conversations. After context compaction, the native agent can revisit your requirements, completed steps and plans for the next turn.
- **One model, different roles.** [Role templates](docs/wiki/configuration.md#角色模板) define responsibilities, prompts, model choices and tool permissions. A developer can edit code while a reviewer focuses on spotting problems.
- **Reusable assignments.** Choose separate models for main tasks, subtasks, web research, compression and image generation. On [desktop](docs/wiki/installation.md#新建线程与发送下一轮) and in the [terminal](docs/wiki/usage.md#本轮选项与常用组合), adjust a single turn or [save a model and role preset for a project](docs/wiki/configuration.md#常用组合).

![Example of parallel investigation. Frontend and backend subagents check an upload request. The lead agent compares their findings and spots a field name mismatch.](docs/assets/agent-delegation.svg)

## Official coding agents on the same team

StarsCode integrates with [Codex, Claude Code, Kimi Code and Antigravity CLI](docs/wiki/configuration.md#官方-agent-实例) and supports [ACP-compatible coding agents](docs/wiki/configuration.md#通用-acp-程序). The native agent, Codex and Claude Code can [delegate subtasks to each other](docs/wiki/tools.md#普通任务分派). In new sessions, Codex, Claude Code and compatible ACP agents with permission to delegate can assign several independent subtasks at once. Follow each one in the task tree or cancel it without stopping the others.

When you switch agents, you can [preview and choose what to share](docs/wiki/installation.md#预览与确认交接). If the agent can’t resume its session or StarsCode can’t verify the original thread when you switch back, you can confirm a new backend thread and continue in the same StarsCode chat with the requirements, progress and review notes you selected.

<details>
<summary>Example · Three agents fix out-of-order search results</summary>

![Example handoff. The native agent spots out-of-order search results, Codex fixes the bug and Claude Code verifies the change. The handoff text can be previewed and filtered.](docs/assets/agent-handoff.svg)

</details>

## Stars · Custom multi-agent workflows

Build and run workflows on the [desktop](docs/wiki/installation.md#启动工作流) or in the [interactive terminal](docs/wiki/usage.md#终端群星工作台). Choose a project or Git worktree, then start with one of [six presets](docs/wiki/configuration.md#从群星预设新建) or customize the roles, models and connections between steps. Track progress across projects, review results and handle approvals. You can also [add requirements](docs/wiki/installation.md#给星链补充要求) without interrupting the current step.

The supervisor assigns work, checks the evidence returned by each agent, and shows which requirements were verified and which still need review. You control whether agents share their reports and text outputs. With strict acceptance enabled, you decide whether to accept any gaps in the evidence.

In this example, a reviewer can send code back for changes. You can also add a human checkpoint before delivery.

![An example workflow with planning, implementation, review, revisions and an optional human checkpoint.](docs/assets/constellation-workflow.svg)

## What you can do in both interfaces

- **Guide work in progress.** [Connect an official agent or a model API](docs/wiki/usage.md#在终端添加和管理连接), then add instructions on [desktop](docs/wiki/installation.md#运行中发送引导) or in the [terminal](docs/wiki/usage.md#运行控制与回执). Both interfaces show whether the session supports steering the current turn or queuing a follow-up.
- **Parallel experiments.** Create Git worktrees on [desktop](docs/wiki/installation.md#独立工作树) or in the [terminal](docs/wiki/usage.md#终端工作树) to keep each branch’s uncommitted changes in its own directory.
- **Discuss a change.** Quote a Git diff line with its file name and line number in a draft on [desktop](docs/wiki/installation.md#查看项目改动) or in the [terminal](docs/wiki/usage.md#审阅记录和差异). You can [rewind code and conversation history independently or together](docs/wiki/usage.md#回滚轮次).
- **Follow up across projects.** Use the [desktop review queue](docs/wiki/installation.md#待办与失败清单) or [terminal session directory](docs/wiki/usage.md#跨项目会话目录) to find questions, approval requests and failed tasks in loaded sessions.
- **Track usage and costs.** Inspect a turn on [desktop](docs/wiki/installation.md#查看逐轮用量) or in the [terminal](docs/wiki/usage.md#终端用量与配额) to see models, token counts and cache usage for the main task and its subtasks. Model summaries show provider-reported charges separately from estimates based on public rates.

The local Core starts on demand and exits when idle. The desktop app uses Windows WebView2. [Memory measurements under parallel workloads](docs/wiki/faq.md#桌面内存占用)

## Install StarsCode

- **Desktop and terminal on Windows x64.** The [desktop installer](docs/wiki/installation.md#windows-桌面安装包) includes the GUI and `starscode.exe`, which runs the TUI, CLI and local Core. It leaves `PATH` unchanged. You don’t need a separate terminal install.
- **Terminal only.** Use [Scoop](docs/wiki/installation.md#包管理器) on Windows or [Homebrew](docs/wiki/installation.md#包管理器) on macOS and Linux systems that support this cask. You can also use an [install script](docs/wiki/installation.md#下载发布包的安装器) or a [standalone archive](docs/wiki/installation.md#终端压缩包).

[First run](docs/wiki/installation.md#首次启动) · [FAQ](docs/wiki/faq.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md) · [Apache-2.0](LICENSE)
