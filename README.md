# StarsCode

Work with a coding agent on your Windows desktop. Review code changes, divide work between models and pick up the same conversation in a terminal.

[简体中文](README.zh.md) · [Wiki](docs/wiki/README.md) · [Unreleased changes](docs/history/changelog/unreleased.md) · [Contributing](CONTRIBUTING.md)

## Start with one message

Open a project, choose a model and try “Trace where this project loads its settings. List the files involved and leave the code untouched.” For enforced read-only work, choose Native `plan` mode. Switch to `agent` when you want it to edit files or run commands with your OS account’s permissions.

- **Manage work in chat.** Read Markdown replies and collapse reasoning or groups of tool events. Jump to the task tree, inspect earlier calls, answer questions and approve individual actions on their original cards. Cancel one child invocation or the whole turn.
- **Review the working tree.** Open a Git repository at its root to see staged and unstaged diffs separately, including changes that predate the conversation. Untracked files appear by name only.
- **Choose a model for the job.** Connect a local official program or use an API directly. Pick a model in the composer. In ordinary chats, you can [adjust reasoning effort for one turn](docs/wiki/installation.md#选择下一轮模型) when the model lists supported levels. Change the default for future conversations in Settings.
- **Adjust the reading experience.** Choose light, dark or system theme. Preview separate interface and code fonts, text size and line spacing.
- **Keep the desktop lightweight.** A Go Core starts on demand. The Tauri 2 window uses the system WebView2 runtime. Persistent turns continue after you close the window, and Core exits automatically when idle.

## The Stars system

Let the main agent handle a one-off task, or save prompts, models, permissions and steps for work you repeat.

| Goal | Where to start |
| --- | --- |
| Give each model its own prompt | [模型提示词 · Model prompts](docs/wiki/skills.md#模型提示词). Set global or project instructions for an exact `provider/model-key`. Preview sources, overrides and truncation before saving. |
| Let the main agent decide how to delegate | [恒星与行星 · Stars and planets](docs/wiki/configuration.md#角色模板). A star leads the task. Planets handle subtasks. Give each profile a primary model, ordered alternatives, reasoning preferences and tool permissions. Save profiles globally, for a workspace or in a project. |
| Repeat a review process | [群星系统 · Workflows](docs/wiki/installation.md#管理工作流模板). For example, have one planet analyze changes and another check its findings. Add a human gate to accept the result or send it back. Connect dependencies and artifacts on the canvas, check each node and follow progress in chat. |

By default, only the main agent delegates. It prefers a suitable global or workspace planet. When none fits, it can choose from [eligible models and reasoning levels](docs/wiki/tools.md#普通任务分派). Project profiles are reserved for manual selection and workflows. A project profile also hides lower-priority profiles with the same ID.

## Windows desktop

These changes have no formal release yet. You can [build the paired executables or an unsigned Windows x64 candidate installer](docs/wiki/installation.md#windows-桌面开发版) from source. Only run a complete installer from a trusted source and check its SHA-256. Setup installs for the current user, preserves your configuration and `PATH`, and asks before downloading a missing WebView2 runtime.

The desktop interface is in Chinese.

1. Open **StarsCode Desktop** from the Start menu. Follow first setup if you have no configuration yet, or open **设置 → 添加模型** (Settings → Add model).
2. Select **本机官方程序** for a supported, signed-in installation of Codex, Claude Code, Kimi Code or Antigravity CLI. For **API 直连** (Direct API), enter your key and choose a model. Supported protocols include OpenAI Chat Completions, Responses, Anthropic Messages and Gemini, including compatible local services. Model discovery may go online. You can use offline suggestions or enter an ID manually. [Connection requirements](docs/wiki/installation.md#配置与启动)
3. The first model becomes your default. Use **设置 → 已添加** (Saved connections) to reuse a connection, manage credentials or change model assignments. Saving settings sends no chat message.
4. Choose **打开项目 → 新对话** (Open project → New conversation). Check the permissions and model. Press `Enter` for a new line and `Ctrl+Enter` to send. If a backend change requires a [handoff](docs/wiki/installation.md#预览与确认交接), review and confirm the summary first. Switching projects or conversations preserves drafts in the current window.

### Images, video and drawing

Supported Native models can accept an [image](docs/wiki/installation.md#发送图片) or a [short video](docs/wiki/installation.md#发送短视频与追问). To ask for an image, describe it in chat. The model decides whether to call the drawing tool. An ordinary turn can make at most one generation request and may return text alone.

A [dedicated drawing model](docs/wiki/installation.md#绘图预览与另存) takes priority. Only when that setting is empty can a capable chat model draw for itself. The target must be a Native OpenAI Responses model with `imageOutput` enabled. It receives the drawing prompt and, if explicitly selected, the current turn’s image. Separate charges may apply. A failed request is never automatically retried or sent to another model. Preview successful results and save a new file in the workspace without overwriting existing files.

## Continue across clients

For the same OS user on the same machine with the same `STARSCODE_HOME` (default `~/.starscode`), the desktop, CLI and TUI share configuration, persistent conversations and a local Core. Open the original project to continue a conversation. Closing a window or disconnecting leaves the turn running. [Continuing in another client](docs/wiki/usage.md#跨端续聊与接管) requires the original bindings and sufficient permissions. The CLI reports pending requests. Answer them in an authorized desktop or TUI session.

The `terminal` branch retains an independent maintenance baseline. The desktop installer and six terminal archives for this release line build the same Core version from one tagged `main` commit. Use matching versions together. [Build and release process](docs/release.md)

### Start the CLI and TUI

[Build the standalone executable](docs/wiki/installation.md#从源码构建) for Windows, Linux or macOS on amd64 or arm64 with Go 1.26+. From the repository root, use `make build` or `./scripts/dev.ps1 -Action build` in Windows PowerShell. Add `bin` to your `PATH` or use the executable’s path.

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
