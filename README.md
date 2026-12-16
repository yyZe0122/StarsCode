# StarsCode

**Gemini turns a screen recording into requirements. Codex writes the code. Claude Code reviews it.**

StarsCode pairs its **Native agent** with **official coding agents**. Connect directly to model APIs, customize each model’s instructions, and automate delivery with reusable **Constellation workflows**.

[简体中文](README.zh.md) · [Download v2.1.0](#download-v210) · [Release notes](docs/history/changelog/v2.1.0.md#highlights) · [Wiki](docs/wiki/README.md)

> **Permission change in v2.1.0.** Codex, Claude Code, Kimi Code and Antigravity CLI now request **full access by default**, including existing connections without `permission_mode`. They may run commands as your OS user and write outside the workspace. Check [each connection](docs/wiki/configuration.md#官方连接权限) before sending a task. To request approval, select **Ask for approval** and save. The change takes effect on the next turn.

> **Local execution, no remote control.** StarsCode schedules tasks and stores conversations on your machine. It sends no usage statistics to the maintainers. Your chosen cloud models, official agents, and online tools may send task data to their services. [Security and privacy](SECURITY.md)

## Three agents, one CSV export

1. **Gemini (Native)** reviews a [screen recording](docs/wiki/installation.md#发送短视频与追问) and the codebase. It determines that the CSV should include only orders the user can access that match the active filters.
2. **Codex** implements the export, adds tests, and runs them.
3. **Claude Code** spots a missing status filter and sends the change back to Codex. After a successful review, the workflow delivers the code, change summary, and test results.

Swap the roles so Claude Code implements and Codex reviews, or let the lead agent delegate. In a regular chat, Gemini can also call your configured [image generation model](docs/wiki/installation.md#绘图预览与另存) to create illustrations.

**Kimi Code and Antigravity CLI** can also handle standalone tasks. They currently support neither subtask delegation nor Constellation workflows. [Compare agent capabilities](docs/wiki/architecture.md#core-driver-注册与能力)

## Automate delivery with Constellation

Save roles, dependencies, and review loops on the [workflow canvas](docs/wiki/installation.md#管理工作流模板). A **star** coordinates the work. Each **planet** runs a step and passes its output along.

With sufficient permissions and no required approvals, the workflow runs unattended. Add a checkpoint wherever you want to approve changes or request revisions.

## Per-model prompts and roles

Give each model [standing instructions](docs/wiki/skills.md#模型提示词). Ask your reviewer for a file path and reproduction steps with every finding. In the orders project, add a rule to check export permissions.

Choose a primary model, fallbacks, reasoning effort, and tool permissions for each [role](docs/wiki/configuration.md#角色模板). Keep Native in read-only mode for analysis and grant write access to the implementer.

## Desktop and terminal handoff

The lightweight Windows app uses the system WebView2 runtime. Its local Core starts on demand and exits when idle. Close the window and [pick up a running task in the terminal](docs/wiki/usage.md#跨端续聊与接管) on the same machine with the same account and configuration.

## What’s new in v2.1.0

### Start a workflow from the home page

- **[Run a saved workflow](docs/wiki/installation.md#启动工作流)**. Choose **Run…** next to an enabled workflow, even before its first run. Choose a project or the dedicated global folder, check the path, enter the task and select **Create and run**. StarsCode creates a missing global folder only when you select **Create and use this folder**.
- **[Try one of six built-in presets](docs/wiki/installation.md#管理工作流模板)**. Open **Workflows → Use preset** and choose a workflow such as **Independent review**. **Enable only** saves the workflow and any missing roles without calling a model. **Enable and run** starts it if preflight allows. Choose **Run** to reuse an existing match. If several match, pick one first.
- **[Manage templates and permissions](docs/wiki/configuration.md#从群星预设新建)**. Presets reuse matching roles. Review the star’s own write and Shell permissions. Shell commands can change files. New templates default to Global. Change the scope in **Advanced options**. Git may share project templates. On the [canvas](docs/wiki/configuration.md#快捷连线), right-click a star and select a planet to delegate and pass a task summary.
- **[Choose a role](docs/wiki/configuration.md#新建与编辑角色)**. All 12 role presets start disabled and use automatic model assignment by default. Filter roles by **Workflow preset**. The label grants no permissions. Register a custom role name in your language and select it with [`run --role` or `tui --role`](docs/wiki/usage.md#持久轮次).
- **[Assign models automatically](docs/wiki/configuration.md#自动分配模型)**. When a star starts with several eligible models, StarsCode may send a task excerpt to your primary model in **one extra billable request**. It skips this request for a single candidate or a fixed model. The lead agent assigns models to planets directly.

### Follow conversations and tasks

- **[Switch desktop views](docs/wiki/installation.md#切换工作台)**. Chat in **Agent**, track project runs in **Workflows** and review role usage across local projects in **Stars and planets**. Jump to [failed subtasks](docs/wiki/installation.md#逐级查看任务历史) and [inspect read-only Git diffs with line numbers](docs/wiki/installation.md#查看项目改动) from chat or an approval card.
- **[Follow the current turn](docs/wiki/installation.md#阅读根输出与历史)**. Look for **Working** and a timer below the latest message while you wait for the first words. If the start time is unavailable, **Observed** shows how long this window has followed the turn. Streaming updates skip repeated animations.
- **Windows reliability.** Fixed a [history read conflict](docs/wiki/database.md#v2-树事件日志) that could leave a finished turn marked as running, and a shutdown issue that could leave local MCP processes holding ports.
- **[Send guidance mid-turn](docs/wiki/installation.md#运行中发送引导)**. In a regular text chat, select **Guidance** to switch drafts and press `Ctrl+Enter` to send. Withdraw queued items individually. After a successful turn, the remaining items start one follow-up that **may cost extra**. StarsCode never automatically resends an unconfirmed delivery.
- **[Choose a model](docs/wiki/installation.md#选择下一轮模型)**. Search across connections, reuse favorites and recent picks, or choose reasoning effort for a turn. Leave the picker or add form in one step and keep your chat draft. [Built-in prompts](docs/wiki/skills.md#自带提示词的语言) follow the language of the window that starts the turn. Terminal prompts default to English. Your text stays intact.

### Switch agents in one conversation

- **[Connect other ACP programs](docs/wiki/configuration.md#通用-acp-程序)**. In **Settings → Add model**, choose OpenCode, GitHub Copilot CLI, Gemini CLI or a custom program. Install a trusted program separately. It runs as your OS user and manages its own sign-in and permissions. Use it for regular text chats without a role template.
- **[Hand off a text conversation](docs/wiki/installation.md#预览与确认交接)**. In a regular chat without a role template, the first handoff includes selected history. Attachments stay behind. Returning to a verified Native or Codex thread sends only what it missed. If verification fails, cancel or choose **Compact and start a new session**.
- **[Check compaction costs](docs/wiki/configuration.md#交接时的压缩)**. Automatic compaction is on by default. Once you confirm a new session, your chosen compression model may receive selected excerpts in a **separately billed request**. StarsCode compacts the same material locally if no model is selected, automatic compaction is off or the call fails.
- **[Manage shared context](docs/wiki/installation.md#管理共享资料)**. Use **Context** on desktop or `F8` in the TUI to find, confirm, correct, exclude or permanently withdraw material. Authorized Native, Codex and Claude Code lead agents can [look up excerpts](docs/wiki/tools.md#查回共享资料) in read-only mode. Handoffs allow up to 5 MiB of history plus 1 MiB for the new request, subject to the target’s context window.

## Download v2.1.0

[Windows x64 desktop installer (unsigned)](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode-desktop_2.1.0_windows_amd64_unsigned.exe) · [SHA-256 checksums](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/checksums.txt) · [Release page](https://github.com/yyZe0122/StarsCode/releases/tag/v2.1.0)

| Terminal | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_arm64.tar.gz) |

Verify SHA-256 before installation. See the [installation guide](docs/wiki/installation.md) for setup and source builds.

**[Before upgrading from v2.0.0](docs/wiki/installation.md#升级前核对)**, finish active turns, close all clients, wait for Core to exit and back up your configuration and conversations. Use the full desktop installer and update any standalone terminal to the same version. Older v2 history without a connection identity record is read-only. If you’re moving from v1, keep your old configuration separate, set up your models again and start a new conversation. v1 sessions are incompatible with v2.

[Wiki](docs/wiki/README.md) · [Apache-2.0 License](LICENSE) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)
