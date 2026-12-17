![StarsCode](docs/assets/hero.svg)

**StarsCode is a local-first coding workbench where multiple agents plan, implement and review changes together.**

[简体中文](README.zh.md) · [Wiki](docs/wiki/README.md) · [Releases](https://github.com/yyZe0122/StarsCode/releases) · [Changelog](docs/history/changelog/) · [Security](SECURITY.md)

## Core Capabilities

- **Work with multiple agents.** Connect the Native agent directly to model APIs, use official coding agents or add a trusted local ACP program. Follow each subtask in the task tree and inspect Git diffs alongside the conversation.
- **Reuse a Constellation workflow.** Start from a preset or connect roles on the [canvas](docs/wiki/installation.md#管理工作流模板). Choose a model for each step or let StarsCode select one. Set dependencies, review loops and optional human checkpoints.
- **Switch agents in one conversation.** In a regular chat without a role template, [preview and edit shared context](docs/wiki/installation.md#管理共享资料) before handing off text. Attachments stay behind. Authorized lead agents can retrieve excerpts in read-only mode.
- **Set prompts, permissions and usage access.** Write [per-model instructions](docs/wiki/skills.md#模型提示词) and limit tools by [role](docs/wiki/configuration.md#角色模板). Check [Codex and Antigravity quotas](docs/wiki/installation.md#用量与配额) on demand and inspect model calls and cache hit rates. Usage access is on by default and can be disabled per instance. Quotas are never polled in the background.
- **Move between desktop and terminal.** The lightweight Windows app uses WebView2, defaults to dark mode and offers six light and dark palettes, autosave and quick navigation with `Ctrl+K`. Close the window and [take over a running task in the TUI](docs/wiki/usage.md#跨端续聊与接管) on the same machine with the same account and configuration.

## Constellation Workflows

![Gemini coordinates a CSV export. Codex implements it and Claude Code reviews it. Changes can go back to Codex before an optional human checkpoint.](docs/assets/constellation-workflow.svg)

1. **Gemini defines the acceptance criteria.** In a regular Native chat, ask Gemini to analyze a [short screen recording](docs/wiki/installation.md#发送短视频与追问). Use its written criteria to [start the workflow](docs/wiki/installation.md#启动工作流). The Gemini **star** assigns the work. The CSV should include only orders the user can see that match the active filters.
2. **Codex implements and tests the export.** The first **planet** reuses the order list’s access checks and filters, adds tests and sends the changed paths and results to the reviewer.
3. **Claude Code reviews independently.** Ask the second planet to review without editing. If it finds a missing status filter, it sends the task back to Codex. After approval, an optional human checkpoint lets you inspect the diff, summary and test results before accepting the work.

## Supported Agents

| Agent | Delegate / run subtasks | Constellation | Strict `plan` | Approval bridge required | Recall context |
| --- | --- | --- | --- | --- | --- |
| Native API | Yes / Yes | Yes | Yes | No | Yes |
| Codex | Yes / Yes | Yes | No | Yes | Yes |
| Claude Code | Yes / Yes | Yes | No | Yes | Yes |
| [Generic ACP](docs/wiki/configuration.md#通用-acp-程序) | Conditional / Conditional | No | No | Yes | No |
| Kimi Code (ACP) | Root only | No | No | Yes | No |
| Antigravity CLI | Root only | No | No | No | No |

All six support [text handoff](docs/wiki/installation.md#预览与确认交接) between regular chat turns. Resuming an earlier thread requires verification and, for generic ACP, negotiated resume support. Agent handoff is unavailable in workflows.

Delegation requires `Task` permission. Generic ACP subtasks require a shared workspace, no role template and a parent that does not require approval. Both ACP variants and Antigravity CLI require an empty effective rule set. Antigravity CLI accepts text only and denies operations that need live approval. [Driver capabilities and limits](docs/wiki/architecture.md#core-driver-注册与能力)

## Local-First & Permissions

The local Go Core starts on demand, schedules tasks, saves conversations and exits when idle. StarsCode has no remote-control endpoint, cloud relay or usage telemetry. It separates official agent environments by instance and keeps credentials separate in isolated sign-in mode. Your chosen providers, agents and online tools may send task data to their services. A configured [compaction model](docs/wiki/configuration.md#交接时的压缩) may receive selected excerpts in a separately billed request. [Security and privacy](SECURITY.md)

**Codex, Claude Code, Kimi Code and Antigravity CLI request full access by default.** They can run commands as your OS user and write outside the workspace. Before sending a task, you can select **Ask for approval** in [each connection](docs/wiki/configuration.md#官方连接权限). The agent decides when to ask. Only Native `plan` enforces read-only execution. Generic ACP programs manage their own permissions.

## Install

[Latest stable release · v2.1.0](https://github.com/yyZe0122/StarsCode/releases/tag/v2.1.0) · [Windows x64 desktop installer (unsigned)](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode-desktop_2.1.0_windows_amd64_unsigned.exe)

| Terminal | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_arm64.tar.gz) |

Verify the download against the [SHA-256 checksums](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/checksums.txt) before installation. This page describes the current source tree. See the [installation guide](docs/wiki/installation.md) for setup or [build from source](docs/wiki/installation.md#从源码构建) for the latest desktop features.

## Documentation

[Wiki](docs/wiki/README.md) · [Changelog](docs/history/changelog/) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache-2.0 License](LICENSE)
