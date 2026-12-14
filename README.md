# StarsCode

StarsCode is a lightweight coding assistant. Work with multiple agents and review Git changes on your Windows desktop. Continue the same conversation in a terminal, or use the standalone CLI and TUI on Windows, macOS and Linux.

[简体中文](README.zh.md) · [v2.0.0 release notes](docs/history/changelog/v2.0.0.md) · [Wiki](docs/wiki/README.md) · [Contributing](CONTRIBUTING.md)

## Download v2.0.0

[Windows x64 desktop installer (unsigned)](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe) · [SHA-256 checksums](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/checksums.txt) · [Release page](https://github.com/yyZe0122/StarsCode/releases/tag/v2.0.0)

| Terminal | x64 (amd64) | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_arm64.tar.gz) |

Choose the desktop installer for the Windows GUI or an archive for the standalone CLI and TUI. Check the file’s SHA-256 against its entry in `checksums.txt` before use. [Installation guide](docs/wiki/installation.md)

**Coming from YunmengZe Agent v1.1.0?** StarsCode v2.0.0 is the first stable release of the new platform with a desktop GUI. The command is now `starscode` (formerly `ymz`). Back up `YMZ_HOME` (default `~/.yunmengze`) and keep it separate. Set up models in `STARSCODE_HOME` (default `~/.starscode`) and start a new conversation. v1 sessions are incompatible with v2.

## Start with one message

Open a project, choose a model and try “Trace where this project loads its settings. List the files involved and leave the code untouched.” For enforced read-only work, choose Native `plan` mode. Switch to `agent` when you want it to edit files or run commands with your OS account’s permissions.

