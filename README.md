# StarsCode

A coding agent written in Go. Explore a codebase, edit files and run commands through an interactive UI or a scriptable CLI.

[简体中文](README.zh.md) · [Documentation](docs/wiki/README.md) · [Releases](https://github.com/yyZe0122/StarsCode/releases) · [Contributing](CONTRIBUTING.md)

## Features

- **Terminal workflow** — switch models, resume task trees, draft the next turn and answer questions without leaving the terminal.
- **Two execution modes** — inspect and plan with `plan`, or let `agent` edit files and execute commands.
- **Workspace search** — `glob` and `grep` respect `.gitignore` by default and report skipped entries and truncation.
- **Your choice of model** — connect OpenAI-compatible Chat Completions, Responses, Anthropic Messages or Gemini services, including compatible local endpoints.
- **Resumable turns** — Persistent TUI and CLI turns run in a local Core that starts on demand. Use the tree and run IDs to follow a turn from another terminal, or pass `--ephemeral` to keep the turn in memory until exit.
- **Optional capabilities** — load file-based skills and MCP servers, delegate child tasks and search the web. Each capability can be disabled in configuration.
- **One Go executable** — `starscode` provides the CLI, TUI and on-demand Core on Windows, Linux and macOS. Windows x64 also has a Chinese-language desktop app.

Conversation storage is local. Model calls and enabled web and MCP tools use the services you configure.

## Installation

The following methods install the standalone Go executable on Windows, Linux and macOS for amd64 and arm64. Go is only required when building from source. For the graphical app, see [Windows desktop](#windows-desktop).

**Windows — [Scoop](https://scoop.sh):**

```powershell
scoop bucket add starscode https://github.com/yyZe0122/scoop-bucket
scoop install starscode/starscode
```

**macOS — [Homebrew](https://brew.sh):**

```sh
brew install --cask yyZe0122/tap/starscode
```

**Linux / macOS — user installer:**

```sh
curl -fsSL https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install-user.sh | sh
```

**Windows PowerShell — user installer without Scoop:**

```powershell
irm https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install.ps1 | iex
```

The user installers download the selected release, verify SHA-256 and preserve existing files in the target configuration directory. Reopen your terminal after installation, then run `starscode version`.

You can also download an archive from [Releases](https://github.com/yyZe0122/StarsCode/releases), verify it against `checksums.txt`, and place `starscode` (`starscode.exe` on Windows) on your `PATH`.

<details>
<summary>Build from source</summary>

To build the current checkout, install **Go 1.26+** and clone the repository:

```sh
git clone https://github.com/yyZe0122/StarsCode.git
cd StarsCode
```

Linux / macOS:

```sh
make build
./bin/starscode version
```

Windows PowerShell:

```powershell
./scripts/dev.ps1 -Action build
./bin/starscode.exe version
```

</details>

See [installation](docs/wiki/installation.md) for updates, install locations and version selection. Before upgrading an existing installation, read the [migration instructions](docs/wiki/installation.md#从旧版迁移) and the version's release notes.

### Windows desktop

[Build the unsigned Windows x64 candidate](docs/wiki/installation.md#windows-桌面开发版) from source as `starscode-desktop_<Version>_windows_amd64_unsigned.exe`. Use a trusted source and check the SHA-256 printed by the packaging script. If a release includes the installer, compare it with that release's `checksums.txt`. A matching hash cannot authenticate the publisher.

The [installer](docs/wiki/installation.md#windows-桌面安装包) reuses an existing WebView2 Runtime. If it is missing, setup asks before downloading Microsoft's online bootstrapper, verifying its Microsoft signature and installing the runtime. If offline or setup fails, restore connectivity or install the Evergreen WebView2 Runtime from Microsoft first, then rerun the full installer.

Setup installs for the current user in `%LOCALAPPDATA%\Programs\StarsCode Desktop`. It leaves `PATH`, your configuration and any separate CLI installation alone. It starts neither the app nor Core. The app uses `STARSCODE_HOME`, which defaults to `%USERPROFILE%\.starscode`. For first use, run `.\starscode.exe config validate` in the installation directory, [complete your configuration](docs/wiki/installation.md#配置与启动) and open **StarsCode Desktop** from the Start menu.

Before [upgrading or uninstalling](docs/wiki/installation.md#手工升级与卸载), resolve pending requests, let active turns finish, close the desktop app, TUI and CLI, and wait for Core to exit normally. Upgrade manually with the new full installer. If files are in use or replacement fails, fix the cause and rerun the full installer. Never replace one executable on its own. Uninstalling keeps your configuration, credentials and sessions.

To start Core, the app requires the adjacent `starscode.exe` to match the SHA-256 embedded at build time. For an existing Core, it checks local identity and negotiates IPC 1.7 capabilities without checking the product version. Once connected, click **本机 Core** (Local Core) to see the IPC version, instance ID and negotiated capabilities. If Core then exits, start the TUI with the same configuration and click **重新连接** (Reconnect).

Enter the absolute path to your workspace, then select a recent thread or enter its tree ID to [view the task tree](docs/wiki/installation.md#查看线程与任务树). The window tracks parent and child task states, pending approvals and questions in real time. It also streams the root task's replies, thinking and tool activity.

[根输出 (Root output)](docs/wiki/installation.md#阅读根输出与历史) starts with up to 8 KiB of reply text. If the connection supports `root_history`, the first history page replaces the excerpt once it loads. If the capability is unavailable or the first read fails, the excerpt stays visible and live output continues.

Click **更早** (Older) or **更晚** (Newer) to browse history. The window keeps up to three pages in memory at a time. Enter a run ID for a read-only view of that turn's output as of the time you opened the thread. Click **返回当前流** (Return to live output) to resume following.

Open a workspace, type a task and press `Ctrl+Enter` to [start a thread or send the next turn](docs/wiki/installation.md#新建线程与发送下一轮). The window keeps drafts and next-turn settings in memory for each workspace and thread. You can draft while a turn runs. Send it manually once the turn ends.

With `turn_selection`, you can enter a full `provider/model` under **下一轮选择** (Next turn settings). Switching backends or changing a Codex or Claude instance or model also requires `turn_handoff`. In that case, `Ctrl+Enter` opens a [handoff preview](docs/wiki/installation.md#预览与确认交接). If you edit the summary, click **重新准备** (Prepare again). Review it and click **确认交接并发送** (Confirm and send). Check delivery under **交接详情** (Handoff details). ACP does not support handoffs.

Switching threads, clicking **新建草稿** (New draft) or closing the window leaves the active turn running. [Confirming cancellation](docs/wiki/installation.md#取消与结果核实) targets the entire active turn even when viewing older output. If the outcome of a send or cancellation is unknown, verify it before trying again.

Under **待处理** (Pending), [review approvals and answer questions](docs/wiki/installation.md#处理审批与提问) one at a time. These items belong to the active turn even while you read older output. Expand a card and check the item ID and task path. For approvals, review the summary and effects, then click **允许本次** (Allow once) or **拒绝** (Deny).

For questions, select one or more options as indicated or type your own answer. Typed text takes precedence. Multiple selections are joined in the order shown, separated by a semicolon and a space. The final answer must be 1–8,192 bytes of UTF-8 text.

Pending items are read-only while disconnected or without `human_interactions`. If another client answers first, the card disappears. If the outcome is unknown, keep the request ID and check whether the item is still pending. Use **重新核实** (Check again) if available. Avoid duplicate submissions.

## Quick start

1. Run `starscode config validate` to create missing templates in `STARSCODE_HOME`, which defaults to `~/.starscode` (`$env:USERPROFILE\.starscode` on Windows).
2. Edit `agent.json` to select your provider and model, and add the API key to `env`. The generated example uses `deepseek1/deepseek-chat`. With that example, configuration validation reports a missing `DEEPSEEK1_API_KEY` until you set it.
3. Run `starscode config validate` to check local configuration, then start `starscode` from the project directory and enter a task. This check does not contact model services.

```sh
starscode
starscode --mode plan
starscode tui --mode plan
starscode --continue
starscode run --mode plan "Explain how this project is organized"
starscode run --continue "Continue the analysis"
starscode run --ephemeral --mode plan "Summarize the working tree"
starscode run --json "Summarize the changes in this workspace"
```

Use `starscode models` to list the main model, models assigned to specific uses and provider catalog entries offline, even with missing API keys. `starscode models refresh` first downloads public model limits anonymously, then prints the local list in the same format to stdout. Cache warnings go to stderr. [Listing models and refreshing metadata](docs/wiki/usage.md#模型列表与刷新)

## Configuration

Persistent and ephemeral TUI and CLI modes use the same `STARSCODE_HOME` setting. `--config-dir` belongs to the internal `core serve` command. `agent.local.json` takes precedence over `agent.json`. Start from the [configuration example](configs/agent.json.example) to use another provider or model.

Local IPC 1.7 clients can request `config_catalog` to compare saved models with the running selection. Persistent Core also offers `config_manage` for first setup, provider and model edits, usage bindings and local `env` credentials. Reads and saves leave the running snapshot unchanged. The first successful load uses the files then on disk. After that, restart Core to adopt changes. [Configuration management](docs/wiki/configuration.md#本机配置管理)

Persistent Core offers four [optional IPC 1.7 commands](docs/wiki/architecture.md#实例检查与元数据刷新), each negotiated separately. `provider_probe` checks a saved instance locally by default. Set `scope=remote` to fetch the first page of an HTTP provider's model list. `provider_models_discover` lists remote candidates without saving them. `model_metadata_refresh` refreshes public model limits for the next snapshot. `official_cli_check` inspects the local installation and contacts the release source only on request. The TUI and desktop client do not expose these commands.

Credential file errors omit the file path. When an API key, custom headers or endpoint query parameters are configured, HTTP adapters replace server error messages with local diagnostics and retain status codes and retry information. [Authentication and error handling](docs/wiki/provider-protocols.md#认证与装配)

`provider.<id>` also accepts official coding agent declarations with `driver` (`codex`, `claude` or `acp`), `executable` and optional `env` entries for `LANG` and `LC_ALL`. ACP additionally uses `acp_profile` to select a verified product. The host derives a private authentication directory for each instance at `<config>/platform/v2/auth/<driver>/<id>/` and assembles a minimal subprocess environment from an allowlist. It loads `<config>/env` into a private lookup table and leaves the host process environment untouched. Official instance preparation rejects `--ephemeral`. [Official instances](docs/wiki/configuration.md#官方-agent-实例)

Core registers four drivers at compile time. Native is the default. Native, Codex and Claude can run as child nodes and dispatch through the host when the current invocation has `Task` permission. ACP accepts root turns only. [Driver capabilities](docs/wiki/architecture.md#core-driver-注册与能力)

For each Codex root or child invocation, Core starts a managed stdio app-server from the locally installed official `codex-cli 0.171.0` and binds it to an official thread. Codex requires persistent `agent` mode with file-write, shell and MCP permissions and declares `StrictPlan=false` and `HostTasks=true`. On open and resume, the driver verifies the full `workspaceWrite` sandbox policy, including workspace-only write access, `networkAccess=false` and temporary-directory exclusions. It also verifies the `untrusted` approval policy, the `user` reviewer, file-based credential storage, disabled built-in agents and the feature flags for MCP approvals and ordinary questions. [Codex app-server driver](docs/wiki/architecture.md#codex-app-server-驱动)

When a new Codex thread has `Task` permission, the driver registers the host `task` tool through `dynamicTools` and handles calls via `item/tool/call`. The original parent resumes a child by its StarsCode `task_id`. The Codex driver sends the committed official thread UUID in `thread/resume` and omits `dynamicTools`. Core rejects resumption if the thread registered `task` and the current invocation lacks `Task` permission. A thread created without the tool resumes without it. [Codex host tasks](docs/wiki/architecture.md#codex-宿主子任务)

Core runs the locally installed official Claude Code `2.1.332` over streaming stdio in persistent `agent` mode. The driver isolates authentication with `CLAUDE_CONFIG_DIR`, binds each root or child to an official session UUID and delivers the current rules on every invocation. With `Task` permission, it exposes `mcp__starscode__task` through SDK MCP. The original parent resumes the same child with its StarsCode `task_id`. [Claude Code CLI driver](docs/wiki/architecture.md#claude-code-官方-cli-驱动) · [Claude Code instance setup](docs/wiki/configuration.md#claude-code-实例)

On native Windows, the Claude driver enables one-time official approvals. Each approval authorizes the current tool call and grants no persistent permissions. Approved shell commands run with the current operating system user's permissions. Native Windows provides no OS-level filesystem or network sandbox. [Claude Code approvals](docs/wiki/architecture.md#claude-原生审批与提问)

Core runs ACP v1 over managed stdio for persistent `agent` root turns. Set `acp_profile` to `kimi-code` and use the official Kimi Code CLI `2.9.1` native executable for your platform. The driver checks its SHA-256, isolates authentication and verifies the selected model and `default` permission mode. The profile rejects nonempty StarsCode rules and supports resuming a verified rule-free session after Core restarts. [ACP driver](docs/wiki/architecture.md#acp-官方本机实例驱动) · [Kimi Code instance setup](docs/wiki/configuration.md#kimi-code-acp-实例)

StarsCode asks for one-time decisions on the permission requests Kimi Code sends for the active turn. Under Kimi Code's default policy, some read-only shell commands, qualifying `Write` and `Edit` calls in POSIX Git working trees, and the built-in `Agent` tool may run with direct approval from Kimi Code. StarsCode provides no additional OS-level sandbox for ACP. ACP roots cannot participate in handoffs or delegate host tasks. [ACP approvals](docs/wiki/architecture.md#acp-原生审批)

Local IPC 1.7 clients can use persistent Core to manage [agent profiles](docs/wiki/configuration.md#角色模板) and [workflow templates](docs/wiki/configuration.md#工作流模板) at global, workspace and project scope. In an ordinary task tree, select a root profile with `start_turn.profile_ref` or a child profile with the hosted `task.profile_ref` argument. Core pins the revision at first admission and resumes from a frozen copy. [Template commands and preflight](docs/wiki/architecture.md#模板接口与预检)

**Images and short videos** are available through Native over [local IPC 1.7](docs/wiki/architecture.md#会话媒体). Chat and Responses accept images. Responses can generate a single WebP on request, and Gemini can analyze short videos. Add at most one attachment per turn. Enable `imageInput`, `imageOutput` or `videoInput` on the [selected model](docs/wiki/configuration.md#http-provider). All three default to off. Clients can read committed media from the same tree in chunks. Only persistent Core can export a generated image to a new workspace file. The CLI, TUI and desktop client have no controls for these operations.

**To run a workflow**, a Go client can check each node with `workflow_preflight` and then call `workflow_start` to create a tree. Core freezes the graph and all profiles together. The star delegates one step at a time through the [hosted task tool](docs/wiki/tools.md#工作流监督). Planets can process a user-supplied image or video, deliver versioned text, generate an image or forward the original video. Human gates allow approval or rework. Use the returned `tree_id` with `workflow_view` and `workflow_subscribe` to follow progress across runs. After a persistent Core restart, use `workflow_decide` for pending decisions. If a run lost its lease, verify its external effects before calling `workflow_resolve_run`. Ephemeral Core discards the instance on exit. The CLI, TUI and desktop client have no controls for starting workflows, viewing graphs or resolving workflow decisions. [Workflow execution and control](docs/wiki/architecture.md#工作流运行与控制)

On each root or child invocation, StarsCode reads `AGENTS.md` rules under `<config>` and in the actual checkout's `.starscode` directory. Each scope applies defaults, provider instance, full model reference and task role in that order. A selected profile adds its `initial_prompt` between the two scopes. Later named blocks take precedence. Core hashes the final rule text with SHA-256. [Runtime rules](docs/wiki/skills.md#运行规则)

Native models get a bounded list of skill IDs and descriptions and can load skill bodies on demand. The TUI's `/skills` catalog and `chat.commands` completion are specific to Native. Runtime rules and Native templates remain available when file skills are off. [Rules, skills and templates](docs/wiki/skills.md)

`chat.max_iterations` defaults to `0`, which leaves turns without a step limit. Values from `1` to `256` cap the logical model requests shared by a Native submission and its child tasks. Core requires unlimited steps for Codex, Claude and ACP invocations. The default active-time limit is 30 minutes. Core pauses the requesting task's active-time budget while it waits for a reply and to regain its execution slot. Native also stops after three consecutive identical tool batches or three repetitions of an alternating pair. [Chat settings](docs/wiki/configuration.md#chat)

The first root turn with recorded limits fixes `chat.task.max_depth` (default `5`, `0` for root only) and `chat.task.max_tree_nodes` (default `128` distinct nodes across turns, including the root) for the Core tree. Core checks these limits, ancestor permissions, remaining steps and active time, and inherited deadlines in one atomic admission. [Core task tree admission](docs/wiki/architecture.md#core-任务树准入)

`chat.task.max_concurrency` sets the number of execution slots shared by all workspaces and trees in a Core instance (default `2`, range `1`–`16`). A parent waiting for children yields its slot and rejoins the FIFO queue after they settle. Native, Codex and Claude can delegate to each other, so a single slot can run a tree such as `Native → Codex → Native`, `Native → Claude → Codex` or `Native → Claude → Native`. [Core task scheduling](docs/wiki/architecture.md#core-执行槽调度)

In persistent Core, a Native, Codex or Claude parent can pass `worktree: true` to its task tool to request a sibling checkout for a Native child. Core pins the parent workspace's Git repository and current commit at admission and creates a detached checkout at `<config>/platform/v2/worktrees/<tree_id>-<task_id>`. It registers the checkout only with the verified repository, including when repositories are nested, and rejects new allocations from managed worktrees. The isolated task and descendants sharing its directory use file tools within the checkout, excluding `.git`, with Shell and MCP disabled. Confirmed checkouts survive task completion, failure, cancellation and Core restarts. [Core worktrees](docs/wiki/architecture.md#core-同级-worktree)

Core cancellation cascades from a root or selected subtree to its active descendants. The affected calls share a three-second cleanup window from the first effective trigger for process termination, final writes and lease release. Session I/O lock waits respect that deadline. Healthy MCP connections can be reused when resuming a child task and close concurrently on shutdown. [Execution and cancellation](docs/wiki/architecture.md#错误与取消)

`internal/platform/proctree` manages interactive stdio through `StartInteractive`. Windows binds the suspended process to a Job Object with `KILL_ON_JOB_CLOSE` before resuming it. Unix uses `Setpgid` to create a process group and confirms group exit when `kill(-pgid, 0)` returns `ESRCH`. `ShutdownContext` requests graceful shutdown and follows the same shared deadline when given a Core cleanup context. Native Shell and stdio MCP use `Start`. [Managed subprocesses](docs/wiki/architecture.md#受管子进程启动与回收)

The following switches default to `true`, including when omitted. Set a switch to `false` to disable that capability. Existing sessions remain stored.

| Capability | Configuration key |
| --- | --- |
| File skills | `chat.skills.enabled` |
| Child tasks | `chat.task.enabled` |
| Web search, extraction and web child tasks | `chat.web.enabled` |
| MCP integrations | `mcp.enabled` |
| Automatic context compaction | `chat.compaction.enabled` |

The TUI's `/compact` only displays a reminder that compaction runs automatically. The Native session log stores the original transcript and publishes each summary with an anchor marking the last record it covers. [Context compaction](docs/wiki/architecture.md#上下文与压缩)

Core loads and caches its configuration snapshot on the first operation that resolves turn selection (including starting a turn or preparing a handoff). Missing credentials for the main model or an enabled capability block snapshot loading; other affected models report their resolution error when Core resolves them. Restart Core after changing a loaded configuration or its credentials. [Configuration](docs/wiki/configuration.md)

Declare custom task roles such as `reviewer` in the optional top-level `roles` array. Set model defaults by purpose under `models`. [Task roles](docs/wiki/configuration.md#任务角色)

## Working with the agent

| Native mode | Behavior |
| --- | --- |
| `agent` — default | Runs Native tools directly with your current OS account's access, including file changes and shell commands. |
| `plan` | Allows inspection, search and discussion. The tool registry blocks file changes, shell and MCP. |

`read` streams UTF-8 pages with a 16 KiB JSON cap. A default read scans files up to 8 MiB to record a full SHA-256. Use `page_only: true` for a fast page or start with `offset_bytes: 0` and follow `next_offset_bytes` to page through large files.

The built-in `write` and `edit` tools check existing files against a SHA-256 from the current session or an explicit `expected_sha256`. With either proof, a missing file or parent directory causes a deletion conflict. New files are created exclusively, preserving any directory entry that another process creates first. [File tools](docs/wiki/tools.md#文件命令与网页)

### Core TUI

`starscode`, `starscode [TUI flags]` and `starscode tui [flags]` all open the Core TUI and require terminal input and output. Start with a blank draft, use `--session T` to open a v2 tree in the current workspace by its 32-character lowercase hexadecimal ID, or use `--continue` to open the most recently active tree there. `--model` and `--mode` stage the next turn's selection. The first send from a blank draft creates a tree. Type `/` to browse built-in commands. [TUI flags and commands](docs/wiki/usage.md#tui-操作)

| Key or command | Action |
| --- | --- |
| `Ctrl+S` / `/sessions` / `/resume` | Browse and open v2 roots in the current workspace |
| `Ctrl+L` / `/model` | Choose a backend and model for the next turn, including manual `provider/model` entry |
| `Tab` / `/mode` | Stage `agent` or `plan` for the next turn |
| `Ctrl+O` | Browse and expand root output blocks |
| `PgUp` / `PgDn` | Scroll root output. At the top, `PgUp` loads older pages. At the bottom, `PgDn` reloads evicted newer pages |
| `F5` | Browse the nested task tree |
| `F6` | Open approval and question cards. Use `←` / `→` to switch cards |
| `F7` | View handoff details for the displayed turn |

When opening a tree, the Core TUI shows the `root_view` excerpt of up to 8 KiB while subscribing to live output. If `root_history` is available, the first history page replaces the excerpt in place. If the capability is unavailable or the first read fails, the excerpt and any truncation notice stay visible and the live subscription continues.

You can page through committed root output with up to three history pages in memory. Evicting a page releases its source records and rendered lines. Loading pages preserves your scroll position and the expanded or collapsed state of output blocks. The view follows new output only when you are already at the bottom. The TUI paints streaming reply and thinking text incrementally on a 50 ms timer and finalizes the current reply segment as Markdown at `assistant_end`. [History and live output](docs/wiki/usage.md#历史与实时输出)

While a turn runs, text stays in the editor as a draft for that tree. Press Enter after the turn reaches a terminal state to send it. `/new` and session switching leave the current view while the running turn continues. On an idle tree, submitting a backend change or a change to an official instance or model opens the handoff confirmation panel. Press `e` in the preview to edit the summary. Supported handoffs are among Native, Codex and Claude. [Root turn handoff](docs/wiki/architecture.md#根轮交接与后端切换)

In a running view, Esc first closes any open panel or completion list. With those closed, press Esc to prompt for cancellation of the current turn, then press Esc or Enter to confirm. In persistent mode, `Ctrl+C`, `/quit` and a catchable terminal close detach without confirmation and leave the active turn running. After exiting the alternate screen, the TUI writes `starscode attach T R` and `starscode cancel T R` with the full IDs to stderr if it is writable and the current view has a known active turn. Run those commands with the same `STARSCODE_HOME`. [TUI exit and cancellation](docs/wiki/usage.md#退出与取消)

### CLI and ephemeral mode

For scripts, use `starscode run` and put flags before the task text. `--driver native|codex|claude|acp` selects the backend. `run` accepts the same v2 session targets as the TUI. `run --json` and `attach --json` emit one JSON event per line. [CLI usage](docs/wiki/usage.md#cli)

The start receipt prints the tree ID `T` and run ID `R` on stderr. Ctrl+C, SIGTERM or a closed output pipe detaches a persistent CLI. Use `starscode attach [--json] T R` to follow that turn again, or `starscode cancel T R` to request cancellation. The persistent CLI shows pending approvals and questions on stderr while it waits for another client to reply. [CLI and TUI usage](docs/wiki/usage.md)

`starscode tui --ephemeral` and `starscode run --ephemeral` each start a Native-only Core in the client process. Trees and conversations live in memory and are released on exit without writing runtime state or printing attach or cancel commands. The ephemeral TUI enables Native `ask_user` for root and child tasks. The ephemeral CLI leaves it disabled by default. `--ephemeral`, `--session` and `--continue` are mutually exclusive. `--mode` still controls workspace tool access. [Ephemeral sessions](docs/wiki/database.md#临时会话)

## Documentation

Double-click `docs/wiki/index.html` to read the wiki offline, or run `start-wiki.cmd` or `python scripts/serve_wiki.py` from the repository root to browse it locally.

- [Getting started](docs/wiki/installation.md) and [configuration](docs/wiki/configuration.md)
- [Tools](docs/wiki/tools.md), [rules and skills](docs/wiki/skills.md)
- [Architecture](docs/wiki/architecture.md), [provider adapters](docs/wiki/provider-protocols.md) and [session storage](docs/wiki/database.md)
- [Contributing](CONTRIBUTING.md) and [release process](docs/release.md)

The Core TUI and the [Windows desktop bridge](docs/wiki/architecture.md#windows-桌面桥) negotiate IPC 1.7 with required `tree` and `root_view` capabilities. They request `latest_root`, `list_roots`, `turn_selection`, `human_interactions`, `turn_handoff` and `root_history` as optional capabilities. `run`, `attach`, `cancel` and the ephemeral CLI use IPC 1.6 and require all five capabilities `tree`, `turn_selection`, `turn_rules`, `human_interactions` and `latest_root`. [Local IPC protocol](docs/wiki/architecture.md#本机-ipc-线协议) · [Current backlog](docs/backlog/current.md)

Persistent CLI and TUI sessions use trees under `<config>/platform/v2/trees/`. The `sessions` key in `starscode paths` points to this directory. Core keeps Native model context in its private store under `<config>/platform/v2/native-sessions/`. Committed v2 runs, handoffs and child tasks replay using the published record rules, so their history remains readable when a driver is removed. [Session storage](docs/wiki/database.md)

Core supports local IPC 1.7, including bounded JSON frames, version negotiation, idempotent commands and resumable tree subscriptions. A connection that negotiates `turn_deadline` can set a server-side wall-clock deadline with the optional `start_turn.timeout_ms` (1–86,400,000 ms). `turn_rules` allows paged queries of committed rule summaries and delivery states. [Local IPC protocol](docs/wiki/architecture.md#本机-ipc-线协议)

Local IPC 1.7 clients can negotiate `diagnostics_logs` alone on a dedicated connection to page through redacted Core diagnostics and subscribe to new entries. Persistent Core rotates files under `<config>/platform/v2/logs/`. With `--ephemeral`, Core keeps only the latest 1,024 entries in memory. The CLI, TUI and desktop client have no log viewer. [Querying and subscribing to diagnostics](docs/wiki/architecture.md#诊断日志查询与订阅)

Connections that negotiate `latest_root` can query the most recently active v2 root for an absolute workspace path. Core ranks matching trees by the timestamp of each tree's last committed event using read-only access to their log boundaries. [Latest root query](docs/wiki/architecture.md#最近根查询)

IPC 1.7 clients can independently negotiate `list_roots` to read up to 50 recently active v2 roots for a workspace. Each row contains a root ID and its last committed event time. The result includes `truncated` and `partial` flags. [Workspace root list](docs/wiki/architecture.md#工作区根列表查询)

Connections that negotiate IPC 1.7 and `root_view` can query a v2 root by workspace and tree ID. The response includes the committed run, effective binding, task states, pending interactions and up to 8 KiB of root reply text. Core confirms a cold tree before returning its head, so the client can subscribe directly from `head_seq`. [Root view query](docs/wiki/architecture.md#根线程首屏查询)

Persistent and ephemeral Core instances offer four independent, optional IPC 1.7 capabilities. Go clients can page through workspaces and titled sessions with `workspace_index`, rename or delete idle sessions with `session_manage`, read recorded user input and task invocations with `task_history`, and cancel a specific child invocation and its descendants with `task_cancel`. The CLI, TUI and desktop client do not expose these operations. [Workspace and session management](docs/wiki/architecture.md#工作区与会话管理) · [Task history and cancellation](docs/wiki/architecture.md#任务历史与取消)

Persistent Core keeps a private local copy of eligible user input and delegation prompts across restarts. For delegation prompts over 1 MiB, it keeps only the prefix. The first user message can supply the session title. Default root history and ordinary tree subscriptions omit these input records and titles. With `--ephemeral`, Core can access only its own in-memory sessions and discards them on exit. [Input storage and privacy](docs/wiki/database.md#输入归档与隐私)

At an idle root-turn boundary, Core clients that negotiate `turn_handoff` and `turn_selection` can switch among Native, Codex and Claude within the same task tree. Use `prepare_handoff` to preview a draft or prepare edited text, confirm it in the next `start_turn.handoff`, and check delivery with `get_turn_handoff`. The target opens a fresh backend session. The root switches once `handoff.applied` commits. Core stores only handoff metadata, including SHA-256 digests, in the tree log. [Root turn handoff](docs/wiki/architecture.md#根轮交接与后端切换)

Core records Codex and Claude Code native approvals and questions, including Claude's `can_use_tool` and `AskUserQuestion`, in the M2.6 ledger. The same ledger handles ACP `session/request_permission` approvals and Native `ask_user` questions. Each `approval` or `question` carries the full `lineage` from the root to the requesting call. An interaction from a grandchild carries three lineage entries through the mixed tree. Codex approvals cover command execution, file changes and MCP tool calls that can be matched to the active turn. An `allow` decision authorizes only that operation. Clients that negotiate `human_interactions` on IPC 1.4 or later can take over a pending item with `get_interaction` and reply with `answer_approval` or `answer_question`. Core consumes each item atomically at most once. Once Core confirms the request, the calling task yields its slot and pauses its own active-time budget until it regains a slot to receive the reply. Running siblings keep counting active time, and server-side deadlines continue to run on wall time. [Core human interactions](docs/wiki/architecture.md#core-人工交互)

`internal/core` runs Native, Codex and Claude task trees and ACP root turns over local IPC. Core resolves the turn selection and checks the effective tool permissions before opening or resuming a backend session. It holds one run lease per tree and advances subscription cursors with committed tree events. The workspace Engine opens on demand. Persistent Core stores Native conversation history under `platform/v2/native-sessions/` and withdraws its endpoint after 60 seconds without activity. Core uses one three-second deadline for shutdown. [Core lifecycle](docs/wiki/architecture.md#core-生命周期)

The internal Windows IPC endpoint gives each user and canonical configuration directory a single named-pipe listener. Both sides check the peer's Windows process identity before exchanging frames. [Windows IPC endpoint](docs/wiki/architecture.md#windows-本机-ipc-端点)

The internal Linux and macOS IPC endpoint gives each effective user and canonical configuration directory a single Unix domain socket listener. Both sides verify the peer's effective UID before exchanging frames. [Linux and macOS IPC endpoint](docs/wiki/architecture.md#linux-与-macos-本机-ipc-端点)

The wiki describes the current checkout. For a packaged release, use the documentation at its matching Git tag.

## License

[Apache License 2.0](LICENSE).
