# 会话存储

持久 TUI 和轮次 CLI 使用 `<config>/platform/v2/trees/` 下的任务树。Core 换代时从树日志重放运行状态与生效绑定。Core 的 Native Store 位于 `<config>/platform/v2/native-sessions/<sha256_hex(session_id)>/`，按绑定的私有会话 ID 恢复模型上下文。此目录名由完整会话 ID 的小写 SHA-256 得出。[Core 生命周期](architecture.md#core-生命周期)

`starscode tui --session T` 按当前工作区打开 v2 根树视图并等待输入；`starscode run --session T "任务"` 则在该工作区的普通根树上直接发起新轮。TUI 的会话选择器显示工作区最近活跃的最多 50 棵根树。指定轮次可用 `/resume T R` 查看，或用 `starscode attach T R` 跟随。子会话由原父节点通过 `task_id` 续接。[CLI 与 TUI 使用说明](usage.md)

## Native 会话文件

| 文件 | 用途 |
| --- | --- |
| `events.jsonl` | 权威追加日志，每行是 UTF-8 JSON，包含格式版本 `v: 1`、事件和事件内容的 CRC32C。 |
| `meta.json` | 可重建的缓存。保存会话小元数据、最后消息 ID、已覆盖字节偏移和边界 CRC、最近摘要和锚点偏移。缓存自身也有 CRC32C。 |
| `turn.lock` | 会话运行和配置更新使用的互斥锁。 |
| `io.lock` | 追加、截断和测量读取边界时短暂持有的锁。 |

日志记录创建、配置、消息和摘要事件。每个会话的消息 ID 从 1 严格递增，消息保存正文、工具调用、提供方回放块与用量。Native 私有会话的空标题取首条非空用户正文的前 80 个 Unicode 码点。v2 [会话列表标题](#工作区与会话标题)由 Core 单独生成。创建、配置和消息使用 UTC RFC3339Nano。追加消息和配置变更推进会话的更新时间。通用压缩记录文字摘要和锚点，原生压缩还保存完整回放窗口。摘要更新保留更新时间和原消息。

## 媒体副本

[图片和视频上传](architecture.md#会话媒体)进入当前 Core 的内存暂存区。图片核对 PNG、JPEG 或 WebP 魔数与声明 MIME。视频只解析容器元数据，不解码画面。`video/mp4` 须以带兼容品牌的 `ftyp` 开头，含视频轨、非空 `mdat` 和可用的影片时长。`video/webm` 须有 `DocType=webm` 的 EBML 头、视频轨和对应的非空数据块。时长须大于零且不超过 60 秒，`duration_ms` 向上取整。[MP4](../../internal/session/media_video_mp4.go) · [WebM](../../internal/session/media_video_webm.go)

每代 Core 的视频上传预留、待认领图片和视频、绘图候选共用 **16 MiB、64 项**，超额返回 `media_quota_exceeded`。未完成上传从初始化起限 10 分钟，分片不续期。图片上传成功或视频提交成功后，须在 10 分钟内认领。同一暂存 ID 只能由一棵树认领。暂存不跨 Core 重启，重取回执不会恢复过期对象。[配额与认领](../../internal/session/media.go) · [视频提交](../../internal/session/media_video.go)

持久 Core 先在 `<config>/platform/v2/media/<workspace_key>/<tree_id>/<media_id>` 原子发布不可变副本，再提交绑定记录并释放暂存额度。`workspace_key` 来自已核验的工作区身份。Unix 私有目录和文件权限分别为 `0700`、`0600`，Windows 使用当前用户 SID 的私有 DACL。临时 Core 只用内存，已绑定项也占上述配额，退出时释放，不提供导出。[副本读写](../../internal/session/media_file.go) · [Core 装配](../../internal/core/core.go)

- 根输入和工作流种子随 `run.started` 绑定，行星在 `task.admitted` 固定输入。生成图须随根的成功 `run.finished` 或行星的成功 `task_end` 提交才可见。文件或 Native 私有消息单独存在不能授权读取。[输入绑定](../../internal/core/tree_media.go) · [输出绑定](../../internal/core/tree_media_output.go)
- 普通根轮可以没有生成图。绘图请求和返回的图片先受本次根调用的授权与归属约束，只有生成成功且根轮以 `completed` 提交时才能出现一张新的输出引用。失败、取消、未确认提交或仅有暂存文件都不能证明生成成功。工作流图片继续随行星产物版本处理。[根输出提交](../../internal/core/tree_media_output.go) · [绘图调用](../../internal/core/drawing.go)
- 带媒体的 Native 消息使用可选 `text` 块和一个 `image_ref` 或 `video_ref`，助手只可带生成图。引用含归属、ID、MIME、字节数、SHA-256 和视频时长。媒体原件、Base64 和 data URL 不写入会话历史、`Replay`、树事件、订阅或诊断。普通订阅也不附媒体引用。[消息格式](../../pkg/providerapi/media.go) · [订阅过滤](../../internal/core/tree_input.go)
- 已绑定引用仅限原工作区和原树。跨树访问与未知 ID 均返回 `media_not_found`。冷历史只读提交元数据。执行、分片读取和导出核对完整副本，缺件或损坏返回 `storage_error`。[媒体查询](../../internal/core/media.go) · [分片读取](../../internal/core/media_read.go)
- 桌面[预览图片](installation.md#绘图预览与另存)和[播放待审视频](installation.md#查看工作流进度)仅在内存里重组和解码，不另建文件。视频播放地址只在当前预览期间有效。显式另存的生成图属于工作区，删除会话不会清理它。桌面端只在当前窗口保留另存结果提示。[另存核验](../../internal/core/media_export.go)

## 临时会话

`starscode tui --ephemeral` 和 `starscode run --ephemeral` 各有一个进程内 Native Core，树日志和 Native Store 均在内存中。临时模式只读现有配置，不创建树目录、会话目录、端点锁或运行日志文件，退出时释放内存且无接管提示。临时 TUI 的 `/new`、`/sessions`、`/resume` 共用该实例。临时 TUI 启用根任务和子任务的 `ask_user`，临时 CLI 默认关闭。工作区工具权限由 `--mode` 控制。[内存树日志](../../internal/session/tree_memory.go) · [内存会话存储](../../internal/session/memory.go) · [临时 Core](../../internal/core/ephemeral.go)

## 写入、恢复与检查

文件存储和内存存储在写入前校验文本的 UTF-8 以及回放数据的 JSON，文件存储还会校验编码后的事件行。新会话先在临时目录写入并同步日志和锁文件。Linux 和 macOS 准备会话根目录时从内到外同步新建目录和最近已存在的祖先目录，根目录已存在时同步自身和父目录。重命名发布前同步临时会话目录，发布后再次同步会话根目录。Windows 使用带 `MOVEFILE_WRITE_THROUGH` 的 `MoveFileEx` 在会话根目录内重命名发布目录。

上述断电耐久性要求单机本地文件系统正常执行同步，且配置根目录及其祖先目录已经稳定落盘。首次新建多级配置目录（如嵌套 `STARSCODE_HOME`）后随即发生整机掉电时，首个会话目录项可能丢失。

写入先追加并同步日志。上下文仍有效时，再通过同目录临时文件原子发布缓存。缓存缺失或失配时从日志重建内存视图。缓存落后且边界有效时只重放后续记录。缓存发布失败或跳过时，已同步的记录可继续读取。完整摘要和回放保存在日志中，按缓存偏移读取。

写者持有 `io.lock` 排他锁，直到追加并同步成功，或完成失败后的截断和同步。修复无换行的尾部片段也在此锁下进行。读者持共享锁测量到最后一个完整换行，随后释放锁并读取该范围。缺少 `io.lock` 的 Native 会话仍可按 ID 读取，首次追加或截断时创建锁文件。

读取遇到完整坏行、CRC32C 失配或越序消息时返回会话和字节偏移。

Native 主循环按消息 ID 读取摘要锚点后的历史。TUI 通过 `root_view` 取得根轮状态和有界回复节选，再从 `head_seq` 订阅提交后的事件。[首屏回放与确认](#首屏回放与确认)

## 会话锁与工具结果恢复

Linux 和 macOS 使用 `flock`，Windows 使用 `LockFileEx`。同一会话的运行和模式或模型更新互斥。运行中的追加和摘要写入须携带当前锁持有人的 token。关闭 Store 会中断正在等待 `io.lock` 修复尾行的取锁操作，释放 `turn.lock` 后才返回。正常结束时释放锁，进程崩溃时由内核回收。

主循环取得锁后，从摘要锚点之后倒查尾部工具批次，按原调用顺序为缺失 ID 补写 `outcome_unknown`。恢复中断后再次运行时继续补写剩余 ID。`outcome_unknown` 表示外部副作用未知。因前序保存失败而跳过的调用记录为 `not_executed`。日志保留实际追加顺序。常规模型请求和 Responses 原生压缩在请求视图中按原调用顺序配对工具结果。[请求视图](../../internal/contextpack/repair.go)

## Core 诊断日志

同一操作系统用户和规范化配置目录下的持久 Core 共用一份诊断历史，覆盖各工作区。诊断只记录[操作结果](architecture.md#core-诊断采集)，独立于任务树和 Native 会话的 `events.jsonl`。轮转和恢复都不改写这两类重放文件。

- **持久模式**下，Core 取得端点所有权后，在 `<config>/platform/v2/logs/` 下持有独立的 `writer.lock`，按段写入 `diag-<首序号>.jsonl`。每段最多 4 MiB，含活动段最多 4 段。下一整行放不下时换段，达到段数上限时只删除最旧的自有封闭段。限额固定，无配置项。[文件与锁](../../internal/diagnostics/files.go) · [轮转](../../internal/diagnostics/store.go)
- **访问权限**限当前用户。Linux 和 macOS 的日志目录为 `0700`，锁和日志文件为 `0600`。Windows 使用当前 SID 的私有 DACL。拒绝重定向路径、非普通文件和多重硬链接。[Unix 权限](../../internal/diagnostics/files_unix.go) · [Windows 权限](../../internal/diagnostics/files_windows.go)
- **重启恢复**按序核验保留段，从最后一条完整合法记录续号。只截去活动段末尾未写完的一行。完整坏行、断号、权限或锁错误、读写及轮转失败会使本代诊断返回 `diagnostics_unavailable`，业务回执、树提交和 Core 关停结果不受影响。[Core 生命周期](../../internal/core/core.go)
- **临时模式**只在当前实例的内存环形缓冲区中保留最近 1024 条记录，写满后覆盖最旧条目。`--ephemeral` 不探测持久日志目录，不创建日志文件或锁。持久模式也用相同容量的缓冲区推送本代新条目，历史查询从磁盘读取。[历史读取](../../internal/diagnostics/history.go)

Core 用一个后台写入协程处理容量为 256 的队列。业务不等待日志写入、分页或推送。队列已满时丢弃新记录，仅增加本代累计计数 `ingress_dropped`，不占序号。整行写入成功或写入内存环后才发布序号。关停时只在 Core 共用的截止时间内等待排空。日志查询、推送和写入故障本身不再产生日志。[队列与发布](../../internal/diagnostics/log.go) · [诊断日志查询与订阅](architecture.md#诊断日志查询与订阅)

每行是含 LF 最多 4 KiB 的 UTF-8 JSON。必有 `seq`、`at`、`level`、`component`、`operation` 和 `result`。`at` 使用 UTC RFC3339Nano，排序按从 1 递增的 `seq`。文件和 IPC 中的序号均为非负 `int64` 范围的十进制字符串，不带正负号或多余前导零。级别限 `debug`、`info`、`warn`、`error`。[记录格式](../../internal/diagnostics/entry.go) · [编解码](../../internal/diagnostics/codec.go)

可选字段包括非负 `duration_ms`、宿主确认的 `instance_id`、`tree_id`、`run_id`、`task_id` 及脱敏的 `provider_id`。Core 用每代随机密钥对已解析的 Provider 标识计算 HMAC-SHA256，取前 16 字节转成 32 位小写十六进制，只能在同代关联。未知实例省略该字段。`attrs` 只允许非负 `count`、`http_status`（100–599）、`driver`（`native`、`codex`、`claude`、`acp`）及 `reclaim_scope`。

记录入队和磁盘读回都按白名单校验。诊断中不含凭据、认证头、URL、路径、提示词、规则正文、审批与问答内容、工具参数和输出、媒体、原始标准流或底层错误文本。IPC 只发送重新编码的记录。

## v2 树事件日志

内部 `session.TreeLog` 按树存储事件。持久 CLI 的 Core 用 `OpenTreeLog(configDir)` 打开 `<config>/platform/v2/trees/<tree_id>/`，构造和打开重放时均无需创建目录。临时 Core 用 `NewMemoryTreeLog()` 启用进程内存储。

| 文件 | 格式或用途 |
| --- | --- |
| `events.jsonl` | 每行以 LF 结束，外层为 `{"v":2,"crc":"…","event":{"seq":1,"at":"…Z","type":"example","payload":null}}`。事件序号从 1 连续递增，时间使用以 Z 结尾的 UTC RFC3339Nano。 |
| `commit.json` | 提交标记为 `{"v":2,"crc":"…","head":{"seq":N,"end":B}}`。已提交事件为序号 1 至 N，B 是第 N 行换行后的字节偏移。 |
| `io.lock` | 固定的单树跨进程锁文件。Linux 和 macOS 使用 `flock`，Windows 使用 `LockFileEx`。 |
| `inputs/` | 保存准入输入、工作流文本产物和改参输入的私有不可变副本。仅在有正文时创建。 |

两个 CRC32C 都是八位小写十六进制，分别覆盖落盘的 `event` 或 `head` 的原始 JSON 值字节。固定字段区分大小写且各出现一次。树 ID 为 32 位小写十六进制字符串，事件类型匹配 `^[a-z][a-z0-9_.-]{0,63}$`。载荷须为一个 UTF-8 JSON 值，可以是 `null`。原始载荷和最终事件行各限 256 KiB，行长含 LF。

`Append` 每次写入一条事件，预期序号须等于当前提交序号，建树时须为 0。`AppendEvent` 返回同一次追加的事件序号、时间戳、类型与实际载荷。首条事件、提交标记和锁文件在同级临时目录中同步，再整体发布。写者核验已提交前缀，在排他锁下复核提交边界和预期序号。如有未提交尾部，先截断并同步，再追加并同步事件，最后原子发布已同步的临时提交标记。Linux 和 macOS 首次发布时同步目录直到配置根，发布后同步 `trees/`，替换标记后同步树目录。Windows 用同卷写穿重命名逐级发布缺失的父目录，再发布树目录。追加时也用同卷写穿重命名替换提交标记。磁盘耐久性依赖配置根及其祖先已稳定落盘、文件系统兑现同步。发布后目录同步失败时返回 `ErrTreeCommitUnknown`。Core 用 `ConfirmEvent` 重读候选行并确认目录发布，成功后才推进 IPC 游标。

`OpenReplay` 在共享锁下读取提交标记并打开只读日志句柄，释放锁后流式校验已提交范围。缺树返回 `fs.ErrNotExist`。正式树缺文件、标记失效或已提交日志损坏时，返回树 ID 和字节偏移，保留文件原样。锁等待服从调用方的取消和截止时间，单次最多 3 秒。各树独立取锁。

`OpenReplay` 从指定序号之后读取，允许游标从 0 至快照的提交序号。每次 `Next` 可请求 1 至 64 条，单页读取最多 16 MiB。后续追加只在更新的快照中可见。取消后保留原游标。内存后端同样校验事件并按预期序号提交，持有自己的载荷副本，打开和分页均为进程内操作。源码见[树事件日志](../../internal/session/tree_log.go)和[磁盘存储](../../internal/session/tree_file.go)。

Core 在提交前和冷重放时使用同一套固定的 v2 记录规则，核验父边和权限、绑定引用、交接确认和收据顺序，以及已发布的 ACP profile 名称和版本。回放只使用已提交记录和这些规则。即使某个 Driver 已从运行时注册表移除，仍可通过 `status`、`get_turn_handoff`、`root_view` 和 `root_history` 查看已提交的树。记录违反 v2 规则时返回 `storage_error`，向已移除的绑定发起续轮时返回 `unknown_driver`。[v2 记录规则](../../internal/core/tree_driver_rules.go) · [树投影](../../internal/core/tree.go)

### 输入归档与隐私

新轮的 `run.started` 带 `input_version=1`。普通任务树的根 `input` 取原始 `start_turn.input`（`kind=user`），子任务的 `task.admitted.input` 取宿主派发的 `TaskWork.Prompt`（`kind=delegation`）。规则、交接摘要、审批决定、问答、原始工具参数和 Provider 请求均不作为输入来源。准入前取消不会产生可读输入。[根轮](../../internal/core/turn.go) · [子任务](../../internal/core/tree_tasks.go)

| `input.state` | 可恢复的内容 |
| --- | --- |
| `recorded` | 完整原文。单份归档最多 1 MiB，合法的根输入不截断。 |
| `truncated` | 超长委派只归档不超过 1 MiB 的完整 UTF-8 前缀，执行仍使用原指令。 |
| `withheld` | 全文命中 Core 已知凭据、可识别的认证头、私钥或媒体 data URL，整段不归档。 |
| `unrecorded` | 旧 v2 准入缺少输入记录，仅带附件且没有文字的根输入，或子节点没有委派指令。[工作流](#工作流实例与产物)的后续监督轮和行星调用也使用此状态。 |

Core 在截断前检查全文。过滤仅覆盖已知凭据和可识别格式，后端仍按各自规则处理执行上下文。诊断日志不接收正文或标题。历史中的工具展示字段与输入分开，`ask_user` 不显示问答正文。Native 在提交 `task` 的 `tool_start` 前清空无法解析或含受限指令的参数，增强历史对旧记录也做这项检查。[输入准入](../../internal/core/input_admission.go) · [敏感内容识别](../../internal/core/input_privacy.go) · [工具事件](../../internal/core/scheduler_turn.go)

持久 Core 将正文放在树内的 `inputs/`，Unix 目录和文件权限为 `0700` 和 `0600`，Windows 使用当前用户 SID 的私有 DACL。新树的正文随首行一并发布，已有树先发布正文再提交准入行。行内引用绑定树、轮次、节点、准入序号、字节数和 SHA-256。提交结果不明时只确认原候选行。临时 Core 的正文与树都只保存在本实例内存中。[私有文件](../../internal/session/tree_input.go) · [正文与提交](../../internal/session/tree_input_commit.go)

只有已提交且归属匹配的准入记录允许[读取正文](architecture.md#任务历史与取消)。重放检查输入描述，长文本的历史页只给出来源、状态和长度。实际读取时核验完整正文，缺件、长度或摘要失配均返回 `storage_error`。私有文件引用和摘要不随输入返回。[读取与分片](../../internal/core/history_input.go)

### 工作流实例与产物

持久 Core 在首条 `run.started` 前，将规范化工作流和全部引用的角色模板去重后一起发布到私有 `<config>/platform/v2/workflow-snapshots/<sha256>.json`。副本含提示词，覆盖尚未执行的节点。编辑、归档或删除原模板不改变该实例。执行时所需的副本缺失或摘要不符会报 `storage_error`。临时 Core 的副本、树日志和产物仅驻内存。[整图冻结](../../internal/workflow/frozen.go) · [私有存储](../../internal/session/workflow_snapshots.go)

首条 `run.started` 同时提交 `workflow_version=1`、模板引用、快照摘要、可重放的执行图和恒星首次尝试。每个执行节点的 `attempt_no` 从 1 跨轮递增。准入行将 `(workflow_node_id, attempt_no)` 与 `(tree_id, run_id, task_id, admission_seq)` 一一绑定，固定输入版本，确认后才调度。根的 `task_id` 等于 `tree_id`。热提交和冷重放共用同一套图校验，查询已确认历史无需读取模板、副本、产物正文或启动后端。[准入与投影](../../internal/core/tree_workflow.go)

**模型冻结。** 节点的 `model` 随模板修订、私有副本和执行图保存。启动时的 `main_model` 只影响本次恒星，实际选择写入首次根绑定。首条 `run.started` 的私有 `workflow_models` 为每颗行星分别记录节点 ID、完整模型引用、Driver、连接依据和选定的强度。同一角色可供多个节点复用。即使首次派发发生在重启后，Core 也按已冻结的目标核验。权限或连接不再满足条件时拒绝派发，返工和恢复不会重新挑选备用项。[启动核验](../../internal/core/workflow_start.go) · [行星绑定](../../internal/core/workflow_planet.go)

挂起时，只有使用默认槽且图中未指定模型的节点可以申请换模。Native 恒星仅本轮生效，下一轮恢复首次根绑定。行星只可在首次任务绑定前换模，后续重试和返工沿用已绑定的任务模型。普通树订阅不携带 `workflow_models`。[改参限制](../../internal/core/tree_workflow_control.go) · [订阅过滤](../../internal/core/tree_input.go)

| 跨轮计数 | 增加一次的时机 |
| --- | --- |
| 总尝试 `max_total_attempts` | 每次恒星 `run.started` 或行星 `task.admitted`，含首次、失败重试和返工重跑 |
| 行星重试 `max_retries` | 行星确认失败后再次准入。未指定上限时用 `default_node_retries` |
| 回边返工 `max_reworks` | 选定回边并提交 `workflow.reworked`，消耗一次有效退回 |

等待、重新获槽、准入被拒或重取回执都不扣额。最后一次已准入的调用仍可结算、过门并完成。例如总额为 2 时，恒星启动和行星首次失败已用完总额。若行星还有一次重试机会，人工把总额提高到 4 后，新恒星轮和行星重试各用一次，总尝试为 4、重试为 1、返工为 0。[计数规则](../../internal/workflow/runtime.go)

恒星初始产物随 `workflow.seeded` 发布，行星产物和审阅随成功的 `task_end` 一起发布。人工门随 `interaction.requested` 绑定输入版本和交互 ID，`interaction.answered` 确认放行或退回。`workflow.complete_requested` 封住后续派发，恒星成功的 `run.finished` 才确认实例完成。熔断时 `run.finished` 同行记录 `needs_decision`，随后释放租约和执行槽。恢复时在新 `run.started` 同行消费待项，直接终止则提交 `workflow.terminated`。失租裁决随旧轮 `run.finished` 确认。[挂起决策与失租裁决](architecture.md#挂起决策与失租裁决)

若自动续轮在本地被配置或凭据检查拒绝，`workflow.resume_rejected` 单独记录原 Core 实例 ID、最后已结算的轮次 ID 和安全原因码。该行的序号成为图版本并确定 `needs_decision` 的待项 ID。重放保留原轮结果、尝试次数、产物版本和剩余额度，不创建新轮，也不读取当前配置。[拒绝记录与重放](../../internal/core/tree_workflow.go)

**正文与可见范围。** 首轮 `workflow_start.input` 按用户输入规则归档。后续恒星轮和行星调用的历史输入为 `unrecorded`。文本产物和改参输入由 Core 单独保存到树内 `inputs/`，按树、生产节点、尝试号、端口和 SHA-256 取回并校验字节数。图片和视频使用[媒体副本](#媒体副本)。下游只收到准入时固定的版本。改参输入使用独立的 `control.input` 标识，不能当作产物或普通历史输入读取。[不可变副本](../../internal/session/tree_artifact.go) · [产物交付](tools.md#工作流监督)

图查询和增量只传执行元数据。普通树订阅保留连续序号，去掉图、尝试、产物及控制字段，工作流专用事件只发 `{}`。工具回显、图流和诊断不附带产物正文、改参输入或审批详情。恒星公开答复仍可见，实际执行的后端会收到本次所需正文。[事件过滤](../../internal/core/tree_input.go) · [输出处理](../../internal/core/tree_workflow.go)

### 最近树查询

Core 只将首条事件为 `run.started` 的 v2 树纳入最近根查询。它按续接使用的实际目录身份匹配工作区，符号链接和目录别名可指向同一工作区。原址重建和搬迁后另一路径均与原记录失配。最新根按末条已提交事件的 UTC 时间选出，同一瞬间取字典序较小的树 ID。子任务和交接的提交也能推进所属树的活动时间。[工作区匹配](../../internal/core/latest_root.go) · [IPC 查询](architecture.md#最近根查询)

磁盘后端分批枚举正式树目录，按树在现有共享锁下取得提交标记和只读日志句柄，然后释放锁。查询先校验首行，再从提交偏移前最多读取 256 KiB 加一个分隔字节定位匹配树的末行。单行树复用首行并核对提交偏移，偏移之后的尾部不参与。内存后端按树在同一提交边界取得首末行引用，释放锁后解码。同一轮查询内各树的快照独立取得。`latest_root` 只保留当前最佳树，IPC 1.7 的 `list_roots` 共用扫描并保留最近的最多 50 棵健康匹配树。[查询选优](../../internal/session/tree_log.go) · [磁盘读取](../../internal/session/tree_file.go) · [内存读取](../../internal/session/tree_memory.go)

缺失或空的树根目录正常返回无匹配。正式树缺文件、提交标记失效或用到的首末行损坏时，查询继续寻找健康匹配并按 IPC 约定报告损坏。查询全程只读。`OpenReplay` 和追加仍校验完整提交前缀。[提交与回放](../../internal/session/tree_file.go)

`list_roots` 先用首条 `run.started` 核验根的工作区身份。有效首行已排除的树，其末行损坏不计入该工作区。列表的 `partial` 表示存在无法排除的坏树，`truncated` 表示健康匹配超过 50 棵。[列表协议](architecture.md#工作区根列表查询)

### 工作区与会话标题

持久 Core 的 `workspace_index` 只扫描当前用户、当前配置目录中的正式 v2 树，临时 Core 只扫描自己的内存树。每棵树从同一提交边界取首末行，按首行核验目录身份。别名合并，搬迁或原址重建导致身份失配的记录排除。`workspace_key` 是目录身份的 SHA-256。工作区统计全部已核实的根树，取其末条提交时间的最大值作为 `updated_at`。列表查询无需创建索引文件、加载配置、打开 Engine 或建立订阅。[索引扫描](../../internal/core/session_index.go) · [列表协议](architecture.md#工作区与会话管理)

`list_sessions` 只为当前页取标题，仅协商 `workspace_index` 即可看到标题。默认将首轮可展示输入中的连续空白和控制符折叠为空格，取前 64 个 Unicode 码点。最后一次已确认的 `root.renamed` 覆盖默认标题。首轮无可展示文本且未改名，或标题命中敏感内容时，显示 `会话 <树 ID 前 8 位>`。生成标题所需的归档正文缺失或损坏时返回 `storage_error`。[标题生成](../../internal/core/workspace_index.go) · [改名记录](../../internal/core/tree_rename.go)

### 会话删除

`delete_root` 与起轮共用树锁和租约检查。Core 核实工作区、空闲根和基准树头，再比对各树历次已提交的 Native 绑定，包括交接和隔离子任务。按实际 `backend_ref` 的 SHA-256 定位 Native 会话，核对创建记录、角色、父节点和执行目录身份。绑定共享、归属不明或存储中存在不安全链接时，在移出前拒绝删除。[归属核验](../../internal/core/delete_ownership.go) · [Native 会话校验](../../internal/session/native_delete.go)

持久 Core 将正式树目录原子移入私有待删除目录 `trees/.delete-<tree_id>/`。**移出即不可见**，列表不再列出该树，续轮、历史、输入读取和新订阅均无法重新打开它。Core 同时清除树投影、订阅快照和回放缓存。临时 Core 在原有内存 Store 中核验并移除对应树和独占会话。[删除入口](../../internal/core/session_delete.go) · [订阅失效](../../internal/localipc/subscription.go)

物理清理仅覆盖该树及私有输入、已核实的独占 Native 会话，以及该工作区和树的 `media/<workspace_key>/<tree_id>/` 私有副本（如有）。其他树、用户导出文件、官方后端会话、worktree 工作副本及 Git 登记均保留。[清理范围](../../internal/session/tree_delete_files.go)

移出后清理中断会返回 `delete_incomplete`，树保持不可见。Core 保留私有核验清单，重启后仍可用相同工作区、树 ID 和 `base_head_seq` 发起新的删除请求继续清理。全部清完才返回成功。同代复用原请求 ID 和参数只取回原回执，即使后续清理已成功，该回执也不会改变。[删除与恢复](../../internal/session/tree_delete.go) · [清单核验](../../internal/session/tree_delete_manifest.go)

### 首屏回放与确认

IPC 1.7 的 `root_view` 按工作区身份和树 ID 查询同一已提交边界上的根轮投影。目录别名可命中，搬迁和原址重建均失配。持久冷树或需同步的空闲树沿用 `status` 的回放路径，校验已提交前缀并忽略标记后的未提交尾部。打开冷树回放时发现提交前缀损坏，直接返回 `storage_error`。Core 用 `ConfirmEvent` 核对最后一条已提交事件，Unix 同步已有的发布目录。确认失败同样返回 `storage_error`，订阅头停留在之前已确认的位置。[首屏查询](architecture.md#根线程首屏查询) · [回放实现](../../internal/core/tree.go)

确认后，Core 用 `Seed` 建立冷树的订阅起点，或用 `Publish` 发布空闲树新增的已确认事件。后续订阅可从查询返回的 `head_seq` 开始。查询只读日志与已有目录，不追加事件，也无需打开 Native Engine 或后端会话。临时 Core 在独立的内存树日志上提供同一查询。[确认实现](../../internal/session/tree_log.go) · [Core 查询实现](../../internal/core/root_view.go)

### 根历史寻址

IPC 1.7 的可选能力 `root_history` 从已提交的 v2 树事件投影根历史。Core 先用首条 `run.started` 核对工作区身份。冷树使用首屏的回放、确认和订阅发布路径。确认后的固定树头可连续翻页，查询期间提交的新轮留给更新的树头。[历史协议](architecture.md#根线程历史查询) · [Core 历史查询](../../internal/core/root_history.go)

磁盘后端在完整校验前缀时建立进程内稀疏索引，记录第 1、65、129 行等行首字节偏移。追加成功后推进索引边界，进入新段时添加行首偏移。已确认树头的每页读取在共享 `io.lock` 下获取只读句柄和提交边界 `(N, B)`，随后从最近索引项定位，在锁外校验事件行的 CRC32C、序号和 LF。最多跨过 63 条定位行并读取 64 条候选事件，固定树头的后续翻页无需全前缀扫描。损坏或取消使整页失败，提交标记后的尾部不可见。内存后端在短锁内取得不可变日志切片，释放锁后按序号直接寻址，临时模式全程在内存中完成。[稀疏索引与分页](../../internal/session/tree_page.go) · [磁盘提交](../../internal/session/tree_file.go) · [内存快照](../../internal/session/tree_memory.go)

### 轮次绑定与规则记录

使用[角色模板](configuration.md#角色模板)时，根在首次 `run.started`、子节点在首次 `task.admitted` 固定 `profile` 并记录初选模型。`profile` 只含 `ref`、`kind`、`role`、`mode`、`permission_ceiling` 和 `worktree`。树事件、订阅与诊断不附带模板正文。普通续接沿用冻结版本，即使模板已修改、归档或删除。显式交接只在 `handoff.applied` 后改变生效后端。[冻结字段](../../internal/core/tree_profile.go) · [子节点记录](../../internal/core/tree_tasks.go)

角色的私有 `session_binding.candidate` 记录来源和已处理的候选项。每项含完整模型引用、后端、生效强度和选择或跳过的原因。强度为空时，续接也不传显式值。普通角色明确指定多个候选时，新节点首次准入另记 `candidate_count`。群星启动时已按图选定模型，普通续接和群星都不会重新从首选开始。[候选记录](../../internal/core/tree_candidates.go)

**普通调用的强度**。没有模板的根轮按本次准入记录 `turn_effort` 和是否主动选档，普通下一轮不重复上次的手动选择。没有模板的新子任务在 `task.admitted.session_binding.effort` 固定实际强度，包括空字符串所表示的“不传强度”。原父节点续接时沿用该值。角色仍取 `candidate` 的选择记录。强度和模型由 Core 按准入结果生成回执。[绑定记录](../../internal/core/session_binding.go) · [子任务选择](../../internal/core/profile_child.go)

**绘图接收方**。`session_binding.drawing` 区分首轮授权上限、专用目标或会话自绘、本次是否允许调用。专用目标记录原模型引用、目录键与连接身份依据，续聊时重验。未设置专用目标的 Native 段显式换模时重新核对自绘能力。普通树订阅不包含该私有绑定。[绘图绑定](../../internal/core/drawing_binding.go)

首次调用内的 `candidate.switched` 沿用原 `run_id`、`task_id` 和 `admission_seq`，记录新绑定和规则摘要。每次切换都会关闭当前规则起点，用切换行的序号核对新回执。输入和 `task_start` 仍只记录一次。若已准入的调用耗尽候选，根在失败的 `run.finished`、子任务在失败的 `task_end` 外层保留 `candidate_exhausted`，最后生效的绑定不变。重放按已提交的顺序核对拒绝和后续选择，不访问服务商。[切换校验](../../internal/core/tree_candidate_switch.go) · [历史展示字段](../../internal/core/candidate_projection.go)

普通任务树中，持久 Core 提交首次引用前将规范化模板存到私有 `<config>/platform/v2/profile-snapshots/<revision>.json`，临时 Core 只存内存。副本含提示词，续接时缺失或哈希不符返回 `storage_error`。冷历史查询只按已提交记录校验引用、权限、规则来源、覆盖链和回执，无需重读模板、冻结副本或打开后端。[副本校验](../../internal/agentprofile/frozen.go) · [私有存储](../../internal/session/profile_snapshots.go) · [重放校验](../../internal/core/tree_rules.go)

Core 在根节点的 `run.started` 和子任务的 `driver.event`（`event.type` 为 `task_start`）载荷中写入非敏感 `selection`。它记录 `driver`、`provider`、`model`（完整引用）、`role`、`requested_mode`、`effective_mode`、`effective_permission`（数值掩码）和 `backend_ref`（续接标识）。[选择记录](../../internal/driver/selection.go)

Codex 与 Claude 的宿主 `tree_id` 和子节点 `task_id` 由 Core 分配，`backend_ref` 分别保存独立的官方线程或会话 UUID。新建官方子节点的 `task.admitted` 中 `backend_ref` 为空字符串，随后用 `task_start` 确认实际 UUID 并将子调用投影为 `running`。续接沿用已提交的实例、模型、UUID 和工具权限，官方实例保存模型上下文。冷重放从树日志恢复绑定、用量、规则状态和终态，官方后端身份按 `(driver, provider, backend_ref)` 确定。[官方绑定](../../internal/core/tree_handoff.go) · [子节点起始校验](../../internal/core/tree_scheduler.go) · [冷重放](../../internal/core/tree.go)

`session_binding.host_tools` 记录相应官方 UUID 实际注册的 `task`、`list_models` 和 `generate_image`。旧记录缺少该集合时，已提交的官方 `Task` 权限最多能证明原来的 `task`，不能推断注册过目录或绘图工具。续接不补注册。若当前连接无法满足原注册工具的授权，Core 拒绝续接，例如已注册绘图工具的官方 UUID 无法在缺少 `media_output` 的连接上继续发轮。历史查看和订阅不新增执行权限。[注册记录](../../internal/driver/host_tools.go) · [原绑定恢复](../../internal/core/session_binding.go)

Claude 官方回退通过已有 `driver.event` 保存。`event.type` 为 `model_fallback`，`event.text` 只保存 `session` 或 `local`。这条提示不保存官方说明、分类、请求标识或原始模型名，不改变会话绑定。实时订阅沿用驱动事件。根会话和任务历史仅向已协商 `model_fallback_notice` 的客户端显示该提示。

使用本机官方登录时，根轮 `run.started` 和子任务 `task.admitted` 另存私有 `official_scope`，以 64 位小写十六进制 SHA-256 摘要绑定产品、版本、认证模式和规范化作用域。本机 Codex 的摘要还包含凭据存储方式、服务商标识和配置端点。Kimi Code 的本机摘要还包含已核验的服务区域，缺少区域的旧本机摘要仅供读取历史。变更后应新建会话。隔离实例省略该字段。摘要不证明登录者身份。续接须匹配原范围，交接确认散列也绑定目标范围。同一棵树内，共用同一官方范围的实例别名不得让不同节点或交接目标占用相同的后端引用。[作用域计算](../../internal/platform/agentenv/local.go) · [根轮校验](../../internal/core/tree_official.go) · [子任务校验](../../internal/core/tree_tasks.go) · [引用检查](../../internal/core/tree_handoff.go)

Antigravity 只接受持久 Core 的普通文本 agent 根轮，要求空规则、无限步数和完整的 FileWrite、Shell、MCP 权限。宿主先分配 32 位小写十六进制 `backend_ref`，取得调度槽并提交 `running` 后才发送一次用户输入。确认官方结果、流结束和进程正常退出后，只投影一条正文 `delta`，不投影工具回执或会话累计用量。仅 `completed` 的 `run.finished` 同行保存私有 `agy_conversation_id`（官方 UUID）。续轮须使用同一已提交映射。首次未成功提交映射时不能续接，后续轮失败不覆盖原映射，恢复时不重发输入。冷重放核验记录本身，无需访问程序或账号。普通树订阅移除 `official_scope` 和 `agy_conversation_id`。[驱动](../../internal/driver/antigravity/driver.go) · [终态校验](../../internal/core/tree_official.go) · [订阅投影](../../internal/core/tree_input.go)

ACP 同样使用宿主分配的 `tree_id`。`selection.backend_ref` 原样保存后端会话 ID，须含 1–4096 字节、有效 UTF-8 且无控制字符。具名 ACP 的 `run.started` 另有 `acp_profile` 对象，存放 `name` 和 `version`，当前为 `{"name":"kimi-code","version":"2.9.1"}`。冷重放核验 profile、版本和同一绑定的记录一致性，并从已提交的规则摘要恢复该会话是否始终使用空规则。续接时 Core 核对当前 profile 与已绑定的记录。[会话标识校验](../../internal/driver/acp/driver.go) · [ACP profile 冷重放](../../internal/core/tree_acp.go) · [规则来源投影](../../internal/core/tree_handoff.go) · [普通续轮](../../internal/core/turn.go)

冷重放按已提交的起始事件、候选切换与交接回执恢复根节点的生效绑定，按子节点的记录恢复初始权限上限，并校验节点绑定、角色、模式及父子权限。部分字段缺失、已记录的选择在后续起始事件中消失，或绑定与权限违反约束时，Core 返回 `storage_error`。[树记录校验](../../internal/core/tree_selection.go)

根轮 `run.started` 和子任务 `task.admitted` 另存私有 `session_binding`。连接身份摘要覆盖后端、实例、协议、实际服务地址、模型 ID 和可核实的官方认证范围。凭据字段摘要只记录哪些位置有值，密钥及其哈希均不作为账号标识。普通订阅不包含这些摘要。[身份核验](../../internal/core/session_binding.go) · [公开投影](../../internal/core/tree_input.go)

根绑定另存首轮配置允许的工具范围，续聊和确认交接均不得扩大该范围。Native 根与子任务各自记录[文本摘要目标](../../internal/core/compact_binding.go)的模型引用、目录键和连接身份摘要。重启后继续核验原目标，不能通过修改压缩槽把已保存的历史转交另一连接。

StarsCode 管理会话树、输入归档、任务记录和权限。API 直连的对话上下文由 Native 引擎保存。使用官方程序时，Core 还要用原后端引用[请求恢复上下文](../../internal/core/turn.go)。本机登录的[认证范围](../../internal/platform/agentenv/local.go)包括产品、版本和登录目录，还会按产品核对服务商、地址或区域。在同一范围内换号时仍可尝试续聊，无需稳定账号 ID。官方程序若拒绝恢复，已提交的 StarsCode 历史仍然可读，Core 不会另建会话重发。

没有连接身份摘要的旧 v2 历史只读（`session_binding_missing`）。可恢复已提交的记录，不能续聊、交接或推进工作流。需要继续时请新建会话，Core 不会推断或回填旧身份。已有摘要时，重启后仍按相同规则检查。若原连接已删除，或地址、实际模型、认证范围已变化，Core 会在向后端传递历史前暂停（`session_connection_changed`）。手动换模和确认交接也须先核对原连接。仅轮换密钥时下轮使用新值，非空进程环境值优先。[根轮](../../internal/core/turn.go) · [交接](../../internal/core/handoff.go) · [工作流决策](../../internal/core/workflow_control.go)

当前 `run.started` 和子任务的 `driver.event`（`task_start`）在 `selection` 旁保存 `rules` 摘要，上限 64 KiB。`sources` 按层级记录 `level`、作用域内相对路径 `file`、合并后码点数 `merged_runes` 和保留码点数 `kept_runes`。`profile` 来源另带 `profile_ref`，文件名为 `profile-<profile_id>.json`，即使正文全被覆盖或截断也保留来源。`overrides` 按覆盖顺序记录 `name`、`from`、`to`、`cleared`。`truncated` 标记是否截断，`bytes` 和 `sha256` 取自最终规则文本，`delivery` 记录 `method` 与 `state`。[摘要结构](../../internal/driver/rules.go)

Native 的 `delivery.method` 为 `native_system_prompt`，Codex、Claude 和 ACP 为 `driver_input`。非空规则包的初始状态为 `prepared`，空包为 `empty`。非空包的 `rules.applied` 回执记录 `run_id`、`task_id`、`start_seq` 和 `sha256`。提交后，`turn_rules` 将该次起始记录的顶层 `state` 投影为 `applied`，摘要仍反映起始时的 `delivery`。官方轮次的普通输出与宿主任务准入要求规则就绪，Claude 的审批与提问及 ACP 审批也受此约束。[查询与回执校验](../../internal/core/tree_rules.go) · [输出校验](../../internal/core/tree.go) · [交互归属](../../internal/core/tree_interaction.go)

`kimi-code@2.9.1` 在打开或续接前拒绝非空规则包，不提交本次起始记录。历史中已提交的非空摘要仍按 `prepared` 重放，不能确认 `rules.applied`。空包记录为 `empty`。只有同一绑定历次起始记录均为空包才可恢复空规则证明，后来的空包无法抵消已提交的非空记录。[打开前检查](../../internal/core/selection.go) · [空规则证明](../../internal/core/tree_handoff.go) · [规则就绪校验](../../internal/core/tree_rules.go)

早期的历史起始记录可同时缺少 `selection` 和 `rules`，部分记录带 `selection` 但没有 `rules`。两类记录均可冷重放，`turn_rules` 返回 `unrecorded` 状态。从首个带规则摘要的根轮起，根及其子任务的每条起始记录都须带完整摘要。

冷重放从已提交日志验证 CRC32C。Core 在提交和重放时共用校验，检查摘要字段、层级与覆盖链、码点预算、截断标记、字节数和哈希格式，并将回执与当次起始事件的运行、节点、序号和哈希核对。摘要残缺、格式回退及错绑或重复回执均返回 `storage_error`。历史校验只使用当时已提交的记录。[树记录重放](../../internal/core/tree.go)

### 轮次交接记录

交接轮的 `run.started.selection` 记录目标选择及新 `backend_ref`。同条事件的 `handoff` 对象保存源绑定 `source`（`seq` 和 `selection`）、启动前的树头 `base_seq`、正文长度 `bytes`、正文散列 `sha256` 及确认散列 `confirmation_sha256`。`source.seq` 指向源绑定生效的事件，`base_seq` 指向启动前最后一条提交。树日志中的序号为 JSON 整数。[起始记录](../../internal/core/turn.go) · [交接元数据](../../internal/core/tree_handoff.go)

`handoff.applied` 记录 `run_id`、根 `task_id`、对应 `run.started` 的 `start_seq`、目标 `backend_ref` 和正文 `sha256`。热提交与冷重放都校验源绑定、序号与确认散列，并拒绝目标复用已记录的根或子节点后端标识。每次交接只接受一条匹配活动根调用的投递回执，且非空规则包须先有 `rules.applied`。回执的提交序号成为目标绑定的生效序号。若本轮结束时仍无回执，则源绑定继续生效。[回执校验](../../internal/core/tree_handoff.go) · [根绑定投影](../../internal/core/tree.go)

Core 的树事件、快照及 `get_turn_handoff` 对交接只承载元数据。正文经 `prepare_handoff` 响应、确认请求和当轮内存传递至目标后端。Native 将合成用户消息按普通消息保存到目标私有会话，再检查首个请求的窗口准入。Codex 正文随 `turn/start` 进入目标官方线程的输入历史，Claude 正文随 `user` 帧进入新官方会话并以匹配的回显确认投递。交接轮的 `run.finished.error` 使用固定错误码或空值，例如 `handoff_context_overflow`、`handoff_delivery_unconfirmed` 和 `handoff_turn_failed`。[Native 消息保存](../../internal/agent/loop.go) · [Codex 首轮输入](../../internal/driver/codex/turn.go) · [Claude 首轮输入](../../internal/driver/claude/turn.go) · [交接轮终态](../../internal/core/scheduler_turn.go)

重放已提交的起始、回执和终态即可重建该轮的投递状态。后续普通轮沿用生效的 Native 私有会话、Codex 线程或 Claude 会话。官方根节点按后端绑定分别累计用量，并保留首次生效的工具注册权限。历史子节点继续按自己的绑定与父边续接。[绑定与用量](../../internal/core/tree_handoff.go) · [普通续轮](../../internal/core/turn.go) · [IPC 交接查询](architecture.md#轮次交接请求)

### 任务树准入与重放

`run.started` 保存 `scheduler_version=1`、冻结的 `tree_limits`（`max_depth`、`max_tree_nodes`）和本轮根 `budget`。根节点初始投影为 `queued`，轮级状态在 `run.finished` 前投影为 `running`。预算记录用 `duration_ns` 保存整数纳秒，省略 `steps` 时步数不限，可选 `deadline` 使用以 `Z` 结尾的 UTC RFC3339Nano。Claude 和 ACP 根轮始终要求 `interaction_version=1`，官方根轮和子任务均要求不限步数。冷重放拒绝 ACP 子节点及涉及 ACP 的交接记录。[根轮记录](../../internal/core/tree.go) · [预算格式](../../internal/core/tree_budget.go) · [子节点校验](../../internal/core/tree_tasks.go) · [交接校验](../../internal/core/tree_handoff.go)

每次子节点准入提交一条 `task.admitted` 并投影为 `admitted`。`run_id`、`task_id`、`parent_task_id`、`parent_seq` 和 `depth` 记录运行、节点和父边。`op` 为 `create` 或 `resume`，当前 `source` 为 `host`，旧 Native 同步叶子记录为 `native_sync`。`selection` 保存本次选择和有效权限。`sampled_at`、`remaining`、`budget` 分别保存 UTC 采样时间、采样余量和有效预算。节点首次获准显式绝对截止时另记 `first_deadline`。[准入记录](../../internal/core/tree_tasks.go)

`task.state` 用 `admission_seq` 标识当次调用，根调用用 `run.started` 的序号。`task.state(waiting)` 用 `children` 列出当批获准子任务的准入序号，同一条事件将父节点转为 `waiting`、子节点转为 `queued`。Codex 和 Claude 的每个等待批次只含一个子调用。根首次获槽及父节点重新获槽时写 `task.state(running)`。Native、Codex 和 Claude 子任务首次 `running` 由实际启动的 `driver.event`（`task_start`）投影。[调度状态投影](../../internal/core/tree_scheduler.go)

已启动的子任务以带 `event.state` 的 `task_end` 收口，值为 `completed`、`failed` 或 `cancelled`。启动前结束的子任务使用 `task.state(failed)` 或 `task.state(cancelled)`。最后一个子项结算时，在同一投影中将仍有效的等待父节点转为 `queued`。`task.cancel_requested` 记录首次封住的调用及原因，在同一投影中关闭该次调用及后代的人工待项。`run.finished` 最后确定根节点和轮次终态。[调度记录](../../internal/core/tree_scheduler.go) · [子任务结算](../../internal/core/scheduler_turn.go)

官方根节点的 `run.finished` 与已启动子节点的 `driver.event`（`task_end`）均记录 `reclaim_scope`，按实测结果取 `tree`、`root_only` 或 `unconfirmed`。ACP 根轮在 Driver `Close` 返回后读取 `ReclaimScope` 并写入终态。`root_only` 和 `unconfirmed` 必须记录 `reclaim_error`，存在回收错误的调用不能记为 `completed`。调用错误分别写入 `error` 或 `event.text`，各错误字段限 1024 UTF-8 字节。[轮次收尾](../../internal/core/scheduler_turn.go) · [终态校验](../../internal/core/tree.go) · [回收范围](architecture.md#受管子进程启动与回收)

官方后端主动中断记为 `cancelled` 并带 `backend_interrupted=true`。调用须已启动且规则就绪，交接轮须有投递回执。取消标记的 `reason` 为 `backend_interrupted`。仍在 `running` 且没有活动子节点和人工待项的根调用可直接提交终态。已启动子节点的终态标记须与当次取消原因一致。[取消标记与终态](../../internal/core/tree_scheduler.go) · [根轮取消记录](../../internal/core/scheduler.go)

Claude 每次调用至多提交一条用量增量。普通结果的用量写在 `driver.event`（`usage`）。官方中断携带的用量随根轮的 `run.finished.usage` 或子节点的 `task_end`（`event.usage`）一起提交。冷重放拒绝增量重复、中断前已提交普通用量、非中断终态附带用量、负数、累计溢出及非零费用。总 token 数须等于输入、输出、缓存读和缓存写之和。[Claude 用量投影](../../internal/driver/claude/projection.go) · [用量与终态校验](../../internal/core/tree.go)

ACP 的 `usage_update` 是上下文窗口快照。Core 不写入该 Driver 的逐轮计费 `usage` 事件或终态用量，重放也拒绝这些记录。[ACP 用量处理](../../internal/driver/acp/projection.go) · [用量与终态校验](../../internal/core/tree.go)

新格式的子任务 `driver.event` 以 `admission_seq` 绑定本次 `task.admitted`，同一节点续接后使用新的序号。`task_start` 保存实际启动时的 `selection` 和 `rules`，`rules.applied.start_seq` 指向该条 `task_start`。`TreeView.TreeState` 投影本轮节点，`ParentTaskID` 对应实际父节点。[树状态投影](../../internal/core/tree.go) · [规则回执校验](../../internal/core/tree_rules.go)

热提交与冷重放共用结构和状态转移校验，只发布已确认的连续日志前缀。重放逐条核验根与父链、父边绑定、深度、节点数以及权限和预算的收窄。`sampled_at` 用于核对绝对截止，有效预算须在采样余量内，采样余量须在祖先上限内。调用进入终态后，晚到的输出、回执、派发或唤醒均被拒绝。日志中出现终态回退、取消标记后向该次子树新增派发、错绑准入序号或结构字段非法时，返回 `storage_error`。[结构校验](../../internal/core/tree_tasks.go) · [调度校验](../../internal/core/tree_scheduler.go)

早期已提交的历史按原格式冷重放，包括仅有 `task.admitted` 的旧节点。可查看 `native_sync` 子任务已提交的绑定、权限和预算记录。缺少连接身份摘要的树只能读取历史，不能续接旧节点。缺少 `run.finished` 的旧轮查询返回 `run_unresolved`，冷查询直接读取日志。[历史投影](../../internal/core/tree.go) · [续接准入](../../internal/core/tree_tasks.go) · [旧树查询](../../internal/core/turn.go)

### Worktree 绑定与分配

新根轮的 `run.started` 记录 `worktree_version=1`。`task.admitted` 的 `worktree_mode` 为 `inherit` 或 `isolated`。首次独立准入的 `worktree` 对象固定目录键 `key`、目标仓顶层 `repo_root` 及其身份 `repo_id`、规范化的 `common_dir` 及其身份 `common_id` 和完整基线 `base_commit`。共享节点通过已提交的父边继承工作区，续接沿用首次绑定。[根轮记录](../../internal/core/turn.go) · [准入记录](../../internal/core/tree_tasks.go) · [Worktree 元数据](../../internal/core/tree_worktree.go)

`worktree.allocated` 用 `run_id`、`task_id` 和 `admission_seq` 指向当次准入，记录目录键 `key`、实测 `oid`、`directory_id` 和 `registration_id`。确认提交后，Core 才在内部节点状态中记为已保留（`retained`），供后续调用及重放使用。IPC 快照用 `TreeNode` 投影任务状态，分配元数据由树事件承载。[分配记录校验](../../internal/core/tree_worktree.go) · [事件投影](../../internal/core/tree.go)

热提交与冷重放共验版本、父链、键的由来、完整 OID、分配唯一性及续接绑定。字段缺失或为 `null`、嵌套或重复分配、准入序号错配及续接改绑均返回 `storage_error`，只发布合法且已确认的日志前缀。未引入独立工作树前的历史按共享工作区解释，当时的节点续接沿用原归属。历史只读查询只用已提交日志，即使工作区已删除也不会调用 Git 或重新创建目录。实际续接时才复核磁盘上的目录和 Git 登记。[提交与重放](../../internal/core/tree.go) · [续接核验](../../internal/core/worktree.go)

### 人工交互账本

新根轮的 `run.started` 记录 `interaction_version=1`。`interaction.requested` 与 `interaction.answered` 只记录归属和状态元数据，共有字段为 `run_id`、`task_id`、`kind`、`id` 和完整 `lineage`。审批请求另记 `effects`，消费时记 `decision`。问答请求另记 `option_count` 和 `multiple`，应答事件本身记录已答事实。[账本事件](../../internal/core/tree_interaction.go)

账本的审批摘要、题面、选项标签和问答正文只经本代内存与 IPC 详情或应答通道传递。Claude 的 `can_use_tool` 与 `AskUserQuestion`，以及 ACP 的 `session/request_permission` 均使用同一账本，官方请求 ID 和单次回包由 Driver 在内存中处理。ACP 根轮只写入审批项，冷重放拒绝其问答项。Core 为 Native `ask_user` 追加 `tool_start` 和 `tool_end` 通用事件前清空承载原始参数与结果的 `text`，包括工具校验失败的事件。Engine 按私有 Native 会话格式保存模型工具调用和结果，供模型上下文续接。[内存详情与应答](../../internal/core/interaction.go) · [Claude 回包](../../internal/driver/claude/interaction_loop.go) · [ACP 回包](../../internal/driver/acp/permission.go) · [交互重放](../../internal/core/tree_interaction.go)

从带交互版本的轮次起，冷重放对 `driver.event` 的内部事件及其用量和费用对象严格解码，拒绝未知、重复、缺失必填或为 `null` 的字段。热提交与冷重放共用投影校验，核对版本、完整父链、人工等待、单次消费和终态。请求将调用投影为 `waiting` 并加入占位，应答移除占位并将该调用投影为 `queued`。`ErrTreeCommitUnknown` 由 `ConfirmEvent` 核实，同一树只发布已确认的连续日志前缀。无效记录返回 `storage_error`。提交无法确认时，Core 封住该树并返回同一错误。[解码与确认](../../internal/core/tree.go) · [交互投影](../../internal/core/tree_interaction.go)

早期任务树按各自的历史格式重放。旧代轮次缺少 `run.finished` 时，保留日志重放得到的待项占位，详情查询与应答返回 `run_unresolved`。冷重放只读取已提交的日志，活动详情和消费均须匹配本代运行租约与原调用。[历史日志读取](../../internal/core/tree.go) · [待项归属检查](../../internal/core/interaction.go)

## 备份

退出使用该配置目录的客户端并等待持久 Core 空闲退出后，复制整个配置目录，包括 `platform/v2/trees/`、`platform/v2/native-sessions/`、`platform/v2/media/`、`platform/v2/profile-snapshots/`、`platform/v2/workflow-snapshots/` 以及配置、模板、规则和技能。项目层模板在工作区的 `.starscode` 下，随项目单独备份。将已有的 `sessions/`、`core.db` 一并备份。查看这些历史数据时使用对应的旧版程序。[升级前核对](installation.md#升级前核对)

源码入口 [会话 Store](../../internal/session/store.go)、[文件日志](../../internal/session/file.go)、[元数据缓存](../../internal/session/meta.go)、[会话锁](../../internal/agent/lease.go)。
