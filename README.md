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

Setup installs for the current user in `%LOCALAPPDATA%\Programs\StarsCode Desktop`. It leaves `PATH`, your configuration and any separate CLI installation alone. It starts neither the app nor Core.

Open **StarsCode Desktop** from the Start menu. The app can create the `STARSCODE_HOME` directory (default `%USERPROFILE%\.starscode`) without generating templates. If both configuration files are missing and Core supports `config_manage`, the app opens [first-time setup](docs/wiki/installation.md#配置与启动). If you choose **稍后配置** (Set up later) or need another connection, open **设置** (Settings) → **添加模型或连接** (Add a model or connection). To reuse a connection, open the saved catalog directly from **设置** → [**管理实例与模型** (Manage instances and models)](docs/wiki/configuration.md#桌面设置).

Choose a source under **本机官方程序** (Local official programs) or **API 直连** (Direct API). The app generates a connection ID. For an OpenAI, Anthropic, Google Gemini API or DeepSeek preset, enter an API key and press Enter or move to the model selector to fetch the account’s model list once. Offline suggestions are also available. Custom URLs support manual discovery after saving.

For official agents, sign in with the official program first. New Codex, Claude Code and Kimi Code instances default to local sign-in. You can also choose **按实例隔离** (Isolate by instance). Local instances of the same product may share an account, settings and history. For local Gemini, choose **Antigravity CLI · Gemini**. Install `agy` and sign in locally. Conversations require [Default mode](docs/wiki/configuration.md#antigravity-cli-实例) in the CLI’s `/config` menu and no extra system instructions.

When you select local sign-in for **Codex, Claude Code or Antigravity CLI**, StarsCode lists installed versions and [queries the selected verified CLI](docs/wiki/configuration.md#官方-cli-版本检查) for models. You can also select a supported CLI bundled with a desktop app. Codex uses your local provider and model settings. The query may go online and sends no chat message. The program may return cached results. Actual access depends on the account at runtime.

Expand a model to see its available reasoning levels. StarsCode saves Codex and Claude Code preferences per connection and model. Leave the level unset to keep the official settings. Gemini uses the exact model ID for the selected level. Saved models, suggestions and manual entry remain available offline.

Choose a model and click **添加** (Add). Your first model becomes the main model. Later additions save your selected official model in the catalog and leave the main model unchanged unless you select **同时设为主模型** (Also set as main model). To save just a connection, leave the model blank and click **仅添加连接** (Add connection only).

Under **管理实例与模型**, choose **复用连接** (Reuse connection) for an official agent. Check or uncheck models or enter a model ID, then click **保存模型目录** (Save model catalog). Removing an entry preserves existing bindings. You can still enter other model names manually.

If you entered an API key, the app saves the configuration, verifies the binding, then [stores the local credential](docs/wiki/configuration.md#桌面凭据) without automatically replacing an existing value. If only the configuration was saved, verify the target and retry just the credential step. Saving never sends a task. New sessions use the saved configuration immediately. Active turns keep their settings. Existing sessions keep their model by default and use a rotated key on the next turn. Process environment variables take precedence.

Opening a saved HTTP preset with credentials automatically [fetches the account’s model list](docs/wiki/configuration.md#检查实例与发现模型) once against that saved revision. You can cancel or retry. **选择** (Select) keeps the settings and API model ID of a matching key. Click **保存模型** (Save model) to write changes. With inspection access alone, enter a saved provider ID to run checks manually.

Even when Core is offline, open **设置** (Settings) → **关于** (About) to copy the project URL. Choose **给我 Star** to open the project in your default browser, where you can star it on GitHub.

Before [upgrading or uninstalling](docs/wiki/installation.md#手工升级与卸载), resolve pending requests, let active turns finish, close the desktop app, TUI and CLI, and wait for Core to exit normally. Upgrade manually with the new full installer. If files are in use or replacement fails, fix the cause and rerun the full installer. Never replace one executable on its own. Uninstalling keeps your configuration, credentials and sessions.

To start Core, the app requires the adjacent `starscode.exe` to match the SHA-256 embedded at build time. For an existing Core, it checks local identity and negotiates IPC 1.7 capabilities without checking the product version. Click **已连接** (Connected) to see the IPC version, instance ID and capabilities of the main connection. If Core then exits and you already have a configuration, start the TUI with that configuration and click **重新连接** (Reconnect). If you haven't created a configuration yet, copy any unsaved drafts before reopening the desktop app.

Click **已连接** → [**诊断日志** (Diagnostics)](docs/wiki/installation.md#查看诊断日志) to filter redacted entries across projects by level, component or tree ID. Click **回到实时** (Return to live) after browsing history. If the log connection drops, click **重试** (Retry) to catch up. The viewer marks any sequence ranges it cannot verify. Closing it leaves active turns running.

Click **打开项目** (Open project) to pick a folder or enter an absolute workspace path. With `workspace_index`, you can browse projects in the sidebar and open sessions by title. Search covers the project paths, session titles and tree IDs already loaded. If the index is unavailable, `list_roots` can show up to 50 recent sessions in the current project. You can also open a session by tree ID.

Open an idle session and click **⋯** at the top to [rename or permanently delete it](docs/wiki/installation.md#改名与删除会话). If the session was removed but cleanup is incomplete, continue cleanup in the original project in this window. Closing the window discards the cleanup prompt.

The conversation appears in the center, with the current model, effective mode and turn status at the top. **任务** (Tasks) shows the number of tasks in the current turn, including the root. Click it to [view the task tree](docs/wiki/installation.md#查看线程与任务树) on the right. Expand **模型与 ID** (Model and IDs) to inspect the binding and full identifiers. On wide screens you can keep typing alongside the panel. On narrow screens, close the drawer to return to the conversation.

Open a Git working tree at its root and click [项目改动 (Project changes)](docs/wiki/installation.md#查看项目改动) to review staged and unstaged diffs separately, even before starting a conversation. The read-only panel lists untracked files by name only and includes changes made before the conversation.

When you open a session, the [conversation view](docs/wiki/installation.md#阅读根输出与历史) shows up to 8 KiB of the root task's reply. If the connection supports `root_history`, the first history page replaces the excerpt once it loads. If the capability is unavailable or the first read fails, the excerpt stays visible and live output continues.

With both `root_history` and `task_history`, the conversation also shows archived user input. Expand long messages to load them in chunks. **本窗口已发送** (Sent from this window) only shows a local send receipt. In the right panel, click **历轮记录** (Turn history) or **历次调用** (Invocation history) and [follow child links through the task tree](docs/wiki/installation.md#逐级查看任务历史).

Click **更早** (Older) or **更晚** (Newer) to browse history. The window keeps up to three pages in memory at a time. Enter a run ID for a read-only view of that turn's output as of the time you opened the thread. Click **返回当前流** (Return to live output) to resume following.

Click **新对话** (New conversation) to start a draft. Sending the first message creates the session. Press `Enter` for a new line or `Ctrl+Enter` to [start a session or send the next turn](docs/wiki/installation.md#新建线程与发送下一轮). The window keeps drafts and next-turn settings in memory for each project and session. You can draft while a turn runs. Send it manually once the turn ends.

Click [**添加附件** (Add attachment) or **添加图片** (Add image)](docs/wiki/installation.md#发送图片) to select one local PNG, JPEG or WebP up to 512 KiB. Text is optional. You can replace or remove the image before sending. Upload begins when you send the message. Use a Native Chat or Responses model with `imageInput` enabled. If you select a profile, it must also allow image input.

To [ask about a short video](docs/wiki/installation.md#发送短视频与追问), use a Native Gemini model with `videoInput` enabled. Click **添加附件** and select one MP4 or WebM up to 8 MiB and 60 seconds. You can include a question. Follow-ups replay the original video. Keep images and image generation out of the video conversation.

Turn on [**本轮绘图** (Generate an image this turn)](docs/wiki/installation.md#绘图预览与另存) with a Native Responses model that has `imageOutput` enabled. At the end of the turn, click **预览图片** to preview the result or **另存…** to create a new file in the workspace. In a workflow, an image output port on a planet triggers generation. You can preview images at a human gate before deciding.

Open **设置** → **管理角色** (Manage profiles) or click **角色** (Profiles) in the sidebar to [browse profiles and run a preflight check](docs/wiki/configuration.md#浏览与预检角色). Multiple profiles can share one instance. With profile management access, switch to global, workspace or project scope to [create or edit a profile](docs/wiki/configuration.md#新建与编辑角色). Saving a profile does not select it.

Open [**工作流** (Workflows)](docs/wiki/installation.md#管理工作流模板) in the sidebar to open **群星工作流** and see the templates in effect for your project. Choose a specific scope and click **新建** (New) or **编辑** (Edit) to [bind profiles, set terminal nodes and connect ports on the canvas](docs/wiki/configuration.md#编辑工作流图). Each node can inherit its model or use one you select, unless the profile pins a model. After saving, select the template again under **有效** (Effective). Click **预检** (Preflight) to see conditions and blockers for each node without starting a workflow. To [start a workflow](docs/wiki/installation.md#启动工作流), choose **运行…** (Run) and enter a task. Pick a main model below the task input to override the default for this run. Starting the workflow freezes the selection and leaves global settings unchanged. If the star has a media output port, add one image or short video matching the port. Click **新建并运行** (Create and run). At a human gate, open the video preview and press play to review the clip.

Select a session and click **工作流进度** (Workflow progress) or **核实工作流** (Check workflow) to [follow progress across runs](docs/wiki/installation.md#查看工作流进度). Expand nodes to inspect dependencies, attempts and artifact versions. For a pending decision, choose an available action to [continue, redirect, change parameters or terminate the instance](docs/wiki/installation.md#处理工作流决策). You can check the original project and tree ID even when the conversation fails to load. If the graph reports a lost lease, verify external effects before [resolving the run](docs/wiki/installation.md#裁决失租轮次).

If you see **自动续轮未启动** (The next run could not start), restore the original connection or credentials, then choose **继续** (Continue) or **终止实例** (Terminate). The previous result and remaining attempts are preserved. Saving settings or reopening the session never triggers a retry.

Under **设置 → 管理角色** (Settings → Manage profiles), choose a primary model for a [profile](docs/wiki/configuration.md#新建与编辑角色). Click **添加备用** (Add fallback) to add alternatives in order. Each entry can specify its own reasoning effort where supported. Clients without multi-model support cannot overwrite a profile that has fallbacks or an explicit effort setting. Profiles using the default slot inherit the main model or the model assigned to their role.

When a new conversation or subtask first uses a profile, StarsCode skips candidates it can confirm are missing. Once a request has been sent, StarsCode tries the next model only if the direct API confirms that it rejected the first inference for a rate or quota limit before execution. It never resends after output or tool use, or when the outcome is uncertain.

In a new conversation, click [**选择角色** (Choose profile)](docs/wiki/installation.md#在新对话中选用角色). If prompted, click **清除选择** (Clear selection) to clear manual settings, then reopen the picker. Choose a star (root profile) that inherits the workspace and passes the text preflight. Review its source, prompt, model and permissions. Click **选用此角色** (Use this profile), type your task and click **新建并发送** (Create and send). Before sending, **清除角色** (Clear profile) lets you pick a model while keeping your text. Ordinary follow-up turns keep the frozen revision, effective model and reasoning effort.

The conversation header shows the current model. The picker below the message box shows the model for your next message. With `config_catalog` and `turn_selection`, new conversations default to the main model’s backend, including official agents. Later turns inherit the current binding. Click the picker to [search and switch models](docs/wiki/installation.md#选择下一轮模型) or to add or manage connections without losing your text, attachment or draft choices. Open **选项** (Options) to see full bindings or enter a reference manually. **恢复继承** (Restore inheritance) clears the model override. Switching updates only the draft, without sending a message or changing global defaults.

Conversations and workflows share the picker. Open an instance to see configured keys. Instances with an empty model table also accept offline suggestions and account models. In a new conversation or workflow, opening a supported local agent or an [eligible HTTP preset](docs/wiki/installation.md#选择下一轮模型) fetches its account list once. If the inherited model changes before submission, the app keeps your draft and asks you to check the selection. The picker in existing sessions shows only local candidates. You can still enter a full reference manually if the catalog is unavailable.

Switching backends or changing a Codex or Claude instance or model also requires `turn_handoff`. In that case, `Ctrl+Enter` opens a [handoff preview](docs/wiki/installation.md#预览与确认交接). If you edit the summary, click **重新准备** (Prepare again). Review it and click **确认交接并发送** (Confirm and send). Check delivery under **交接详情** (Handoff details). ACP and Antigravity CLI do not support handoffs.

Switching projects or sessions, clicking **新对话** or closing the window leaves the active turn running. In the live task tree, **取消调用…** (Cancel invocation) targets [one child invocation and its active descendants](docs/wiki/installation.md#取消与结果核实). Its parent and sibling branches continue. **取消当前整轮** (Cancel current turn) targets the entire active turn even when viewing older output. If the outcome of a send or cancellation is unknown, verify it before trying again.

Above the editor, **待处理** (Pending) shows how many approvals and questions need your attention. Click it to [handle them in the side panel](docs/wiki/installation.md#处理审批与提问). Workflow progress also links directly to the matching approval card. These items belong to the active turn even while you read older output. Expand a card and check the item ID and task path. For approvals, review the summary and effects, then click **允许本次** (Allow once) or **拒绝** (Deny).

For questions, select one or more options as indicated or type your own answer. The window keeps unsent answers in memory. When you return to a session on the same Core instance, the app verifies the request before restoring the draft. Typed text takes precedence. Multiple selections are joined in the order shown, separated by a semicolon and a space. The final answer must be 1–8,192 bytes of UTF-8 text.

Pending items are read-only while disconnected or without `human_interactions`. If another client answers first, the card disappears. If the outcome is unknown, keep the request ID and check whether the item is still pending. Use **重新核实** (Check again) if available. Avoid duplicate submissions.

## Quick start

These steps are for the terminal. Desktop users can [configure the app on first connection](docs/wiki/installation.md#配置与启动).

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

The desktop app, TUI and CLI use the same `STARSCODE_HOME` setting, including in ephemeral terminal sessions. `--config-dir` belongs to the internal `core serve` command. `agent.local.json` takes precedence over `agent.json`. Start from the [configuration example](configs/agent.json.example) to use another provider or model.

Local IPC 1.7 clients can request `config_catalog` with `saved` for editing or `running` for new session candidates. Persistent Core also offers `config_manage` for first setup, provider and model edits, usage bindings and local `env` credentials. Configuration and credential changes take effect as each save succeeds. [Configuration management](docs/wiki/configuration.md#本机配置管理)

The desktop app negotiates [inspection and metadata capabilities](docs/wiki/architecture.md#实例检查与元数据刷新) individually with persistent Core over IPC 1.7. Each operation uses a separate connection. CLI turn commands and the TUI do not request these capabilities. `starscode models refresh` updates the cache directly.

- `provider_probe` checks a saved instance locally by default. With `scope=remote` it fetches the first page of the HTTP provider's model list. `provider_models_discover` lists candidates for saved instances. Before saving, `preset_models_discover` uses only a fixed preset and the key you just entered. None of these operations sends an inference request.
- `model_metadata_refresh` anonymously refreshes public limits from models.dev. If you only refresh the cache and Core already has a snapshot, restart Core to use the new limits. Canceling a refresh leaves any completed cache update in place.
- `official_setup_check` checks the default Codex or Antigravity CLI installation and local settings before saving. It never launches the CLI, contacts a service or verifies the signed-in account.
- `official_models_discover` queries verified local Codex, Claude Code and Antigravity CLI installations for models and reasoning levels. The query and writes to `model_efforts` require `config_manage`, `official_local_auth` and `official_models_discover`.
- `official_cli_check` reads local installation details. Only **联网查询上游版本** (Check upstream version) queries GitHub or npm anonymously. It never installs or upgrades a CLI.

Credential file errors omit the file path. When an API key, custom headers or endpoint query parameters are configured, HTTP adapters replace server error messages with local diagnostics and retain status codes and retry information. [Authentication and error handling](docs/wiki/provider-protocols.md#认证与装配)

[Official instances](docs/wiki/configuration.md#官方-agent-实例) use `driver`, `executable` and an optional `auth_mode` in `provider.<id>`. Omitting `auth_mode` for `codex`, `claude` or `acp` (`acp_profile: "kimi-code"`) keeps the `isolated` default under `<config>/platform/v2/auth/<driver>/<id>/`. In `local` mode, a verified native executable uses the product’s existing sign-in. StarsCode cannot verify who is signed in. The optional `env` accepts only `LANG` and `LC_ALL`. Core constructs a minimal process environment from an allowlist. Official agents require persistent Core.

Core registers five drivers at compile time. Native is the default. Native, Codex and Claude can run as child nodes and dispatch through the host when the current invocation has `Task` permission. ACP and Antigravity CLI accept root turns only. [Driver capabilities](docs/wiki/architecture.md#core-driver-注册与能力)

For each Codex root or child invocation, Core starts a managed stdio app-server from the official local Codex CLI (`0.171.0`, plus `0.177.1` (including the desktop bundle) and `0.177.4` with local sign-in on Windows x64) and binds it to an official thread. Codex requires persistent `agent` mode with file-write, shell and MCP permissions and declares `StrictPlan=false` and `HostTasks=true`. On open and resume, the driver verifies the full `workspaceWrite` sandbox policy, including workspace-only write access, `networkAccess=false` and temporary-directory exclusions. It also verifies the `untrusted` approval policy, the `user` reviewer, credential storage for the selected sign-in mode, disabled built-in agents and the feature flags for MCP approvals and ordinary questions. For local sign-in, check credential storage in both the system and user configurations. StarsCode blocks launch when the system Codex directory contains additional execution rules. [Codex app-server driver](docs/wiki/architecture.md#codex-app-server-驱动)

With local sign-in, StarsCode resumes each Codex thread with the model originally selected in StarsCode. This restores that model even if another client changed the selection for the same thread. Your global default stays unchanged.

When a new Codex thread has `Task` permission, the driver registers the host `task` tool through `dynamicTools` and handles calls via `item/tool/call`. The original parent resumes a child by its StarsCode `task_id`. The Codex driver sends the committed official thread UUID in `thread/resume` and omits `dynamicTools`. Core rejects resumption if the thread registered `task` and the current invocation lacks `Task` permission. A thread created without the tool resumes without it. [Codex host tasks](docs/wiki/architecture.md#codex-宿主子任务)

Core runs the locally installed official Claude Code `2.1.332` over streaming stdio in persistent `agent` mode. The driver binds each root or child to an official session UUID and delivers the current rules on every invocation. With `Task` permission, it exposes `mcp__starscode__task` through SDK MCP. The original parent resumes the same child with its StarsCode `task_id`. [Claude Code CLI driver](docs/wiki/architecture.md#claude-code-官方-cli-驱动) · [Claude Code instance setup](docs/wiki/configuration.md#claude-code-实例)

When Claude Code reports a fallback, StarsCode shows a separate notice for the main session or the affected response. StarsCode keeps your original model for the next turn and never resends a message to trigger a fallback.

On native Windows, the Claude driver enables one-time official approvals. Each approval authorizes the current tool call and grants no persistent permissions. Approved shell commands run with the current operating system user's permissions. Native Windows provides no OS-level filesystem or network sandbox. [Claude Code approvals](docs/wiki/architecture.md#claude-原生审批与提问)

Core runs ACP v1 over managed stdio for persistent `agent` root turns. Set `acp_profile` to `kimi-code` and use the official Kimi Code CLI `2.9.1` native executable for your platform. The driver checks its SHA-256 and verifies the selected model and `default` permission mode. The profile rejects nonempty StarsCode rules and supports resuming a verified rule-free session after Core restarts. [ACP driver](docs/wiki/architecture.md#acp-官方本机实例驱动) · [Kimi Code instance setup](docs/wiki/configuration.md#kimi-code-acp-实例)

With local sign-in, a Kimi Code session stays bound to its original service region. Start a new session after switching regions, or switch back to continue the original session. Earlier local sessions without a region are read-only. Isolated sign-in is unaffected.

StarsCode asks for one-time decisions on the permission requests Kimi Code sends for the active turn. Under Kimi Code's default policy, some read-only shell commands, qualifying `Write` and `Edit` calls in POSIX Git working trees, and the built-in `Agent` tool may run with direct approval from Kimi Code. StarsCode provides no additional OS-level sandbox for ACP. ACP roots cannot participate in handoffs or delegate host tasks. [ACP approvals](docs/wiki/architecture.md#acp-原生审批)

[Antigravity CLI](docs/wiki/architecture.md#antigravity-cli-驱动) requires version `1.5.30`, `driver: "antigravity"` and `executable: "agy"` or an absolute path to a trusted native executable. It supports ordinary text-only root turns in persistent `agent` mode with empty effective rules, unlimited steps and file-write, shell and MCP permissions. Media, child tasks, workflows and handoffs are unavailable. The CLI applies existing official policies and denies actions requiring interactive approval by default. StarsCode does not handle these approvals.

Local IPC 1.7 clients can use persistent Core to manage [agent profiles](docs/wiki/configuration.md#角色模板) and [workflow templates](docs/wiki/configuration.md#工作流模板) at global, workspace and project scope. In an ordinary conversation, choose a root profile with `start_turn.profile_ref`. Core pins the revision at first admission and resumes from a frozen copy. [Template commands and preflight](docs/wiki/architecture.md#模板接口与预检)

**Let the main agent delegate.** Under **设置 → 管理角色** (Settings → Manage profiles), save reusable child profiles as global or workspace planets. Native, Codex and Claude Code agents with delegation rights receive an [eligible profile list](docs/wiki/tools.md#普通任务分派) each turn. They decide when to split the work, select profiles with `task.profile_ref` and combine the results. Project profiles are reserved for manual selection and workflows. When a project activates a profile with the same ID, the main agent cannot automatically use the global or workspace version it hides.

**Images and short videos** are available through Native over [local IPC 1.7](docs/wiki/architecture.md#会话媒体). Chat and Responses accept images. Responses can generate a single WebP on request, and Gemini can analyze short videos. Add at most one attachment per turn. Enable `imageInput`, `imageOutput` or `videoInput` on the [selected model](docs/wiki/configuration.md#http-provider). All three default to off. Clients can read committed media from the same tree in chunks. Only persistent Core can export a generated image to a new workspace file. The Windows desktop app supports image and video input, workflow media seeds, image generation, media previews at human gates and export of generated images. The CLI and TUI have no media controls.

**To run a workflow**, a Go client can check each node with `workflow_preflight` and then call `workflow_start` to create a tree. Core freezes the graph and all profiles together. The star delegates one step at a time through the [hosted task tool](docs/wiki/tools.md#工作流监督). Planets can process a user-supplied image or video, deliver versioned text, generate an image or forward the original video. Human gates allow approval or rework. Use the returned `tree_id` with `workflow_view` and `workflow_subscribe` to follow progress across runs. After a persistent Core restart, use `workflow_decide` for pending decisions. If a run lost its lease, verify its external effects before calling `workflow_resolve_run`. Ephemeral Core discards the instance on exit. The CLI and TUI have no workflow management or launch commands. [Workflow execution and control](docs/wiki/architecture.md#工作流运行与控制)

On each root or child invocation, StarsCode reads `AGENTS.md` rules under `<config>` and in the actual checkout's `.starscode` directory. Each scope applies defaults, provider instance, full model reference and task role in that order. A selected profile adds its `initial_prompt` between the two scopes. Later named blocks take precedence. Core hashes the final rule text with SHA-256. [Runtime rules](docs/wiki/skills.md#运行规则)

Native models get a bounded list of skill IDs and descriptions and can load skill bodies on demand. The TUI's `/skills` catalog and `chat.commands` completion are specific to Native. Runtime rules and Native templates remain available when file skills are off. [Rules, skills and templates](docs/wiki/skills.md)

`chat.max_iterations` defaults to `0`, which leaves turns without a step limit. Values from `1` to `256` cap the logical model requests shared by a Native submission and its child tasks. Core requires unlimited steps for all official agents. The default active-time limit is 30 minutes. Core pauses the requesting task's active-time budget while it waits for a reply and to regain its execution slot. Native also stops after three consecutive identical tool batches or three repetitions of an alternating pair. [Chat settings](docs/wiki/configuration.md#chat)

By default, only the main agent can delegate tasks (`chat.task.max_depth = 1`). Set the depth to `0` to disable delegation or `2`–`8` to allow nested tasks. The first root turn with recorded limits fixes the depth and `chat.task.max_tree_nodes` (default `128` distinct nodes across turns, including the root) for that tree. Core checks these limits, ancestor permissions, remaining steps and active time, and inherited deadlines in one atomic admission. [Core task tree admission](docs/wiki/architecture.md#core-任务树准入)

`chat.task.max_concurrency` sets the number of execution slots shared by all workspaces and trees in a Core instance (default `2`, range `1`–`16`). A parent waiting for children yields its slot and rejoins the FIFO queue after they settle. With `max_depth` set to at least `2`, even a single slot can run a tree such as `Native → Codex → Native`, `Native → Claude → Codex` or `Native → Claude → Native`. [Core task scheduling](docs/wiki/architecture.md#core-执行槽调度)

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

Core checks the configuration at the start of each turn. If the default HTTP model is missing a key, you can still choose another working model. For example, you can use a signed-in Codex installation while DeepSeek remains the default without a key. Core still checks the selected model and any dependencies of enabled features. The first successful load sets the number of execution slots until Core restarts.

Before resuming, Core verifies the [original connection](docs/wiki/database.md#轮次绑定与规则记录). Removing it or changing its endpoint, actual model or authentication scope pauses the session (`session_connection_changed`). Restore the original connection or start a new session. If you switch accounts within the same local sign-in scope, StarsCode asks the official client to resume the original session ID. That client decides whether it can resume. Older sessions without a recorded connection identity are read-only (`session_binding_missing`). Start a new session to continue. StarsCode never resends your message automatically. [Configuration](docs/wiki/configuration.md)

Native sessions keep the text summarization model selected on their first turn. Changing that setting affects new sessions. Removing the original target or changing its endpoint pauses the session. Ordinary sessions can switch between `plan` and `agent` within the tool permissions allowed by the initial configuration. Enabling more tools later cannot raise that limit.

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

For scripts, use `starscode run` and put flags before the task text. `--driver native|codex|claude|acp|antigravity` selects the backend. New roots default to `native` when the flag is omitted. `run` accepts the same v2 session targets as the TUI. `run --json` and `attach --json` emit one JSON event per line. [CLI usage](docs/wiki/usage.md#cli)

The start receipt prints the tree ID `T` and run ID `R` on stderr. Ctrl+C, SIGTERM or a closed output pipe detaches a persistent CLI. Use `starscode attach [--json] T R` to follow that turn again, or `starscode cancel T R` to request cancellation. The persistent CLI shows pending approvals and questions on stderr while it waits for another client to reply. [CLI and TUI usage](docs/wiki/usage.md)

`starscode tui --ephemeral` and `starscode run --ephemeral` each start a Native-only Core in the client process. Trees and conversations live in memory and are released on exit without writing runtime state or printing attach or cancel commands. The ephemeral TUI enables Native `ask_user` for root and child tasks. The ephemeral CLI leaves it disabled by default. `--ephemeral`, `--session` and `--continue` are mutually exclusive. `--mode` still controls workspace tool access. [Ephemeral sessions](docs/wiki/database.md#临时会话)

## Documentation

Double-click `docs/wiki/index.html` to read the wiki offline, or run `start-wiki.cmd` or `python scripts/serve_wiki.py` from the repository root to browse it locally.

- [Getting started](docs/wiki/installation.md) and [configuration](docs/wiki/configuration.md)
- [Tools](docs/wiki/tools.md), [rules and skills](docs/wiki/skills.md)
- [Architecture](docs/wiki/architecture.md), [provider adapters](docs/wiki/provider-protocols.md) and [session storage](docs/wiki/database.md)
- [Contributing](CONTRIBUTING.md) and [release process](docs/release.md)

The main connections of the Core TUI and [Windows desktop bridge](docs/wiki/architecture.md#windows-桌面桥) negotiate IPC 1.7 with required `tree` and `root_view` capabilities. They request `latest_root`, `list_roots`, `turn_selection`, `human_interactions`, `turn_handoff`, `root_history`, `official_local_auth` and `model_fallback_notice` as optional capabilities. The desktop bridge requests additional [optional capabilities](docs/wiki/architecture.md#本机-ipc-线协议) including `workspace_index`, `session_manage`, `task_history`, `task_cancel`, `config_catalog`, `config_manage`, provider checks, agent profiles and workflow templates. Browsing projects, picking a model and using templates do not require configuration management rights.

`run`, `attach`, `cancel` and the ephemeral CLI negotiate IPC 1.6–1.7 and require all five capabilities `tree`, `turn_selection`, `turn_rules`, `human_interactions` and `latest_root`. Writing `auth_mode` or `model_ids`, or selecting Antigravity CLI, also requires the optional IPC 1.7 capability `official_local_auth`. [Local IPC protocol](docs/wiki/architecture.md#本机-ipc-线协议) · [Current backlog](docs/backlog/current.md)

Persistent CLI and TUI sessions use trees under `<config>/platform/v2/trees/`. The `sessions` key in `starscode paths` points to this directory. Core keeps Native model context in its private store under `<config>/platform/v2/native-sessions/`. Committed v2 runs, handoffs and child tasks replay using the published record rules, so their history remains readable when a driver is removed. [Session storage](docs/wiki/database.md)

Core supports local IPC 1.7, including bounded JSON frames, version negotiation, idempotent commands and resumable tree subscriptions. A connection that negotiates `turn_deadline` can set a server-side wall-clock deadline with the optional `start_turn.timeout_ms` (1–86,400,000 ms). `turn_rules` allows paged queries of committed rule summaries and delivery states. [Local IPC protocol](docs/wiki/architecture.md#本机-ipc-线协议)

Opening the desktop log viewer negotiates only `diagnostics_logs` on a dedicated IPC 1.7 connection to page through redacted diagnostics from persistent Core and subscribe to new entries. Persistent Core rotates files under `<config>/platform/v2/logs/`. With `--ephemeral`, Core keeps only the latest 1,024 entries in the terminal process's memory. The CLI and TUI have no log viewer. [Querying and subscribing to diagnostics](docs/wiki/architecture.md#诊断日志查询与订阅)

Connections that negotiate `latest_root` can query the most recently active v2 root for an absolute workspace path. Core ranks matching trees by the timestamp of each tree's last committed event using read-only access to their log boundaries. [Latest root query](docs/wiki/architecture.md#最近根查询)

IPC 1.7 clients can independently negotiate `list_roots` to read up to 50 recently active v2 roots for a workspace. Each row contains a root ID and its last committed event time. The result includes `truncated` and `partial` flags. [Workspace root list](docs/wiki/architecture.md#工作区根列表查询)

Connections that negotiate IPC 1.7 and `root_view` can query a v2 root by workspace and tree ID. The response includes the committed run, effective binding, task states, pending interactions and up to 8 KiB of root reply text. Core confirms a cold tree before returning its head, so the client can subscribe directly from `head_seq`. [Root view query](docs/wiki/architecture.md#根线程首屏查询)

Persistent and ephemeral Core instances offer four independent, optional IPC 1.7 capabilities. The desktop app and Go clients can page through workspaces and titled sessions with `workspace_index`, rename or delete idle sessions with `session_manage`, read recorded user input and task invocations with `task_history`, and cancel a specific child invocation and its active descendants with `task_cancel`. The CLI and TUI request none of them. [Workspace and session management](docs/wiki/architecture.md#工作区与会话管理) · [Task history and cancellation](docs/wiki/architecture.md#任务历史与取消)

Persistent Core keeps a private local copy of eligible user input and delegation prompts across restarts. For delegation prompts over 1 MiB, it keeps only the prefix. The first user message can supply the session title. Default root history and ordinary tree subscriptions omit these input records and titles. With `--ephemeral`, Core can access only its own in-memory sessions and discards them on exit. [Input storage and privacy](docs/wiki/database.md#输入归档与隐私)

At an idle root-turn boundary, Core clients that negotiate `turn_handoff` and `turn_selection` can switch among Native, Codex and Claude within the same task tree. Use `prepare_handoff` to preview a draft or prepare edited text, confirm it in the next `start_turn.handoff`, and check delivery with `get_turn_handoff`. The target opens a fresh backend session. The root switches once `handoff.applied` commits. Core stores only handoff metadata, including SHA-256 digests, in the tree log. [Root turn handoff](docs/wiki/architecture.md#根轮交接与后端切换)

Core records Codex and Claude Code native approvals and questions, including Claude's `can_use_tool` and `AskUserQuestion`, in the M2.6 ledger. The same ledger handles ACP `session/request_permission` approvals and Native `ask_user` questions. Each `approval` or `question` carries the full `lineage` from the root to the requesting call. An interaction from a grandchild carries three lineage entries through the mixed tree. Codex approvals cover command execution, file changes and MCP tool calls that can be matched to the active turn. An `allow` decision authorizes only that operation. Clients that negotiate `human_interactions` on IPC 1.4 or later can take over a pending item with `get_interaction` and reply with `answer_approval` or `answer_question`. Core consumes each item atomically at most once. Once Core confirms the request, the calling task yields its slot and pauses its own active-time budget until it regains a slot to receive the reply. Running siblings keep counting active time, and server-side deadlines continue to run on wall time. [Core human interactions](docs/wiki/architecture.md#core-人工交互)

`internal/core` runs Native, Codex and Claude task trees and root turns for ACP and Antigravity CLI over local IPC. Core resolves the turn selection and checks the effective tool permissions before opening or resuming a backend session. It holds one run lease per tree and advances subscription cursors with committed tree events. The workspace Engine opens on demand. Persistent Core stores Native conversation history under `platform/v2/native-sessions/` and withdraws its endpoint after 60 seconds without activity. Core uses one three-second deadline for shutdown. [Core lifecycle](docs/wiki/architecture.md#core-生命周期)

The internal Windows IPC endpoint gives each user and canonical configuration directory a single named-pipe listener. Both sides check the peer's Windows process identity before exchanging frames. [Windows IPC endpoint](docs/wiki/architecture.md#windows-本机-ipc-端点)

The internal Linux and macOS IPC endpoint gives each effective user and canonical configuration directory a single Unix domain socket listener. Both sides verify the peer's effective UID before exchanging frames. [Linux and macOS IPC endpoint](docs/wiki/architecture.md#linux-与-macos-本机-ipc-端点)

The wiki describes the current checkout. For a packaged release, use the documentation at its matching Git tag.

## License

[Apache License 2.0](LICENSE).
