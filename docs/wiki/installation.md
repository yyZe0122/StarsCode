# 安装与启动

使用中文桌面窗口请看 [Windows 桌面安装包](#windows-桌面安装包)。只需 CLI 和 TUI 时，从 [Releases](https://github.com/yyZe0122/StarsCode/releases) 下载下表中的 Go 压缩包，核对同版本 `checksums.txt`，解压并把程序目录加入 `PATH`。入口是 `starscode`（Windows 为 `starscode.exe`）。

| 平台 | 架构 | 包名（VERSION 不含 v） |
| --- | --- | --- |
| Linux / macOS | amd64、arm64 | `starscode_VERSION_linux_ARCH.tar.gz` / `starscode_VERSION_darwin_ARCH.tar.gz` |
| Windows | amd64、arm64 | `starscode_VERSION_windows_ARCH.zip` |

包内附带 README、许可证、配置示例、schema 和安装脚本。发布包应配合对应标签的文档使用；本 Wiki 跟随当前分支代码。[发布配置](../../.goreleaser.yaml)

## 包管理器

Windows 安装 [Scoop](https://scoop.sh) 后添加本项目的 bucket：

```powershell
scoop bucket add starscode https://github.com/yyZe0122/scoop-bucket
scoop install starscode/starscode
starscode version
```

后续更新执行 `scoop update`，再执行 `scoop update starscode`；卸载程序执行 `scoop uninstall starscode`。

macOS 安装 [Homebrew](https://brew.sh) 后执行：

```sh
brew install --cask yyZe0122/tap/starscode
starscode version
```

后续更新执行 `brew update`，再执行 `brew upgrade --cask yyZe0122/tap/starscode`；卸载程序执行 `brew uninstall --cask yyZe0122/tap/starscode`。Linux 可使用下方用户安装器或直接下载发布包。

两个包管理器均安装发布的 `starscode`，无需本地 Go。运行配置目录由 `STARSCODE_HOME` 指定，默认为 `~/.starscode`。持久 Core 将会话树写入配置目录下的 `platform/v2/trees/`。[Scoop 清单](https://github.com/yyZe0122/scoop-bucket/blob/main/starscode.json) · [Homebrew 清单](https://github.com/yyZe0122/homebrew-tap/blob/main/Casks/starscode.rb) · [会话存储](database.md)

## 从源码构建

单独构建 CLI、TUI 和 Core 需要 Go 1.26+，构建使用 `CGO_ENABLED=0`。桌面程序及其配套 Core 请按[桌面构建步骤](#windows-桌面开发版)一同生成。下表命令在仓库根目录执行。

| 操作 | Linux / macOS（需要 make） | Windows PowerShell |
| --- | --- | --- |
| 构建 | `make build` | `./scripts/dev.ps1 -Action build` |
| 运行 | `./bin/starscode` | `./bin/starscode.exe` |
| 构建并安装 | `make install` | `./scripts/dev.ps1 -Action install` |
| 卸载程序 | `make uninstall` | `./scripts/dev.ps1 -Action uninstall` |

源码安装只提示 PATH。Unix 默认安装到 `~/.local/bin`，支持 `PREFIX` / `BINDIR`。Windows 支持 `-InstallDir` / `STARSCODE_INSTALL_DIR`，默认目录见[独立 Go 程序安装器](#下载发布包的安装器)。卸载保留配置目录及其中的会话数据。

源码：[Makefile](../../Makefile)、[dev.ps1](../../scripts/dev.ps1)。

## Windows 桌面安装包

当前可[从源码生成](#windows-桌面开发版) **Windows x64（amd64）未签名候选包**，文件名为 `starscode-desktop_<Version>_windows_amd64_unsigned.exe`。只运行来源可信的完整安装包。在 PowerShell 中将下例文件名替换为实际文件名。使用本地候选包时，核对打包脚本输出的 SHA-256。若某个 Release 提供桌面包，核对该版本 `checksums.txt` 中的同名项。摘要不符就停止。哈希可以检查文件是否一致，不能证明发布者身份。

```powershell
Get-FileHash -LiteralPath '.\安装包文件名.exe' -Algorithm SHA256
```

1. 先处理待审批和待回答事项，让活动轮结束。退出桌面端、TUI 和 CLI，等待本机 Core 正常退出。关窗不会取消活动轮。持久 Core 连续空闲 60 秒后开始关停。[Core 生命周期](architecture.md#core-生命周期)
2. 用当前用户运行 NSIS 安装包，确认版本和固定目录 `%LOCALAPPDATA%\Programs\StarsCode Desktop`。产品安装无需提权，不能改选目录。
3. 已有 Microsoft Edge WebView2 Runtime 时直接复用。缺少时，确认后安装器才会从微软在线下载引导程序，验证微软签名，执行安装并重新检测。取消会中止安装。安装包不含离线运行时。断网、下载、验签、安装或复检失败时，请恢复网络或先通过微软官方渠道安装 Evergreen WebView2 Runtime，再重跑完整安装包。
4. 安装器将 `starscode-desktop.exe` 和配套的 `starscode.exe` 放在一起，在当前用户的开始菜单创建 **StarsCode Desktop** 快捷方式。它不改 `PATH`，不写入配置，也不自动启动应用或 Core。独立 CLI 可在原目录共存，仍按原渠道更新。

### 配置与启动

桌面端使用已有的 `STARSCODE_HOME` 目录，默认是 `%USERPROFILE%\.starscode`。按需启动 Core 要求其中有可读的普通文件 `agent.local.json` 或 `agent.json`，前者优先。首次使用可在 PowerShell 运行随包程序创建缺失的模板，按[首次启动](#首次启动)补齐配置与密钥后再执行同一命令。

```powershell
& "$env:LOCALAPPDATA\Programs\StarsCode Desktop\starscode.exe" config validate
```

从开始菜单打开 **StarsCode Desktop**。如果只在当前 PowerShell 设置了 `$env:STARSCODE_HOME`，请在该终端执行 `& "$env:LOCALAPPDATA\Programs\StarsCode Desktop\starscode-desktop.exe"`，确保三端使用同一目录。下文示例中的 `.\starscode.exe` 从安装目录或配对构建的输出目录执行。[连接与操作](#桌面连接与操作)

### 手工升级与卸载

- **升级**前按上面的步骤退出三端，等待活动轮和 Core 正常结束，备份整个配置目录，再手工运行新版完整安装包。不要单换其中一个程序，也不要把独立 CLI 复制到桌面目录。
- **安装或替换失败**时，安装器不会强杀进程。先别启动残留程序。检查文件占用、目录权限和可用空间。遇到目录、快捷方式或注册信息冲突时，先核对并保留已有文件。排除问题后重新运行完整安装包。
- **卸载**前同样退出三端并等待 Core 正常结束。通过 Windows 的“已安装的应用”卸载 **StarsCode Desktop**，也可运行安装目录中的 `Uninstall.exe`。卸载仅移除本产品文件、开始菜单快捷方式和卸载注册项。配置、凭据、会话、其他文件、独立 CLI 和 WebView2 均保留。

[NSIS 安装与卸载](../../packaging/windows/desktop.nsi) · [WebView2 引导](../../packaging/windows/webview2.ps1)

### Windows 桌面开发版

在 Windows x64 准备 Git、Go 1.26+、Rust 稳定版（`x86_64-pc-windows-msvc`）、Visual Studio C++ 构建工具、Windows SDK、Node.js（`^20.19.0 || >=22.12.0`）和 npm。制作安装包还需要将 NSIS 3.13 的 `makensis.exe` 和 7-Zip 的 `7z.exe` 加入构建环境的 `PATH`。

在干净的 Git 仓库根目录打开 PowerShell。构建前后须保持同一提交，`git status` 不应列出改动或新文件，Git 也不能跟踪匹配忽略规则的文件。先按 [npm 锁文件](../../desktop/ui/package-lock.json) 安装前端依赖，再从下表选择一条命令。两个脚本都核对本地依赖版本，并按 [Cargo.lock](../../desktop/src-tauri/Cargo.lock) 使用 `cargo build --locked`。

```powershell
npm --prefix desktop/ui ci
```

| 目标 | PowerShell 命令 | 输出 |
| --- | --- | --- |
| 只构建配对程序 | `.\scripts\build-desktop.ps1` | `desktop/src-tauri/target/release/` 下的 `starscode.exe` 和 `starscode-desktop.exe` |
| 构建配对程序并打包 | `.\scripts\package-desktop.ps1` | 在上述程序之外生成 `desktop/src-tauri/target/installer/starscode-desktop_<Version>_windows_amd64_unsigned.exe`，静态解包核对后输出安装包 SHA-256 |

两条命令省略 `-Tag` 时，版本为 [Cargo.toml](../../desktop/src-tauri/Cargo.toml) 中的基础版本加 `-candidate.g` 和提交哈希的前 12 位。也可传入指向当前 `HEAD` 的已有标签，例如 `-Tag v1.2.3-rc.1` 对应 `1.2.3-rc.1`，只去掉开头的 `v`。

直接运行开发版需要 WebView2 Runtime。在配对输出目录运行 `.\starscode.exe config validate`，按[首次启动](#首次启动)完成配置后运行 `.\starscode-desktop.exe`。单独编译桌面程序再手动放入 Go 程序无法补上构建时的配对信息。浏览器直接打开 HTML 无法连接 Core。

[配对构建](../../scripts/build-desktop.ps1) · [桌面打包](../../scripts/package-desktop.ps1)

### 桌面连接与操作

- **已有 Core** 时，窗口核验本机管道与进程身份，协商 IPC 1.7 及能力，不比较运行中 Core 的产品版本或文件哈希。握手成功后点顶部“本机 Core”查看 IPC 版本、实例 ID 和已协商能力。握手不检查模型凭据，也不调用模型。
- **冷启动**仅在首次连接阶段找不到管道时尝试。桌面端核对同目录 `starscode.exe` 的 SHA-256 与构建时嵌入的值。程序缺失、缺少配对信息或哈希不符时拒绝启动，不从 `PATH` 或工作区找替代品，也不下载 Core。请重装完整包或重新配对构建。
- **跟随中断**时，窗口暂停更新。断线期间可以编辑草稿，不能发送、取消或应答待项。桌面桥会尝试重连，同一 Core 实例可从上次确认的位置继续跟随，实例 ID 变化时窗口会重新读取所选线程。若恢复失败，提示中的树 ID 和轮次 ID 是上次核实的值，请先在其他端核实当前状态。
- **显示“未连接”**时，查看错误信息，点“重新连接”重试。首次握手成功前仍可按需启动 Core。成功后，同一页面只重连已有端点。若提示 `not_running`，先用同一配置运行 `.\starscode.exe tui`，再点“重新连接”。

#### 查看线程与任务树

1. 在“工作区”输入已有项目目录的绝对路径，点“打开”。顶部显示当前工作区。
2. 从“最近线程”点选一项，或在“按树 ID 打开”中输入 32 位小写十六进制树 ID，点“打开”。Core 会核对工作区归属，目录不匹配时返回 `not_found`。

“最近线程”按最近活动时间排列，最多显示 50 个线程的树 ID 和更新时间。列表截断或部分记录无法读取时，窗口会分别提示。点“刷新”可重查列表。未协商到 `list_roots` 或目标不在列表中时，仍可手输树 ID。

“当前轮次”显示活动轮，空闲时显示最近已提交的一轮。可查看完整树 ID、轮次 ID、状态和模型，展开后端信息可核对模式、角色和权限。显示“实时跟随任务状态”后，任务树按父子层级更新排队、运行、等待和结束状态。折叠分支后，“待处理”仍会列出待审批或待回答的编号和所属任务 ID。

切换工作区或线程、点“新建草稿”都会停止跟随原树。关闭窗口会释放连接和订阅。这些操作和断线都不会请求取消 Core 中的活动轮。

#### 处理审批与提问

“待处理”只列当前活动轮中根任务和子任务的请求。按轮次 ID 阅读旧轮输出时，旧轮只读，“待处理”仍跟随当前轮。断线、正在核实当前轮次或本次连接缺少 `human_interactions` 时，只能查看待项列表。

在“当前轮次”核对树 ID 和轮次 ID，再点“待审批”或“待回答”逐项展开。核对编号、任务 ID 和从根到发起任务的完整路径。路径中每个任务后的 `#` 数字是本次调用的准入序号。若窗口提示身份或路径不符，点“重新核实”获取最新详情。

- **审批**时，先核对操作摘要和“影响”列出的权限，例如写入文件、执行命令、调用 MCP 或启动子任务。点“允许本次”只授权当前操作，点“拒绝”则拒绝该请求。窗口不会默认批准。
- **回答问题**时，按题面单选、多选或手输答案。手输框有内容时只提交手输文本，清空后才使用选项。多选按题面顺序用英文分号和一个空格连接。例如选项依次为 A、B、C，先选 C 再选 A 会提交 `A; C`。最终答案须为有效的 UTF-8 文本，非空且最多 8192 字节。核对字节数后点“提交回答”。

提交后等待 Core 更新。每项最多接受一次应答，其他客户端先应答或请求失效时，窗口会移除卡片。若提示应答结果未知（`run_unresolved`），请保留原请求 ID，按提示中的树、轮次、任务和待项编号核实状态，切勿重复提交。卡片仍在时可点“重新核实”只读查询。“已核实，关闭提示”只关闭提示。

也可在同一工作区使用相同的 `STARSCODE_HOME`，运行 `starscode tui --session T` 打开该树，按 `F6` 应答。`starscode attach T R` 只跟随该轮。将 `T`、`R` 分别替换为窗口中的完整树 ID、轮次 ID。[TUI 操作](usage.md#tui-操作) · [持久轮次](usage.md#持久轮次)

#### 阅读根输出与历史

“根输出”按轮次显示根任务的实时回复、思考和工具记录。点“思考”可展开或折叠内容。工具调用、进度和结果分条显示，有正文时可展开查看。`ask_user` 工具记录不显示问答正文。这里不包含归档的用户输入、子任务的完整历史或媒体。

打开线程时，窗口先显示已有回复的开头，最多 8 KiB，超出时标注“已截断”。若本次连接支持 `root_history`，订阅建立后会自动读取历史，首个成功加载的历史页替换节选。缺少该能力时，翻页和按轮次查询按钮不可用。首次读取失败可点“重试”。这两种情况下，窗口都会保留节选、截断提示和实时流。

| 操作 | 效果 |
| --- | --- |
| “更早” / “更晚” | 双向翻阅同一线程的历史。焦点在输出区时，滚到顶部按 `Page Up` 或滚到底部按 `Page Down` 也能翻页。即使某页没有根输出，只要按钮可用就能继续翻页。 |
| “按轮次 ID 阅读” → “只读查看” | 输入该树中某轮的 32 位小写十六进制 ID，只看该轮截至打开线程时已提交的根输出。任务树、模型、待项及发送、取消和交接操作仍对应当前轮次。 |
| “返回当前流” | 退出单轮只读视图，回到实时输出。翻阅旧页时，如果最新页已移出窗口，也可以点此直接返回。 |
| “回到底部” | 当前流中向上滚动后，点此重新跟随新输出。只有原先停在底部时，窗口才会随新输出自动滚动。 |

窗口最多保留 3 页历史，翻页时尽量保持阅读位置和折叠状态。阅读旧页或指定轮次时，窗口仍接收实时输出，只保留最近一段。若提示较早的实时输出已截断，或要按 ID 查看打开线程后才开始的轮次，请重新打开该线程以更新历史范围。[根线程历史查询](architecture.md#根线程历史查询)

#### 新建线程与发送下一轮

打开工作区或点“新建草稿”后，输入任务，点“新建并发送”才会创建线程。要继续已有线程，打开该线程，等当前轮结束后点“发送下一轮”。输入框中按 `Enter` 换行，按 `Ctrl+Enter` 执行当前发送按钮的操作。按钮显示“准备交接”时，快捷键只打开预览。

窗口只在内存中保留草稿和下一轮选择。每个工作区的新线程草稿和已有线程的草稿互相独立，切换回来可继续编辑，关窗后丢弃。当前轮运行时可以起草，结束后须手动发送。收到启动回执后，展开“本窗口已发送”可核对任务文本、树 ID 和轮次 ID。

展开“下一轮选择”可指定后端、模型、请求模式、提供方校验和根角色。留空时，新线程默认使用 `native`、配置的主模型、`agent` 和 `general`，续轮沿用当前生效的绑定。显式选择需要 `turn_selection`。若重连后缺少该能力，点“清除选择”可移除暂存的设置，保留任务文本。

- 模型须手输完整的 `provider/model`。填写模型不会切换后端。“提供方校验”可留空，填写时须与模型前缀一致。
- 新线程可选 `general`、`explore` 或已配置的自定义根角色。续轮不能换根角色。`explore` 始终只读，严格只读的 `plan` 仅适用于 Native。最终选择须通过 [Core 准入](architecture.md#driver-生命周期与轮次准入)。

#### 取消与结果核实

点“取消当前整轮”，核对树 ID 和轮次 ID。点“继续运行”可放弃取消，点“确认取消整轮”则请求取消该轮及其活动子任务。看到“已请求取消”后，请等待 Core 返回最终状态。

若提示 `run_unresolved`，请保留原请求 ID，先核实结果，切勿重复发送或取消。

- **发送结果未知**时，刷新“最近线程”或在其他端核对是否已启动。续轮可按提示点“重新核实线程”。确认结果后点“已核实，恢复发送”，该按钮只解除发送限制，不会重发。
- **取消结果未知**时，窗口阻止再次取消同一轮。用树 ID 和轮次 ID 在其他端核对该轮状态。

#### 预览与确认交接

当前轮结束后，在 Native、Codex 和 Claude 之间切换后端，或更换 Codex、Claude 的官方实例或模型，需要 `turn_selection` 和 `turn_handoff`。未绑定模板的 Native 线程可按普通续轮换模型。ACP 不支持交接。

1. 在“下一轮选择”指定目标后端和完整的 `provider/model`，输入下一轮任务，点“准备交接”。
2. 核对工作区、树和上一轮 ID、源绑定、目标、交接正文、字节数、SHA-256 和下一轮任务。正文不能全为空白，按 UTF-8 计最多 8192 字节。编辑后须点“重新准备”，再核对 Core 返回的完整正文。
3. 点“确认交接并发送”。Core 在同一线程中为目标后端新建会话，发送确认的正文和任务。若线程状态、输入或目标已变，请重新准备并确认。

点“交接详情”查看当前轮，或输入同一树的轮次 ID 点“只读查询”。查询只需 `turn_handoff`，不改变当前轮次或下一轮选择。普通轮没有交接记录。`pending`（等待回执）和 `unconfirmed`（未确认）保留源绑定。只有 `applied` 才切换到目标，此后即使该轮失败或取消也不会回退。[根轮交接](architecture.md#根轮交接与后端切换)

[前端构建](../../desktop/ui/package.json) · [Tauri 配置](../../desktop/src-tauri/tauri.conf.json) · [Windows 桌面桥](architecture.md#windows-桌面桥)

## 下载发布包的安装器

以下脚本只安装独立的 Go 程序，无需克隆仓库。桌面端请使用[完整安装包](#windows-桌面安装包)。

Linux / macOS：

```sh
curl -fsSL https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install-user.sh | sh
```

Windows PowerShell：

```powershell
irm https://raw.githubusercontent.com/yyZe0122/StarsCode/main/packaging/scripts/install.ps1 | iex
```

若已克隆仓库，也可在仓库根目录运行 `sh packaging/scripts/install-user.sh` 或 `./packaging/scripts/install.ps1`。安装器下载并校验 SHA-256，创建缺失的配置和 env，保留已有文件。再次运行会安装当前选定版本，可用于更新。

| 设置 | Unix | Windows |
| --- | --- | --- |
| 安装目录 | `STARSCODE_INSTALL_DIR`；默认 `~/.local/bin` | `-InstallDir` / `STARSCODE_INSTALL_DIR`；默认 `%LOCALAPPDATA%\Programs\StarsCode\bin`，无 LOCALAPPDATA 时为 `%USERPROFILE%\StarsCode\bin` |
| 版本 | `STARSCODE_VERSION` | `-Version` / `STARSCODE_VERSION` |
| 下载仓库 | `STARSCODE_REPOSITORY` | `-Repository` / `STARSCODE_REPOSITORY` |
| 配置目录 | `STARSCODE_CONFIG_DIR` → `STARSCODE_HOME` → `~/.starscode` | `-ConfigDir` / `STARSCODE_CONFIG_DIR` → `STARSCODE_HOME` → `%USERPROFILE%\.starscode` |

下载仓库默认 `yyZe0122/StarsCode`。版本默认 `latest`，找不到正式版标签时查询发布列表。Unix 安装器更新 shell rc 中的 PATH。Windows 安装器更新用户 PATH，设置 `STARSCODE_NO_PATH_UPDATE=1` 可跳过该步骤。修改后重新打开终端。

需要固定版本时，在运行安装器前将下例的 `vX.Y.Z` 换成已发布的 StarsCode 标签。Unix 用 `export STARSCODE_VERSION=vX.Y.Z`，PowerShell 用 `$env:STARSCODE_VERSION = 'vX.Y.Z'`。恢复默认时，分别执行 `unset STARSCODE_VERSION` 或 `Remove-Item Env:STARSCODE_VERSION`。

`STARSCODE_CONFIG_DIR` / `-ConfigDir` 只用于安装器。使用自定义配置目录时，将运行环境的 `STARSCODE_HOME` 也设为同一路径。

源码：[Unix 安装器](../../packaging/scripts/install-user.sh)、[Windows 安装器](../../packaging/scripts/install.ps1)、[Unix 卸载器](../../packaging/scripts/uninstall.sh)（只删除程序，支持 `STARSCODE_INSTALL_DIR`）。

## 从旧版迁移

StarsCode 默认使用 `~/.starscode`，可用 `STARSCODE_HOME` 指定配置目录。项目规则和技能从 `<workspace>/.starscode/` 加载。旧版 `YunmengZe-Agent`（`ymz`）的 `~/.yunmengze` 仅在显式指定时使用。

升级前，先退出所有使用旧配置目录或目标目录的客户端，等待活动轮结束和持久 Core 空闲退出，再备份整个旧配置目录，包括已有的 `platform/v2/` 数据和历史数据。Core TUI 与轮次 CLI 查询和续接当前工作区的 v2 根树。[会话备份](database.md#备份)

- **沿用旧目录**。安装和运行前将 `STARSCODE_HOME` 指向旧配置目录。Linux / macOS 用 `export STARSCODE_HOME="$HOME/.yunmengze"`，Windows PowerShell 用 `$env:STARSCODE_HOME = Join-Path $env:USERPROFILE '.yunmengze'`。
- **迁移到默认目录**。将整个旧配置目录迁到 `~/.starscode`。如果安装器或新版已创建该目录，先备份并移开现有目标目录。

`{file:...}` 的相对路径以生效的配置目录为基准。迁移后检查这些引用能否找到文件，并将指向已搬迁文件的绝对路径更新为新路径。把项目中的旧 `.yunmengze/` 迁到 `<workspace>/.starscode/`，继续加载项目规则和技能。

续接按树记录的工作区身份匹配。工作区搬迁或在原址重建后，Core 将新目录识别为不同的工作区。[工作区匹配](database.md#最近树查询)

旧 `core.db` 可用对应旧版程序读取。若生效的 `agent.local.json` 或 `agent.json` 仍含旧版 `chat.vision`、`models.vision` 或 `provider.<id>.models.<key>.supportsImages`，升级前先删除这些字段。更新后运行 `starscode config validate` 检查配置，并按报错处理其他已移除的字段或角色。见[配置示例](../../configs/agent.json.example)。

## 首次启动

1. 用 `starscode config validate` 在 `STARSCODE_HOME`（默认 `~/.starscode`）创建缺失的 `agent.json`、`env` 和运行规则模板。
2. 在生成的 `env` 中填写默认模型 `deepseek1/deepseek-chat` 需要的 `DEEPSEEK1_API_KEY`，或按配置说明更换 provider。模板生成后，配置检查会报告缺少的密钥。[配置说明](configuration.md)
3. 再次执行 `starscode config validate`，通过本地检查后在工作目录运行 `starscode`、`starscode --mode plan` 或 `starscode tui --mode plan`，三种方式均进入 Core TUI。stdin 和 stdout 都须连接到终端。脚本使用 `starscode run "任务"`。

持久 TUI 和轮次 CLI 连接同一 `STARSCODE_HOME` 对应的 Core，首次启动 Core 时只读检查已有配置。缺少配置时会提示执行 `starscode config validate`。`--config-dir` 是内部 `core serve` 的专用参数。[配置加载](configuration.md#加载与密钥)

首次设置客户端可直接通过内部 `core serve` 入口启动持久 Core。若配置根尚不存在，该入口仅可创建宿主选定的 `STARSCODE_HOME` 或默认目录。两份 JSON 都不存在时可连接并通过 `config_init` 初始化，已有 `env` 保留，启动和查询均不补模板。若先保存 Provider 引用再录入凭据，第二步失败时，配置已保存，凭据未保存。刷新版本后可只重试凭据写入。[本机配置管理](configuration.md#本机配置管理)

可读但损坏的 `agent.local.json` 仍遮盖 `agent.json`，可通过 `config_get` 读取诊断。遇到无权读取、目录冒充文件或悬空链接时，启动直接报错。尚无可加载配置时，依赖配置的轮次请求返回 `config_error`。

已有 `agent.local.json` 或 `agent.json` 时，可用 `starscode tui --ephemeral` 或 `starscode run --ephemeral "任务"` 启动仅保留内存会话的 Native Core。临时模式读取现有配置，跳过运行数据和日志写入。退出时释放内存会话，且无接管提示。临时 TUI 启用 Native `ask_user`，临时 CLI 默认关闭。[命令用法](usage.md)

技能、子任务、网页和 MCP 默认开启，关闭对应开关会保留已有会话。Core 在首次需要解析轮次选择的操作（包括发起轮次或交接预览）时加载并缓存快照，同时检查主模型及已启用功能所需的凭证。修改已加载的配置或密钥后需让 Core 退出并重新启动。MCP stdio 在启用并调用时需要对应服务程序。[配置说明](configuration.md)

[CLI 入口](../../cmd/starscode/main.go) · [Core TUI 装配](../../cmd/starscode/tui.go) · [配置初始化](../../internal/providerconfig/ensure.go)
