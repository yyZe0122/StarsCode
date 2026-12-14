# StarsCode

StarsCode 是一款低占用的编程助手。你可以在 Windows 桌面上与模型对话、查看 Git 改动、安排多个 Agent 协作，再回到终端继续同一个会话。Windows、macOS 和 Linux 均可单独使用 CLI 和 TUI。

[English](README.md) · [v2.0.0 更新说明](docs/history/changelog/v2.0.0.md) · [使用文档](docs/wiki/README.md) · [参与贡献](CONTRIBUTING.md)

## 下载 v2.0.0

[Windows x64 桌面安装包（未签名）](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe) · [SHA-256 校验清单](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/checksums.txt) · [发布页](https://github.com/yyZe0122/StarsCode/releases/tag/v2.0.0)

| 终端版 | x64 (amd64) | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_arm64.tar.gz) |

使用 Windows 图形界面请选择桌面安装包。独立 CLI 和 TUI 包含在同一份终端压缩包内。使用前请核对所下载文件的 SHA-256 与 `checksums.txt` 中同名项是否一致。[安装指南](docs/wiki/installation.md)

**从 YunmengZe Agent v1.1.0 切换**。项目更名为 StarsCode，v2.0.0 是新平台首个带桌面图形界面的正式版。终端命令由 `ymz` 改为 `starscode`。请备份并单独保留 `YMZ_HOME`（默认 `~/.yunmengze`），在新目录 `STARSCODE_HOME`（默认 `~/.starscode`）下重新配置模型。v1 会话与 v2 不兼容，请新建对话。

## 从一条消息开始

打开项目，选择模型，试试让它「找出配置从哪里加载，列出相关文件，先别改代码」。想严格限制为只读，可以选 Native 的 `plan` 模式。需要执行修改时再切到 `agent`，它能以当前系统账户的权限写文件和运行命令。