- **Manage work in chat.** Read Markdown replies and collapse reasoning or groups of tool events. Questions, approvals and workflow reviews open automatically in the conversation. Collapse any card independently. Inspect the task tree and earlier calls, or cancel one child invocation or the whole turn.
- **Review the working tree.** Open a Git repository at its root to see staged and unstaged diffs separately, including changes that predate the conversation. Untracked files appear by name only.
- **Choose a model for the job.** Connect a local official program or use an API directly. Pick a model in the composer. In ordinary chats, you can [adjust reasoning effort for one turn](docs/wiki/installation.md#选择下一轮模型) when the model lists supported levels. Change the default for future conversations in Settings.
- **Adjust the reading experience.** Choose light, dark or system theme in Settings → Appearance. Set the interface language, preview separate interface and code fonts, and adjust text size and line spacing.
- **Keep the desktop lightweight.** A Go Core starts on demand. The Tauri 2 window uses the system WebView2 runtime. Persistent turns continue after you close the window, and Core exits automatically when idle.

## Stars, planets and workflows

Let the main agent handle a one-off task, or save prompts, models, permissions and steps for work you repeat.

| Goal | Where to start |
| --- | --- |
| Give each model its own prompt | [Settings → Model prompts](docs/wiki/skills.md#模型提示词). Set global or project instructions for an exact `provider/model-key`. Preview sources, overrides and truncation before saving. |
| Let the main agent decide how to delegate | [Stars and planets](docs/wiki/configuration.md#角色模板). A star leads the task. Planets handle subtasks. Give each profile a primary model, ordered alternatives, reasoning preferences and tool permissions. Save profiles globally, for a workspace or in a project. |
| Repeat a review process | [Workflows](docs/wiki/installation.md#管理工作流模板). For example, have one planet analyze changes and another check its findings. Add a human gate to accept the result or send it back. Connect dependencies and artifacts on the canvas, check each node and follow progress in chat. |

In ordinary chats, only the main agent can delegate by default. It prefers a suitable global or workspace planet. If none fits, the agent can use `list_models` to find [eligible models and reasoning levels](docs/wiki/tools.md#普通任务分派) and `task` to assign the work. Project profiles are reserved for manual selection and workflows. A project profile also hides lower-priority profiles with the same ID.

## Windows desktop

Run the [unsigned Windows x64 installer](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe) only from a trusted source. Setup installs for the current user, preserves your configuration and `PATH`, and asks before downloading a missing WebView2 runtime. To build locally, follow the [paired build instructions](docs/wiki/installation.md#windows-桌面开发版).

On first launch, StarsCode uses Simplified Chinese if your system’s first preferred language is Chinese, including Traditional Chinese. Otherwise it uses English. In **Settings → Appearance**, choose the system language, Simplified Chinese or English. The change takes effect the next time you open the desktop window. Copy any unsent drafts before closing.

1. Open **StarsCode Desktop** from the Start menu. Follow the setup prompts or go to **Settings → Add model**.
2. Choose a supported local installation of Codex, Claude Code, Kimi Code or Antigravity CLI and sign in through that program. For a direct API connection, enter your key and choose a model. Supported protocols include OpenAI Chat Completions, Responses, Anthropic Messages and Gemini, including compatible local services. Model discovery may go online. You can use offline suggestions or enter an ID manually. [Connection requirements](docs/wiki/installation.md#配置与启动)
3. The first model becomes your default. In **Settings → Saved connections**, select a connection to reuse it, manage credentials or change model assignments. Saving settings sends no chat message.
4. Choose **Open project → New conversation**. Check the permissions and model. Press `Enter` for a new line and `Ctrl+Enter` to send. If a backend change requires a [handoff](docs/wiki/installation.md#预览与确认交接), review and confirm the summary first. Switching projects or conversations preserves drafts in the current window.

### Images, video and drawing

Supported Native models can accept an [image](docs/wiki/installation.md#发送图片) or a [short video](docs/wiki/installation.md#发送短视频与追问). To ask for an image, describe it in chat. The model decides whether to call the `generate_image` tool. An ordinary turn can make at most one generation request and may return text alone.

A [dedicated drawing model](docs/wiki/installation.md#绘图预览与另存) takes priority. Only when that setting is empty can a capable chat model draw for itself. The target must be a Native OpenAI Responses model with `imageOutput` enabled. It receives the drawing prompt and, if explicitly selected, the current turn’s image. Separate charges may apply. A failed request is never automatically retried or sent to another model. Preview successful results and save a new file in the workspace without overwriting existing files.

## Continue across clients

For the same OS user on the same machine with the same `STARSCODE_HOME` (default `~/.starscode`), the desktop, CLI and TUI share configuration, persistent conversations and a local Core. Open the original project to continue a conversation. Closing a window or disconnecting leaves the turn running. [Continuing in another client](docs/wiki/usage.md#跨端续聊与接管) requires the original bindings and sufficient permissions. The CLI reports pending requests. Answer them in an authorized desktop or TUI session.

The desktop installer and six terminal archives share the same Core version from a single tagged `main` commit. Use matching versions together. The `terminal` branch retains an independent maintenance baseline. [Build and release process](docs/release.md)

### Start the CLI and TUI

Extract the [archive for your platform](#download-v200). Add the folder containing `starscode` (`starscode.exe` on Windows) to your `PATH`, or use the executable’s path. Run `starscode version` and `starscode paths` to check the version, configuration directory and workspace.

To [build from source](docs/wiki/installation.md#从源码构建) with Go 1.26+, run `make build` or `./scripts/dev.ps1 -Action build` in Windows PowerShell from the repository root. The executable goes in `bin`.

If you already configured a model on the desktop, start directly. For first setup in a terminal, run `starscode config validate` to create missing templates. Edit `agent.json` and `env` using the [configuration example](configs/agent.json.example), then rerun local validation. `agent.local.json` takes precedence over `agent.json`.

```sh
starscode
starscode tui --mode plan
starscode --continue
starscode run --mode plan "Explain how this project is organized"
starscode run --continue "Continue the analysis"
starscode run --ephemeral --mode plan --json "Summarize the working tree"
```

- **TUI** — Use `Ctrl+S` for sessions, `Ctrl+L` for models, `Tab` for mode, `F5` for the task tree and `F6` for approvals and questions. Open a specific conversation with `starscode --session T`. Use `/quit` to leave a persistent session while the turn continues.
- **CLI** — Use `starscode run` with flags before the task. New sessions default to Native. For an official program, specify `--driver` and its model. With tree ID `T` and run ID `R` from the receipt, follow a turn with `starscode attach T R`, cancel with `starscode cancel T R` or continue an idle conversation with `starscode run --session T "Continue"`.
- **Ephemeral mode** — `--ephemeral` runs a Native-only Core inside the terminal client. Conversations stay in memory and cannot be resumed elsewhere. Workspace tools still follow the selected mode. [Commands and limits](docs/wiki/usage.md)

## Documentation and data

Conversations are stored locally. Models, official programs and enabled web or MCP tools may send data to their respective services. Review connections, project rules and tool access. Existing conversations retain their bindings. Removing a connection or changing its address, actual model or authentication scope pauses continuation. [Execution boundaries](SECURITY.md) · [Storage and backups](docs/wiki/database.md)

Open `docs/wiki/index.html` to browse and search the Chinese wiki offline. See [configuration](docs/wiki/configuration.md), [tools](docs/wiki/tools.md), [rules and skills](docs/wiki/skills.md), [architecture and IPC](docs/wiki/architecture.md), the [configuration schema](configs/agent.schema.json) and the [backlog](docs/backlog/current.md).

## License

[Apache License 2.0](LICENSE).
