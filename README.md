![StarsCode](docs/assets/hero.svg)

**StarsCode is a local-first coding workbench where multiple agents plan, implement and review changes together.**

[简体中文](README.zh.md) · [Wiki](docs/wiki/README.md) · [Releases](https://github.com/yyZe0122/StarsCode/releases) · [Changelog](docs/history/changelog/) · [Security](SECURITY.md)

## Core Capabilities

- **Use the [Agent and Stars panels](docs/wiki/installation.md#切换工作台).** In Agent, chat through a Native model API, an official coding agent or a trusted local ACP program. Use Role and Subagents to override the prompt or child model for a task, follow the task tree and inspect Git diffs.
- **Run workflows in Stars.** Manage stars and planets in Roles. Choose a preset or [connect nodes](docs/wiki/installation.md#管理工作流模板) in Chains. Launch tasks, inspect artifacts, approve work and request revisions in Console. Automation history stays separate from regular chats.
- **Switch agents in one conversation.** If a connection becomes unavailable and its saved identity is intact, choose another model to take over a regular chat’s text history. If delivery is uncertain, verify the original receipt first. Without a role template, [preview and edit shared context](docs/wiki/installation.md#管理共享资料) before handing off text. Attachments stay behind. Authorized lead agents can retrieve excerpts in read-only mode.
- **Set prompts, permissions and usage access.** Write [per-model instructions](docs/wiki/skills.md#模型提示词) and limit tools by [role](docs/wiki/configuration.md#角色模板). Check [Codex and Antigravity quotas](docs/wiki/installation.md#用量与配额) on demand and inspect model calls and cache hit rates. Usage access is on by default and can be disabled per instance. Quotas are never polled in the background.
- **Move between desktop and terminal.** The lightweight Windows app uses WebView2, defaults to dark mode and offers six light and dark palettes, autosave and quick navigation with `Ctrl+K`. Both the desktop app and TUI let you [browse by turn](docs/wiki/installation.md#阅读根输出与历史). Expand the execution summary after a turn ends to inspect thinking and tool activity. Close the window and [take over a running task in the TUI](docs/wiki/usage.md#跨端续聊与接管) on the same machine with the same account and configuration.
### Platform & workflow highlights in v2.2.0

- **Follow busy conversations independently.** [Local IPC 2.0](docs/wiki/architecture.md#本机-ipc-线协议) uses six capability groups and a [shared contract](protocol/ipc-contract.json) for Go, Rust and TypeScript. Root events arrive in batches with cumulative acknowledgements. A slow subscription recovers from a fresh snapshot while other streams and commands continue on the same connection. Upgrade the clients and Core together.
- **Read saved conversations even if a driver is removed.** [History replay](docs/wiki/architecture.md#轮次绑定与历史重放) uses committed records without loading the current model configuration or launching a backend. Resuming a turn requires a registered driver. If it is missing, Core returns `unknown_driver` and keeps the original binding.

- **Review and rewind.** Inspect a turn’s diff on desktop, or enter `/rewind` on desktop or in the TUI. Restore code, rewind the conversation, or do both. Outside Git, only Native Write/Edit changes are protected. At a human gate, inspect the authorized artifact and attempt diff and send feedback with a denial.
- **Manage history and workspaces.** [Archived conversations](docs/wiki/installation.md#改名与删除会话) stay archived until you restore or permanently delete them. Choose a local editor by path or start a separate Git worktree, compare changes with its base and clean up the directory while keeping the branch.
- **Manage MCP servers.** In Settings → Tools & MCP, edit server connections and tool filters. Use `mcp_probe` to list tools on a saved server. Probing can start a local program or connect to a remote service.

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

Delegation requires `Task` permission. Generic ACP subtasks require a shared workspace, no role template and a parent that does not require approval. Both ACP variants and Antigravity CLI can receive additional rules with the input. Only Native enforces `chat.max_iterations`. Antigravity CLI accepts text only and denies operations that need live approval. [Driver capabilities and limits](docs/wiki/architecture.md#core-driver-注册与能力)

## Local-First & Permissions

The local Go Core starts on demand, schedules tasks, saves conversations and exits when idle. StarsCode has no remote-control endpoint, cloud relay or usage telemetry. It separates official agent environments by instance and keeps credentials separate in isolated sign-in mode. Your chosen providers, agents and online tools may send task data to their services. A configured [compaction model](docs/wiki/configuration.md#交接时的压缩) may receive selected excerpts in a separately billed request. [Security and privacy](SECURITY.md)

**In v2.2.0, regular chats and Constellation workflows default to Full Access on new and manually resumed turns.** Agents can run commands and write outside the workspace as your OS user without prompting. Review project trust and configure [`deny` and `ask` rules or official instance approval](docs/wiki/configuration.md#权限档位与工具规则) as needed. Role and parent limits, mandatory approvals and workflow human gates still apply. Use Native with `--mode plan` for strict read-only work. Generic ACP programs manage their own permissions.

**Platform storage.** The persistent Core uses six SQLite tables in WAL mode at `<config>/platform/v2/core.db` as the sole source of platform state. Native keeps its private session store. Inputs, media, workflow artifacts, frozen templates and file snapshots remain separate. Back up the whole configuration directory. If the database is missing and older platform tree or routing JSONL logs exist, startup stops and preserves the files. There is no legacy reader or automatic import. Use a separate `STARSCODE_HOME` for a fresh setup. `--ephemeral` uses a private `:memory:` connection. IPC clients can check a write after a restart or tree deletion with [`get_command_receipt`](docs/wiki/architecture.md#跨重启核实写回执). Never resend an unknown operation automatically.

## Install

[Latest stable release · v2.2.0](https://github.com/yyZe0122/StarsCode/releases/tag/v2.2.0) · [Release notes](docs/history/changelog/v2.2.0.md#highlights) · [Windows x64 desktop installer (unsigned)](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode-desktop_2.2.0_windows_amd64_unsigned.exe)

| Terminal | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/starscode_2.2.0_linux_arm64.tar.gz) |

Verify the download against the [SHA-256 checksums](https://github.com/yyZe0122/StarsCode/releases/download/v2.2.0/checksums.txt) before installation. See the [installation guide](docs/wiki/installation.md) for setup, [upgrade checks](docs/wiki/installation.md#升级前核对) or [building from source](docs/wiki/installation.md#从源码构建).

## Documentation

[Wiki](docs/wiki/README.md) · [Changelog](docs/history/changelog/) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache-2.0 License](LICENSE)