- **在对话里处理任务**。回复按 Markdown 排版，思考和连续工具记录可以折叠。提问、审批和工作流人工门会自动展开，可单独收起。点“待处理”回到原卡片，点“任务”查看分工和历次调用。可以单独取消某次子任务调用，也可以取消整轮。
- **边看改动边对话**。打开 Git 工作树根目录，点“项目改动”分开查看已暂存和未暂存的差异。这里也包括对话开始前的改动，未跟踪文件只列名称。
- **一个项目，多种模型**。接入本机官方程序或直连 API。在输入框里为下一条消息选模型。普通对话中，模型列出可选档位时还能[单独调整本轮推理强度](docs/wiki/installation.md#选择下一轮模型)。新对话的默认模型可在设置中更改。
- **让界面适合自己**。在“设置 → 外观”切换界面语言，选择浅色、深色或跟随系统，分别设置界面字体和代码字体，预览字号与行距。
- **轻量桌面端**。Go Core 按需启动，Tauri 2 窗口复用系统 WebView2。关闭窗口后，已开始的持久轮次继续运行，Core 空闲后自动退出。

## 群星系统

一次性的任务可以直接交给主 Agent。经常需要同样的分工时，可以把提示词、模型、权限和工作步骤分别保存。

| 想做什么 | 在哪里设置 |
| --- | --- |
| 一模型一提示词 | [设置 → 模型提示词](docs/wiki/skills.md#模型提示词)。按完整的 `实例/模型键` 设置全局规则或当前项目规则，保存前预览来源、覆盖与截断。 |
| 让主 Agent 自己决定如何分工 | [恒星与行星](docs/wiki/configuration.md#角色模板)。恒星负责主任务，行星负责子任务。每个角色可设首选、备用模型、推理强度和工具权限。模板可分全局、工作区和项目保存。 |
| 把审查流程固定下来 | [群星系统](docs/wiki/installation.md#管理工作流模板)。例如让一颗行星分析改动，另一颗复核，最后由你在人工门放行或退回。画布可连接依赖与产物，逐节点预检，运行后在对话中查看进度。 |

普通对话默认只有主 Agent 可以派发任务。它优先选合适的全局或工作区行星，没有合适模板时可用 `list_models` 查询[本次允许的模型与档位](docs/wiki/tools.md#普通任务分派)，再用 `task` 派发。项目模板只供手选和群星使用。同一 ID 的项目模板也会遮蔽下层版本。

## Windows 桌面版

请只运行可信来源的 [Windows x64 未签名完整安装包](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe)。安装器仅为当前用户安装，保留配置和 `PATH`。缺少 WebView2 时会先征求下载确认。自行编译可参考[桌面配对构建](docs/wiki/installation.md#windows-桌面开发版)。

首次打开时，如果系统首选语言是中文（含繁体中文），界面会显示简体中文，其他语言则显示英文。在 **设置 → 外观** 可选择跟随系统、简体中文或英文。下次打开桌面窗口时语言变更生效，关窗前请先复制未发送的草稿。

1. 从开始菜单打开 **StarsCode Desktop**。若还没有配置，按“首次设置”操作。也可随时从 **设置 → 添加模型** 进入。
2. 选 **本机官方程序**，使用已登录且受支持的 Codex、Claude Code、Kimi Code 或 Antigravity CLI。也可选 **API 直连**，填写密钥并选择模型。支持 OpenAI Chat Completions、Responses、Anthropic Messages、Gemini 和兼容的本地服务。查询模型列表可能联网，可改用离线建议或手填。[接入条件](docs/wiki/installation.md#配置与启动)
3. 首次添加的模型成为主模型。之后在 **设置 → 已添加** 复用连接、管理凭据或更改默认与用途。保存配置不会发送对话。
4. **打开项目 → 新对话**，核对权限和模型，按 `Enter` 换行，`Ctrl+Enter` 发送。切换后端需要交接时，先核对[交接预览](docs/wiki/installation.md#预览与确认交接)，确认后才发送。切换项目或会话会保留本窗口草稿。

### 图片、视频与绘图

支持的 Native 模型可接收[图片](docs/wiki/installation.md#发送图片)或[短视频](docs/wiki/installation.md#发送短视频与追问)。想画图时直接描述需求，模型自行判断是否调用绘图工具 `generate_image`。普通对话每轮最多发起一次绘图请求，也可能只回复文字。

[专用绘图模型](docs/wiki/installation.md#绘图预览与另存)优先。未设置时，仅当前会话模型能绘图才可自绘。绘图目标须为开启 `imageOutput` 的 Native OpenAI Responses 模型。它收到绘图指令和本轮明确选用的图片，可能另行计费。失败不会自动重试或改投。成功后可预览，另存到工作区时不覆盖已有文件。

## 桌面与终端接力

同一台机器、同一系统用户和同一 `STARSCODE_HOME`（默认 `~/.starscode`）下，桌面端、CLI 和 TUI 共用配置、持久会话与本机 Core。使用同一项目打开原会话即可继续。关窗和断线不会取消任务。[跨端接管](docs/wiki/usage.md#跨端续聊与接管)要满足原会话的绑定与权限要求。CLI 能提示待项，需在有权限的桌面端或 TUI 应答。

本版桌面包和六份终端归档从 `main` 的同一标签、同一提交构建，使用同版 Core。搭配使用时请选同一版本。`terminal` 分支保留独立维护基线。[构建与交付](docs/release.md)

### 启动 CLI 和 TUI

解压[对应平台的终端包](#下载-v200)，将 `starscode`（Windows 为 `starscode.exe`）所在目录加入 `PATH`，或直接使用程序路径。运行 `starscode version` 和 `starscode paths` 核对版本、配置目录与工作区。

[从源码构建](docs/wiki/installation.md#从源码构建)需要 Go 1.26+。在仓库根目录执行 `make build`，Windows PowerShell 使用 `./scripts/dev.ps1 -Action build`，程序生成在 `bin` 目录。

如果已在桌面端配好模型，可直接启动。首次从终端设置时，先运行 `starscode config validate` 补齐模板，按[配置示例](configs/agent.json.example)编辑 `agent.json` 和 `env`，再运行一次本地校验。`agent.local.json` 优先于 `agent.json`。

```sh
starscode
starscode tui --mode plan
starscode --continue
starscode run --mode plan "解释这个项目的结构"
starscode run --continue "继续分析"
starscode run --ephemeral --mode plan --json "总结当前工作区的修改"
```

- **TUI** 用 `Ctrl+S` 找会话，`Ctrl+L` 选模型，`Tab` 切换模式，`F5` 看任务树，`F6` 审批或回答。`starscode --session T` 打开指定会话。`/quit` 退出持久界面，活动轮继续运行。
- **CLI** 用 `starscode run` 发起单轮，参数放在任务前。新会话默认使用 Native，官方程序需指定 `--driver` 和对应模型。按回执中的树 ID `T` 和轮次 ID `R`，用 `starscode attach T R` 跟随，`starscode cancel T R` 取消，空闲时用 `starscode run --session T "继续"` 续聊。
- **临时模式** 用 `--ephemeral` 启动仅限 Native 的进程内 Core，会话仅存内存，退出后不能跨端接管。工具仍按所选模式执行。[完整命令与限制](docs/wiki/usage.md)

## 文档与数据

会话保存在本机。模型、官方程序及启用的网页和 MCP 工具可能向对应服务发送数据。请核对连接、项目规则和工具权限。已有会话沿用原绑定，连接被删除或地址、实际模型、认证范围改变时会暂停续聊。[执行边界](SECURITY.md) · [会话与备份](docs/wiki/database.md)

双击 `docs/wiki/index.html` 可离线阅读和搜索。另见[配置与模型](docs/wiki/configuration.md)、[工具](docs/wiki/tools.md)、[规则与技能](docs/wiki/skills.md)、[架构与 IPC](docs/wiki/architecture.md)、[配置 Schema](configs/agent.schema.json) 和[当前待办](docs/backlog/current.md)。

## 许可证

[Apache License 2.0](LICENSE)。
