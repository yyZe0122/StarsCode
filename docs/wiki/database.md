# 会话存储

桌面端、TUI 和轮次 CLI 共用持久 Core。它把平台状态保存在 `<config>/platform/v2/core.db` 的 SQLite WAL 数据库里，换代后按已提交事件恢复。Core 的 Native Store 位于 `<config>/platform/v2/native-sessions/<sha256_hex(session_id)>/`，按绑定的私有会话 ID 恢复模型上下文。此目录名由完整会话 ID 的小写 SHA-256 得出。[Core 生命周期](architecture.md#core-生命周期)

`starscode tui --session T` 按当前工作区打开 v2 根树视图并等待输入。`starscode run --session T "任务"` 在该工作区的普通根树上直接发起新轮。TUI 的 `Ctrl+S` 或 `/sessions` 显示工作区最近活跃的最多 50 棵未归档根树。在最近列表按 `Tab` 进入[跨项目会话目录](usage.md#跨项目会话目录)，按页查找普通会话和归档。指定轮次可用 `/resume T R` 查看，或用 `starscode attach T R` 跟随。跨项目查找星链及其归档任务请用 [`F4` → `1`](usage.md#终端群星工作台)。子会话由原父节点通过 `task_id` 续接。[CLI 与 TUI 使用说明](usage.md)

## 模型调用与独立选模

v2.2.0 起按实际发起的调用记录用量。树内 `model.called` 以树 ID 和事件序号标识调用，绑定轮次、任务、准入序号、执行时的实例、模型引用、实际模型 ID 和用途。交接摘要、只读补查和中断时取得的直连用量可用 `model.measured` 指回调用序号。公开订阅中这两类私有事件的载荷均为 `{}`，仍按序确认。同一次直连调用的普通用量事件和私有回执只结算一次。用量增量按调用归并，压缩、绘图与主线程分开。预检、排队和未启动的请求不计入调用。[调用记录](../../internal/core/tree_model.go) · [投影与分页](../../internal/core/model_usage.go)

自动选模进入新树时（包括选模失败后用首个已通过预检的候选启动），计量随首条 `run.started` 提交，随树删除。已发起但未能提交首条事件的调用（含失败）由 `SaveRoutingUsage` 写入 `events`，以 `routing_call_id` 去重，独立于任何树。记录包含时间、工作区键、模型归属、用途、计量口径、失败标志、上报用量和可选报价。`ListRoutingUsage` 和 `RoutingUsageRange` 按调用 ID 分页或按时间范围查询，不保存提示词或对话正文。[选模归属](../../internal/core/turn.go) · [独立用量](../../internal/session/sqlite_routing.go)

新发出的直连文本调用按当时的目录快照匹配服务端点和完整 API 模型 ID。只有唯一精确匹配才会在 `model.called` 或[选模记录](../../internal/session/routing_usage.go)中保存可选的 `price`。报价只含美元单价、上下文档位和 Gemini 输出计数标记，不含地址、凭据或原文。压缩、交接摘要、自动选模和只读补查分别按实际接收方取价。官方程序、绘图和含媒体的请求不套用文本价格。历史记录没有报价时不回填，刷新目录不会改变已保存的报价。

两种用量查询都先归并同一调用的已确认用量。如果有服务商上报的金额（包括零），只计该币种的实报。其余调用按[当时报价](../../internal/core/model_cost.go)和可核实的 Token 分项估算。必要分项、费率或计量口径不明确、总数矛盾或金额超出范围时，费用保持未知。

[逐轮用量](installation.md#查看逐轮用量)从已提交的本轮事件读取，不新增计量表。主任务的轮次起始取 `run.started` 序号。子任务的执行号取 `task.admitted` 序号，首次模型尝试起始取 `task_start` 序号。未启动时没有尝试起始。`candidate.switched` 沿用原执行号，以切换序号开始新尝试。`first_call_seq` 标识该组首次模型调用。同一尝试按实例、引用、记录的模型 ID 和用途分组。随根启动提交的自动选模单列，树外独立选模不计入。每个 Token 字段单独统计有值的调用数。Codex 只计已记录的增量，Claude Code 只计一次结算。仅上报费用的调用也可计入用量上报数。[归属与汇总](../../internal/core/turn_usage.go)

`--ephemeral` 的任务树、独立选模记录和模型用量汇总均使用内存，运行数据零落盘，退出时释放。临时 Core 提供 `model_usage` 和 `turn_usage`，不开放官方配额和 Git 摘要。持久 Core 的官方配额也仅短期保留在内存。[Core 装配](../../internal/core/core.go) · [配额边界](architecture.md#官方配额查询)

## Native 会话文件

| 文件 | 用途 |
| --- | --- |
| `events.jsonl` | 权威追加日志，每行是 UTF-8 JSON，包含格式版本 `v: 1`、事件和事件内容的 CRC32C。 |
| `meta.json` | 可重建的缓存。保存会话小元数据、最后消息 ID、已覆盖字节偏移和边界 CRC、最近摘要和锚点偏移。缓存自身也有 CRC32C。 |
| `turn.lock` | 会话运行和配置更新使用的互斥锁。 |
| `io.lock` | 追加、截断和测量读取边界时短暂持有的锁。 |

日志记录创建、配置、消息和摘要事件。每个会话的消息 ID 从 1 严格递增，消息保存正文、工具调用、提供方回放块与用量。Native 私有会话的空标题取首条非空用户正文的前 80 个 Unicode 码点。v2 [会话列表标题](#工作区与会话标题)由 Core 单独生成。创建、配置和消息使用 UTC RFC3339Nano。追加消息和配置变更推进会话的更新时间。通用压缩记录文字摘要和锚点，原生压缩还保存完整回放窗口。摘要更新保留更新时间和原消息。

## 媒体副本

[图片和视频上传](architecture.md#会话媒体)进入当前 Core 的暂存区。持久 Core 将分片上传写入私有的 `<config>/platform/v2/media-staging/`，临时 Core 使用内存。图片核对 PNG、JPEG 或 WebP 魔数与声明 MIME。视频只解析容器元数据，不解码画面。`video/mp4` 须以带兼容品牌的 `ftyp` 开头，含视频轨、非空 `mdat` 和可用的影片时长。`video/webm` 须有 `DocType=webm` 的 EBML 头、视频轨和对应的非空数据块。时长须大于零且不超过 60 秒，`duration_ms` 向上取整。[MP4](../../internal/session/media_video_mp4.go) · [WebM](../../internal/session/media_video_webm.go)

每代 Core 的分片上传预留、待认领图片和视频、绘图候选共用配额。持久 Core 限 **1 GiB、128 项**，临时 Core 限 **16 MiB、64 项**，超额返回 `media_quota_exceeded`。未完成上传从初始化起限 10 分钟，分片不续期。内联图片上传成功或分片提交成功后，须在 10 分钟内认领。同一暂存 ID 只能由一棵树认领。暂存不跨 Core 重启，重取回执不会恢复过期对象。[配额与认领](../../internal/session/media.go) · [分片提交](../../internal/session/media_video.go)

持久 Core 先在 `<config>/platform/v2/media/<workspace_key>/<tree_id>/<media_id>` 原子发布不可变副本，再提交绑定记录并释放暂存额度。`workspace_key` 来自已核验的工作区身份。Unix 私有目录和文件权限分别为 `0700`、`0600`，Windows 使用当前用户 SID 的私有 DACL。临时 Core 只用内存，已绑定项也占临时 Core 配额，退出时释放，不提供导出。[副本读写](../../internal/session/media_file.go) · [Core 装配](../../internal/core/core.go)

普通轮次在付费选模前核验整批新上传的归属、长度和摘要，在同一把锁内复核全部暂存 ID 后一次认领。副本在单次树事件追加前发布。明确失败会撤销本批候选，追加确认或结果不明时消费本批 ID。引用同树已绑定的附件不会改变原件的归属和生命周期。[批量认领](../../internal/session/media_batch.go) · [根轮准入](../../internal/core/media_turn.go)

- 根输入和工作流种子随 `run.started` 绑定。单件写 `media`，多图按输入顺序写 `attachments`，两者互斥。行星在 `task.admitted` 固定输入。生成图须随根的成功 `run.finished` 或行星的成功 `task_end` 提交才可见。文件或 Native 私有消息单独存在不能授权读取。[输入绑定](../../internal/core/tree_media.go) · [输出绑定](../../internal/core/tree_media_output.go)
- 普通根轮可以没有生成图。绘图请求和返回的图片先受本次根调用的授权与归属约束，只有生成成功且根轮以 `completed` 提交时才能出现一张新的输出引用。失败、取消、未确认提交或仅有暂存文件都不能证明生成成功。工作流图片继续随行星产物版本处理。[根输出提交](../../internal/core/tree_media_output.go) · [绘图调用](../../internal/core/drawing.go)
- 带媒体的 Native 消息使用可选 `text` 块，后接 1–64 个有序 `image_ref` 或一个 `video_ref`，助手只可带一张生成图。引用含归属、ID、MIME、字节数、SHA-256 和视频时长。媒体原件、Base64 和 data URL 不写入会话历史、`Replay`、树事件、订阅或诊断。普通订阅也不附媒体引用。[消息格式](../../pkg/providerapi/media.go) · [订阅过滤](../../internal/core/tree_input.go)
- 已绑定引用仅限原工作区和原树。跨树访问与未知 ID 均返回 `media_not_found`。冷历史只读提交元数据。执行、分片读取和导出核对完整副本，缺件或损坏返回 `storage_error`。[媒体查询](../../internal/core/media.go) · [分片读取](../../internal/core/media_read.go)
- 桌面[预览图片](installation.md#绘图预览与另存)和[播放待审视频](installation.md#查看工作流进度)仅在内存里重组和解码，不另建文件。视频播放地址只在当前预览期间有效。显式另存的生成图属于工作区，删除会话不会清理它。桌面端只在当前窗口保留另存结果提示。[另存核验](../../internal/core/media_export.go)

## 临时会话

`starscode tui --ephemeral` 和 `starscode run --ephemeral` 各有一个进程内 Native Core，`OpenSQLite` 为每个实例独占一条 `:memory:` 连接，Native Store 和私有副本也在内存中。临时模式只读现有配置，不创建树目录、会话目录、端点锁或运行日志文件，退出时释放内存且无接管提示。临时 TUI 的 `/new`、`/sessions`、`/resume` 共用该实例。临时 TUI 启用主任务和子任务的 `ask_user`，临时 CLI 默认关闭。普通临时轮次也默认请求 Full，`--mode plan`、职责和工具规则可收窄权限。[临时数据库](../../internal/session/sqlite.go) · [内存会话存储](../../internal/session/memory.go) · [临时 Core](../../internal/core/ephemeral.go)

## 写入、恢复与检查

**模型与连接。** [连接设置](configuration.md#桌面设置)随活动配置文件保存。显示名称不替代实例 ID，停用不删除原绑定、历史、凭据和登录目录。用量授权只记录开关。[账户查询](../../internal/core/inspection_account.go)的脱敏结果只用于当前连接，不写任务树、模型目录、诊断日志或可重取的回执。通用 ACP 检查结果不自动写入配置。桌面按连接、项目、实例和配置修订暂存识图声明，认证失败后保留的握手信息不能证明已登录。

**[刷新偏好与查询结果](configuration.md#检查实例与发现模型)。** 桌面端在本机保存刷新间隔，并为每个获准自动获取的自定义连接单独保存授权标记。连接标识是实例、协议、地址、请求选项和凭据引用等信息的 SHA-256 摘要。每次开启时生成新的随机标记，偏好中不写入凭据值或地址原文。查询结果保留在当前连接的窗口内存中，关闭设置或切换页面不会清除。断连、停用、撤权或发现程序、账号变化时，相关结果失效。

[官方 CLI 更新预览](../../internal/core/inspection_cli_update.go)只在本代 Core 内存中保留最近的计划，五分钟后过期。确认时按计划号和配置修订核验，在执行前消费计划。重启、超时或新预览可使旧计划失效。更新操作会改动实际安装，不提供可重放的写回执。断连时先检查本机版本，不能从本地历史推断安装是否成功。

[桌面应用内更新](installation.md#桌面应用内更新)由桌面原生进程单独管理。更新方式、上次检查时间和安装包缓存不写入 `core.db`。遇到问题请查[更新状态与恢复步骤](faq.md#桌面更新暂停或失败)，不能只凭 Core 日志判断安装结果。

**以下文件写入与恢复规则仅适用于 Native 私有 Store。** 文件存储和内存存储在写入前校验文本的 UTF-8 以及回放数据的 JSON，文件存储还会校验编码后的事件行。新会话先在临时目录写入并同步日志和锁文件。Linux 和 macOS 准备会话根目录时从内到外同步新建目录和最近已存在的祖先目录，根目录已存在时同步自身和父目录。重命名发布前同步临时会话目录，发布后再次同步会话根目录。Windows 使用带 `MOVEFILE_WRITE_THROUGH` 的 `MoveFileEx` 在会话根目录内重命名发布目录。

上述断电耐久性要求单机本地文件系统正常执行同步，且配置根目录及其祖先目录已经稳定落盘。首次新建多级配置目录（如嵌套 `STARSCODE_HOME`）后随即发生整机掉电时，首个会话目录项可能丢失。

写入先追加并同步日志。上下文仍有效时，再通过同目录临时文件原子发布缓存。缓存缺失或失配时从日志重建内存视图。缓存落后且边界有效时只重放后续记录。缓存发布失败或跳过时，已同步的记录可继续读取。完整摘要和回放保存在日志中，按缓存偏移读取。

写者持有 `io.lock` 排他锁，直到追加并同步成功，或完成失败后的截断和同步。修复无换行的尾部片段也在此锁下进行。读者持共享锁测量到最后一个完整换行，随后释放锁并读取该范围。缺少 `io.lock` 的 Native 会话仍可按 ID 读取，首次追加或截断时创建锁文件。

读取遇到完整坏行、CRC32C 失配或越序消息时返回会话和字节偏移。

Native 主循环按消息 ID 读取摘要锚点后的历史。TUI 通过 `root_view` 取得根轮状态和有界回复节选，再从 `head_seq` 订阅提交后的事件。[首屏回放与确认](#首屏回放与确认)

## 会话锁与工具结果恢复

Linux 和 macOS 使用 `flock`，Windows 使用 `LockFileEx`。同一会话的运行和模式或模型更新互斥。运行中的追加和摘要写入须携带当前锁持有人的 token。关闭 Store 会中断正在等待 `io.lock` 修复尾行的取锁操作，释放 `turn.lock` 后才返回。正常结束时释放锁，进程崩溃时由内核回收。

主循环取得锁后，从摘要锚点之后倒查尾部工具批次，按原调用顺序为缺失 ID 补写 `outcome_unknown`。恢复中断后再次运行时继续补写剩余 ID。`outcome_unknown` 表示外部副作用未知。因前序保存失败而跳过的调用记录为 `not_executed`。日志保留实际追加顺序。常规模型请求和 Responses 原生压缩在请求视图中按原调用顺序配对工具结果。[请求视图](../../internal/contextpack/repair.go)

## Core 诊断日志

同一操作系统用户和规范化配置目录下的持久 Core 共用一份诊断历史，覆盖各工作区。诊断只记录[操作结果](architecture.md#core-诊断采集)。轮转和恢复不改写平台数据库或 Native 会话文件。

- **持久模式**下，Core 取得端点所有权后，在 `<config>/platform/v2/logs/` 下持有独立的 `writer.lock`，按段写入 `diag-<首序号>.jsonl`。每段最多 4 MiB，含活动段最多 4 段。下一整行放不下时换段，达到段数上限时只删除最旧的自有封闭段。限额固定，无配置项。[文件与锁](../../internal/diagnostics/files.go) · [轮转](../../internal/diagnostics/store.go)
- **访问权限**限当前用户。Linux 和 macOS 的日志目录为 `0700`，锁和日志文件为 `0600`。Windows 使用当前 SID 的私有 DACL。拒绝重定向路径、非普通文件和多重硬链接。[Unix 权限](../../internal/diagnostics/files_unix.go) · [Windows 权限](../../internal/diagnostics/files_windows.go)
- **重启恢复**按序核验保留段，从最后一条完整合法记录续号。只截去活动段末尾未写完的一行。完整坏行、断号、权限或锁错误、读写及轮转失败会使本代诊断返回 `diagnostics_unavailable`，业务回执、树提交和 Core 关停结果不受影响。[Core 生命周期](../../internal/core/core.go)
- **临时模式**只在当前实例的内存环形缓冲区中保留最近 1024 条记录，写满后覆盖最旧条目。`--ephemeral` 不探测持久日志目录，不创建日志文件或锁。持久模式也用相同容量的缓冲区推送本代新条目，历史查询从磁盘读取。[历史读取](../../internal/diagnostics/history.go)

Core 用一个后台写入协程处理容量为 256 的队列。业务不等待日志写入、分页或推送。队列已满时丢弃新记录，仅增加本代累计计数 `ingress_dropped`，不占序号。整行写入成功或写入内存环后才发布序号。关停时只在 Core 共用的截止时间内等待排空。日志查询、推送和写入故障本身不再产生日志。[队列与发布](../../internal/diagnostics/log.go) · [诊断日志查询与订阅](architecture.md#诊断日志查询与订阅)

每行是含 LF 最多 4 KiB 的 UTF-8 JSON。必有 `seq`、`at`、`level`、`component`、`operation` 和 `result`。`at` 使用 UTC RFC3339Nano，排序按从 1 递增的 `seq`。文件和 IPC 中的序号均为非负 `int64` 范围的十进制字符串，不带正负号或多余前导零。级别限 `debug`、`info`、`warn`、`error`。[记录格式](../../internal/diagnostics/entry.go) · [编解码](../../internal/diagnostics/codec.go)

可选字段包括非负 `duration_ms`、宿主确认的 `instance_id`、`tree_id`、`run_id`、`task_id` 及脱敏的 `provider_id`。Core 用每代随机密钥对已解析的 Provider 标识计算 HMAC-SHA256，取前 16 字节转成 32 位小写十六进制，只能在同代关联。未知实例省略该字段。`attrs` 只允许非负 `count`、`http_status`（100–599）、`driver`（`native`、`codex`、`claude`、`acp`、`antigravity`）及 `reclaim_scope`。

**定位配额请求。** 每次进入 Core 的[官方配额读取](../../internal/core/inspection_quota.go)结束时尝试记录一条 `inspection/official_quota_read`，含本代 Core 实例、耗时和结果。即使未取得执行槽，也能看到 `inspection_busy`。超时和取消分别记为 `deadline_exceeded` 和 `cancelled`。日志不含账号、配额窗口、读数或原始请求号。

**诊断关联号。** 通过 IPC 发起且已有日志的只读检查可带 `correlation_id`。在报错详情和[诊断日志](installation.md#查看诊断日志)展开项或复制的回执中比对这个 32 位小写十六进制值。[Core](../../internal/localipc/inspection.go) 和[桌面桥](../../desktop/src-tauri/src/wire/types/inspection.rs) 分别将 `starscode/diagnostics/inspection/v1`、Core 实例 ID、方法名和请求号按 UTF-8 编码，相邻字段以单个零字节分隔，取 SHA-256 的前 16 字节。账户查询、写操作不生成关联号。历史记录可不含该字段，新旧记录能在同一段中续写。降级后旧版可能无法读取含新字段或新操作的日志段，诊断不可用时其他业务仍可继续。

失败记录可带 [`failure`](../../pkg/providerapi/failure.go) 对象。类别、错误码、来源、阶段与可重试提示须匹配规定组合，附加信息限允许的配置文件标识、偏移、HTTP 状态、RPC 码、退出码、重试等待秒数、模型查询检查项或运行失败原因。成功或已取消的诊断记录不携带该对象。[校验与记录](../../internal/diagnostics/entry.go)

只有 `inspection/official_models_discover` 的 Codex 协议失败可带 [`failure.check`](configuration.md#codex-模型查询失败)。每次最多记录一个固定标识。省略检查项、带 `initialize` 或带细分握手检查项的记录可以在同一日志段中恢复和续写。磁盘读回、历史查询和实时推送均拒绝空值、未知值及与操作或失败类型不符的检查项。记录不含原始 `userAgent`、账号目录、握手报文、Hooks 配置、信任哈希原值、模型列表或登录信息。旧版恢复含未知检查项的日志段时可能暂停诊断，请按[升级与回退说明](installation.md#升级前核对)保留原目录。

`core/turn_finish` 的失败记录可带 `failure.runtime_reason`。工具接口、调用归属、权限、参数、完成回显、审批、重复请求、撤回、签收和工作流调度各有固定标识。它必须与失败细码和来源匹配，与模型查询的 `check` 互斥。没有可靠依据时省略。该字段不记录报文、参数值、回包正文或异常原文。

记录入队和磁盘读回都按白名单校验。诊断中不含凭据、认证头、URL、路径、提示词、规则正文、审批与问答内容、工具参数和输出、媒体、原始标准流或底层错误文本。IPC 只发送重新编码的记录。

## v2 树事件日志

`session.OpenSQLite` 是唯一的平台存储入口。持久模式打开 `<config>/platform/v2/core.db`，以 WAL 提交。每条物理连接都校验数据库设置。`--ephemeral` 使用同一套表和事务，连接独占 `:memory:`，不创建数据库、WAL 或运行文件。[打开与校验](../../internal/session/sqlite.go) · [六张 STRICT 表](../../internal/session/schema.sql)

持久模式下，若缺少 `core.db`，Core 会在创建数据库前检查 `platform/v2/` 下的旧平台存储标记。发现以下任一情况时，Core 会拒绝启动并保留原物，错误详情先说明原因与处理方法，再列出命中的路径。

- `Legacy platform JSONL is unsupported` 表示 `trees/<id>/` 或 `routing/<id>/` 下存在 `events.jsonl` 或 `commit.json`。
- `Incomplete legacy platform deletion detected` 表示 `trees/` 下存在未完成删除留下的 `.delete-*.json` 清单或 `.delete-*` 暂存目录。

`native-sessions/` 私有日志、`logs/` 诊断日志和 `trees/<id>/inputs/` 输入档案均不属于旧平台存储标记。新版不读取、迁移或双写旧平台日志。遇到上述报错，请[备份完整配置目录](#备份)，保留全部原件，并用独立的 `STARSCODE_HOME` [初始化新环境](installation.md#升级前核对)。

| 表 | 保存内容 |
| --- | --- |
| `trees` | 工作区、树头、标题、活动时间、置顶与归档、删除时间和待清理对象 |
| `events` | 每棵树连续编号的事件及按调用 ID 记录的独立选模用量 |
| `runs` | 根轮次的起止序号、实例、状态、摘要及 `checkpoint_meta` |
| `turn_items` | 正文与执行过程的分段位置、序号范围和字节数 |
| `backend_bindings` | 后端引用、首次登记和生效序号、进度证据及 Native 独占归属 |
| `command_receipts` | 与树生命周期分离的写请求签名、授权、状态和脱敏结果 |

Core 持树锁核对权限、租约和预期树头。私有输入、媒体、工作流产物和冻结模板先发布为独立的不可变对象。随后 `Append` 在短事务中比较并更新树头，插入事件，同时更新相关索引并结算可原子提交的写回执。树头比较失败会回滚整个事务。只有 `COMMIT` 成功或已只读核实原提交后才推进内存投影、通知订阅方和启动执行。事务内不等待 Driver、网络或 WebView。每条事件的 JSON 载荷最多 256 KiB，数据库排序时间统一使用 UTC 和九位小数秒。[事务](../../internal/session/sqlite_tree.go) · [增量投影](../../internal/core/sqlite_projection.go)

提交因取消或超时返回错误时，存储层会限时核对同一棵树的树头和最后事件序号。只有两者都停在追加前的位置（新树则均不存在），才按未提交处理。核对失败、记录不符或提交结果仍不明时，Core 按原树 ID 和候选序号回读，逐项核对时间、类型和原始载荷。不能确认时冻结该树，保留可能已被引用的私有对象，不再次追加。Core 空闲和优雅关闭时尝试 `wal_checkpoint(TRUNCATE)` 并检查忙状态。关闭前先等待在途写入。[提交与恢复](../../internal/core/tree.go) · [生命周期](../../internal/core/core.go)

### 跨重启写回执

受保护写请求在派发前登记 `pending`，以原实例 ID 和请求 ID 为键。另存方法、类型化参数的 32 字节 SHA-256 和授权位，不存原始请求、凭据或详细诊断。已结算的 `done` 保存至多 1 KiB 的基础回执。进程、认证或外部文件操作若在结算前中断，下一实例将遗留的 `pending` 标为 `unknown`，不自动重发。只退休其他实例已完成满 14 天的回执。未决和未知回执保留，删树也不级联删除回执。[回执存储](../../internal/session/sqlite_receipts.go) · [只读核实](architecture.md#跨重启核实写回执)

交接版本沿用原回执的授权位。协商后的续轮和交接在原授权之外还记录版本 1 的授权，重连查回执须重新协商。通用 ACP 初始化明确不支持恢复时，原续轮回执为仅含请求 ID 和 `resume_unavailable` 的错误帧。回执可以核实未发送，但不能在重启后恢复同目标替换授权。[回执校验](../../internal/localipc/command_receipt.go)

Core 在提交前和冷重放时使用同一套固定的 v2 记录规则，核验父边和权限、绑定引用、交接确认和收据顺序，以及已发布的 ACP profile 名称和版本。回放只使用已提交记录和这些规则。即使某个 Driver 已从运行时注册表移除，仍可通过 `status`、`get_turn_handoff`、`root_view` 和 `root_history` 查看已提交的树。记录违反 v2 规则时返回 `storage_error`，向已移除的绑定发起续轮时返回 `unknown_driver`。[v2 记录规则](../../internal/core/tree_driver_rules.go) · [树投影](../../internal/core/tree.go)

### 输入归档与隐私

**未发送的正文。** 持久 TUI 可在 [`F1` 开启明文草稿](usage.md#命令搜索与终端偏好)，默认关闭。草稿按工作区和普通会话区分，随终端偏好保存在 `<config>/tui-preferences.json`，不进入 Core 的输入归档。备份配置目录时也会复制这些明文。保存或清除失败时磁盘可能仍有旧稿。临时 TUI 不读写此文件。

新轮的 `run.started` 带 `input_version=1`。普通任务树的根 `input` 取原始 `start_turn.input`（`kind=user`），子任务的 `task.admitted.input` 取宿主分派的 `TaskWork.Prompt`（`kind=delegation`）。规则、交接摘要、审批决定、问答、原始工具参数和 Provider 请求均不作为输入来源。准入前取消不会产生可读输入。[根轮](../../internal/core/turn.go) · [子任务](../../internal/core/tree_tasks.go)

[运行中引导](architecture.md#运行中引导)随 `steer.queued` 记录输入状态，`steer.state` 记录后续投递、撤回或暂停。普通订阅中的这两类通知只带轮次和引导 ID。获授权的根历史和主任务历史以 `steer.applied` 标出本轮送达的内容。排队合并的新轮私下记录 `steered_from`，公开只标明 `steered`。撤回不会删除已经提交的历史。

被识别为敏感的引导原文不写入树输入、不随引导事件公开，也不进入交接节选。合并续轮包含一条受限引导时，整段输入都标为受限。实际投递仍使用原文，模型或程序可按原有策略保留上下文。[订阅过滤](../../internal/core/tree_input.go) · [输入合并](../../internal/core/steering.go) · [交接过滤](../../internal/core/shared_context.go)

| `input.state` | 可恢复的内容 |
| --- | --- |
| `recorded` | 完整原文。单份归档最多 1 MiB，合法的根输入不截断。 |
| `truncated` | 超长委派只归档不超过 1 MiB 的完整 UTF-8 前缀，执行仍使用原指令。 |
| `withheld` | 全文命中 Core 已知凭据、可识别的认证头、私钥或媒体 data URL，整段不归档。 |
| `unrecorded` | 旧 v2 准入缺少输入记录，仅带附件且没有文字的根输入，或子节点没有委派指令。[工作流](#工作流实例与产物)的后续监督轮和行星调用也使用此状态。 |

Core 在截断前检查全文。过滤仅覆盖已知凭据和可识别格式，后端仍按各自规则处理执行上下文。诊断日志不接收正文或标题。[输入准入](../../internal/core/input_admission.go) · [敏感内容识别](../../internal/core/input_privacy.go)

历史中的工具展示字段与输入分开，`ask_user` 不显示问答正文，`task_notebook` 不显示参数或结果正文。Core 在 Native 工具审批前检查 `tool_start` 的参数原文和 JSON 解码后的内容，包括嵌套字段和重复键。命中上述规则时，任务树事件、订阅和历史只保留工具名和调用编号等信息，整段参数留空。这项检查不改变执行参数，也不改写已有记录。`task` 还会隐藏无法解析或含受限指令的参数，增强历史对旧记录也做这项检查。[工具事件](../../internal/core/scheduler_turn.go)

持久 Core 将正文放在`<config>/platform/v2/trees/<tree_id>/inputs/`，Unix 目录和文件权限为 `0700` 和 `0600`，Windows 使用当前用户 SID 的私有 DACL。所有正文都先安全发布，再提交对应数据库事件。事件引用绑定树、轮次、节点、所属事件序号、字节数和 SHA-256。提交结果不明时只确认原候选事件。临时 Core 的正文与树都只保存在本实例内存中。[私有文件](../../internal/session/tree_input.go) · [正文与提交](../../internal/session/tree_input_commit.go)

普通历史只允许通过已提交且归属匹配的输入记录[读取正文](architecture.md#任务历史与取消)。重放检查输入描述，长文本的历史页只给出来源、状态和长度。实际读取时核验完整正文，缺件、长度或摘要失配均返回 `storage_error`。私有文件引用和摘要不随输入返回。[读取与分片](../../internal/core/history_input.go)

### 共享资料与查回记录

同一工作区中，带输入版本、无冻结模板的普通根按已提交树头重建共享资料。现有输入、已送达的引导与可见回复复用原记录。未签收的交接尝试不贡献新问题。合并引导只作为新一轮的输入。历史发言经用户确认后才成为决定。[来源与版本](../../internal/core/tree_shared.go) · [读取与权限](../../internal/core/shared_context.go)

Codex 的普通根回复只累加 `delta`。明确标记为 `commentary` 的进度存入 `thinking`，可在执行过程中查看。标为 `final_answer` 的回答可流式输出。消息完成时仍缺少阶段标记或标记为 `null`，且没有声明过进度或问题的，按普通回答保留。[消息归类](../../internal/driver/codex/events.go)

待确认的 `message_preview` 片段和清除信号随 `driver.event` 写入事件日志，可在订阅和事件补读中看到。预览不进入回复节选、分页对话、摘要或共享资料，重开会话时不会从历史恢复预览。预览和进度都不能代替交接签收 `handoff.applied` 或查回签收 `context.received`。已提交的旧回复保持原样。[历史投影](../../internal/core/root_history.go) · [交接签收](../../internal/driver/codex/turn.go)

- 根工具在 `tool_end` 按实际调用取证，普通直属子任务在 `task_end` 核实父边和本次准入。`task` 不另计一份工具证据。子任务只有在本次执行已启动、成功且未取消时才能附带可信终答摘录，最多 4 KiB。无可靠结论时只保留状态，独立工作树另标来源。`driver.event` 的私有字段可引用筛选过的工具详情或终答。不直接采集工具的原始命令、文件正文、补丁、MCP 回包、思考、审批问答或媒体。用户提供的文字和可见回复可以包含代码块、命令或 diff，仍会检查敏感信息。[证据筛选](../../internal/core/shared_evidence.go) · [结算](../../internal/core/scheduler_turn.go)
- 共享来源记录轮次、任务、准入和源事件。引用 `ref` 为“来源序号:版本序号:片号”，初始版本取来源序号，片号从 1 开始，每片最多 4 KiB，按完整 UTF-8 字符分割。读取、筛选和发送前检查权限、全文及关联输入。隐去或受限的输入、引导和委派会限制关联回复和衍生证据。
- 空闲时，`context.changed` 记录用户对整个来源的操作。确认或更正产生新版本，更正文另存树内私有输入。固定只影响优先级。整条对话排除可恢复，撤回不可逆。旧树头、游标和预览须重取。普通历史读口不能用这些引用读取私有正文。按树删除会一并清理本地资料，撤回不抹去原始对话和外部副本。[资料操作](installation.md#管理共享资料) · [输入发布](../../internal/session/tree_input_commit.go)
- [主 Agent 查回](tools.md#查回共享资料)的非空页在交给驱动前提交 `context.recall`，只记本轮根调用、绑定与该页片段引用。按来源记为**可能已暴露**，用于撤回隔离。`context.received` 通过 `recall_seq` 唯一指向该页，按原绑定、版本和片号记为**已知**，供下次补差扣除。它不解除排除。轮末释放待确认记录，后续失败不撤销已确认的事实。[查询回调](../../internal/core/recall.go) · [回执与重放](../../internal/core/tree_recall.go)

Native 须按同一调用 ID 完整配对并成功保存工具结果。Codex 须收到对应 `dynamicToolCall` 成功完成项，Claude 须收到对应 `tool_result` 明确成功。两者都须写回成功且回显的结果全文一致。只写入管道、只有工具结束事件、缺回显、超时或迟到均不足以记为已知。[Native 配对](../../internal/agent/execution.go) · [Codex 回显](../../internal/driver/codex/events.go) · [Claude 回显](../../internal/driver/claude/projection.go)

### 任务记录与可见范围

[任务记录](installation.md#查看任务记录)按会话树隔离。用户要求来自本树已提交的输入、已生效的引导和星链补充。进度按已提交的回执、确认、有效节点和结果重建。模型只维护自己的计划、笔记和重要数据，不能改写用户要求或证明操作成功。模型提供的简报也标为模型内容。[记录来源](../../internal/core/notebook_read.go)

- 接收范围按实际后端线程、实例、完整模型和连接身份核对。普通对话只恢复接收方已知且仍获准的片段。仅可能接触过原文或只收到压缩摘要时，不能据此恢复原片。隐藏、撤回、排除、版本、权限或敏感内容检查也会影响关联笔记。没有共享能力的角色根只使用本绑定可见的记录。行星不继承恒星笔记。
- 星链首轮在推进节点或收到有效回复后被取消或中断，只要接收者和权限仍符合启动时的限制，继续运行时还能恢复初始目标。仅有请求发出记录不能证明送达。[初始产物发布前失败](architecture.md#挂起决策与失租裁决)后，用户主动继续时，Core 优先沿用任务记录中的首轮目标。若尚无送达证据，须重新核对原接收方、权限及归档正文，才可在新监督轮的输入中提供原目标。实际响应或有效工具事件才会补足送达证据。原要求序号仍为 1，不重复归档。
- 同一 Native 后端线程换模型后，旧来源的限制仍适用于据此写成的笔记。确认或更正历史来源后，相关旧笔记正文不再显示。当前接收方完整收到相应的新修订且仍满足权限要求时，分区读取会返回可用于重建的版本号。模型须按该版本重新写入，不能覆盖并发更新。
- 开启简报共享后，恒星写入各分区时，Core 记录当时可供该恒星查阅的行星结果版本。返工使其中某个版本失效时，对应分区保留版本号，隐藏旧正文。即使重做后产物内容完全相同，也须按新结果重建分区。返工前未关联这些版本的记录不受影响。
- 模型每次写入以 `notebook.updated` 记录分区和新版本。星链用 `workflow.supplemented` 追加要求，`workflow.requirements_read` 和 `workflow.requirements_ack` 分别记录完整读取和处理确认。成功行星的简报、可读文本端口和模型返工意见按需随同一次 `task_end` 以私有 `workflow_result` 关联。新注册的恒星或已记录本次启动权限的实例遇到机器退回时，写入与重放都要求有对应的结算记录。
- 行星的交付结论、检查说明和缺口属于模型自述。Core 以本树已提交的 `task_end` 序号作为 `result_seq`，关联生产节点、尝试、审阅决定、端口和摘要。没有出向返工边时，独立审查明确返回的 `changes_requested` 以私有 `finding_failed` 保留，不阻止报告交付。任务记录按当前有效版本和接收者权限恢复这些事实、可读范围及下一步。[交付读取](../../internal/core/workflow_result.go) · [任务记录投影](../../internal/core/notebook_workflow.go)
- 私有事件 `workflow.artifact_read` 只记录恒星绑定、本次调用、产物版本和连续收到的字节区间。Native 须在携带完整工具回包的请求中收到有效流事件，Codex 和 Claude Code 须确认写入并原样成功回显。自动交付和逐页查阅使用同一判据。普通订阅只见空的 `context.changed`。事件不改变图的 `state_seq`。重放核对版本、权限和连续前缀，跳页不补签。撤回、权限收窄或返工使相应依据失效，即使重新交付的摘要相同也不能沿用。签收仅证实送达。[签收与重放](../../internal/core/workflow_artifact_receipt.go) · [事件过滤](../../internal/core/tree_input.go)
- 只读补查的 `model.called` 绑定恒星本次调用、行星实际交付的模型、结果序号、尝试、端口以及正文和问题各自的摘要。需要审批时另绑定一次性批准记录。发送前扣一次星链总额度并推进 `state_seq`，不增加节点尝试次数。按 `model.measured` 归并真实用量，在恒星名下单列 `workflow` 辅助调用。已预扣的请求即使未取得答复，恢复时也不会重发。[预扣与重放](../../internal/core/tree_workflow_ask.go) · [用量分组](../../internal/core/turn_usage.go)
- 有效答复通过私有事件 `workflow.followup` 指回该次计量。问题和答复共同封装为最多 8 KiB 的 `followup` 私有输入。普通订阅只见空的 `context.changed`。任务记录按当前权限和同一交付版本恢复模型自述，不能据此补签、覆盖交付或更改审阅结论。[私有读取](../../internal/core/notebook_followup.go)
- 私有正文复用本树的 `inputs/`，事件只保存引用和必要的核验信息。提交时校验事件种类、树、轮、节点与实际写入序号。普通订阅保留序号，不携带这些正文。查看任务记录使用[独立查询](architecture.md#读取任务记录)，不把整本笔记加入聊天历史、交接候选或桌面偏好。删除会话时随树清理。临时 Core 只在内存中保存。[输入归属](../../internal/session/tree_input_commit.go) · [按版本写入](../../internal/core/tree_notebook.go) · [事件过滤](../../internal/core/tree_input.go)

**星链验收记录。** 新星链在首个 `run.started` 固定 `strict_acceptance`。只有确认提交的 `workflow.complete_requested` 才带本次图版本和逐项验收快照。首轮目标及所有补充按原始序号排列，包含已签收的要求。证据引用由 Core 从当次交付解析，绑定节点、生产尝试、端口、`result_seq` 与 SHA-256。恒星的具体依据作为 `acceptance` 私有输入随同一行提交。普通订阅不含验收细节。[提交与校验](../../internal/core/tree_workflow_acceptance.go)

严格验收涉及缺口时，`interaction.requested` 私下绑定本轮、图版本、逐项结论、证据及依据摘要。必须有对应的明确允许回执，恢复执行后只对本次完成申请有效。旧版批准、普通工具批准和人工门回执都不能代替。取消或异常结束后，再次申请完成须重新验收。[审批与提交](../../internal/core/workflow_acceptance.go)

任务记录的 `progress` 和 `overview` 以 `kind=acceptance`、`author=core` 返回逐项结果。`seq` 对应要求，`version` 对应完成申请。记录标明恒星判断、节点失败、产物来源和用户接受的缺口。读取和压缩恢复都按当前接收方、权限、可见版本及敏感内容重新过滤。摘要不能产生签收或审批。[读取与恢复](../../internal/core/notebook_acceptance.go)

**人工决定与写入核对。** 恒星用 `workflow.decision_requested` 暂停推进。问题、依据和拟改范围保存在本树的私有输入 `decision_request`，任务记录按当前权限读取。继续运行仍受原图和原授权约束。[决定请求](../../internal/core/workflow_decision.go)

新星链的 Native 行星在一次尝试中首次准备实际写入文件、启动命令或调用 MCP 工具时记录 `workflow.effect_started`，只关联本次尝试和工具开始序号。它表示可能产生影响，不能证明写入成功。若执行失败或中断，Core 保留原尝试并要求[人工核对](architecture.md#挂起决策与失租裁决)。仅读取文件、列出 MCP 工具或拒绝审批都不会产生该记录。[写入判断](../../internal/core/workflow_effect.go)

### 工作流实例与产物

持久 Core 在首条 `run.started` 前，将规范化工作流和全部引用的角色模板去重后一起发布到私有 `<config>/platform/v2/workflow-snapshots/<sha256>.json`。副本含提示词和模板已声明的[预设来源](configuration.md#从群星预设新建)，覆盖尚未执行的节点。编辑、归档或删除原模板不改变该实例。执行时所需的副本缺失或摘要不符会报 `storage_error`。临时 Core 的副本、树事件和产物仅驻内存。[整图冻结](../../internal/workflow/frozen.go) · [私有存储](../../internal/session/workflow_snapshots.go)

首条 `run.started` 同时提交 `workflow_version=1`、模板引用、快照摘要、可重放的执行图和恒星首次尝试。每个执行节点的 `attempt_no` 从 1 跨轮递增。准入行将 `(workflow_node_id, attempt_no)` 与 `(tree_id, run_id, task_id, admission_seq)` 一一绑定，固定输入版本，确认后才调度。根的 `task_id` 等于 `tree_id`。热提交和冷重放共用同一套图校验，查询已确认历史无需读取模板、副本、产物正文或启动后端。[准入与投影](../../internal/core/tree_workflow.go)

**本次权限。** 如指定启动权限或允许简报共享，首条 `run.started` 另存私有 `workflow_permissions`，按节点绑定意图、实际选择、新增权限、共享选择及接收方。冻结的原图和角色仍保留原声明。执行时按节点和模型推导本次权限，复用同一角色的节点可有不同选择。重放、续轮、重试和人工改参均须满足原方案和当前限制。[校验与重放](../../internal/core/tree_workflow_permissions.go)

**模型冻结。** 节点的 `model` 随模板修订、私有副本和执行图保存。启动时的 `main_model` 只影响本次恒星，实际选择写入首次根绑定。首条 `run.started` 的私有 `workflow_models` 为每颗行星分别记录节点 ID、完整模型引用、Driver、连接依据和选定的强度。同一角色可供多个节点复用。对自动分配且未指定模型的行星，这只是预选，指定模型仍限于本次权限方案。恒星在首次 `step` 指定的模型随 `task.admitted.workflow_model` 私下提交，省略则核验预选项。实际绑定从这次准入起固定，冷重放按同一记录恢复。权限或连接不再满足条件时拒绝分派，返工和恢复不会重新挑选备用项。[启动核验](../../internal/core/workflow_start.go) · [行星绑定](../../internal/core/workflow_planet.go)

挂起时，只有使用自动分配且图中未指定模型的节点可以申请换模。Native 恒星仅本轮生效，下一轮恢复首次根绑定。行星只可在首次任务绑定前换模，后续重试和返工沿用已绑定的任务模型。普通树订阅不携带 `workflow_models` 和 `workflow_model`。[改参限制](../../internal/core/tree_workflow_control.go) · [订阅过滤](../../internal/core/tree_input.go)

| 跨轮计数 | 增加一次的时机 |
| --- | --- |
| 总尝试 `max_total_attempts` | 每次恒星 `run.started` 或行星 `task.admitted`，含首次、失败重试和返工重跑 |
| 行星重试 `max_retries` | 行星确认失败后再次准入。未指定上限时用 `default_node_retries` |
| 回边返工 `max_reworks` | 选定回边并提交 `workflow.reworked`，消耗一次有效退回 |

等待、重新获槽、准入被拒或重取回执都不扣额。最后一次已准入的调用仍可结算、过门并完成。例如总额为 2 时，恒星启动和行星首次失败已用完总额。若行星还有一次重试机会，人工把总额提高到 4 后，新恒星轮和行星重试各用一次，总尝试为 4、重试为 1、返工为 0。[计数规则](../../internal/workflow/runtime.go)

恒星初始产物随 `workflow.seeded` 发布一次。`output_attempt_no` 记录实际发布它的恒星尝试号，后续轮次和下游输入沿用这个版本。已登记任务记录工具且启动时记录了 `strict_acceptance`（含 `false`）的实例发布[任务摘要](tools.md#工作流监督)时，私有事件用 `task_summary_source` 区分 `text` 和 `path`。普通订阅只见 `{}`。该字段不含正文或文件名。来源缺失时不根据摘要值推断，也不补记。

仅 `text` 来源可供原恒星自读。Core 按提交序号、实际发布轮和原接收者核对绑定、权限及输入，再检查同一不可变副本的全文。自读不写入 `workflow.artifact_read`，不能充当行星证据。[来源与发布](../../internal/core/workflow_artifacts.go) · [事件校验](../../internal/core/tree_workflow.go) · [自读范围](../../internal/core/workflow_task_summary.go)

行星产物和审阅随成功的 `task_end` 一起发布。人工门随 `interaction.requested` 绑定输入版本和交互 ID，`interaction.answered` 确认放行或退回。待处理补充要求须先清零。`workflow.complete_requested` 封住后续分派和补充，恒星成功的 `run.finished` 才确认实例完成。熔断时 `run.finished` 同行记录 `needs_decision`，随后释放租约和执行槽。恢复时在新 `run.started` 同行消费待项，直接终止则提交 `workflow.terminated`。失租裁决随旧轮 `run.finished` 确认。[挂起决策与失租裁决](architecture.md#挂起决策与失租裁决)

若自动续轮在投递前被配置、凭据、运行目录或权限检查明确拒绝，`workflow.resume_rejected` 单独记录原 Core 实例 ID、最后已结算的轮次 ID 和安全原因码。该行的序号成为图版本并确定 `needs_decision` 的待项 ID。重放保留原轮结果、尝试次数、产物版本和剩余额度，不创建新轮，也不读取当前配置。[拒绝记录与重放](../../internal/core/tree_workflow.go)

**调用与失败依据。** Native 星链常规调用的 `model.called` 可按当次快照记录 `budget`。旧事件缺少预算时保持未知，不按当前配置补算。窗口和输出上限只描述请求预算，实际消耗以[调用回执](#模型调用与独立选模)为准。[调用记录](../../internal/core/tree_model.go)

行星已经启动且最终失败时，Core 可在同一条 `driver.event` 的 `task_end` 旁保存 `planet_failure`（`version: 1`）。原有 `failure` 保留。仅在确认提交后，恒星和状态页才能读取本次失败依据。取消、超时、回收异常和更具体的供方错误沿用原有处理。

| `reason` | 记录依据 |
| --- | --- |
| `output_truncated` | Native 明确报告截断。`call_seq` 指向本次准入最后一条常规调用，排除压缩调用。按实际证据保留请求上限 `max_output_tokens`、上报输出 `output_tokens` 和推理 `reasoning_tokens`。推理与输出不相加。 |
| `workflow_output_invalid` | 交付格式、端口或产物校验失败。能定位常规调用时携带 `call_seq`。 |
| `task_budget_exceeded` | 任务执行预算明确耗尽。图的尝试和返工额度另按图状态处理。 |

详情中的序号和 token 数用十进制字符串，明确的 `"0"` 与未上报分开。`check_tool_effects` 提醒核对本次工具操作，不能凭工具结束断定写入成功。详情不含参数、路径、私有错误、推理正文或残缺输出。公开订阅不携带这个字段。`task_history` 仅在同时协商 `core`、`workflows` 且指定 `include_planet_failure: true` 时返回原准入的详情，缺字段的旧记录保留通用原因。[历史投影](../../internal/core/task_history.go)

同一任务再次准入后，当前状态不再沿用上次详情。重放按树、轮次、任务、准入和结束序号核对记录。截断提示只适用于同轮同节点、输入版本未变且仍有效的相邻重试，不增加重试权限。[失败依据](../../internal/core/planet_failure.go) · [行星准入](../../internal/core/workflow_planet.go)

**正文与可见范围。** 首轮 `workflow_start.input` 按用户输入规则归档。后续恒星轮和行星调用的历史输入为 `unrecorded`。文本产物和改参输入由 Core 单独保存到树内 `inputs/`，按树、生产节点、尝试号、端口和 SHA-256 取回并校验字节数。图片和视频使用[媒体副本](#媒体副本)。下游只收到准入时固定的版本。改参输入带宿主私有标记。即使用户也将端口命名为 `control.input`，两者仍独立寻址。节点和端口 ID 分段编码，名称中的斜线不会改变归属。改参输入不能当作产物或普通历史输入读取。[不可变副本](../../internal/session/tree_artifact.go) · [产物交付](tools.md#工作流监督)

图查询和增量只传执行元数据，含是否可补充、待处理数和最近补充序号。普通树订阅保留连续序号，去掉图、尝试、产物及控制字段，补充和确认等事件只发空内容。工具回显、图流和诊断不附带补充要求、简报、产物正文、返工意见、改参输入或审批详情。恒星公开答复仍可见，实际执行的后端会收到本次所需正文。[事件过滤](../../internal/core/tree_input.go) · [输出处理](../../internal/core/tree_workflow.go)

**返工版本。** 有出向返工边时，模型的 `review_feedback` 关联来源节点、尝试和 `review_seq`。获准返工时先固定意见，再让旧结果及关联后继失效，只有选定目标下一次获准的尝试会收到这份意见。人工门的 `rework_feedback` 另行传递。恒星查阅文本产物时，每一页都要匹配当前有效的生产尝试、端口和 SHA-256。相同摘要不能让已失效的旧尝试重新可读。[意见传递](../../internal/core/workflow_planet.go) · [产物读取](../../internal/core/workflow_result.go)

### 最近树查询

Core 只将首条事件为 `run.started` 且末条已提交事件不是 `root.archived` 的 v2 树纳入最近根查询。它按续接使用的实际目录身份匹配工作区，符号链接和目录别名可指向同一工作区。原址重建和搬迁后另一路径均与原记录失配。最新根按末条已提交事件的 UTC 时间选出，同一瞬间取字典序较小的树 ID。子任务、交接、置顶、取消置顶和恢复都会推进活动时间。`latest_root` 与 `list_roots` 均跳过已归档树，不按置顶优先排序。[工作区匹配](../../internal/core/latest_root.go) · [IPC 查询](architecture.md#最近根查询)

`latest_root` 与 `list_roots` 使用 `trees` 的工作区和时间索引，按九位小数秒的 `updated_at` 降序、树 ID 升序查找。查询只检查工作区身份与已提交的索引摘要，不打开运行后端。`list_roots` 最多返回 50 棵树，另取一条判断 `truncated`。无法核实候选时标记 `partial`，只有坏候选时返回 `storage_error`。[查询实现](../../internal/core/latest_root.go) · [列表协议](architecture.md#工作区根列表查询)

### 工作区与会话标题

工作区列表从 `trees` 分页读取可见树，按已核实的目录身份归并别名，排除搬迁和原址重建导致身份不符的记录。`workspace_key` 是目录身份的 SHA-256。统计包含已归档树，以各组最新的提交时间作为 `updated_at`。查询不打开 Engine 或建立订阅。[索引查询](../../internal/core/session_index.go) · [列表协议](architecture.md#工作区与会话管理)

`list_sessions` 默认只列未归档树，传 `archived=true` 只列已归档树。先筛选再按树 ID 分页。只为当前页取标题，协商 `core` 组即可看到标题。默认将首轮可展示输入中的连续空白和控制符折叠为空格，取前 64 个 Unicode 码点。最后一次已确认的 `root.renamed` 覆盖默认标题。首轮无可展示文本且未改名，或标题命中敏感内容时，显示 `会话 <树 ID 前 8 位>`。只取标题时，所需的归档正文缺失或损坏会返回 `storage_error`。[标题生成](../../internal/core/workspace_index.go) · [改名记录](../../internal/core/tree_rename.go)

会话列表从已提交的索引读取标题来源、生效 Agent 和最近轮次状态。列表和根视图可用 `tree_kind` 区分普通对话（`agent`）与工作流（`workflow`）。根候选按已提交的切换更新，交接只在 `handoff.applied` 后变更生效身份。活动轮还要核对本代租约和待交互项。旧实例未结束的轮次保持失租待裁决，不会自动重新执行。无法核实的候选只影响相应查询范围，已知有问题的树不会发布未经确认的标题。[列表投影](../../internal/core/workspace_index.go)

### 轮次检查点与对话回退

[根轮检查点](../../internal/session/checkpoint.go)的权威元数据保存在 `runs.checkpoint_meta`。准入时与新轮一并提交，后续通过 `SetRunCheckpoint` 更新，核对工作区、树、轮次和起始序号。非 Git 写前快照和行星尝试的独立槽保留在 `platform/v2/checkpoints/<tree_id>/`。按起始序号保留最近 100 轮，行星尝试归入所属轮次。Git 工作树用 `refs/starscode/checkpoints/<tree_id>/<start_seq>` 保存前后像，行星另用 `nodes/<节点摘要>/<尝试号>`。这些本机引用可能含未提交文件，分享仓库或镜像前请核对范围。非 Git 目录只记录 Native Write/Edit 发布的文件映像。临时 Core 不保留磁盘检查点。

[回滚](architecture.md#轮次检查点与回滚)向树事件追加 `context.changed`，私有操作为 `turn.rewound`，记录起始轮和范围。原始行与输入档案保留。`conversation` 和 `both` 使被回退轮次从该事件起退出有效历史，之前的固定树头仍能复现旧视图。共享来源同步撤回，曾接收内容的后端失去续接资格。重启按相同事件重建。`code` 保留对话。

人工门的返工意见用树 ID 和裁决序号绑定，正文与普通审批分开保存，随树清理。手动永久删除和中断续清共用 `trees.cleanup`，清除隐藏引用和快照后再删除树记录。

独立工作树的目录和登记由 Core 管理。安全清理保留分支和历史。权限选择记录包含档位和规则摘要。服务配置和过滤规则保存在 [MCP 配置](configuration.md#mcp)中，探测不生成对话轮次。

### 会话归档与置顶

空闲根的状态保存在 v2 树事件日志中。以下事件的载荷均为 `{}`，以事件时间为准，无需单独的归档目录或置顶清单。[事件回放](../../internal/core/tree.go) · [状态变更](../../internal/core/session_manage.go)

| 事件 | 对会话的影响 |
| --- | --- |
| `root.pinned` / `root.unpinned` | 设置或清除 `pinned_at`。桌面侧栏和 TUI 会话目录在当前项目已加载的会话中优先显示置顶项。 |
| `root.archived` | 记录 `archived_at`，同时清除置顶。工作流须已完成或终止，且无待决策项。 |
| `root.unarchived` | 清除归档时间，恢复可写，不恢复置顶。再次归档从新事件重新计时。 |

归档不设有效期，保留整棵树和历史。按树 ID 仍可读取，恢复前只允许追加 `root.unarchived`，续轮、交接、改名、置顶和修改共享资料均受限。归档会话与[归档输入](#输入归档与隐私)用途不同，保存输入不会触发会话清理。

**普通会话失租**时，旧 Core 已提交的活动轮没有终态。人工核实后，[`resolve_root_run`](architecture.md#工作区与会话管理) 以 `run.finished` 写入原轮 ID、`failed` 或 `cancelled` 和私有标记 `run_resolution="manual_lost_run"`。回放收束在途任务并清空待项，不补写后端结果或用量。该标记不随普通订阅公开。工作流另走[工作流失租裁决](architecture.md#挂起决策与失租裁决)。

### 会话删除

**永久删除前必须先归档。** `delete_root` 在树锁内复核工作区、树头、归档、租约和执行状态。Core 只读取目标树，按每个 Native 引用查询 `backend_bindings` 的 `native_owner` 唯一索引，包括尚未签收的交接。无需回放其他树。共享、归属不明、目录不符或不安全链接都会阻止删除。[归属核验](../../internal/core/delete_ownership.go) · [Native 校验](../../internal/session/native_delete.go)

1. 核对私有文件和归属，`MarkTreeDeleting` 在同一行提交 `deleting_at` 和 `cleanup`，隐藏树并使原订阅失效。
2. `CheckpointFull` 对删除标记执行 FULL 检查点。失败或忙时保留待清理记录，外部文件原样保留。
3. 核实并移除目标树的 Native 私有会话、输入、任务记录、媒体、工作流产物和反馈，以及检查点隐藏引用和非 Git 快照。保留项目文件、独立工作树、外部后端历史和共享冻结模板。
4. `PurgeTree` 级联删除树的事件、轮次、分段和绑定。回执与独立路由用量不受影响。中断时树保持隐藏，后续按原身份和树头续清，重复执行 FULL 检查点。[删除入口](../../internal/core/session_delete.go) · [私有副本清理](../../internal/session/sqlite_cleanup.go)

持久 Core 在启动时及每 6 小时按[回执保留规则](#跨重启写回执)清理旧回执，每次最多续清 16 棵已确认永久删除且写入标记的树。归档时间不会触发删除。临时 Core 不运行定期清理。

### 首屏回放与确认

Core 从 `trees.head_seq` 取得已提交边界，按 `events(tree_id, seq)` 连续读取。首条记录核对工作区，后续记录按提交时的同一组规则重建运行状态、角色、绑定、工作流与对话。只在整段校验通过后发布首屏或增量。旧实例的活动轮不能自动获得租约。冷查询无需打开 Native Engine 或后端会话。[读取](../../internal/session/sqlite_events.go) · [投影](../../internal/core/conversation_projection.go)

### 根历史寻址

IPC 2.0 `core` 组的 `root_history` 从已提交的 v2 树事件投影根历史。Core 先用首条 `run.started` 核对工作区身份。冷树使用首屏的回放、确认和订阅发布路径。确认后的固定树头可连续翻页，查询期间提交的新轮留给更新的树头。[历史协议](architecture.md#根线程历史查询) · [Core 历史查询](../../internal/core/root_history.go)

每页在已授权的固定树头 `H` 内按树 ID 和序号范围查询 `events`，连续读取最多 64 条。缺行或载荷非法会返回存储错误。后续追加只能通过新的树头读取。[范围查询](../../internal/session/sqlite_tree.go)

### 轮次索引

`root_turns` 使用 `runs` 按起始序号向前分页。`root_turn_items` 按轮次、区域和条目序号读取 `turn_items`。流式正文和思考块更新原条目的末序号和字节数，正文仍来自已提交事件。固定树头 `H` 穿过合并片段或终态时，只保留截至 `H` 的片段、字节数和过程计数，不能看到以后的正文、失败详情、媒体或终态。回退的可见性也按该树头计算。[轮次查询](../../internal/core/root_turns.go) · [分段读取](../../internal/core/root_turn_items.go) · [索引写入](../../internal/session/sqlite_turns.go)

工具调用在 `driver.event` 中可带 `tool_call_seq`。Core 用首次提交的 `tool_start` 事件序号为调用编号，根任务的 `turn_items.meta` 同步保存该编号。重放时进度与结束事件须匹配同轮、同任务、同次准入与尝试中仍未结束的调用。缺少结束事件时保持未完状态，旧记录不补造编号。驱动的临时标记不落盘，关联字段不保存厂商调用 ID、参数或结果正文。[调用校验](../../internal/core/tool_call.go) · [客户端协商](architecture.md#工具调用关联)

### 轮次绑定与规则记录

根轮私有 `run.started` 可记录 `prompt_language`，公开事件移除此字段。重放按原轮语言核验根、子任务和候选切换的规则前言与摘要。省略时用英文，不根据当前窗口重算历史。语言不参与模型选择身份、权限或模板版本。普通 Codex 根线程首次登记工具时固定注册语言和工具摘要，续接及切回原线程时仍按首次注册的有序定义核验。[起始记录](../../internal/core/tree.go) · [事件过滤](../../internal/core/tree_input.go) · [注册与恢复](../../internal/core/tree_handoff.go) · [工具摘要](../../internal/driver/codex/resume.go)

使用[角色模板](configuration.md#角色模板)时，根在首次 `run.started`、子节点在首次 `task.admitted` 固定 `profile` 并记录初选模型。`profile` 只含 `ref`、`kind`、`role`、`mode`、`permission_ceiling` 和 `worktree`。树事件、订阅与诊断不附带模板正文。普通续接沿用冻结版本，即使模板已修改、归档或删除。普通根轮可以指定本轮职责、提示词及新子任务的默认模型，不改写模板、权限上限或已绑定的子任务。显式交接只在 `handoff.applied` 后改变生效后端。[冻结字段](../../internal/core/tree_profile.go) · [子节点记录](../../internal/core/tree_tasks.go)

角色的私有 `session_binding.candidate` 记录来源和已处理的候选项。每项含完整模型引用、后端、生效强度和选择或跳过的原因。强度为空时，续接也不传显式值。普通角色明确指定多个候选时，新节点首次准入另记 `candidate_count`。群星在启动时预选行星模型，首次分派时[确定实际绑定](#工作流实例与产物)。普通续接和群星返工都不会重新从首选开始。[候选记录](../../internal/core/tree_candidates.go)

**普通调用的强度**。没有模板的根轮按本次准入记录 `turn_effort` 和是否主动选档，普通下一轮不重复上次的手动选择。没有模板的新子任务在 `task.admitted.session_binding.effort` 固定实际强度，包括空字符串所表示的“不传强度”。原父节点续接时沿用该值。角色仍取 `candidate` 的选择记录。强度和模型由 Core 按准入结果生成回执。[绑定记录](../../internal/core/session_binding.go) · [子任务选择](../../internal/core/profile_child.go)

**绘图接收方**。`session_binding.drawing` 区分首轮授权上限、专用目标或会话自绘、本次是否允许调用。专用目标记录原模型引用、目录键与连接身份依据，实际调用绘图工具前重验。专用目标失效不会阻止纯文字续聊。未设置专用目标的 Native 段显式换模时重新核对自绘能力。普通树订阅不包含该私有绑定。[绘图绑定](../../internal/core/drawing_binding.go)

首次调用内的 `candidate.switched` 沿用原 `run_id`、`task_id` 和 `admission_seq`，记录新绑定和规则摘要。每次切换都会关闭当前规则起点，用切换行的序号核对新回执。输入和 `task_start` 仍只记录一次。若已准入的调用耗尽候选，根在失败的 `run.finished`、子任务在失败的 `task_end` 外层保留 `candidate_exhausted`，最后生效的绑定不变。重放按已提交的顺序核对拒绝和后续选择，不访问服务商。[切换校验](../../internal/core/tree_candidate_switch.go) · [历史展示字段](../../internal/core/candidate_projection.go)

普通任务树中，持久 Core 提交首次引用前将规范化模板存到私有 `<config>/platform/v2/profile-snapshots/<revision>.json`，临时 Core 只存内存。副本含提示词，续接时缺失或哈希不符返回 `storage_error`。冷历史查询只按已提交记录校验引用、权限、规则来源、覆盖链和回执，无需重读模板、冻结副本或打开后端。[副本校验](../../internal/agentprofile/frozen.go) · [私有存储](../../internal/session/profile_snapshots.go) · [重放校验](../../internal/core/tree_rules.go)

Core 在根节点的 `run.started` 和子任务的 `driver.event`（`event.type` 为 `task_start`）载荷中写入非敏感 `selection`。它记录 `driver`、`provider`、`model`（完整引用）、`role`、`requested_mode`、`effective_mode`、`effective_permission`（数值掩码）和 `backend_ref`（续接标识）。[选择记录](../../internal/driver/selection.go)

Codex 与 Claude 的宿主 `tree_id` 和子节点 `task_id` 由 Core 分配，`backend_ref` 分别保存独立的官方线程或会话 UUID。新建官方子节点的 `task.admitted` 中 `backend_ref` 为空字符串，随后用 `task_start` 确认实际 UUID 并将子任务的本次执行投影为 `running`。续接沿用已提交的实例、模型、UUID 和工具权限，官方实例保存模型上下文。冷重放从树事件恢复绑定、用量、规则状态和终态，官方后端身份按 `(driver, provider, backend_ref)` 确定。[官方绑定](../../internal/core/tree_handoff.go) · [子节点起始校验](../../internal/core/tree_scheduler.go) · [冷重放](../../internal/core/tree.go)

官方子节点的首次 `task_start` 才能证明建立了可续接的会话。首次启动失败且没有绑定时，按该 ID 续接返回 `task_not_resumable`。后续恢复失败不会清除先前的绑定，不能只根据最近一次失败判断节点是否可续接。[续接选择](../../internal/core/tree_tasks.go)

`session_binding.host_tools` 记录官方会话实际登记的 `task`、`list_models`、`task_batch`、`generate_image`、`recall_context` 和 `task_notebook`。通用 ACP 仅使用任务与目录注册，Kimi Code 不登记宿主任务。Native 在该集合中记录查回和任务记录授权。旧记录缺少该集合时，已提交的官方 `Task` 权限最多能证明原来的 `task`，不能推断注册过目录、批量分派、绘图、查回或任务记录工具。续接不补注册。若当前连接无法满足原注册工具的授权，Core 拒绝续接，例如已注册绘图工具的官方 UUID 无法在未协商 `media` 组的连接上继续发轮。历史查看和订阅不新增执行权限。[注册记录](../../internal/driver/host_tools.go) · [原绑定恢复](../../internal/core/session_binding.go)

`task_batch` 是可省略的布尔位，缺失表示没有注册。新会话中它只与普通 `task` 和 `list_models` 一同登记。角色候选新建后端时按实际获准能力登记，续接或跨模型切回时核对原绑定。Codex 普通根、角色根和星链恒星沿用各自首次登记的语言和有序工具摘要，交接确认包含新注册位。每个获准的子任务仍独立记录准入、执行和结果，审批账本不保存批量参数或正文。[注册摘要校验](../../internal/core/tree_driver_rules.go) · [交接确认](../../internal/core/handoff.go)

Claude 官方回退通过已有 `driver.event` 保存。`event.type` 为 `model_fallback`，`event.text` 只保存 `session` 或 `local`。这条提示不保存官方说明、分类、请求标识或原始模型名，不改变会话绑定。实时订阅沿用驱动事件。根会话和任务历史通过 `core` 组向客户端提供该提示。

使用本机官方登录时，根轮 `run.started` 和子任务 `task.admitted` 另存私有 `official_scope`，以 64 位小写十六进制 SHA-256 摘要绑定产品、版本、认证模式和规范化作用域。本机 Codex 的摘要还包含凭据存储方式、服务商标识和配置端点。Kimi Code 的本机摘要还包含已核验的服务区域，缺少区域的旧本机摘要仅供读取历史。变更后应新建会话。隔离实例省略该字段。摘要不证明登录者身份。续接须匹配原范围，交接确认散列也绑定目标范围。同一棵树内，共用同一官方范围的实例别名不得让不同节点或交接目标占用相同的后端引用。[作用域计算](../../internal/platform/agentenv/local.go) · [根轮校验](../../internal/core/tree_driver_rules.go) · [子任务校验](../../internal/core/tree_tasks.go) · [引用检查](../../internal/core/tree_handoff.go)

Antigravity 只接受持久 Core 的普通文本 agent 根轮，需要完整的 FileWrite、Shell、MCP 权限。非空规则随输入传递。宿主先分配 32 位小写十六进制 `backend_ref`，取得调度槽并提交 `running` 后才发送一次用户输入。普通轮次可显示流式正文和工具进度。成功的 `run.finished` 保存私有 `agy_conversation_id`（官方 UUID）。交接时先将 UUID 与 `handoff.applied` 一起提交，再显示正文并记录用量。新开和替代新开不得占用同一认证范围内已有的 UUID。普通续聊和已核实的切回必须沿用原映射。首次未成功提交映射时不能续接，后续轮失败不覆盖原映射。冷重放只核验记录，不启动程序或重发输入。普通树订阅移除 `official_scope` 和 `agy_conversation_id`。[驱动](../../internal/driver/antigravity/driver.go) · [终态校验](../../internal/core/tree_driver_rules.go) · [订阅投影](../../internal/core/tree_input.go)

ACP 同样使用宿主分配的 `tree_id`。`selection.backend_ref` 原样保存后端会话 ID，须含 1–4096 字节、有效 UTF-8 且无控制字符。具名 ACP 的 `run.started` 另有 `acp_profile` 对象，存放 `name` 和 `version`，分别为 `{"name":"kimi-code","version":"2.9.1"}` 或 `{"name":"local-command","version":"1"}`。后者是接入格式版本，程序实际版本由用户核实。冷重放核验 profile、版本和同一绑定的记录一致性。续接时 Core 核对当前 profile 与已绑定的记录。通用程序的私有作用域摘要覆盖解析后的程序路径、有序参数、用户主目录和适用的系统 AppData。路径或参数改变后不能沿用原绑定。程序模式另存 `acp_mode_sha256`，变更时旧交接确认失效，排队引导不能按新模式自动续发。正常手动续轮会重新核对程序选项。[作用域](../../internal/platform/agentenv/acp.go) · [引导核验](../../internal/core/tree_steering.go) · [会话标识与 ACP profile 冷重放校验](../../internal/core/tree_driver_rules.go) · [普通续轮](../../internal/core/turn.go)

冷重放按已提交的起始事件、候选切换与交接回执恢复根节点的生效绑定，按子节点的记录恢复初始权限上限，并校验节点绑定、角色、模式及父子权限。部分字段缺失、已记录的选择在后续起始事件中消失，或绑定与权限违反约束时，Core 返回 `storage_error`。[树记录校验](../../internal/core/tree_selection.go)

根轮 `run.started` 和子任务 `task.admitted` 另存私有 `session_binding`。连接身份摘要覆盖后端、实例、协议、实际服务地址、模型 ID 和可核实的官方认证范围。凭据字段摘要只记录哪些位置有值，密钥及其哈希均不作为账号标识。官方调用的 `session_binding.permission_mode` 记录本次权限模式，不参与连接身份比较。目标权限模式参与交接确认散列。普通订阅不包含这份私有绑定。[身份核验](../../internal/core/session_binding.go) · [公开投影](../../internal/core/tree_input.go)

普通根绑定另存首轮配置允许的工具范围。手动续聊和交接可以从 Plan 或 Work 回到 Full，仍受该范围、冻结角色和当前策略限制。工作流继续沿用首轮上限。Native 根与子任务各自记录[文本摘要目标](../../internal/core/compact_binding.go)的模型引用、目录键和连接身份摘要。调用摘要模型前核验原目标。变更压缩槽不会把已保存的历史转交另一连接，也不会单独拦截普通文字续聊。

StarsCode 管理会话树、输入归档、任务记录和权限。API 直连的对话上下文由 Native 引擎保存。使用官方程序时，Core 还要用原后端引用[请求恢复上下文](../../internal/core/turn.go)。本机登录的[认证范围](../../internal/platform/agentenv/local.go)包括产品、版本和登录目录，还会按产品核对服务商、地址或区域。在同一范围内换号时仍可尝试续聊，无需稳定账号 ID。官方程序若拒绝恢复，已提交的 StarsCode 历史仍然可读，Core 不会另建会话重发。

没有连接身份摘要的旧 v2 历史只读（`session_binding_missing`）。可恢复已提交的记录，不能续聊、交接或推进工作流。需要继续时请新建会话，Core 不会推断或回填旧身份。已有摘要时，重启后仍按相同规则检查。若原连接已删除，或地址、实际模型、认证范围已变化，Core 会在向后端传递历史前暂停（`session_connection_changed`）。普通会话有原绑定依据时，可另选可用模型，预览并确认文字交接。交接投递未确认时仍须先核实原回执。仅轮换密钥时下轮使用新值，非空进程环境值优先。[根轮](../../internal/core/turn.go) · [交接](../../internal/core/handoff.go) · [工作流决策](../../internal/core/workflow_control.go)

当前 `run.started` 和子任务的 `driver.event`（`task_start`）在 `selection` 旁保存 `rules` 摘要，上限 64 KiB。`sources` 按层级记录 `level`、作用域内相对路径 `file`、合并后码点数 `merged_runes` 和保留码点数 `kept_runes`。`profile` 来源另带保留原始 ID 的 `profile_ref`，文件名使用[模板文件名映射](configuration.md#模板作用域与版本)，即使正文全被覆盖或截断也保留来源。临时 `system_prompt` 在摘要中以 `level=turn`、`file=system_prompt` 标识，替代本轮初始提示词，不在摘要中记录正文。`overrides` 按覆盖顺序记录 `name`、`from`、`to`、`cleared`。`truncated` 标记是否截断，`bytes` 和 `sha256` 取自最终规则文本，`delivery` 记录 `method` 与 `state`。[摘要结构](../../internal/driver/rules.go)

Native 的 `delivery.method` 为 `native_system_prompt`，Codex、Claude、ACP 和 Antigravity CLI 为 `driver_input`。非空规则包的初始状态为 `prepared`，空包为 `empty`。非空包的 `rules.applied` 回执记录 `run_id`、`task_id`、`start_seq` 和 `sha256`。提交后，`turn_rules` 将该次起始记录的顶层 `state` 投影为 `applied`，摘要仍反映起始时的 `delivery`。官方轮次的普通输出与宿主任务准入要求规则就绪，Claude 的审批与提问及 ACP 审批与表单也受此约束。[查询与回执校验](../../internal/core/tree_rules.go) · [输出校验](../../internal/core/tree.go) · [交互归属](../../internal/core/tree_interaction.go)

Kimi Code、通用 ACP 和 Antigravity CLI 支持随输入传递非空规则包。回执对应当次规则摘要，不能用其他轮次的回执代替。[ACP 传递与确认](../../internal/driver/acp/turn.go) · [Antigravity CLI 传递与确认](../../internal/driver/antigravity/driver.go) · [规则就绪校验](../../internal/core/tree_rules.go)

早期的历史起始记录可同时缺少 `selection` 和 `rules`，部分记录带 `selection` 但没有 `rules`。两类记录均可冷重放，`turn_rules` 返回 `unrecorded` 状态。从首个带规则摘要的根轮起，根及其子任务的每条起始记录都须带完整摘要。桌面端可在[轮次详情](installation.md#核对本轮模型与规则)区分未记录、空规则、已准备和已应用。应用记录用于核对当次交付，不能证明模型遵从了规则。

冷重放只读取 SQLite 已提交事件。Core 在提交和重放时共用校验，检查摘要字段、层级与覆盖链、码点预算、截断标记、字节数和哈希格式，并将回执与当次起始事件的运行、节点、序号和哈希核对。摘要残缺、格式回退及错绑或重复回执均返回 `storage_error`。历史校验只使用当时已提交的记录。[树记录重放](../../internal/core/tree.go)

### 轮次交接记录

同一棵树保留[可见历史](installation.md#阅读根输出与历史)，各后端独立保存模型上下文。Core 按后端、实例、完整模型查找最近生效的普通根绑定。不同官方会话分别保存权限、注册集与累计用量。Native 内部换模可保留同一私有引用，原模型不再单列为可切回的独立线程。历史子节点按自己的绑定和父边续接。[根绑定](../../internal/core/tree_handoff.go) · [目标索引](../../internal/core/tree_shared.go)

| 树事件 | 提交内容与生效条件 |
| --- | --- |
| `run.started` | 仅登记交接尝试。`selection` 为目标，`handoff.source` 保存源选择和生效序号，`base_seq` 为准备时树头。`bytes`、`sha256` 对应确认材料，`confirmation_sha256` 绑定本次选择和新轮提示词语言。共享交接另有私有动作、旧目标证据、规则和问题校验值、选排清单及可选的压缩计划。 |
| `handoff.compacted` | 仅用于压缩新开。获槽后至投递前只提交一次，记录根轮、节点、起始序号、目标引用、确认摘要、实际方式、是否尝试模型、可选原因、成品长度与 SHA-256。该记录只表示压缩完成。重放按计划检查组合，不重新生成摘要。 |
| `handoff.applied` | 每次交接只允许一条有效回执。核对当前根轮、节点、起始序号、目标引用和规则就绪。压缩新开比对成品哈希，其他交接比对正文哈希。Antigravity 还须核对官方会话 UUID，只有已核实的切回可沿用原绑定的 UUID。提交时一起切换绑定和交付范围，回执序号成为新的生效序号。 |
| `backend.progress` | Native 保存私有消息末号和含摘要状态的校验值，Codex 保存末轮 ID 和首次工具注册摘要，Antigravity 保存递增的回复步骤号 `agy_step` 和问答摘要 `agy_sha256`。交接须已签收，且同一次生效轮的 `run.finished` 为 `completed` 后进度才可用于切回。缺证据不能借用更早的进度。 |

Antigravity 的摘要绑定官方会话、回复步骤号、实际发送的完整文字（含规则和交接历史）及已完成的回复。按角色和 UTF-8 字节长度区分边界，只去掉 Headless 回复末尾附加的一个换行符。进度记录不另存问答正文。多段独立回答、工具混入或证据不完整的轮次不签发证明。旧记录的 `resume_unsupported` 仍可重放，缺少证明时新预览提示 `resume_point_missing`。实际切回前[只读回放](configuration.md#antigravity-cli-实例)失败时记录 `handoff_resume_unverified`，原绑定保持不变，须重新确认新开线程。[步骤投影](../../internal/driver/antigravity/projection.go) · [回放核验](../../internal/driver/antigravity/replay.go)

首次和替代新开都检查全树引用冲突。仅核实原线程的 `resume` 交接可复用匹配的旧根引用。按[各驱动的签收规则](architecture.md#根轮交接与后端切换)提交“交接已生效”后，即使后来取消或失败也保留接手方的绑定。取消先行则拒绝迟到回执。“等待交接回执”和“交接投递未确认”时保留原绑定。投递未确认时冻结相关尝试和可疑引用，须查原回执，不能自动重投或改投。提交结果不明时只确认原候选行，仍不明则停止对该树的写入。[启动](../../internal/core/turn.go) · [进度校验](../../internal/core/tree_progress.go) · [重放与提交](../../internal/core/tree.go)

替代新开沿用 `run.started` 中的 `handoff.reason`、旧目标、确认摘要、导入记录和签收。`resume_unsupported` 表示可以普通续聊但不能核实切回，`resume_unavailable` 表示无普通恢复能力。后一种情况允许为同一目标替换。通用 ACP 初始化时得到的拒绝证据只在当前实例和树头短期有效。提交和冷重放按固定的 v2 驱动及 ACP profile 规则检查替代原因、原绑定、同目标资格、权限和新引用，沿用原表与已有记录，不回填历史或查询当前驱动。[交接记录校验](../../internal/core/tree_handoff.go) · [末轮证据](../../internal/core/tree_progress.go)

[交接结算](../../internal/core/tree_handoff.go)按同一份记录处理当前会话与重启后的重放。实时失败和失租裁决按[目标实际投递边界](architecture.md#根轮交接与后端切换)判断是否可能已发，重放时保留已提交的未确认结论。普通交接失败时，Core 在结算该轮时判断是否有确切的未发送证据，供回执返回 `handoff_not_sent`。失租裁决不会撤销已有签收。未签收且可能已经投递时，继续保留原尝试和目标限制。Codex 已签收、收尾历史核验失败时保留 `handoff.applied`，记录 `handoff_history_unverified` 并停用原线程。此后只有用户[核对并确认新开线程](installation.md#预览与确认交接)才可继续交给该目标。

已知状态按线程、来源版本和片段记录。原线程已收的输入、引导和自身回复只在原版本算已知。工具和子任务已结算不代表线程已读。交接时签收完整编号块才把相应原片记为目标已知。压缩导入的范围只记为可能已暴露，原片仍可按权限手选或查回。手改文字无法逐片归属时，撤回检查按可能接触过历史来源处理。目标排除按后端、实例、模型和来源片段持续到显式选回并签收，换新引用也会继承。已接触撤回来源的绑定不能普通续聊、自动接收引导或恢复交接。[交付清单](../../internal/core/shared_draft.go) · [成品校验](../../internal/core/tree_import.go)

历史正文和导入成品各限 5 MiB，不写入树事件或快照。根输入仅归档本轮新问题，独立限 1 MiB，沿用隐去规则。后端可能保存合成消息。选入原片或压缩范围与排除项合计最多 2048 片，引用互斥且不重复，最终树行含封装、CRC 和 LF 仍限 256 KiB。树事件序号为 JSON 整数。普通订阅只为 `context.changed`、`context.recall`、`context.received`、`backend.progress`、`backend.baseline`、`handoff.compacted`、`model.called` 和 `model.measured` 发布 `{}` 占序，起始与工具事件剥离相关私有字段。[订阅投影](../../internal/core/tree_input.go) · [交接结果查询](architecture.md#压缩结果与签收)

### 任务树准入与重放

`run.started` 保存 `scheduler_version=1`、冻结的 `tree_limits`（`max_depth`、`max_tree_nodes`）和本轮根 `budget`。根节点初始投影为 `queued`，轮级状态在 `run.finished` 前投影为 `running`。预算记录用 `duration_ns` 保存整数纳秒，省略 `steps` 时步数不限，可选 `deadline` 使用以 `Z` 结尾的 UTC RFC3339Nano。Claude 和 ACP 根轮始终要求 `interaction_version=1`，`max_iterations` 只约束 Native，官方根轮和官方子任务不套用这一上限。冷重放拒绝 Kimi Code、Antigravity 子节点。ACP 子节点须是无模板的普通 `local-command` 绑定，核对本机作用域、绑定身份、树上限以及 `Task` 权限与工具注册的一致性。作为交接目标时须满足各自的普通根轮约束，ACP 还须匹配已验证的 ACP profile。[根轮记录](../../internal/core/tree.go) · [预算格式](../../internal/core/tree_budget.go) · [子节点校验](../../internal/core/tree_tasks.go) · [交接校验](../../internal/core/tree_handoff.go)

`(tree_id, task_id)` 确定任务。每次子任务准入提交一条 `task.admitted` 并投影为 `admitted`。该事件的序号是执行号（`admission_seq`），用 `(tree_id, run_id, task_id, admission_seq)` 定位本次执行。`run_id`、`task_id`、`parent_task_id`、`parent_seq` 和 `depth` 记录运行、节点和父边。`op` 为 `create` 或 `resume`，当前 `source` 为 `host`，旧 Native 同步叶子记录为 `native_sync`。`selection` 保存本次选择和有效权限。`sampled_at`、`remaining`、`budget` 分别保存 UTC 采样时间、采样余量和有效预算。节点首次获准显式绝对截止时另记 `first_deadline`。[准入记录](../../internal/core/tree_tasks.go)

`task.state` 用 `admission_seq` 标识本次执行，主任务使用 `run.started` 的轮次起始序号。`task.state(waiting)` 用 `children` 列出当批获准子任务的准入序号，同一条事件将父节点转为 `waiting`、子节点转为 `queued`。Codex 和 Claude 的每个等待批次只含一个子任务。根首次获槽及父节点重新获槽时写 `task.state(running)`。Native、Codex 和 Claude 子任务首次 `running` 由实际启动的 `driver.event`（`task_start`）投影。[调度状态投影](../../internal/core/tree_scheduler.go)

已启动的子任务以带 `event.state` 的 `task_end` 收口，值为 `completed`、`failed` 或 `cancelled`。启动前结束的子任务使用 `task.state(failed)` 或 `task.state(cancelled)`。最后一个子项结算时，在同一投影中将仍有效的等待父节点转为 `queued`。`task.cancel_requested` 记录首次取消的目标执行及原因，在同一投影中关闭本次执行及后代的待处理项。`run.finished` 最后确定根节点和轮次终态。[调度记录](../../internal/core/tree_scheduler.go) · [子任务结算](../../internal/core/scheduler_turn.go)

启动前失败的子任务可在 `task.state` 附带受限的 `reason`，订阅、[任务历史](architecture.md#任务历史与取消)和父模型回包使用同一组固定原因码。无法分类时用 `task_start_failed`，不转交底层错误、路径或进程输出。取消和已启动后的失败不使用此字段。旧记录缺少原因码时不推断具体原因。[原因码与模型回包](../../internal/driver/task.go)

普通根轮可能在投递后才收到权限拒绝，也可能在尝试从 Native 切换到官方备用模型时遇到权限拒绝。后一种情况保留已生效的 Native 绑定。两种情况下，失败的 `run.finished.error` 记录 `official_permission_unavailable`。[根历史](../../internal/core/root_history.go)仅将该固定值投影为 `reason`，不展示原始错误。不会自动重投。

官方根节点的 `run.finished` 与已启动子节点的 `driver.event`（`task_end`）均记录 `reclaim_scope`，按实测结果取 `tree`、`root_only` 或 `unconfirmed`。ACP 调用在 Driver `Close` 返回后读取 `ReclaimScope` 并写入终态。`root_only` 和 `unconfirmed` 必须记录 `reclaim_error`，存在回收错误的调用不能记为 `completed`。调用错误分别写入 `error` 或 `event.text`，各错误字段限 1024 UTF-8 字节。[轮次收尾](../../internal/core/scheduler_turn.go) · [终态校验](../../internal/core/tree.go) · [回收范围](architecture.md#受管子进程启动与回收)

官方后端主动中断记为 `cancelled` 并带 `backend_interrupted=true`。本次执行须已启动且规则就绪，交接轮须有投递回执。取消标记的 `reason` 为 `backend_interrupted`。仍在 `running` 且没有活动子节点和待处理项的主任务可直接提交终态。已启动子节点的终态标记须与当次取消原因一致。[取消标记与终态](../../internal/core/tree_scheduler.go) · [根轮取消记录](../../internal/core/scheduler.go)

Claude 每次调用至多提交一条用量增量。普通结果的用量写在 `driver.event`（`usage`）。官方中断携带的用量随根轮的 `run.finished.usage` 或子节点的 `task_end`（`event.usage`）一起提交。冷重放拒绝增量重复、中断前已提交普通用量、非中断终态附带用量、负数、累计溢出及非美元费用。总 token 数须等于输入、输出、缓存读和缓存写之和。推理 token 不另加一次。已知费用按美元的百万分之一记录，累计快照不可直接重复计入。[Claude 用量投影](../../internal/driver/claude/usage.go) · [用量与终态校验](../../internal/core/tree.go)

Antigravity 仅汇总本轮已完成的 `agent_response` 步骤，每个步骤号只计一次。收到成功结果、流结束和正常退出后，每次主调用至多提交一条 `driver.event`（`usage`），交接还须先签收。官方 `result` 是整段会话累计值，不能作本轮增量。每步的 `total_tokens` 应等于未缓存输入 `input_tokens` 加输出 `output_tokens`，StarsCode 再加上 `cache_read_tokens`。这四项不全、重复、为负、矛盾或溢出时不计该轮用量。推理量 `thinking_tokens` 已含在输出中，未报则保持未知。明确上报的零值保留，缺少缓存写入数据时不推算缓存命中率。中断不补记，也不重发请求。[逐步计量](../../internal/driver/antigravity/turn_usage.go) · [回执校验](../../internal/core/tree_driver_rules.go)

ACP 的 `usage_update` 是上下文窗口快照，通用程序还可能报告会话累计费用。Core 不写入该 Driver 的逐轮计费 `usage` 事件或终态用量，重放也拒绝这些记录。[ACP 用量处理](../../internal/driver/acp/projection.go) · [用量与终态校验](../../internal/core/tree.go)

`context_usage`、`plan`、`commands` 和 `notification` 通过 `driver.event` 保存。上下文只属于有效根调用，记录轮次、绑定序号与事件时间，窗口读数独立于账单。每条只能含与类型对应的快照，不与正文、工具或用量混用。Core 在提交和冷重放时核对能力、字段、列表和文本上限。实时任务树按任务与类型更新，历史对话不把它们当作回答。[事件约束](../../internal/driver/snapshots.go) · [事件校验](../../internal/core/tree.go)

新格式的子任务 `driver.event` 以 `admission_seq` 绑定本次 `task.admitted`，同一节点续接后使用新的序号。`task_start` 保存实际启动时的 `selection` 和 `rules`，`rules.applied.start_seq` 指向该条 `task_start`。`TreeView.TreeState` 投影本轮节点，`ParentTaskID` 对应实际父节点。[树状态投影](../../internal/core/tree.go) · [规则回执校验](../../internal/core/tree_rules.go)

热提交与冷重放共用结构和状态转移校验，只发布已确认的连续日志前缀。重放逐条核验根与父链、父边绑定、深度、节点数以及权限和预算的收窄。`sampled_at` 用于核对绝对截止，有效预算须在采样余量内，采样余量须在祖先上限内。调用进入终态后，晚到的输出、回执、分派或唤醒均被拒绝。日志中出现终态回退、取消标记后向该次子树新增分派、错绑准入序号或结构字段非法时，返回 `storage_error`。[结构校验](../../internal/core/tree_tasks.go) · [调度校验](../../internal/core/tree_scheduler.go)

早期已提交的历史按原格式冷重放，包括仅有 `task.admitted` 的旧节点。可查看 `native_sync` 子任务已提交的绑定、权限和预算记录。缺少连接身份摘要的树只能读取历史，不能续接旧节点。缺少 `run.finished` 的旧轮查询返回 `run_unresolved`，冷查询直接读取日志。[历史投影](../../internal/core/tree.go) · [续接准入](../../internal/core/tree_tasks.go) · [旧树查询](../../internal/core/turn.go)

### Worktree 绑定与分配

新根轮的 `run.started` 记录 `worktree_version=1`。`task.admitted` 的 `worktree_mode` 为 `inherit` 或 `isolated`。首次独立准入的 `worktree` 对象固定目录键 `key`、目标仓顶层 `repo_root` 及其身份 `repo_id`、规范化的 `common_dir` 及其身份 `common_id` 和完整基线 `base_commit`。共享节点通过已提交的父边继承工作区，续接沿用首次绑定。[根轮记录](../../internal/core/turn.go) · [准入记录](../../internal/core/tree_tasks.go) · [Worktree 元数据](../../internal/core/tree_worktree.go)

`worktree.allocated` 用 `run_id`、`task_id` 和 `admission_seq` 指向当次准入，记录目录键 `key`、实测 `oid`、`directory_id` 和 `registration_id`。确认提交后，Core 才在内部节点状态中记为已保留（`retained`），供后续调用及重放使用。IPC 快照用 `TreeNode` 投影任务状态，分配元数据由树事件承载。[分配记录校验](../../internal/core/tree_worktree.go) · [事件投影](../../internal/core/tree.go)

热提交与冷重放共验版本、父链、键的由来、完整 OID、分配唯一性及续接绑定。字段缺失或为 `null`、嵌套或重复分配、准入序号错配及续接改绑均返回 `storage_error`，只发布合法且已确认的日志前缀。未引入独立工作树前的历史按共享工作区解释，当时的节点续接沿用原归属。历史只读查询只用已提交日志，即使工作区已删除也不会调用 Git 或重新创建目录。实际续接时才复核磁盘上的目录和 Git 登记。[提交与重放](../../internal/core/tree.go) · [续接核验](../../internal/core/worktree.go)

### 人工交互账本

新根轮的 `run.started` 记录 `interaction_version=1`。`interaction.requested` 与 `interaction.answered` 只记录归属和状态元数据，共有字段为 `run_id`、`task_id`、`kind`、`id` 和完整 `lineage`。审批请求另记 `effects`，消费时记 `decision`。问答请求另记 `option_count` 和 `multiple`，多题请求共用一个待项，组级记 `option_count=0`、`multiple=false`。应答事件只记录整组已答的事实。冷重放无法由此还原题数、原题或答案。[账本事件](../../internal/core/tree_interaction.go)

账本的审批摘要、题面、选项标签和问答正文只经本代内存与 IPC 详情或应答通道传递。Claude 的 `can_use_tool` 与 `AskUserQuestion`，以及 ACP 的 `session/request_permission` 均使用同一账本，官方请求 ID 和单次回包由 Driver 在内存中处理。Kimi Code 仅允许审批项。通用 ACP 的[简单表单](tools.md#acp-工具与审批)还允许逐项提问和提交确认，题面和答案不写入树账本。Core 为 Native `ask_user` 追加 `tool_start` 和 `tool_end` 通用事件前清空承载原始参数与结果的 `text`，包括工具校验失败的事件。Engine 按私有 Native 会话格式保存模型工具调用和结果，供模型上下文续接。[内存详情与应答](../../internal/core/interaction.go) · [Claude 回包](../../internal/driver/claude/interaction_loop.go) · [ACP 回包](../../internal/driver/acp/permission.go) · [交互重放](../../internal/core/tree_interaction.go)

从带交互版本的轮次起，冷重放对 `driver.event` 的内部事件及其用量和费用对象严格解码，拒绝未知、重复、缺失必填或为 `null` 的字段。热提交与冷重放共用投影校验，核对版本、完整父链、人工等待、单次消费和终态。请求将调用投影为 `waiting` 并加入占位，应答移除占位并将该调用投影为 `queued`。`ErrTreeCommitUnknown` 由 `ConfirmEvent` 核实，同一树只发布已确认的连续日志前缀。无效记录返回 `storage_error`。提交无法确认时，Core 封住该树并返回同一错误。[解码与确认](../../internal/core/tree.go) · [交互投影](../../internal/core/tree_interaction.go)

早期任务树按各自的历史格式重放。旧代轮次缺少 `run.finished` 时，保留日志重放得到的待处理项占位，详情查询与应答返回 `run_unresolved`。冷重放只读取已提交的日志，活动详情和消费均须匹配本代运行租约与原执行。[历史日志读取](../../internal/core/tree.go) · [待处理项归属检查](../../internal/core/interaction.go)

## 备份

先退出客户端并等待持久 Core 关闭。复制完整的配置目录，包括 `platform/v2/core.db`、仍存在的同名 WAL 与共享内存文件、`trees/` 私有对象、Native 会话、媒体、检查点、冻结模板和配置。数据库不能单独恢复这些私有副本。项目层模板和 Git 隐藏引用随项目单独备份。旧平台数据请单独保留，用原版程序查看。[升级前核对](installation.md#升级前核对)

源码入口 [会话 Store](../../internal/session/store.go)、[文件日志](../../internal/session/file.go)、[元数据缓存](../../internal/session/meta.go)、[会话锁](../../internal/agent/lease.go)。
