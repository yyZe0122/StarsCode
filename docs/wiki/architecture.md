# 架构与上下文

`starscode` 同时提供 CLI、TUI 和按需启动的本机 Core。`starscode`、`starscode [TUI flags]` 和 `starscode tui [flags]` 都进入 Core TUI，与轮次 CLI、桌面端通过 [IPC 2.0](#本机-ipc-线协议) 操作同一 Core 的 v2 根树。平台唯一权威是 `<config>/platform/v2/core.db` 的 SQLite WAL 数据库。[CLI 与 TUI 使用说明](usage.md)

## 代码对应关系

| 源码 | 职责 |
| --- | --- |
| [cmd/starscode](../../cmd/starscode/main.go) | 命令入口、Core 启动、IPC 客户端、信号与 TUI 装配 |
| [internal/driver](../../internal/driver/turn.go) | 轮次接口、Driver 生命周期、能力声明与统一事件 |
| [internal/driver/native](../../internal/driver/native/turn.go) | 将 Core 的 Native 轮次句柄接入 Engine |
| [internal/driver/codex](../../internal/driver/codex/driver.go) | 装配本机 app-server、绑定官方线程、投影轮次事件，桥接原生人工交互与宿主任务 |
| [internal/driver/claude](../../internal/driver/claude/driver.go) | 装配本机 Claude Code CLI、绑定官方会话、投影流式事件，桥接原生人工交互与 SDK MCP 宿主任务 |
| [internal/driver/acp](../../internal/driver/acp/driver.go) | 通过 Go stdio 驱动 Kimi Code 和通用 ACP v1 程序，核验会话与选项、投影事件并转交审批或表单，按权限提供宿主任务 MCP |
| [internal/driver/antigravity](../../internal/driver/antigravity/driver.go) | 托管本机 Antigravity CLI，核验普通文本根轮的会话和结果 |
| [internal/core](../../internal/core/core.go) | 按需装配工作区 Engine、管理运行租约、发布已提交树事件和关闭本机端点 |
| [internal/diagnostics](../../internal/diagnostics/log.go) | Core 诊断记录的脱敏、发布、内存环与文件轮转 |
| [internal/localipc](../../internal/localipc/protocol.go) | 已连接流上的线协议、命令回执、树订阅与诊断专线 |
| [internal/localipc/endpoint](../../internal/localipc/endpoint/endpoint.go) | Windows 命名管道与 Linux、macOS Unix 域套接字的单实例监听、双方身份校验与拨号启动协调 |
| [internal/tui](../../internal/tui/core.go) | Core 客户端、输入草稿、会话和模型选择、输出及交互面板 |
| [internal/agent](../../internal/agent/) | 装配、模型循环、可选功能、子会话与压缩 |
| [internal/session](../../internal/session/store.go) | Native 私有会话、消息、摘要、会话锁与 v2 树事件存储 |
| [internal/tools](../../internal/tools/) | 工具注册、权限检查、文件、shell、web |
| [internal/providers](../../internal/providers/)、[pkg/providerapi](../../pkg/providerapi/) | 协议适配、统一消息、流事件、用量和错误 |
| [internal/providerconfig](../../internal/providerconfig/) | 配置、密钥、角色、规则和模板 |
| [internal/platform/agentenv](../../internal/platform/agentenv/prepare.go) | 官方 Agent 实例的程序定位、认证目录和子进程环境装配 |
| [internal/platform/proctree](../../internal/platform/proctree/managed.go) | 交互式 stdio 托管与受管进程树回收 |
| [internal/contextpack](../../internal/contextpack/) | token 估算、工具配对、上下文裁剪 |
| [internal/skillcatalog](../../internal/skillcatalog/catalog.go) | 技能发现与按需读取 |
| [internal/mcp](../../internal/mcp/) | stdio、HTTP / SSE 客户端 |
| [internal/modelcatalog](../../internal/modelcatalog/) | 内嵌模型限额、服务商与价格索引、公共目录缓存和刷新 |
| [internal/injectscan](../../internal/injectscan/scan.go)、[internal/platform/pathsecurity](../../internal/platform/pathsecurity/security.go) | 指令扫描、规则与技能路径检查 |
| [internal/version](../../internal/version/version.go) | 构建版本信息 |

## 模块边界与可选能力

Core 通过 Engine 管理 Native 会话，`session.Store` 由 Engine 私有持有。轮次 CLI 和 TUI 通过本机 IPC 操作 v2 根树。[Native 会话操作](../../internal/agent/sessions.go) · [会话存储](database.md)

`session.OpenSQLite` 管理六张 STRICT 表。`trees`、`events`、`runs`、`turn_items`、`backend_bindings` 和 `command_receipts` 在同一数据库中提交。持树锁核对权限与预期树头，先发布私有不可变大对象，再在短事务内比较树头并追加事件、更新投影和结算关联回执。提交后才更新内存、发布事件和启动执行。结果不明时只读回核验原候选，无法确认则冻结该树。空闲和优雅关闭时执行 TRUNCATE 检查点并检查忙状态。Native 的独立私有 Store 保留自己的日志和锁。[树事件与索引](database.md#v2-树事件日志)

[features.go](../../internal/agent/features.go)是显式装配入口；文件和 shell 是基础工具，其余能力分别装配。关闭开关时仍保留已保存会话与 plan 的执行限制。

| 能力 | 装配与边界 | 关闭后的行为 |
| --- | --- | --- |
| 技能 | 每次运行复用一次发现结果。[feature_skills.go](../../internal/agent/feature_skills.go) | 跳过目录扫描、提示词目录、技能工具、补全和技能展开 |
| 子任务 | Core 分派 Native、Codex、Claude 和通用 ACP 子任务。[Native 工具](../../internal/agent/feature_task.go) · [Codex 动态工具](../../internal/driver/codex/tasks.go) · [Claude SDK MCP 工具](../../internal/driver/claude/mcp.go) · [ACP 任务 MCP](../../internal/driver/acp/mcp.go) | Native 跳过 task 注册和委派提示，Codex、Claude 和通用 ACP 的新会话跳过宿主任务工具注册 |
| Web | [feature_web.go](../../internal/agent/feature_web.go)；工具只接收自身 WebConfig | 不注册搜索 / 提取，也不创建或恢复 web 子任务 |
| MCP | [mcp.go](../../internal/agent/mcp.go)；按会话 / 服务缓存连接，由 Engine 统一关闭 | 不注册工具、不解析专用依赖或连接服务 |
| 自动压缩 | [compact.go](../../internal/agent/compact.go) 与 Native 主循环 | 跳过自动摘要和超限压缩重试，[替代交接](#压缩结果与签收)改用本地精简，保留基础上下文打包 |

启动开关控制初始化和注册。Engine 持有 MCP 连接并负责关闭，主循环引用技能目录和 task 提示，执行器按声明顺序保存工具结果。TUI 从 `STARSCODE_HOME` 只读加载模型和 Native 补全候选，并由 Core 解析轮次选择。移除能力时需一并调整对应接入点。[Engine](../../internal/agent/engine.go) · [主循环](../../internal/agent/loop.go) · [工具执行](../../internal/agent/execution.go) · [TUI 模型选择](../../internal/tui/core_model_picker.go)

| 从源码移除的能力 | 需要同步处理的接入点 | 保留的主干 |
| --- | --- | --- |
| 技能 | feature_skills、主循环目录与前缀、slash 技能回退与补全、skills 配置 | 运行规则、[公共命令模板](../../internal/agent/commands.go)、文件工具 |
| 子任务 | Native 的 `task`、`list_models` 和 Codex、Claude、通用 ACP 的 `task`、`list_models`、`task_batch` 注册与执行入口、Core 分派、委派提示、subagent / web 角色依赖、子任务事件呈现 | 根会话运行与现有子会话数据 |
| Web | feature_web、tools 中搜索 / 提取实现、web 配置、task 的 web kind | shell 和 MCP 各自的联网能力 |
| MCP | agent/mcp、Engine 连接字段与关闭逻辑、internal/mcp、MCP 配置和引用值解析 | 本地工具注册与执行 |
| 自动压缩 | 主循环触发条件、超限重试、对应配置和角色依赖判断 | 基础上下文打包、已保存的消息与摘要 |

必要主干也有职责边界，但不能删除后仍保持完整 Agent 功能：CLI / TUI 负责交互，Agent 负责用例编排，session 负责会话持久化，providers 负责模型通信，tools 负责执行。替换这些实现时必须保留调用方实际使用的契约；不为“可拆卸”引入动态模块系统或为每个类型预建接口。待实施的解耦步骤见[当前审核与优化待办](../backlog/current.md)。

providers 不依赖 tools，tools 不依赖 providerconfig。session 负责会话文件、日志校验和独占锁。Agent 负责跨能力依赖的装配。web 子任务需要同时启用 task 和 web。网页搜索和提取使用有界 HTTP 请求。源码见 [HTTP 请求](../../internal/tools/http.go)。

内部依赖在构造和装配时确定。必要校验保留在用户参数、配置、文件、进程和网络响应入口。配置开关见[配置说明](configuration.md)。

## Core Driver 注册与能力

持久和临时 Core 从同一份编译期注册表选择 Driver。Core 在启动时校验 ID 和工厂，在根轮、子任务、续接和交接准入时读取实际选中的条目。条目提供能力、选择校验和装配工厂。新根从当前配置解析绑定，子任务使用父轮快照，续接前先核验原绑定。实际执行时按绑定装配 Driver。官方进程调用要求持久 Core。[Core 注册表](../../internal/core/driver_registry.go) · [Driver 生命周期](../../internal/driver/turn.go)

模型目录、模板预检和启动都按[驱动能力](../../internal/driver/selection.go)判断角色，再与实例限制、权限上限和审批条件取交集。实例和运行时的协商只能收窄可用能力。需要继承父轮审批时，子节点还必须能执行该审批策略。工作流单独检查恒星的调度能力和行星的执行能力。Native 可按节点权限执行，Codex 和 Claude Code 要求完整的写文件、Shell 和 MCP 权限。通用 ACP 只允许普通委派，Kimi Code 和 Antigravity CLI 只允许普通根轮。

新绑定按可用能力和本轮权限选择[宿主工具](../../internal/driver/host_tools.go)。续接沿用原绑定的注册记录，即使升级后支持更多工具也不追加。历史回放依据当时保存的证据核对。

| Driver | `CanBeChild` | `HostTasks` | `StrictPlan` | `NeedsApprovalBridge` | `NativeResume` | `SupportsHandoff` | `ProgressProof` | `ContextRecall` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Native | 是 | 是 | 是 | 否 | 是 | 是 | 是 | 是 |
| Codex | 是 | 是 | 否 | 是 | 是 | 是 | 是 | 是 |
| Claude | 是 | 是 | 否 | 是 | 是 | 是 | 否 | 是 |
| ACP（Kimi Code） | 否 | 否 | 否 | 是 | 是 | 是 | 否 | 否 |
| ACP（[通用程序](configuration.md#通用-acp-程序)） | 是 | 是 | 否 | 是 | 是 | 是 | 否 | 否 |
| Antigravity CLI | 否 | 否 | 否 | 否 | 是 | 是 | 否 | 否 |

`ContextRecall` 表示支持[主 Agent 只读查回](tools.md#查回共享资料)，与分派权独立。`NativeResume` 表示后端具有原生续接入口，切回旧线程还须单独核实末轮。通用 ACP 程序能否恢复原会话，还要看程序协商结果。`CanBeChild` 控制 Driver 能否承接子节点。`HostTasks` 控制该 Driver 能否通过宿主分派，实际分派还要求当前调用有 `Task` 权限。两项独立，零值均关闭。协商后的共享交接从已授权历史取材。目标须分别声明文字交接 `TextContext` 和可靠签收 `DeliveryReceipt`，`SupportsHandoff` 是两者的汇总。当前驱动都不接收结构化历史 `StructuredHistory`。Core 在[交接投递回执](#根轮交接与后端切换)提交后切换生效绑定。普通续轮沿用原绑定，普通 Native 根可在同一私有会话内换模型。[任务准入](../../internal/core/tree_tasks.go) · [交接准入](../../internal/core/handoff.go)

Core 对每个取得的句柄调用一次 `Close`，起始提交失败时同样关闭。Core 在关闭后采集回收范围和错误，并沿用已生效的收尾截止。仅已确认的 Claude 后端中断可以写入终态用量，同一调用只计一次。[句柄收尾](../../internal/core/task_backends.go) · [轮次调度](../../internal/core/scheduler_turn.go)

### 轮次绑定与历史重放

Core 通过 [`driverAdapter` 和 `driverBinding`](../../internal/core/driver_registry.go) 装配一次调用。工厂把已解析的模型 ID、认证范围和已确认的用量基线交给对应 Driver。各层沿用 `Describe`、`Open`、`Resume` 和 `Handle` 的生命周期。

- **统一核心**负责权限、预算、调度、租约、父子关系、检查点、回执和历史账本。[`TurnSpec`](../../internal/driver/turn.go) 传递工作区、选择及权限档位与规则、语言、规则包、强度、审批上限、冻结的宿主工具、节点与工作流身份和任务目录。子节点只能收窄祖先权限，`plan` 和 `explore` 的限制始终生效。
- **[Native](../../internal/driver/native/turn.go)** 读取 Engine 私有会话，核验根节点、末条消息编号和摘要。Core 核对工作区归属并授权访问。媒体回放、候选剩余预算、子任务规则、压缩模型和写前快照钩子随 Native 调用装配。工具仍经 `tools.Registry.Execute` 检查权限和审批。[压缩导入](../../internal/driver/native/import.go) 只处理已授权片段，模型至多尝试一次，失败时用同一范围在本地生成摘要。
- **外部 Driver** 各自解释绑定。[Codex](../../internal/driver/codex/driver.go) 核对注册语言、动态工具摘要、末轮 ID 和累计 token。[Claude](../../internal/driver/claude/protocol.go) 处理官方权限模式、启动参数、累计费用和中断用量。[ACP](../../internal/driver/acp/driver.go) 根据 profile 和版本收窄权限，核对模式、思考等级和续接能力，随输入传递本轮规则。[Antigravity](../../internal/driver/antigravity/driver.go) 在认证范围内把本地引用映射到官方会话 UUID，只接收普通根轮的纯文本输入。

`ProgressProof` 表示 Driver 能证明旧线程的末轮进度。Codex 的工具注册证据来自新打开的句柄。进度、注册证据和用量基线都不能代替投递回执。只有与本次交接匹配的 `handoff.applied` 才会换绑。旧线程无法核实或投递结果未知时保留原绑定，不自动重发或改投。

冷启动重放和历史查询按[冻结的 v2 记录规则](../../internal/core/tree_driver_rules.go)核对[树事件](database.md#v2-树事件日志)中的引用、进度、工具注册和用量。宿主工具组合与 Codex 注册摘要按记录版本核验，后续运行时工具策略的变化不会改写历史。校验只使用已保存的值，不查运行时注册表、不读当前配置、不启动外部程序。即使原 Driver 已移除，已提交的历史依然可读。续接新轮需要已注册的 Driver，缺失时返回 `unknown_driver`。

## Core 生命周期

持久 TUI 和轮次 CLI 通过 `STARSCODE_HOME`（默认 `~/.starscode`）选择本机端点。需要按需启动时，客户端通过当前二进制的内部入口 `core serve --config-dir` 启动后台 Core。轮次 CLI 要求已有可读配置。持久 TUI 允许首次设置，在两份配置都缺失时可连接 Core，由用户确认后初始化。启动时不会写入示例配置。监听胜者由操作系统用户和规范化配置目录确定，每次启动生成独立实例 ID。Core 与启动方终端的生命周期独立。[连接入口](../../cmd/starscode/core_connection.go) · [按需启动](../../cmd/starscode/core.go)

启动、握手、`ping`、`status`、`latest_root`、`list_roots`、`root_view` 和 `root_history` 无需 Engine。`start_turn`、工作流首轮和 `prepare_handoff` 交接预览与配置保存共用配置锁。Core 在锁内读取活动文件和 `env`，核对修订、外部凭据引用与所选依赖，在锁外打开 Engine 和后端。每轮及其子任务共用一份不可变快照。持久 Core 按实际工作目录和快照共享 Engine。不同版本的轮次可并行，旧版 Engine 在最后一个使用者退出后释放，仅缓存当前版本的空闲 Engine。若未使用的默认 HTTP 模型缺失凭据，Core 可按明确的替代选择加载同一份配置，保留原全局主模型和它的不可用原因。MCP 单服务凭据错误单独留存，压缩和绘图目标留到调用时核验，普通文字任务可继续。预检不固定快照。实际使用缺凭据模型时仍会失败。会话 Store 保持在 Engine 内部，持久 Core 的 Native 会话存入 `<config>/platform/v2/native-sessions/`。[工作区装配](../../internal/core/workspace.go)

每棵树同一时间持有一份运行租约。`start_turn` 提交并发布 `run.started` 后返回树 ID 和运行 ID。Driver 事件和 `run.finished` 按树序号追加，IPC 使用已提交事件的时间戳、序号和对应快照。快照按任务投影状态及截短正文。`status` 和 `root_view` 可装载冷树并建立订阅边界。新一代看到旧轮次尚无终态时返回 `run_unresolved`，后续查询重新读取日志。确认失租后，普通会话可用 [`resolve_root_run`](#工作区与会话管理) 裁决，工作流使用[独立的裁决接口](#挂起决策与失租裁决)。取消整轮须匹配树 ID 和运行 ID，轮次在 Driver 退出且终态发布后归还租约。[运行租约](../../internal/core/turn.go) · [树发布与重放](../../internal/core/tree.go)

**空闲会话缓存。** 使用持久事件日志和数据库时，各工作区共用一份缓存，最多 32 棵空闲树，估算总预算 10 MiB，其中重连数据最多占 2 MiB。估算计入历史记录、快照、重放帧与工作流旧版本，不能作为进程内存上限。正在使用、订阅、执行、有待处理交互或引导、尚有工作流活动或仍须核实的树不参与普通回收。临时模式及内存存储不使用这套回收逻辑。[启用条件](../../internal/core/core.go) · [预算与回收](../../internal/core/tree_cache.go)

**重新打开。** 超出预算时可以丢弃较早的重连记录或卸下整棵空闲树的内存状态。树 ID、已确认的序号和历史校验信息仍保留。再次读取时从持久记录重建并核对原有历史，历史缺失或不符时返回错误，不会重新执行任务。普通订阅的游标早于保留范围时返回当前快照。工作流增量返回 `cursor_expired` 时须重取全图。[恢复发布边界](../../internal/localipc/tree_cache.go) · [普通订阅](../../internal/localipc/subscription.go) · [工作流进度](../../internal/core/workflow_stream.go)

持久 Core 通常在持续空闲 60 秒后停止接入并撤下监听端点。仅已核验的 [Windows 桌面更新](#windows-桌面桥)可在最后一条连接关闭时请求跳过空闲等待。连接、待处理写请求、最近根与首屏查询、工作区装配和运行中的轮次都算活动。持久 Core 启动时和此后每 6 小时[续清已确认永久删除的树](database.md#会话删除)并按回执策略退休已结算的旧记录，归档会话不按时间删除。清理任务不计为活动，不阻止空闲退出。`--ephemeral` 不启动该任务，运行数据零落盘。关闭桌面窗口或断开持久 TUI、CLI 只释放对应的连接与订阅，不会取消已启动的轮次。空闲退出和宿主调用 `Close` 共用一次关停，从首次触发起给全部 Engine、官方 Driver 受管进程回收、终态补写和传输清理同一个 3 秒截止时间。超时返回可识别的截止错误，正在使用的存储由写者保留。[Core 关停](../../internal/core/core.go) · [轮次收尾](../../internal/core/scheduler_turn.go)

TUI 和 CLI 的 `--ephemeral` 都在客户端进程内通过 `net.Pipe` 连接独立的内存 Core。Core 使用独占的 SQLite `:memory:` 连接和 Native 内存会话，只读加载现有配置。临时 Core 跳过持久端点探测与监听、配置模板、认证目录和运行日志文件。临时 TUI 显式绑定调用级交互回调，为 Native 根轮及子任务启用 `ask_user`。临时 CLI 默认关闭该工具。退出时释放内存状态，无接管提示。官方 Driver 与独立 worktree 要求持久 Core。[临时 Core](../../internal/core/ephemeral.go) · [工作区装配](../../internal/core/workspace.go)

### Core 诊断采集

Core 在实际执行操作时记录结果。`result` 使用 `ok`、`failed`、`cancelled`、`deadline_exceeded` 或该操作允许的原因码。未知失败归为 `failed`。磁盘和实时流使用同一份[脱敏记录](database.md#core-诊断日志)。[操作与结果白名单](../../internal/diagnostics/entry.go)

[运行失败原因](../../pkg/providerapi/failure.go)按来源、阶段和细码限定在失败终态。Core 可保留已核实的工具协议、审批和签收信息，工作流的监督状态页无法生成时标为 `workflow_supervision`。用户可修正的业务参数错误仍由工具回包。树记录、[IPC](../../internal/localipc/frame.go) 和[桌面桥](../../desktop/src-tauri/src/wire/types/failure.rs)核对允许的组合。没有细分证据时省略该字段，日志和桌面复制摘要不附原始报文。

| `component` | `operation` | 如何解读 |
| --- | --- | --- |
| `core` | `start`、`stop`、`workspace_open`、`snapshot_load`、`model_route`、`turn_start`、`turn_finish`、`tree_commit`、`interaction_request`、`interaction_answer` | 记录启停、实际装配与加载、选模失败、轮次起止、树提交和人工交互的结果。选模失败后仍可从通过预检的候选中启动，两个结果分别记录。重放旧树不会重复记录这些操作。 |
| `config` | `config_catalog`、`config_get`、`config_init`、`config_apply`、`credential_set`、`credential_delete` | [配置与凭据命令](#配置目录与管理命令)只记结果和可确认的实例摘要。同代重取写回执不重复记录。 |
| `inspection` | `provider_probe`、`provider_models_discover`、`preset_models_discover`、`official_cli_check`、`official_setup_check`、`official_models_discover`、`official_quota_read` | 记录[实例检查](#实例检查与元数据刷新)的结果或原因码。模型发现可带候选数量。[配额查询](#官方配额查询)记录检查耗时，可用脱敏的诊断关联号核对报错。 |
| `modelcatalog` | `init`、`model_metadata_refresh` | 分别记录本地缓存读取和 Core 发起的公共目录刷新。 |
| `injectscan` | `scan` | [指令扫描](../../internal/injectscan/scan.go)覆盖规则、命令模板和技能等文本。`marker_detected` 仅告警并放行，`text_rejected` 表示拒绝。 |
| `worktree` | `git` | 只记 [Core 自有 Git 命令](../../internal/core/worktree_git.go)的执行结果。 |
| `proctree` | `reclaim` | `attrs.reclaim_scope` 分别用 `tree`、`root_only`、`unconfirmed` 表示确认整树、仅确认根进程或无法确认。确认整树且清理无误才记 `ok`，其余记 `reclaim_incomplete`。 |

`modelcatalog/init` 命中缓存时记 `ok` 和 `attrs.count`，缓存缺失使用内嵌目录，记 `ok` 且省略数量。读失败记 `failed`，内容无效记 `cache_invalid`，条目不足记 `catalog_too_small` 并附数量。`model_metadata_refresh` 成功发布记 `ok`，目录过小或写入失败分别记 `catalog_too_small`、`cache_write_failed`，这三种结果都附模型数。[缓存读取](../../internal/core/diagnostics_catalog.go) · [刷新结果](../../internal/core/inspection_updates.go)

回收记录来自 Core 自有 Git、[官方 Driver 清理](../../internal/core/task_backends.go)、[Native Shell 显式终止](../../internal/tools/shell.go)和 [stdio MCP 关闭](../../internal/mcp/stdio.go)。Shell 取消、超时或等待输出管道超时才走显式终止，正常退出不产生回收记录。Git 回收省略 `driver`。没有回收范围时不推断结果。[回收判定](../../internal/core/diagnostics_process.go)

### Driver 生命周期与轮次准入

`internal/driver` 统一后端会话的生命周期。`Describe` 声明支持的模式、可强制的工具权限、`StrictPlan`、审批桥需求、宿主任务、原生续接、交接和媒体能力。`Open` 新建后端会话，`Resume` 使用句柄 `Ref()` 提供的非敏感标识续接。两者返回绑定本轮选择的句柄。Core 确认起始事件已提交并发布、根节点获槽后调用 `RunTurn`，每个成功取得的句柄都由 Core 调用 `Close`。[Driver 接口](../../internal/driver/turn.go) · [轮次调度](../../internal/core/scheduler_turn.go)

生产注册表包含 `native`（默认）、`codex`、`claude`、`acp` 和 `antigravity`，五种 Driver 均提供原生续接入口。通用 ACP 程序还须声明恢复能力。`native` 支持 `agent` 和严格 `plan`，工具调用经过 `Registry.Execute`。Native、Codex、Claude 与通用 ACP 声明 `HostTasks=true`，在 Core 中通过该次调用的 `TaskHooks` 交给宿主分派和等待子任务。Kimi Code 和 [Antigravity CLI](#antigravity-cli-驱动) 只运行持久化 `agent` 根轮。[生产注册表](../../internal/core/driver_registry.go) · [Native 适配器](../../internal/driver/native/turn.go) · [Codex 宿主子任务](#codex-宿主子任务) · [Claude 宿主子任务](#claude-宿主子任务) · [ACP 驱动](#acp-本机程序驱动)

普通 Native、Codex 和 Claude Code 在每次执行时按本次选择生成[身份与工具说明](../../internal/driver/host_tools.go)，和用户输入、运行规则包分开。Native 取注册表按当前环境过滤的工具。Codex 使用当轮 developer 消息，Claude 在初始化时提供说明。重选候选、续接和交接按实际目标重新计算，不改变规则正文、顺序、哈希或回执。工作流只走专用图约束，ACP 和 Antigravity CLI 不注入普通工具说明。

未选模板的新根默认使用配置的主模型、对应 Driver、`agent`、`full` 和 `general`。`model` 使用完整 `provider/model` 引用，`provider` 校验实例前缀。普通手动续轮保留后端会话，默认沿用当前模型和职责，按本次请求重新核定模式和权限。上一轮的 Plan 或 Work 不限制本次请求 Full。Native 可在轮次间更换合规的直连模型。更换 Driver 或官方实例与模型须走[交接](#根轮交接与后端切换)。[轮次选择](../../internal/core/selection.go)

普通任务树使用[角色模板](configuration.md#角色模板)时，Core 首次准入解析有效引用和模型槽，根取 `star` 且只能继承工作区，子取 `planet`。普通任务可临时指定合规模型。续接按[冻结副本](database.md#轮次绑定与规则记录)核对模板引用、请求模式和权限，不能借此更换原模板。临时提示词不修改副本。首轮配置允许的工具范围、当前开关、祖先权限和模板上限共同约束本次请求。权限交集不含任何写入、Shell 或 MCP 权限时强制 `plan`，角色名不能提权。[根绑定](../../internal/core/profile_root.go) · [子节点准入](../../internal/core/profile_child.go)

四类受控效果用 `FileWrite | Shell | MCP | Task` 表示。有效权限取祖先权限、请求权限和 Driver 能力上限的按位交集。功能开关、模式和角色可收窄请求权限，`plan` 和 `explore` 清除文件修改、shell 和 MCP 三位。`explore` 始终只读。[权限准入](../../internal/driver/selection.go)

严格只读轮次在 `Open` 或 `Resume` 前要求 Driver 支持 `plan` 且声明 `StrictPlan`，否则返回 `strict_plan_unsupported`。其他无法落实的权限组合、所需审批桥缺席和不支持原生续接分别返回 `permission_unsupported`、`approval_unavailable` 和 `resume_unsupported`。[准入错误](../../internal/driver/selection.go)

官方 Agent 的[连接权限](configuration.md#官方连接权限)与上述工具权限分开核对。四种官方连接省略 `permission_mode` 时实例允许 `full`。普通手动轮次默认请求 Full，仍受父级和官方策略限制。通用 ACP 的权限由程序管理，不能填写此字段。`approval` 由官方程序判断何时询问，并不提供严格只读保证。两种模式都不修改官方配置，不代答真实审批、提问或工作流人工门。普通根轮不能使用所选模式时报告 `official_permission_unavailable`，Windows 本机 Codex 运行目录不可用时报告 `runtime_directory_error`。[启动错误](../../internal/core/selection.go)

根轮和子任务都按发起节点的实际工作区、模型与角色解析规则。Core 在打开或续接官方后端会话前将不可变的 `RuleBundle` 随 `TurnSpec` 交给 Driver，由 Driver 核验其投递能力。Native 子任务在打开私有会话前准备自己的规则包。显式传入的空包也是本轮结果。[规则读取顺序](skills.md#运行规则) · [规则包](../../internal/driver/rules.go) · [ACP 模型与规则](#acp-模型与规则)

### 根轮交接与后端切换

交接仅限已有生效根绑定和冻结树上限的普通树。上一轮须已提交终态并释放运行租约。协商版本 1 后，共享交接无需源驱动在线或具备恢复能力。目标能接收文字并提供签收即可首次接手。未协商和冻结模板仍沿用原有准入。Native、Codex、Claude Code、ACP（Kimi Code 或通用程序）和 Antigravity CLI 支持双向文字交接，包括同一官方 Driver 内更换实例或模型。同一 Native 会话内更换直连模型通常走普通续轮。原连接不可用时也可以显式选择另一模型交接。目标沿用根角色，仍须通过连接身份、模式、权限、规则、模态和预算检查。[交接选择](../../internal/core/handoff.go) · [IPC 交接请求](#轮次交接请求)

普通任务树中，绑定角色模板的主任务在首次执行中可按[角色候选规则](configuration.md#新建与编辑角色)切换到备用模型。此后切换后端须显式交接。[工作流实例](#工作流运行与控制)不接受交接。准备和确认时都复核冻结引用、角色、请求模式和权限上限。交接可以改变当前绑定，原模板与建树时配置允许的工具范围仍约束接手方和后续执行。[交接复核](../../internal/core/profile_root.go)

**共享交接限同工作区、同树、无冻结模板的普通根。** Core 保留 `tree_id`，为尝试分配新 `run_id`。按后端、实例和完整模型查找最近生效的根绑定，跳过子节点和从未签收的交接尝试。准备阶段只读本地证据，不启动后端、不调用压缩模型。发送前在树租约内复算计划，源端须有已提交的连接身份摘要。原连接已删除或变更时，可以用 StarsCode 保留的安全历史显式交给新模型。目标端仍须通过准入，切回旧目标还要验证其原连接、认证范围、权限、审批、工具注册和媒体要求。未知投递不会触发重发或改投。[选择与预算](../../internal/core/handoff_plan.go) · [启动复核](../../internal/core/turn.go)

| 动作 | 选择与交付 |
| --- | --- |
| `open` | 首次切给该目标，用 `Open` 新建唯一引用，发送筛选后的资料和完整新问题。 |
| `resume` | 仅当目标能恢复、能证明进度且最近生效轮已完成并留下匹配的进度时，才预览复用旧引用。发送前须现场验证。按当前根职责重新核对准入，沿用目标自己的认证范围、注册、进度与累计用量，扣除它已知的准确版本和片段，只补差。无增量时附短标记。 |
| `replace` | 切回缺乏恢复或核验条件的目标时，保留原绑定并暂停。目标没有普通恢复能力时，下一轮也可为同一目标预览替换。用户核对导入范围、接手方和替换原因，明确确认新开线程后，才用 `Open` 新建唯一引用并执行[压缩导入](#压缩结果与签收)。 |

`run.started` 记录尝试。规则就绪后提交唯一匹配的 `handoff.applied` 才切换绑定、记录交付并放行目标输出、交互和子任务。签收后取消或失败仍保留目标。签收前终止保留源，投递不明时须查原回执。目标实际收到的引文与新问题合为一条用户消息，历史资料不授予权限。[消息边界](../../internal/driver/handoff.go) · [交接记录](database.md#轮次交接记录)

实时收尾与失租裁决共用[交接投递证据](../../internal/core/tree_handoff.go)。进入 `RunTurn` 后仍有本地准备步骤。已支持的外部驱动在发送用户输入前先记录主模型调用。没有该记录时，准备阶段的失败可以确定尚未发送。Native 可在请求模型前追加输入，根轮开始且规则就绪后就要考虑可能已写入。替换线程时以已保存的压缩产物为界。只要可能已经投递且未签收，就保留原尝试供核实。重读已结束的轮次沿用已提交的结论。

**Native** 恢复时在私有租约内核实根 ID、空父边、工作区、末条助手消息 ID 和校验值。校验覆盖完整末条记录及 `SummaryThrough`、`Summary`、`SummaryReplay`，有未执行工具调用时不能作为末轮。只展开新问题。首个交接请求按实际历史、工具定义、规则、输出预留和完整消息核验已知窗口，不裁剪、不预防性压缩也不重试。放不下时返回 `handoff_context_overflow`，不追加合成消息。非空规则确认后才持租约追加一次、提交签收，再请求 Provider。成功退出前按真实末条提交进度。[私有租约](../../internal/agent/lease.go) · [请求与签收](../../internal/agent/loop.go)

**Codex** 新建时用 `thread/start`，记录有序 `dynamicTools` 的 SHA-256。恢复交接须核对首次注册摘要，`thread/resume` 沿用原工具集。恢复前、获槽注入规则前、注入后紧邻发送前，均在同一条 stdio 连接用 `thread/turns/list` 倒序核对原末轮 ID、`completed`、`itemsView=notLoaded` 和空项目数组。发送一次 `turn/start`，核实 `inProgress`、线程与轮次归属及早到消息后提交签收，随后处理缓冲的通知和请求。恢复交接成功收尾前再查相邻的两轮，核对本轮紧接旧末轮且均完成，才能提交新进度。收尾核验失败时保留签收，标记 `handoff_history_unverified`。该引用不能再用于普通续轮、自动引导或切回。用户核对并明确确认后才可用新线程接手。[恢复与注册](../../internal/driver/codex/resume.go) · [线程核验](../../internal/driver/codex/driver.go) · [交付](../../internal/driver/codex/turn.go)

Claude Code、Kimi Code 和通用 ACP 当前没有切回所需的末轮证明。普通续聊不要求这项证明。Kimi Code 在初始化时必须协商出 `session/resume` 或 `session/load`，否则连首次打开也会拒绝。通用 ACP 允许只新建，恢复时按本次初始化的能力选择方法。外部程序可能在检查后并发写入，Core 无法跨进程原子锁定其历史。

Claude 目标以 `--session-id=<UUID>` 新建官方会话。必要的规则回执确认后，Driver 将交接正文与当前请求合为一条带 `client_composed=true` 的 `user` 帧。须在 10 秒投递窗口内收到同一会话、同一消息 UUID 和相同正文的 `isReplay` 回显，随后提交 `handoff.applied`，确认后才处理该轮输出、审批、提问与宿主子任务。投递无法确认时以 `handoff_delivery_unconfirmed` 收尾，回执提交失败也会停止本轮。[Claude 消息投递](../../internal/driver/claude/turn.go) · [回显校验](../../internal/driver/claude/process.go) · [Claude Code 官方 CLI 驱动](#claude-code-官方-cli-驱动)

ACP 在 `session/new` 后用 `session/prompt` 发送。仅接受当前会话、本次请求窗口内校验通过的助手回复正文、工具事件、有匹配工具证据的审批或成功的 `end_turn` 作为投递证据。先提交回执，再发布暂存事件或送审。通用程序还可用本次有效的[简单表单](tools.md#acp-工具与审批)确认投递。仅收到思考片段、历史回放、孤立审批或取消均不确认交接。[窗口与回执](../../internal/driver/acp/turn.go) · [审批归属](../../internal/driver/acp/approval.go)

Antigravity CLI 首次接手或确认新开时不带 `--conversation`，复用原线程须先通过[末轮核验](#antigravity-cli-驱动)，再以 `--conversation` 指定原会话。须核实完整成功结果、EOF 和正常退出，先把官方 UUID 作为交接回执的私有字段提交，再显示正文。普通订阅不含 UUID。两类 ACP 实例和 Antigravity CLI 都要求持久 Core、普通文本 `agent` 根轮和完整的文件写入、Shell、MCP 权限。[结果与投递](../../internal/driver/antigravity/driver.go) · [回执校验](../../internal/core/tree_handoff.go) · [订阅过滤](../../internal/core/tree_input.go)

交接成品只投递给目标根轮。自动压缩开启时，用户指定的[导入摘要模型](configuration.md#交接时的压缩)可另收获准的完整编号块。子任务按各自的节点和后端绑定执行。具备 `Task` 权限的父调用可以沿原父边用 `task_id` 续接已有绑定的子节点，Core 复核该节点的原绑定、权限上限及当前祖先权限。历史节点和新节点计入同一棵树的冻结深度与节点上限。[子节点选择](../../internal/core/tree_tasks.go) · [Core 任务树准入](#core-任务树准入)

### 官方实例环境与认证隔离

`providerconfig` 根据 `(driver, id)` 从全局快照返回单个实例的声明副本。`agentenv.Prepare` 接收该声明、宿主配置目录、已核验的工作区和临时模式，交付一份独立的 `Launch`。程序和环境来自全局声明及宿主白名单，宿主按产品及 `auth_mode` 确定认证范围。向 Core 请求未注册的 Driver 会返回 `unknown_driver`，Native 解析官方条目会返回 `config_error`。[实例快照](../../internal/providerconfig/official.go) · [装配入口](../../internal/platform/agentenv/prepare.go) · [Driver 注册](../../internal/core/driver_registry.go) · [轮次选择](../../internal/core/selection.go)

装配从空白构造 `Env`。`PATH` 仅含核验过的目录，`HOME` 和 `USERPROFILE` 在隔离模式下使用实例认证根，四种官方连接的 XDG、`APPDATA`、`LOCALAPPDATA` 和临时目录按实例设置。区域设置仅使用为该实例声明的 `LANG` 和 `LC_ALL`。Windows 另提供系统定位的 `SystemRoot`、`ComSpec` 与固定的 `PATHEXT=.EXE`。宿主 API Key、Git / SSH、代理及其他实例环境均排除在白名单外。同账户进程仍能按该账户的文件系统权限访问已知路径。[子进程环境](../../internal/platform/agentenv/prepare.go) · [Windows 系统变量](../../internal/platform/agentenv/platform_windows.go)

隔离模式按需创建 `<config>/platform/v2/auth/<driver>/<id>/` 并核验认证子树的目录和已知凭据文件元数据，保留已有登录资料。Linux 和 macOS 要求认证子树目录归当前有效 UID 所有且权限为 `0700`，凭据文件须同属该 UID 且无组或其他权限。Linux 的 POSIX ACL 有效掩码体现于组权限位，macOS 额外检查扩展 ACL 并拒绝授予访问的条目。Windows 核验当前用户 SID 所有权。目录的受保护 DACL 只含授予该 SID 完全访问的一条规则，由子文件和子目录继承。凭据文件的 DACL 也只允许该 SID 获权。[Unix 权限](../../internal/platform/agentenv/platform_unix.go) · [macOS 扩展 ACL](../../internal/platform/agentenv/acl_darwin.go) · [Windows DACL](../../internal/platform/agentenv/platform_windows.go)

隔离模式为 Codex 设置 `CODEX_HOME`，为 Claude Code 设置 `CLAUDE_CONFIG_DIR`，为 ACP 的 `kimi-code` 实例设置 `KIMI_CODE_HOME`，各自指向实例认证根。Codex 的固定 `-c` 参数请求 `cli_auth_credentials_store="file"`。Kimi Code 的固定子命令为 `acp`，环境另设置 `KIMI_CODE_NO_AUTO_UPDATE=1`。ACP 缺少已验证映射时在启动前返回 `config_error`。临时模式在任何目录访问前拒绝官方实例装配。[认证入口](../../internal/platform/agentenv/prepare.go) · [Kimi Code 实例配置](configuration.md#kimi-code-acp-实例)

**四种官方程序的本机登录。** `auth_mode=local` 要求核验本平台锁定版本的最终原生文件 SHA-256。官方程序访问自己的配置范围和必要的系统钥匙串。Codex 使用 `CODEX_HOME`，Claude Code 使用官方默认配置或 `CLAUDE_CONFIG_DIR`，Kimi Code 使用 `KIMI_CODE_HOME`，Antigravity CLI 使用系统钥匙串和用户的 `.gemini` 目录。程序需要通过用户主目录发现配置时，宿主只按该产品的映射设置主目录。临时目录等仍按实例放在 `<config>/platform/v2/auth/local/<driver>/<id>/` 下。宿主不复制令牌、不代登录、不修改官方设置。检测到工作区、上层目录或关联主检出的常见规则、`.env`、`.mcp.json` 或产品配置入口时，宿主记录警告。本机常规定制也可能触发警告。程序身份、认证范围和强制策略仍须通过核验。[产品与目录](../../internal/platform/agentenv/local.go) · [原生文件摘要](../../internal/platform/agentenv/release.go) · [本机策略](../../internal/platform/agentenv/local_policy.go)

Windows 上使用本机 Codex 登录时，八个运行子目录的 DACL 可额外包含一条授予**本机** `CodexSandboxUsers` 组的可继承读取和执行权限。范围仅限 `xdg-config`、`xdg-data`、`xdg-cache`、`xdg-state`、`xdg-runtime`、`appdata`、`localappdata` 和 `tmp`。这一例外不适用于实例根、凭据或隔离登录，宿主不主动放宽 ACL。[运行目录清单](../../internal/platform/agentenv/prepare.go) · [DACL 校验](../../internal/platform/agentenv/platform_windows.go)

Kimi Code 本机登录还将经核验的服务区域纳入登录作用域。Core 以此核对已有会话，驱动在启动 ACP 进程前复核实际装配的作用域。区域变更或无法确认原区域时拒绝续接，保留历史可读。

在 Windows 上，使用主目录查找配置时，宿主核对系统提供的当前用户目录（[`FOLDERID_Profile`](https://learn.microsoft.com/en-us/windows/win32/shell/knownfolderid)）。只有这一层允许由 `SYSTEM` 或当前用户持有。产品认证目录和文件仍要求当前用户所有，所有检查保留重定向和非可信写权限限制。[Windows 目录检查](../../internal/platform/agentenv/platform_windows.go)

Windows 本机登录使用裸名时，先在清洗后的 `PATH` 中定位原生程序。找不到时，Codex 按 `PATH` 前缀及 `%APPDATA%\npm` 查询 [npm 平台包](https://github.com/openai/codex/blob/rust-v0.177.4/codex-cli/bin/codex.js#L74-L89) 的嵌套或提升安装目录。Antigravity CLI 只在 `%LOCALAPPDATA%\agy\bin` 补查 `agy.exe` 和 `antigravity.exe`。列出安装版本时还会检查受支持的固定安装目录和已注册的桌面应用，区分纯图形界面与随附的 CLI。检查与启动共用[程序定位](../../internal/platform/agentenv/executable.go)，不执行包装脚本，不把额外目录加入子进程的 `PATH`，不替换显式路径。选定文件未通过来源与最低版本校验时停止。

[本机设置初检](../../internal/platform/agentenv/official_setup.go)仅接受 Codex 和 Antigravity 的默认程序。已知工作区只用来排除不安全位置。[工作区清单](../../internal/core/inspection_lifecycle.go)略过已不存在且没有活动轮次的缓存目录，保留活动路径、重定向和权限异常的核验。程序未通过摘要核验时，配置状态为 `unchecked`。核验通过后按默认完全授权检查本机配置与策略文件。发起对话时按所选模式复核。用户点“检查本机”后才发起初检。Windows 上核对版本时可能在隔离目录运行[已验签程序](../../internal/platform/agentenv/inspection.go)的 `--version`。初检不请求模型服务或读取登录凭据。`compatible` 仅表示初检范围内未发现冲突，不能确认项目准入、登录状态或模型权限。

同产品的本机实例可能共用账号、配置和历史。宿主以产品、锁定版本、登录方式及规范化认证范围生成私有摘要，核对续接、交接目标及子任务的绑定。本机 Codex 还纳入服务商和端点，避免切换服务后误续接。摘要不能确认当前登录者。切换版本、登录方式或认证目录后不得冒用原会话。冷读历史使用已提交记录，无需访问官方程序或账号。[后端装配](../../internal/core/driver_registry.go) · [认证范围与会话检查](../../internal/core/tree_driver_rules.go)

### 受管子进程启动与回收

`StartTracked(cmd)` 建立 Job 或进程组归属。`StartInteractive(cmd)` 复用该启动路径，创建并持有三组 stdio 管道，向调用方交付父端 `Stdin`、`Stdout` 和 `Stderr`。受管命令须留空 `cmd.Cancel`，交互式命令的三个 stdio 字段也须留空。调用方可分别读取 stdout 和 stderr 至 EOF 或收尾截止。`Done()` 通知根退出，`WaitContext` 返回根进程的真实退出状态和命令错误，等待者自己的超时只结束本次等待。根自然退出也会触发后代回收。Windows 上的 [stdio MCP](../../internal/mcp/stdio.go) 使用受管 Job，管道仍由 MCP 客户端持有。Native Shell 和其他平台的 stdio MCP 使用普通 `Start`。[受管启动](../../internal/platform/proctree/managed.go) · [交互管道](../../internal/platform/proctree/interactive.go) · [进程等待](../../internal/platform/proctree/process.go)

Windows 以挂起状态启动根进程，绑定启用 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object 后才恢复主线程。绑定或恢复失败时，启动方终止并回收根进程。绑定成功后，内核在最后一个 Job 句柄关闭时终止 Job 内仍存活的进程。[Windows Job Object](../../internal/platform/proctree/tracked_windows.go)

Unix 用 `Setpgid` 建立独立进程组。Linux 用 `waitid(WNOWAIT)`，macOS 用 `kqueue` 的 `NOTE_EXIT` 观察根退出。回收器保留组长身份到最后一次组信号，再由唯一等待者回收根进程，此后只用 `kill(-pgid, 0)` 探测原组。[Unix 进程组](../../internal/platform/proctree/process_unix.go)

`ShutdownContext(cleanup)` 先关闭交互进程的 stdin，让子进程收到 EOF 后有机会写完尾部输出。对未由回收层托管 stdin 的命令，Unix 向原进程组发送 `SIGTERM`，Windows 直接强停。将宽限开始时刻记为 `now`，宽限按 `min(250ms, max(0, D-now)/2)` 计算，随实时截止 `D` 收紧。宽限结束后用 `TerminateJobObject` 或组 `SIGKILL` 强停仍待回收的进程。`TerminateContext(cleanup)` 可跳过宽限，两种关闭调用共享同一次回收结果。到 `D` 时按已有证据返回，回收器仍会发起必要且安全的强停。[共享收尾](../../internal/platform/proctree/managed.go)

| `Termination.Scope` | 截止 `D` 内取得的退出证据 |
| --- | --- |
| `Tree` (`tree`) | Windows 的 Job 报告 `ActiveProcesses == 0`，且通过已持有的成员句柄确认相应进程均已退出。Unix 在根进程回收后探测到 `kill(-pgid, 0)` 返回 `ESRCH`。 |
| `RootOnly` (`root_only`) | 仅确认根进程退出。 |
| `Unconfirmed` (`unconfirmed`) | 根退出和整树退出均缺少确认。 |

`RootOnly` 和 `Unconfirmed` 附带确认失败的原因。整树退出可早于输出排空，`Tree` 也可能带有排空超时错误。截止错误可用 `errors.Is(err, context.DeadlineExceeded)` 识别。[结果取证](../../internal/platform/proctree/managed.go)

Core 的生命周期上下文和调度调用上下文通过 `WithTeardownContextSource` 携带实时收尾截止。取消、到期或关停以首次有效触发时刻加 3 秒设定 `D`。到期按预定时刻起算，后续截止只能收紧。交互进程持有者可调用 `ShutdownOnCancel(work)`，在工作取消时开始回收并解除阻塞 I/O，随后在 `Handle.Close(cleanup)` 汇合结果。宽限、整树确认、输出排空、终态补写和租约释放共用这个截止。进程层在没有上游截止时使用本地 2 秒预算。[Core 生命周期](../../internal/core/core.go) · [调度调用](../../internal/core/scheduler.go) · [轮次句柄收尾](../../internal/core/scheduler_turn.go)

### Codex app-server 驱动

Core 支持以 `codex` 执行持久化 `agent` 根轮和子任务。完整模型引用按第一个 `/` 分开，前缀选择官方实例，其余作为发给 app-server 的模型名。Codex 声明 `StrictPlan=false`、`NeedsApprovalBridge=true` 和 `HostTasks=true`。有效权限须包含 `FileWrite | Shell | MCP`，允许委派时再含 `Task`。`plan`、`explore` 和只读权限上限返回 `strict_plan_unsupported`，关闭 MCP 等导致的权限缺位返回 `permission_unsupported`。缺少审批桥返回 `approval_unavailable`。这些检查在装配前完成。[实例配置](configuration.md#官方-agent-实例) · [Driver 能力](../../internal/driver/codex/driver.go) · [根轮准入](../../internal/core/selection.go) · [子节点准入](../../internal/core/tree_tasks.go)

[`agentenv.PrepareContext`](../../internal/platform/agentenv/prepare.go) 在访问认证目录或探测版本前拒绝临时模式，为持久化实例设置 `CODEX_HOME`，并核验 `auth.json`、`.credentials.json` 等入口的文件元数据。隔离模式默认支持 `codex-cli 0.171.0`，若程序已通过来源与兼容版本校验也支持不低于 `0.171.0` 的新版。本机登录支持已知发行摘要，在 Windows 上还可通过官方 Authenticode 签名、控制台原生程序身份与最低版本门禁（`>= 0.171.0`）识别新版独立、npm 及已注册 Store 桌面包随附 `codex.exe`。Core 在装配时重新核对认证范围，要求同一程序的 `--version`、握手版本及官方线程版本满足最低兼容版本且前后一致。

升级程序时分开核对协议和运行行为。[协议检查](../../scripts/check_codex_protocol.py)用官方导出的定义对照[收发契约](../../protocol/codex-contract.json)，允许无关的扩展信息，检查请求归属、发送方必填项、审批和工具响应。[群星回放与本地联调](../../internal/core/codex_workflow_loopback_test.go)分别使用脱敏报文和真实 app-server，验证读取需求、发布初始产物、执行依赖节点和结束流程。本地联调用回环地址模拟模型，不使用登录账户。参见[升级核对步骤](../release.md#checking-a-codex-upgrade)。

本机模式在启动时限内检查机器配置、用户配置及相应的执行规则，不用命令行参数覆盖登录存储。启动 app-server 前检查管理策略。Unix 检查系统要求文件，macOS 还检查托管偏好，Windows 使用 `RequirementsPath` 或系统默认要求文件。策略须与所选凭据存储一致，冲突或无法核实时拒绝启动。[版本与策略探测](../../internal/platform/agentenv/codex.go) · [Windows 策略来源](../../internal/platform/agentenv/codex_policy_windows.go)

Codex 本机登录按[系统和用户配置的加载顺序](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/config/src/loader/mod.rs#L260-L291)核对[凭据存储方式](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/config/src/types.rs#L128-L138)。机器配置目录在 Windows 上位于系统 ProgramData 下的 `OpenAI/Codex`，在 Linux 和 macOS 上为 `/etc/codex`。`RequirementsPath` 只改变要求文件的位置。由于 Codex [独立加载各配置层的执行规则](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/core/src/exec_policy.rs#L715-L740)，本机模式也会检查机器配置目录下的 `rules/*.rules`。

`StartInteractive` 托管 `app-server --listen stdio://`，stdio 每行一个省略 `jsonrpc` 的 JSON-RPC 消息。本机登录、隔离登录和自动选模都由官方程序按常规方式解析配置。程序忽略的旧键或新增的展示字段可保留。StarsCode 不改写用户文件，也不重启进程尝试另一套参数。`initialize` 携带 StarsCode 版本及 `experimentalApi=true`，让 Driver 收到 `additionalPermissions` 等审批字段以核验授权范围。版本探测、握手和线程绑定共用 10 秒启动等待，受 Core 关停打断。[启动与握手](../../internal/driver/codex/driver.go) · [stdio 传输](../../internal/driver/codex/rpc.go)

新建、续接、隔离路由及模型、账户和配额查询共用握手校验。`initialize` 的结果须为对象，拒绝重复键及 `userAgent`、`codexHome` 的大小写别名，忽略无关扩展字段。Driver 在 `userAgent` 的首个 `/` 处分隔产品名和版本。产品名非空，只允许在内部使用普通空格，不能含括号、控制字符或其他空白。版本从 `/` 后紧接的字符读到首个 ASCII 空格或结尾，不从后面的说明中找版本。版本须非空，与所选 CLI 的完整版本精确一致且满足兼容要求。`codexHome` 须为与本次启动的认证目录相同的绝对路径。全部通过后才发送无 ID 的 `initialized`。

各入口均通过 `config/read` 核验 `cli_auth_credentials_store` 与装配时的选择一致。隔离登录固定为 `file`，本机登录支持 `file`、`keyring` 或 `auto`。另核验 `mcp_oauth_credentials_store` 固定为 `file`，以及 `project_doc_max_bytes=0`、`agents.enabled=false`、`features.multi_agent_v2=false`。自动选模关闭交互开关，其他入口的 MCP 审批与普通 `agent` 提问分别要求 `features.tool_call_mcp_elicitation=true` 和 `features.default_mode_request_user_input=true`。`configRequirements/read` 复核托管的凭据、审批、沙箱和功能约束。[有效配置核验](../../internal/driver/codex/driver.go)

Driver 用 `experimentalFeature/list` 核对所需功能的实际开关。新建或恢复线程后，在注入规则和发送问题前按 `threadId` 复核。仅在配置中回显命令行参数不足以证明功能生效。自动选模还要求关闭工具、使用空执行环境和临时线程。如果配置摘要省略工具开关，须由开关的生效来源和对应的会话配置层共同确认禁用。`config_tools` 由支持它的版本报告，选模时须关闭。[功能核验](../../internal/driver/codex/config_features.go) · [隔离选模](../../internal/driver/codex/route.go)

[配置诊断](../../internal/driver/codex/config_warning.go)区分显式回退到默认设置、生效值冲突和缺少核验依据。检测到默认配置回退即停止。自动选模允许无指定线程或属于当前线程的普通 `warning` 通知。它们不能替代上述校验，也不能证明投递或完成。官方引导阶段不一定上报所有回退，未收到警告也不能证明配置已生效。诊断不保留配置层正文、警告原文或标准错误输出。

本机登录使用 Codex 实际生效的服务商，自定义服务商须沿用官方认证。用户的插件与应用声明可保留，受管进程关闭钩子以及插件、应用自动接入。对话时已有的 MCP 和通知集成可能联网或执行本机程序，目录查询还会关闭 MCP、通知和分析。检测到本地钩子或执行规则入口时，宿主记录警告。Driver 核对有效配置、[托管要求](https://github.com/openai/codex/blob/rust-v0.177.4/codex-rs/app-server-protocol/schema/typescript/v2/ConfigRequirements.ts#L18-L35)和线程返回的服务商。0.177.4 还核对 `allowLocal` 与 `allowedModelProviders`。Windows 本机登录使用 `workspace-write` 时，还须由 `windowsSandbox/readiness` 确认沙箱就绪。

`thread/start` 和 `thread/resume` 按本次权限请求审批与沙箱，审批人指定为 `user`。完全授权请求 `never` 和 `danger-full-access`，回包须为 `dangerFullAccess`。按需审批请求 `untrusted` 和 `workspace-write`，核对 `workspaceWrite`、`networkAccess=false` 和两项临时目录排除开关均为 `true`，可写根只允许已核验的工作区。Driver 同时核验托管策略、线程回包与当轮设置变更。当前线程明确报告的模型、服务商或权限与绑定不符时停止，不改写用户配置。[策略选择](../../internal/platform/agentenv/codex_policy.go) · [线程与沙箱核验](../../internal/driver/codex/driver.go)

每个 Codex 节点绑定独立的官方线程，要求线程空闲、持久化、`parentThreadId` 为空且工作区和模型匹配。Core 单独分配树 ID，在 `run.started.selection.backend_ref` 保存根线程 UUID。续轮使用原 UUID 调用 `thread/resume` 并设置 `excludeTurns=true`。[核心运行记录](../../internal/core/turn.go)

本机登录下，`thread/start` 和 `thread/resume` 都显式提交已核验的 `modelProvider` 与完整的原始 `model`。Codex 会将单独指定服务商视为覆盖模型设置，可能选用本机默认值。将两者一起提交可在同一线程恢复 StarsCode 的原绑定，即使此前恢复失败或其他客户端改过线程模型。续接不指定工作区和工具列表，仍核验返回的模型、服务商、线程版本和工作区。已选择的推理强度随 `turn/start` 发送。隔离登录续接沿用官方持久化的模型并核验回包。

普通根线程首次注册时，动态工具定义与校验摘要使用同一语言和有序 JSON。手动切换语言或切回原会话时，[续接校验](../../internal/driver/codex/resume.go)沿用首次注册的语言和摘要，只刷新当轮可注入的说明，不重新注册工具或另开线程。交接切回时，若收到当前线程的 `thread/reverted` 等历史变更通知，原末轮证明失效。已签收的交接保留签收记录，历史另记为未核实。已开始投递但尚未签收的尝试仍按投递证据结算，不自动重发。

起始事件提交且调用持槽运行后，Driver 先在空闲线程上调用 `thread/inject_items`。非空规则包以 `driver_input/prepared` 开始，注入的 `developer` 消息声明规则只适用于紧随的一轮并取代此前 StarsCode 规则，正文逐字节使用当前规则文本。收到成功结果 `{}` 后，Core 核对运行、任务、起始序号和 SHA-256 并提交 `rules.applied`，确认后才调用 `turn/start`。`start_seq` 指向该节点当次的 `run.started` 或 `task_start`。空包注入清空声明并记录 `driver_input/empty`，收到 `{}` 后启动推理。注入结果或必要回执无法确认时结束本轮。官方线程保存已注入正文，Core 记录规则摘要和回执。[规则注入](../../internal/driver/codex/turn.go) · [规则回执](database.md#v2-树事件日志)

stdio 按请求方向和 ID 关联消息，区分整数与字符串 ID，stderr 单独排空。早于 `turn/start` 响应的服务端请求和待投影通知合计暂存至多 256 条、2 MiB，计入 ID、方法和参数。绑定确认后按序处理，通知按 `threadId`、`turnId` 与 `itemId` 归属。正文、推理摘要、工具起止与进度、用量映射为 `delta`、`thinking`、`tool_start`、`tool_progress`、`tool_end` 和 `usage`。工具输出增量只生成进度信号。对暂未标明阶段的普通主任务消息，先通过 `message_preview` 显示临时片段。阶段明确后清空预览，`commentary` 进入 `thinking`，最终回答进入 `delta`。完成项只补发未提交的正文或摘要。Core 在绑定官方实例与 UUID 的节点上累计用量增量，续接时仅用该线程已提交的累计值作为 `PriorUsage`。续接或注入规则时收到的旧线程用量仅更新基线。按累计值的正向变化提交用量，最后一次请求的窗口读数单独形成 `context_usage`。普通 RPC 行上限为 1 MiB，文本按 UTF-8 边界切成至多 32 KiB 的片段。SQLite 单条事件的 JSON 载荷至多 256 KiB，普通 IPC JSON 载荷至多 1 MiB。[轮次绑定](../../internal/driver/codex/turn.go) · [通知投影](../../internal/driver/codex/events.go) · [树事件投影](../../internal/core/tree.go)

Codex 的 `turn/start` 按输入顺序传入本轮 `localImage` 文件。Driver 读取获准的原件，核对每张图片的格式、长度和摘要，写入本轮专用目录。取消时先关闭仍可能读取它们的传输，再清理临时文件。[图片引用](../../internal/driver/codex/images.go)

#### Codex 原生审批与提问

Driver 先核对当前官方线程、已确认的活动轮及所需权限和操作归属，再通过 Core 的 `Approve`、`Ask` 或 `AskGroup` 登记待项。普通审批请求会在登记前检查重复键和所用关键字段的大小写，避免后一个值覆盖已声明的操作目标。无关的新增说明字段不参与授权。每个原生请求保留原始 RPC ID 和类型用于回包，同一命令项可凭不同 `approvalId` 分别审批。审批摘要限制为 4 KiB，只含动作与受限目标。[请求校验与回包](../../internal/driver/codex/requests.go) · [交互账本](#core-人工交互)

| 锁定版 `ServerRequest` 方法（10 种） | 处理 |
| --- | --- |
| `item/commandExecution/requestApproval` | `approval`（`Shell`）。本机 `command` 和 `writeStdin` 须关联活动命令项，工作目录须在工作区内，`writeStdin` 还须匹配原终端。拒绝 `humanCommand`、网络审批及实际追加权限。`availableDecisions` 须提供 `accept` 和至少一种一次性拒绝决定。`allow` 回 `accept`，`deny` 优先回 `decline`，仅提供 `cancel` 作为拒绝决定时回 `cancel`，后端以 `interrupted` 结束该轮。 |
| `item/fileChange/requestApproval` | `approval`（`FileWrite`）。须匹配同线程、同轮、同 `itemId` 的活动文件变更项。摘要取操作类型、工作区内路径和移动目的地。缺少可靠目标、目标越界或发生漂移，或请求含非空 `grantRoot` 时拒绝。`allow` 回 `accept`，`deny` 回 `decline`。 |
| `mcpServer/elicitation/request` | `approval`（`MCP`）。只接收归属当前线程和轮次的空表单，要求 `_meta.codex_approval_kind="mcp_tool_call"`，`_meta.codex_requires_user_input` 省略或为 `false`，且服务、工具和环境能唯一匹配活动 MCP 工具项。含字段表单、URL/OAuth 等请求拒绝。回包的 `action` 为 `accept` 或 `decline`，`content` 与 `_meta` 固定为 `null`。 |
| `item/tool/requestUserInput` | `question`。先整组校验 1–3 道普通非秘密题、唯一非空题号、最多 4 KiB 的题面和至多 12 个选项，选项标签和说明各限 512 B。带选项时 `isOther` 须为布尔值，`false` 表示仅能点选，`true` 允许手输，MCP 审批和依赖安装的保留题号拒绝。单题调用 `Ask`，多题只调用一次 `AskGroup`，答齐后按原题号一次性返回 `{"answers":{"<id>":{"answers":["<原文>"]}}}`。选项标签和答案原样传递，答案限 8 KiB。异步提问的消息项不登记待项。 |
| `item/permissions/requestApproval` | 请求权限的最小作用域是整轮。对归属已确认轮次的请求回 `{"permissions":{},"scope":"turn"}`，无需入账，权限增量为零。 |
| `item/tool/call` | 接收已注册的宿主工具调用，按该次请求的 ID 回包。[Codex 宿主子任务](#codex-宿主子任务) |
| `account/chatgptAuthTokens/refresh`、`attestation/generate`、`applyPatchApproval`、`execCommandApproval` | 不支持的方法及未知方法均回关联原 ID 的 `-32601` RPC 错误，轮次失败并受管回收，零待项。 |

人工批准只授权本次操作。MCP 桥接信任用户自行配置的服务，锁定版本的线协议无法区分 Codex 内核与第三方 MCP 服务发出的同形空表单。错属、越权以及握手、线程绑定或注入期间的意外请求均不入账。Driver 对非法文件和 MCP 审批回 `decline`，对非法命令审批仅在对端提供 `decline` 时回该决定，否则回 `-32602`。非法提问回 `-32602`，提前请求整轮权限仍回空授权。在活动轮内，拒答前先固定失败原因。[协议拒答](../../internal/driver/codex/rpc.go) · [审批目标核验](../../internal/driver/codex/requests.go)

同轮审批、提问与宿主工具请求按到达顺序交给同一个可取消的工作协程执行同步回调。读循环持续处理通知、撤单、轮次终态和协议错误，并监听 EOF 与受管进程退出。待处理请求与暂存的投影事件各限 256 条、2 MiB，溢出导致轮次失败。等待人工应答或子任务期间，通知仍用于更新请求归属和目标，投影事件在调用重新获槽后按序发布。Driver 在回包前重新核验目标、取消状态和截止时间，并先发布暂存事件。[请求与通知缓冲](../../internal/driver/codex/interaction_loop.go) · [进程退出与管道](../../internal/driver/codex/rpc.go)

等待期间，取消、到期、Core 关停，以及后端以 `serverRequest/resolved` 撤回未决请求、崩溃、断管或提前结束轮次，均会触发收尾并唤醒等待者。`task.cancel_requested` 移除活动待项，已提交的 `interaction.answered` 保留，尚未交付的决定作废。管道写入结果未知时不重发。`turn/completed` 的 `completed`、`failed` 和 `interrupted` 分别表示完成、失败和后端中断。由后端触发的中断记为 `cancelled` 并标记 `backend_interrupted=true`。[等待期收尾](../../internal/driver/codex/interaction_loop.go) · [Core 终态](../../internal/core/scheduler_turn.go)

收尾共用首次有效触发起 3 秒的截止。活动轮 ID 已知且 stdin 可写时，Driver 限时尝试写入一次 `turn/interrupt`，随后调用 `ShutdownContext`，其余情况直接回收。轮次退出与句柄关闭汇合同一次进程树回收，Core 按取得的证据将回收范围、调用错误及排空等回收错误记入根轮的 `run.finished` 或已启动子节点的 `task_end`。截止内无法确认终态时，Core 返回相应错误。[中断与回收](../../internal/driver/codex/driver.go) · [受管子进程](#受管子进程启动与回收)

#### Codex 宿主子任务

新建 Codex 线程时，Driver 通过 `thread/start.dynamicTools` 按实际授权注册宿主工具。普通任务有分派权时注册 `task`、`list_models` 和 `task_batch`，工作流恒星用 `task` 监督图。已核实的普通根、角色根和恒星还可注册 [`task_notebook`](tools.md#任务记录)。普通根轮另可分别注册 `generate_image` 和 `recall_context`，即使没有 `Task` 权限也可使用。`thread/resume` 省略工具列表，沿用原 UUID 的[注册记录](database.md#轮次绑定与规则记录)。未注册的工具不会在续接时补入，失去原工具所需权限时拒绝续接。[动态工具注册](../../internal/driver/codex/driver.go) · [续接准入](../../internal/core/session_binding.go)

Driver 只受理已确认线程和轮次内、当次已注册且有权执行的 `item/tool/call`。`callId` 须匹配已收到 `item/started` 的活动 `dynamicToolCall` 项且当轮唯一，`namespace` 只接受省略或 `null`。`supportedResultFormat` 可省略，传入时只接受 `"structuredContent"`。Driver 忽略不参与执行的外层扩展字段，不从中读取身份、权限或参数。重复键、关键字段的大小写变体及归属冲突会导致协议错误（`protocol_invalid`）。工具另行校验 `arguments`，参数错误通过工具回包说明。工作流 `task` 已在 `item/started` 中声明参数时，调用须与原声明一致，删去验收项或简报也会被拒绝。Driver 用 `success` 和 `contentItems` 中的 `inputText` 回包，收到完整回显才签收。`task_batch` 还核验活动工具项和 RPC 的参数指纹，在按需审批时逐项请求同意。普通 `task` 可按[队首规则](#core-执行槽调度)合并分派。`list_models` 与 `recall_context` 在原调用内只读查询，`task_notebook` 和 `generate_image` 各有独立的根轮回调。每个请求保留自己的 RPC ID、活动工具项和接收时间，整批结算后按原顺序回包。[请求校验与派发](../../internal/driver/codex/tasks.go)

新 Codex 子节点先以 `task.admitted` 提交宿主 `task_id`、父边、选择与预算。子节点获槽并绑定工作区后，Core 打开并核验独立官方线程，在 `driver.event` 的 `task_start` 载荷中提交官方 UUID、当次 `admission_seq`、实际选择与规则摘要，同时将该调用投影为 `running`。此后才投递规则和启动推理。原父节点用宿主 `task_id` 续接同一子节点时，Core 核验节点空闲且实例、模型、角色和官方 UUID 均与已提交绑定一致，再按该 UUID 续接。首次准入后缺少已确认 UUID 的节点会拒绝续接。[子任务启动与绑定](../../internal/core/task_backends.go) · [子任务投影](../../internal/core/tree_scheduler.go)

`serverRequest/resolved` 只在匹配本线程尚未交付的工具请求时视为撤单，已确认写完的回包仍有效。关联撤单、动态工具项在回包前提前结束、轮次提前结束或后端断开时，Driver 结束未决调用，Core 级联收尾活动后代。若父调用由后端中断，孙节点的终态补写至多用到该父调用的收尾截止，即使更上层祖先仍有收尾时间。[撤单与提前结束](../../internal/driver/codex/interaction_loop.go) · [子任务收尾](../../internal/core/scheduler_turn.go)

### Claude Code 官方 CLI 驱动

Core 支持用 `claude` 执行持久化 `agent` 根轮和子任务。Driver 声明 `StrictPlan=false`、`NeedsApprovalBridge=true`、`HostTasks=true`、`NativeResume=true` 和 `SupportsHandoff=true`。有效权限须为 `FileWrite | Shell | MCP`，具备委派能力时再含 `Task`。`plan`、`explore` 和只读权限上限返回 `strict_plan_unsupported`，缺少所需工具权限返回 `permission_unsupported`，缺少人工交互桥返回 `approval_unavailable`。[Driver 能力](../../internal/driver/claude/driver.go) · [根轮准入](../../internal/core/selection.go) · [子节点准入](../../internal/core/tree_tasks.go)

每次调用在已核验工作区直接启动受管进程，使用按登录方式构造的最小白名单环境。隔离模式将 `CLAUDE_CONFIG_DIR` 设为 `<config>/platform/v2/auth/claude/<id>/`，装配核验已有的 `.credentials.json`、`.claude.json` 和 `settings.json` 的文件元数据。`--ephemeral` 在访问认证目录或探测程序前以 `config_error` 拒绝。Driver 以同一程序和环境执行 `claude --version`，核验其满足最低兼容版本（`>= 2.1.332`）并与本次启动解析出的已验证版本一致，探测失败返回 `config_error`。探测、握手、会话绑定和权限核验共用 10 秒启动窗口。[环境与认证隔离](#官方实例环境与认证隔离) · [版本探测](../../internal/driver/claude/process.go) · [实例配置](configuration.md#claude-code-实例)

Driver 通过 `StartInteractive` 启动 `-p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --replay-user-messages`，按行交换 UTF-8 JSON，普通单行上限为 1 MiB，stderr 单独排空。它使用 `--setting-sources=` 和 `--strict-mcp-config`，通过 `--permission-mode` 指定 `bypassPermissions`（完全授权）或 `default`（按需审批），保留 `--permission-prompt-tool stdio` 接收实际的交互请求。`--tools` 和 `--disallowedTools` 限定工具清单，`--model` 接收完整模型引用的首个 `/` 之后的模型名。[启动参数](../../internal/driver/claude/driver.go) · [流式传输](../../internal/driver/claude/process.go)

新建时由 Driver 分配 UUID，以 `--session-id=<UUID>` 创建独立的官方会话。续接用 `--resume=<UUID>` 绑定已提交的会话。Driver 核验 `initialize` 回应中的 `claude_code_version`，通过 `SessionStart` 回调核对会话 UUID、已核验工作区及 `startup` 或 `resume` 来源，再核验有效权限规则。Core 将该 UUID 写入 `run.started.selection.backend_ref` 或子节点 `task_start` 的 `selection.backend_ref`。根轮按宿主树 ID 续接，子节点按宿主 `task_id` 续接，两者均沿用已绑定的实例、模型与工具权限。[会话绑定](../../internal/driver/claude/protocol.go) · [根轮记录](../../internal/core/turn.go) · [子节点绑定](../../internal/core/task_backends.go)

每次新建或续接均通过 `initialize.appendSystemPrompt` 传入当前规则正文，并设置 `systemPromptSnapshot=false`。空包也显式传空字符串并记录 `driver_input/empty`。非空包的起始记录为 `driver_input/prepared`，调用进入 `running` 后，Core 确认与该次起始事件和 SHA-256 匹配的 `rules.applied`，Driver 才发送用户消息。初始化、绑定或必要回执失败会终止本轮，无省略规则的重试路径。交接轮另须确认当前用户消息的回显并提交 `handoff.applied`。[初始化与规则入口](../../internal/driver/claude/protocol.go) · [回执顺序](../../internal/driver/claude/turn.go) · [根轮交接](#根轮交接与后端切换)

Driver 按会话和当前用户消息归属处理 `stream_event`、`assistant`、`user` 和 `result`。续接与交接须先收到本轮的用户消息回显。正文片段投影为 `delta`，完整消息校验已输出的前缀并补发剩余正文。归属明确的工具调用和结果投影为 `tool_start` 与 `tool_end`。用量取自 `result.usage`，按已绑定的官方会话累计。上下文读数与限流通知分别投影为 `context_usage` 和 `notification`。`result` 须显式提供 `is_error`。有效的官方中断结果由 Core 结算为 `cancelled`，并记录 `backend_interrupted=true`。[帧归属](../../internal/driver/claude/process.go) · [事件投影](../../internal/driver/claude/projection.go) · [终态与用量记录](database.md#任务树准入与重放)

[Claude Code 状态通知](../../internal/driver/claude/notices.go)只作相应的状态处理。`auth_status` 不能证明登录成功，也不能确认用户消息、审批或终态。当前会话发生 `conversation_reset` 时停止使用原绑定，不自动接到新会话。`tool_deferred` 或有效的 `deferred_tool_use` 表示工具调用已推迟，普通轮次与自动选模均不据此确认成功。

Claude Code 仅为[已授权的图片输入](../../internal/driver/claude/images.go)扩展用户消息行预算。图文回显按会话、消息 UUID、正文和有序图片元数据核对。回显中的图片只保留 MIME、长度和摘要用于比对。历史消息不能替代本轮回显。[回显校验](../../internal/driver/claude/replay.go)

Claude Code 报告 `system/model_refusal_fallback` 时，驱动按当前轮次和会话核对归属，忽略历史回放与其他会话的通知。同一轮每个作用范围至多投影一次 `model_fallback`。`session` 表示官方主会话发生过回退，`local` 表示局部回复发生过回退。StarsCode 保留[官方回退策略](https://code.claude.com/docs/en/model-config#automatic-model-fallback)，不额外发起请求。续轮仍以原 UUID、原模型及已选强度启动。回退提示不会进入回复正文、用量或工作流产物。[Claude 驱动](../../internal/driver/claude/driver.go)

#### Claude 原生审批与提问

Driver 用 `list_permission_rules` 核验有效规则，拒绝额外的工作区目录或缺失的委派禁用规则。`default` 下还拒绝生效的预授权 `allow`。轮次内核验 `system/init` 报告的工具和 MCP 服务，拒绝权限模式漂移。只有当前会话中归属明确的 `can_use_tool` 请求才可进入桥接，工具名、`tool_use_id` 和输入指纹须匹配活动调用，非法或越权请求不登记待项。[权限策略](../../internal/driver/claude/policy.go) · [请求校验](../../internal/driver/claude/requests.go)

| 工具 | Core 桥接 |
| --- | --- |
| `Bash`、Windows 的 `PowerShell` | 官方审批请求映射为 `approval`（`Shell`）。`run_in_background` 和 `dangerouslyDisableSandbox` 须省略或为 `false`。摘要只标识动作与工作区。 |
| `Write`、`Edit`、`NotebookEdit`、`Read`、`Glob`、`Grep` | 官方审批请求映射为 `approval`。修改类工具需要 `FileWrite`，读取与搜索无需效果位。审批目标及解析后的路径必须在工作区内，回包前复核目标。 |
| `AskUserQuestion` | 一组 1–4 道题，`multiSelect` 为布尔值，`true` 表示多选，每题 2–4 个选项。Driver 整组校验后按题数调用一次 `Ask` 或 `AskGroup`，答齐后在 `updatedInput` 中一次回传原始 `questions` 和按题面索引的 `answers`。每个答案最多 8 KiB。 |
| `mcp__starscode__task`、`mcp__starscode__list_models`、`mcp__starscode__task_batch`、`mcp__starscode__generate_image`、`mcp__starscode__recall_context`、`mcp__starscode__task_notebook` | 按[实际注册集](#claude-宿主子任务)核验。前三项要求 `Task`，绘图、查回和任务记录分别授权。CLI 请求 `can_use_tool` 时按对应调用处理审批，单次授权不能用于其他工具。 |

Core 通过统一账本的 `Approve`、`Ask` 和 `AskGroup` 登记人工待项。审批的 `allow` 回 `behavior: "allow"` 和原始 `updatedInput`，`deny` 回 `behavior: "deny"`。放行仅对当前工具调用生效，回包省略 `updatedPermissions`，权限不持久化。[应答回包](../../internal/driver/claude/interaction_loop.go) · [Core 人工交互](#core-人工交互)

**原生 Windows 安全边界**。实际收到的审批只授权当次工具调用。完全授权下官方程序可能直接执行操作。Shell 命令以当前操作系统用户的权限运行。原生 Windows 侧无操作系统级文件系统或网络沙箱隔离。[Windows 工具注册](../../internal/driver/claude/policy.go) · [单次回包](../../internal/driver/claude/interaction_loop.go)

审批、提问和宿主任务按到达顺序由同一个可取消的工作协程调用 Core。等待期间继续读取撤单、工具状态和轮次终态，暂存需投影的事件。待处理请求和投影缓冲各限 256 条、2 MiB。发起调用重新获槽后，Driver 复核请求归属、目标、取消和截止，再发布暂存事件并回包。排队请求撤回时从队列移除，未决活动请求被撤回、工具提前结束或进程断开时结束活动调用。写入结果不明时不重发。[请求队列与回包](../../internal/driver/claude/interaction_loop.go) · [流式读取](../../internal/driver/claude/process.go)

取消路径在用户帧已开始且写入条件允许时，限时尝试一次 `control_request` 的 `interrupt`，随后调用受管进程的 `ShutdownContext` 回收 Windows Job Object 或 Unix 进程组。版本探测和轮次进程均由 `proctree` 托管。收尾遵循首次触发起的 3 秒截止或更早的上游截止，根轮与已启动子节点分别在 `run.finished` 和 `task_end` 记录回收结果。[中断与关闭](../../internal/driver/claude/turn.go) · [进程回收](../../internal/driver/claude/process.go) · [受管子进程](#受管子进程启动与回收)

#### Claude 宿主子任务

有宿主工具时，Driver 用 `--mcp-config` 和 `initialize.sdkMcpServers` 注册唯一的 SDK MCP 服务 `starscode`，并设置 `MCP_CONNECTION_NONBLOCKING=0`。`tools/list` 只返回实际注册的短名称，工具策略、CLI 实报清单和审批按对应的 `mcp__starscode__` 全名核对。普通任务分派可提供 `task`、`list_models` 和 `task_batch`，工作流恒星使用监督用的 `task`，普通根轮可独立提供 `generate_image` 或 `recall_context`。普通根、角色根和恒星可另提供 [`task_notebook`](tools.md#任务记录)。没有任何宿主工具时禁用 `mcp__*`。内建 `Agent`、`Task`、`Workflow`、`SendMessage` 禁用，用户配置的外部 MCP 服务不装配到此进程。[SDK MCP 注册](../../internal/driver/claude/mcp.go) · [启动与工具策略](../../internal/driver/claude/driver.go) · [实报核验](../../internal/driver/claude/policy.go)

Driver 通过 `mcp_message` 接收服务发现与 `tools/call`。实际分派须通过工具策略核验，并以 `_meta["claudecode/toolUseId"]` 及参数指纹匹配当轮的宿主工具调用。若 CLI 已请求该调用的审批，或有效的 `ask` 规则覆盖该工具，须先完成对应的一次性批准。批量调用在 `can_use_tool` 阶段逐项确认，外层允许仅供同一工具调用取回整组结果。`tools/call` 的参数指纹须与原调用一致，已拒绝的项不会执行。按需审批模式下，即使 CLI 未先发审批，宿主仍逐项确认。目录查询、查回和绘图直接走各自的回调。普通 `task` 可按[队首规则](#core-执行槽调度)合并分派，控制请求 ID、MCP 请求 ID 和审批仍逐项核对。`control_cancel_request` 可移除尚在排队的请求。已交给 Core 的同批请求在各自回包前均属于活动请求，撤回其中一项会结束该父调用。[分派与截止](../../internal/driver/claude/tasks.go) · [撤单与回包](../../internal/driver/claude/interaction_loop.go)

新 Claude 子节点先以 `task.admitted` 记录宿主节点 ID、父边、选择和预算，获槽后打开独立官方会话，在 `task_start` 记录会话 UUID、准入序号和规则摘要。原父节点使用返回的宿主 `task_id` 续接空闲子节点，Core 核验已确认的 UUID、实例、模型、角色和工具权限。尚未记录官方 UUID 的节点拒绝续接，曾注册宿主工具而当轮失去 `Task` 权限时返回 `permission_unsupported`，首次无 `Task` 权限时续接仍无该工具。[准入与续接](../../internal/core/tree_tasks.go) · [子节点启动](../../internal/core/task_backends.go)

Claude 父节点可委派 Native、Codex 或 Claude 子节点。父调用未要求审批时，可在持久化 Core 中用 `worktree: true` 为具备文件修改权限的 Native 子节点申请同级 worktree，仍须满足 Git 根目录和禁止嵌套的要求。分配成功后，结果携带 `worktree_key` 和 `base_commit`。Claude 或 Codex 子节点申请独立 worktree 或继承受管 worktree 时，准入返回 `permission_unsupported`。[工具结果](../../internal/driver/claude/tasks.go) · [Core 任务树准入](#core-任务树准入) · [Core 同级 worktree](#core-同级-worktree)

### ACP 本机程序驱动

`kimi-code` 和 [`local-command`](configuration.md#通用-acp-程序) 复用同一 [Go Driver](../../internal/driver/acp/driver.go)，没有新增 ACP SDK。Kimi Code 保留固定版本、认证目录和权限模式。通用程序由用户信任和维护，不能套用四种官方程序的版本核验和权限策略。

通用程序在实际项目目录执行，按顺序直接传入 `acp_args`，不用 Shell。子进程环境只提供用户主目录、清洗过的 PATH 和允许的系统及区域变量。Windows 从系统已知目录获取当前用户的漫游与本地 AppData。宿主不注入其他实例的密钥。程序本身具有当前系统用户的权限，可以读取本机登录和项目配置。[程序与参数](../../internal/platform/agentenv/acp.go) · [Windows 目录](../../internal/platform/agentenv/platform_windows.go)

Core 的 `acp` Driver 要求持久化 `agent` 轮次和 `FileWrite | Shell | MCP` 权限。`plan` 和 `explore` 返回 `strict_plan_unsupported`，权限掩码不符返回 `permission_unsupported`，缺少审批桥返回 `approval_unavailable`。[Driver 能力](#core-driver-注册与能力) · [根轮准入](../../internal/core/selection.go)

Core 按实例收窄能力。Kimi Code 只支持根轮。`local-command` 可承接无模板的普通子任务，有效权限还可包含 `Task`。只有实际注册宿主分派时，才向本次创建或续接传入专用的 stdio MCP 服务。服务只提供获准的 `task`、`list_models` 和 `task_batch`，校验所属调用和父任务，取消或结束时关闭。其他情况传 `mcpServers: []`。[实例限制](../../internal/core/driver_registry.go) · [任务桥](../../internal/driver/acp/mcp_stdio.go) · [工具与准入](tools.md#acp-工具与审批)

协议基线为稳定 ACP v1（`schema-v1.30.0`）。Driver 经受管 stdio 交换双向 JSON-RPC 2.0 消息，`initialize` 核验 `protocolVersion=1`。Kimi Code 要求原生续接能力。通用程序可只支持新会话，未声明恢复能力时拒绝原生续轮，不自动另开会话重发。用户输入在调用获槽并通过核验后才用 `session/prompt` 发送。续接优先使用 `session/resume`，后端只提供 `session/load` 时排空历史重放，历史更新不投影为本轮输出。`BackendRef` 是 Agent 给出的 opaque 会话 ID，按原样保存，要求 1–4096 字节、有效 UTF-8 且无控制字符。普通续轮沿用同一实例、模型和会话。[协议协商](../../internal/driver/acp/protocol.go) · [绑定与标识校验](../../internal/driver/acp/driver.go) · [会话记录](database.md#v2-树事件日志)

轮内将助手正文、思考和当轮工具状态投影为通用事件。`usage_update` 提供上下文窗口快照，不能精确表示的窗口读数及可选的会话累计费用通过通知显示。计划、可用命令和通知按任务更新。合法的命令列表超过 128 项时清空旧展示，不截取前缀，也不中断轮次。帧大小、内容和累计字节限制仍生效。交接签收须有可归属的非空回答、工具或交互证据，或有效成功终态。仅收到思考、空白或未知内容的占位提示不能签收。ACP 不产生逐轮计费 `usage` 事件。后端独立返回 `stopReason: "cancelled"` 时，Core 将轮次记为 `cancelled` 并写入 `backend_interrupted=true`。若 stdout 在终态前关闭，且本轮已收到更新，Driver 会在原收尾时限内等待 `session/prompt` 行末换行符的写入结果。普通更新不能证明写入成功。确认写入后，Driver 按原序核验已收消息，在回收进程的同时按剩余时限排空已准入的输出队列。提前关闭且缺少终态仍报 `process_exit`，不会重发。Core 在 `Close` 后将实际 `ReclaimScope` 写入 `run.finished.reclaim_scope`。[事件投影](../../internal/driver/acp/projection.go) · [轮次终态](../../internal/driver/acp/turn.go) · [Core 收尾](../../internal/core/scheduler_turn.go)

每条 ACP 消息按编码后的完整 JSON 行计算，包含行末换行符，普通消息双向上限为 1 MiB。[交接用户消息及特定回放](#交接大小与并发)使用独立编码上限。声明 `promptCapabilities.image` 时，[含图的 `session/prompt`](../../internal/driver/acp/images.go) 单独按 32 MiB 限制。会话 ID 和转义字符都占用空间。超限时在写入前拒绝整条消息，不会截断后发送。[读写边界](../../internal/driver/acp/process.go)

#### ACP 模型与规则

Kimi Code 从稳定的 `configOptions` 识别唯一的模型选择项并验证目标值。当前模型不同则调用 `session/set_config_option`，并核验返回的同一选择项和目标值。实时更新若显示模型漂移，本轮终止。`kimi-code` 还须从唯一的 `mode` 选项确认 `yolo`（完全授权）或 `default`（按需审批）可用。必要时先切模型再切模式，逐次核验回包。缺少证据、官方拒绝所选模式或运行中模式变化都会阻止轮次继续。[模型与模式核验](../../internal/driver/acp/model.go) · [提示词准入](../../internal/driver/acp/turn.go)

`local-command` 使用程序报告的 `configOptions`。按模型、`mode`、`thought_level` 顺序处理，`@default` 跳过模型设置。仅采用匹配类别的唯一选项，未声明类别时可按同名选项 ID 匹配。选择项和布尔项用 `session/set_config_option`，布尔值按 JSON 布尔量提交。只在相应类别缺失时才采用旧式模型或模式列表，对应 `session/set_model` 和 `session/set_mode`。显示名不可用时沿用原始标识。显式换模可同时更新 `thought_level` 的可选项、标识或默认值，设置回复和选项通知都须与目标模型一致。随后按新快照核对指定档位。缺少显式选择、出现歧义或模式漂移时，在发送前停止。[选项绑定](../../internal/driver/acp/local.go)

`kimi-code@2.9.1` 和 `local-command` 可接收非空的 StarsCode 规则包。当前适配器将规则和用户内容分段放入 `session/prompt`，保留当轮规则摘要及投递回执。空包记录 `driver_input/empty`。续接核对已提交的 `acp_profile` 名称和版本，通用程序还可能自行加载项目规则。[输入装配](../../internal/driver/acp/turn.go) · [续接核验](../../internal/core/turn.go) · [冷重放规则](database.md#轮次绑定与规则记录)

#### ACP 原生审批

Driver 核对 `session/request_permission` 的会话、当前 `session/prompt` 与工具调用证据，再把可归属的请求提交给人工交互账本。选项须有唯一的 `allow_once` 和唯一的 `reject_once`。宿主 `allow` 或 `deny` 只映射到相应的单次选项，持久授权选项永不选用。审批等待期间调用让槽并暂停自身的 `max_duration`，重获槽且复核后才回包。宿主取消仍在执行的提示词时尝试发送 `session/cancel`。在传输可写且仍有收尾时间时，对待项用原 JSON-RPC ID 回包，`result.outcome` 为 `{"outcome":"cancelled"}`。[权限请求与选项](../../internal/driver/acp/permission.go) · [归属和应答](../../internal/driver/acp/approval.go) · [取消回包](../../internal/driver/acp/turn.go) · [Core 人工交互](#core-人工交互)

通用程序仅在本轮活动会话中受理可核验的单次审批和 `elicitation/create` 简单表单，表单按字段调用 `Ask`，提交前再次复核。[表单边界](tools.md#acp-工具与审批)

StarsCode 对 Kimi Code 实际发出的、能核验归属的权限请求逐项人工确认。即使选用 `default` 策略，部分只读 Shell、满足条件的 POSIX Git 工作区内 `Write` 和 `Edit` 以及内建 `Agent` 工具可能由官方直接放行。StarsCode 无额外的操作系统级沙箱，也不强制拦截官方直接放行的操作。[权限模式](../../internal/driver/acp/model.go) · [ACP 工具边界](tools.md#acp-工具与审批)

### Antigravity CLI 驱动

`antigravity` 使用官方 [Antigravity CLI 无界面模式](https://antigravity.google/docs/cli/headless/)，与 Kimi ACP 和 Native Gemini API 分开。最低兼容版本 `1.5.30`（已知摘要或 Windows 官方 Authenticode 签名通道），只使用本机登录，禁用自动更新。仅列模型时无需设置对话模式。完全授权传 `--dangerously-skip-permissions` 并核验 `always-proceed`。按需审批要求在 `/config` 选择 Default，显式保存空 `agentMode`，运行时核验 `request-review`。两种模式都核对工作区限制和产物审核。项目规则文件、`.gemini` 等常见入口只触发警告。[实例配置](configuration.md#antigravity-cli-实例) · [本机与项目策略](../../internal/platform/agentenv/local_policy.go)

[模型和用量查询](../../internal/driver/antigravity/discovery.go)优先采用结构化的登录或权限错误。若标准输出为空、程序以状态码 `1` 退出，且标准错误完整匹配对应命令的官方未登录提示，诊断为 `not_authenticated`。提示被截断、夹有其他内容或无法识别时保留退出码，不显示原文。

只支持持久 Core 的普通文本 `agent` 根轮。有效权限须为 `FileWrite | Shell | MCP`。非空规则由 Driver 随本轮文字输入送达。支持双向文字交接，拒绝严格只读、媒体、子任务和工作流，不接入宿主审批。需要现场批准的操作由官方程序默认拒绝，既有官方策略仍生效。[准入](../../internal/core/selection.go) · [工具边界](tools.md#antigravity-cli-工具与审批)

每轮启动一个受管进程执行模型请求，固定使用 `stream-json` 输入和输出，显式指定模型。根节点获槽并进入运行状态后，通过 stdin 写入一条用户消息并关闭输入，单独排空 stderr。宿主先分配自己的后端引用。驱动核对唯一的初始化和结果、工作目录、权限、模型及官方会话 UUID，限制帧和输出大小。普通轮次经过敏感内容过滤后投影 `agent_response` 的增量和匿名工具进度，不带工具名、参数或结果。收到 `SUCCESS` 和非空正文、读到 EOF 且进程正常退出后校验已发前缀，只补发剩余正文。交接继续等回执确认后再显示。[流式投影](../../internal/driver/antigravity/projection.go) 只统计可明确归属本轮、已完成的回答步骤，跳过会话累计计数。缓存读取单列并计入总量，已包含在输出中的推理量不再另加。退出码不能证明工具执行成功。[进程与输入](../../internal/driver/antigravity/driver.go) · [输出核验](../../internal/driver/antigravity/stream.go)

仅在交接切回、已有可核实的进度记录时，驱动在发送前用同一安装、认证范围和工作区启动[官方 ACP 接口](https://antigravity.google/docs/ide/extensions/acp/)，以 `session/load` 读取原会话，再关闭回放。回放不附带新问题、不调用工具、不批准操作。按原会话、末轮消息顺序、完成步骤编号及实际发送内容与回答的摘要核对。允许用户消息携带有效标识、文本带有优先级或时间注解，以及已识别的标量展示和追踪元数据。涉及其他会话、工具或身份不明的内容不能充当回放证据。进度记录不另存回放正文。回放失败、超限、出现更新的输入或核对不符时，不向原线程发送新问题。外部程序在核对后仍可能修改会话。

普通首轮在成功终态记录私有会话映射，交接时先随 `handoff.applied` 提交。续轮只用该映射指定 `--conversation`，不选择最近的官方会话。无法确认时拒绝续接，不自动补发用户消息。官方会话 UUID 和本机认证范围摘要不进入普通订阅。[轮次收尾](../../internal/core/scheduler_turn.go) · [会话核验](../../internal/core/tree_driver_rules.go)

### Core 任务树准入

普通调用获得分派权限后，Core 根据本轮配置、实际父节点权限和任务树所属工作区准备[角色目录](../../internal/core/task_directory.go)。Core [枚举全局、工作区和项目三层的 ID](../../internal/agentprofile/store.go)，按优先级选取当前生效且符合分派条件的行星。新分派时，Core 重新核验当前生效的作用域、ID 和版本，不接收被遮蔽的版本。原父节点用 `task_id` 续接时读取冻结副本。群星按启动时的图和角色运行。[普通任务分派](tools.md#普通任务分派) · [实际准入](../../internal/core/profile_child.go)

角色目录与模型目录独立。`list_models` 绑定本次活动父调用、尝试和快照，只读枚举 `Snapshot.Catalog()` 中的明确条目，按目标职责与隔离条件走和新分派相同的 `childPolicy`。查询自动行星时还会重读角色、核实本机程序可用性。查询不启动后端、不做登录探测，也不创建子节点。实际分派须再次检查，随后才执行后端准备与树锁内的原子准入。[目录与选择](../../internal/core/task_models.go) · [共享策略](../../internal/core/profile_child.go)

Core 在树锁内核验活动运行租约和父节点的本次执行，校验归属、深度、节点数、权限和预算，再提交一条 `task.admitted`。直接父节点须处于 `running`，更上层的祖先可以处于 `waiting`。确认提交后才发布节点和推进 IPC 游标。根深度为 0，子深度为父深度加 1，父边在首次准入时固定。`max_tree_nodes` 按整棵树跨轮的不同节点计数，包含根节点。同一节点同时只允许一次执行，释放后原父节点可用新的准入序号续接，节点数保持原值。[子节点准入](../../internal/core/tree_tasks.go)

普通任务树中，Native、Codex、Claude 和通用 ACP 父节点共用宿主任务参数。工作流恒星使用[监督动作](tools.md#工作流监督)。新子节点的 `model` 按第一个 `/` 切分，Core 按前缀对应的 Provider 声明选择 Driver。HTTP 实例由 Native 解析，Codex、Claude 和通用 ACP 实例收到其余的模型名，如 `work/vendor/model` 将 `vendor/model` 交给官方实例 `work`。Kimi Code 与 Antigravity CLI 不能作为子节点。通用 ACP 还要求非隔离目录、无角色模板，且父调用未强制按需审批。未指定模板与模型时，优先使用当前轮 `subagent_model`，否则按 `web` 角色覆盖、`models.subagent`、父模型的顺序选择。续接沿用已绑定的模型和角色。[子节点模型选择](../../internal/core/tree_tasks.go) · [工具参数](tools.md)

优先使用适合的行星模板。`profile_ref` 不可与 `kind`、`effort`、`worktree` 混用。普通任务可传有效的全局、工作区或项目行星引用，并在首次分派时显式指定合规模型。省略时，默认绑定行星可使用 `subagent_model`，固定绑定沿用预选项。目录扫描前 200 个 ID，最多列出 128 个职责和 64 个行星，序列化上限 32 KiB。目录截断不限制显式引用，遮蔽和版本检查仍生效。普通无模板的新任务显式指定模型须命中同条件的目录全集，显式强度须属于该实例和精确键的 `supported_efforts`，省略时取目标偏好或默认。按 `task_id` 续接一律不再接受上述选择字段。[任务参数](../../internal/driver/task.go) · [回执与工具说明](tools.md#普通任务分派)

父节点须具有 `Task` 权限，子节点的权限沿父链收窄，续接时还受首次获准权限约束。有 `Task` 权限的只读父节点可派生只读 Native 子节点。节点达到 `max_depth` 时清除 `Task` 位。根深度为 0，默认上限 2。设为 0 禁止分派，设为 1 仅主任务可分派。深度低于上限时，有效权限含 `Task` 且已绑定宿主分派回调的 Native、Codex、Claude 和通用 ACP 子节点可继续分派子任务。通用 ACP 新节点用完树节点额度时不再注册分派工具。[根轮选择](../../internal/core/selection.go) · [子节点准入](../../internal/core/tree_tasks.go)

父任务要求审批时，官方后代也必须使用 `approval`。官方子节点首次以审批模式准入后，续接仍受该限制。[Native 子任务](../../internal/core/interaction.go)保留 Plan 模式，非 Plan 有人工交互通道时按 Work 执行，无通道时拒绝。子任务还须满足父级权限上限和本轮工具规则。目录、准入、候选切换、工作流预检和重放均核对相应限制。[子任务策略](../../internal/core/profile_child.go) · [行星预检](../../internal/core/workflows_preflight.go) · [重放校验](../../internal/core/tree_tasks.go)

普通任务和批量任务使用[共享结果处理](../../internal/driver/task_projection.go)生成安全错误、正文和节点回执。Native 在加入节点信息和限制长度前对完整正文与安全错误计算摘要。外部驱动按各自协议封装普通任务结果，截断时保留完整 UTF-8 字符。要求精确签收的私有页面单独核对完整回包。写出工具结果失败不会重新执行宿主操作，也不表示对方已签收。

`chat.max_iterations` 仅限制 Native。官方 Agent 和 ACP 不消耗 Native 推理步数，仍受有效耗时和绝对截止限制。Core 以祖先上限、准入时采样的实际余量及节点自身已记录的上限共同限制本次预算，显式请求可进一步收窄。Native 推理、按需绘图、自动压缩或导入摘要调用每次领步时，原子核验并扣减当前节点及祖先链上的有限步数。等待子批次计入有效耗时，人工等待按调用暂停计时。[预算校验](../../internal/core/tree_budget.go) · [Native 计量](../../internal/agent/budget.go)

### Core 执行槽调度

同一 Core 代次内，新根、获准子任务和恢复运行的父任务共享一个 FIFO 就绪队列，执行槽数量由首次成功加载的 `chat.task.max_concurrency` 决定，默认 4 个，跨配置版本共享，调整后须重启 Core。Native 的普通 `task` 形成单项批次，连续的 `independent=true` 调用组成一批。

Codex、Claude 和通用 ACP 对普通 `task` 只合并同一次父执行中，队首已经收到、连续且显式指定 `independent=true` 的普通新建任务。只有一项时立即分派，迟到的请求留到下一批。`task_id` 续接、非独立任务、参数错误、审批、提问、目录查询、查回、绘图和群星监督动作都会截断批次。Core 逐项核验权限与预算。重放官方多子批次时，按原注册、父边和父执行序号核对每一项，只接受按序排列、仍有效且不重复的直接新建准入。[任务解析](../../internal/driver/workflow_task.go) · [批次重放](../../internal/core/tree_scheduler.go)

显式 [`task_batch`](tools.md#普通任务分派) 独占队列中的一个位置，与前后请求分别调度。三个后端共用[解析与分派](../../internal/driver/task_batch.go)。按需审批时，每项决定绑定父任务本次执行、请求、原下标和参数指纹。超时的待审批项以拒绝关闭并向调用方报告超时。通过审批且未到期的项只提交一次，Core 仍逐项准入，一次让出父槽，恢复后按原下标汇总。

宿主从收到请求时为每项单独计时。`task` 和 `task_batch` 默认上限 30 分钟，其他宿主工具默认 10 分钟，更短的调用限制、祖先预算与后端截止仍生效。排队、等待同批任务和父任务重新获槽均计入时限。Driver 排空暂存事件、逐项复核归属和截止后，按原顺序写回。已完成的子任务即使在等待回包时到期，也保留真实终态，单项超时不取消兄弟。父任务恢复失败、结果数量不符或交付结果未知时停止回包，不自动重发。[时限与结果](../../internal/driver/task.go)

通用 ACP 的 MCP 请求撤回按本次请求生效。撤回 `task_batch` 只撤回该请求未结算的项，并抑制整组迟回。准入前撤回会阻止创建，准入后只取消尚未结算的对应子树，清除该范围的待审批和提问。用户通过 `cancel_task` 取消时仍须匹配工作区、树、运行、任务和本次准入序号。[子树撤回](../../internal/core/scheduler.go) · [用户取消](../../internal/core/task_cancel.go)

父任务持槽完成本批准入和拒绝。有子项获准时，Core 在一次调度决定中登记父任务等待的批次、归还父槽并将获准子项送入就绪队列。最后一个子项结算后，仍有效的父任务进入队尾，重新获槽且确认 `running` 后才能交付结果、继续推理或执行后续工具。等待期间树保留运行租约，父调用保持后端会话打开。单槽下，`Native → Codex → Native`、`Native → Claude → Codex` 和 `Native → Claude → Native` 均可由根和子节点逐级让槽，孙节点结算后逐级唤醒并返回。[执行槽与取消](../../internal/core/scheduler.go) · [批次分派与唤醒](../../internal/core/scheduler_turn.go)

已准入的子任务在首次获槽前超时、耗尽预算或被撤回时，如果后续准入占用树锁超过该子任务的收尾截止，仍有效的父任务可补记已确认未提交的取消标记和启动前终态。整轮状态查询照常等待树锁释放并核对记录。子任务的截止不延长，届时仍在写入或确认提交的操作仍会报告超时。提交结果未知时必须核实，不能自动重写。

### Core 人工交互

启用人工交互时，Core 为主任务或已准入子任务的每次执行绑定同步 `Approve` 和 `Ask` 回调。Codex 与 Claude Code 还可通过 `AskGroup` 为同一次原生请求的多道题登记一个待处理项。账本统一记录 `approval` 和 `question`。Codex 与 Claude 原生审批和提问、ACP 权限审批和通用程序表单、Native `ask_user` 和工作流人工门均可由协商 IPC 2.0 `core` 组的客户端查询和应答。Core TUI 在 `F6` 面板中呈现待审批、待回答卡片，可用 `←` / `→` 切卡。[Windows 桌面窗口](installation.md#处理审批与提问)在“待处理”中逐项展开和应答。审批所需效果位必须在本次执行经祖先、模式、Driver 和 worktree 限制后的有效权限内。树账本记录归属和状态元数据，审批摘要、题面、选项与答案经内存中的交互详情或应答通道传递。[交互入口](../../internal/core/interaction.go) · [IPC 人工交互](#本机-ipc-线协议)

Core 从已提交父边及准入序号生成从根到发起任务的完整 `lineage`。每项为 `(task_id, admission_seq)`，其中序号以十进制字符串编码。根使用 `run.started` 的序号，子任务使用当次 `task.admitted` 的序号。混合树中的孙节点发起 Native `ask_user` 或官方审批与提问时，客户端得到根、子、孙三段 `lineage`。交互 ID 是 `interaction.requested` 提交序号的十进制字符串，在同一棵树跨轮唯一。例如“审批 #29”由路径末尾的“子任务 bbbbbbbb… · 执行 #18”发起，29 只标识这次审批。[归属校验](../../internal/core/tree_interaction.go)

确认 `interaction.requested` 后，Core 将持槽的任务投影为人工 `waiting`，登记待处理项并让槽。等待期间保留本次执行及其租约。同代客户端可按 `(tree_id, task_id, kind, id)` 应答，Core 在树锁下对待处理项执行单次比较并交换（CAS）。确认 `interaction.answered` 时移除占位，将仍有效的原任务送入 FIFO 队尾。应答回执可在原任务重新获槽前返回。原任务获槽、确认 `task.state(running)` 且通过取消与截止检查后，才从其回调收到应答。归属不符或已消费时返回 `interaction_not_pending`。[请求与消费](../../internal/core/interaction.go)

从请求确认并让槽到重新获槽，只暂停发起方本次执行的 `max_duration` 计时，包含应答后在 FIFO 中排队的时间。Native 以完整 `driver.ParentRef` 定位根时钟或子任务本次执行的配额。对无 Driver 计量的执行，Core 用相同的余量口径采样和判断到期。仍在运行的兄弟及等待子批次的祖先继续计时，祖先到期可级联取消。`timeout_ms` 固化的 `budget.deadline`、继承的祖先截止及工具绝对截止继续按墙钟推进。[按次执行计量](../../internal/agent/budget.go) · [Core 调度时钟](../../internal/core/scheduler.go)

Codex、Claude 和 ACP 调用让槽时，其受管进程继续运行。原生审批回包要等到用户应答、调用重新获槽且复核通过后才交付。Codex 同轮已经并发派发的其他免审批工具可以继续运行。[Codex 原生审批与提问](#codex-原生审批与提问) · [Claude 原生审批与提问](#claude-原生审批与提问) · [ACP 原生审批](#acp-原生审批)

### Core 同级 worktree

独立 worktree 准入要求父调用的实际工作区是 Git 顶层。Core 检查目录自身的 `.git`、Git 报告的顶层和 common-dir，以及已有 linked worktree 的反向登记，再固定 `HEAD^{commit}` 的完整 OID。相互嵌套的独立仓库各用自己的 Git 管理目录，Core 只更新已核验的目标仓登记。子任务获槽后，Core 按固定 OID 执行 `git worktree add --detach`，源仓后续移动 HEAD 或修改工作区均不改变检出基线。宿主 Git 使用固定工作目录、明确的参数和最小进程环境，屏蔽继承的 Git 定位变量和凭据，禁用系统及全局配置、hooks 和网络补取，拒绝需要外部检出过滤器的提交。[仓库核验与 Git 环境](../../internal/core/worktree_git.go) · [基线与分配](../../internal/core/worktree.go)

分配目录是 `<config>/platform/v2/worktrees/` 的直接子目录，名称 `<tree_id>-<task_id>` 由宿主生成。根目录按需创建，须位于 Git 工作树、Git 管理目录、系统桌面和临时目录之外。已有 worktree 的节点及共享该目录的后代再申请独立目录时，Core 返回 `worktree_nested_forbidden`。从受管目录、子目录或其路径别名另开树申请时也会被拒绝，切换配置目录后仍可用真实路径、目录身份和 Git 双向登记识别受管检出。[目录和归属核验](../../internal/core/worktree_paths.go) · [子节点准入](../../internal/core/tree_tasks.go)

Core 核验检出 OID、工作区与 Git 登记身份并确认 `worktree.allocated` 提交后，才将目录交给 Native。子会话、文件工具、项目规则和技能使用该目录，共享后代沿用目录和权限上限。已确认的目录跨任务完成、失败、取消、空闲退出和 Core 重启保留。按原父节点续接时，Core 核验目录、目标仓及登记。目录可有未提交的改动，detached HEAD 可停留在固定基线或指向其后代提交。绑定失效时在启动子任务前报错。保存成果后，可从目标仓用 `git worktree remove` 显式清理。[分配与续接](../../internal/core/worktree.go) · [Native 子会话](../../internal/agent/feature_task.go)

未要求审批的 Codex 和 Claude 父节点可分派隔离的 Native 子节点。Core 按需取得工作区 Engine，将 Native 子会话绑定到宿主父 `task_id` 和实际工作区。选择官方 Driver 的子节点申请独立 worktree 或继承隔离目录时，Core 在准入阶段返回 `permission_unsupported`。[隔离准入](../../internal/core/tree_tasks.go) · [Native 后端装配](../../internal/core/task_backends.go)

Core 通过 `StartTrackedWithCleanup` 启动全部自有 Git 命令，包括探查、核验和检出。检出进程启动后，根退出或工作取消即触发整树强停。Core 确认整树退出并取得 Git 根进程的等待结果后，才继续交付或定点回滚本次分配的目录及 Git 登记。提交结果不明时先用 `ConfirmEvent` 核实。取消、到期或关停时，进程回收、回滚和日志确认共用首次有效触发起 3 秒的截止 `D`。写者退出无法确认、回滚失败或提交归属无法确认时，Core 封住受影响的执行入口，报告目录键及未决状态，保留可能已交付的成果。[Git 进程回收](../../internal/core/worktree_git.go) · [日志确认与回滚](../../internal/core/worktree.go)

## 本机 IPC 线协议

每帧以 4 字节大端整数记录载荷长度，随后是非空 UTF-8 JSON 对象。普通载荷最多 1 MiB。普通发轮、工作流启动和[轮次交接](#轮次交接请求)为输入正文的 JSON 转义单独预留空间。`kind` 区分握手、请求、回执、快照、事件批次和应用确认等帧。固定字段区分大小写，事件 `payload` 保留原始 JSON 值。所有树游标在线上使用十进制字符串。[帧编解码](../../internal/localipc/frame.go)

[单源契约](../../protocol/ipc-contract.json)定义 IPC 2.0 版本、帧种类、能力组、方法、条件字段、临时模式、错误码和大小限制。在仓库根执行 `go generate ./internal/localipc`，由 [ipcgen](../../cmd/ipcgen/main.go) 更新 [Go 协议](../../internal/localipc/ipc_gen.go)、[Rust 绑定](../../desktop/src-tauri/src/wire/generated.rs)和 [TypeScript 类型](../../desktop/ui/src/types.ts)。用 `go run ./cmd/ipcgen -check` 检查生成物是否一致。

首帧 `hello` 提交版本和请求的能力组，`hello_ack` 返回双方交集、运行模式和实例 ID。主次版本必须精确匹配 2.0，Core 对版本不匹配返回 `version_mismatch`。未知组或在诊断连接上混用其他组会导致 `protocol_error`。握手及每次写帧限 5 秒，握手后读帧从首字节开始计时，空闲连接可以继续等待。[连接状态机](../../internal/localipc/protocol.go)

配套 Windows 桌面原生进程在安装交接时可向已协商 `core` 的持久主连接发送末帧 `desktop_update_exit_if_idle`，只带本次握手的 `instance_id`。该帧单向、无回执、无重试，不是供 WebView、CLI 或 TUI 调用的关停方法。诊断专线和临时连接不接受它。[末帧处理](../../internal/localipc/protocol.go) · [原生连接](../../desktop/src-tauri/src/client.rs)

| 能力组 | 方法范围 |
| --- | --- |
| `core` | 根树、会话、任务、任务记录、输入与历史、审批、共享资料与交接、引导、回滚和工作树 |
| `media` | 媒体上传、读取、导出和随轮提交的附件 |
| `workflows` | 工作流模板、实例、补充要求、人工门、分页视图及增量 |
| `profiles` | 角色、配置与凭据、模型规则、目录和用量 |
| `inspection` | 实例与程序检查、模型发现、配额、MCP 探测及工作区 Git 查询 |
| `diagnostics` | 独立的日志查询、订阅与退订 |

| 客户端 | IPC 版本 | 必需能力组 | 可选能力组 |
| --- | --- | --- | --- |
| 持久 TUI 主连接 | 2.0 | `core` | `profiles`、`workflows`、`inspection` |
| 持久 TUI 未获 `workflows` 时的星链单题应答、审批和整轮取消短连接 | 2.0 | `core` | — |
| 持久 TUI [普通对话媒体连接](#会话媒体) | 2.0 | `core`、`media` | 随主连接保留 `profiles`，发轮时需要 |
| 持久 TUI [星链媒体连接](#会话媒体) | 2.0 | `media`，按操作另需 `workflows`、`core` 或 `profiles` | — |
| 临时 TUI | 2.0 | `core` | `profiles`、`workflows` |
| 轮次 CLI（含临时模式） | 2.0 | `core` | `profiles` |
| [Windows 桌面桥](#windows-桌面桥)主连接及检查短连接 | 2.0 | `core` | `media`、`profiles`、`workflows`、`inspection` |
| Windows 桌面与持久 TUI 的[诊断专线](#诊断日志查询与订阅) | 2.0 | 仅 `diagnostics` | — |

方法按所属组、连接类别及运行模式授权，`ping` 可用于主连接和诊断专线。`unsubscribe` 只能撤销本连接创建的订阅，按原订阅方法校验能力组。`subscribe` 需要 `core`，`workflow_subscribe` 需要 `workflows`。诊断专线只用 `logs_unsubscribe` 退订。条件字段另查契约。例如 `start_turn.attachments` 和 `root_history.include_media` 需要 `media`，`start_turn.profile_ref` 需要 `profiles`。获得某个组仍须满足具体方法和字段的限制。缺少必需组时客户端停止握手流程，缺少操作授权时拒绝该操作，返回 `unsupported_command`。[TUI 装配](../../cmd/starscode/tui.go) · [终端握手](../../cmd/starscode/turn_ipc.go) · [握手校验](../../internal/coreclient/client.go)

TUI 的 `--continue` 使用 `latest_root`，最近列表使用 `list_roots`，跨项目目录使用 `list_workspaces` 和 `list_sessions`，`F6` 查看待审批和待回答项，`F7` 查询当轮交接详情，`F8` 查看和管理[共享资料](#轮次交接请求)。`F9` 管理普通会话的[运行控制和待核实请求](usage.md#运行控制与回执)。真正断线时重拨已有端点，按新的 `hello_ack` 更新能力。允许重试的写命令仅在同一实例用原请求 ID 和参数重试一次。交接启动丢失响应时，只按原键[核实命令回执](#跨重启核实写回执)，再按原对话和轮次核对交接回执。即使连接到同一实例，也不会再次提交交接正文。[Core 连接](../../cmd/starscode/core_connection.go) · [交接面板](../../internal/tui/core_handoff.go)

TUI 的[会话整理](../../internal/coreclient/session_once.go)、[普通发轮、运行控制、共享资料修改与回滚](../../internal/coreclient/agent_control_once.go)、[模型提示词保存](../../internal/coreclient/model_rule_once.go)和[工作树变更](../../internal/coreclient/root_worktree.go)按原操作各发一次。结果未知时保留原实例、方法、请求 ID 和目标，按原请求查回执。关闭面板、切换项目或权限变化不解除未决状态。查不到确定回执时须逐笔核对实际影响。

**自带提示词语言。** 桌面桥在请求快照前填入开窗时确定的 `prompt_language`，覆盖九个入口。普通发轮与交接使用 `start_turn`（直发或票据）、`prepare_handoff` 和 `read_shared_context`（指定目标时）。模板与工作流使用 `profile_preflight`、`workflow_preflight`、`workflow_start` 和 `workflow_decide`。模型规则使用 `model_rule_preview` 和 `model_rule_save`，保存时字段位于 `draft` 内。原文读取和回执查询不需要语言参数。

省略该字段时按英文生成。显式值仅接受 `zh` 或 `en`，拒绝空串、`null`、重复键、区域码和 `system`。语言参与写请求签名，同一请求 ID 改语言不能重取原结果。轮次 CLI 省略该字段。持久和临时 TUI 按[内置提示词偏好](usage.md#命令搜索与终端偏好)准备请求，默认英文，独立于界面语言。请同步升级桌面端、终端和 Core。新版不为旧端转换该参数或工作流预检原因。[桌面桥](../../desktop/ui/src/bridge.ts) · [类型校验](../../desktop/src-tauri/src/wire/types.rs) · [取值](../../internal/promptlang/language.go) · [按轮继承](skills.md#自带提示词的语言)

`core` 组的 `start_turn` 可带 `driver`、`provider`、`model`、`mode` 和 `role`。这些选择参与类型化参数摘要。客户端在写帧前、服务端在登记写请求前核验权限与参数。[写请求参数](../../internal/localipc/request.go)

**本轮推理强度。** `profiles` 组的 `config_catalog` 和 `config_get` 分别返回 `items[].efforts` 和 `supported_efforts`。`core` 组的 `start_turn.effort` 和 `prepare_handoff.effort` 按目标实例和精确模型键校验，角色和工作流禁止覆盖。[字段与门控](../../internal/localipc/config.go) · [交接与发轮权限](../../internal/localipc/protocol.go) · [根轮检查](../../internal/core/selection.go) 本机登录的 Codex 和 Claude Code 可采用官方报告中的当轮选择。报告有效期为 5 分钟，独立于桌面刷新间隔。需要报告且证据不足时，桌面端[发送前复核](../../desktop/ui/src/official-effort.ts)按授权重查目标，无法核实就停止，不自动降档。TUI 使用当前可选的档位，需要时由用户手动检查实例。Core 按保存版本、实例、程序安装、登录范围和精确模型 ID 核对，启动时再次校验。任务目录仍只列已声明且符合准入条件的档位。[报告有效期与启动校验](../../internal/core/official_effort.go)

官方程序的本机登录配置归 `profiles` 组。模型发现需要 `inspection`，通过 `config_init` 或 `config_apply` 写入 `model_efforts` 也有该组的条件检查。配置、选择和交接分别按目标实例与运行模式校验，不能因缺少权限改选或删字段重试。[Go 门控](../../internal/localipc/config.go) · [桌面桥](../../desktop/src-tauri/src/wire.rs)

通用 ACP 的程序参数与推理强度偏好由配置接口管理。省略程序类型时，Core 在配置写锁内根据已保存实例和同批更新核对权限。取回原写入回执时仍须具备对应权限。[稀疏更新](../../internal/core/config.go) · [写入回执](../../internal/localipc/request.go)

`core` 组的 `start_turn` 可带整数 `timeout_ms`（1–86400000 毫秒）。Core 首次受理根轮时在提交 `run.started` 前取时，将绝对截止写入 `budget.deadline`。根排队、等待子任务和人工交互均计入墙钟。省略该字段时使用既有预算。客户端在写帧前、服务端在登记写请求前核验协商结果，缺少该能力时返回 `unsupported_command`。原始毫秒值参与幂等签名，计时从首次受理起算。[能力协商](../../internal/localipc/protocol.go) · [写请求和签名](../../internal/localipc/request.go) · [根轮截止](../../internal/core/turn.go)

普通 `start_turn` 和 `prepare_handoff` 可携带以下临时选项。准备和确认使用同一组选择。Core 将它们交给当前调用，排队引导自动续轮沿用原轮的选项，工作流不接受这些覆盖。[协议契约](../../protocol/ipc-contract.json) · [轮次装配](../../internal/core/turn.go)

| 字段 | 生效范围 |
| --- | --- |
| `system_prompt` | 最多 128 KiB 的 UTF-8 文字，替换角色初始提示词，来源记为 `turn`，保留全局与项目规则。 |
| `subagent_model` | 完整的 `provider/model`，只为未显式选模的新普通子任务和默认绑定行星提供临时目标。 |
| `skip_history_media` | 为 `true` 时略过旧图片和视频的回放，新附件仍完整校验。 |

请求携带当前实例 ID 和请求 ID。请求 ID 使用 `[A-Za-z0-9_.:-]` 中的 1 至 64 个字符。受保护写操作先把 `pending`、方法、类型化参数的 32 字节签名和相关授权位写入 SQLite，随后才派发。内存只保留在途等待者。同实例同键同参同授权可取回原基础回执，异参或换方法返回 `request_id_conflict`，授权不符返回 `unsupported_command`。错误诊断 `detail` 只随实时响应发送。树事件与可原子化的回执一起提交，外部操作若在结算前崩溃，重启后标为 `unknown`，禁止自动重发。[写请求](../../internal/localipc/request.go) · [持久回执](../../internal/session/sqlite_receipts.go)

### 跨重启核实写回执

`get_command_receipt` 属于 `core` 组，只读。外层请求使用当前实例和新的查询 ID。`params` 中的 `origin_instance` 是原写请求的实例 ID，`request_id` 和 `method` 是原写请求的 ID 与写方法。查询还要具备原方法和相应授权。返回 `command_receipt.state`，取值为 `pending`、`done` 或 `unknown`。只有 `done` 带 `reply`，它是脱敏后的基础结果帧或错误帧的 JSON 字符串，不含长度头，完整帧最多 1024 字节。`done` 表示已有确定回执，具体成功或失败以该帧为准。找不到对应记录时返回 `not_found`，不能据此推断原请求未执行。

调用方在送出写请求前保留这三个标识。Go 客户端使用 [GetCommandReceipt](../../internal/coreclient/commands.go)，桌面主窗口使用 [get_command_receipt](../../desktop/ui/src/bridge.ts)。查询无需携带原正文或凭据。客户端要核对 `reply` 内的 `request_id` 与原写请求一致。`pending` 可稍后再查，`unknown` 须人工核实副作用，不能换一个写请求 ID 自动补发。已协商交接版本的续轮和交接回执要求查询连接重新协商该版本，并满足原有授权。

交接启动回执首次确认了原树的 `run_id` 后，后续核实仍须匹配该轮次。交接详情暂缺时保留这条证据。若后续回执改为拒绝或换了轮次，继续冻结原尝试。`base_seq` 是准备时的树头，`base_seq + 1` 是 `run.started` 的序号。只有更晚的 `handoff.applied` 才能作为交接生效的依据。[原轮次核实](../../internal/coreclient/handoff.go) · [桌面回执校验](../../desktop/ui/src/shared-wire.ts)

删树后仍可查询。仅退休旧实例结算已满 14 天的回执。未决和未知结果不会自动退休。请求正文和凭据不写入回执表。临时 Core 的回执随实例退出而消失。[只读查询与授权](../../internal/localipc/command_receipt.go) · [单源契约](../../protocol/ipc-contract.json)

协商 `core` 后，可调用 `turn_rules` 查询已提交日志，包括冷树。请求带 `tree_id`、`run_id` 和 `after_seq`。每页返回下一条主任务或子任务的模型尝试起始记录，含 `task_id`、`start_seq`、起始摘要 `rules`（如有记录）和截至本次查询所见树头的投递 `state`。`after_seq` 从 `"0"` 开始，后续用返回的 `start_seq` 续查，两者均为十进制字符串。同一任务的不同尝试可用 `start_seq` 区分。规则页没有 `admission_seq`，仅凭尝试起始无法确定子任务的执行号。`[]` 表示已读完，未协商该能力时查询返回 `unsupported_command`。[查询格式](../../internal/localipc/rules.go) · [规则状态投影](../../internal/core/tree_rules.go)

树快照在 `pending` 中给出 `{kind, id, task_id}` 占位。同代任一协商 `core` 的连接都可凭占位查询和应答，发起端断连后也可接管。

| 方法 | 参数 | 成功返回 |
| --- | --- | --- |
| `get_interaction` | `tree_id`、`task_id`、`kind`、`id` | 只读结果 `{interaction: {...}}`，包含 `run_id`、完整 `lineage` 和审批或问答详情 |
| `answer_approval` | `tree_id`、`task_id`、`approval_id`、`decision`（`allow` 或 `deny`） | `{}` |
| `answer_question` | `tree_id`、`task_id`、`question_id`，单题传 `answer`，题组传按题序排列的 `answers: [{key, answer}, …]`。每题是非空 UTF-8 文本，最多 8192 字节 | `{}` |

题组详情使用 `questions`，每题的 `key` 由待项 ID、点和从 1 开始的题号组成。题数、顺序、键或任意答案不符，整组不消费。`choice_only` 要求精确匹配原选项。Claude Code 多选的 `answer_separator` 为 `", "`，Native 多选沿用 `"; "`。选项说明不拼进答案。[组答校验](../../internal/core/interaction.go)

未协商 `core` 时，对这三个方法，客户端在发帧前、服务端在访问宿主或登记写回执前返回 `unsupported_command`。[交互消息](../../internal/localipc/interaction.go) · [能力门控](../../internal/localipc/protocol.go)

### 根树批量订阅与流控

`subscribe(tree_id, after_seq)` 的请求 ID 标识本次物理订阅。Core 在同一个树锁下确定边界并登记实时订阅。回执单独返回 `mode` 和 `head_seq`。每树保留最多 64 帧、4 MiB 历史，按最长合法订阅 ID 的完整帧计费。能覆盖游标时重放连续事件，否则单独发送该树头的 `snapshot`，随后跟随实时事件。[发布和回放](../../internal/localipc/subscription.go)

- `events_batch` 包含 `subscription_id`、`tree_id` 和连续的 `events[]`。每批最多 16 个事件，含长度头和信封最多 256 KiB。无法装进单项批次、仍符合 1 MiB 普通载荷上限的事件用 `event` 单发，独占一个批次名额。每流最多两个事件批次在途。快照单独计费。
- `subscribe_applied` 是单向确认帧，携带物理 `subscription_id` 和十进制字符串 `seq`。应用完成后累计确认连续前缀，保持 `applied ≤ delivered ≤ received`。同一序号重复确认、倒退、越界、快照跳过的序号和旧 ID 的迟到确认均不释放新额度。边界和历史页不推进游标。
- 每条物理订阅独立限制为 96 帧和 6 MiB，包含已投递而未确认的数据。Core 按可独立发送的完整帧预留额度。达到任一上限后再加入超额数据时，清空该流缓存，使用独立控制通知 `error(request_id=原订阅 ID, code=slow_consumer)`。同一管道上的其他订阅和普通 RPC 继续工作。传输损坏或底层写超时会关闭连接。
- [Go 客户端](../../internal/coreclient/subscription.go)按顺序将事件交给 CLI 或 TUI，每批最后一个回调成功后确认。慢流用新 ID 续订，由 Core 返回快照。[TUI](../../internal/tui/core_stream.go)依据 `root_view` 重建运行绑定。[桌面窗口](#windows-桌面桥)重读该树首屏后用新 ID 订阅。工作流按 `prev_state_seq` 单独恢复，诊断专线保留 `log_gap` 语义。

Core 将每个写入回执限制为 1 KiB，含 4 字节长度头。桌面桥按请求 ID 找到写入方法，对成功和错误回执统一核对原始帧长度。普通控制回执共用 32 个槽位，[交接预览](#交接大小与并发)另有 2 个名额。普通写入、配置和凭据、模型规则、运行中引导都先校验，再预留回执槽位，随后登记写入并等待结果。槽位已满时，第 33 项不会登记或调用宿主。订阅确认不占这些槽位。[回执排队](../../internal/localipc/protocol.go)

普通树订阅只接收公开投影。Core 在事件进入回放缓存前移除 `run.started` 的 `input_version` 和 `input`、`task.admitted` 的 `input`，并从公开事件中移除媒体引用和私有绑定信息。`root.renamed`、[归档与置顶状态事件](database.md#会话归档与置顶)及[共享资料、查回、导入与进度事件](database.md#共享资料与查回记录)只发送同序号、载荷为 `{}` 的通知，游标连续推进。`list_roots`、`root_view` 和默认 `root_history` 均不返回会话标题或归档输入。[事件投影](../../internal/core/tree_input.go)

`driver.event` 的 `context_usage`、`plan`、`commands` 和 `notification` 各带一个同名对象。Core 在提交和重放时核对 Driver 能力与载荷，工作流只允许其中的上下文快照。桌面按任务替换同类快照，计划和命令空列表清空旧值。命令只展示文字，不触发执行。快照不作为正文、计费增量或交接回执，也不加入 `root_history`、`task_history` 的对话记录。[快照结构](../../internal/driver/snapshots.go) · [订阅解码](../../desktop/src-tauri/src/wire/types/history.rs) · [任务树](../../desktop/ui/src/tree.ts)

- `context_usage` 仅随根调用发布。外层事件 `at` 给出采样时间，载荷含 `run_id`、有效绑定的十进制 `binding_seq` 及 `event`。`event.context_usage` 为有效读数（`used_tokens`、`window_tokens` 为十进制字符串，`estimated` 为 `false`）或互斥清除信号（`cleared: true`）。子任务没有这项快照。桌面只在当前根轮次和绑定匹配且已用量为非负整数、窗口上限为正时显示，收到清除信号或断连、快照重建、切换会话或生效模型、交接和压缩后清除旧读数。累计 Token 和目录上限不能填充窗口。
- `plan.entries` 的状态为 `pending`、`in_progress` 或 `completed`，优先级可为 `high`、`medium` 或 `low`。`commands.commands` 的名称须唯一，描述和输入提示可省略。两类列表各限 128 项，文本合计最多 64 KiB，单项文本字段最多 4096 字节，命令名最多 128 字节。
- `notification` 包含级别 `info`、`warning` 或 `error` 和非空白消息。

同时协商 `core` 和 `profiles` 后，普通角色首次执行的选模记录可带 `event.candidate`，与 `payload` 并列。缓存按物理序号保留基础帧和带提示的帧，两份编码都计入字节上限。实时投递和补发均按当前连接的权限选一份。缺少候选权限时，`candidate.switched` 仍用原序号通知，载荷仅含 `run_id` 和 `task_id`。快照不包含候选过程。[订阅分发](../../internal/localipc/subscription.go) · [字段校验](../../internal/localipc/candidate.go)

无论是否协商候选能力，Go 和桌面桥都会逐层检查事件 `payload`，包括数组中的对象。每个对象的键经 JSON 解码后必须唯一，且不能使用保留键 `candidate`、`candidate_count`、`candidate_exhausted`、`session_binding`、`initial_prompt` 或 `fallbacks`。正文字符串中出现这些单词不影响显示。

TUI 用 `root_view` 打开已提交的根轮首屏，从 `head_seq` 订阅后续事件。CLI 用 `turn_rules` 查根轮的起始序号，从该序号之后订阅。协商 `profiles` 时还包括起始事件。CLI 按 `run_id` 过滤事件。`attach` 先查指定轮次的 `status`，以装载冷树并识别已经结束的轮次。快照缺少轮次 ID，CLI 收到后再次查询目标轮的状态。确认仍活动时才展示文本快照，已结束时报告终态。跟随期间，Core 查询到终态后用 `status.head_seq` 返回此时已发布的树头。状态回执可能先于待确认的批次到达。CLI 继续处理批次，直到目标 `run.finished` 或该树头。缺少结束事件时，文本模式报告已知终态，JSON 模式报告流不完整。CLI 用 `get_interaction` 核对待处理项的轮次归属，只展示匹配的审批和提问。[TUI 首屏查询](../../internal/tui/core_commands.go) · [CLI 事件跟随](../../cmd/starscode/turn_stream.go)

### 会话媒体

Windows 桌面端在主连接协商 `media` 组，用于[对话图片](installation.md#发送图片)、[短视频与追问](installation.md#发送短视频与追问)、[绘图、预览与另存](installation.md#绘图预览与另存)和[工作流媒体](installation.md#启动工作流)。轮次 CLI 和 TUI 主连接均不协商 `media`。服务端先核验 `instance_id`，再检查能力，最后解析专属参数。只传 ID 时，Core 根据受控元数据核验视频权限，缺少能力返回 `unsupported_command`。[能力协商](../../internal/localipc/protocol.go) · [Go 客户端](../../internal/coreclient/media.go)

**终端普通对话。** 持久 TUI 在用户确认[发送附件、申请绘图或回放视频](usage.md#普通对话媒体)后另连同一实例，核对主连接的模式和交接能力，不申请 `workflows`。仅跳过旧媒体无需 `media`。附件、绘图和历史视频共用同一组权限，最终能否绘图还取决于首轮授权、模型、角色和本轮内容。查生成图时只读本树成功轮次的引用，导出需再次确认项目内新文件。上传各步、发轮和导出分别核实原回执，不自动续传或重发。[连接与回执](../../internal/coreclient/chat_media.go) · [发送确认](../../internal/tui/core_chat_media_view.go)

**终端星链。** 持久 TUI 为[星链媒体](usage.md#星链媒体)另连主连接对应的同一 Core 实例。启动含媒体的任务需 `media` 和 `workflows`，保留主连接已获的 `profiles`。用户确认后在该连接复核预检与原件，再上传种子或启动含绘图行星的任务。待审媒体需 `media`、`core` 和 `workflows`。客户端按人工门、输入端口和生产尝试核对引用。图片分片读回后核验摘要，视频只查 `media_stat`。仅可导出当前待审的行星生成图。上传、启动和导出各步只发一次，核实回执另需 `core`，不会续传或代答审批。[连接与回执](../../internal/coreclient/workflow_media.go) · [上传与启动](../../internal/tui/core_star_media_start.go) · [人工门](../../internal/tui/core_star_media_preview.go) · [导出](../../internal/tui/core_star_media_export.go)

| 媒体操作 | 方法与字段 |
| --- | --- |
| 上传与提交 | `media_upload`、`media_stat`、`start_turn.attachments` 和 `workflow_start.seed_attachment`，其中发轮需 `core`，启动工作流需 `workflows` |
| 分片上传 | `media_upload_begin`、`media_upload_chunk`、`media_upload_commit` 支持图片和视频 |
| 视频 | 上传、查询、提交或回放视频均需 `media`，含需要回放视频的纯文字续轮 |
| 生成图片 | 普通根轮允许按条件注册绘图工具，启动含绘图行星的工作流也须具备该能力 |
| 读取 | `media_read`、根历史中的生成图引用、人工门待审引用 |
| 导出 | 仅持久 Core 提供 `media_export` |

Go 客户端可用 `HelloAck.Supports(localipc.GroupMedia)` 检查视频能力。`StartTurnParams`、`WorkflowStartParams`、`MediaStatParams` 和 `MediaReadParams` 中的 `VideoInput` 由服务端按协商结果设置，不是 JSON 请求字段。

**上传与查询。** 使用绝对目录 `workspace`。新树上传省略 `tree_id`，指定已有树时只允许该树认领。各步保持相同工作区和树选择。`data_b64` 使用严格的标准 Base64，长度和偏移均按原始字节计算。

- 小图用 `media_upload(workspace, tree_id?, mime, data_b64)` 一次上传，单张最多 512 KiB，返回 `{media_id,mime,bytes,sha256}`。[图片上传](../../internal/localipc/media.go)
- 图片分片上传最多 10 MiB。开始时提交 `mime,bytes,sha256`。按下述视频协议逐片核对偏移，每片最多 256 KiB，偏移不符时须重新开始图片上传。图片在分片与提交时均须额外携带相同 `mime`。提交成功返回 `{upload_id,media_id,mime,bytes,sha256}`，后端仍可按[协议上限](provider-protocols.md#图片与短视频)拒绝超限的图片。
- 视频限 MP4 或 WebM，最多 8 MiB、60 秒。`media_upload_begin` 另传 `mime,bytes,sha256`，取得 `upload_id` 和 `next_offset=0`。`media_upload_chunk` 另传 `upload_id,offset,data_b64`，每次从返回的 `next_offset` 继续，每片恰为 `min(256 KiB, 剩余字节)`，最多 32 片。错片不推进，缺片不能提交。`media_upload_commit` 另传 `upload_id`，核对长度、摘要和容器。终验失败销毁候选，成功返回 `{media_id,mime,bytes,sha256,duration_ms}`。`upload_id` 不能代替 `media_id`。[视频协议](../../internal/localipc/media_video.go) · [上传处理](../../internal/core/media_video.go)
- `media_stat(workspace, tree_id?, media_id)` 查询归属、`staged` 或 `bound` 状态和元数据，视频带 `duration_ms`。查询已绑定对象须给出原树。只接受 Core 签发的 32 位小写十六进制 `media_id`，不按路径、URL 或摘要取件。[暂存期限与配额](database.md#媒体副本)

**调用。** 普通 `start_turn` 保留必填的 `input`。可加 `attachments:[{media_id}]`，出现时须有 1–64 个按顺序排列的不同 ID，可用空字符串作为纯附件输入。每轮可发一组图片或一个视频，也可显式引用同树已提交的媒体。新输入与待回放历史不能混用图片和视频。普通发轮不接受 `output_modality`。`StartTurnParams.MediaOutput` 由服务端从本连接 `hello_ack` 注入，客户端不可自报。Core 根据实际 Driver、协议、模型开关和冻结角色核验本次请求，续轮和换模时一并检查待回放的历史。可传 `skip_history_media: true` 跳过旧媒体。没有新附件且仅历史媒体导致能力或体积检查不通过时，Core 在打开后端前可按纯文字重新核对准入，不重复发送请求。新附件不自动丢弃。仍不满足要求时在打开或续接后端、分配 worktree 和扣除尝试额度前返回 `modality_unsupported`。实际 ACP 会话还要在握手后核实识图声明。[根轮准入](../../internal/core/media_turn.go) · [协议组合](provider-protocols.md#图片与短视频)

**普通绘图**。Core 依据首轮权限上限、会话段、角色、视频回放和本次授权决定能否提供 [`generate_image`](tools.md#按需绘图)。`models.image` 优先，缺省才允许会话模型自己生成。用到专用目标时才核验原绑定与可用性，须为 Native Responses 且驱动和模型都允许图片输出。候选切换后复核，交接只在确认的目标段生效。工作流绘图仍由行星的冻结图片端口触发。

普通聊天不设置强制图片输出。只有工具实际调用时，Core 才为独立请求设置 `WriteImage`，发送绘图指令和明确选用的当轮用户图片。它在锁内复核活动根调用、尝试、规则和交接回执、目标、预算及取消，占用该轮唯一一次机会并记录工具效果。锁外调用服务。并发、迟到或失败不能再次触发请求。工具结果只含状态，用量单独归集。授权且生成成功的引用仅随已成功提交的 `run.finished` 发布。[按段授权](../../internal/core/drawing_binding.go) · [执行与计量](../../internal/core/drawing.go) · [产物提交](../../internal/core/media_generation.go)

**预览。** 协商 `core` 和 `media` 后，用 `root_history` 加 `include_media=true` 取得已完成根轮的生成图引用。工作流人工门用 `get_interaction` 取得 `interaction.media` 中按输入端口排序的待审引用。`media_read(workspace, tree_id, media_id, offset, length)` 只读取同树已提交的输入或产物。每次校验完整副本，`length` 为 1–65,536，末片可短读，`offset=bytes` 返回空片和 `eof=true`。按 `offset`、`next_offset` 重组 `data_b64` 解码后的字节并核对总长和 SHA-256。媒体分片上传请求与预览结果整帧含长度头最多 1 MiB。[待审版本](../../internal/core/workflow_supervisor.go) · [分片格式](../../internal/localipc/media_output.go)

**导出。** 由用户显式调用 `media_export(workspace, tree_id, media_id, relative_path)`，仅将同树已提交的生成图原子写入根工作区已有可写目录下的新文件。拒绝上传原件、视频、绝对路径、`..`、链接、目录联接、Git 管理区、宿主私有目录和 Windows 设备名或命名数据流。目标已存在时即使内容相同也返回 `export_conflict`。成功只返回 `media_id,bytes,sha256`。只读节点可以产图，预览和审批均不代为保存。[导出准入](../../internal/core/media_export.go) · [路径与写入](../../internal/tools/media_export.go)

**断线恢复。** 上传各步和导出各用独立写请求 ID。支持恢复的调用在同代以相同请求 ID 和参数重试只重取回执。终端普通对话和星链的独立媒体连接只提交一次，结果不明时另查回执。`media_stat` 和 `media_read` 断线不自动重试。带附件的根轮、带种子的工作流启动，以及可能回放历史的普通续轮，若同代重连后视频能力与原连接不同，Go 客户端和桌面桥均停止重取回执并返回 `run_unresolved`，即使实际只有图片或纯文字历史也如此。[桌面恢复条件](../../desktop/src-tauri/src/client.rs) · [Go 客户端恢复条件](../../internal/coreclient/commands.go)

### 模板接口与预检

角色模板归 `profiles`，工作流模板归 `workflows`。服务端先核对 `instance_id`，再核对能力组，最后解析专属参数。临时 Core 对模板只开放读取和使用，冻结副本仅驻内存，管理命令返回 `unsupported_command`。[Windows 桌面桥](#windows-桌面桥)和 [TUI](usage.md#终端群星工作台) 的主连接请求这两个组。轮次 CLI 只请求其中的 `profiles`。[能力装配](../../internal/core/core.go) · [协议分发](../../internal/localipc/protocol.go)

| 操作 | 角色模板（`profiles`） | 工作流模板（`workflows`） |
| --- | --- | --- |
| 读取 | `profiles_list`、`profile_get` | `workflows_list`、`workflow_get` |
| 管理 | `profile_save`、`profile_archive`、`profile_delete` | `workflow_save`、`workflow_archive`、`workflow_delete` |
| 使用 | `profile_preflight` 和 `start_turn.profile_ref`，发轮还需 `core` | `workflow_preflight` |

**角色候选**需要 `profiles` 组。含 `binding.effort` 或 `fallbacks` 的模板在读取详情、保存、预检和执行时都要核对这项能力。按引用执行时，Core 检查完整声明，包括未选中的备用项。继续工作流时核对发起决策的连接权限。角色、工作流和官方登录各自的授权仍须满足。[授权检查](../../internal/localipc/profiles.go) · [候选选择](../../internal/core/profile_binding.go)

保存时，Core 在[目标文件锁内](../../internal/agentprofile/edit.go)核对修订，再检查原有和新提交的模板。连接缺少候选能力时，即使提交的内容省略了备用项和独立强度，也不能覆盖包含这些字段的模板。此时返回 `unsupported_command`，原文件保持不变。

**工作流选模**通过 `workflows` 组完成。`workflow_save` 可传 `nodes[].model`，`workflow_preflight`、`workflow_start` 可传 `main_model`。二者都是完整的 `实例/模型键`，只按首个斜线分隔，省略表示继承，空值无效。人工门不能指定模型。节点选择参与图修订、项目覆盖校验与执行图。仅使用自动分配的角色（`slot=default`）允许按节点覆盖模型。[图声明](../../internal/workflow/graph.go) · [参数与能力](../../internal/localipc/workflows.go)

**读取模板时**，省略 `scope` 返回目标工作区的[有效模板](configuration.md#模板作用域与版本)。指定物理层可查被遮蔽和已归档的文件，只有指定 `global` 时可省略 `workspace`。列表按[标识原文](configuration.md#名称与标识)的 UTF-8 字节升序排列，每页最多 50 项且受序列化帧大小限制。即使不足 50 项也要按返回的 `next_after_id` 原样传入下页 `after_id`。列表含来源、版本、状态和适用的 `shadows` 或 `shadowed_by`。协商 `profiles` 后，角色列表还会返回 `kind`，用量面板可直接区分恒星和行星。只有读取详情时才会返回模板正文。[角色查询](../../internal/core/profiles.go) · [工作流查询](../../internal/core/workflows.go)

**预设来源**是角色、角色列表摘要和工作流正文中的可选 `workflow_preset`，取值见[六套预设](configuration.md#从群星预设新建)。角色管理按摘要跨页筛选，并核对详情中的声明。字段有值时参与角色或图的规范化修订，省略时保持原哈希。编辑已有文件须保留原声明，包括原先省略的情况。来源不用于授权或判定内容匹配。请同步升级桌面端、终端和 Core。[角色声明](../../internal/agentprofile/profile.go) · [角色摘要](../../internal/localipc/profiles_result.go) · [图声明](../../internal/workflow/graph.go)

工作流有效视图按全部三层核对角色，物理视图只核对该层及更低层。角色引用失效时可读原声明和 `diagnostic`。图结构或项目覆盖违规会阻断有效查询，仍可按物理层读取安全可解析的声明并修复。诊断仅含 `field`、`reason` 及可定位的 `node_id` 或 `edge_id`，校验失败的 `workflow_invalid` 也可携带该诊断。[分层解析](../../internal/workflow/store.go) · [诊断字段](../../internal/localipc/workflow_error.go)

**写入时**须指定物理层、ID 和 `expected_revision`，仅创建时传 `"absent"`。Core 对目标文件加跨进程锁，重读并核对版本。版本过期返回 `profile_conflict` 或 `workflow_conflict`。保存和归档在同目录原子发布，回执只含目标、版本与适用状态，删除返回 `revision="absent"`。归档与删除只影响指定层，角色引用失效的图仍可按图自身版本撤下。下层重新可见时须显式重选，旧引用不会自动改绑。[文件发布](../../internal/templatestore/store.go) · [工作流写入](../../internal/workflow/edit.go)

**预检结果**用 `basis` 标明配置来源。无父调用时按新会话选用配置，当前修订已加载且凭据引用仍匹配时为 `running`，否则只读求值并标 `prospective`。带父调用的角色预检使用父轮持有的快照。预检不固定快照，不启动 Engine 或进程，也不创建 worktree 或任务树。结果区分 `allowed`、`blocked` 和 `conditional`，已知拒绝优先。未请求本次权限方案时，[自动分配](configuration.md#自动分配模型)的预检只示范可行选择。仅首次启动有多个合规恒星候选时，Core 在核实附件后向主模型发起一次独立选模，答复须精确命中候选。选模失败且请求未取消时，保留 `core/model_route` 诊断，按首个通过预检的候选启动一次任务，不重试选模。[首次启动](../../internal/core/turn.go) · [Codex](../../internal/driver/codex/route.go) · [Claude Code](../../internal/driver/claude/route.go)

- `profile_preflight(workspace, ref, parent?, prompt_language?, include_budget?)` 的 `ref` 为 `{scope,profile_id,revision}`。按文本输入和文本输出预检，返回权限上限、可解析的选择及状态和原因。引用过期或被遮蔽返回 `profile_conflict`。行星缺父调用时为 `parent_required`，可传 `parent={tree_id,run_id,task_id,admission_seq}` 核验活动父调用，此时沿用父轮语言，序号用十进制字符串。等待独立检出时为 `worktree_checkout_required`。[角色预检](../../internal/core/profile_preflight.go)
- `workflow_preflight(workspace, workflow_ref, main_model?, permission_intents?, share_task_reports?, prompt_language?, include_budget?)` 的引用为 `{scope,workflow_id,revision}`。图本身过期或被遮蔽返回 `workflow_conflict`。全图共用一次快照，先核恒星，再按其有效权限、审批要求、委派能力和子节点准入规则检查每颗行星。结果按 `node_id` 列出可解析的 `driver`、`state` 和 `reason`。角色失效只在对应节点报 `blocked/profile_conflict`。ACP 和 Antigravity CLI 行星报 `permission_unsupported`，Codex 或 Claude 严格只读报 `strict_plan_unsupported`。预检和执行按[实际端口](configuration.md#媒体端口示例)核验角色和模型，未声明端口的方向按文本检查。恒星最多一个媒体输出，行星最多一个媒体输入和一个媒体输出。超出限制或模型不能处理所需模态时返回 `modality_unsupported`。人工门不受模型输入数量限制。[工作流预检](../../internal/core/workflows_preflight.go)

`include_budget:true` 仅用于读取。角色预检和星链预检可以返回所选 Native 候选的 `budget`。自动分配时这是预选值，实际模型与预算以调用时的记录为准。没有可解析的候选、预检阻断或由外部程序控制额度时省略。窗口 `context_window` 和单次输出 `max_tokens` 用十进制字符串表示，来源分别记在 `context_source` 和 `output_source`。`catalog_matched` 表示是否命中目录，自动值受限时另带 `clipped_by`。参阅[模型限额](configuration.md#http-provider)。
- 恒星不能分派时，`blocked` 区分缺少分派权 `star_task_missing`、全局关闭 `task_disabled`、深度或节点上限 `tree_depth_limit`、`tree_node_limit` 和后端不支持委派 `host_tasks_unsupported`。仅受该恒星连带阻断的行星报 `parent_delegation_blocked`。独立的模型、只读或审批错误仍按同一快照和候选父调用判定。可准入但父级收窄权限时为 `conditional/parent_permission_narrowed`。这些原因只细分工作流预检，不改变启动准入或授予权限。[结果校验](../../internal/localipc/workflows_result.go) · [改绑指南](configuration.md#浏览与预检工作流)
- 工作流中的行星尚需真实父调用时为 `parent_call_required`，人工门为 `human_approval_required`。隔离行星通过静态准入后只检查已知嵌套及根目录 `.git` 标记，待核验时为 `worktree_check_required`。实际检出、提交和目录内规则留到执行时核验。

**星链启动权限。** `workflow_preflight` 和 `workflow_start` 接受相同的可选 `permission_intents` 和 `share_task_reports`。前者是最多 64 个 `{node_id,intent}` 的数组，仅接受本图中不重复的恒星或行星。未列出的节点沿用模板。`strict_read_only` 要求可强制的 Plan。`prefer_read_only` 对 Native 使用 Plan，对 Codex 和 Claude Code 则保留只读指令，并标明仍有写入能力。`execute` 走正常执行检查。后者仅在为真时授权[简报和文本产物](installation.md#行星简报和文本产物)，不增加工具权限。[意图校验](../../internal/localipc/workflow_permissions.go) · [执行权限](../../internal/core/workflow_permissions.go)

指定节点意图、开启共享或设置 `review_sharing=true` 时，通过预检的结果必须含 `permission_plan`。Core 优先选择已有授权覆盖的可行组合，逐节点列出实际后端、模型、模式、权限、只读保证和新增项。需要额外权限时 `requires_confirmation=true`。客户端须先取得用户确认，或核实桌面端记住的同一方案。若仅在已有权限内运行，仍须核对方案。**启动要把预检的 `digest` 原样传为 `accepted_permission_digest`。**

TUI 在沿用全部节点权限且关闭共享时，预检和启动均带 `review_sharing=true`。此时摘要仅核对方案是否改变，核验后保留原自动选模和续轮策略，不新增授权。三项均未启用时不传摘要。[终端预检与启动](../../internal/tui/core_star_chain_start.go)

摘要绑定配置范围、目标工作区身份、星链和角色版本、节点策略、主模型选择、实际模型连接、权限与审批、共享选择和接收者。Core 在冻结实例、选模或启动后端前重新计算。缺少摘要、摘要不符或超出原方案时拒绝启动。该方案只允许预检确定的模型组合，首次分派、重试、改参和续轮仍受核验。恒星续轮在准入前沿用原有的只读或审批限制。即使实例后来允许 Full，原来要求审批的恒星和后续分派仍须遵守该限制。[启动校验](../../internal/core/workflow_start.go) · [原权限与重放](../../internal/core/tree_workflow_permissions.go) · [桌面确认](../../desktop/ui/src/workflow-permission-review.ts)

### 工作流运行与控制

一个 `tree_id` 标识一个工作流实例，`run_id` 只标识一轮恒星监督。[终端群星工作台](usage.md#终端群星工作台)通过 Go 客户端调用下表方法，与 [Windows 桌面桥](#windows-桌面桥)共用 IPC 2.0 的 `workflows` 组。轮次 CLI 不请求该组。[能力装配](../../internal/core/core.go) · [协议分发](../../internal/localipc/protocol.go)

| 操作 | 方法 | 用途 |
| --- | --- | --- |
| 启动 | `workflow_start` | 按精确模板版本创建新树，返回 `{tree_id, run_id}` |
| 查看 | `workflow_view`、`workflow_subscribe` | 分页读取同一树头的图，再按图状态序号订阅 |
| 控制 | `workflow_decide`、`workflow_resolve_run` | 处理挂起决策或裁决失租轮次，成功返回 `{}` |
| 补充 | `workflow_supplement` | 向可继续的实例追加文字要求，成功返回 `{}` |

**运行时绑定。** 角色显式指定的后端与模型不可替换。自动分配的恒星优先使用本次 `main_model`，其次是图中恒星的 `model`，都省略时按整图约束筛选并[选模](configuration.md#自动分配模型)。启动时冻结恒星绑定和行星预选。在本次权限方案允许的范围内，使用自动分配、图中未指定且没有人工覆盖的就绪行星，可由恒星在[首次分派](tools.md#工作流监督)时指定候选。Core 核验职责、权限、端口、连接和预算后，按节点[冻结实际绑定](database.md#工作流实例与产物)。返工和冷恢复沿用该绑定。[角色绑定](../../internal/core/profile_binding.go) · [行星模型](../../internal/core/workflow_planet.go)

1. **选图并启动。** 用 `workflow_get` 取目标工作区的有效引用，按本次选项做[逐节点预检](#模板接口与预检)。向 `workflow_start(workspace, workflow_ref, input, main_model?, seed_attachment?, permission_intents?, share_task_reports?, accepted_permission_digest?, strict_acceptance?, prompt_language?)` 传入工作区绝对路径、`{scope,workflow_id,revision}` 和非空白用户输入。恒星声明图片或视频输出时，须另传 `seed_attachment={port_id,media_id}`，匹配该端口和[已上传的原件](#会话媒体)。恒星只通过宿主转交种子，不接收媒体字节，无需模型识图、绘图或视频理解能力。Core 按当前配置核对整图和所有角色，版本失效时返回 `workflow_conflict` 或 `profile_conflict`。首次提交前[冻结整图和角色](database.md#工作流实例与产物)，以后每次调用仍在实际执行目录合成当轮规则。普通 `start_turn` 和交接不能续接工作流树。[启动](../../internal/core/workflow_start.go)
2. **跟踪进度。** 用 `workspace` 和 `tree_id` [读取并订阅图](#工作流快照与订阅)。恒星根据当前可用的[监督动作](tools.md#工作流监督)推进，用[任务记录](tools.md#任务记录)读取和确认补充要求。遇到等待中的人工门，另用 `core` 组的交互方法查询并应答审批。缺少实际审批桥时，带门的图在启动前返回 `approval_unavailable`。
3. **按实例状态处理。** 一轮结束后，若已有进展且仍能推进，同代 Core 释放租约后可再启动一轮。以图中 `completed`、`terminated` 或 `pending` 判断实例结果。挂起时按[允许动作](#挂起决策与失租裁决)决策，失租时先核对外部效果。普通审批不能消费图的待项。[轮次结算](../../internal/core/scheduler_turn.go) · [可用动作](../../internal/workflow/runtime_actions.go)

**追加要求。** 按图中 `state.can_supplement` 判断是否可用，向 `workflow_supplement(workspace, tree_id, expected_state_seq, input)` 传最新 `state_seq` 和不超过 128 KiB 的非空白文本。重启后，进度图依据已确认的恒星准入记录判断是否可补充，读取图时无需打开凭据文件。提交时 Core 重新核对当前配置、租约、工作区、恒星绑定、工具权限及敏感内容。已申请完成、终态、失租待裁决或版本过期时拒绝。提交会推进图版本，保留在途节点和人工门，既不代答也不改动其输入。结果未知须[核实原写回执](#跨重启核实写回执)。[提交与确认](../../internal/core/workflow_supplement.go) · [桌面操作](installation.md#给星链补充要求)

图中 `state` 用 `pending_requirements` 和 `requirements_seq` 表示未处理数和最近补充序号，不传正文。恒星在后续监督输入或动作回包中获得提示，处理后用 `task_notebook` 的 `ack_requirements` 确认本次调用已连续读完的部分。确认也推进图版本。未清零时禁止完成，即使其他节点都已完成，仍能继续处理要求或按原有决策终止。[动作条件](../../internal/workflow/runtime_actions.go) · [确认与版本](../../internal/workflow/runtime_supplement.go)

**逐项验收。** 新星链的恒星在 `complete.checks` 中按首轮目标和每条补充的原序号填写结论。一个要求包含多项时，恒星须在 `basis` 中逐项说明，只要一项缺证就保留待验证。Core 核对当前生产尝试、允许共享的内联文本、全文签收和依据来源。技术结论由恒星判断。行星自述、`approved`、全文签收和补查答复均不会自动产生“已核实”。明确失败的节点或审查结论优先记在引用它的要求下，未关联具体要求时记在首轮目标下。独立审查报告仍可完成交付。[验收条件](../../internal/core/workflow_acceptance.go)

**接受缺口。** 默认证据不足也可完成，漏项记为“有待验证”。开启 `strict_acceptance` 后，所有必经节点、人工门和待处理要求均已满足，恒星才可就本次缺口请求单次审批。允许后仍保留待验证和未通过项。拒绝、取消、审批未确认或其间新增要求都不能放行。原有工具权限和审批不能代答。[人工审批](../../internal/core/interaction.go)

图中 `state.acceptance` 仅在确认申请完成后给出 `verified`、`unverified`、`failed` 三项计数。严格验收下已接受缺口且没有未通过项时另带 `accepted_gaps`。有未通过项时，已接受的缺口仍能在[任务记录](database.md#任务记录与可见范围)逐项查看。`complete_requested` 表示正在汇总，恒星正常结束后才置 `completed`。缺少验收记录的历史任务不推算结果。[进度投影](../../internal/core/workflow_view.go)

持久 Core 的客户端断开只结束跟随，已提交的挂起决策可跨重启恢复。临时 Core 仅支持 Native，模板只读，实例、冻结副本和产物只在内存中保留，主连接关闭即释放。嵌入方可通过 `EphemeralOptions.EnableNativeAskUser` 启用人工交互桥。[临时 Core](../../internal/core/ephemeral.go)

#### 工作流快照与订阅

先调 `workflow_view(workspace, tree_id)`。`workflow_view.items` 按键返回 `graph`、`state`、`node/<id>`、`edge/<id>` 和可选的 `pending`，含冻结执行图、尝试号、有效性、产物引用、已走边、额度和允许动作。非工作流树或工作区不匹配返回 `not_found`。每页至多 64 项，受 1 MiB 帧载荷上限约束。有 `next_after_key` 时，用它作 `after_key`，连同首页的 `head_seq` 取下一页。所有页读完后再交付快照。[图查询](../../internal/core/workflow_view.go) · [字段](../../internal/localipc/workflow_view.go)

`head_seq` 是物理树头，`state_seq` 是最近改变图的提交序号。用后者作 `workflow_subscribe(workspace, tree_id, after_state_seq)` 的游标。普通输出可使序号跳跃。每帧 `workflow_delta` 的 `prev_state_seq` 必须等于已应用游标。按键整项替换 `changes` 中的条目，移除 `deleted=true` 的项，全部成功后再推进到新的 `state_seq`。节点失效时以 `valid` 判断现有产物能否使用。恒星与下游节点在同一帧时，Go 和 Rust 核对每条恒星输入的发布版本 `output_attempt_no`、输出端口、类型、模态、字节数与 SHA-256 摘要。Go 客户端和桌面端在合并分页或增量后对全图作相同核对。同一实例首次出现的初始产物不能归到已确认结束且未发布产物的尝试。后续刷新不得替换、删除已发布的初始产物或改变其版本。[增量发布](../../internal/core/workflow_stream.go) · [订阅传输](../../internal/localipc/workflow_stream.go)

Go 客户端可用 `Client.WatchWorkflow` 串行接收完整的只读 `WorkflowSnapshot`。配置 `Redial` 后，同代断线从已应用游标续订，换代重读全图。前序不符、历史淘汰或增量超帧时按 `cursor_expired` 重取快照。两次成功应用增量之间最多重连一次、因缺口重取一次。游标超前直接返回 `cursor_ahead`，回调报错即停止。慢端断连只影响该连接。[游标确认](../../internal/coreclient/workflow_stream.go) · [跟随与恢复](../../internal/coreclient/workflow_watch.go)

TUI 在 `F4` → `1` 选定任务后按项目与树跟随执行图，按当前图和所选节点读取[历史、差异、用量和记录](usage.md#核对执行与验收)。切换任务或连接变化后，旧图返回的结果不能更新新图。角色首轮、模板、启动和控制写入只发送一次。跟随中断时重读原树，写入结果未知时按原实例、方法和请求 ID [核实回执](usage.md#核实群星写入)。[跟随执行图](../../internal/tui/core_stars_watch.go) · [记录查询](../../internal/tui/core_star_inspect.go) · [启动](../../internal/coreclient/workflow_start_once.go) · [控制](../../internal/tui/core_star_control_write.go)

通过会话列表或 `--session` 打开星链时，对话区和群星共用该树的控制回执。已获 `workflows` 时，`F6` 和整轮取消会先核实原轮次和待项，再打开群星核对页。仅有 `core` 时，持久 TUI 对星链的单题回答、普通审批和整轮取消使用同一实例的短连接，关闭自动重发。换代或权限变化不解除原请求锁定。[快捷键分流](../../internal/tui/core_stars_agent.go) · [写入与回执](../../internal/tui/core_stars_agent_write.go)

#### 挂起决策与失租裁决

总尝试、节点重试和回边返工额度耗尽时，原因码分别为 `total_attempts_exhausted`、`node_retries_exhausted`、`reworks_exhausted`。没有合法下一步时记 `no_legal_next`，整轮无进展时记 `no_progress`，活动轮取消时记 `run_cancelled`。等待行星或人工应答不触发挂起。[额度与结算](database.md#工作流实例与产物)

**恒星提请决定。** 新星链需要修改却没有合法返工路线时，恒星可通过 [`request_decision`](tools.md) 提交问题、依据和拟改范围。提交后暂停推进，即使正常结束本轮也会挂起为 `supervisor_request`。在任务记录的进度页查看有权读取的请求及费用提示。图和订阅只显示决策元数据。继续仍受原图和已有权限约束，无法增设回边或授予写入权限。[私有请求](../../internal/core/workflow_decision.go) · [暂停与返工](../../internal/workflow/runtime_supervision.go)

**写入效果待核对。** 新星链的尝试失败、中断或失租时，若可能已写入，Core 会保留原请求和尝试版本，挂起为 `write_unconfirmed`。先核对工作区和外部效果，再决定是否继续、改派或改参，也可直接终止。失租仍须先裁决原轮。Native 行星只有在具体写入工具通过授权、进入执行前才记录凭据。读取、拒绝审批和只读补查不产生这条凭据。官方程序可在宿主不可见时直接写入，因此已投递且具备写权限的轮次即使没有工具通知，也可能需要核对。[写入凭据](../../internal/core/workflow_effect.go) · [终态与失租重放](../../internal/core/tree_workflow.go)

**初始产物发布前失败。** 新星链的恒星执行失败，且必经节点缺少恒星的初始产物、没有其他合法下一步时，可从原待项手动继续。Core 以最终失败状态区分失败收尾和用户取消。预算须能覆盖新恒星轮及剩余必需行星，额度不足时只能提高总尝试上限后继续或终止。新轮获准时才扣一次尝试，沿用冻结图、原接收方和已绑定的媒体。普通续轮、自动调度和待决状态均不授予补发权限。首次发布成功后，下游和后续轮次固定引用这次尝试，禁止重复发布。[动作判定](../../internal/workflow/runtime_actions.go) · [恢复准入](../../internal/workflow/runtime_control.go)

**自动续轮未启动。** 旧轮已结算，下一轮在本地准入时因配置、凭据或启动策略被明确拒绝，Core 会在[核实树头和租约](../../internal/core/workflow_start.go)后挂起。这也包括 Codex 或 Claude 在投递前明确报告的运行目录或权限错误（`runtime_directory_error`、`official_permission_unavailable`）。图快照和增量的 `pending.reason` 保留拒绝原因，例如原连接改变（`session_connection_changed`）、配置检查失败（`config_error`）、凭据或模型不可用（`credential_unavailable`、`model_unavailable`）。此时只允许恢复原配置后手动继续或终止。保存配置、查看进度和重启都不会重发。超时、传输中断或提交、投递结果未明时，不能据此生成可重试的待项。

对 `needs_decision`，按 `pending.actions` 选择动作。调用 `workflow_decide(workspace, tree_id, pending_id, expected_state_seq, action, args, prompt_language?)`，用当前 `state_seq` 填 `expected_state_seq`。过期或已消费返回 `workflow_decision_conflict`。前三种动作均须通过新恒星轮的准入，拒绝时保留原待项和已用额度。[控制参数](../../internal/localipc/workflow_control.go) · [决策校验](../../internal/workflow/runtime_control.go)

| `action` | `args` 与效果 |
| --- | --- |
| `continue` | 传 `{}`。从冻结图继续，保留前置、有效结果及计数。 |
| `redirect` | 传就绪的 `node_id` 或合法的 `edge_id` 和 `review_seq`，限定下一业务动作。人工门仍须应答，指定回边也须恒星实际申请返工。 |
| `amend` | 用 `max_total_attempts`、按节点 ID 的 `max_retries` 或按边 ID 的 `max_reworks` 提高本实例上限，分别不超过 1024、8 和冻结图的 `max_reworks_per_edge`。也可用 `node_id` 指定下一次尝试的 `input` 或完整 `model` 引用。 |
| `terminate` | 传 `{}`。终止实例，不再开轮。 |

改参保留已用计数、必需产物和权限上限。新输入限非空白文本 128 KiB，仅用于目标下一次尝试。改参不能替换角色固定模型或图中指定的节点模型。其余自动分配的节点仅允许 Native 恒星或尚未绑定任务的行星换模，均重新核验。已有启动权限方案时不能切换到方案外的模型。恒星换模只影响该轮，行星首次绑定后续接沿用原模型。[模型绑定](../../internal/core/tree_workflow_control.go) · [子节点选择](../../internal/core/profile_child.go)

**失租时先核对外部效果。** Core 换代后，已提交的旧轮缺终态且无本地租约时，`status` 和 `root_view` 返回 `run_unresolved`，图提供 `lost_run` 待项。人工核对后调用 `workflow_resolve_run`，传 `workspace`、`tree_id`、原 `run_id`、`pending_id`、`expected_state_seq`、`confirmed=true` 和 `state=failed` 或 `cancelled`。裁决收束在途调用、撤销旧审批，保留已确认结果和已扣额度。默认打开新决策，传 `terminate=true` 则直接终止。裁决不会自动续跑、补记成功或证明外部进程已回收。[控制实现](../../internal/core/workflow_control.go)

启动和控制丢失回执时，只在同一 `instance_id` 下以原请求 ID 和原参数重取。换代后先读图核对结果，避免重复发起。[Go 启动客户端](../../internal/coreclient/workflow_start.go) · [Go 控制客户端](../../internal/coreclient/workflow_control.go)

### 配置目录与管理命令

配置目录、配置写入和凭据管理归 `profiles`。临时 Core 在这些操作中仅支持 `config_catalog`。服务端依次检查实例、能力和专属参数，分别返回 `instance_changed`、`unsupported_command` 和 `protocol_error`。客户端缺少能力时不发送该请求。[协议类型与门控](../../internal/localipc/config.go) · [Go 客户端](../../internal/coreclient/config.go)

| 命令 | 输入 | 返回 |
| --- | --- | --- |
| `config_catalog` | `view` 和可选 `cursor` | `catalog`，含 `basis`、主模型、用途槽、`items` 和可选 `next_cursor` |
| `config_get` | 可选 `provider_id`，选定实例后可带 `model_key`，查询该模型时可加 `include_budget:true`，或单独传 `roles:true` | `config`，含状态、版本、重启标志、脱敏字段和诊断。Native 模型详情可带 `budget`，有匹配的 `runtime_revision` 时为运行值，否则仅预览已保存的配置 |
| `config_init` | `expected_revision`、`provider`、`main` | `config_write` |
| `config_apply` | `expected_revision`、`ops` | `config_write` |
| `credential_set` | `expected_revision`、`target`、`key`、`value` | `config_write` |
| `credential_delete` | `expected_revision`、`target`、`key` | `config_write` |

查询直连模型详情时，`config_get` 可在 `provider_id`、`model_key` 和 `include_budget:true` 齐备时再传 `include_candidates:true`。返回的 `config.candidates` 最多 8 条。`budget.catalog_matched` 为真时，对应条目说明本次命中依据。为假时，列表只提供建议。`basis` 标明服务端点、别名或模型名的匹配方式。条目包含公开的 `model_id`、按需提供的 `provider_id` 和 `canonical_id`，以及十进制字符串 `context_window` 和 `max_tokens`。不返回匹配地址。查询不写入配置，候选不进入历史或权限方案。

`config_get` 默认按 `model_key` 精确读取声明。只有 `include_budget:true` 的模型查询可带 `prefixed_key:true`。此时 `model_key` 仍是原引用的模型段，Core 只在该段没有同名声明时读取 `provider_id/model_key`。若短键已存在或带前缀的声明已删除，省略 `model`、`budget` 和 `candidates`。预算与候选按非空的显式 `id` 或原模型段计算。保存和回执核对使用命中的声明键。[选择与保存示例](configuration.md#检查实例与发现模型)

**登记职责**需要 持久 Core 的 `profiles`。`config_get({roles:true})` 不与实例或模型选择混用，仅在 `editable` 时附带按原文排序的自定义 `roles` 列表。取其 `saved_revision` 作为 `expected_revision`，向 `config_apply` 提交 `{"expected_revision":"<saved_revision>","ops":[{"op":"add_role","role":"主代理"}]}`。`add_role` 必须是该批唯一操作。成功后返回新修订。遇到版本冲突或[回执](#本机-ipc-线协议)未知，先重读确认，勿另发写请求。保存角色模板独立使用 `agent_profiles_manage` 和模板版本。[职责读取](../../internal/providerconfig/view.go) · [配置写入](../../internal/providerconfig/edit.go)

`view=saved` 供编辑和检查，读取活动文件。`view=running` 列出新会话的候选。当前保存版本已加载时用 `basis=running`，首次加载前或保存新版本后按当前文件预览并标 `basis=prospective`。已有会话的原绑定独立核验。目录按实例 ID 和完整引用排序，官方实例合并已添加的 `model_ids` 与本地绑定并允许手输。游标绑定视图、依据和版本，分页计入 JSON 转义及 1 MiB 帧载荷限制。游标过期后从首页重读。

`config_get` 与 `config_catalog` 都投影实例的 `display_name`、`enabled` 和 `usage_access`。[编辑](../../internal/providerconfig/edit.go)按字段是否提交合并，显式 `false` 不会丢失。缺省分别取实例 ID、启用和允许用量访问（`usage_access=true`）。停用实例仍保留在目录中，各项能力按 `instance_disabled` 阻止准入。新执行、候选与续接核验实例状态，已启动轮次继续使用原快照。显示名称和用量授权不用于选择实例。保存字段不会主动发起配额请求。

目录按 Driver 注册、静态 Profile 和权限准入给出 `allowed`、`blocked` 或 `conditional` 和原因码。官方严格只读受 `strict_plan_unsupported` 限制，Kimi Code 和 Antigravity CLI 不能作为子节点或分派宿主任务。通用 ACP 的子节点与分派能力取决于实例、权限和树上限。合并规则非空不影响 ACP 或 Antigravity CLI 准入。两类 ACP 的恢复能力均须初始化核实（`acp_resume_required`）。新 worktree 要求持久 Core 和有写权限的 Native 子节点。工作区 Git 条件仍需现场核验，禁止嵌套，禁用 Shell 和 MCP。目录不探测外部服务或登录状态。[目录投影](../../internal/core/config_catalog.go)

协商成功后，`config_catalog.items[].capabilities.continuity` 列出静态上限，`prepare_handoff.continuity` 按本次目标、绑定和工具注册细化。目录的 `resume` 与明细同源。`handoff` 只汇总文字和签收，任一缺失即 `blocked/handoff_unsupported`，有待核实的条件则沿用该条件。根轮不可用时六项和汇总沿用根轮阻断原因。`allowed` 的原因固定为 `supported`，`blocked` 列出阻断原因，`conditional` 的 `conditions` 只含与原因同名的一项。六项相互独立。[能力计算](../../internal/core/continuity.go) · [响应校验](../../internal/localipc/continuity.go)

| 能力 | 目录和本次准备的差异 |
| --- | --- |
| `resume` | 普通续聊。无恢复入口为 `resume_unavailable`。ACP 初始化前为 `acp_resume_required`。 |
| `progress_proof` | 切回所需的末轮证明。无法核实为 `progress_proof_unsupported`，缺当前证据为 `resume_point_missing`。预览复用时仍有 `progress_verification_required` 条件。 |
| `structured_history` | 接收结构化历史。当前均为 `structured_history_unsupported`。 |
| `text_context` | 接收文字，缺失为 `text_context_unsupported`。Kimi Code 须满足 `acp_resume_required`。 |
| `context_recall` | 主 Agent 查回。未实现为 `context_recall_unsupported`，有实现时目录标注 `recall_registration_required`，准备时按实际注册放行或阻断该项。 |
| `delivery_receipt` | 可靠签收，缺失为 `delivery_receipt_unsupported`。Kimi Code 同样须满足 `acp_resume_required`。 |

`saved_revision` 是本代 Core 用私有密钥对活动文件名、配置和 `env` 的存在状态、长度及内容计算的 HMAC，不覆盖进程变量或外部引用文件。`runtime_revision` 只返回已加载且匹配当前保存版本的修订，否则为 `null`。读写与每轮取快照共用配置锁。每次写入只发布一个文件，模型、连接和本地凭据的 `config_write` 返回 `saved_revision` 与 `restart_required=false`。成功后再取快照采用新版，在途调用继续使用原版。版本过期返回 `config_conflict`，已有文件时初始化返回 `config_exists`。配置和凭据错误分别为 `config_invalid`、`credential_invalid`，引用冲突分别为 `config_in_use`、`credential_in_use`。不安全目标返回 `config_unsafe`，一般读写失败返回 `config_io_error`。断连后，Go 客户端仅在同代使用原请求 ID 和首次发送的参数重取写回执，实例改变时不重发凭据。[管理入口](../../internal/core/config.go) · [编辑与首次设置](configuration.md#本机配置管理)

### 模型提示词接口

持久 Core 通过 `profiles` 组提供模型规则的读取、预览和保存。桌面端只通过本地主窗口的类型化命令访问。`config_catalog` 仅用于辅助选模。指定 `profile_ref` 时还要核对角色和模型绑定。

| 方法 | 参数与结果 |
| --- | --- |
| `model_rule_get` | `scope` 为 `global` 或 `project`，`model` 为完整引用。项目必传已核实的 `workspace`，全局可带它预览项目。返回此层正文、映射和共用状态及 `revision`。 |
| `model_rule_preview` | 提交 `target`、`expected_revision`、`text` 和可选 `profile_ref`、`prompt_language`。返回来源、命名块覆盖、截断、扫描与驱动限制、摘要和 `preview_revision`，不返回其他来源正文。 |
| `model_rule_save` | 提交原 `draft` 和 `preview_revision`。`preview_revision` 绑定草稿语言，源文件修订与语言无关。Core 按同一规则重新计算并核对版本，发布后返回修订回执。冲突须重读和重新预览。 |

请求不能指定文件路径。全局与项目的规则目录不得重叠。读写目标受模型映射和合法别名限制，共用正文分离后才发布新的索引。预览不取得运行权限。[交互与安全边界](skills.md#模型提示词) · [协议与权限](../../internal/localipc/model_rules.go) · [Core 校验](../../internal/core/model_rules.go)

### 官方配额查询

持久 Core 在 `inspection` 组提供 `official_quota_read`。[桌面桥](../../desktop/ui/src/bridge.ts)通过检查短连接准备单次票据，提交 `provider_id`、`expected_revision`、必填布尔 `refresh` 和可选 `timeout_ms`。同一提供方实例检查互斥。仅已保存、启用且 `usage_access=true` 的实例可查，手动刷新同样受限。关闭用量访问或停用实例的配置保存后，立即阻断该实例的配额查询并清除对应缓存。

[官方配额页](../../desktop/ui/src/official-quotas.ts)展示已获准的本机 Codex 和 Antigravity CLI 实例。会话概览只显示已同步的当前实例，等待交接回执或交接投递未确认时暂停展示。配额随[实例刷新](../../desktop/ui/src/provider-refresh.ts)读取。新发起的自动查询传 `refresh=false`，手动刷新传 `true`。单卡、全页和概览共用同一来源的在途请求和窗口内结果。Core 在读前及发布前复核保存版本与授权。Codex 通过 `account/rateLimits/read` 合并默认与分类窗口，按 `100 - usedPercent` 计剩余比例，将 Unix 秒转成 `resets_at`。仅在安装、账号身份和修订均可核实时复用同实例内存结果，最长一分钟，遇更早重置提前失效。Antigravity 以禁止自动更新的进程环境运行 `usage --json`，将 `remaining_fraction` 转成百分比，保留有效的 `reset_time`，不跨查询复用。两种重置时间均按 RFC3339 读取。其他不支持的产品返回 `unsupported`。[Core 门禁与快照](../../internal/core/inspection_quota.go) · [配额线协议](../../internal/localipc/quota.go)

[Codex 配额查询与通知](../../internal/driver/codex/rate_limits.go)按组 ID 合并 `primary`、`secondary` 窗口。缺失或无效的 `limitName` 不覆盖已有名称，合并后仍无名称时显示组 ID。配额中的 `credits`、`individualLimit` 和 `planType` 不参与合并，账户查询仍用账户的 `planType` 核对身份。[Antigravity 配额](../../internal/driver/antigravity/usage.go)要求有效的组名、桶 ID 和窗口标识。只有桶名缺失或无效时，才改用该桶的 ID。

返回值含实例、保存版本、检查时间、产品、状态与 `groups[].buckets[]`。窗口可带 `window_duration_mins`，剩余比例未知时 `remaining_percent=null`。不以凭据到期日推算套餐到期。配额原文、账号标识、令牌和认证路径不写入会话、日志或模型输入。

发起查询时，Core 从缓存撤下旧读数，只保留身份核对信息。Codex 的登录类型只能用于识别变化。没有可核实的账号标识时，即使类型相同也不复用读数。已确认换号、登录失效、程序或认证范围变化时，读取失败会返回 `auth_required`，桌面端清除旧读数并提示核对登录与账号。查询的[脱敏诊断记录](database.md#core-诊断日志)保留结果和耗时。

### 实例检查与元数据刷新

持久 Core 通过 `inspection` 组提供下列命令。临时 Core 不开放这些方法。[Windows 桌面设置](configuration.md#检查实例与发现模型)按已授予的能力提供操作。[持久 TUI](usage.md#tui-操作)在用户明确选择查询时使用[独立检查连接](../../internal/coreclient/inspection.go)，取消查询时保留主连接的会话订阅。通用 ACP 的配置读写属于 `profiles`，手动检查使用 `inspection` 组的 `acp_inspect`。轮次 CLI 不请求检查组。[`starscode models refresh`](usage.md#模型列表与刷新) 直接更新本地缓存。[Core 能力表](../../internal/core/core.go) · [能力协商](../../internal/localipc/protocol.go)

| 命令 | 操作范围 | 返回内容 |
| --- | --- | --- |
| `provider_probe` | 已保存实例，`scope` 默认 `local`，可选 `remote` | [配置、程序、网络和认证四项观察结果](provider-protocols.md#实例探测与模型发现) |
| `provider_models_discover` | 已保存实例，查询 HTTP 模型列表 | 只读候选 `ids` 和 `state` |
| `official_setup_check` | 添加前按 `product` 检查默认安装，仅限 `codex` 和 `antigravity`，不接受路径、凭据或命令参数 | `product`、`checked_at`、`local`、`verified_version` 和 `policy`。按默认完全授权只读检查默认程序与本机配置，不验证账号或项目权限 |
| `official_models_discover` | `product` 为 `codex`、`claude` 或 `antigravity`，按默认程序、`installation_id` 或已保存的 `provider_id` 与 `expected_revision` 查询 | 安装版本、所选项、模型及强度、状态与可选登录类型。仅已核验的 CLI 可返回供保存的绝对路径 |
| `official_cli_check` | 已保存实例，`check_upstream` 默认 `false` | [产品、本机版本、已验证版本、兼容性和上游更新提示](configuration.md#官方-cli-版本检查) |
| `official_account_read` | 已保存的 `provider_id` 和 `expected_revision` | `product`、`state`、`auth_type`、`plan` 和可选 `masked_email`，按实例与修订核对 |
| `official_cli_update_preview` | `expected_revision`，可选 `provider_id`，省略时汇总所有启用的官方实例 | `plan_id`、平台及按安装聚合的 `items`，含共享实例、来源、验证结果、目标版本和指引 |
| `official_cli_update_apply` | 仅凭 `plan_id` 和 `expected_revision` 确认 | 原计划各安装的结果、可用的执行后版本和摘要状态 |
| `acp_inspect` | 仅已保存的 `local-command`，必填 `provider_id`、`expected_revision` 和绝对路径 `workspace` | 程序自报的名称、版本、协议、原生恢复方式、能力、认证方法、当前可选项或失败原因 |
| `model_metadata_refresh` | 匿名刷新基础限额，设 `full_catalog: true` 时同时获取服务商限额和参考价格，无实例参数 | [模型数、缓存状态和生效范围](configuration.md#模型元数据) |
| `preset_models_discover` | [预置 HTTP 提供商](provider-protocols.md#保存前查询预置模型)，仅接受固定预置名和本次输入的密钥，可指定超时 | `preset_id`、`ids`、`state` 和可选原因码，查询不写配置 |

服务端依次核验 `instance_id`、能力及专属参数，失败分别返回 `instance_changed`、`unsupported_command`、`protocol_error`。成功结果以命令名包裹，除 `acp_inspect` 外含 UTC RFC3339Nano 的 `checked_at`。错误用固定码和可选的结构化失败对象表示，不透传凭据、路径、响应正文或底层诊断。[参数与派发](../../internal/localipc/inspection.go) · [结果格式](../../internal/localipc/inspection_result.go)

单实例 `provider_probe`、`provider_models_discover` 和 `official_cli_check`要求 `provider_id`，可带 `expected_revision`。Core 在配置锁内读取同一版声明和所选实例的凭据，随后释放锁。版本过期返回 `config_conflict`，实例不存在返回 `unknown_provider`。结果附 `provider_id` 和 `saved_revision`。检查不依赖运行快照，也不要求其他实例的主模型密钥可用。这些命令不接受客户端另传的地址、请求头、凭据或程序路径。[实例解析](../../internal/providerconfig/inspection.go)

Core 接受整数 `timeout_ms`，目录刷新等检查为 1–30000 毫秒，默认 10000。官方 CLI 更新执行为 1–180000 毫秒，默认 150000。所有分页共用一个截止时间。每代 Core 同时最多执行 4 项，同一实例或同一预置最多 1 项，官方模型查询按产品互斥，公共目录刷新最多 1 项。满额立即返回 `inspection_busy`。到期、取消和 Core 关闭分别对应 `deadline_exceeded`、`cancelled` 和 `core_closing`。[并发与取消](../../internal/core/inspection_lifecycle.go)

[账户查询](../../internal/core/inspection_account.go)读取已保存的官方声明，使用受限的本机程序查询 Codex 或 Claude Code，返回前再次核对修订。状态为 `ok`、`unknown`、`signed_out` 或 `unsupported`。原始邮箱和凭据不进入桌面，脱敏账户观察不写诊断与任务历史。

[更新预览与执行](../../internal/core/inspection_cli_update.go)使用同一互斥槽。预览最多处理 256 个启用的官方实例，按解析出的安装位置聚合。单实例预览也列出共享该位置的其他启用实例，来源或版本约束有冲突时仅可手动处理。通用 ACP 不启动程序。最近的计划在本代 Core 内存中保留五分钟，确认后执行前消费。每个可更新项重新核对安装、占用状态、修订和目标。仅[校验通过的 Windows x64 Codex npm 安装](../../internal/platform/agentenv/update.go)可用指定的 npm 入口安装固定版本。执行结束后复核实际程序。目标版本由 Core 决定，客户端不能指定包、地址、路径或脚本。

`acp_inspect` 从已保存的修订读取程序和参数，不能传入临时命令。Core 在指定项目启动进程，进行 `initialize`，有 `session/options` 能力时直接查询，否则用 `session/new` 并在支持时 `session/close`，不发 `session/prompt`，不提供客户端工具。返回前复核项目身份和配置修订，变动时丢弃结果，不自动检查新程序。检查结果不能证明真实对话、审批或续接可用。[检查入口](../../internal/core/inspection_acp.go) · [查询协议](../../internal/localipc/inspection_acp.go) · [驱动探测](../../internal/driver/acp/local.go)

成功报告的 `protocol_version` 为 1。`capabilities` 含 16 个布尔字段，即 `load`、`resume`、`list`、`close`、`delete`、`options`、`title`、`system_prompt`、`override`、`additional_directories`、`image`、`audio`、`embedded_context`、`http`、`sse`、`logout`。`override` 依赖 `system_prompt`。`resume_method` 依次取 `session/resume`、`session/load`，均不支持时为空。`auth_methods` 列出脱敏的 `id`、`name`、`type`，ID 唯一。`terminal` 只提示用户在终端登录，不传给 `authenticate`。

选项 `type` 为 `select`、`boolean` 或 `legacy`。布尔项按顺序列出字符串 `true`、`false`。旧式项仅允许 `id` 与 `category` 同为 `model` 或 `mode`。失败报告无选项，`reason` 与 `failure.code` 相同，超时可用 `deadline_exceeded` 细分 `command_failed`。只有协议版本 1 的 `rpc_authentication` 失败可保留握手信息和认证方式。桌面复核连接、项目、实例与配置修订后才使用识图声明。[桥接校验](../../desktop/src-tauri/src/wire/types/inspection.rs) · [检查面板](../../desktop/ui/src/acp-models.ts)

`official_models_discover` 在每次请求时重新匹配本机程序并核实来源和版本。已保存实例的 ID 和修订号须成对提供并随结果返回，不能与安装 ID 混用。Core 仅核对该修订中的官方实例声明。传入 HTTP 实例时返回 `unsupported`，不解析其密钥和请求头引用。最多返回 32 个程序和 1024 个模型。主窗不能传入自选路径、命令参数、地址或密钥。受管查询使用独立的非项目目录，不创建会话，不提交用户消息。[返回前](../../internal/core/inspection_official_models.go)复核保存修订，拒绝含已知凭据或敏感凭据格式的响应。路径、原始响应、账号和模型名不记入诊断日志。

- Codex 查询使用 `read-only` 沙箱，不沿用对话的完全授权。调用 `account/read` 和 `model/list`，包含隐藏项并按 `nextCursor` 续页。[官方目录](https://github.com/openai/codex/blob/rust-v0.177.4/codex-rs/app-server/src/request_processors/catalog_processor.rs#L302-L357)可能使用缓存。读取每个模型的 `supportedReasoningEfforts[].reasoningEffort`，只标出确实在列表内的 `defaultReasoningEffort`。[同 ID 项优先保留可见行](../../internal/driver/codex/discovery.go)，不拼接各行的档位。若为模型设置强度，实际对话通过 `turn/start.effort` 指定。
- Claude Code 通过 SDK 的 `initialize` 控制回包读取 `models[].value` 与对应的 `supportedEffortLevels`。若提供了 `supportsEffort`，只在其为真时采用该列表。单独的布尔值不能生成档位。[目录解析](../../internal/driver/claude/discovery.go)。发起对话时按明确选择传入 [`--effort`](https://code.claude.com/docs/en/cli-reference)。
- Antigravity CLI 使用 [`agy --output-format json models`](https://antigravity.google/docs/models/)。Windows 上仅查询时使用私有临时主目录，通过系统钥匙串复用登录，避免加载桌面端的插件和钩子。仍核对本机的认证范围、服务商和环境覆盖，对话策略保持不变。界面仅折叠名称与后缀吻合的强度变体，保存原始 ID，调用时将其完整传给 `--model`。

**Codex 提供方核对。** 本机登录的普通轮次和只读查询都通过 [`modelProvider/list`](../../internal/driver/codex/driver.go) 核对默认提供方和每行的 ID。所选 ID 必须与默认 ID 一致且只出现一次。所选行的 `baseUrl` 必须精确匹配，未设置基址时可省略、返回 `null` 或空字符串。其他行的 ID 确认后，忽略其 `baseUrl` 类型。隔离路由仍检查每行的端点类型。

**Codex 只读查询。** 模型、账户和配额查询共用 `CodexDiscovery` 的[生效配置检查](../../internal/driver/codex/driver.go)。[RPC 解码](../../internal/driver/codex/rpc.go)拒绝消息内任一对象的重复键。RPC 信封字段、下述 Hooks 开关和各级字段名都须按原大小写拼写。

`config/read` 返回的 `config.features.hooks` 必须为 `false`。`plugin_hooks` 如有也必须为 `false`。同级的 `codex_hooks` 可与 `hooks` 并存，只接受 `false` 或仅含 `enabled: false` 的开关表。`configRequirements/read` 可返回 `requirements: null` 或不要求这些开关。如在 `requirements.featureRequirements` 中指定，三个开关各自只接受布尔值 `false`。

允许省略 `config.hooks`、返回 `null` 或空对象。非空对象只可包含以下两类[停用记录](../../internal/driver/codex/config_hooks.go)，可同时出现。

- `state` 必须是对象，每条记录也必须是对象，只能含可选的 `enabled: false` 和可选的字符串 `trusted_hash`、`trusted_content_hash`。
- 直接列在 `config.hooks` 下的事件只接受空数组。事件名以 ASCII 大写字母开头，其余字符只能是 ASCII 字母或数字。新事件如 `FutureEvent`、`PreMCPRequestV2` 也适用。已知事件须保持原拼写，如 `PreToolUse`。仅大小写不同的事件名不得同时出现。

命令、处理器、匹配器、策略、开关和托管目录等配置名不能用作事件名。启用记录、未知状态字段、非空事件或用 `null`、`{}` 代替事件数组均不通过检查。插件、MCP、Apps、`notify`、沙箱和托管要求仍需逐项核实。此规则不适用于实际轮次或 `CodexRoute`。

**模型查询的失败证据。** IPC 2.0 沿用六个能力组。仅 `official_models_discover` 的 Codex 命令错误和 `product=codex`、`state=failed` 的报告可附一个 [`failure.check`](configuration.md#codex-模型查询失败)。其余五项须同时为 `source=codex`、`category=driver`、`code=protocol_invalid`、`stage=protocol`、`retryable=false`。[驱动](../../internal/driver/codex/discovery.go)按实际失败点区分握手中的 RPC 消息、结果结构、产品与版本标识、账号目录及消息收发。[Core](../../internal/core/inspection_official_models.go)仅在拒绝模型结果时标记 `result_validation`。缺少证据就省略，保留原有认证、权限、版本、RPC 拒绝及数字码、进程、取消和超时错误。独立账户和配额查询、对话轮次及隔离路由均不附此项。

要单独取消一项检查，Go 客户端可用 `OpenInspection` 另开同代专用短连接，按该连接的握手结果调用。关闭短连接即可取消其上的检查，主连接的订阅和活动轮次继续。这些操作均不留存可重取的写回执。缓存原子替换后即使断连也不会回滚，刷新请求发出后若结果无法确认，Go 客户端返回 `run_unresolved`，不会自动重放。[Go 客户端](../../internal/coreclient/inspection.go)

### 诊断日志查询与订阅

持久和临时 Core 都提供独立的 `diagnostics` 组。客户端另开一条连接到同一 `instance_id` 的专线，只协商此能力。专线仅接受 `ping` 和下表三项命令，握手后每帧含 4 字节长度头最多 1 MiB。持久 TUI 在用户打开[诊断日志](usage.md#诊断日志)时才建立[专线](../../internal/coreclient/logs.go)。轮次 CLI 和临时 TUI 不请求此能力。[能力协商](../../internal/localipc/protocol.go) · [命令和帧](../../internal/localipc/logs.go)

| 命令 | 参数 | 成功回执及后续帧 |
| --- | --- | --- |
| `logs_query` | 可选过滤条件、`head_seq`、`after_seq` 或 `before_seq`、`limit` | `value.logs_page` 含 `head_seq`、`floor_seq`、`entries`、`has_more`、`ingress_dropped`，按需返回续查游标及 `gap` |
| `logs_subscribe` | 可选过滤条件 | 原子登记订阅并取得当前已发布的最大序号 `H`，先返回 `value.logs_subscription`，其中 `subscription_id` 等于本次 `request_id`，`head_seq` 为 `H`。随后只推送 `seq > H` 的匹配记录，`kind=log_entry` 帧包含 `subscription_id` 和 `entry` |
| `logs_unsubscribe` | `subscription_id` | 只撤销本连接的订阅，重复撤销也返回 `value={}`。确认后停止该 ID 的推送，断连自动释放订阅 |

对信封合法的日志请求，服务端依次检查实例、能力、专线、专属参数。对应错误为 `instance_changed`、`unsupported_command`、`diagnostics_connection_required` 和 `protocol_error`。参数错误会关闭专线，检查未通过时不调用宿主。[参数解析](../../internal/localipc/request.go)

每条专线只允许一个活动订阅。在同一连接上以相同请求 ID 和参数重试，只取回原确认，不会重启已结束的订阅。同 ID 改参或另开第二个活动订阅返回 `request_id_conflict`。每条专线最多记住 4096 个已接受的订阅 ID，满后新订阅返回 `idempotency_full`。[连接与订阅](../../internal/localipc/logs_connection.go)

**历史翻页**

查询与订阅都可按 `level`、`component`、`tree_id`（32 位小写十六进制）精确匹配，多个条件取交集。查询的 `head_seq` 指定上界 `H`（含），默认为当前已发布的最大序号。无游标从最新页开始，`after_seq` 向新、`before_seq` 向旧，二者互斥且排除游标本身。上界超过当前最大序号或游标超过 `H` 时返回 `cursor_ahead`。序号使用[规范十进制字符串](database.md#core-诊断日志)，从头顺序查询用 `after_seq="0"`。

`limit` 为 1–256，默认 64。每页最多检查 256 条原始记录，匹配结果始终按序号升序返回。`has_more=true` 表示该方向还有保留记录待查。即使过滤后为空页，也须保持 `H` 和过滤条件不变，按 `next_after_seq` 或 `next_before_seq` 继续。续查游标指向最后检查的记录。整帧放不下的第一条留给下一页。[分页实现](../../internal/core/diagnostics_query.go)

**缺口与丢弃**

固定 `H` 不会阻止轮转。`floor_seq` 是截至 `H` 已淘汰的最大序号，初值为 `"0"`。查到淘汰区间时，页内 `gap` 的 `code` 为 `cursor_expired`，只覆盖请求范围。若已淘汰至 40，`after_seq="39"` 报缺口 `[40,40]`，`after_seq="40"` 则从 41 开始。

当订阅尚未读取的条目被 1024 条实时环覆盖时，先发带 `subscription_id` 的 `kind=log_gap`（`code=slow_consumer`），再续发保留条目。两类缺口都表示无法核实的全局闭区间 `[from_seq,to_seq]`。正常过滤跳号不产生缺口。入口满载丢弃的记录没有序号，另看本代累计值 `ingress_dropped`。

**Go 客户端接续**

`Client.OpenLogs` 独立握手并核对主连接实例。临时宿主用 `DialEphemeralLogs` 开同代辅助 `net.Pipe`，关闭辅助管道只释放该连接与订阅，主连接断开或宿主取消会关闭临时 Core。[临时连接](../../internal/core/ephemeral.go) · [Go 日志客户端](../../internal/coreclient/logs.go)

1. 用 `Subscribe` 取得 `H`。`Next` 以相同过滤条件从上次实际应用的序号向新补查至 `H`，随后交付 `H` 之后的实时条目或缺口。单独调用 `Query` 不推进订阅。
2. 每条记录或缺口处理成功后才保存 `LogItem.Cursor`，缺口游标指向 `to_seq`。游标只用于相同配置目录、存储模式和过滤条件。`Unsubscribe` 确认后丢弃未读项。
3. 断线后显式重开专线并重订。若 Core 换代，先重新握手主连接。持久模式可续查同目录保留的历史。临时模式须在初始游标设置 `LogCursor.Ephemeral=true`，换代自动从零开始。[订阅与补查](../../internal/coreclient/logs_stream.go)

除 `Close` 外须串行调用。等待回执时 Go 客户端最多暂存 96 帧推送，超出返回 `ErrSlowConsumer` 并关闭专线。取消正在等待的 I/O 或服务端写超时也只关闭专线。若存储故障，服务端发送 `code=diagnostics_unavailable` 的错误帧终止已确认的订阅，`request_id` 为该订阅 ID。Go 客户端仅保留允许的错误码，未知对端错误归为 `command_failed`。

### 最近根查询

协商 `core` 后可发送 `latest_root` 只读请求。`params` 只含 `workspace`，须为现有目录的绝对路径。空路径、相对路径、缺失目录或普通文件返回 `invalid_workspace`，字段格式错误返回 `protocol_error`。能力由双方声明，未协商时客户端在写帧前、服务端在解析查询参数前返回 `unsupported_command`。旧实例请求返回 `instance_changed`，Core 关停时查询返回 `core_closing`。[查询协议](../../internal/localipc/request.go) · [能力门控](../../internal/localipc/protocol.go)

`latest_root` 与 `list_roots` 均在选取最近根之前跳过已归档树。置顶不改变排序规则。只有已归档树时视为无匹配，若另有无法排除的坏树则返回 `storage_error`。

结果 `{"root_id":"<ID>"}` 中的 ID 是 32 位小写十六进制 v2 树 ID。干净的无匹配返回 `{"root_id":""}`。找到健康匹配且有无法排除的坏树时，结果带 `"partial":true` 和非空 `root_id`。存在无法排除的坏树且没有健康匹配时返回 `storage_error`。每次查询都读取当次所见的提交边界，相同请求 ID 可以重查且无需写回执。[根查询实现](../../internal/core/latest_root.go) · [数据库查询](database.md#最近树查询)

### 工作区根列表查询

`list_roots` 和 `root_view` 同属 `core` 组。`params` 仅含字符串 `workspace`，须为现有目录的绝对路径。缺少能力时客户端在写帧前、服务端在解参数前返回 `unsupported_command`，旧实例优先返回 `instance_changed`。未知、重复、缺失或错型字段返回 `protocol_error`，非法目录返回 `invalid_workspace`。[能力门控](../../internal/localipc/protocol.go) · [查询格式](../../internal/localipc/list_roots.go)

成功结果包含 `roots`、`truncated` 和 `partial`。每项包含 32 位小写十六进制 `root_id`、UTC RFC3339Nano `updated_at` 和可选的 `tree_kind`，按末条已提交事件时间降序排列，同刻按 ID 升序。第 51 个健康匹配使 `truncated` 为 `true`，恰好 50 个时为 `false`。有健康匹配且存在无法排除的坏树时，`partial` 为 `true`，可与 `truncated` 同时出现。无健康匹配但存在无法排除的坏树时返回 `storage_error`。干净的空结果为 `{"roots":[],"truncated":false,"partial":false}`。[数据库查询](database.md#最近树查询)

相同请求 ID 可重新读取当前提交边界，查询不占用写回执。返回结果最多含 50 个唯一 ID，最长 64 字节请求 ID 对应的整帧仍小于 1 MiB。宿主结果非法时返回 `invalid_result`，Core 关停时返回 `core_closing`。[Core 列表查询](../../internal/core/list_roots.go) · [帧编解码](../../internal/localipc/frame.go)

### 工作区与会话管理

持久和临时 Core 通过 `core` 组提供项目和会话列表、会话管理、归档、置顶、失租裁决、[任务历史和取消](#任务历史与取消)。请求信封有效时，服务端依次校验 `instance_id`、方法和选项所需的能力、专属参数，失败分别为 `instance_changed`、`unsupported_command`、`protocol_error`。Go 客户端在发帧前检查能力。列表和历史读取不占用写回执。临时 Core 只操作本实例的内存会话和输入。[能力表](../../internal/core/core.go) · [能力协商](../../internal/localipc/protocol.go) · [终端使用范围](usage.md#会话管理与输入历史)

`core` 提供两种只读列表。[Windows 桌面侧栏](installation.md#查看线程与任务树)用它们浏览项目和按标题打开会话。TUI 用 `list_roots` 列出当前工作区的最近会话，按 `Ctrl+S` → `Tab` 进入[跨项目会话目录](usage.md#跨项目会话目录)，按页读取项目和普通会话。待办与失败只汇总所选项目已加载的范围。准备星链时用 `list_workspaces` [选择工作目录](usage.md#从预设或已有星链启动)。跨项目查看星链用 `list_workflow_sessions`，另需 `workflows`。轮次 CLI 不查询项目和星链目录。索引每页重新扫描当前集合，`limit` 为 1–50，默认 50。若 `truncated=true`，下一页用返回的游标从末项之后继续。

| 方法与参数 | 列表和每项字段 | 下一页游标 |
| --- | --- | --- |
| `list_workspaces(after_key?, limit?)` | `workspaces` 按 `workspace_key` 升序排列，另含 `workspace`、`updated_at`、`tree_count` | `next_after_key` |
| `list_sessions(workspace, after_id?, limit?, archived?, include_model?)` | `sessions` 按 `tree_id` 升序排列，另含 `title`、`updated_at`、`head_seq`，可选 `tree_kind`、`archived_at`、`pinned_at`、`agent`、`state` 和 `model_ref` | `next_after_id` |

`list_sessions` 省略 `archived` 时只列未归档树。传 `true` 时只列已归档树，返回 `archived_at`。未归档的置顶项附 `pinned_at`。筛选先于分页，桌面端和 TUI 会话目录在已加载范围内优先显示置顶项，最近列表仍按活动时间排序。`list_workspaces` 仍包含只有归档树的项目。

开启[侧栏模型名](configuration.md#工作台偏好)后，`list_sessions` 和 `list_workflow_sessions` 才带 `include_model: true`。Core 按本页各树的 `head_seq` [批量核对根绑定](../../internal/core/session_model.go)，从普通根启动、根候选切换或已签收的交接取得 `model_ref`。并发换头或依据不足时省略该字段。桌面优先使用同一树已同步的更新绑定，无须逐条查询详情。

`list_roots` 的 `RootSummary`、`list_sessions` 的 `SessionSummary` 和 `root_view` 的 `RootViewSnapshot` 共用可选 `tree_kind`。Core 从已有的工作流标记投影 `agent` 或 `workflow`，桌面把缺省值当作 `agent`。`list_sessions` 的每条摘要还返回以下两项。请求参数不变，不增加逐行详情请求或订阅，不返回后端私有绑定。[Go 协议](../../internal/localipc/workspace_index.go) · [Rust 类型](../../desktop/src-tauri/src/wire/types.rs) · [前端校验](../../desktop/ui/src/types.ts)

- `agent` 是[固定树头的生效 Agent](database.md#工作区与会话标题)，取 `native`、`codex`、`claude`、`antigravity`、`kimi-code`、`local-command` 或 `unknown`。
- `state` 是该树最近根轮的状态，取 `running`、`waiting`、`completed`、`failed`、`cancelled`、`unresolved` 或 `unknown`。

`workspace` 须为现有目录的绝对路径。工作区统计按已核验目录归并，会话列表按工作区、归档状态和树 ID 索引分页。结果只反映对应查询范围。无法核实部分候选时设置 `partial`，范围内仅有坏候选时返回 `storage_error`。`truncated` 独立表示还有下一页。[目录归并与标题](database.md#工作区与会话标题) · [Go 列表查询](../../internal/coreclient/workspace_index.go)

角色用量与单项目工作流记录使用下表前两项 IPC 2.0 只读查询。两者按树 ID 向后翻页，`limit` 限制本页检查的树数，默认和上限均为 50。结果只要带有 `next_after_id` 就需继续翻页，包括本页没有角色数据的情况。遇到损坏记录或读取途中被删除的树，结果标记 `partial=true`。每棵树按本次读取锁定的日志位置独立回放，成功后才合入。查询不加载后端私有会话，也不创建新订阅。[查询协议](../../internal/localipc/execution_index.go) · [执行索引](../../internal/core/execution_index.go)

| 方法 | 能力组 | 返回内容 |
| --- | --- | --- |
| `profile_usage(after_id?, limit?)` | `profiles` | 所有已记录项目的 `usage`。按角色类型、作用域和 ID 汇总，工作区和项目层还区分 `workspace_key`。每项含十进制字符串 `calls`、`reported_calls` 和可选的 `total_tokens`。`calls` 按实际启动的执行计次，续接启动另计，重新获槽和角色候选切换不重复计次。`reported_calls` 只计上报过正数 Token 的执行，零值和仅上报费用的记录仍保留在树中。客户端合并所有页后再计算占比。[统计口径](../../internal/core/profile_usage.go) |
| `list_workflow_runs(workspace, after_id?, limit?)` | `workflows` | 仅返回当前项目未归档的 `runs`，包含工作流引用、树与轮次标识、更新时间、执行状态以及适用的待处理事项和当前节点。`interaction_pending` 标记活动轮是否有待处理的审批或提问，无交互正文。失租和流程决策优先显示，判定与[完整执行图](../../internal/core/workflow_view.go)相同。 |
| `list_workflow_sessions(view, after_id?, limit?, include_model?)` | `workflows` 和 `core` | 跨已登记项目读取 `workflow_sessions`。按 `active`、`ended` 或 `archived` 筛选，再按树 ID 分页，每页最多 50 条。含项目、分支、目录、树头、标题、工作流名和状态等摘要，可选 `model_ref`。 |

[群星会话查询](../../internal/core/workflow_sessions.go)按目录核对索引，批量读取[末轮记录](../../internal/session/sqlite_workflow_sessions.go)，不逐条订阅或重放整棵树。工作流名取启动时冻结的版本。仅已完成和已终止算作结束，轮间等待仍在活动列表中。页面可能返回 `partial` 或 `next_after_id`，不能以缺行推断任务结束或删除。[状态判定](../../internal/core/workflow_session_status.go) · [分页字段](../../internal/localipc/workflow_sessions.go)

以下会话管理命令都需要 `core`，并传 `workspace`、`tree_id` 和 `base_head_seq`（取列表或首屏的 `head_seq`）。Core 在同一树锁下检查归属与树头。树头变化返回 `head_conflict`，须重读。准备、运行或收尾仍有租约时返回 `run_busy`。除失租裁决外均要求空闲，活动轮失租时返回 `run_unresolved`。[参数与能力](../../internal/localipc/session_manage.go) · [状态检查](../../internal/core/session_manage.go)

| 命令 | 其他参数 | 效果 |
| --- | --- | --- |
| `rename_root` | `title` | 改名并更新树头和活动时间。 |
| `set_root_pinned` | 布尔 `pinned` | 置顶或取消置顶，写入 `root.pinned` / `root.unpinned`。 |
| `set_root_archived` | 布尔 `archived` | 归档或恢复，写入 `root.archived` / `root.unarchived`。未结束或待决策的工作流不能归档。归档清除置顶，恢复不会重新置顶。 |
| `delete_root` | 无 | 仅永久删除已归档树，未归档返回 `not_archived`。也可按原基准继续清理已移出的树。 |
| `resolve_root_run` | `confirmed=true`，`state` 为 `failed` 或 `cancelled` | 仅裁决普通会话中旧 Core 留下、已无租约且尚无终态的活动轮。工作流须用 [`workflow_resolve_run`](#挂起决策与失租裁决)。 |

已归档树可按 ID 读取，恢复前拒绝续轮、交接、改名、置顶及资料修改（`session_archived`）。在相同树头请求已有的归档或置顶状态不会追加重复事件。普通失租轮须先由用户核实外部进程已经停止。裁决只[提交原轮终态](database.md#会话归档与置顶)，不停止进程、不回滚改动，也不启动新轮。

标题须为非空白单行文本，限 1–64 个 Unicode 码点、最多 256 个 UTF-8 字节，不含控制符。命中敏感内容时返回 `invalid_title`。删除在清理完成后才返回成功。若返回 `delete_incomplete`，请保留原工作区、树 ID 和基准树头，换用**新请求 ID** 继续清理。[删除范围与恢复](database.md#会话删除) · [Go 会话管理](../../internal/coreclient/session_manage.go)

### 模型用量查询

逐轮统计复用[历史读取](../../internal/core/root_history.go)的授权与冷装载流程。Core 在树锁内核对可见轮次和起止序号，释放锁后顺序读取该轮事件。尚未装载的树仍需先校验整树。翻页沿用同一个截止序号，查看新进展时重新查询。

主连接的 `turn_usage(workspace, tree_id, run_id, head_seq, offset?)` 属于 `profiles`，还需 `core`。持久和临时模式均可按需查询。[Core](../../internal/core/turn_usage.go) 核对工作区、轮次可见性和树头，读取至指定树头或轮末，以较早者为准。`value.turn_usage` 回显树、轮、树头和偏移，包含轮次起始序号、状态、生效选择、可选交接状态、整轮汇总和 1–64 行尝试记录。序号和计数用十进制字符串，首个偏移默认为 `"0"`。后续页保持树头不变，沿用返回的 `next_offset`，末页省略。整轮汇总不随翻页累加。子任务的 `admission_seq` 是执行号，`start_seq` 是尝试起始，`first_call_seq` 标记该组首次模型调用。未启动时省略尝试起始，未上报用量时保留未知值。[协议校验](../../internal/localipc/turn_usage.go) · [桌面详情](../../desktop/ui/src/turn-usage.ts)

`profiles` 组的 `model_usage` 接受 UTC 日期 `date_from`、`date_to`、64 位十六进制项目键 `workspace_id`、`provider_id`、`model_id`、`purpose`、`after_id` 和 `limit`，均可省略。用途为 `chat`、`role`、`subtask`、`workflow`、`compact`、`handoff`、`drawing`、`routing`。首请求省略游标，后续原样传回 `next_after_id`，直至省略。每页最多检查 50 条独立选模记录或任务树。即使本页为空也可能还有下一页。任一页 `partial=true` 均需提示统计不完整。

桌面端[模型与缓存页](../../desktop/ui/src/model-usage.ts)按执行时的实例、完整模型引用、实际模型 ID 和用途合并各页 `model_usage`。TUI 的[模型与缓存](usage.md#终端用量与配额)只显示当前页小计。调用数、Token 和金额使用十进制字符串，客户端以整数无损累加。报告覆盖率取 `usage_reported_calls / calls`，缓存样本覆盖率取 `cache_sample_calls / calls`。命中率按样本 `cache_sample_read_tokens` 总和除以 `cache_sample_denominator_tokens` 总和计算。仅纳入能确定非缓存输入、缓存读和缓存写口径且分母为正的样本。未上报 Token 字段显式返回 `null`，明确零值保留为 `"0"`。结果可附 `workspace_keys` 列出本次匹配到的项目键（含仅存在独立选模记录的项目）。[协议](../../internal/localipc/model_usage.go) · [固定树头与整树合并](../../internal/core/model_usage.go) · [存储](database.md#模型调用与独立选模)

`model_usage` 分组、`turn_usage` 整轮和各组均将服务商实报与估算分开。实报 `costs_micros` 按币种记录百万分之一货币单位，估算 `estimated_usd_micros` 只记微美元。`reported_cost_calls` 与 `estimated_cost_calls` 分别计入两类小计的调用数，以全部调用为覆盖率分母。每次调用最多属于一类，实报零优先。没有实报时，模型页的币种表为空，逐轮页省略该表。没有估算时省略估算金额和计数。逐轮翻页核对同一树头下的金额和计数，不重复累加整轮费用。[桌面展示](../../desktop/ui/src/usage-display.ts)

[按次估算](../../internal/core/model_cost.go)用非缓存输入、缓存读、缓存写三项之和选择上下文档位。总输入严格超过某个阈值才进入该档，整次调用使用同一档的单价。计价时三项各算一次，未拆分的输入不能套用不同的缓存费率。推理已包含在输出中时，按对应单价拆出，缺少单独推理价时按输出价计一次。Gemini 直连的候选输出和思考是两项，须与输入及总量核对一致。所有分项用每百万 Token 的美元单价精确相乘，合计后仅一次四舍五入到微美元。查询只读取[调用时保存的报价](database.md#模型调用与独立选模)。

### 项目 Git 改动查询

`workspace_git_summary` 是持久 Core 的独立只读能力。窗口传当前实例和项目根目录，返回分支与短 SHA、分离头或首次提交前状态，按已跟踪文件相对 `HEAD` 的净差异统计增删行，首次提交前以空树为基准。未跟踪文件仅计数量。父仓与目录下一级独立子仓分别统计，包含被忽略的独立仓。逐仓核验目录、Git 元数据和边界。冲突、二进制、截断、不可读、子仓数量超限以 `incomplete` 和 `incomplete_reasons` 标注。[只读汇总](../../internal/core/workspace_git_summary.go) · [项目概览](../../desktop/ui/src/workspace-status.ts)

持久 Core 通过 `inspection` 组提供 `workspace_diff`。同名只读请求只接受 `workspace` 和可选的 `entry_id`。项目须为本机 Git 工作树根目录，已登记的独立工作树也可打开。查询无需会话，不打开模型或引擎。列表和预览均取当前 Git 状态，包含对话开始前已有的改动，无法据此判断改动来自哪次任务。[请求与回包](../../internal/localipc/workspace_diff.go) · [Go 客户端](../../internal/coreclient/workspace_diff.go)

| `value.workspace_diff` 字段 | 范围 |
| --- | --- |
| `staged` | HEAD 到暂存区。首次提交前与空树比较。 |
| `unstaged` | 暂存区到工作区。同一文件可以同时出现在两组中。冲突只在本组标为 `U`。 |
| `untracked` | 仅含未跟踪文件的相对路径，不提供正文或预览 ID。 |
| `truncated` | 清单达到限制时为真。只保留完整记录。 |
| `preview` | 请求给出条目 ID 时返回。仅 `text` 含差异正文，其他类型为 `binary`、`too_large` 或 `metadata`。 |

已跟踪条目提供路径、状态和可选的预览 ID。改名按删除和新增列出。普通文件与目录互换时，原路径下已删除的文件仍列为删除，预览不会读取替换项的内容。只有带 ID 的条目可预览。Core 每次重读清单，按工作区身份、分组和 Git 状态记录核对 ID，失配返回 `diff_stale`。ID 不代表文件内容版本，预览反映点击时的状态，多条 Git 命令不构成原子快照。[分组与预览](../../internal/core/workspace_diff.go)

单次查询限 30 秒。清单最多 512 项，路径合计最多 64 KiB。单侧文件超过 8 MiB 或补丁超过 64 KiB 时只返回过大标记。Core 在仓内调用 Git 前核实管理目录和配置，检查松散对象、包文件、索引和引用路径，拒绝符号链接和 Windows 重解析点。检查只读取这些目录项的元数据，分批进行，计入同一次查询的时限。Git 调用禁止外部差异命令、文本转换、过滤器、自动补取和可选索引写入。非仓库或项目为仓内子目录时返回 `not_git_root`，仓库安全检查未通过时返回 `unsafe_repository`。读取失败和清单为空分别处理。路径和差异不进入会话、模型或日志。[Git 调用边界](../../internal/core/workspace_diff_git.go)

### 根线程首屏查询

`root_view` 需要 `core` 组。`params` 仅含现有绝对目录 `workspace` 和 32 位小写十六进制 `tree_id`。缺少所需能力时，客户端在写帧前、服务端在解析查询参数前返回 `unsupported_command`。旧实例 ID 优先返回 `instance_changed`。畸形字段返回 `protocol_error`，非法目录返回 `invalid_workspace`。[能力门控](../../internal/localipc/protocol.go) · [查询格式](../../internal/localipc/root_view.go)

`root_view.effort` 可返回本次生效的强度，`effort_locked` 表示根已绑定模板或属于工作流。没有该能力时省略这两个字段，客户端不能把未知视为允许覆盖。[首屏投影](../../internal/core/root_view.go)

成功响应的 `value` 只有 `root_view`。该对象中的字段来自同一个已提交树头。

| 字段 | 值 |
| --- | --- |
| `tree_id`、`run_id` | 32 位小写十六进制 ID。轮次取当前已提交的活动轮，空闲时取最近已提交轮。 |
| `start_seq`、`head_seq` | 根轮起始序号和当前树头，均为规范十进制字符串，且满足 `1 ≤ start_seq ≤ head_seq`。 |
| `state` | `running`、`completed`、`failed` 或 `cancelled`。根排队和等待人工应答仍属于 `running`。 |
| `archived_at`、`pinned_at` | 可选且互斥。已归档或已置顶时，`core` 组返回相应事件的时间。 |
| `selection` | 当前生效的 `driver`、`provider`、`model`、`role`、`requested_mode`、`effective_mode`、`effective_permission` 和原始 `backend_ref`。 |
| `handoff_state` | 交接轮的 `pending`、`applied` 或 `unconfirmed`。普通轮省略。只有提交 `handoff.applied` 后，根绑定才切换到目标。 |
| `tree_state`、`pending` | 按投影原序返回至多 256 个节点，每节点至多一个审批或提问占位。空数组编码为 `[]`。节点含 `task_id`、`parent_task_id` 和 `state`，根的父 ID 为空字符串。节点快照不含子任务的执行号。待处理项含 `kind`、`id` 和 `task_id`。 |
| `root_reply` | `{text, truncated}`，取主任务的可见正文前缀，最多 8192 UTF-8 字节并保留完整字符。无正文时为 `{"text":"","truncated":false}`。 |

查询缺树、非根记录或目录身份失配均返回无详情的 `not_found`。缺少已记录绑定的过渡树返回 `unsupported_session`。已提交的活动轮缺少本代匹配租约时返回 `run_unresolved`，包括 Core 换代后仍无终态的旧轮。数据库读写失败、提交无法确认或树已被冻结时返回 `storage_error`。关停返回 `core_closing`。[Core 首屏查询](../../internal/core/root_view.go) · [冷树确认](database.md#首屏回放与确认)

首屏查询确认冷树并建立订阅头，客户端可直接调用 `subscribe` 并令 `after_seq=head_seq`，从下一条事件开始接收。游标超出 64 帧或 4 MiB 的历史窗口后，订阅返回快照，客户端可再次查询 `root_view` 以关联轮次与绑定。查询可复用请求 ID 读取新提交，且无需写回执。服务端在编码中计入 JSON 转义，最终结果载荷最多 1 MiB。宿主结果非法返回 `invalid_result`，超出载荷上限返回 `receipt_too_large`。[发布与订阅](../../internal/localipc/subscription.go) · [结果帧](../../internal/localipc/frame.go)

### 轮次检查点与回滚

持久 Core 在提交 `run.started` 前调用 [BeginCheckpoint](../../internal/core/checkpoint.go)，将 Native 写入记录器绑定到实际执行上下文。工具和 Driver 停止后，Core 持有租约，在关停期限内先封存后像，再提交并广播 `run.finished`。快照失败不改变运行结果，失败或缺失的快照不能用于代码还原。行星尝试按实际执行目录和尝试号独立记录。

[本机命令](../../internal/localipc/checkpoint.go) `turn_diff`、`rewind_preview` 和 `rewind_apply` 只在持久 Core 的 `core` 组开放。三者绑定 `workspace`、`tree_id`、`run_id`、`head_seq`。差异按 `offset` 翻页，同页的 `entry_id` 用于读文件。预览不修改代码或对话。应用携带一次性 `token` 和 `scope`，可选 `code`、`conversation`、`both`。树头更新、替换预览、换实例后需重新预览。

[应用回滚](../../internal/core/checkpoint_ipc.go)时，若仍有活动轮、待处理的审批或提问，或投递结果未知，Core 会在树锁内拒绝回滚。两侧均预检后，先逐文件复核并发布代码，再追加审计事件。`code_partial` 表示已发布部分路径、对话未变，`applied` 给出已发布数量。`code_applied_only` 表示代码已还原、审计写入失败且对话未变。`code_applied_log_unknown` 表示代码已还原、审计提交仍需核实。收到 `turn.rewound` 通知后客户端重新获取当前投影。旧树头仍按当时的可见范围读取。

`workflow_gate_preview` 和 `workflow_gate_answer` 属于 `workflows` 组。[授权检查](../../internal/core/workflow_gate_review.go)绑定工作区、树、监督轮、门和审批号。预览按完整输入版本匹配，不能指定磁盘路径。只有拒绝裁决可附私有返工文字。

### 工作区与工具授权

- [选择准入](../../internal/driver/selection.go)按本轮请求、角色和实例上限确定权限。普通手动轮次与交接默认 Full，顶层 [`permissions`](configuration.md#权限档位与工具规则)按快照解析。自动续轮、候选切换、子节点和工作流不得超出各自上限。
- 一级入口通过持久 Core 的 `core` 组调用分支枚举、创建、基准差异和安全清理。Core 核对原项目、基准引用与 OID、工作树标识及当前 Git 登记。清理时检查 Git 报告的修改和未跟踪文件，忽略的构建产物本身不阻止清理。[工作树协议](../../internal/core/root_worktree_ipc.go)
- 桌面 [MCP 管理](../../desktop/ui/src/mcp-settings.ts)按配置版本保存。`mcp_probe` 只探测已保存、已启用的目标，独立于模型工具调用。探测和服务初始化默认限时 30 秒，可在单个服务声明中用 `initialization_timeout_ms` 覆盖。

### 按轮次读取根对话

`core` 组开放 `root_turns`、`root_turn_items` 两条只读命令。两者都要提供 `workspace`、`tree_id` 和固定的 `head_seq`。Core 核实工作区归属，按已确认的[对话投影](../../internal/core/conversation_projection.go)截取截至该树头的记录。若树头位于轮次或连续文本段中间，后面的文字、终态、媒体和告警都不可见。查询不推进订阅游标。[请求与授权](../../internal/localipc/root_turns.go) · [首屏确认](database.md#首屏回放与确认)

- `root_turns` 从最新轮向旧选取，页内按起始序号升序返回。默认 8 轮，`limit` 为 1 至 32。用 `next_before_start_seq` 作为下一页的 `before_start_seq`，不包含游标轮。也可单独给 `run_id` 查一轮，不能与分页参数并用。每轮含起止信息、来源、状态、回复、通知和执行过程摘要。摘要区分思考段、工具调用、进度、结果，以及失败、异常、结果未知、截断的次数和首项位置。[轮次分页](../../internal/core/root_turns.go)
- 单轮正文放不进 1 MiB 整帧时，先返回该轮元数据及 `body_pending=true`，用 `root_turn_items` 补齐。传 `run_id`、`section=body` 或 `process`，从 `item_index="0"`、`offset="0"` 开始，依次使用 `next` 到 `eof=true`。两区独立编号，长文本按 UTF-8 字节偏移在完整字符边界分片。正文区按项序号合并回复与通知，过程区按需读取思考和工具展示记录。[分片预算](../../internal/core/root_turn_items.go)
- 读取输入需显式指定 `include_input=true`，过程区不接受输入请求。轮次页的 `include_media=true` 另需 `media` 组。角色候选记录另需 `profiles` 组，回退和引导通知归 `core` 组。持久树的[轮次索引](database.md#轮次索引)只保存定位和摘要。

### 工具调用关联

客户端在 `core` 组内单独调用只读的 `tool_call_capabilities`，参数和成功结果均为 `{"version":1}`。它和交接能力分别协商。仅当前连接协商成功后新建的订阅、`root_history`、`task_history` 与 `root_turn_items` 查询可收到 `tool_call_seq`。旧 Core 返回 `unsupported_command` 时沿用原格式。重连须重新协商，已有订阅保留建立时的格式。

`tool_call_seq` 是本次 `tool_start` 的事件序号，用正十进制字符串表示。后续 `tool_progress` 和 `tool_end` 沿用它，各事件自己的序号仍决定先后顺序。客户端在同一对话、轮次和任务执行内按此编号配对。某页只有结束记录时也能显示该调用编号。旧记录缺少编号时显示关联不确定，同名或相邻都不足以认定是同一次调用。[协议校验](../../internal/localipc/tool_call.go) · [存储与重放](database.md#轮次索引)

### 根线程历史查询

持久和临时 Core 都在 `core` 组提供 `root_history`。客户端在写帧前、服务端在解析专属参数前核对双方能力。缺少能力返回 `unsupported_command`，旧实例优先返回 `instance_changed`。查询可复用请求 ID，且无需登记写回执。[能力门控](../../internal/localipc/protocol.go) · [类型化查询](../../internal/coreclient/commands.go)

`params` 必含现有绝对目录 `workspace`、`tree_id` 和固定树头 `head_seq`。可选 `run_id` 限制为单轮。ID 使用 32 位小写十六进制。所有序号使用无前导零的十进制字符串。未知、重复、缺失必填字段和同时传入 `before_seq`、`after_seq` 均返回 `protocol_error`。[查询格式](../../internal/localipc/root_history.go)

默认从 `head_seq` 本条向旧读取，`before_seq` 取严格较旧的事件，`after_seq` 取严格较新的事件。可用 `after_seq="0"` 从最早事件开始。方向游标取 0 至 `head_seq`，每页只覆盖固定树头内、所选轮次中的最多 64 条物理事件。Core 先确认根的工作区归属。缺树、非根、工作区失配和固定树头内未知轮次返回无详情的 `not_found`。缺少已记录绑定的过渡树返回 `unsupported_session`，旧实例遗留且无终态的活动轮返回 `run_unresolved`。非法目录返回 `invalid_workspace`，归属核对后的越界返回 `invalid_cursor`，日志或确认失败返回 `storage_error`。[Core 查询](../../internal/core/root_history.go) · [存储与寻址](database.md#根历史寻址)

成功结果的 `value` 仅含 `root_history`，带回 `tree_id`、`head_seq`、查询指定的 `run_id`（如有）、升序 `records` 和 `has_more`。两条续页游标 `next_before_seq`、`next_after_seq` 分别取本页实际覆盖的最小和最大物理序号。若这一段全是内部或子任务记录，`records` 为 `[]`，仍返回游标。`has_more` 表示请求方向仍有物理事件。到达空端点时返回 `records: []`、`has_more: false`，并省略两条游标。Core 从离游标最近的一端加入连续记录，首条放不下的事件留待下一页。按最长 64 字节请求 ID、实际游标和 JSON 转义计量，含 4 字节头的整帧最多 1 MiB。[结果格式](../../internal/localipc/root_history.go) · [分页预算](../../internal/core/root_history.go)

记录含 `seq`、UTC RFC3339Nano `at`、`run_id` 和 `type`。投影 `run.started`、带终态 `state` 的 `run.finished`，以及主任务 `delta`、`thinking`、`assistant_end`、`tool_start`、`tool_progress` 和 `tool_end` 的展示字段。普通根轮收到迟到的官方权限拒绝，或尝试切换的官方备用模型在启动时拒绝权限时，失败的 `run.finished` 可带 `reason=official_permission_unavailable`，不返回原始错误。历史页还会包含 Claude 的 `model_fallback` 提示，`text` 仅为 `session` 或 `local`。无需额外请求参数。工具名 `tool` 取自本条已提交事件，缺名时省略。`ask_user` 工具记录投影类型与工具名，问答详情由人工交互 IPC 按其生命周期提供。[历史投影](../../internal/core/root_history.go) · [人工交互账本](database.md#人工交互账本)

同时协商 `profiles` 时，普通多模型角色的根历史可在首次 `run.started`、`candidate.switched` 和角色候选已耗尽时的 `run.finished` 上返回 `candidate`。它包含原准入序号 `admission_seq`、来源 `source="profile"` 和截至该行的有序 `steps`。每项只列后端、模型引用、强度、原因及重复项对应的序号，不包含未尝试的后续模型。没有候选权限时省略该字段和切换行，翻页仍按原物理序号计算。[公开字段](../../internal/core/candidate_projection.go)

仅当请求显式指定 `include_input=true` 且具备 `core` 组时，Core 才在原有 `run.started` 记录上附加 `input`，每个物理序号仍至多一条记录。独立的 `include_media=true` 另需 `media` 组，只在生成图片的成功 `run.finished` 上附加 `media` 引用。两项均省略或为 `false` 时只需 `core` 组。[输入读取](#任务历史与取消) · [媒体预览](#会话媒体)

#### TUI 历史窗口与流式绘制

TUI 以 `root_view` 返回的 `head_seq` 为历史树头，从该序号发起订阅，随后异步读取截至该树头的首个历史页。最多 8 KiB 的 `root_reply` 先占位，历史页返回后原位替换。实时流按树序号应用 `seq > head_seq` 的事件，与历史页接合。首次读取失败时保留节选、截断提示和实时订阅。历史页只更新展示，订阅进度 `LastApplied`、根绑定和待项沿用各自的更新路径。[订阅接合](../../internal/tui/core_stream.go) · [历史请求与应用](../../internal/tui/core_history.go)

默认跨轮分页，显式指定旧轮时用 `run_id` 限定。通过 `core` 组[按轮次读取](#按轮次读取根对话)，`PgUp` 在顶部用 `before_start_seq` 取更早轮次，`PgDn` 在底部复用已淘汰新页的原请求。有过程记录的轮次结束后默认收成一行，展开时按需读取过程分片。[轮次装配](../../internal/tui/core_turns.go) · [过程详情](../../internal/tui/core_turn_process.go) 窗口最多驻留 3 页、另有最多 1 页在途。窗口已满时从插入方向的另一端淘汰，同步释放该页原始记录与渲染行。回包以当时首个可见内容的树、轮次、源序号和块内位置为滚动锚点，保留输出块的折叠态。视图原先贴底时才随新输出滚底，停在旧页时只保留有界的实时尾部和最新序号。[历史分页](../../internal/tui/core_history.go) · [视口锚点](../../internal/tui/core_viewport.go)

历史回包须匹配 Core 实例、视图代次、树、轮次、固定树头、请求号和方向游标。切换树、`/new`、Core 换代或重新确定树头都会使旧请求失效。读取失败时保留当前页、锚点和可重试游标。[历史请求与应用](../../internal/tui/core_history.go)

实时正文和思考追加到活动缓冲，每个视图代次最多有一个待执行的 50 ms 绘制计时器。普通绘制只处理新增字节、受影响的尾行和可见区域，复用已定稿的 Markdown 渲染缓存。`assistant_end` 将当前回复段定稿为 Markdown，终态或中断收束余段。终端改宽、折叠和插页按影响范围更新缓存。[增量绘制](../../internal/tui/core_output_stream.go) · [输出块定稿](../../internal/tui/core_output.go) · [TUI 使用说明](usage.md#历史与实时输出)

### 读取任务记录

主连接用 `core` 组的 `read_task_notebook(workspace, tree_id, head_seq, section, offset)` 读取[任务记录](installation.md#查看任务记录)。星链会话另需 `workflows`。每次先核实最新树头和工作区，按当前根绑定筛选，客户端不能选择其他接收者、历史树头或来源路径。树头冲突后应重新同步，从首页读取。

回包 `task_notebook` 带原工作区、树 ID、树头、分区和偏移，另有 `version`、`items` 和可选的 `next_offset`。每项含 `seq`、`kind`、`author`、`text`、`version`。按[分片游标](tools.md#任务记录)翻页，切换会话或失去读取权限时清除旧页。桌面阅读不算模型签收，不确认补充要求。[受限查询](../../internal/core/notebook_view.go) · [页面校验](../../internal/localipc/task_notebook.go) · [桌面展示](../../desktop/ui/src/task-notebook.ts)

### 任务历史与取消

协商 `core` 后，调用 `task_history(workspace, tree_id, task_id, head_seq, admission_seq?, before_seq?, after_seq?, include_planet_failure?)`。Core 先核实工作区归属。`value.task_history` 只展示该节点的输入、已公开的助手输出、工具展示字段、生命周期和直属子任务的执行链接。子任务启动前失败的 `task.state` 可带[受限原因码](database.md#任务树准入与重放) `reason`。任务历史还会显示与根历史格式一致的官方回退提示。省略 `admission_seq` 可跨轮查看同一节点的历次执行，传入则只看指定的一次。[历史投影](../../internal/core/task_history.go) · [返回字段](../../internal/localipc/task_history_result.go)

同时具备 `workflows` 时可传 `include_planet_failure:true`。行星执行失败且有明确依据时，对应的 `task_end` 可带 `planet_failure`。这份记录只描述当次执行，重试或更改配置不会改写它。省略请求位不返回明细，旧记录也不根据通用错误码补算。[查看交付失败的原因](installation.md#启动工作流)

完整的 `(tree_id, task_id)` 标识任务，从 `task_id=tree_id` 的主任务开始查。主任务的 `admission_seq` 是 `run.started` 的轮次起始序号，子任务的执行号取 `task.admitted` 的序号。早期 v2 中没有独立准入记录的 Native 叶节点，沿用重放确认的 `task_start` 序号。遇到 `child.admitted` 时，外层 `admission_seq` 属于父任务的本次执行。用该记录的 `run_id`、`child.task_id` 和 `child.admission_seq` 在同一棵树内定位子任务的本次执行，逐级查到更深节点。节点续接会取得新的准入序号。

同时协商 `core` 和 `profiles` 时，任务历史使用与根历史相同的候选字段。子任务的初选、切换和耗尽分别附在自己的 `task.admitted`、`candidate.switched` 和失败的 `task_end` 上。一次执行内的角色候选切换共用原准入序号，每次切换开始新的模型尝试，父页的 `child.admitted` 仅提供链接。

和[根历史](#根线程历史查询)一样，翻页期间固定 `head_seq`。首屏从树头本条向旧读，`before_seq` 和 `after_seq` 互斥且不含游标本身。每页覆盖最多 64 条物理事件，记录升序，含 4 字节头的整帧最多 1 MiB。两个游标分别取实际覆盖的最小和最大序号。即使过滤后 `records=[]`，只要 `has_more=true` 就按方向用 `next_before_seq` 或 `next_after_seq` 续查。[分页实现](../../internal/core/root_history.go)

可读取的 `input` 给出归档字节数 `bytes`，不超过 8 KiB 时附带 `text`。更长时用同一能力调用 `history_input_read(workspace, tree_id, run_id, task_id, admission_seq, head_seq, offset)`。字节偏移 `offset` 从整数 0 开始，每次返回最多 64 KiB 的完整 UTF-8 文本 `text`，用 `next_offset` 续读至 `eof=true`。偏移等于长度时返回空串和 EOF，越过末尾或落在字符内部返回 `invalid_cursor`。身份不匹配或该次没有归档正文时返回 `not_found`。[输入归档与隐私](database.md#输入归档与隐私) · [Go 历史查询](../../internal/coreclient/task_history.go)

`core` 组提供 `cancel_task(workspace, tree_id, run_id, task_id, admission_seq)`。Core 只受理本代活动轮中尚未封闭的子任务执行，取消本次执行及其活动后代，兄弟分支继续，已到期的截止原因优先。主任务、归属或轮次不匹配、旧准入、已在收尾或已完成的执行均返回无详情的 `not_found`。成功回执 `{}` 只表示受理，最终结果以已提交的 `task_end` 或启动前的终态 `task.state` 为准。取消整轮仍用 `cancel_run`。[执行校验](../../internal/core/task_cancel.go) · [取消调度](../../internal/core/scheduler.go) · [Go 命令](../../internal/coreclient/commands.go)

### 运行中引导

引导、历史和树订阅都使用 `core` 组。以下命令均带 `workspace` 与 `tree_id`。[协议字段](../../internal/localipc/steering.go) · [Core 受理与续轮](../../internal/core/steering.go) · [桌面操作](installation.md#运行中发送引导)

| 命令 | 附加参数和结果 |
| --- | --- |
| `get_turn_steers` | 可按 `run_id`、`steer_id` 查询。返回轮次、起始与绑定序号、模式（`live`、`queue`、`disabled`）和最多 16 条引导状态，优先保留未解决的项。 |
| `steer_turn` | 传 `run_id`、十进制字符串 `start_seq`、`binding_seq` 和非空白 UTF-8 原文 `input`（最多 8 KiB）。返回 `steer_id` 和 `queued_seq`，只确认受理。目标已变返回 `steer_stale`，已有 16 条待处理返回 `steer_full`。 |
| `withdraw_steer` | 传 `run_id`、`steer_id`，逐条撤回可撤项。已投递或正在投递等情况返回 `steer_not_withdrawable`。 |

普通文本根轮须有当前租约和有效绑定，交接轮还须确认投递。[Native](../../internal/agent/loop.go) 在循环边界领取原文。[Codex](../../internal/driver/codex/steering.go) 用 `turn/steer` 指向活动轮，等待回执最多 10 秒。只有明确未发出或返回方法不支持（`-32601`）才把这次投递转为排队。超时、断流等无法确认的结果记为 `unknown`，禁止补投。其他后端以及仍可切换备用候选的首轮只排队。

正常完成后，Core 把尚未投递的排队文字按序用空行连接，复核原绑定、权限及相关凭据后只发起一次续轮。失败、中断、存在投递不明项或复核不通过时暂停待发项。恢复不根据历史猜测重发。合并引导续发须满足原线程的查回注册要求，按各条引导的授权交集核对，撤回影响当前绑定时阻止自动续发。[状态转换](../../internal/core/tree_steering.go) · [新轮复核](../../internal/core/turn.go)

### 轮次交接请求

交接查询、准备和提交以及**共享资料**都使用 `core` 组。Core 从握手取得查回授权，客户端不能传授权位。IPC 2.0 在原组内只读协商交接版本。收到匹配请求的成功响应后仅当前连接生效，重连须重新协商。旧 Core 返回 `unsupported_command` 时沿用原路径。未协商时省略 `continuity`，不开放新增的交接路径。目录仍使用 `profiles` 组，协商无需额外组。[能力门控](../../internal/localipc/protocol.go) · [共享字段](../../internal/localipc/shared_context.go)

| 方法 | 参数与结果 |
| --- | --- |
| `handoff_capabilities` | 请求参数和成功结果均为 `{"version":1}`。不修改握手字段或权限组。 |
| `read_shared_context` | 传 `workspace, tree_id, head_seq`，可加 `target={driver,model,action,mode}`、`prompt_language`、`run_id`、`path`、`keyword`、`cursor`。返回 `shared_context={head_seq,items,next_cursor?}`，每页最多 32 片。游标绑定实例、树头、条件和目标。 |
| `update_shared_context` | 传 `workspace, tree_id, base_head_seq, ref, op`，操作为 `pin/unpin/confirm/correct/withdraw/exclude/restore`，仅 `correct` 必带非空 `text`，最多 4 KiB。核对最新树头、空闲根和来源版本，成功返回 `{}`。 |
| `prepare_handoff` | 传 `workspace, tree_id, driver, model`，可带 `provider, mode, permission_tier, effort, body, context, prompt_language, system_prompt, subagent_model, skip_history_media`。只读结果含 `source, target, base_seq, body, bytes, sha256, confirmation_sha256`，共享预览另有 `plan`。协商后还返回上述六项 `continuity`。 |
| `start_turn` | 带 `workspace`、完整 `input`、原树 ID 作为 `session_id`、准备时的目标、选项和相同的 `prompt_language`，另带 `handoff` 确认。起始事件提交后返回 `tree_id, run_id`。 |
| `get_turn_handoff` | 传 `tree_id, run_id`。返回 `handoff` 元数据、`state` 和 `effective_binding`。普通轮返回 `{"handoff":null}`。未协商完整共享能力时不返回 `reason` 和 `import`。 |

**查看资料。** 序号用十进制字符串。每项含 `ref, run_id, task_id, admission_seq, kind, state, pinned, confirmed` 和可选的 `path, excerpt`。桌面端和 TUI `F8` 将 `input`、`steer`、`reply`、`tool`、`child` 分别显示为用户要求、引导、历史发言、工具证据、子任务结果。未指定目标时按当前绑定筛选。指定目标时四个字段均必填，`mode` 使用预览结果的 `target.requested_mode`（`agent` 或 `plan`）。Core 根据该模式、角色和权限上限重新计算目标有效权限，筛选后区分 `eligible`、`known` 和 `excluded`。换模式须从第一页重查。排除项仅保留恢复标记，不返回正文和路径，不参与路径和关键词匹配。用户按来源管理，按片段选排。[资料查询](../../internal/core/shared_context.go)与[主 Agent 只读查回](tools.md#查回共享资料)使用不同读口和分页限额。

**查回与分页。** `ref` 直接定位资料。按轮次查回时先限定该轮的序号范围，按路径查回时先筛选可能包含路径的来源。偏移仍按可见的匹配片段计数。连续翻页只保留下一片的引用和查询校验信息，跳页、条件或过滤策略变化时重新计数。资料管理页另核对固定树头。

Core 在会话锁内分批取出已完成轮次的来源和状态，释放锁后读取正文、检查完整内容、匹配条件并编码。显示截断的回答从已提交的正文片段重建检查。查回提交和签收前分别复核活动轮次、权限、来源版本、撤回、排除和预算。只有收到完整回执才把资料记为目标已知。[分页扫描](../../internal/core/shared_scan.go) · [查回与签收](../../internal/core/recall.go)

**准备与确认。** `context={input_bytes,input_sha256,include?,exclude?,fresh?}` 绑定新问题的 UTF-8 长度和 SHA-256。选排数组为片段引用。`plan={action,reason?,sent,skipped,omitted_count,import?}` 中，`sent` 是拟发原片，`skipped` 为删改或排除项，自动省略只计数。首次 `open` 送筛选正文，已核实的 `resume` 默认跳过已知版本。只有 `replace` 提供暂停原因和 `import={refs,mode,model?,reason?}`，有序 `refs` 为确认导入范围，此时 `sent=[]`。`body, bytes, sha256` 描述待确认材料。只压缩 Core 重建后完整匹配的唯一编号块，手写文字单列为仅给最终目标的引文。根据来源区分原始工具输出与对话文字，用户编辑或对话中的代码块、diff 和命令可保留，凭据仍会拦截。[选材](../../internal/core/shared_draft.go) · [导入准备](../../internal/core/handoff_import.go)

**选材与顺序。** Core 先按优先级在预算内选材，再按原始来源序号和数字片号从小到大生成草稿。确认或更正保留来源原来的位置。手改正文保持原样，完整保留的编号块按来源顺序进入 `sent` 或 `import.refs`，显式选回的位置也按这份清单计算。确认绑定最终清单和正文字节。重启后按原记录核验顺序与回执，不重新选材或生成摘要。

自动选材时，若同轮已选的主回复与成功的普通子任务结果均完整且逐字相同，Core 省略重复的子任务摘录并计入 `omitted_count`。显式选中、固定、确认、更正、独立工作树、截断、跨轮或只部分相同的资料不适用。省略不会产生该片段的送达回执或排除记录，原始证据仍可按权限[查回](tools.md#查回共享资料)。

缺原生末轮证据用 `resume_point_missing`，可普通恢复但无法核实末轮用 `resume_unsupported`，无普通恢复能力用 `resume_unavailable`，撤回所涉线程用 `context_withdrawn`。这里核验的是交接后切回原线程的条件。例如 Claude Code 可按会话 ID 普通续聊，切回时却无法证明末轮未变。证据缺失不能证明发生过外部续写。只有现场核验失败且确定未发的 `handoff_resume_unverified` 可用 `fresh:true` 重新准备替代交接，须匹配原失败尝试、源、旧目标和问题并保留删项。它不能强制任意新开。桌面端允许 Core 为不同 Native 模型返回符合条件的替代预览，不把普通直连换模当成替代。除 `context_withdrawn` 和 Codex 的 `handoff_history_unverified` 外，协商后可为没有恢复能力的同一目标准备替代。[预览校验](../../desktop/ui/src/shared-wire.ts) · [桌面桥复核](../../desktop/src-tauri/src/wire/types/shared_context.rs)

通用 ACP 可能到初始化时才明确没有恢复方法。此时协商后的普通文字续轮在下发问题前以 `resume_unavailable` 拒绝，不产生新轮或自动换线程。只有同一实例、工作区、树头、原绑定、目标、配置、授权和问题摘要仍匹配时，才可只读准备 `replace`，再由用户确认新开。此路径省略 `fresh`。其他错误、未知投递和不匹配的回执均不能作为凭据。[续轮判断](../../internal/core/turn.go) · [替代准入](../../internal/core/handoff_plan.go)

手改正文后重新准备。`start_turn.handoff` 带 `confirmed:true`、`base_seq`、`body`、`confirmation_sha256`，共享交接再带原 `context` 和 `action`。仅 `replace` 在用户选择“继续切换并发送”时同时带 `confirm_new:true`，一次确认完成。客户端不能指定 `backend_ref` 或恢复进度，也不能自行提交摘要成品。确认散列绑定实例、工作区、树头、新轮提示词语言、源和目标、动作和原因、旧目标证据、选排、材料与新问题校验值、规则、权限与审批、强度、工具注册、压缩路由和预算。树租约内重算，不匹配须重新准备。同代重试写命令要求相同的请求 ID、参数和授权。换代后只能按原键[只读核实](#跨重启核实写回执)。[消息校验](../../internal/localipc/handoff.go) · [确认散列](../../internal/core/handoff.go) · [回执恢复](../../internal/coreclient/commands.go)

**受限交接。** 冻结角色可仅带问题长度与摘要探询，返回不含 `plan` 的预览，提交不带共享字段。使用冻结角色时，只自动节选上轮状态、模型及最多 4 KiB 可见回复。未走共享计划的无模板普通树，仅在允许基础交接时自动取首轮目标和最近最多 32 轮输入、已送达引导与可见回复。[共享资料自动选材](../../internal/core/shared_draft.go)另按最近 16 轮筛选一般摘录，手选、固定、更正、已确认项和首轮目标单独考虑。无模板普通对话即使只取节选，也先核对该轮的输入、引导、委派和回复全文。关联输入受限或回复全文未通过检查时隐藏该轮回复。所有预览在写出前复核会话和树头，排队期间撤回、排除或删除会使旧预览失效。已有目标的恢复检查、排除、更正和撤回仍生效。[基础节选](../../internal/core/handoff_history.go) · [准入检查](../../internal/core/handoff_plan.go)

#### 压缩结果与签收

`get_turn_handoff` 对压缩新开返回 `import={mode,model?,result?}`，外层为预定方式和可选的完整压缩模型引用。`result={mode,attempted,reason?,bytes,sha256}` 单独表示实际成品。`attempted` 指是否发起过压缩模型调用。压缩计划、成品原因与交接失败码分别记录。

| 预定 → 实际 | `attempted` | 成品原因 |
| --- | --- | --- |
| `local` → `local` | `false` | 未指定或关闭时省略。无材料为 `empty`，可选模型不可用为 `unavailable`，与预览一致。 |
| `model` → `model` | `true` | 省略。模型成功生成可用摘要。 |
| `model` → `local` | `false` | 可选调用或预算不足为 `unavailable`，摘要输入超窗为 `overflow`。 |
| `model` → `local` | `true` | 调用失败或独立超时为 `failed`，输出不合格为 `invalid`，调用超窗或成品放不下为 `overflow`。 |

只有自动压缩开启且用户[指定了压缩模型](configuration.md#交接时的压缩)时，Core 才可调用一次该模型生成摘要。[压缩请求](../../internal/driver/native/import.go)按来源顺序提供已授权的完整编号块，要求突出用户最新更正、已确认的决定、当前目标和尚未完成的工作，标注来源并区分过时说法。输出最多 4096 个 token，模型上限更低时取较小值。超时取 30 秒和剩余时间一半中的较小值。Core 在获得执行槽后核对租约和取消状态，Native 为主请求预留步数，并在组装首个请求时检查窗口。对于官方目标，Core 在调用 `RunTurn` 前封存成品，只把成品作为交接正文传给驱动。

**本地精简。** [本地摘录](../../internal/contextpack/import.go)与模型失败后的回退使用同一批获准编号块，每块最多取前 240 个字符，过长时加省略号。摘录总预算从最多 24 KiB 开始。若目标窗口装不下，每次缩减都按原选材优先级分配字节，再按来源顺序排列摘录。优先级只保留在内存中。媒体提示、手写引文和新问题独立保留。5 MiB 是交接正文的传输上限。无材料时使用空标记。仍然超窗时停止。取消、主任务超时、失去租约或身份与权限失效时停止交接。[执行与回退](../../internal/core/scheduler_import.go) · [结果校验](../../internal/localipc/handoff_import.go)

- “等待交接回执”（`pending`）表示等待签收，“交接投递未确认”（`unconfirmed`）表示已结算但未取得签收回执。两者的 `effective_binding` 都是原绑定。“交接已生效”（`applied`）表示接手方已签收并切换绑定，压缩交接此时必有 `result`。签收摘要仅按来源记录可能已暴露，未收到的原片仍可查回。[存储与重放](database.md#轮次交接记录)
- 普通交接在发送用户输入前失败时，Core 可在 `get_turn_handoff` 回执中附 `reason=handoff_not_sent`。它只说明该次目标未收到输入。桌面和 TUI 核对失败终态、原绑定和交接详情后允许重新预览。不根据空原因推断未发。
- 压缩替换时，若同一实例、树、轮次和确认摘要相符，原绑定仍生效，最新终态为 `unconfirmed`，且有 `import` 但无 `result` 和交接 `reason`，可以确认接手方未收。压缩服务仍可能已经调用并计费。`handoff_context_overflow` 也表示本次明确未发。仅可恢复草稿与选择，重新准备并确认。
- 已有成品却无可靠的未发证据、`handoff_delivery_unconfirmed`、回执缺失或不符时，不自动重发、改投或申请替代。先核实原轮回执。人工裁决失租只结算轮次，无法证明目标未收。[终态判定](../../internal/core/scheduler_turn.go) · [桌面核对](../../desktop/ui/src/handoff-recovery.ts) · [TUI 核对](../../internal/tui/core_shared_handoff.go)

#### 交接大小与并发

历史正文含标题、引用、截断标记与媒体提示，最多 **5 MiB（5,242,880 字节）**。完整新问题独立限 **1 MiB（1,048,576 字节）**。两者都须为非空白 UTF-8。历史媒体只标“原图未转交”或“原视频未转交”，不能携新附件。按最多 4 KiB 分片，选排清单合计最多 2048 片。自动选材超预算按整片省略并计数，手选和手改越界拒绝。选材前还要为启动记录中的其他字段预留空间，实际可选片数可能更少。最终树行含封装、CRC 和 LF 仍限 256 KiB。压缩材料额度与摘要输出预算分开，已知目标窗口另行核对，不能保证外部服务接受满额消息。

| IPC 载荷 | 计量方式 |
| --- | --- |
| 普通 `start_turn` 或 `workflow_start` 请求 | `input` 最多 1 MiB，最坏 JSON 转义后总载荷最多 `1 + 6 × 1 = 7 MiB` |
| 带正文的 `prepare_handoff` 请求及成功预览 | 最坏 JSON 转义后最多 `1 + 6 × 5 = 31 MiB` |
| 带交接确认的 `start_turn` 请求 | 最坏 JSON 转义后最多 `1 + 6 × (5 + 1) = 37 MiB` |
| 普通帧、其他字段 | 普通载荷仍限 1 MiB。除上述正文字符串外的其余字段合用 1 MiB。错误、启动回执、订阅、历史与媒体不扩容。 |

4 字节长度头另计。按方向、方法、请求 ID 和实际编码字段长度核对。每连接独立最多两份预览，从等待、排队一直计到写完，不占普通控制的 32 个名额。超额时 Core 返回 `run_busy`，桌面桥可先报 `slow_consumer`。[帧校验](../../internal/localipc/frame.go) · [队列](../../internal/localipc/protocol.go) · [桌面连接](../../desktop/src-tauri/src/client.rs) · [桌面校验](../../desktop/src-tauri/src/wire.rs)

Codex、Claude Code、ACP 和 Antigravity CLI 仅外发的交接用户行可达 37 MiB（含 LF）。相关大回显只给对应用户文本留空间，其余字段仍限 1 MiB。Codex 核对请求或通知归属、线程、轮次与全文后只暂存归属信息。Claude 按本轮会话、消息 UUID、回放标记与全文确认，历史或早到回显不签收。ACP 只在同会话 `session/load` 回放或本次 `session/prompt` 窗口消费长用户文本块，不能据此签收。普通输出、审批和交互队列上限不变。[编码边界](../../internal/driver/handoff.go) · [Codex](../../internal/driver/codex/turn.go) · [Claude](../../internal/driver/claude/process.go) · [ACP](../../internal/driver/acp/process.go) · [Antigravity](../../internal/driver/antigravity/driver.go)

## Windows 本机 IPC 端点

端点按当前进程主令牌的用户 SID 与配置目录确定。与 Unix 端点约定一致，Windows `Resolve` 要求配置目录已存在且为真实目录，解析全程只读、零落盘。仅字面 `\\?\` 路径跳过 `GetFullPathNameW` 规范化。入口拒绝非文件系统设备路径、`pipe`、`mailslot` 和 `IPC$` 共享以及 NTFS 命名数据流。以 `OPEN_EXISTING` 只读打开目录，内核跟随重解析点与 junction。最终路径优先按 `VOLUME_NAME_GUID` 获取，卷根为 `\\?\Volume{小写带连字符的GUID}\`。SMB 共享无卷 GUID，只有收到 `ERROR_PATH_NOT_FOUND` 才回退到 `VOLUME_NAME_DOS`，并要求结果为扩展 UNC 路径，规范根为 `\\SERVER\SHARE\`。路径以 `\` 分隔，仅卷根保留尾分隔符。

各路径段按父目录的 `FileCaseSensitiveInfo` 处理。区分大小写的目录保留子项原名，其余路径段及 UNC 根使用 Win32 `LCMapStringEx(LOCALE_NAME_INVARIANT, LCMAP_UPPERCASE)` 转大写，并保留原有 Unicode 表示。SID 文本 `U` 由 `ConvertSidToStringSidW` 取得，摘要键 `K = lowercase_hex(SHA-256(UTF8(U) || 0x00 || UTF8(规范路径)))` 保留完整的 64 个十六进制字符。管道名为 `\\.\pipe\starscode-core-v1-<K>`。[端点身份与路径](../../internal/localipc/endpoint/identity_windows.go)

固定向量的 SID 为 `S-1-5-21-1-2-3-1001`，规范路径为 `\\?\Volume{11111111-2222-3333-4444-555555555555}\STARSCODE\CONFIG`，对应的 `K` 为 `20bb61b1e61f8163e6820e9743ad94dd1617d24f9f8293e67ed7d3915e22eb04`。

Windows 首个管道实例决定独占监听权。监听器先创建并登记后继实例，再交付或关闭旧句柄。每个实例拒绝远程接入，DACL 仅允许当前用户，强制标签按当前完整性级别禁止向上写入。客户端打开后在同一句柄上核对所有者和 DACL。双方在交换协议数据前分别核对对端进程主令牌的用户 SID、完整性和提升状态。身份校验范围为本地账户和令牌属性，同一 SID、完整性和提升状态下的程序可具有相同身份。[命名管道](../../internal/localipc/endpoint/pipe_windows.go)

`DialOrLaunch` 仅在端点缺席时协调启动，同一进程内的同键调用共享一次启动尝试及 10 秒预算。就绪后每个调用独立建立连接。连接支持独立的读写截止时间，取消等待以 Windows 返回的实际 I/O 结果为准。[启动协调](../../internal/localipc/endpoint/launch.go) · [连接与截止时间](../../internal/localipc/endpoint/conn_windows.go)

### Windows 桌面桥

[Windows 桌面端](installation.md#windows-桌面安装包)的 TypeScript [主窗口](../../desktop/ui/src/main.ts)调用 `connection_state`，通过 `connection_changed` 接收状态。Rust 在发送 `hello` 前核对管道所有者、DACL 和服务端进程令牌。身份校验失败时停止连接，不启动新进程。每次连接都按[能力表](#本机-ipc-线协议)协商 IPC 2.0，以本次 `hello_ack` 为准。Rust 负责本机身份与来源、命令白名单、分帧与类型、授权、票据和回执归属、隐私字段、大小及序号边界。Go Core 负责业务校验、模板规范化、修订摘要和持久化。普通连接中，已有 Core 即使由独立 CLI 启动，也只核验本机身份与协议能力，不比对产品版本或可执行文件哈希。应用内更新另行核对配套安装。[身份核验](../../desktop/src-tauri/src/endpoint/identity.rs) · [握手校验](../../desktop/src-tauri/src/wire.rs)

[配对构建](../../scripts/build-desktop.ps1)从同一干净提交生成 Windows x64 的两个程序。脚本将版本、提交和提交时间写入 Go 程序，计算最终 `starscode.exe` 的 SHA-256，编译桌面程序时把这个摘要嵌入 Rust。嵌入窗口的前端产物限于 `index.html` 及其引用的本地 JS 和 CSS。[打包脚本](../../scripts/package-desktop.ps1)用 7-Zip 静态解包核对文件清单、程序架构、版本和配对摘要。哈希用于识别混装或文件变化，不能证明发布者身份。[桌面构建说明](installation.md#windows-桌面开发版)

**[桌面应用内更新](installation.md#桌面应用内更新)。** 原生主进程核对正式版、固定安装目录、当前用户安装登记、桌面与 Core 程序及所连进程。默认启动和成对设置配置目录与 WebView2 数据目录的隔离启动都要核对实际目录与工作目录。更新偏好、检查时间和一份已校验的安装包按配置端点与 WebView2 目录分开保存在 `%LOCALAPPDATA%\StarsCode-Updates-<摘要>`。同一安装的版本防回退记录共享。[启动身份](../../desktop/src-tauri/src/desktop/update/identity.rs) · [安装登记](../../desktop/src-tauri/src/desktop/update/install.rs) · [本地缓存](../../desktop/src-tauri/src/desktop/update/store.rs)

按更新方式匿名读取 GitHub 最新正式版。新版须通过发布资产与独立签名校验，签名绑定标签、安装包名、大小、SHA-256 和规范化后的发布说明摘要。窗口按界面语言显示最多 3 行、共 480 个字符的纯文本。下载时核对清单、安装包身份与摘要。已确认的更高版本或同版本不同内容会阻止替换。[签名验证](../../desktop/src-tauri/src/desktop/update/release.rs) · [安装包校验](../../desktop/src-tauri/src/desktop/update/package.rs)

用户点一次“安装并重启”后，窗口先查草稿、任务、在途写入和未知回执。通过后原生端联网复核同一发布、签名和清单，将缓存复制到私有暂存目录重新校验，才启动安装器。缓存本身不直接运行。安装器就绪后，窗口自动复查能否退出，内容变化时停止交接。通过后暂停编辑和写入，释放连接。[窗口检查](../../desktop/ui/src/desktop-update.ts) · [原生更新器](../../desktop/src-tauri/src/desktop/update.rs)

**快速退出仅省去空闲等待。** Core 要求只剩当前连接，没有其他活动、轮次、维护或写入。核验管道对端进程、固定路径、安装登记和文件摘要后，再确认期间没有新活动。条件不符时放弃本次快速退出，仍须连续空闲 60 秒才开始关停。更新器最多等 90 秒，核对原进程正常退出、端点消失、环境与安装仍匹配才交接替换，不强退。替换失败时尝试恢复桌面端、Core、许可证、卸载程序和安装登记。重启新版或完整恢复的旧版时沿用原环境。[空闲检查](../../internal/core/core.go) · [配对检查](../../internal/core/desktop_update_windows.go) · [安装交接](../../desktop/src-tauri/src/desktop/update/handoff.rs) · [恢复文件](../../desktop/src-tauri/src/desktop/update/handoff/replace.rs) · [重启](../../desktop/src-tauri/src/desktop/update/handoff/staged.rs)

桌面端从 `STARSCODE_HOME` 或默认目录解析端点。宿主选定的配置根缺失时，按当前用户 SID 创建私有目录，再规范化路径并核验身份。冷启动前只读检查配置文件，优先打开 `agent.local.json`，仅当它不存在时才尝试 `agent.json`。两者都缺失时允许启动，不生成模板。已有候选须为可读的普通磁盘文件，访问错误、目录和重解析点都会阻止启动。[目录创建与规范化](../../desktop/src-tauri/src/endpoint/directory.rs) · [配置与启动](installation.md#配置与启动)

首次握手成功前，只有打开管道返回 `ERROR_FILE_NOT_FOUND` 才会触发冷启动。同一进程内同一端点共享一次尝试和 10 秒预算。管道忙时限时重拨，拒绝访问或身份不符直接失败。校验前后都重新拨号，其他客户端已启动 Core 时直接连接。[端点与启动](../../desktop/src-tauri/src/endpoint.rs)

原生窗口从自身路径确定同目录的 `starscode.exe`。Rust 要求文件为普通文件且不是重解析点，读取并核对 SHA-256，保持禁止写入和删除共享的文件句柄直到创建进程。文件或内嵌摘要缺失、哈希不符时禁止拉起。没有前端指定路径、`PATH` 搜索、工作区查找或下载回退。校验通过才以独立进程组脱离终端运行 `starscode.exe core serve --config-dir <规范配置目录>`。首次握手成功后，同一页面普通断线恢复只拨已有端点。[窗口入口](../../desktop/src-tauri/src/desktop.rs) · [连接与恢复](../../desktop/src-tauri/src/bridge.rs)

Tauri 2 仅授权 Windows 内置本地页使用下列类型化命令，窗口和 WebView 都须为 `main`。远程页面无授权。桥不开放通用 Shell、文件或环境变量读写、配置原文、管道句柄或任意 IPC 方法转发。轮次执行、审批与存储由 Go Core 负责。[原生窗口与命令注册](../../desktop/src-tauri/src/desktop.rs) · [命令清单](../../desktop/src-tauri/build.rs) · [窗口权限](../../desktop/src-tauri/capabilities/main.json) · [TypeScript 接口](../../desktop/ui/src/bridge.ts)

| 桥接用途 | 命令 | 操作与权限 |
| --- | --- | --- |
| 连接与根线程查询 | `connection_state`、`list_roots`、`root_view` | 查看握手、列出当前项目的最近会话、按工作区与树 ID 打开首屏 |
| 本机路径选择 | `pick_workspace`、`pick_path` | [打开项目](installation.md#查看线程与任务树)选目录，程序、ACP 文件参数和[图片另存](installation.md#绘图预览与另存)各选一个文件 |
| [群星全局工作目录](installation.md#启动工作流) | `workflow_global_workspace` | 只读预览或在用户明确选择后准备固定目录。不接受前端指定的路径。 |
| 关于 StarsCode | `open_project_page` | 点击后由系统浏览器打开[公开项目页](https://github.com/yyZe0122/StarsCode)（空参数）或 [Issues](https://github.com/yyZe0122/StarsCode/issues)（`page=issues`）。两个地址固定在桌面程序中，无需连接 Core，不自动收藏、提交反馈或附带诊断信息 |
| [桌面更新](installation.md#桌面应用内更新) | `desktop_update` | 读取状态、选择策略、检查和下载，凭原生端签发的票据准备或交接安装，也可在交接前取消。窗口不能传入下载地址或程序路径 |
| 项目与会话索引 | `list_workspaces`、`list_sessions` | 分页浏览项目，按归档状态分别列出会话标题和置顶或归档时间，可附生效 Agent 和最近轮次状态，搜索已加载项 |
| [会话管理](#工作区与会话管理) | `rename_root`、`set_root_pinned`、`set_root_archived`、`delete_root`、`resolve_root_run` | [改名、置顶、归档、恢复、永久删除与续清](installation.md#改名与删除会话)，以及[普通会话失租裁决](installation.md#普通会话失租裁决) |
| 模型目录 | `config_catalog` | [选择下一轮模型](installation.md#选择下一轮模型)读 `running`，[设置目录](configuration.md#桌面设置)读 `saved` |
| [配置管理](#配置目录与管理命令) | `config_get`、`config_init`、`config_apply` | 通过 `profiles` 查询、首次创建、编辑实例和模型、调整用途绑定、登记职责 |
| [模型提示词](#模型提示词接口) | `model_rule_get`、`model_rule_preview`、`model_rule_save` | 通过 `profiles`，读取、预览和按版本保存单个模型的规则 |
| [本地凭据](configuration.md#桌面凭据) | `credential_set`、`credential_delete` | 在 `profiles` 下单独写入或移除已绑定的本地 `env` 值 |
| [实例检查与模型发现](configuration.md#检查实例与发现模型) | `provider_probe`、`provider_models_discover`、`preset_models_discover` | 通过 `inspection` 检查已保存的实例或查询 HTTP 模型，包括首次设置时的预置模型列表，另行保存须有 `profiles` |
| [模型目录刷新与版本检查](#实例检查与元数据刷新) | `model_metadata_refresh`、`official_cli_check`、`official_setup_check` | 通过 `inspection` 刷新公共限额和价格缓存、检查默认安装及其配置、检查已保存实例或查询上游版本 |
| [官方账户和更新](#实例检查与元数据刷新) | `official_account_read`、`official_cli_update_preview`、`official_cli_update_apply` | 在主连接和检查连接上核对`inspection` 组。更新必须预览并单独确认 |
| [本机模型列表](#实例检查与元数据刷新) | `official_models_discover` | 主窗通过已核验的本机官方程序查询模型和强度 |
| [通用 ACP](configuration.md#通用-acp-程序) | `config_get`、`config_init`、`config_apply`、`acp_inspect` | 管理本机程序和参数，仅手动检查时在所选项目启动已保存的程序 |
| [角色目录](configuration.md#浏览与预检角色) | `profiles_list`、`profile_get` | 通过 `profiles` 分页读取有效或指定层的摘要，按需读取详情 |
| [角色管理](configuration.md#新建与编辑角色) | `profile_save`、`profile_archive`、`profile_delete` | 通过 `profiles` 按层和版本保存、归档或删除。恢复用原归档版本保存为 `active` |
| [角色预检](#模板接口与预检) | `profile_preflight` | 通过 `profiles` 按文本输入和输出预检当前工作区的有效版本，省略 `parent` |
| [工作流目录](configuration.md#浏览与预检工作流) | `workflows_list`、`workflow_get` | 通过 `workflows` 分页读取有效或指定层的摘要、按需取图及诊断 |
| [工作流管理](configuration.md#编辑工作流图) | `workflow_save`、`workflow_archive`、`workflow_delete` | 通过 `workflows` 按物理层和版本保存、归档或永久删除。恢复用归档版本显式保存为 `active` |
| [工作流预检](#模板接口与预检) | `workflow_preflight` | 通过 `workflows` 预检当前工作区已保存的有效图，逐节点返回后端、结论和原因 |
| [工作流选模](#模板接口与预检) | `workflow_save`、`workflow_preflight`、`workflow_start` | 提交节点模型或本次主模型使用 `workflows` 组 |
| [工作流启动](installation.md#启动工作流) | `workflow_start` | 通过 `workflows`，按已核实的有效版本新建树，回执含树 ID 和首轮 ID。提交媒体种子或启动含图片输出端口的行星另需 `media` |
| [图片输入](installation.md#发送图片) | `media_upload`、`media_upload_begin`、`media_upload_chunk`、`media_upload_commit`、`media_stat` | `media` 允许逐张暂存、核对归属与元数据。普通轮次按序引用多图，工作流只用一件种子 |
| [短视频输入](installation.md#发送短视频与追问) | `media_upload_begin`、`media_upload_chunk`、`media_upload_commit`、`media_stat` | 同一连接须有 `media`，续轮回放和读取待审视频同样需要该组 |
| [绘图与预览](installation.md#绘图预览与另存) | `start_turn`、`root_history`、`get_interaction`、`media_read` | `media` 允许符合条件的根轮按需注册绘图工具。从已授权的历史或审批详情取得引用后，用 `media_read` 分片读取 |
| [生成图另存](installation.md#绘图预览与另存) | `media_export` | `media_export` 允许用户确认后在原工作区内新建文件 |
| [工作流进度](installation.md#查看工作流进度) | `workflow_view`、`workflow_subscribe`、`workflow_applied`、`unsubscribe` | `workflows` 读取冻结图并跟随状态，`workflow_applied` 仅在本地桥确认应用进度 |
| [工作流决策](installation.md#处理工作流决策)与[失租裁决](installation.md#裁决失租轮次) | `workflow_decide`、`workflow_resolve_run` | 通过 `workflows`，窗口只接受已核实的图待项，成功值为 `{}` |
| [补充要求](installation.md#给星链补充要求) | `workflow_supplement` | 通过 `workflows`，绑定树 ID 和所见图版本，成功值为 `{}` |
| [诊断日志](installation.md#查看诊断日志) | `logs_subscribe`、`logs_query`、`logs_applied`、`logs_unsubscribe` | 通过独立专线订阅、翻页和退订，`logs_applied` 仅向本地桥确认已应用的推送 |
| 树订阅 | `subscribe_open`、`subscribe_applied`、`unsubscribe` | 跟随轮次、父子任务与待处理项状态，实时显示根回复、思考和工具记录 |
| 根输出历史 | `root_turns`、`root_turn_items`、`root_history` | [按轮次翻页、展开执行过程和返回当前流](installation.md#阅读根输出与历史)。实时补读使用事件历史，输入和媒体另行授权 |
| [轮次规则](installation.md#核对本轮模型与规则) | `turn_rules` | 经 `core` 按起始序号读取已提交的来源摘要和应用状态，不返回规则正文 |
| [逐轮用量](installation.md#查看逐轮用量) | `turn_usage` | 经 `profiles` 和 `core` 按固定树头核对根绑定、各次尝试、调用和计量范围 |
| [运行中引导](#运行中引导) | `steer_turn`、`withdraw_steer`、`get_turn_steers` | [引导草稿与状态](../../desktop/ui/src/steering.ts)、[消息与历史标记](../../desktop/ui/src/steer-card.ts) |
| [工作台概览](installation.md#切换工作台) | `profile_usage`、`list_workflow_sessions` | [按树逐页汇总角色执行次数或跨项目工作流会话](#工作区与会话管理) |
| [任务历史](#任务历史与取消) | `task_history`、`history_input_read` | 在右栏任务树中[查看历次执行](installation.md#逐级查看任务历史)，按需分片读取用户输入或委派指令 |
| [任务记录](#读取任务记录) | `read_task_notebook` | 通过 `core` 按当前树头分页，星链会话还需 `workflows` |
| [用量与配额](installation.md#用量与配额) | `official_quota_read`、`model_usage` | [按授权读取官方窗口](#官方配额查询)，[汇总模型与缓存](#模型用量查询) |
| [项目与会话状态](installation.md#项目与会话状态) | `workspace_git_summary`、`open_workspace_folder`、`list_external_editors`、`open_in_external_editor` | Git 摘要走 Core。Windows 主窗口可将[核验过的本机目录](../../desktop/src-tauri/src/editor.rs)交给资源管理器，不需要会话。也可用自动检测的编辑器或指定本机 `.exe` 绝对路径。启动前核验可执行文件、活动连接、已订阅的 `tree_id` 与 Core 核实的项目根。固定参数直接交给进程，不经 Shell。 |
| [项目改动](installation.md#查看项目改动) | `workspace_diff` | 仅传所选主仓或一级独立子仓的根目录和可选条目标识，读取当前清单和点选的差异 |
| 取消本次执行 | `cancel_task` | 通过 `core` 组取消子任务的指定执行及其活动后代 |
| 轮次控制与交接 | `start_turn`、`cancel_run`、`prepare_handoff`、`get_turn_handoff` | [新建与续轮](installation.md#新建线程与发送下一轮)、[整轮取消](installation.md#取消与结果核实)、[文字交接、可选编辑及只读查询](installation.md#预览与确认交接)。[带角色新建](installation.md#在新对话中选用角色)复用 `start_turn`，传 `profile_ref` 需 `profiles` 和 `core` |
| [共享资料](#轮次交接请求) | `read_shared_context`、`update_shared_context` | [查找与管理来源](installation.md#管理共享资料)、交接预览中按目标查选，使用 `core` 组 |
| 审批与提问 | `get_interaction`、`answer_approval`、`answer_question` | [核对任务路径、逐项审批和回答问题](installation.md#处理审批与提问) |

用户点击“打开项目”后，窗口调用无参的 `pick_workspace`。它在本机打开 [Windows 单目录选择器](../../desktop/src-tauri/src/desktop/picker.rs)，只返回所选目录的绝对路径，取消返回空值。这个命令不发 Core 请求。选择和手输共用工作区入口，断线或目标变化后丢弃迟到结果。[选择器调用](../../desktop/ui/src/workspace-picker.ts)

群星任务准备页的 `workflow_global_workspace` 只在桌面本机执行。`preview` 返回路径和目录是否已存在。`prepare` 核实或创建目录，不初始化 Git。路径为当前用户的 `LocalAppData\StarsCode\Workspaces\<endpoint_key>`，其中的键按用户和规范化配置目录[派生](../../desktop/src-tauri/src/endpoint.rs)。不同配置使用独立目录。该目录与手选项目一样交给 Core 核实，采用同样的规则、权限与审批。

`pick_path({kind})` 仅供主窗口本地页面使用。用户点击后由 Windows 打开单文件对话框，返回绝对路径，取消返回 `null`。窗口一次只打开一个对话框，前端不指定起始路径。选择本身不读写文件内容、不执行程序，取消保留草稿，连接或草稿变化后丢弃迟到结果。[路径按钮](../../desktop/ui/src/path-picker.ts) · [权限检查](../../desktop/src-tauri/src/desktop.rs)

| `kind` | 所需能力与边界 |
| --- | --- |
| `program` | `profiles`，限本机已有 `.exe`。 |
| `acp_argument` | 需要 `profiles`，选已有文件，路径只作为单项字面参数。 |
| `image_export` | `media` 组，另存对话框不试建文件。窗口只接受项目内的新 WebP 路径并转为项目相对路径，确认后由 Core 再校验并独占新建。 |

[普通会话侧栏](../../desktop/ui/src/navigation.ts)按项目合并主目录和 Worktree，各目录独立读取 `list_sessions`，只列普通会话。展开、折叠和筛选不改变当前项目。`core` 组也支持通过 `list_roots` 查看[最近会话](#工作区根列表查询)和按 ID 打开。[群星首页与历史](../../desktop/ui/src/workflow-runs.ts)读取全部活动页，按需续读结束和归档页。窗口只跟随选中会话和对应执行图。切回 Agent 时恢复原来的目录和会话。[工作台切换](../../desktop/ui/src/workbench.ts)

[会话操作](../../desktop/ui/src/session-actions.ts)通过已核实的基准树头提交。归档后可撤销，窗口先核对该树仍停留在本次归档的树头。[已归档会话](../../desktop/ui/src/archived-sessions.ts)按项目分页，可恢复或确认永久删除。普通失租轮次使用最新列表树头裁决。忙碌、树头冲突或结果未知时须先核实。删除成功或收到 `delete_incomplete` 时，窗口移除该树及其草稿，停止跟随并刷新列表。后者的[续清入口](../../desktop/ui/src/session-delete.ts)仅保留在本窗口，用户再次确认后用原参数和新请求 ID 继续清理。[Core 删除记录](database.md#会话删除)独立于窗口。

Core 通过[首屏查询](#根线程首屏查询)核实工作区归属。在概览中点本轮子任务数打开任务树。输入区的子任务摘要按节点统计本轮总数、活动数和失败数，不计主任务，可“定位首个失败子任务”。窗口按 `task_id` 和 `parent_task_id` 展开父子关系，新轮开始时重置树和待处理项。切换工作区、树或返回新对话草稿时，窗口忽略旧视图的迟到结果，用 `subscribe_open` 返回的逻辑 ID 退订。[任务与待处理项状态更新](../../desktop/ui/src/projection.ts) · [任务树展开与状态显示](../../desktop/ui/src/tree.ts)

[右侧状态栏](../../desktop/ui/src/inspector.ts)在已打开项目的对话工作台中默认显示概览。窗口宽度达到 `68rem` 时可[停靠、调宽或收起](../../desktop/ui/src/inspector-dock.ts)，更窄时由顶部摘要行打开浮层。任务树、历史轮次和项目改动在同一栏切换，点“← 概览”返回。布局变化时[输出区](../../desktop/ui/src/output.ts)保留阅读位置。[只读 Diff](../../desktop/ui/src/workspace-diff.ts)按仓库分别记住文件和阅读位置，重开时重新读取。引用可见差异行仅修改普通对话草稿，不写 Git、不提交应答或发送消息。审批卡片只打开主仓，不解析审批摘要里的路径。切换项目、会话或连接时清空位置，旧请求的迟到结果不会覆盖新视图。

[桌面布局](../../desktop/ui/index.html)在输入区直接显示发送状态、引导队列分类和审批、提问数量。回执和引导详情分别展开，待处理表单位于对话输出滚动区外。[顶部动态入口](../../desktop/ui/src/main.ts)随告警、回执与提示更新。[全局样式](../../desktop/ui/src/style.css)统一控件、卡片、浮层和编辑器的圆角，区分主操作、危险确认、危险入口、警示、允许、普通和低强调按钮。

[对象菜单](../../desktop/ui/src/context-menu.ts)在执行前核实原对象。[Windows 主窗](../../desktop/src-tauri/src/webview_menu.rs)过滤网页菜单和浏览器快捷键，保留编辑区原生编辑与选区复制。[后台任务提醒](../../desktop/ui/src/desktop-notifications.ts)按设置观察已知任务，仅给 Windows 发送[通用状态和语言](../../desktop/src-tauri/src/desktop/notification.rs)。

[概览](../../desktop/ui/src/workspace-status.ts)按仓库列出 Git 分支和增删行数，每行可直达对应工作树的差异。官方配额按组列出当前实例的全部窗口，达到重置时间的窗口清空。短暂失败时，上一次读数标为过期并保留采样时间，不计入摘要。窄窗摘要取首个已知且未过期的剩余比例。上下文按根轮次和绑定序号隔离，只显示非估算的已用量和窗口大小，窗口为正且用量为零仍是有效读数，`cleared: true` 单独清除读数。

[命令面板](../../desktop/ui/src/command-palette.ts)由顶栏搜索、`Ctrl+K` 或 `Cmd+K` 唤起。检索已加载项目和会话、工作台、设置与配色，32 位十六进制 ID 可直达树或当前会话的轮次。检索项使用文本节点，键盘焦点限制在面板内，取消时回到原控件。跳转保留设置离页检查。

“跳到下一个待处理项”使用当前会话的实时待处理项以及已加载的普通会话和群星摘要。执行和异步定位时，重新比对工作区、当前会话状态与群星进度。目标已经处理或用户切到别处时，旧命令不再移动焦点。一个请求中的多道题共用一次定位，跳转本身不提交应答，也不额外扫描项目。

[待办与失败清单](../../desktop/ui/src/review-queue.ts)按本窗口已加载的授权项目与会话归组。只有当前已同步的任务树或工作流进度能补充子任务和节点失败详情。跳转时重新核对目标，清单不执行审批、决策或重试。

未提交的[人工门返工意见](../../desktop/ui/src/interactions.ts)和[改参的下次输入](../../desktop/ui/src/workflow-decision.ts)仅在本窗口内存中暂存。恢复前核对当前实例、工作区、会话、轮次、待项和节点。返工意见还需匹配原审批的授权路径与输入版本。有草稿时，只有原意见恢复显示后才能拒绝。已提交的返工意见由 [Core](../../internal/core/workflow_gate_review.go) 单独保存。改参文字按节点区分，须匹配原决策的 `pending_id` 和 `state_seq`。草稿与[操作回执](../../desktop/ui/src/workflow-controls.ts)分开，恢复文字不会触发提交。工作流确认完成或终止后，清除该会话的待项草稿，保留在途和结果未知的回执。列表缺行或单轮结束不会触发清理。

窗口先登记 `subscription_frame` 回调，再从已应用的 `root_view.head_seq` 订阅。桥在每个边界附上本次物理订阅的 `after_seq`。窗口用 `BigInt` 核验连续性，串行应用整批，完成后按本次 ID 和批尾序号调用 `subscribe_applied`。收到快照时用桥附带的 `root_view` 重建视图，只确认实际的 `snapshot_seq`。已展示的后续事件也要核对连续性并累计确认，无需重复展示。慢流终止时，窗口在原连接重读首屏、换新 ID 跟随。传输中断后，桥可在同一 Core 实例上换 ID，从最后确认的序号续订。实例变化时旧订阅结束，窗口重新核对能力和所选树的首屏。[窗口订阅](../../desktop/ui/src/session.ts) · [帧类型](../../desktop/ui/src/types.ts)

窗口用最多 8 KiB 的 `root_reply` 节选占位。订阅建立后，窗口通过 `core` 组异步[按轮次读取根对话](#按轮次读取根对话)，首个成功页替换节选。读取失败时保留已有内容和实时流。每次打开线程或用快照重建视图时，窗口固定该次首屏的 `head_seq` 为历史上界。后续事件进入实时流，翻页和按 `run_id` 只读查看都沿用这个上界。历史查询只更新输出区，不推进订阅游标，也不改变当前轮的任务树、绑定或待项。[根输出视图](../../desktop/ui/src/output.ts)

[输出区](../../desktop/ui/src/output.ts)按绘制帧合并流式更新，切换会话时丢弃旧帧。跟随最新回复时，[增量高亮](../../desktop/ui/src/reply-flow.ts)只作用于能和可见正文末尾匹配的新片段，保留原始文本节点。大段输出、补读历史和重连时直接显示已收到的内容。上翻或选字时暂停跟随。

提问卡显示答题控件后，无文字、无附件且未聚焦的[引导或排队输入框](../../desktop/ui/src/composer.ts)缩成一行，保留停止入口。这样能避免加载占位短暂撑大对话区，导致消息滚动位置改变。卡片切题或输入区高度变化时，原本停在底部的读者仍能看到最新消息，正在向上翻阅的读者保留阅读位置。

最新正文末尾的[运行状态](../../desktop/ui/src/reply-activity.ts)收起当前轮的思考、工具和子任务进展，展开可看明细。增量更新保留展开状态。最新回复常显操作条，其他消息悬停或聚焦后可复制原始 Markdown、查看轮次，符合交接条件时可选择目标模型。桌面按本轮 `run.started.at` 计算经过时间，包括排队和等待人工答复的时间。计时器只更新本地显示，不触发网络请求或重发，也不参与 Core 运行预算。进入旧历史时隐藏实时状态。状态依据可核实的事件，不能从长时间没有正文推断官方程序正在重试。

[公共动效](../../desktop/ui/src/motion.css)按控件反馈、局部展开和面板切换分别设置时长。关闭浮层时立即释放交互，切换后的界面无需等待动画结束即可操作。系统要求减少动态效果时，控件直接显示当前状态，保留焦点轮廓、图标和文字提示。

默认跨轮读取。[对话输出区](../../desktop/ui/src/output.ts)向上接近顶端时按 `next_before_start_seq` 加载更早一页，前插后按高度差补偿滚动位置，另一端发生淘汰时以事件序号定位。向下到底复用被淘汰页面的原游标，读取更晚一页。加载失败显示手动重试入口，右下角的返回按钮可退出旧页或指定轮次并回到最新输出。最多保留 3 页历史，同时只请求 1 页。已有 3 页时，插入新页会从另一端移除一页。实时输出单独保留有界的尾部。窗口按事件序号保留阅读位置和折叠状态，实时与历史正文都用[受限 Markdown](../../desktop/ui/src/markdown.ts)渲染，支持竖线表格，禁用原始 HTML 执行和外部资源加载。有过程记录的轮次结束后显示一行[执行过程](../../desktop/ui/src/turn-process.ts)，展开或定位告警时才补读历史过程。[工具活动](../../desktop/ui/src/tool-activity.ts)按轮次和任务执行区分记录，分别统计调用、进度和结果。交错事件保留原位置，同一[工具调用编号](#工具调用关联)的各段联动展开或收起。缺少编号时提示关联不确定。异常单列，`ask_user` 不显示问答正文，查回工具的结果标注内容已隐藏。[历史分页与实时记录](../../desktop/ui/src/history.ts) · [输出区控件](../../desktop/ui/index.html)

[工具活动](../../desktop/ui/src/tool-activity.ts)合并同一轮、同一次执行中相邻的记录，进度条数与调用次数分开。官方工具的公开状态不携带原始参数、输出、错误或私有证据。[Codex](../../internal/driver/codex/events.go) 的 Shell 非零退出计为失败。[Claude Code](../../internal/driver/claude/projection.go) 和 [Kimi Code](../../internal/driver/acp/projection.go) 仅对可核实的工具结果显示完成或失败。缺少结果不能推断成功。

协商 `profiles` 后，[角色候选提示](../../desktop/ui/src/candidate-notice.ts)按原准入序号归属到一次执行。初选显示已跳过的项和选中的目标。后续仅展示本次拒绝、跳过和切换或耗尽的部分，Claude 自身的回退提示保持独立。桌面桥按连接核验字段与权限，窗口跨页核对候选顺序。每次新准入都开始新的执行，即使本次没有候选提示，也不能沿用上一次执行的换模记录。根切换时通过 `root_view` 校准顶部绑定。重新连接后若候选权限改变，窗口清除旧视图并重新读取，迟到的旧响应不再生效。[桥接校验](../../desktop/src-tauri/src/wire/types/candidate.rs) · [会话重开](../../desktop/ui/src/session.ts)

取得 `core` 组后，窗口请求 `include_input=true`，在 `run.started` 处展示归档输入。实时起轮事件不带正文，窗口按该轮 ID 单独查询，以起始序号为上界，异步补读起始记录。补读不移动分页上界。此时“最近一次发送回执”只显示树 ID 和轮次 ID。受限或未记录的输入仅显示状态。[用户输入与分片校验](../../desktop/ui/src/history-input.ts)

有 `root_history` 和 `media_read` 时，窗口独立请求 `include_media=true`，只接受同树、已完成的 `run.finished` 上的生成图引用。实时流中成功结束的轮次，以该轮 ID、终态序号 `F` 和 `after_seq=F−1` 单行补读，`head_seq=F`。引用合并到原行，没有图片时保留原样。补读和翻页共用一个请求位置。

右栏任务树中的[任务历史](../../desktop/ui/src/task-history.ts)只需 `task_history`。进入时固定当前树头，按节点读取历次执行，按 `admission_seq` 筛选本次执行。沿 `child.admitted` 的 `child.task_id` 和 `child.admission_seq` 逐级读取子任务的对应执行，核对所属轮次。根输入与委派指令共用分片读取逻辑。历史不改变实时任务树和操作目标。[执行记录与子任务链接](../../desktop/ui/src/task-history-rows.ts)

[对话输入区](../../desktop/ui/src/composer.ts)用 `config_catalog(view=running)` 跨页核对主模型对应的实例和后端。[普通首轮](../../desktop/ui/src/turn.ts)带上主模型完整引用、后端和提供方，发送前复核继承或手选的目标。角色首发再次预检，固定角色复核模型、后端与权限，自动分配只复核准入、模式和绑定类型。发送时可随角色引用传入本次模型和[临时选项](../../desktop/ui/src/task-options.ts)。已显示的继承项变化时保留草稿并提示用户。续轮默认沿用根绑定，由 Core 先核对[原连接](database.md#轮次绑定与规则记录)，不使用新会话目录拦截旧引用。[切换模型](../../desktop/ui/src/model-picker.ts)按当前用途显示限制，选择只进入草稿。缺少目录能力或读取失败时仍可手填。原连接失效且保留身份摘要时可换模型接手，未核实投递时禁止改投。

[常用组合](configuration.md#常用组合)是桌面本机偏好。[存储](../../desktop/ui/src/turn-presets.ts)只记录选择引用和项目关联。[套用前](../../desktop/ui/src/turn-preset-check.ts)核对模型目录、强度、恒星来源与版本、权限和当前会话限制，全部通过才一次替换草稿选择。项目默认只预填新的空白对话。

[模型目录](../../desktop/ui/src/provider-catalog.ts)按 Core 连接分别缓存 `saved`（已保存）和 `running`（运行中）两种视图。每个视图按原游标读完，跨页合并实例，按后端与完整引用去重。版本冲突或依据变化时丢弃整批，从首页重读一次。[模型选择器](../../desktop/ui/src/model-candidates.ts)可直接选目录中的键，仅 `manual` 实例可补充透传候选。对话选模和连接详情共用相应实例的模型报告，核对 `config_get` 的实例、保存版本及对应目录的运行修订。候选只供选择，不写入配置。支持[创建并选用](configuration.md#桌面设置)的入口在收到创建回执后重读原视图，核对原字段、完整引用与准入条件后才回填。

[角色目录](../../desktop/ui/src/profiles.ts)按 `scope`、`profile_id` 和 `revision` 比对摘要与详情。预检前重读有效版本，回包须匹配同一引用。[角色编辑](../../desktop/ui/src/profile-editor.ts)可用 `config_catalog(view=saved)` 辅助填写绑定。[管理操作](../../desktop/ui/src/profile-management.ts)锁定原工作区、物理层、ID 和基准版本。Core 规范化角色模板并计算修订摘要。Rust 检查修订格式、引用归属和保存回执状态，按 Core 返回的修订值传递。冲突时保留草稿，结果未知时[核实原回执](configuration.md#核实角色写入结果)，均不按 ID 自动换版。[模板类型与校验](../../desktop/src-tauri/src/wire/types/profiles.rs)

[工作流目录](../../desktop/ui/src/workflows.ts)按层、ID 和版本核对图，预检前再读工作区有效版本，回包须匹配同一引用及完整、不重复的节点集合。[画布和表单](../../desktop/ui/src/workflow-graph-editor.ts)共用[编辑草稿](configuration.md#自动保存与编辑草稿)，整图校验通过后才提交已有图的修改。节点属性可打开角色编辑，再返回画布核对绑定。[节点选角](../../desktop/ui/src/workflow-profile-picker.ts)通过 `profiles` 分层核对活动角色的种类、模态和版本，图中保存精确角色引用，无需角色管理或独立角色预检权限。

[内置预设](configuration.md#从群星预设新建)从群星左栏“星链”旁的 `＋` 进入。预设跨页核对活动、无诊断的有效图，按节点 ID 取真实引用，用原 ID 和显示名重建预设图。按 Core 的排序与默认值比较完整声明，包括端口、边、门、终点、预算、布局和模型，比较时忽略来源标记。角色另按当前生效的精确版本、指令、绑定及权限核对。多份匹配须显式选择。[图比对](../../desktop/ui/src/workflow-preset-matches.ts) · [角色匹配](../../desktop/ui/src/workflow-preset-roles.ts)

[预设更新](../../desktop/ui/src/workflow-preset-update.ts)单独比对可识别的旧流程与角色。保留自定义内容，仅为精确匹配旧预设的角色替换副本中的提示词。保存时重新读取原件和有效引用，复用匹配的新角色或创建缺项，另存新图，不覆盖原件或启动任务。

匹配已有图时跳过保存，无需图或角色管理权。新建时按实际写项核验管理权，每笔单独取票，以 `expected_revision=absent` 逐笔调用 `profile_save`。核对原层和有效版本后，用实收的 `{scope,profile_id,revision}` 组图并调用 `workflow_save`。回执须匹配物理层、原文 ID、`active` 和完整的 64 位小写十六进制修订。首错停止，已确认的写入独立生效。未知时凭原请求 ID 查询回执，并单独核对当前文件版本。[保存顺序](../../desktop/ui/src/workflow-preset-batch.ts) · [票据与回执](../../desktop/ui/src/bridge.ts)

群星的[会话列表](../../desktop/ui/src/workflow-runs.ts)与[工作流目录](../../desktop/ui/src/workflows.ts)分别读取会话摘要和模板。两组共用搜索框和归档入口。单击星链打开[准备页](../../desktop/ui/src/workflow-home.ts)。`workflows_list` 按项目查询有效层，未选项目时只查全局层。启动前按本次目标工作区重读有效版本，核对来源、ID、修订和诊断。目标目录中的同名覆盖项不能替代已选版本。 [项目选择](../../desktop/ui/src/workflow-workspace.ts)按配置记住最后一次明确选择的目录和工作树标识。临时模式只在内存保留。历史任务和项目专属模板优先沿用来源目录，失效时要求重选。

预设的“创建星链”止于回读和按权预检。“创建并运行”和使用已有图启动任务须以同一有效图版本和本次主模型取得完整预检报告。`blocked` 阻断启动，`conditional` 列出条件。工作流准备页和预设共用 `workflow_start`，按工作区、图来源层、ID 和修订共享草稿及启动锁。提交前复核连接、授权、选择和编辑状态。使用本次节点权限或简报共享时，窗口还会核对[权限方案](#模板接口与预检)和摘要。结果未知时所有入口均禁止重发。成功回执先记录树和首轮 ID，再跟随任务，跟随失败不再启动。[预设操作](../../desktop/ui/src/workflow-preset-library.ts) · [启动与跟随](../../desktop/ui/src/workflow-start.ts)

[工作流选模](../../desktop/ui/src/workflow-model-picker.ts)核对角色的精确版本和绑定后，才允许对自动分配的节点指定模型。[节点、启动和改参](../../desktop/ui/src/workflow-model-choice.ts)只传模型引用，继承强度。改参不触发账号查询。节点编辑用 `config_catalog(view=saved)`，准备页用 `view=running`，启动前复核所展示的继承主模型和后端。手填使用完整引用，模型表非空时只能用已有键。换连接后保留草稿，缺少新增能力时禁止带选择提交。Rust 同实例重取写回执前再次核对操作、选模及媒体权限，不能重取时保留原请求 ID 并报告 `run_unresolved`。

[工作流写入](../../desktop/ui/src/workflow-management.ts)按原工作区、物理层、ID 和基准版本提交。改稿后旧预检与确认失效。Core 规范化工作流图并计算修订摘要。Rust 只核验修订格式、回执归属和操作对应的状态。窗口仅对当前图定位安全诊断。发生冲突时保留草稿供对照，结果未知时保留请求 ID，先[核实原回执](configuration.md#核实工作流写入结果)。写后重读不会按同 ID 改选下层图。[图类型与校验](../../desktop/src-tauri/src/wire/types/workflows.rs)

[工作台](../../desktop/ui/src/workbench.ts)有 Agent 和群星两个主面板。群星的浏览范围、运行目标和 Agent 的返回位置分别保留。群星默认汇总已登记项目的[工作流会话](../../desktop/ui/src/workflow-runs.ts)，另有角色和工作流目录。底部公共工具区提供用量与配额、诊断日志和设置。[角色用量](../../desktop/ui/src/profile-usage.ts)也可从角色目录打开。[设置浮层](../../desktop/ui/src/control-center.ts)用分类导航管理模型与连接、提示词、工具权限、编辑草稿、外观、工作台偏好、诊断与关于页。[外观偏好](../../desktop/ui/src/appearance.ts)保存配色、系统深浅偏好、强调色、密度和排版，默认使用石墨紫（`obsidian`）。[工作台偏好](../../desktop/ui/src/workbench-preferences.ts)单独保存布局、快捷键、固定命令、侧栏字段和输入区操作。[界面语言](../../desktop/ui/src/i18n.ts)单独保存。开窗时优先使用手动选择，其次是 Windows 用户首选界面语言，再回退到 WebView 的第一语言。当前窗口的语言保持不变，切换偏好不会刷新页面或重发请求。

[设置面板](../../desktop/ui/src/settings.ts)连接后按 `profiles` 查询 `config_get`，仅 `missing` 提示[首次设置](../../desktop/ui/src/first-setup.ts)。首次设置和新建连接在左侧列出产品，右侧复用[连接页签](../../desktop/ui/src/provider-console.ts)和[官方模型表格](../../desktop/ui/src/official-list.ts)。浏览、搜索和点选未配置产品不会启动程序。新建本机登录的官方连接时，按产品能力提供“检查本机”和“获取模型”。前者检查安装和策略，后者才发起[模型发现](../../desktop/ui/src/official-discovery.ts)。唯一已校验的安装需与本次查询返回的 `installation_id` 一致才能自动选中。[新建目录](../../desktop/ui/src/setup-models.ts)独立记录选择顺序、选用目标和推理强度。首次创建用 `config_init` 同时保存连接和主模型，新增用 `config_apply`，均需明确提交。

[设置目录](../../desktop/ui/src/settings-directory.ts)无目录权限时可手填实例 ID 或模型引用。每次配置写入都携带所读的保存版本。保存引用后，[凭据表单](../../desktop/ui/src/credential-editor.ts)用回执版本核对实例、字段和键名，再单独提交本地值。配置和凭据分步生效。窗口在保存后刷新新会话模型，即使第二步凭据写入失败也保留第一步结果。

[模型与连接](../../desktop/ui/src/settings-directory.ts)始终显示产品列表，按保存修订和本机 ACP 声明区分内置产品与通用程序。Gemini CLI 入口只预填通用 ACP 参数。同产品可从下拉框切换或新建实例。[连接详情](../../desktop/ui/src/provider-management.ts)按实例 ID 和修订定位模型。设置浮层的关闭按钮、遮罩和 `Esc` 共用离开前的草稿保护。

[自动保存](../../desktop/ui/src/settings-autosave.ts)和[编辑队列](../../desktop/ui/src/edit-queue.ts)按对象记录输入及基准版本，串行处理写入。角色、图、预设、MCP 和改名也通过队列保留未生效的编辑。持久模式只向本机存储写入可恢复字段和必要的回执信息。恢复只还原输入。结果未知时按原票据[查回执](../../desktop/ui/src/edit-receipt.ts)，核对目标与版本，禁止自动重发。原请求已完成但版本又有变化时按冲突处理。[用户操作与确认范围](configuration.md#自动保存与编辑草稿)

[实例刷新](../../desktop/ui/src/provider-refresh.ts)在持久 Core 连接就绪后按保存目录和权限遍历已启用实例，不要求打开项目。定时刷新默认间隔 30 分钟，可调或关闭。“刷新全部”和定时刷新遵守相同的[产品、凭据和逐实例授权条件](configuration.md#检查实例与发现模型)。本机配置保存后只更新目录。单项手动刷新也要复核权限和来源。

[窗口缓存](../../desktop/ui/src/discovery-cache.ts)按连接、实例和操作合并同源请求，发起和接收时核对保存版本、目录依据和来源。[界面订阅](../../desktop/ui/src/foreground-inspections.ts)只决定展示对象，切页或关闭设置不取消共用查询，重开不触发重查。短暂失败时可标明并保留核实为同源的旧值，成功的空表则替换原结果。断连、停用、撤权或检测到程序和登录身份变化时，相应结果失效。仅供显示的旧值不能用于写入授权或证明推理强度。

每项操作由 Rust 在主连接上预留一次性请求 ID，另拨一个短连接，按普通握手核验同一 Core 实例及两条连接上的对应能力。取消会阻止尚未发送的请求或关闭该项短连接，不影响树订阅和轮次。已确认的结果优先。限额刷新或更新执行发出后丢失回执时，桥返回带原 ID 的 `run_unresolved`，不自动重发或回滚缓存。[检查短连接](../../desktop/src-tauri/src/bridge/inspection.rs) · [请求归属与取消](../../desktop/src-tauri/src/client.rs)

对于纳入诊断日志的检查，桌面桥收到匹配票据的命令错误时，按[诊断关联号规则](database.md#core-诊断日志)派生 `correlation_id`。独立账户查询不生成关联号。Codex 模型查询也可能正常返回带 `failure` 的报告，以便保留可选程序。桥核对产品、安装选择、实例与修订后，给这类报告附加同一算法生成的关联号。报告中不放原请求号。Core 的错误帧和模型报告都不能指定关联号。断连、票据或目标不符时，不为未确认的结果生成关联号。

[检查桥](../../desktop/ui/src/bridge.ts)用 `{prepare: instance_id}` 取得票据，再提交 `{ticket, params}`，或以 `{cancel: ticket}` 取消。页面同时核对连接、实例 ID、保存修订和当前请求。目标或草稿变化后，旧探测结果不会回填到新目标。[更新确认框](../../desktop/ui/src/provider-updates.ts)仅在预览含可执行项且已协商执行能力时显示确认。执行结果逐项区分 `updated`、`failed`、`skipped`、`cancelled` 和 `unverified`。丢失更新回执须重新检查本机版本，不推断失败或自动重试。

检查 HTTP 实例时，有配置管理权限的窗口将 `config_get` 读到的保存版本作为 `expected_revision` 传给实例检查。点选候选后，用完整 ID 作 `model_key` 再查同一实例和版本，优先打开已有条目。已有模型的有效修改自动保存，新建模型点“创建模型”或“创建并选用”，通过 `config_apply` 提交该版本的 `put_model` 和选定的绑定变更。空模型表首次添加时[一并保留已绑定的键](../../desktop/ui/src/settings-choices.ts)，避免切换到限定目录后原绑定失效。只有检查权限时按实例 ID 查询并省略版本，如另有 `config_catalog` 可从已保存的目录选择实例。[候选选择](../../desktop/ui/src/provider-inspection.ts) · [模型编辑](../../desktop/ui/src/model-editor.ts)

打开[诊断日志](../../desktop/ui/src/diagnostics.ts)后，每页至多保留一条专线和一个订阅。专线重用主连接的本机端点，核对同一 `instance_id`，只协商 `diagnostics`。检查短连接和日志专线都不会启动 Core。桥最多暂存 96 帧推送，含一帧已交给窗口、尚未确认的记录或缺口。窗口应用后调用 `logs_applied` 确认序号或缺口末端，该确认不发往 Core。积压超限或日志不可用只中断诊断。[专线握手](../../desktop/src-tauri/src/wire/logs.rs) · [订阅与确认](../../desktop/src-tauri/src/bridge/logs.rs)

[日志视图](../../desktop/ui/src/diagnostics-stream.ts)先订阅，再以返回的 `head_seq` 为上界读取最新页。历史翻页保持筛选和上界不变，不推进实时位置。专线恢复时重新订阅，从最后实际应用的位置向新补读到新上界，再显示其后的推送。换筛选时从最新页重读，关闭视图时释放订阅。[查询与缺口规则](#诊断日志查询与订阅)

窗口按工作区和会话隔离草稿与下一轮选择。持久连接支持[跨重启恢复正文](installation.md#新建线程与发送下一轮)。新建时 `start_turn` 省略 `session_id`，续轮传当前树 ID。未填写的选择字段省略，显式选择要求 `core`。普通对话默认 Full，输入栏的 [Agent 选项](../../desktop/ui/src/agent-options.ts)把模型与职责、临时提示词、子任务和常用组合分开显示。[默认分配](../../desktop/ui/src/binding-editor.ts)单独写入五项全局绑定，沿用配置版本和回执校验，不改已有会话的绑定。运行中可保留草稿，也可根据驱动能力[立即引导或排到下一轮](#运行中引导)。[提交按键](../../desktop/ui/src/submit-key.ts)使用 `Enter`，`Shift+Enter` 换行，输入法组字、键码 229 和长按重复事件不提交。启动回执只清除提交后未再编辑的字段，续轮状态由订阅更新。[草稿与发送](../../desktop/ui/src/composer.ts) · [选择与准入](../../desktop/ui/src/turn.ts)

[附件选择器](../../desktop/ui/src/media-input.ts)把文件选择、普通编辑器拖放和正文粘贴汇入同一校验入口。可追加、排序、移除多图。图片须为非空且可解码的 PNG、JPEG 或 WebP，核对类型、文件头和[后端上限](provider-protocols.md#图片与短视频)。过大的单图可在本地压缩，确认后才替换。模型和回放历史的媒体能力由 Core 最终核实。工作流按种子端口校验，保留单件种子、正文必填和原启动锁。

校验期间禁止提交，完成时复核当前选择、连接、工作区、树或工作流版本及草稿编辑版本。原件留在草稿中。[缩略图和大图预览](../../desktop/ui/src/media-view.ts)通过 `createImageBitmap` 解码本地文件并绘制到 Canvas，绘制后立即释放位图，关闭或失效后清空相应画布并丢弃迟回。预览无需上传、图片 URL 或额外的内容安全策略授权。

提交时先检查大小，再读取字节、核验文件头和计算 SHA-256。不超过 512 KiB 的图片通过 `media_upload` 一次上传。大图和视频按[分片协议](#会话媒体)上传，每片 256 KiB，末片按剩余长度截取，确认下一偏移才更新进度。三步固定同一工作区和可选的续轮树 ID。分片上传使用提交回执的 `media_id` 发送。桥[核对上传回执](../../desktop/src-tauri/src/wire/types/media.rs)后，窗口在原工作区与树范围逐项查 `media_stat`，仅使用本代 `staged` 且元数据匹配的原件。普通带附件轮次按顺序传 `attachments:[{media_id}]`，纯附件的 `input` 为空串。交接与新附件互斥。

[按需绘图](installation.md#绘图预览与另存)需要主连接协商 `media` 组。输入器和交接均不发送手动绘图参数。工作流单独按已核实的行星输出端口判断绘图权限，Rust 在同实例重取回执前复核授权。

[角色选择器](../../desktop/ui/src/profile-picker.ts)还需读取权限，只允许预检为 `allowed` 且 `worktree=inherit` 的恒星。切换目标或重新握手后，旧选择须重新核对或清除。`start_turn` 的 `profile_ref` 可与模型、强度及临时覆盖字段并存。桌面桥拒绝同时传入 `handoff` 或 `permission_tier`。Core 复核模板身份、模型和强度，已绑定的引用不可换成其他版本。提示词由 Core 合成，窗口不把它拼入用户输入。[首轮参数与能力](../../desktop/src-tauri/src/wire/types.rs) · [根轮准入](../../internal/core/selection.go)

窗口根据首屏的 `effort_locked` 核实锁定状态。缺少该字段时保留本窗口收到的模板首轮回执，不允许擅自选档。`root_view` 提供生效绑定，未提供模板引用，冷开会话时无法推断来源或版本。桌面续轮和交接均省略 `profile_ref`，Core 从[冻结副本](database.md#轮次绑定与规则记录)复核职责、请求模式和权限。首次调用切换备用模型后，窗口通过 `root_view` 核对当前绑定。普通续轮沿用该绑定，交接在 `handoff.applied` 后生效。[根轮复核](../../internal/core/profile_root.go)

已有线程须追上订阅边界才能续轮、准备交接或取消。整轮取消确认绑定当前实例、视图、树 ID 和活动轮次 ID，确认后才调用 `cancel_run`。按旧轮次 ID 查阅输出或交接详情均不改变操作目标。切换视图、断线和关窗不会触发取消。[窗口订阅与恢复](../../desktop/ui/src/session.ts)

[取消本次执行](../../desktop/ui/src/task-cancel.ts)只针对当前活动轮仍开放的子任务执行。`cancel_task` 属于 `core` 组，还须核实工作区、任务路径和准入序号。若当前投影缺少序号，窗口可用 `task_history` 从已应用的树头[向前查找最近准入](../../desktop/ui/src/task-cancel-history.ts)。无法核实时禁止提交。轮次或准入变化后原确认失效。收到 `not_found` 后只核实本次执行，不改投后续执行或整轮。两种取消的成功回执都只表示已受理，终态以 Core 记录为准。

窗口仅在发送或预览时调用只读的 `prepare_handoff`。已确认 `effort_locked=false` 且具备完整共享能力时，可先预览或在发送时自动准备。仅 `open` 和 `resume` 可直接提交。`replace` 须核对压缩范围与接手方，明确确认新开。未满足直发条件时须先预览确认。编辑后须重新准备。两条路径均复核实例、工作区、树、轮次、原绑定、接手方选择、任务输入和 `base_seq`，再按[交接请求](#轮次交接请求)向 `start_turn` 提交确认。两步都需要 `core`。等待交接回执或交接投递未确认时保留原绑定。窗口在交接已生效（`handoff.applied`）后切换绑定。`get_turn_handoff` 只需 `turn_handoff`，按树和轮次 ID 查询，普通轮返回空记录。[预览与详情](../../desktop/ui/src/handoff.ts) · [回执关联与恢复](../../desktop/ui/src/handoff-recovery.ts) · [桥接能力检查](../../desktop/src-tauri/src/wire.rs)

[待处理卡片](../../desktop/ui/src/interactions.ts)来自当前轮的 `pending`。按分类一次显示一张卡，同一轮收起后可从计数重新打开。窗口连接到 Core、协商到 `core` 且追上订阅边界后，自动按树、任务、类型和编号调用 `get_interaction`。每张卡片单独管理手动收展、详情请求、回答草稿和提交状态。显示详情和提交应答前均核对实例、视图、树、活动轮、待处理项身份和完整 `lineage`。根的 `admission_seq` 须等于 `start_seq`，路径须逐级匹配父子关系、已知准入序号和发起任务。迟到的详情不能覆盖其他卡片。[Core 人工交互](#core-人工交互)

对话内每个待项只有一份提交表单。未提交的答案和选项按待项身份保存在窗口内存。切回原树后须重新核实详情，换实例、待项失效或删除会话时清除相应草稿。[群星人工门](../../desktop/ui/src/workflow-progress.ts)先核对当前节点和待项，从进度面板定位到同一张审批卡片，定位不释放图订阅。

[待审媒体](../../desktop/ui/src/media-gate.ts)只取已核实的根审批详情。没有进度图时可预览获准引用，不能从摘要或哈希推断来源。有对应执行图时，按等待中的人工门、审批编号和根调用核实版本。按输入端口排序并跳过文本和未获授权的视频，逐项匹配生产节点、有效输出尝试、两端端口、类型、模态、大小及 SHA-256。行星转交的视频沿用原视频引用，多个端口可引用同一份视频。返工、换轮和其他端消费会使旧版本失效。

[媒体预览](../../desktop/ui/src/media-view.ts)从偏移 0 串行读取，每片最多 64 KiB。按原始字节核对引用、偏移、长度与 EOF，重组后核对完整长度和 SHA-256。图片从内存 Blob 解码到画布，绘制后释放位图。视频时长来自审批引用，分片结果不含时长。校验通过才创建临时 Blob 地址，用户主动播放，页面策略仅允许 `media-src blob:`。只保留一个预览，关闭、切换、来源移出、失权或页面销毁时停止播放，撤销地址并丢弃迟到结果。另存只对根生成图和已核实行星来源的生成图开放，核对成功回执的 ID、长度与摘要。结果未知时保留原请求 ID 并阻止重复提交。

卡片以纯文本显示任务路径、审批摘要和影响（`effects`）或题面与选项。只有点“允许本次”或“拒绝”才提交 `allow` 或 `deny`。允许手输时先取手输原文，否则按原选项顺序和对应分隔符组装答案。多题只在末题提交整组。窗口阻止同一待项重复提交，收到 `interaction.answered` 或 `interaction_not_pending` 时移除对应卡片。[应答接口](../../desktop/ui/src/bridge.ts) · [权限位](../../internal/driver/selection.go)

配置、凭据、模型提示词保存、会话管理、共享资料修改、取消子任务的本次执行、角色和工作流模板写入、带角色的首次发送、媒体上传、带附件发送、绘图、生成图另存、工作流启动与控制都先向 Rust 预留一次性请求 ID，再用该 ID 提交已确认的参数。已协商 `core` 或 `media` 时，包括纯文本、带角色、带附件和交接在内的普通发轮都使用受限票据。视频双权限齐备时，非交接的普通续轮即使只发文字，也必须走同一票据和脱敏链路。每次上传、每片写入、视频提交与发轮各自预留，逐步复核连接、目标和草稿，区分未提交（`write_not_submitted`）、明确拒绝和结果未知。上传结果未知时停在上传步骤，保留该步请求 ID，用户须重选原件。[提交与回执](../../desktop/ui/src/bridge.ts)

配置初始化与修改、凭据写删、模型提示词保存、角色或工作流保存、[星链补充要求](installation.md#给星链补充要求)、会话改名、引导与撤回、整组回答在丢失回执后不重发。可按原实例、请求 ID 和方法[查询原回执](#跨重启核实写回执)。其他写命令（含普通发轮、审批和单题应答）遇到传输中断时，桥仅在重连同一实例并通过原授权检查后，使用冻结的原请求恢复一次。仍无法确认时返回带原请求 ID 的 `run_unresolved`。窗口不自行重发。[Rust 桥](../../desktop/src-tauri/src/bridge.rs) · [连接与路由](../../desktop/src-tauri/src/client.rs)

[启动面板](../../desktop/ui/src/workflow-start.ts)按项目和图的精确引用保存任务正文、种子与本次主模型。改选或撤销本次指定会作废旧预检，并重读同一有效版本。预检和启动携带相同的 `main_model`，未指定时均省略。恒星有图片或视频输出端口时，启动参数中的 `seed_attachment` 使用该端口 ID 和本项目无树 ID 的上传回执。窗口按启动回执、列表和根首屏的 `tree_kind` 识别工作流树。选中会话后显示对话，可展开该会话的工作流进度。[进度视图](../../desktop/ui/src/workflow-progress.ts)按工作区和树 ID 查询，根首屏不可用时仍可核实。图中只有产物版本引用，没有媒体 ID。

[图订阅](../../desktop/ui/src/workflow-stream.ts)应用同一树头的全部页面后才开始跟随。图和主树共用连接，各自最多积压 96 帧、6 MiB，包含已投递未确认的帧。树事件按批累计确认，图增量按 `prev_state_seq` 衔接并独立确认。同代重连从已确认的图版本续订，换代、游标过期或图流积压超限时单独重取全图。进度跟随所选任务，独立于右侧详情栏的开合。[订阅路由](../../desktop/src-tauri/src/client.rs) · [图流桥](../../desktop/src-tauri/src/bridge/workflow.rs)

[控制面板](../../desktop/ui/src/workflow-controls.ts)仅在跟随有效且没有待核实删除时启用。[挂起决策](../../desktop/ui/src/workflow-decision.ts)只能使用图提供的动作和目标。[失租裁决](../../desktop/ui/src/workflow-resolution.ts)只接受 `lost_run`，由用户确认外部影响和原轮结局，同时终止实例需要额外确认。普通人工门沿用当前根轮的审批卡片。

提交前复核当前连接、视图、工作区、树、原轮、待项、图版本和所确认的参数。两项控制用原始 JSON 字符串传递参数，Rust [严格解析](../../desktop/src-tauri/src/wire/types/workflow_control.rs)并在合并前检查额度映射的重复键。桥只按已发送的请求 ID 和登记方法认领回执，完整回执含长度头限 1 KiB。进度增量可先于回执到达，窗口保留较新的图。冲突时重新核实，结果未知时按原树保留请求 ID 并锁定提交，直至用户核实。

## Linux 与 macOS 本机 IPC 端点

端点按有效 UID 与已存在的规范化配置目录确定。Linux 保留路径字节，macOS 通过打开的目录描述符获取磁盘拼写并核对目录身份。Linux 的运行目录固定为 `/tmp/starscode-<euid>`，macOS 为 `/private/tmp/starscode-<euid>`。两者均独立于 `TMPDIR` 和 `XDG_RUNTIME_DIR`。键由十进制有效 UID、一个 NUL 分隔符及规范路径组成的字节串计算 SHA-256，`Endpoint.Key()` 保留完整的 64 个小写十六进制字符。目录中的 `core-v1-<h>.sock`、`core-v1-<h>.lock` 和 `core-v1-<h>.new` 使用键的前 32 个字符。[Unix 端点](../../internal/localipc/endpoint/endpoint_unix.go)

`Resolve` 和 `Dial` 只读，运行目录须位于配置目录树之外。监听端验证系统临时目录及其祖先，再以目录描述符操作归当前有效 UID 所有的 `0700` 运行目录。它独占锁定同主、单硬链接的 `0600` 锁文件，持锁探测已存在的同主套接字。连接被拒且目录项身份一致时才清理孤儿。监听端在 `.new` 绑定并校验 `0600`，随后原子重命名为 `.sock`。关闭时持锁核对具名锁和套接字的身份，只移除自己发布的目录项。锁文件跨关闭和崩溃保留。[监听与回收](../../internal/localipc/endpoint/endpoint_unix.go)

Linux 使用 `SO_PEERCRED` 核对对端有效 UID，macOS 使用 `LOCAL_PEERCRED` 并验证凭据版本。双方在协议握手前完成核验，成功后交付支持读写截止时间的原生 Unix 连接。单条连接核验失败后可继续接收下一条连接。只有已验证目录下的端点缺席，或连接已验证的套接字被拒，才触发 `DialOrLaunch` 的启动流程。[Linux 凭据](../../internal/localipc/endpoint/endpoint_linux.go) · [macOS 凭据](../../internal/localipc/endpoint/endpoint_darwin.go) · [启动协调](../../internal/localipc/endpoint/launch.go)

## 执行流程

[主循环](../../internal/agent/loop.go)取得会话独占锁 → 恢复尾部工具结果 → 保存用户输入 → 构建上下文 → 请求模型并检查终态 → 保存响应。只有响应完整且批次内调用 ID 唯一时才保存并执行工具调用。收到非完整终态或重复调用 ID 时，保存可展示的正文、思考及完成事件携带的用量，丢弃工具调用及原始回传块，再报告错误。终态响应保存成功后才发送 `assistant_end`。

串行工具完成后立即保存，再开始下一个。连续独立 task 并行，运行期间按调用顺序保存已完成的结果。保存失败或取消后停止新派发。取消后，在共享宽限内及时保存已完成的真实结果，即使排在前面的任务还在收尾。等待已派发任务退出后，为确定未派发的项补写 `not_executed`。到达运行树的收尾截止时间或失去租约时立即停止补写。下次取得租约后，缺少记录的尾批调用标为 `outcome_unknown`，会话恢复不会重放外部操作。

Native 根运行取锁前建立共享预算。`chat.max_iterations` 默认为 `0`，省略或设为 `0` 时不限步数。正数只约束 Native，父会话、新建及续接的 Native 子任务共享计数，每次逻辑模型请求消耗一步。按需绘图、自动原生压缩、实际请求摘要回退和溢出后的重新推理也分别计步。传输重试只占用时间。等待人工应答到重新获槽的时间从发起调用的有效耗时中扣除。根有效耗时到期主动取消整棵运行树，每次用户提交重新计量。[人工交互计时](#core-人工交互) · [chat 配置](configuration.md#chat)

每次会话运行独立记录最近两倍 `repeat_limit` 个完整保存的工具批次签名。按调用声明顺序比较工具名、规范化参数及结果类别和摘要，结果变化算作进展。忽略调用 ID 和结果中新生成的 `task_id`，参数中的 `task_id` 参与比较。结果截断前识别 Go 错误、shell 非零退出、`task.error` 和 MCP `isError: true`。成功的纯只读批次（例如文件读取、搜索、查目录或 `task` 查询 `state`）不计入重复窗口，读取失败、未知工具及有写入效果的批次仍计入。默认遇到五个相同批次或五对交替批次，即在下次请求前结束运行。子任务检测到重复时通过 `task.error` 返回原因。[重复检测](../../internal/agent/repeat.go)

普通手动轮次默认 `Full`，Native 在授权范围内直接执行工具。命中顶层 `permissions` 的 `deny` 或 `ask` 时仍拒绝或请求单次审批。`Plan` 在工具列表和执行入口都禁用文件修改、Shell 和 MCP，仍可保存会话、生成摘要和使用启用的网页工具。另有绘图授权时还可触发独立计费的绘图调用。具体工具与执行边界见[配置](configuration.md)、[工具表](tools.md)和 [SECURITY.md](../../SECURITY.md)。

Engine 在各轮重建的工具注册表之间共享一份文件证明缓存。键由会话 ID 和精确路径组成，父子、兄弟会话各自取证。已有文件的别名按实际目录项匹配。文件缺失时，按记录时的逐段大小写规则和 Windows 短名识别删除冲突。每个 Engine 最多保留 256 项，按插入顺序淘汰，更新原项保留其顺序。读取每页前登记票据，成功到达 EOF 后可记录原始字节 SHA-256。同会话修改同一目录项时作废其在途票据，旧读取仍可返回正文，完成后不再登记证明。Engine 重启后缓存为空，恢复的工具结果仅用于会话上下文。修改工具在进程内持锁核对并在成功发布后更新证明。源码见[文件证明](../../internal/tools/file_versions.go)和[注册表装配](../../internal/agent/features.go)。

`read` 使用固定缓冲逐块扫描，只保留当前页。普通行页同时校验 UTF-8、计算原始字节哈希和统计行数。`page_only` 或超过 8 MiB 时仍支持按行偏移，返回字节游标，并流式读取剩余原始字节完成全文件哈希。每种页都可登记版本。最终 JSON 每页最多 16 KiB。详见[读取与续页](tools.md#读取与续页)和[文件读取](../../internal/tools/read.go)。

Native 子会话通过 `task` 执行并复用 Engine。工作目录默认继承自父会话，持久 Core 也可分配独立 worktree。子会话独立保存消息，普通父会话接收子任务结果，工作流恒星接收状态页。`task_id` 续接保留角色、模型及节点权限上限。Core 通过执行槽调度子任务。调用模型根据目标和修改文件是否重叠判断独立性。内置文件修改串行执行并检查哈希冲突，共享目录中的外部 shell 和编辑器可并行修改文件。[Core 同级 worktree](#core-同级-worktree) · [模型回退规则](configuration.md)

## 上下文与压缩

Native 的普通推理请求以两条 system 消息开头。第一条按顺序包含基础指令与版本、原样插入的非空 `RuleBundle.Text`、有界技能目录。绑定角色模板时即使规则正文为空也使用中性的 StarsCode 身份。提示词语言、身份、版本、规则、目录和目录额度相同时，第一条消息跨轮逐字节相同。第二条包含 UTC 日期、工作区、模型、模式、已设置的角色和模式限制，普通调用还按实际注册表加入主 Agent 或子代理的职责及工具说明，具备 `Task` 权限时加入委派提示。

运行开始构造这两条消息，并用于每次工具步骤、压缩重建和超限重试。工具定义按名称排序并每轮估算一次。两条 system 消息之后依次追加旧的原生回放或文本摘要、必要的续接提示，以及按会话内 ID 增量读取的未归档记录。本地 token 估算包含原始协议状态。参阅[提示词与历史](../../internal/agent/prompt.go)和[技能目录额度](skills.md#文件技能)。

**任务记录恢复。** Core 在组包时依据已提交的记录和[当前接收方的可见范围](database.md#任务记录与可见范围)重新生成摘录。优先保留任务目标、最新要求、首条待处理补充、最近补充和有效计划。计划标明模型作者和版本，要求变化或返工后会提示复核。失效计划不再提供正文。近期进度按事件顺序选取，工具结束只说明已有回执，操作结果不明时应先核实实际影响。[摘录与取舍](../../internal/core/notebook.go)

星链摘录还显示当前 `state_seq`、待验节点、审核结论、阻断或完成进度、剩余次数，以及与[监督状态页](tools.md#工作流监督)一致的下一步建议。获准查看的失败详情来自当次执行的已提交记录。失效产物不再提供引用。核对有效产物时要看生产尝试 `output_attempt_no`、端口和摘要，返工后即使摘要相同也要重新查询。完整版本和可用动作可通过 `task` 的 `state` 分页核对。[星链摘录](../../internal/core/notebook_workflow.go)

摘录连同转义、标记和封装最多 8 KiB，按窗口和帧余量缩减，不挤占本轮输入、规则或必需产物。空间不足时可只保留待处理数量或省略标记和读取入口，也可能省去摘录。有待处理补充时，从[任务记录](tools.md#任务记录)的 `requirements` 首页连续读取。自动摘录不产生签收、确认或审批，不推进任务或重发操作，也不额外调用摘要模型。

Native 在每次组包、压缩或超限重建后重新装入获准内容，不把自动摘录重复存为用户消息。Codex 和 Claude Code 仅在 StarsCode 可控制的轮次输入和工具回包中接收记录。官方后端内部如何压缩由该程序决定。交接请求保持已确认的内容，不附加笔记。未注册或工具规则不允许自动投递时跳过。[组包](../../internal/agent/loop.go) · [恢复与工具回执](../../internal/agent/notebook.go) · [官方输入](../../internal/driver/notebook.go)

Core 中的 Native 根和子任务使用非空规则包时，在首次主推理请求组装完毕、调用 Provider 前确认 `rules.applied` 回执已提交。提交未确认时停止派发。Native 回执表明规则已进入本地请求，Codex 回执表明官方线程已接收注入，Claude 回执表明带本轮规则的初始化已通过核验。[Native 请求组装](../../internal/agent/loop.go) · [Codex 规则投递](#codex-app-server-驱动) · [Claude 规则投递](#claude-code-官方-cli-驱动) · [规则回执](database.md#v2-树事件日志)

Engine 在内存中按 Provider ID、实际模型 ID 和请求种类分别校准主对话、子对话及文本摘要。倍率初始为 1。完整终态提供正的输入用量时，用 `PromptTokens()` 除以本次实际发送的估算量，将结果限制在 1 到 2 后以精确分数替换倍率。`PromptTokens()` 汇总未缓存输入、缓存读取和缓存写入。主对话及子对话的估算包含打包后的消息和工具定义，文本摘要估算最终两条消息。原生压缩的用量不参与校准。见[用量校准](../../internal/agent/context_budget.go)。

已知窗口的消息预算为 `B = max(0, floor(U / k) - T)`，其中 `U` 是扣除输出上限和留白后的可用输入，`k` 是当步校准倍率，`T` 是本轮工具定义估算。预算耗尽时在送出推理请求前报错，恰好等于预算时可发送。见[窗口与输出上限](configuration.md#顶层与-provider)。

除[交接首个请求](#根轮交接与后端切换)外，上下文打包先按原调用顺序配对工具结果，再截短大段正文。已知窗口超预算时，先按可节省的 token 清理较早工具输出，再从最早的段开始裁剪。可裁剪的段包括合成续接提示及其后残留的旧回复，以及较早的完整用户轮次。裁剪时按被移除内容递减估算量，确定范围后一次整理消息切片。`TrimmedBodies`、`ClearedTools` 和 `DroppedTurns` 分别统计截短正文、清理工具结果和移除实际用户轮次的数量。前导 system 消息、前置原生压缩窗口和最后一轮会保留，打包后仍超限则报错。窗口未知时执行配对和单条截短。正文截断提示按实际省略字符数生成。完整记录仍保存在会话日志中。见[上下文打包](../../internal/contextpack/pack.go)。

构建请求时，无正文和工具调用的历史 assistant 消息仅在当前 provider、协议和实际模型有可用回放块时发送。切换模型后的无效回放和 Anthropic 旧记录中的空文本块都按此规则跳过。

普通根轮保留当前 Native 绑定下的用户媒体。助手生成图和行星旧尝试的媒体不会自动送回模型，只保留随附文字。再次使用生成图须显式选择，或经本次工作流消费边授权。文本只估算一次，每个待回放的图片引用另计 1,024 个 token，视频另计 `512 + 512 × ceil(duration_ms / 1000)`，实际用量以 Provider 返回值为准。摘要锚点和整轮裁剪不能越过首个待回放的用户媒体，只处理此前的文本前缀。保留媒体后仍放不下即报超窗。[回放筛选](../../internal/agent/prompt.go) · [估算与分割](../../internal/contextpack/estimate.go)

Core 为每段 Native 私有会话在[首次准入](../../internal/core/compact_binding.go)时记录文本摘要目标。根轮和子任务分别绑定。续轮沿用原目标，实际发出摘要请求前复核身份和凭据，避免共享引擎上的其他会话改变历史接收方。首次或替代交接新建段时重新选择，切回可核实的原线程时保留原目标，原树的工具权限上限不变。后端原生压缩仍由主后端处理。下述日常压缩规则不适用于[交接导入](#压缩结果与签收)。

开启自动压缩时，原始消息估算严格超过已知消息预算的 75% 可触发预防性压缩。预防性压缩和溢出后压缩以当步消息预算的三分之一作为尾部目标。窗口未知时，溢出后压缩按未归档记录的估算量取三分之一。尾部至少保留最新的一条消息或整个工具批次，目标为零时也如此。TUI 的 `/compact` 仅提示使用自动压缩。[摘要压缩](../../internal/agent/compact.go) · [压缩配置](configuration.md#chat)

文本请求保留完整的旧摘要，输出预算取 4096 个 Token 和摘要模型[输出上限](configuration.md#http-provider)中的较小值，并按摘要模型自身的校准倍率约束最终系统消息和用户消息的估算量。请求选取能装入预算的最长连续前缀，按完整工具批次归档，并在缺项、游离结果或放不下的批次处停止。固定内容或首个完整单位超限时在发请求前报错。没有可归档的前缀时跳过。完整终态和非空白正文通过校验后，在同一次租约写入中更新摘要与锚点并清除旧回放。锚点指向实际送入摘要的最后一条原始记录。

Responses 模型显式开启 `nativeCompaction` 且待回放窗口不含媒体时，优先处理全部未归档记录，并保留同源旧窗口或旧文字摘要。原生请求仅使用历史段。没有有效新记录时跳过。原生成功时用同一次租约写入保存校验后的完整窗口、换模用的文字备份和原始末条记录的锚点。

原生压缩失败时，若本次请求已有[有效用量回执](provider-protocols.md#直连请求的用量与费用)，只结算这次调用，不再请求文本摘要，原摘要、回放窗口和锚点保持不变。没有回执时，能力不可用、服务错误、坏窗口或必保文字超出备份容量仍可回退一次文本摘要。角色候选尝试、失租、取消、超时、运行预算耗尽或写入失败时不回退。

预防性压缩的一般失败会提示原因，并用旧状态继续基础打包。失租、运行预算耗尽或本轮取消会结束本轮。交接首个请求、角色候选尝试、绘图或含视频的请求不做溢出重试。其他请求在服务端报上下文溢出且尚未返回正文、思考或有效用量时，本轮可尝试一次压缩，锚点推进后才重试推理。日常压缩的单次请求时限为 180 秒。

## 错误与取消

工具错误作为观察保存，供模型下一轮处理。允许重试的 Native 请求只有在尚未交付任何流事件且未收到有效用量时，才会[有限重试](provider-protocols.md#原生压缩与重试)。中断前已输出的部分内容会保留。`StreamAccumulator` 分别累积正文与思考增量，在完成或中断时读取字符串，使用后不复制累加器。主循环会话读写失败会结束本轮。[流累加器](../../pkg/providerapi/provider.go)

Core 用[固定失败分类](../../pkg/providerapi/failure.go)表达可确认的配置、程序、网络、认证和服务端证据。桌面以[失败摘要与详情](../../desktop/ui/src/failure.ts)展示来源、阶段、允许的状态码和下一步建议。可重试标记只供展示，不改变原调用的重试、取消或候选策略。

持久 CLI 收到 SIGINT、SIGTERM、连接 EOF 或输出写入失败时关闭连接，活动轮继续由 Core 执行。临时 CLI 在同样的情况下关闭进程内 Core。输出通道失效时，CLI 返回首次写入错误。写请求丢失回执时仅向同一 `instance_id` 重发相同请求 ID 和参数，换代后返回 `run_unresolved`。[CLI 使用说明](usage.md#cli) · [命令回执](../../cmd/starscode/turn_ipc.go)

持久 TUI 收到 `Ctrl+C`、`/quit` 或可捕获的关窗信号时释放客户端与订阅。存在已知活动轮且 stderr 可写时，在恢复终端后输出含完整 ID 的 `starscode attach T R` 和 `starscode cancel T R`。`/new` 和切换会话只离开当前视图。在运行视图中，Esc 先收起面板或补全候选，随后须发起并确认取消才提交 `cancel_run`。[TUI 退出与取消](usage.md#退出与取消) · [退出实现](../../cmd/starscode/tui.go)

Core 的 `cancel_run(tree_id, run_id)` 取消整轮。进程内的 `Core.CancelSubtree(driver.ParentRef)` 按树、轮次、节点和准入序号取消当次子树。取消、到期和 Core 关停会封住对应范围的建项、消费和派发，移除待派项并通知非终态后代。确认 `task.cancel_requested` 后，同一次投影原子关闭该范围的全部人工待项。已消费但尚未交付的应答停止交付，日志保留已确认的消费记录。单支取消或失败时，父任务收到该支的工具错误，健康的兄弟任务继续。取消与自然完成在同一次调用上裁决一次。[级联取消](../../internal/core/scheduler.go) · [取消投影](../../internal/core/tree.go)

取消、预算到期或关停后，收尾使用首次有效触发时刻加 3 秒作为共享截止 `D`。墙钟到期以约定的截止时刻为触发时间。受影响的进程终止、取消标记、结果和终态补写、提交确认及句柄和租约释放共用 `D` 或已有的更早截止。到期仍有执行者或写者时，Core 报告 `deadline_exceeded`，保留正在使用的资源及已确认的提交边界。Core 关停负责并发关闭共享 Engine。单次工具超时约束当次调用，每次提交重新计量。[Core 关停](../../internal/core/core.go)

文件会话的 `io.lock` 等待遵循调用的取消与截止时间。写者在跨进程等锁期间释放 Store 的内部互斥锁，取得 `io.lock` 后在落盘前再次检查上下文、租约与 Store 状态。即使 `io.lock` 仍被占用，会话操作结束时也会释放自己的 `turn.lock`。主循环在持有租约时恢复未归档的尾批结果。[会话存储](database.md)

Engine 关闭先封住新运行和 MCP 连接发布，通知正在运行的任务树，并在缓存锁外并发关闭已缓存的连接。`Engine.CloseBy(D)` 接收绝对截止时间，每个任务树使用自身收尾截止与 `D` 中较早的时间。Engine 确认全部写入者在宽限内退出后才关闭 Store。若截止时仍有写入者，返回收尾超时并保留 Store。并发和重复关闭共享同一次结果。[Engine 生命周期](../../internal/agent/engine.go)

关闭本机 stdio MCP 服务时，客户端先尝试中断进行中的读写，再请求终止进程树，随后关闭输入管道并等待退出。即使 Windows 写管道不支持截止时间，也会保留输入端到进程树终止请求结束，避免服务因提前读到 EOF 而先行退出。若只能回收根进程、等待超时或输出管道仍被占用，诊断会保留实际回收范围与错误。[stdio MCP 关停](../../internal/mcp/stdio.go)

Core TUI 将已提交的事件投影为根输出块、任务树状态和待处理项。`Ctrl+O` 浏览根输出，`F5` 查看多级任务树和[审阅记录](usage.md#审阅记录和差异)，`F6` 查看待审批和待回答项，`F7` 核对交接记录，`F8` 查看共享资料。子任务短称取 `task_id` 前八位并加省略号，选中后可核对完整 ID。只有收到对应的执行记录才显示执行号，冷快照缺失时不推算。运行中在主输入框编辑的内容保留为下一轮草稿。`F9` 的引导单独编辑和确认，受理后按后端能力即时投递或排队。`F1` 可[搜索命令和选择是否保存普通草稿](usage.md#命令搜索与终端偏好)。[TUI 快捷键](usage.md#快捷键与命令) · [流事件投影](../../internal/tui/core_stream.go)
