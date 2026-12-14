# StarsCode

用 Go 编写的编程 Agent。通过交互式界面或命令行，理解项目、编辑文件并执行命令。

[English](README.md) · [使用文档](docs/wiki/README.md) · [下载发布包](https://github.com/yyZe0122/StarsCode/releases) · [参与贡献](CONTRIBUTING.md)

## 功能

- **终端交互**支持切换模型、恢复任务树、编辑下一轮草稿，以及直接回答 Agent 的澄清问题。
- **两种执行模式**：使用 `plan` 阅读和规划，使用 `agent` 修改文件、运行命令。
- **工作区搜索**支持 `glob` 和 `grep`，默认遵循 `.gitignore`，并报告跳过项与截断原因。
- **自由选择模型**：支持 OpenAI 兼容 Chat Completions、Responses、Anthropic Messages 和 Gemini，也可连接兼容协议的本地服务。
- **可接管的轮次**由按需启动的本机 Core 执行。TUI 和 CLI 的持久轮都可凭树 ID 和轮次 ID 在另一个终端继续跟随。`--ephemeral` 将轮次保留在进程内存中，退出即释放。
- **可选功能**包括文件技能、MCP 服务、子任务和网页搜索，均可通过配置单独关闭。
- **单个 Go 程序** `starscode` 在 Windows、Linux 和 macOS 上提供 CLI、TUI 和按需启动的 Core。Windows x64 另有中文桌面窗口。

会话数据保存在本地。模型调用以及启用的网页和 MCP 工具会访问所配置的服务。

## 安装

以下方式安装独立的 Go 程序，支持 Windows、Linux、macOS 的 amd64 和 arm64 架构。仅从源码构建时需要安装 Go。使用图形界面请看 [Windows 桌面版](#windows-桌面版)。

**Windows — [Scoop](https://scoop.sh)：**

```powershell
scoop bucket add starscode https://github.com/yyZe0122/scoop-bucket
scoop install starscode/starscode
```

**macOS — [Homebrew](https://brew.sh)：**

```sh
brew install --cask yyZe0122/tap/starscode
```

**Linux / macOS — 用户安装脚本：**

```sh
curl -fsSL https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install-user.sh | sh
```

**Windows PowerShell — 不使用 Scoop 的安装方式：**

```powershell
irm https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install.ps1 | iex
```

用户安装脚本下载选定版本、校验 SHA-256，并保留目标配置目录中的已有文件。安装后重新打开终端，运行 `starscode version` 确认版本。

也可以在 [Releases](https://github.com/yyZe0122/StarsCode/releases) 下载压缩包，使用 `checksums.txt` 校验后，将 `starscode`（Windows 为 `starscode.exe`）放入 `PATH`。

<details>
<summary>从源码构建</summary>

从当前源码构建需要 **Go 1.26+**。先克隆仓库：

```sh
git clone https://github.com/yyZe0122/StarsCode.git
cd StarsCode
```

Linux / macOS：

```sh
make build
./bin/starscode version
```

Windows PowerShell：

```powershell
./scripts/dev.ps1 -Action build
./bin/starscode.exe version
```

</details>

更新命令、安装目录和版本选择见[安装说明](docs/wiki/installation.md)。升级已有安装前，请先阅读[迁移说明](docs/wiki/installation.md#从旧版迁移)和对应版本的发布说明。

### Windows 桌面版

当前可[从源码构建](docs/wiki/installation.md#windows-桌面开发版) **Windows x64 未签名候选包** `starscode-desktop_<Version>_windows_amd64_unsigned.exe`。请确认来源并核对打包脚本输出的 SHA-256。若某个 Release 提供桌面包，请核对同版本 `checksums.txt`。哈希不能证明发布者身份。

[安装器](docs/wiki/installation.md#windows-桌面安装包)复用已有的 WebView2 Runtime。缺少时，经你确认才从微软在线下载并验证引导程序的签名，再安装运行时。断网或失败时，请恢复网络或先从微软安装 Evergreen WebView2 Runtime，再重跑完整安装包。

安装器只为当前用户安装到 `%LOCALAPPDATA%\Programs\StarsCode Desktop`，不修改 `PATH` 或配置，不自动启动应用或 Core，可与独立 CLI 共存。

从开始菜单打开 **StarsCode Desktop**。应用可创建缺失的 `STARSCODE_HOME` 目录（默认 `%USERPROFILE%\.starscode`），启动时不生成模板。连接支持 `config_manage` 的 Core 后，若两份配置文件都不存在，窗口会直接打开[首次设置](docs/wiki/installation.md#配置与启动)。点过“稍后配置”或需要新连接时，点左侧 **设置 → 添加模型或连接**。已有连接从 **设置 → [管理实例与模型](docs/wiki/configuration.md#桌面设置)** 直接打开已保存的目录。

在“模型来源”中选“本机官方程序”或“API 直连”下的产品。连接 ID 自动生成。使用 OpenAI、Anthropic、Google Gemini API 或 DeepSeek 预置时，在密码框输入 API 密钥，按回车或移到模型选择框即可查询一次账号模型列表。离线时可选内置建议。若用自定义 URL，保存后可手动发现。

使用官方程序时，先在对应程序完成登录。新建 Codex、Claude Code 或 Kimi Code 实例默认选“本机官方登录”，也可选“按实例隔离”。同产品的本机实例可能共用账号、设置和历史。使用本机 Gemini 请选择 **Antigravity CLI · Gemini**，需安装 `agy`。发起对话前，在 CLI 的 `/config` 中[选择 Default](docs/wiki/configuration.md#antigravity-cli-实例)，且不能附加系统规则。

选择本机登录的 **Codex、Claude Code 或 Antigravity CLI** 后，StarsCode 会列出本机版本并通过选中的已校验程序[查询模型](docs/wiki/configuration.md#官方-cli-版本检查)。查询可能联网，不发送对话。桌面应用随附的受支持 CLI 也能选。Codex 会沿用本机服务商和模型设置。模型列表可能来自官方缓存，实际可用性以运行时为准。

展开模型的推理强度可选择程序返回的档位。Codex 和 Claude Code 按连接和模型保存偏好，留空沿用官方设置。Gemini 按原始模型 ID 保存对应档位。离线仍可选已添加项、查看建议或手填。

选好模型后点 **添加**。首次添加的模型会成为主模型。以后选定的官方模型也会存入目录，只有勾选“同时设为主模型”才会切换。只想保存连接时，留空模型名，点“仅添加连接”。

在“管理实例与模型”中点官方实例的 **复用连接**，勾选、取消勾选或手填模型 ID，再点“保存模型目录”。移出目录不会解除绑定，也不影响手填其他模型名。

填写了密钥时，窗口先保存配置，再核对引用并[保存本地凭据](docs/wiki/configuration.md#桌面凭据)，已有值不会自动覆盖。若只保存了配置，核实后只重试凭据。保存不会发送任务。新会话直接使用已保存的配置，运行中的轮次不受影响。已有会话默认沿用原模型，仅轮换密钥时下轮使用新值，进程环境变量优先。

打开已保存且有凭据的预置 HTTP 实例，会按保存版本自动[获取账号模型列表](docs/wiki/configuration.md#检查实例与发现模型)一次。查询可取消或重试。点“选择”会保留同名模型的原设置和 API 模型 ID，另点“保存模型”才写入。若只有检查权限，可手填实例 ID 按需检查。

无需连接 Core 即可在“设置” → “关于”复制项目地址。点击“给我 Star”会用系统浏览器打开项目页，你可以在那里点 **Star** 支持 StarsCode。

[手工升级或卸载](docs/wiki/installation.md#手工升级与卸载)前，先处理待项、让活动轮结束，退出桌面端、TUI 和 CLI，等待 Core 正常退出。升级请运行新版完整安装包。若文件占用或替换失败，请排除原因后重跑完整包，切勿单换程序。卸载保留配置、凭据和会话。

桌面端冷启动 Core 时要求同目录的 `starscode.exe` 与构建时嵌入的 SHA-256 匹配。连接已有 Core 时只核验本机身份并协商 IPC 1.7 能力，不检查产品版本。点顶部“已连接”查看 IPC 版本、实例 ID 和主连接能力。若 Core 随后退出，已有配置时可先用同一配置启动 TUI，再点“重新连接”。若尚未创建配置，请先复制未保存的草稿，再重新打开桌面应用。

点“已连接” → [“诊断日志”](docs/wiki/installation.md#查看诊断日志)，按级别、组件或树 ID 筛选所有项目的脱敏记录。翻页后点“回到实时”继续跟随。日志专线中断时可点“重试”补读，无法核实的序号范围会标出。关闭日志不影响活动轮次。

点“打开项目”选择文件夹，或输入工作区绝对路径。支持 `workspace_index` 时，可在左侧分页浏览项目、按标题打开会话，搜索已加载的项目路径、会话标题或树 ID。缺少索引但支持 `list_roots` 时，可查看当前项目最近的最多 50 个会话。也可直接按树 ID 打开。

打开空闲会话，点顶部“⋯”可[重命名或永久删除](docs/wiki/installation.md#改名与删除会话)。若会话已移出但清理未完成，请在本窗口的原项目下继续清理。关窗后桌面不保留续清提示。

在中间阅读对话，顶部显示当前模型、生效模式和轮次状态。顶部“任务”显示当前轮的任务总数，包含根任务。点开右侧面板可[查看任务树](docs/wiki/installation.md#查看线程与任务树)，展开“模型与 ID”核对完整标识和后端绑定。宽屏可同时编辑草稿，窄屏可关闭抽屉回到对话。

打开 Git 工作树根目录后，点顶部[项目改动](docs/wiki/installation.md#查看项目改动)即可查看已暂存和未暂存的差异，无需先发消息。未跟踪文件只列名称。清单包含对话开始前的修改，面板只读。

打开会话时，[对话区](docs/wiki/installation.md#阅读根输出与历史)先显示最多 8 KiB 的根任务回复节选。若本次连接支持 `root_history`，首个成功加载的历史页会替换节选。缺少该能力或首次读取失败时，节选和实时流仍会保留。

同时支持 `root_history` 和 `task_history` 时，对话区还会显示已归档的用户输入，长文本展开后分片读取。“本窗口已发送”只反映本窗口收到的发送回执。在右侧点“历轮记录”或“历次调用”，可沿子任务链接[逐级查看任务历史](docs/wiki/installation.md#逐级查看任务历史)。

点“更早”或“更晚”翻页，窗口同时保留最多 3 页历史。也可按轮次 ID 只读查看打开线程时已提交的输出，点“返回当前流”继续跟随。

点“新对话”后，首次发送才会创建会话。在底部输入任务，按 `Enter` 换行，按 `Ctrl+Enter` [新建会话或发送下一轮](docs/wiki/installation.md#新建线程与发送下一轮)。窗口按项目和会话在内存中分别保留草稿及下一轮选择。运行时可以起草，结束后须手动发送。

点[“添加附件”或“添加图片”](docs/wiki/installation.md#发送图片)选择一张本地 PNG、JPEG 或 WebP（最多 512 KiB），可以只发图片。点发送才上传，发送前可重选或移除。需要支持识图的 Native Chat 或 Responses 模型开启 `imageInput`。使用角色时，角色也须允许图片输入。

要[发送短视频或追问](docs/wiki/installation.md#发送短视频与追问)，用开启 `videoInput` 的 Native Gemini 模型。点“添加附件”选择一个 MP4 或 WebM（最多 8 MiB、60 秒），可附问题。续轮会回放原视频。视频不能与图片混用或同时请求绘图。

要[绘图、预览与另存](docs/wiki/installation.md#绘图预览与另存)，打开“本轮绘图”，使用已启用 `imageOutput` 的 Native Responses 模型。生成图会出现在该轮末尾。点“预览图片”查看，或点“另存…”在工作区新建文件。工作流的绘图由行星输出端口触发，人工门可在审批前预览待审图片。

点 **设置 → 管理角色** 或侧栏的“角色”[浏览和预检模板](docs/wiki/configuration.md#浏览与预检角色)。多个角色可以复用同一实例。有管理权限时，切到“全局”“工作区”或“项目”可[新建或编辑角色](docs/wiki/configuration.md#新建与编辑角色)。保存不会自动选用。

点左侧[“工作流”](docs/wiki/installation.md#管理工作流模板)打开“群星工作流”，查看当前项目的有效模板。切到具体层，点“新建”或“编辑”，在[画布](docs/wiki/configuration.md#编辑工作流图)上绑定角色、设置终点和连接端口。节点可单独选模型，留空继承。角色指定了模型时，沿用角色绑定。保存后从“有效”重选，点“预检”查看各节点的条件和阻断原因。预检不会启动工作流。要[启动工作流](docs/wiki/installation.md#启动工作流)，点“运行…”，填写本次任务。输入框下方可切换本次主模型。启动时冻结所选模型，不改全局默认。恒星有媒体输出端口时，按提示添加一张图片或一个短视频作为种子，再点“新建并运行”。可在人工门审批卡片中预览视频，核对后手动播放。

选中会话后，点顶部“工作流进度”或“核实工作流”[跟随跨轮进度](docs/wiki/installation.md#查看工作流进度)。展开节点查看依赖、尝试和产物版本。挂起时可按允许的操作[继续、重定向、改参或终止实例](docs/wiki/installation.md#处理工作流决策)。对话首屏不可用时仍可按原项目和树 ID 核实。若图显示失租，请先核对外部影响，再[裁决原轮](docs/wiki/installation.md#裁决失租轮次)。

若进度提示“自动续轮未启动”，请先恢复原连接或补齐凭据，再手动选择“继续”或“终止实例”。上轮结果和剩余次数会保留，保存设置或重开会话不会自动重发。

在“设置 → 管理角色”中可为[同一个角色](docs/wiki/configuration.md#新建与编辑角色)指定首选模型，点“添加备用”按顺序添加其他模型。每项可单独设置支持的推理强度。缺少多模型支持的客户端无法覆盖已设置备用项或独立强度的角色。使用默认槽的角色沿用主模型或对应的用途槽。

普通新会话或新子任务首次执行时会跳过已确认缺失的候选。发出请求后，仅当 API 直连明确因限流或配额不足拒绝首次推理，且能确认尚未执行时，才会尝试备用模型。已有输出、已调用工具或结果不明时不会重发。

在新对话输入区点[“选择角色”](docs/wiki/installation.md#在新对话中选用角色)。若已手动选择模型或模式，按提示点“清除选择”后再打开。选择继承工作目录且文本预检为“允许”的恒星，核对来源、提示词、模型和权限，点“选用此角色”。输入任务后点“新建并发送”。发送前点“清除角色”可保留正文并改选模型。普通续轮沿用冻结版本、生效模型和推理强度。

会话顶部显示当前模型，输入框下方显示本次或下轮选择。支持 `config_catalog` 和 `turn_selection` 时，新对话默认使用主模型对应的后端，包括官方 Agent。续轮默认沿用当前绑定。点模型可[搜索和切换](docs/wiki/installation.md#选择下一轮模型)，也可直接进入“添加模型或连接”或“管理实例与模型”，正文、附件和草稿选择都会保留。点“选项”查看完整绑定或手填，点“恢复继承”撤销改选。切换模型只改草稿，不发送任务或修改全局默认。

对话和群星共用模型目录。点具体实例可查看已配置的键。空模型表还可选择离线建议或账号列表中的模型。新建对话或启动工作流时，打开支持本机查询的官方程序或满足[自动查询条件](docs/wiki/installation.md#选择下一轮模型)的预置 HTTP 实例会查询一次账号列表。发送前若发现继承的主模型变化，窗口保留草稿，提示核对。已有会话的选择器只显示本地候选。目录不可用时仍可手填完整引用。

切换后端或更换 Codex、Claude 的实例或模型还需 `turn_handoff`。此时 `Ctrl+Enter` 只打开[交接预览](docs/wiki/installation.md#预览与确认交接)。修改正文后点“重新准备”，核对后点“确认交接并发送”。点“交接详情”可只读查询投递状态。ACP 和 Antigravity CLI 不支持交接。

切换项目或会话、点“新对话”或关窗都不会取消活动轮。右侧当前任务树中的“取消调用…”只影响[指定的子任务调用及其活动后代](docs/wiki/installation.md#取消与结果核实)，父任务和兄弟分支继续运行。“取消当前整轮”始终针对整个活动轮，即使正在阅读旧轮输出。发送或取消结果未知时，先核实再操作。

输入框上方的“待处理”按类型显示数量。点击后在右侧[逐项审批或回答问题](docs/wiki/installation.md#处理审批与提问)。群星人工门可从“工作流进度”直达对应卡片。即使正在阅读旧轮历史，待项也只属于当前活动轮。展开卡片，核对待项编号和任务路径。审批时先看摘要和影响，再点“允许本次”或“拒绝”。

提问支持单选、多选或手输答案。未提交的回答只保存在本窗口，切回同一 Core 的原会话后会先核实待项再恢复草稿。手输内容优先。多选按列出顺序用英文分号加一个空格连接。最终答案须为 1–8192 字节的 UTF-8 文本。

断线或缺少 `human_interactions` 时，待项只读。若其他客户端先应答，窗口会移除该卡片。若提示应答结果未知，请保留请求 ID，先核实待项，切勿重复提交。

## 快速开始

以下步骤适用于终端。桌面用户可直接在[首次设置](docs/wiki/installation.md#配置与启动)中创建配置。

1. 运行 `starscode config validate`，在 `STARSCODE_HOME` 补齐缺失模板。默认目录为 `~/.starscode`，Windows 对应 `$env:USERPROFILE\.starscode`。
2. 编辑 `agent.json`，选择 provider 和模型，并在 `env` 文件中填写密钥。生成的示例使用 `deepseek1/deepseek-chat`，填写前配置校验会报告缺少 `DEEPSEEK1_API_KEY`。
3. 执行 `starscode config validate` 检查本地配置，再在项目目录启动 `starscode`，输入需要完成的任务。该检查不会请求模型服务。

```sh
starscode
starscode --mode plan
starscode tui --mode plan
starscode --continue
starscode run --mode plan "解释这个项目的结构"
starscode run --continue "继续分析"
starscode run --ephemeral --mode plan "总结当前工作区的修改"
starscode run --json "总结当前工作区的修改"
```

用 `starscode models` 离线列出主模型、用途槽和 Provider 目录中的模型，无需备齐密钥。`starscode models refresh` 先匿名刷新公共模型限额缓存，再向 stdout 输出同一格式的本地列表。缓存告警写入 stderr。[模型列表与刷新](docs/wiki/usage.md#模型列表与刷新)

## 配置

桌面端、持久和临时 TUI、CLI 都通过 `STARSCODE_HOME` 选取配置目录。`--config-dir` 是内部 `core serve` 的专用参数。`agent.local.json` 优先于 `agent.json`。其他 provider 和模型可参照示例填写。[配置示例](configs/agent.json.example)

本机 IPC 1.7 客户端可协商 `config_catalog`，用 `saved` 查看已保存的目录，用 `running` 查看新会话的候选。持久 Core 还提供 `config_manage`，支持首次初始化、修改 Provider、模型和用途绑定，以及单独保存本地 `env` 凭据。配置和凭据分别在保存成功后生效。[本机配置管理](docs/wiki/configuration.md#本机配置管理)

桌面端与持久 Core 逐项协商[实例检查与元数据刷新](docs/wiki/architecture.md#实例检查与元数据刷新)的 IPC 1.7 能力。每次操作单独连接。轮次 CLI 和 TUI 不请求这些能力，`starscode models refresh` 直接刷新缓存。

- `provider_probe` 默认只查本机，`scope=remote` 读取已保存 HTTP 实例的模型列表首页。`provider_models_discover` 查询已保存实例，`preset_models_discover` 仅用固定预置和本次输入的密钥在保存前查询。三者都不发起推理。
- `model_metadata_refresh` 匿名访问 models.dev，刷新公共模型限额缓存。仅刷新缓存时，已有快照须重启 Core 才能采用新限额。取消不会回滚已更新的缓存。
- `official_setup_check` 在保存前核对默认 Codex 或 Antigravity CLI 安装及本机设置，不启动程序、联网或验证登录身份。
- `official_models_discover` 通过已校验的本机 Codex、Claude Code 或 Antigravity CLI 查询模型及可用强度。查询及写入 `model_efforts` 需要同时具备 `config_manage`、`official_local_auth` 和 `official_models_discover`。
- `official_cli_check` 默认只查本机，点“联网查询上游版本”才匿名访问 GitHub 或 npm，不安装或升级程序。

凭据文件读取错误会隐藏路径。配置了密钥、自定义请求头或请求路径查询参数时，HTTP 适配器用本地诊断替换服务端错误原文，保留状态码和重试信息。[认证与错误处理](docs/wiki/provider-protocols.md#认证与装配)

[官方实例](docs/wiki/configuration.md#官方-agent-实例)在 `provider.<id>` 填写 `driver`、`executable` 和可选的 `auth_mode`。`codex`、`claude` 和 `acp`（`acp_profile: "kimi-code"`）省略登录方式时沿用 `isolated`，登录资料保存在 `<config>/platform/v2/auth/<driver>/<id>/`。`local` 由核验过的官方原生程序使用已有登录，StarsCode 不核实当前登录者。可选 `env` 仅接受 `LANG` 和 `LC_ALL`。宿主按白名单构造最小子进程环境。官方实例不支持 `--ephemeral`。

Core 在编译期注册五个 Driver，默认使用 Native。Native、Codex 和 Claude 都可承接子节点，并在当前调用获得 `Task` 权限时通过宿主派发。ACP 和 Antigravity CLI 只接收根轮。[Driver 能力](docs/wiki/architecture.md#core-driver-注册与能力)

Core 为每次 Codex 根轮或子任务调用使用官方 Codex CLI 启动受管 stdio app-server，并绑定官方线程。支持 `0.171.0`，Windows x64 的本机登录还支持`0.177.1`（含桌面版随附程序）和 `0.177.4`。Codex 要求持久化 `agent` 模式及文件修改、Shell 和 MCP 权限，声明 `StrictPlan=false` 和 `HostTasks=true`。新建和续接时，Driver 核验完整的 `workspaceWrite` 沙箱策略，包括可写范围仅限工作区、`networkAccess=false` 和临时目录排除项，同时核验 `untrusted` 审批策略、`user` 审批人、所选登录方式的凭据存储、禁用内建多代理以及 MCP 审批和普通提问的功能开关。使用本机登录时，请核对机器和用户配置中的凭据存储方式。机器目录存在额外执行规则时，StarsCode 会拒绝启动该实例。[Codex app-server 驱动](docs/wiki/architecture.md#codex-app-server-驱动)

使用本机登录时，续轮始终使用该会话在 StarsCode 中绑定的模型。即使你在其他客户端为同一线程换过模型，下一轮也会恢复原绑定。全局默认模型保持不变。

新建 Codex 线程有 `Task` 权限时，Driver 通过 `dynamicTools` 注册宿主 `task` 工具，经 `item/tool/call` 受理调用。原父节点用 StarsCode 的 `task_id` 续接子节点。Codex 续接使用已提交的官方线程 UUID，`thread/resume` 省略 `dynamicTools`。曾注册 `task` 的线程若当轮失去 `Task` 权限，Core 拒绝续接。首次未注册的线程续接后仍无该工具。[Codex 宿主子任务](docs/wiki/architecture.md#codex-宿主子任务)

Core 以持久化 `agent` 模式通过流式 stdio 运行本机官方 Claude Code `2.1.332`。Driver 为每个根或子节点绑定官方会话 UUID，并在每次调用时投递本轮规则。有 `Task` 权限时，通过 SDK MCP 提供 `mcp__starscode__task`。原父节点用 StarsCode 的 `task_id` 续接同一子节点。[Claude Code 官方 CLI 驱动](docs/wiki/architecture.md#claude-code-官方-cli-驱动) · [Claude Code 实例配置](docs/wiki/configuration.md#claude-code-实例)

Claude Code 官方程序报告模型回退时，StarsCode 单独提示影响的是主会话还是局部回复。下一轮仍请求你原来选择的模型。StarsCode 不会为回退重发消息。

Claude 驱动在原生 Windows 上启用按次官方审批。每次批准只授权当前工具调用，权限不持久化。经审批放行的 Shell 命令以当前操作系统用户权限运行。原生 Windows 侧无操作系统级文件系统或网络沙箱隔离。[Claude 原生审批与提问](docs/wiki/architecture.md#claude-原生审批与提问)

Core 通过受管 stdio 运行 ACP v1 持久化 `agent` 根轮。将 `acp_profile` 设为 `kimi-code`，并使用本平台的官方 Kimi Code CLI `2.9.1` 原生可执行文件。Driver 核验 SHA-256、所选模型和 `default` 权限模式。该实例拒绝非空 StarsCode 规则，支持在 Core 重启后续接已核验未接收规则的会话。[ACP 驱动](docs/wiki/architecture.md#acp-官方本机实例驱动) · [Kimi Code 实例配置](docs/wiki/configuration.md#kimi-code-acp-实例)

使用本机登录时，Kimi Code 会话绑定创建时的服务区域。切换区域后请新建会话，切回原区域可继续原会话。未记录区域的旧本机会话仅可查看。隔离登录不受影响。

StarsCode 对 Kimi Code 实际发出且归属当前轮次的权限请求逐项人工确认。Kimi Code 默认策略可直接放行部分只读 Shell 命令、满足条件的 POSIX Git 工作区内 `Write` 和 `Edit` 调用，以及内建 `Agent` 工具。StarsCode 无额外的 ACP 操作系统级沙箱。ACP 根轮拒绝交接与宿主任务派发。[ACP 原生审批](docs/wiki/architecture.md#acp-原生审批)

[Antigravity CLI](docs/wiki/architecture.md#antigravity-cli-驱动) 使用 `driver: "antigravity"`、`executable: "agy"` 或可信原生程序绝对路径，锁定 `1.5.30`。仅支持持久 Core 的 `agent` 普通文本根轮，要求最终规则为空、步数不限并开放文件写入、Shell 和 MCP 权限。不能使用媒体、子任务、工作流或交接。需现场批准的操作默认拒绝，已有官方策略仍生效，StarsCode 不接管审批。

本机 IPC 1.7 客户端可通过持久 Core 在全局、工作区和项目三层管理[角色模板](docs/wiki/configuration.md#角色模板)与[工作流模板](docs/wiki/configuration.md#工作流模板)。普通对话可用 `start_turn.profile_ref` 手选恒星。节点首次准入时固定版本，续接沿用冻结副本。[模板接口与预检](docs/wiki/architecture.md#模板接口与预检)

**让主 Agent 自动分派任务。** 在“设置 → 管理角色”中，把常用分工保存为全局或工作区的行星。可派发的 Native、Codex 和 Claude Code 主 Agent 每轮收到[可用角色目录](docs/wiki/tools.md#普通任务分派)，自行决定是否拆分任务、用 `task.profile_ref` 选谁以及如何汇总结果。项目角色只供手选和群星使用。项目中启用同名角色后，主 Agent 也不能绕过它自动调用被遮蔽的版本。

**图片与短视频**通过[本机 IPC 1.7](docs/wiki/architecture.md#会话媒体)接入 Native。Chat 和 Responses 可识图，Responses 可按请求生成单张 WebP，Gemini 可理解短视频。每轮最多新增一个附件。按[实际模型](docs/wiki/configuration.md#http-provider)分别开启 `imageInput`、`imageOutput`、`videoInput`，三项默认关闭。客户端可分片读取同树已提交的媒体，只有持久 Core 能把生成图导出到工作区新文件。Windows 桌面端支持图片和短视频输入、工作流媒体种子、绘图、待审媒体预览和生成图另存，CLI 和 TUI 无媒体操作入口。

**运行工作流**时，Go 客户端可先用 `workflow_preflight` 检查每个节点，再用 `workflow_start` 新建任务树。Core 一次冻结整张图和全部角色。恒星通过[宿主工具](docs/wiki/tools.md#工作流监督)逐步委派，行星可处理用户提供的图片或视频，按版本交付文本、生成图片或转交原视频，人工门可放行或退回返工。用返回的 `tree_id` 调用 `workflow_view` 和 `workflow_subscribe` 跟踪跨轮进度。持久 Core 重启后可用 `workflow_decide` 处理挂起决策。若旧轮失租，先核对外部效果，再用 `workflow_resolve_run` 裁决。临时 Core 退出即释放实例。CLI 和 TUI 均无工作流管理或启动命令。[工作流运行与控制](docs/wiki/architecture.md#工作流运行与控制)

每次根轮或子任务调用都从全局和实际执行目录的 `.starscode` 读取 `AGENTS.md`，每层依次应用默认、Provider 实例、完整模型引用和任务角色规则。选用角色模板时，`initial_prompt` 插在两组规则之间。后面的同名块优先，Core 对最终文本计算 SHA-256。[运行规则](docs/wiki/skills.md#运行规则)

Native 模型提示词中的技能目录只列有限数量的 ID 和描述，正文按需加载。TUI 中 `/skills` 的技能目录和 `chat.commands` 补全仅用于 Native。关闭文件技能后，运行规则和 Native 模板仍可用。[规则、技能与模板](docs/wiki/skills.md)

`chat.max_iterations` 默认为 `0`，表示不限步数。`1`–`256` 限制 Native 单次提交与子任务共享的逻辑模型请求数。Core 要求所有官方程序调用不限步数。默认有效时长上限为 30 分钟。发起人工交互的任务等待应答及重新获槽期间，Core 暂停该任务的有效耗时计时。Native 在工具批次连续重复三次或两个不同批次交替出现三对时停止本轮。[chat 配置](docs/wiki/configuration.md#chat)

默认只有主 Agent 可以派发任务（`chat.task.max_depth = 1`）。设为 `0` 禁止派发，设为 `2`–`8` 允许有权限的子任务继续派发。Core 在首次记录上限时为整棵树固定深度和 `chat.task.max_tree_nodes`（默认 `128`，跨轮去重且包含根节点）。子节点在同一次原子准入中受这两个上限、祖先权限、剩余步数和有效耗时，以及继承的绝对截止约束。[Core 任务树准入](docs/wiki/architecture.md#core-任务树准入)

`chat.task.max_concurrency` 设置同一 Core 内所有工作区和任务树共用的执行槽数量，默认 `2`，范围 `1`–`16`。父任务等待子任务时归还执行槽，结算后进入 FIFO 队尾。将 `max_depth` 设为 `2` 或更高时，单个执行槽即可运行 `Native → Codex → Native`、`Native → Claude → Codex` 或 `Native → Claude → Native` 三层任务树。[Core 执行槽调度](docs/wiki/architecture.md#core-执行槽调度)

持久化 Core 中，Native、Codex 和 Claude 父节点均可通过任务工具的 `worktree: true` 为 Native 子节点申请同级 worktree。Core 在准入时固定父工作区的 Git 仓库与当前提交，在 `<config>/platform/v2/worktrees/<tree_id>-<task_id>` 以 detached HEAD 检出。内外仓各自管理 Git 登记，Core 只向已核验的目标仓登记，并拒绝从受管 worktree 再申请独立目录。隔离任务和共享该目录的后代只能用文件工具访问目录内的用户文件，`.git` 受保护，Shell 和 MCP 均禁用。分配确认后，目录在任务完成、失败、取消及 Core 重启后保留。[Core 同级 worktree](docs/wiki/architecture.md#core-同级-worktree)

Core 取消可从根任务或指定子树级联到活动后代。受影响的调用从首次有效触发起共用 3 秒收尾宽限，用于终止进程、补写记录和释放租约。会话 `io.lock` 按该截止时间等待。健康的 MCP 连接可在子任务续接时复用，Engine 关闭时并发释放。[执行与取消](docs/wiki/architecture.md#错误与取消)

`internal/platform/proctree` 通过 `StartInteractive` 托管交互式 stdio。Windows 挂起启动进程，绑定启用 `KILL_ON_JOB_CLOSE` 的 Job Object 后恢复运行。Unix 以 `Setpgid` 建立进程组，并以 `kill(-pgid, 0)` 返回 `ESRCH` 确认组已退出。`ShutdownContext` 发起优雅关闭，传入 Core 收尾上下文时遵循同一共享截止。Native Shell 与 stdio MCP 使用 `Start`。[受管子进程](docs/wiki/architecture.md#受管子进程启动与回收)

以下开关默认均为 `true`，省略时也保持启用。设为 `false` 可关闭对应能力，已有会话继续保留。

| 能力 | 配置项 |
| --- | --- |
| 文件技能 | `chat.skills.enabled` |
| 子任务 | `chat.task.enabled` |
| 网页搜索、提取及 web 子任务 | `chat.web.enabled` |
| MCP 集成 | `mcp.enabled` |
| 自动上下文压缩 | `chat.compaction.enabled` |

TUI 的 `/compact` 仅提示使用自动压缩。Native 会话日志保留原始记录，并在同一次写入中保存摘要及其覆盖的末条记录锚点。[上下文与压缩](docs/wiki/architecture.md#上下文与压缩)

Core 在每轮开始时核对配置。全局默认的 HTTP 模型缺密钥时，仍可明确选择其他可用模型。例如，默认的 DeepSeek 尚未配置密钥，也可在输入框下选择已登录的 Codex。全局默认保持不变。所选模型和已启用功能依赖仍需通过校验。执行槽数由 Core 首次成功加载的配置确定，调整后须重启 Core。

续聊前 Core 核对[原连接](docs/wiki/database.md#轮次绑定与规则记录)。连接已删除，或服务地址、实际模型、认证范围有变时，会话暂停（`session_connection_changed`），请恢复原连接或新建会话。本机在同一登录范围内换号，StarsCode 仍用原会话 ID 请求恢复，能否续聊由官方程序决定。缺少连接身份摘要的旧历史只读（`session_binding_missing`），请新建会话。StarsCode 不会自动重发。[配置文档](docs/wiki/configuration.md)

Native 会话固定首轮的文本压缩目标。后来更改压缩模型只影响新会话，原目标被删或改址会暂停续聊。普通会话可在权限允许时切换 `plan` 和 `agent`，以后启用的工具不会扩大首轮配置允许的权限。

可选的顶层 `roles` 数组用于声明 `reviewer` 等自定义任务角色。`models` 按用途设置默认模型。[任务角色](docs/wiki/configuration.md#任务角色)

## 使用方式

| Native 模式 | 行为 |
| --- | --- |
| `agent`，默认 | 使用当前操作系统账户的权限直接运行 Native 工具，包括修改文件和运行 shell。 |
| `plan` | 允许阅读、搜索与讨论。工具注册表阻止文件修改、shell 和 MCP。 |

`read` 流式返回 UTF-8 文本，每页 JSON 最多 16 KiB。默认扫描至多 8 MiB 的文件并记录完整 SHA-256。用 `page_only: true` 快速取页，或用 `offset_bytes: 0` 开始，按 `next_offset_bytes` 翻阅大文件。

内置 `write` 和 `edit` 修改已有文件前，会校验本会话记录的 SHA-256 或显式传入的 `expected_sha256`。带证明的文件或父目录已删除时，修改会报删除冲突。新文件采用排他发布，若其他进程抢先创建则保留对方的文件。[文件工具](docs/wiki/tools.md#文件命令与网页)

### Core TUI

`starscode`、`starscode [TUI flags]` 和 `starscode tui [flags]` 均打开 Core TUI，输入和输出都须连接到终端。默认打开空白草稿，`--session T` 按 32 位小写十六进制 ID 打开当前工作区的 v2 根树，`--continue` 打开当前工作区最近活跃的树。`--model` 和 `--mode` 暂存下一轮选择。空白草稿首次发送时建树。输入 `/` 可浏览内置命令。[TUI 参数与命令](docs/wiki/usage.md#tui-操作)

| 按键或命令 | 行为 |
| --- | --- |
| `Ctrl+S` / `/sessions` / `/resume` | 浏览并打开当前工作区的 v2 根树 |
| `Ctrl+L` / `/model` | 选择下一轮的后端和模型，支持手输 `provider/model` |
| `Tab` / `/mode` | 暂存下一轮的 `agent` 或 `plan` 模式 |
| `Ctrl+O` | 浏览并展开根输出块 |
| `PgUp` / `PgDn` | 翻页滚动，滚到顶时加载更早的历史，滚到底时重取已淘汰的较新历史 |
| `F5` | 浏览多级任务树 |
| `F6` | 打开审批与提问卡片，按 `←` / `→` 切卡 |
| `F7` | 查看当前视图中该轮的交接详情 |

打开根树时，Core TUI 先用 `root_view` 返回的最多 8 KiB 根回复节选占位，同时订阅实时输出。协商到 `root_history` 时，首个历史页取回后原位替换节选。缺少该能力或首次读取失败时，保留节选及其截断提示，实时订阅继续。

可以逐页浏览已提交的根输出，窗口最多驻留 3 页。淘汰时同步释放该页的原始记录与渲染行，加载历史时保留滚动位置和输出块的折叠态。视图原先贴底时才随新输出滚底。流式正文和思考按 50 ms 定时增量绘制，收到 `assistant_end` 时将当前回复段定稿为 Markdown。[历史与实时输出](docs/wiki/usage.md#历史与实时输出)

运行期间输入保留为所属树的草稿。轮次进入终态后，按 Enter 发出草稿。`/new` 和切换会话只离开当前视图，活动轮继续运行。在空闲树上提交暂存的后端变更或官方实例、模型变更时，会打开交接确认面板。在预览中按 `e` 编辑摘要。Native、Codex 和 Claude 支持交接。[根轮交接与后端切换](docs/wiki/architecture.md#根轮交接与后端切换)

运行视图中，Esc 优先收起面板或补全候选。收起后按 Esc 发起取消当前轮的确认，再按 Esc 或 Enter 确认。持久模式下，`Ctrl+C`、`/quit` 和可捕获的关窗信号直接断开，活动轮继续运行。若当前视图有已知活动轮且 stderr 可写，TUI 退出备用屏并恢复终端后，向 stderr 输出包含完整 ID 的 `starscode attach T R` 和 `starscode cancel T R`。执行提示中的命令时使用同一个 `STARSCODE_HOME`。[TUI 退出与取消](docs/wiki/usage.md#退出与取消)

### CLI 与临时模式

脚本调用使用 `starscode run`，参数放在任务文本之前。用 `--driver native|codex|claude|acp|antigravity` 选择后端，未指定时新根仍默认用 `native`。`run` 与 TUI 使用相同的 v2 会话目标参数。`run --json` 和 `attach --json` 逐行输出 JSON 事件。[CLI 使用说明](docs/wiki/usage.md#cli)

CLI 在 stderr 打印启动收据中的树 ID `T` 和轮次 ID `R`。持久模式下 Ctrl+C、SIGTERM 或输出管道关闭只结束跟随。用 `starscode attach [--json] T R` 继续跟随，用 `starscode cancel T R` 请求取消。持久 CLI 会在 stderr 提示待批或待答事项，并等待其他客户端应答。[CLI 与 TUI 使用说明](docs/wiki/usage.md)

`starscode tui --ephemeral` 和 `starscode run --ephemeral` 分别在客户端进程内运行仅支持 Native 的 Core。树和对话保存在内存中，退出时一并释放，运行数据零落盘、退出零接管和取消提示。临时 TUI 为根任务与子任务启用 Native `ask_user`，临时 CLI 默认关闭。`--ephemeral`、`--session` 和 `--continue` 两两互斥。工作区工具权限继续由 `--mode` 控制。[临时会话](docs/wiki/database.md#临时会话)

## 文档

双击 `docs/wiki/index.html` 可离线阅读 Wiki，也可在仓库根目录运行 `start-wiki.cmd` 或 `python scripts/serve_wiki.py` 本地浏览。

- [安装与启动](docs/wiki/installation.md)、[配置](docs/wiki/configuration.md)
- [工具](docs/wiki/tools.md)、[规则与技能](docs/wiki/skills.md)
- [架构](docs/wiki/architecture.md)、[Provider 适配](docs/wiki/provider-protocols.md)、[会话存储](docs/wiki/database.md)
- [贡献指南](CONTRIBUTING.md)、[发布流程](docs/release.md)

Core TUI 和 [Windows 桌面桥](docs/wiki/architecture.md#windows-桌面桥)的主连接协商 IPC 1.7，必需 `tree` 和 `root_view`，可选 `latest_root`、`list_roots`、`turn_selection`、`human_interactions`、`turn_handoff`、`root_history`、`official_local_auth` 和 `model_fallback_notice`。桌面桥还分别协商 `workspace_index`、`session_manage`、`task_history`、`task_cancel`、`config_catalog`、`config_manage`、实例检查、角色和工作流模板等[可选能力](docs/wiki/architecture.md#本机-ipc-线协议)。浏览项目、选择模型和使用模板都不需要配置管理权限。

`run`、`attach`、`cancel` 和临时 CLI 协商 IPC 1.6–1.7，五项必需能力为 `tree`、`turn_selection`、`turn_rules`、`human_interactions` 和 `latest_root`。写入 `auth_mode`、`model_ids` 或选用 Antigravity CLI 还需 IPC 1.7 可选能力 `official_local_auth`。[本机 IPC 线协议](docs/wiki/architecture.md#本机-ipc-线协议) · [当前待办](docs/backlog/current.md)

持久 TUI 和 CLI 会话都使用 `<config>/platform/v2/trees/` 下的树。`starscode paths` 输出中的 `sessions` 键指向该目录。Core 将 Native 模型上下文保存在 `<config>/platform/v2/native-sessions/` 下的私有 Store 中。已提交的 v2 轮次、交接和子任务按已发布的记录规则重放，移除 Driver 后仍可读取历史。[会话存储](docs/wiki/database.md)

Core 支持本机 IPC 1.7，提供有界 JSON 帧、版本协商、幂等命令以及可恢复的树订阅。协商 `turn_deadline` 后可用可选的 `start_turn.timeout_ms`（1–86400000 毫秒）设置服务端墙钟截止。`turn_rules` 支持分页查询已提交的规则摘要和投递状态。[本机 IPC 线协议](docs/wiki/architecture.md#本机-ipc-线协议)

桌面端打开日志时，在独立的 IPC 1.7 连接上只协商 `diagnostics_logs`，分页查询和订阅持久 Core 的脱敏记录。持久 Core 在 `<config>/platform/v2/logs/` 轮转文件。`--ephemeral` 只在终端进程内存中保留最近 1024 条。CLI 和 TUI 均无日志查看入口。[诊断日志查询与订阅](docs/wiki/architecture.md#诊断日志查询与订阅)

协商 `latest_root` 后，可按工作区绝对路径查询最近活跃的 v2 根线程。Core 按每棵匹配树末条已提交事件的时间选根，查询只读日志边界，无需打开后端会话。[最近根查询](docs/wiki/architecture.md#最近根查询)

IPC 1.7 客户端可独立协商 `list_roots`，只读查询工作区最近活跃的最多 50 棵 v2 根树。每项包含根 ID 与末条已提交事件的时间，结果包含 `truncated` 和 `partial` 标志。[工作区根列表查询](docs/wiki/architecture.md#工作区根列表查询)

协商 IPC 1.7 和 `root_view` 后，可按工作区与树 ID 查询 v2 根线程首屏。结果包含已提交轮次、生效绑定、任务状态、人工待项及最多 8 KiB 的根回复节选。Core 在返回冷树前确认提交边界，客户端可直接从 `head_seq` 订阅。[根线程首屏查询](docs/wiki/architecture.md#根线程首屏查询)

持久和临时 Core 均提供四项可独立协商的 IPC 1.7 可选能力。桌面端和 Go 客户端可用 `workspace_index` 分页浏览工作区和带标题的会话，用 `session_manage` 改名或删除空闲会话，用 `task_history` 读取已记录的用户输入和历次任务调用，用 `task_cancel` 取消一次指定的子任务调用及其活动后代。CLI 和 TUI 均不请求这四项能力。[工作区与会话管理](docs/wiki/architecture.md#工作区与会话管理) · [任务历史与取消](docs/wiki/architecture.md#任务历史与取消)

持久 Core 将可展示的用户原文和委派指令保存在本地，重启后仍可读取。超长委派只保留前缀。首轮输入的开头可用作会话标题。默认根历史和普通树订阅不附带这些输入记录或标题。`--ephemeral` 只访问本实例的内存会话，退出即释放。[输入归档与隐私](docs/wiki/database.md#输入归档与隐私)

协商 `turn_handoff` 和 `turn_selection` 的 Core 客户端可在同一棵任务树的空闲根轮边界切换 Native、Codex 或 Claude 后端。用 `prepare_handoff` 预览草稿或准备编辑后的正文，在下一次 `start_turn.handoff` 中确认，并用 `get_turn_handoff` 查询投递状态。目标打开新的后端会话，`handoff.applied` 提交后根绑定才切换。Core 在树日志中只记录交接元数据及 SHA-256 散列。[根轮交接与后端切换](docs/wiki/architecture.md#根轮交接与后端切换)

Core 用 M2.6 统一账本记录 Codex 和 Claude Code 的原生审批与提问、ACP `session/request_permission` 审批及 Native `ask_user` 问答。Claude 通过 `can_use_tool` 和 `AskUserQuestion` 接入。每个 `approval` 或 `question` 携带从根到发起调用的完整 `lineage`。混合任务树中的孙节点发起交互时，客户端可查到三段 `lineage`。Codex 审批涵盖命令执行、文件变更及可归属到当前轮的 MCP 工具调用。`allow` 只授权当前操作。通过 IPC 1.4 或更高版本协商 `human_interactions` 的客户端可用 `get_interaction` 获取待项详情，再用 `answer_approval` 或 `answer_question` 应答，实现跨端接管。Core 对每个待项最多原子消费一次。确认请求后，发起调用让槽并暂停自身的有效耗时，重新获槽时恢复计时，随后接收应答。仍在运行的兄弟调用继续计时，服务端绝对截止继续按墙钟计算。[Core 人工交互](docs/wiki/architecture.md#core-人工交互)

`internal/core` 通过本机 IPC 执行 Native、Codex 和 Claude 任务树，以及 ACP 和 Antigravity CLI 根轮。打开或续接后端会话前，Core 确定轮次选择并校验有效工具权限。每棵树同时保有一份运行租约，由已提交的树事件推进订阅游标。Core 为 Native 调用按需装配工作区 Engine。持久 Core 将 Native 对话保存在 `platform/v2/native-sessions/`，连续空闲 60 秒后撤下端点。Core 关停共用一次 3 秒截止时间。[Core 生命周期](docs/wiki/architecture.md#core-生命周期)

内部 Windows IPC 端点按用户和规范化配置目录提供单实例命名管道。双方在交换协议帧前核对对端的 Windows 进程身份。[Windows 本机 IPC 端点](docs/wiki/architecture.md#windows-本机-ipc-端点)

内部 Linux 和 macOS IPC 端点按有效 UID 和规范化配置目录提供单实例 Unix 域套接字。双方在交换协议帧前核对对端的有效 UID。[Linux 与 macOS 本机 IPC 端点](docs/wiki/architecture.md#linux-与-macos-本机-ipc-端点)

Wiki 对应当前检出的代码；使用发布包时，应查看对应 Git 标签下的文档。

## 许可证

[Apache License 2.0](LICENSE)。
