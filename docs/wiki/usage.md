# CLI 与 TUI

[下载终端版](installation.md#下载)并[配置模型](installation.md#首次启动)后，运行 `starscode` 进入交互式终端，或用 `starscode run "任务"` 在脚本中发起一轮。两种入口共用同一可执行文件。原 `ymz` 用户请先[单独设置 StarsCode](installation.md#升级前核对)。`--session` 和 `--continue` 只用于 v2 会话。

[CLI 入口](../../cmd/starscode/main.go) · [CLI 轮次命令](../../cmd/starscode/turn_command.go) · [TUI 入口](../../cmd/starscode/tui.go) · [TUI 按键与命令](../../internal/tui/core.go)

## CLI

| 命令 | 用途 |
| --- | --- |
| `starscode` / `starscode [TUI flags]` / `starscode tui [flags]` | 打开 Core TUI |
| `starscode run [参数] "任务"` | 在本机 Core 发起一轮并跟随输出 |
| `starscode attach [--json] T R` | 跟随树 `T` 的活动轮 `R`，或直接报告该轮已提交的终态 |
| `starscode cancel T R` | 显式请求取消指定轮次，受理后可用 `attach` 查看最终状态 |
| `starscode models [refresh [--full-catalog]]` | 列出本地配置的模型。可先刷新基础限额，或一并更新服务索引和参考价格 |
| `starscode config validate` | 补齐缺失模板，校验主模型与已启用功能依赖，报告其他模型不可用原因，检查在本地完成 |
| `starscode paths` | 返回 JSON，`config` 是配置目录，`sessions` 是 `<config>/platform/v2/core.db`，`workspace` 是当前工作目录 |
| `starscode version` | 版本、提交、构建日期 |
| `starscode help` / `starscode --help` / `starscode -h` | 帮助 |

`config validate` 在本地校验配置。主模型和已启用功能依赖通过时返回成功，其他不可用模型的原因写入 stderr。此命令不验证远端凭证和模型能力，也不逐个实例化适配器。

### 模型列表与刷新

`starscode models` 离线读取主模型、用途槽和 Provider 目录中的模型引用，按 ID 去重、排序，以 JSON 写入 stdout。无需密钥或运行中的 Core。

需要联网更新 [models.dev 公共目录](configuration.md#模型元数据)时，可选择刷新范围。

- `starscode models refresh` 更新基础模型的上下文窗口和输出上限，保留已有服务索引和价格。
- `starscode models refresh --full-catalog` 同时更新基础限额、服务索引和参考价格，与桌面端每次[检查版本](installation.md#桌面应用内更新)时同步的范围相同。

两种命令都先匿名下载目录，再列出本地模型。请求不含凭据和本机模型清单，也不会向 Provider 查询账号模型。stdout 仍只输出上述列表。目录过小或缓存写入失败时，stderr 分别提示 `warning: catalog_too_small` 或 `warning: cache_write_failed`，随后继续列出模型。下载或响应校验失败时，命令向 stderr 报错并退出，不输出列表。CLI 直接刷新本地缓存，不经过 Core。新数据在下次构建配置快照时生效，不改手填值或已加载的快照。

TUI 的 `/model` 每次打开时读取本地候选，缺少默认 HTTP 密钥时仍可选择其他模型。若已协商交接能力且已有 `profiles` 权限，选择器还会从 Core 的运行目录读取[交接能力上限](#终端交接与共享资料)。选模只修改草稿，手填或点选的目标都由 Core 在发送时核验。轮次 CLI 和 TUI 均不请求[实例检查与元数据刷新](architecture.md#实例检查与元数据刷新)相关的 IPC 能力。

[Windows 桌面端](installation.md#选择下一轮模型)在对话和工作流启动时读取配置预览或运行快照，编辑角色或节点时读取已保存的目录。自动读完各页后可跨实例搜索，收藏与最近选用在模型选择器间共享。各选模入口共用[按连接授权获取的候选](configuration.md#检查实例与发现模型)。启动、定时或手动刷新可能运行本机程序并联网，不发送对话。切换对话主模型只影响草稿。新模型可通过[设置](configuration.md#桌面设置)创建并选用。[常用组合](configuration.md#常用组合)与项目默认只在桌面端使用，不改变 CLI 或 TUI 的选模。

在 Windows 桌面端，连接支持 `profiles` 的 Core 后，缺少配置时会提示[首次设置](installation.md#配置与启动)。已有配置时可在[设置 → 模型与连接](configuration.md#桌面设置)修改连接与模型，再单独[保存本地凭据](configuration.md#桌面凭据)。在输入区打开 [Agent 选项 → 默认分配](configuration.md#默认分配)调整各用途的默认模型。新会话立即使用已保存的配置。已有会话默认沿用原绑定，仅轮换密钥时下轮使用新值，进程环境变量优先。已开始的轮次不受影响。

**续聊受阻时**，请按提示处理。`session_archived` 表示会话已归档，请先在桌面端[恢复会话](installation.md#改名与删除会话)或新建对话。`session_binding_missing` 表示这段历史缺少连接身份摘要，只能查看。请在 TUI 用 `/new` 新建会话，或执行不带 `--session` 和 `--continue` 的 `starscode run`。`session_connection_changed` 表示原连接已删除，或地址、实际模型、认证范围已变化。可恢复原连接，在 TUI 或桌面端[确认换模交接](#终端交接与共享资料)，或新建会话。客户端不会自动重发。

### 跨端续聊与接管

CLI 和 TUI 发起的轮次（包括临时调用）省略 `prompt_language`，[自带提示词](skills.md#自带提示词的语言)使用英文。接管桌面端已在运行的任务不会切换该轮语言。用中文输入仍会原样发送，模型回复语言不受强制限制。

Windows 桌面端、持久 TUI 和 CLI 按当前系统用户及规范化的 `STARSCODE_HOME`（默认 `~/.starscode`）连接同一本机 Core。请使用同一版本。桌面安装器不改 `PATH`，在终端执行 `starscode version` 和 `starscode paths` 可核对独立程序的版本、配置和项目。不同配置根或另一台机器不能接管。

如果只安装了 Windows 桌面版，也可以在项目目录的 PowerShell 中直接调用随附的程序。下面两条命令分别显示版本和路径。使用其他命令时，把 `starscode` 换成 `& $starscodeExe`。

```powershell
$starscodeExe = "$env:LOCALAPPDATA\Programs\StarsCode Desktop\starscode.exe"
& $starscodeExe version
& $starscodeExe paths
```

| 目的 | 操作 |
| --- | --- |
| 找到原对话 | 桌面端从“概览 → 本轮任务 → 子任务 → 模型与 ID”核对树 ID `T` 和轮次 ID `R`，也可从 CLI 启动回执获取。在原项目运行 `starscode --session T`，或在桌面端打开原项目并选择会话。 |
| 跟随活动轮 | `starscode attach T R` 接收后续输出。切换窗口、关闭桌面或退出持久终端只结束跟随。明确取消整轮用 `starscode cancel T R`。 |
| 处理审批与提问 | 有权限的[桌面卡片](installation.md#处理审批与提问)会自动展开，可收起后再打开。TUI 按 `F6` 打开审批与提问，CLI 按原顺序提示组内各题，需在桌面或 TUI 作答。每项最多接受一次应答，断线或结果未知先核实。 |
| 开始下一轮 | 在原项目等待普通会话空闲，用 `starscode run --session T "继续分析"` 或在桌面端、TUI 发送下一条。省略模型和模式沿用原绑定。`--continue` 选择最近活跃的未归档会话，多个项目任务并存时请指定树 ID。 |

**接管与续聊**。查看活动轮与发起下一轮是不同操作。续聊仍核对原连接、权限上限、冻结角色、官方程序注册和媒体要求。已注册绘图工具的官方 UUID 在未协商 `media` 组的连接上不能续接。若终端无法满足条件，请回到有相应权限的桌面端。更换客户端不会替换模型。需要更换后端或官方模型时，请在 TUI 或桌面端[交接文字](installation.md#预览与确认交接)。`run` 不提供交接确认。`--ephemeral` 仅在原进程内运行。

### 持久轮次

`run`、`attach`、`cancel` 和临时 CLI 使用 IPC 2.0，必需 `core` 组，可选 `profiles` 组。持久 CLI 使用 `STARSCODE_HOME` 定位并按需启动本机 Core。首次启动 Core 或使用临时 CLI 需要已有配置。缺少配置时，用同一个 `STARSCODE_HOME` 执行 `starscode config validate`，再填写所需配置。[配置加载](configuration.md#加载与密钥) · [本机 IPC 线协议](architecture.md#本机-ipc-线协议)

`run` 可以让支持的普通主 Agent [只读查回](tools.md#查回共享资料)。查回、交接和输入历史在 `core` 组内。`run` 没有资料管理或确认交接参数。已登记查回的线程续聊仍受原绑定限制，原来未登记的线程不会因换客户端而补注册。

`run` 的参数必须放在任务文本前。`--session`、`--continue` 和 `--ephemeral` 只能选一个。

| 参数 | 行为 |
| --- | --- |
| `--driver native\|codex\|claude\|acp\|antigravity` | `run` 选择后端。新根默认按所选模型所属实例确定后端，续轮默认沿用绑定 |
| `--mode agent` / `--mode plan` | 普通手动轮次默认 `agent`，要继续只读请再次指定 `--mode plan`。模板模式仍受冻结版本约束 |
| `--model provider/model` | 新根默认使用配置的 `model`，续轮默认沿用绑定 |
| `--role 名称` | 指定普通根轮职责，默认 `general`。`explore` 恒只读，`web` 仅供子任务 |
| `--session T` | 续接当前工作区内指定的未归档 v2 根树，`T` 须为 32 位小写十六进制 ID |
| `--continue` | 续接当前工作区最近活跃的未归档 v2 根树，确定无匹配时新建 |
| `--ephemeral` | 在 CLI 进程内运行一个临时 Native Core |
| `--json` | `run` 或 `attach` 输出 JSON Lines |

**按职责开始对话**。`run` 和 `tui` 均可用 `--role`。先在[任务角色](configuration.md#任务角色)中登记自定义名称。以下示例分别假定已登记对应名称。

```sh
starscode run --role 主代理 "梳理项目入口"
starscode tui --role 主代理
starscode run --role "設計 / 🪐" "列出模块边界"
starscode tui --role=-設計
```

只传一次，含空格时用引号，名称以 `-` 开头时用等号连接。名称按原文匹配，选择职责不会选用同名模板。普通续聊省略 `--role` 时沿用当前职责。`run --role` 可指定本轮职责，仍须满足权限和后端限制。TUI 续聊时沿用当前职责。

`--model` 仅影响本次选择。全局默认的 HTTP 模型缺少密钥时，可用 `--driver` 和 `--model` 明确选择其他可用模型。所选模型和全局配置仍须满足[启动条件](configuration.md#加载与密钥)。摘要和绘图目标在调用相应功能时核验。

**首次安装或升级后，请在使用官方 Agent 前核对[连接权限](configuration.md#官方连接权限)。** Codex、Claude Code、Kimi Code 和 Antigravity CLI 省略 `permission_mode` 时实例允许完全授权。普通手动轮次默认请求 Full Access。上一轮的 Plan 或 Work 不会自动沿用。实际权限仍受首轮配置、角色、当前工具规则及后端策略限制。官方程序可能执行本机命令、写入工作区外的文件。需要按需审批时在对应官方实例中设置 `"permission_mode": "approval"`，从下一轮生效。遇到 `official_permission_unavailable`，请核对所选权限与官方策略。遇到 `runtime_directory_error`，请检查 Windows 本机 Codex 运行目录的访问权限。

```sh
starscode run --continue "继续分析配置加载过程"
starscode run --ephemeral --mode plan --json "总结当前工作区的修改"
starscode attach T R
starscode cancel T R
```

使用已保存的[通用 ACP 程序](configuration.md#通用-acp-程序)时，例如实例名为 `python-acp`，可用 `starscode run --driver acp --model "python-acp/@default" "说明项目目录结构"`。程序按当前系统用户权限运行，登录和权限由程序管理。`run` 可以启动无模板的持久化 `agent` 文字会话。非空规则随输入传递，`max_iterations` 只约束 Native。需要审批或表单时，可用同一配置的 TUI 按 `F6` 应答。普通续聊时若提示 `resume_unsupported`，程序未提供可用的原生恢复方式，请先核实原轮再决定是否新建对话。

从命令行使用 Antigravity，先按[Antigravity CLI 实例](configuration.md#antigravity-cli-实例)配置本机登录。使用按需审批时还要在 `/config` 中选择 Default。例如，实例 ID 为 `gemini-local` 时可运行 `starscode run --driver antigravity --model gemini-local/gemini-4-neon-medium "说明项目目录结构"`。模型名只是[官方示例](https://antigravity.google/docs/cli/headless/)，须由账号实际支持。未传 `--driver` 时，Core 根据新根所选模型确定后端。

Antigravity CLI 仅支持持久化 `agent` 普通文本根轮，非空规则随本轮输入传递。没有现场审批通道，仍需人工确认的操作会被拒绝。续轮请用 `--session T` 指定宿主树。Core 会使用原绑定中的官方会话 ID 续聊。从其他 Agent 切回时，StarsCode 会在发送前通过同一程序的只读回放核实末轮。能核实时沿用原线程。旧记录缺少进度证明、回放不完整或内容有变化时，须先[确认新开后端线程](#终端交接与共享资料)。若首轮结果无法确认，请先核实，不能按最近的官方会话猜测续接。[运行限制](installation.md#配置与启动) · [续接机制](architecture.md#antigravity-cli-驱动)

Core 受理 `run` 后，CLI 在 stderr 打印启动收据中的树 ID `T` 和轮次 ID `R`。用这对 ID 接管或取消 v2 轮次，两者都须为 32 位小写十六进制。Ctrl+C、SIGTERM、连接 EOF 或输出写入失败只结束持久 CLI 的跟随。若 stderr 可写，CLI 会提示带实际 ID 的接管和取消命令。`cancel` 的成功回执表示已受理该请求，最终状态由 Core 提交。

`--continue` 遇到 `partial:true` 时在 stderr 提示存在无法排除的坏树，并续接返回的健康根。`storage_error`、`unsupported_command`、`run_busy` 和 `run_unresolved` 等错误直接报告。普通轮次 CLI 写请求丢失回执时仅在同一 Core 实例以原参数重取，换代时报告结果未知。交接请求只[读取原回执](architecture.md#跨重启核实写回执)，不会重发正文。

Native 任务文本可使用技能或模板，例如 `starscode run "/review 当前修改"`。TUI 内置管理命令在交互界面使用。文本模式的 stdout 只输出主任务回复。工具调用、运行信息、待审批的摘要和待回答的问题写入 stderr。例如 `Tool call #23 · [task] Delegate subtask` 表示第 23 号事件开始了一次分派子任务的工具调用。持久 CLI 等待其他 Core 客户端应答。[运行规则与技能](skills.md)

收到批量分派的工具调用记录时，CLI 文本显示 `[task_batch] Delegate subtasks in a batch`，TUI 显示“批量分派子任务 (task_batch)”。Claude Code 的 `mcp__starscode__task_batch` 也用这个短名显示。[JSON 事件](#json-事件)保留原始工具名。一次工具调用可分派多个子任务，实际执行情况按各自的任务 ID 和执行号核对。TUI 中的“未附分派明细”表示工具已返回、记录中没有各项结果，不能据此判断子任务成败。

Codex 主任务有时在消息结束时才说明这段文字是进度还是回答。等待确认时，CLI 将带 `[preview]` 的片段写到 stderr，TUI 在输入框上方、桌面在最新回复的状态行显示临时预览。确认后，正文只输出一次。多条回答之间空一行，同一条回答的流式片段直接相连。失败、取消或中断时，仍在预览的文字不会并入回复。

Codex 标记为 `commentary` 的进度归入“思考”。轮次结束后，在桌面或 TUI 展开“执行过程”可查看。桌面的“复制 Markdown”只复制回复正文，跳过进度和临时预览。[事件流与历史记录](database.md#共享资料与查回记录)

例如，`Subtask bbbbbbbb… · Execution #18` 对应桌面和 TUI 的“子任务 bbbbbbbb… · 执行 #18”。短称只取任务 ID 前 8 位，前缀相同的任务请对照完整 `task_id` 和树 ID。`Pending approval #29` 是审批编号。完整树 ID 和轮次 ID 用于 `attach`、`cancel`，脚本请读取[JSON 事件](#json-事件)。

### 临时轮次

`run --ephemeral` 使用当前进程内的 Native Core，将树事件和会话保存在内存中，并默认关闭 Native `ask_user`。它跳过配置模板、监听端点、锁文件、认证目录和运行日志文件的创建。官方 Driver 和独立 worktree 要求持久 Core。临时轮的工作区工具权限仍由 `--mode` 控制。CLI 退出、收到关闭信号或输出写入失败时关闭临时 Core，不输出接管或取消命令。[临时会话](database.md#临时会话)

## TUI 操作

`starscode`、`starscode [TUI flags]` 和 `starscode tui [flags]` 使用相同的 Core TUI 入口。stdin 和 stdout 都须连接终端。任一重定向时会在探测 Core 端点或创建日志前报错，并提示脚本使用 `starscode run`。帮助可以重定向，TUI 参数后多传位置参数会报用法错误。

持久模式连接同一 `STARSCODE_HOME`（默认 `~/.starscode`）的本机 Core，需要时启动后台进程。`--config-dir` 是内部 `core serve` 的专用参数。Core TUI 与轮次 CLI 均用 IPC 2.0，请求必需的 `core` 组和可选的 `profiles` 组。版本不匹配时请一起升级终端、桌面端和 Core。[能力矩阵](architecture.md#本机-ipc-线协议)

| 参数 | 行为 |
| --- | --- |
| 无会话目标 | 打开空白草稿，首次发送时建树 |
| `--session T` | 打开当前工作区的指定 v2 根树。已归档的会话只能查看。`T` 须为 32 位小写十六进制 ID |
| `--continue` | 打开当前工作区最近活跃的未归档 v2 根树。无匹配时打开空白草稿。查询返回 `partial:true` 时提示部分会话损坏并打开返回的健康根。查询出错时显示 Core 错误 |
| `--model provider/model` | 暂存下一轮模型，支持 `provider/vendor/model`。用 `--model=` 清除启动参数中的模型覆盖 |
| `--mode agent` / `--mode plan` | 暂存下一轮模式 |
| `--role 名称` | 为初始草稿选择[职责](#持久轮次)，发送需 `core`，续轮不能更换 |
| `--ephemeral` | 在 TUI 进程内运行临时 Native Core |

`--session`、`--continue` 和 `--ephemeral` 两两互斥。打开视图后由用户按 Enter 发起新轮。`--driver` 是 `run` 的专用参数。TUI 接受 `--json` 并保持交互界面。逐行 JSON 事件由 `run --json` 或 `attach --json` 输出。

### 快捷键与命令

| 按键或命令 | 行为 |
| --- | --- |
| `Ctrl+S` / `/sessions` / `/resume` | 列出当前工作区最近活跃的最多 50 棵未归档根树，用 `↑` / `↓` 选择，按 Enter 打开。也可输入 `/resume T [R]` 按树 ID 或树和轮次 ID 打开。两种 ID 均须为 32 位小写十六进制 |
| `Ctrl+L` / `/model` | 打开下一轮的后端和模型选择器。可手输 `provider/model`、为选定的官方实例输入模型名，或清除暂存模型。也可输入 `/model [driver] provider/model` |
| `Tab` / `/mode` | 切换并暂存下一轮的 `agent` 或 `plan` 模式，也可输入 `/mode agent` 或 `/mode plan` |
| `Ctrl+O` | 浏览根输出块，用 `↑` / `↓` 选择可折叠块，按 Enter 展开或折叠 |
| `F5` | 浏览多级任务树，用 `↑` / `↓` 选择并核对完整任务 ID，用 `←` / `→` 折叠或展开 |
| `F6` | 打开审批或提问卡片，用 `←` / `→` 切换待处理项，题组内用 `Ctrl+P` / `Ctrl+N` 切题 |
| `F7` | 查询所看轮次的[交接详情](#终端交接与共享资料)，核对压缩结果、签收和生效绑定 |
| `F8` | 打开共享资料，在交接预览中还可为目标选择或排除片段 |
| `Enter` / `Shift+Enter` 或 `Ctrl+J` | 在输入区发送消息或插入换行 |
| `PgUp` / `PgDn` | 翻页滚动，滚到顶时加载更早的历史，滚到底时重取已淘汰的较新历史 |
| `/new` | 打开空白草稿 |
| `/rewind` | 在本机选择起始轮次，预览和确认回滚 |
| `/skills` | 查看 Native 文件技能和发现诊断。[规则、技能与模板](skills.md) |
| `/compact` | 只显示使用自动压缩的提示 |

输入 `/` 可浏览内置命令。选择候选后按 Enter 补全，再按 Enter 提交。`/skills`、文件技能及 `chat.commands` 模板补全用于 Native，按下一轮暂存的后端或当前绑定读取本地候选。

活动轮期间的文本保留为所属树的下一轮草稿，模型和模式也按树暂存。当前轮结束后按 Enter 提交。沿用原绑定或在无模板的 Native 会话内换模时直接续聊。

`F5` 汇总本轮各层子任务，包含折叠分支，排除主任务。每个任务 ID 只计一次，续接后按最新执行更新。“已完成”只计成功，失败和已取消分别列出。活动数包含已准入、排队中、运行中和等待中的任务。取消请求在执行结束前仍计入活动数。即使一次分派多项，也可能只有一项在运行。

选中“主任务”或“子任务 bbbbbbbb…”查看状态。主任务标注轮次起始。子任务有可靠记录时显示执行号，选中后可核对尝试起始号。首屏快照没有子任务执行号，实时收到对应记录后才显示。续接会更换执行号，任务 ID 保持不变。收到子任务批次的等待记录时，父任务显示“等待子任务”。原因未明时只显示“等待中”。要单独取消某次执行，请使用[桌面任务树](installation.md#取消与结果核实)。终端确认取消或执行 `starscode cancel T R` 会取消整轮。

任务树用“待审批”和“待回答”标记需要处理的任务。`F6` 显示审批或提问编号、任务路径和完整任务 ID，读取详情后可核对发起任务的轮次起始或执行号。在 `F6` 面板用 `↑` / `↓` 选择审批决定、问题选项或手输答案行，多选时按空格勾选。手输内容优先。Codex 仅限点选的题没有手输行。单题和审批分别按 `Enter` 提交。

同一份 Codex 或 Claude Code 请求中有多题时，用 `Ctrl+P` / `Ctrl+N` 返回或前进，各题单独保留答案。`Enter` 在组内前进，末题才核对并一次提交整组。若组答结果未知，按 `Ctrl+R` 核实原回执，切勿重复提交。桌面用[题卡和汇总](installation.md#处理审批与提问)回改。通用 ACP 的[简单表单](tools.md#acp-工具与审批)仍按字段提问。[人工交互](architecture.md#core-人工交互)

### 回滚轮次

在空闲的持久会话输入 `/rewind`，命令由 TUI 或桌面端本地处理。TUI 用 ↑ ↓ 从最近一轮向前选择，按 Enter 预览所选轮次及其后有效轮次的影响范围。按 `1` 还原代码、`2` 回退对话、`3` 两者一起，再按 Enter 确认。Backspace 重选轮次，Esc 放弃。桌面端还可[查看每轮 Diff 与群星验收材料](installation.md#检查轮次与人工门)。

代码回到所选轮开始前，其他工作区或未覆盖的写入保留。非 Git 目录只保护 Native Write/Edit，Shell 和外部驱动直接写盘不受保护。冲突或检查点不可用时只能选对话。回退对话保留原始审计日志，旧后端不能直接续聊，请按提示重新核对交接。执行中、有待审批或待回答项、交接投递未确认时须先处理原任务。遇到部分还原或结果未知，请核对文件和对话，勿反复提交。

要按工具限制执行权限，请设置[权限与工具规则](configuration.md#权限档位与工具规则)。桌面端提供[独立工作树](installation.md#独立工作树)和 [MCP 服务管理](configuration.md#mcp)入口。

### 终端交接与共享资料

**TUI 交接总是先预览。** 等当前轮结束，用 `Ctrl+L` 或 `/model` 选择接手方。输入新问题，按 Enter 打开确认面板。选择器显示目录上限，预览显示本次可用的能力。“有条件”表示还要满足列出的要求。每次重连都要重新协商。显示“交接能力未协商”时仍可按原流程预览，不能据此认定某一步可用。

普通续聊只需能恢复原会话。首次文字交接需要接手方能接收文字上下文并确认投递。当前各后端均不能接收结构化历史，能否查回历史还取决于本轮可用的工具。切回原线程还须能核实原线程进度，且最近的有效末轮记录通过核验，才能只补发尚未收到的资料。交接预览中的 `resume_unsupported` 表示能恢复原会话，但不能核实切回进度。

**遇到 `resume_unavailable` 时，问题尚未发送。** 通用 ACP 程序在初始化时明确无法恢复原会话，TUI 会保留原问题并向 Core 请求同一目标的只读预览。若目录已明确无法恢复，也可直接进入预览。核对预览后选择“继续切换并发送”才会新开后端线程，即使模型相同也一样。取消会保留草稿。使用 `starscode run` 时，请按提示用 `starscode --session T` 打开原对话，在 TUI 中输入原问题并核对预览。其他错误或结果未知时，请先核实原请求。

1. 先看原绑定、接手方和省略计数。按 `F8` 查看目标模式和权限允许的片段。`↑` / `↓` 切条，`←` / `→` 翻页，`PgUp` / `PgDn` 滚动。用 `r` 按轮次、`f` 按相对路径、`k` 按关键词筛选，按 Enter 应用。轮次可用方向键选择，也可输入完整 ID。`Ctrl+U` 清空筛选输入。
2. 在预览的资料面板里，`i` 选入或显式选回目标排除项，`x` 排除，`d` 撤销点选。按 Enter 根据改动重新准备。已删项保留，手写文字会被重建的正文替换。要手改请最后按 `e` 编辑预览正文，按 Enter 重新准备。删改的原片段在目标签收后持续排除。
3. 用 `→` 选“确认交接并发送”，按 Enter 提交。若原线程无法核实或曾接触已撤回的资料，先查看暂停原因、[压缩方式和可能产生的费用](configuration.md#交接时的压缩)。选“继续切换并发送”并按 Enter 后，接手方会在新的后端线程中收到精简后的资料和新问题。当前 StarsCode 对话保留。可用 `←` 选“取消”，或按 Esc 退出预览。
4. 按 `F7` 核对原轮次的原绑定、接手方和生效绑定。桌面和终端都用“序号 #”标出绑定生效的事件，用“树头 #”标出准备交接时读到的最后一个事件。“等待交接回执”和“交接投递未确认”都保留原绑定。压缩完成后仍须等接手方签收，看到“交接已生效”才切换绑定。在详情中确认未投递（例如 `handoff_not_sent`）并能匹配原问题和删项时，按提示用 `n` 重新预览，仍须再确认。投递不明时请核实原回执，勿重发或改投。若 Codex 已签收交接，但原线程历史未通过核验，请勿重发原问题。核实实际改动后，用新问题重新预览，确认新开线程才能继续交给该目标。

交接启动时断线，TUI 只查原实例和请求对应的命令回执。确认受理后，再按原对话和轮次核对交接回执。若提示 `run_unresolved`，在原对话按 `F7` 可再次只读核实。回执缺失、结果未知、信息矛盾，或 Core 实例、授权发生变化时，原交接仍会冻结。在本次 TUI 中切换会话或改选模型都不会解除冻结。

也可在会话内直接按 `F8` [管理共享资料](installation.md#管理共享资料)。可查看用户要求、引导、历史发言、工具证据和子任务结果，按轮次 ID、任务 ID、子任务执行号和片段编号核对出处。等本轮结束，选中来源后用 `p` 固定或取消固定、`c` 确认为决定、`e` 更正整条资料、`b` 整条对话排除、`s` 恢复共享、`w` 永久撤回。按 Enter 确认修改，Esc 取消。撤回无法撤销，也无法抹去外部副本。资料更新后请重新读取并预览。

请整套升级终端和 Core。`F7`、`F8` 和[共享交接](architecture.md#轮次交接请求)使用 `core` 组。共享资料仅限无冻结模板的普通根。使用冻结角色时，默认只带上轮状态、模型和最多 4 KiB 的可见回复节选。历史正文最多 5 MiB，新问题单独最多 1 MiB，仍受目标窗口限制。

### 历史与实时输出

[运行中引导](installation.md#运行中发送引导)由桌面端提供，终端续聊前请先核实排队内容是否已经自动启动新轮。

打开根树时，TUI 先用 `root_view` 返回的最多 8 KiB 根回复节选占位，从首屏树头订阅实时事件。TUI [按轮次加载](architecture.md#按轮次读取根对话)，默认每页最多 8 轮，最新一页先到，页内从旧到新显示。超长回复用 `root_turn_items` 补齐。首次读取报错后保留节选和实时输出，可用 `PgUp` 滚到顶部重试。

CLI 和 TUI 按树序号处理[批量事件](architecture.md#根树批量订阅与流控)，应用后累计确认。单条订阅积压超限时使用新的订阅 ID 恢复，TUI 重读首屏并标记截断。同一连接上的其他订阅和普通查询仍可使用。真实管道断开时按断线流程处理。

重开会话或中途接管时，按 `Ctrl+O`，用 `↑` / `↓` 选中“执行过程”（活动轮显示“执行中”），按 `Enter` 读取该轮的思考和工具记录。选回摘要行再按 `Enter` 可收起整组。轮次结束后默认收起，有失败、异常、截断或结果未知时，摘要会先显示告警次数。没有过程记录的轮次省略该行。

展开详情后，按 `↓` 进入带编号的工具记录，用 `↑` / `↓` 选择开始、进度或结果，按 `Enter` 一起展开或收起同一次调用的各段。实时输出也用这组按键。接管前的开始记录与接管后的进度、结果按编号联动，同名的其他调用不受影响。浏览某次调用时，轮次完成刷新后仍可在“执行过程”中继续查看该条记录。

“工具调用 #23”沿用开始事件的序号。每条进度和结果另有自己的事件序号，按发生顺序显示。调用、进度、结果分别计数，只有开始记录计入调用数。轮次结束时带编号的开始记录仍缺少对应结果，会标注“未见结果”。旧记录或连接未协商编号时显示“关联不确定”，不会按工具名猜测配对。调用编号与执行号、尝试起始号和审批号分开使用。

`ask_user` 的问答正文不会显示。`recall_context`、`task_notebook` 和 Claude Code 对应的 `mcp__starscode__` 工具隐藏参数与正文，结果显示“内容已隐藏”，不据此判断成败。可在[桌面任务记录](installation.md#查看任务记录)中查看本会话允许展示的内容。

可以逐页浏览同一棵树各轮已提交的根回复、思考和工具记录。用 `/resume T R` 指定轮次时，历史限定在该轮。窗口最多驻留 3 页历史，淘汰时同步释放该页的原始记录和渲染行。插页时保留当前阅读位置和输出块的折叠态。停在旧页时，后台收到的新输出只保留有界尾部。原先位于最新输出底部时，视图才会随新输出滚底。

流式正文和思考通过 50 ms 定时器合并刷新，增量绘制变化的尾部和可见区域。收到 `assistant_end` 时，TUI 将当前回复段定稿为 Markdown。[TUI 历史窗口与流式绘制](architecture.md#tui-历史窗口与流式绘制)

协商 `profiles` 组后，普通角色首次执行时的“角色初选”“角色候选切换”和“角色候选已耗尽”会单独显示。主任务可在实时输出和历史中查看。按 `F5` 选中子任务可查看本次执行实时收到的最近一条候选提示，用 `PgUp`、`PgDn` 滚动详情。重建首屏时不会从当前模型反推选择过程。[历次执行](installation.md#逐级查看任务历史)可在桌面端查看。

“候选 #1”按角色声明顺序编号，列出后端、完整模型引用、实际强度和跳过原因。强度显示“不传”时，本次不传显式档位。切换提示列出最近被拒绝的模型、限流或配额不足的原因以及随后选用的模型。角色候选切换会更新尝试起始，执行号保持不变。角色候选已耗尽时提示 `profile_candidates_exhausted`。Claude Code 的官方回退另行显示，保留 StarsCode 原有选择。

### 退出与取消

持久模式下，`Ctrl+C`、`/quit` 和可捕获的关窗信号直接断开 TUI，活动轮继续运行。`/quit` 提交一次即可退出。`/new` 和切换树只离开当前视图。若退出时当前视图有已知活动轮且 stderr 可写，TUI 离开备用屏并恢复终端后，向 stderr 各输出一条带完整 `T R` 的 `starscode attach T R` 和 `starscode cancel T R`。使用同一个 `STARSCODE_HOME` 执行这些命令。空白页、终态轮和轮次身份未知时均无这两条提示。

在运行视图中，Esc 优先关闭面板或补全候选。收起后按 Esc 发起取消确认，再按 Esc 或 Enter 发送一次当前轮取消请求。[退出实现](../../cmd/starscode/tui.go) · [按键实现](../../internal/tui/core.go)

### 临时 TUI

`starscode tui --ephemeral` 启动独立的内存 Core，显式为 Native 主任务和子任务启用 `ask_user`，可在 `F6` 卡片中应答。`/new`、`/sessions` 和 `/resume` 共用本进程的内存 Core。退出时一并释放内存状态，无接管或取消命令提示。临时 TUI 不写运行数据和日志文件，包括 Bubble Tea 追踪和崩溃日志。可用 `--mode` 控制工作区工具权限。[临时会话](database.md#临时会话)

## 会话管理与输入历史

持久 Core 以 `<config>/platform/v2/core.db` 的 SQLite WAL 六表保存平台状态。Native 私有会话、输入、媒体、产物、检查点文件和冻结模板分开保存。旧平台树和独立路由 JSONL 不兼容。没有数据库但存在旧日志时，按[升级前核对](installation.md#升级前核对)保留原目录。`--ephemeral` 以独占 `:memory:` 连接运行，不会读入持久会话。

**断线后核实写请求。** IPC 客户端可调用只读 [`get_command_receipt`](architecture.md#跨重启核实写回执)，传入原 `origin_instance`、`request_id` 和 `method`。删树或持久 Core 重启后仍可查。`done` 时查看脱敏的 `reply` 判断成败，`pending` 时等待，`unknown` 时核对实际副作用，切勿自动重发。旧实例已完成的回执保留至少 14 天。

持久 Core 会在本地归档可展示的用户输入和委派指令，首轮输入还可能出现在会话标题中。请勿在任务里粘贴密钥。`--ephemeral` 只在本实例内存中保存会话，退出后无法恢复。[输入归档与隐私](database.md#输入归档与隐私)

**选择会话。** TUI 的 `/sessions`、`/resume` 列表与 CLI / TUI 的 `--continue` 都跳过已归档树，按最近活动选择，不优先选置顶项。`starscode tui --session T` 仍可按 ID 只读打开已归档树，`starscode run --session T` 不能续写。`PgUp` 浏览默认根历史，不取回归档输入。`F5` 用于查看任务树。用 Esc 确认取消或执行 `starscode cancel T R` 时，取消范围是整轮。

**在桌面端管理会话。** 将鼠标移到侧栏会话行末尾或用键盘聚焦该行，可置顶或一键归档。顶栏“⋯”可复制树 ID、重命名、置顶或归档。归档会清除置顶，提示中可点“撤销”。在“设置 → 归档”按项目查看归档会话，点“恢复”或确认永久删除。**归档长期保留，不会按天数自动删除。** 持久 Core 定期继续清理已确认删除且尚未清理完的会话。[归档与恢复](installation.md#改名与删除会话) · [清理范围](database.md#会话删除)

**遇到失租。** 若普通会话显示“失租待核实”，请先核实旧进程和外部任务已停止，再在桌面端[人工裁决失租轮次](installation.md#普通会话失租裁决)，记为失败或已取消。群星工作流从[群星进度](installation.md#裁决失租轮次)裁决。断线或回执不明也可能报 `run_unresolved`，先核实原请求，勿重复发送。

下表列出桌面操作及对应 IPC 2.0 方法。会话操作归 `core` 组，项目 Git 查询归 `inspection` 组。终端未提供相应会话管理命令或逐级任务历史界面。

| 方法 | 桌面操作 |
| --- | --- |
| `list_workspaces`、`list_sessions` | 在[左侧栏](installation.md#查看线程与任务树)跨项目浏览，按标题打开会话。[待办与失败清单](installation.md#待办与失败清单)只汇总已加载的记录。 |
| `workspace_diff` | 在桌面端[查看项目改动](installation.md#查看项目改动)，按需读取所选 Git 工作树的清单与单文件差异。引用行只会追加到普通对话草稿。 |
| `turn_rules` | 在[轮次详情](installation.md#核对本轮模型与规则)按起始序号查看规则来源与应用记录。 |
| `read_task_notebook` | 按当前树头分页读取[本会话的任务记录](installation.md#查看任务记录)。星链会话另需 `workflows`。 |
| `turn_usage` | 需要 `profiles` 和 `core`。在[逐轮用量](installation.md#查看逐轮用量)按任务与尝试查看模型选择、调用记录和 Token 覆盖范围。 |
| `rename_root`、`delete_root` | 空闲时重命名，或永久删除已归档的会话。清理未完成时可在本窗口继续清理。 |
| `set_root_archived` | 归档或恢复会话。按项目浏览已归档会话使用 `list_sessions`。 |
| `set_root_pinned` | 置顶或取消置顶。 |
| `resolve_root_run` | 人工裁决普通会话的失租轮次。 |
| `task_history` | 在右栏任务树中[逐级查看历次执行](installation.md#逐级查看任务历史)。中间对话区也显示[已归档的用户输入](installation.md#阅读根输出与历史)。长文本展开后分片读取。“最近一次发送回执”只反映本窗口的发送回执。 |
| `cancel_task` | 在当前任务树中[取消子任务的本次执行](installation.md#取消与结果核实)及其活动后代。核对轮次、任务路径和执行号，等待最终状态。父任务和兄弟分支继续运行。 |

轮次 CLI 和 TUI 可以协商角色的模型候选能力，浏览、编辑和手选[角色模板](architecture.md#模板接口与预检)请使用桌面端。要创建或预检模板，在 Windows 桌面端点左侧[“群星 → 管理 → 角色”](configuration.md#浏览与预检角色)。要以恒星开始会话，在“新对话”中打开[Agent 选项 → 模型与职责](installation.md#在新对话中选用角色)。从终端续接这类会话时，省略模型、后端和模式参数即可沿用当前绑定。本轮指定职责不会改写冻结模板。更换后端或官方模型请用[文字交接](#终端交接与共享资料)。

原生 Agent、Codex、Claude Code 和符合条件的通用 ACP 在普通对话中有权分派子任务时可使用[行星模板与子任务模型目录](tools.md#普通任务分派)。模型调用的 `list_models` 只列本次执行可用于新子任务的候选。终端用户执行的 `starscode models` 列出本机配置，不代表每项都允许分派。终端没有普通根轮的手动强度参数，省略时按模型设置或冻结的角色绑定执行。

CLI 和 TUI 不协商 `media`，没有附件上传、绘图、媒体预览或导出入口。Windows 桌面端可[发送图片](installation.md#发送图片)、[发送短视频与追问](installation.md#发送短视频与追问)及[绘图、预览与另存](installation.md#绘图预览与另存)。若原 Native 会话有历史视频，终端的纯文字追问会跳过旧媒体。需要继续分析原视频时请回到已协商 `media` 组的 [IPC 2.0 客户端](architecture.md#会话媒体)。TUI 交接只传确认过的文字。

轮次 CLI 和 TUI 不请求工作流模板、启动、进度或控制能力。工作流实例可跨多个轮次。`--session` 和 `--continue` 不能向工作流树追加普通轮次，取消某一轮也不会终止整个实例。人工门可在 TUI 按 `F6` 通过[审批接口](architecture.md#core-人工交互)应答。

在 Windows 桌面端打开群星，点[“星链”旁的 `＋`](installation.md#管理工作流模板)可创建或直接使用内置预设。在[工作流目录](configuration.md#浏览与预检工作流)右键编辑图、逐节点预检，单击可[准备使用文本、图片或视频种子的任务](installation.md#启动工作流)。用原项目与树 ID [查看进度与待审视频](installation.md#查看工作流进度)、[补充要求](installation.md#给星链补充要求)、[处理决策](installation.md#处理工作流决策)或[裁决失租轮次](installation.md#裁决失租轮次)。Go 客户端也可使用对应的[本机 IPC 接口](architecture.md#工作流运行与控制)。

## 诊断日志

持久 TUI 将自身诊断追加到 `<config>/starscode.log`，启动错误写入 stderr。Core 在 `<config>/platform/v2/logs/` 单独保存[脱敏诊断日志](database.md#core-诊断日志)。使用 `--ephemeral` 时，Core 诊断只保留在当前进程的内存中，退出即释放。

轮次 CLI 和 TUI 均不请求 `diagnostics` 组。`run --json` 和 `attach --json` 的轮次事件不含诊断流。在 Windows 桌面端点顶部“已连接” → [“诊断日志”](installation.md#查看诊断日志)，可按级别、组件和树 ID 筛选持久 Core 的记录，翻页、跟随或断线后补读。窗口通过[独立的本机 IPC 连接](architecture.md#诊断日志查询与订阅)查询和订阅，无法查看终端进程内的临时日志。

## JSON 事件

| type | 字段与含义 |
| --- | --- |
| `session` | `id` 为本次轮次所属的 v2 树 ID |
| `delta`、`thinking`、`info` | `text`：正文、思考或运行信息 |
| `message_preview` | Codex 普通主任务的临时片段。将 `text` 追加到单独的预览区，缺少或为空时清空。轮次结束时也清空。脚本收集正文时只拼接主任务的 `delta` |
| `model_fallback` | Claude 官方程序报告模型回退。`text` 为 `session`（主会话）或 `local`（局部回复）。普通文本模式将提示写到标准错误，标准输出只保留原回复 |
| `run.started`、`task.admitted`、`candidate.switched` | 仅在收到角色初选或切换提示时输出。`candidate` 含原准入序号字符串 `admission_seq`、来源 `source=profile` 和有序 `steps`。子任务带 `task_id` |
| `usage` | `usage` 包含 token 与可选缓存用量。自动压缩的 `purpose` 为 `compact` |
| `assistant_end` | 当前 assistant 响应已保存，不表示任务结束 |
| `tool_start`、`tool_progress`、`tool_end` | `tool` 为工具名，`text` 按工具和后端提供可见的参数、进度或结果。可选的 `tool_call_seq` 是开始事件序号的正十进制字符串，同一棵树内用它关联一次工具调用。旧记录或未协商时可缺省，不能按名称或相邻位置配对。空结果不代表成功。`ask_user` 不展示问答正文，查回工具不展示查询和查回正文 |
| `task_start`、`task_end` | `task_id` 标识子任务，`text` 提供开始信息或结果，`task_end` 可带终态 `state` |
| `done` | `session_id`；失败时附加 `error` |

子任务事件带 `task_id`。JSON 按顺序输出目标轮的 Driver 事件和候选提示，确认终态后输出一条 `done`。普通模式的候选提示写入 stderr。协商到 `profiles` 时，每个 `steps` 元素依次含 `driver`、`model`、`effort`、`reason`，重复项另有 `duplicate_of` 指向先前的声明序号。已准入后候选用尽，子任务在原 `task_end`、主任务在 `done` 上附同形 `candidate`。其余 Native 轮失败且 Core 未提供错误正文时，`done.error` 提供通用失败原因。准备或流传输阶段出错时可能没有 `session` 或 `done`。[Provider 协议](provider-protocols.md)

跟随活动轮时，即使 `status` 先报告终态，CLI 也会继续接收并确认待投递的事件批次。订阅历史淘汰后，文本模式仅在复查确认目标轮仍活动时显示根回复快照，并在 stderr 标注 `Truncated`。目标轮已结束时报告该轮终态。`--json` 遇到历史淘汰、断流或已到查询树头却缺少目标轮的 `run.finished` 时，会报告事件流不完整并返回非零。已知终态时，`done.error` 会注明这一点。输出写入失败时返回首次写入错误，`done` 可能无法交付。[本机 IPC 线协议](architecture.md#本机-ipc-线协议)
