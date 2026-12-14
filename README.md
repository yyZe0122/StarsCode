# StarsCode

**Gemini turns a screen recording into requirements. Codex writes the code. Claude Code reviews it.**

StarsCode pairs its **Native agent** with **official coding agents**. Connect directly to model APIs, customize each model’s instructions, and automate delivery with reusable **Constellation workflows**.

[简体中文](README.zh.md) · [Download v2.0.0](#download-v200) · [Wiki](docs/wiki/README.md)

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

## Download v2.0.0

[Windows x64 desktop installer (unsigned)](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe) · [SHA-256 checksums](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/checksums.txt) · [Release page](https://github.com/yyZe0122/StarsCode/releases/tag/v2.0.0)

| Terminal | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_arm64.tar.gz) |

Verify SHA-256 before running, and see the [Installation guide](docs/wiki/installation.md) for setup. v1 sessions are incompatible with v2, so keep old configs separate and start fresh per the [Upgrade checklist](docs/wiki/installation.md#升级前核对).

[Wiki](docs/wiki/README.md) · [Apache-2.0 License](LICENSE) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)
