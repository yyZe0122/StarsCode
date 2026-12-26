# 工具

`Registry.Definitions` 和 `Registry.Execute` 共用同一权限判定。有效掩码的 `FileWrite` 控制 `write` 和 `edit`，`Shell` 控制 `shell`，`MCP` 控制 `mcp_*` 的列举和调用，`Task` 控制 `task` 与 `list_models`。缺少对应位的工具从列表中滤除，直接调用也会在处理器执行前被拒绝，包括 MCP 建连和连接复用。`plan` 禁用前三类效果。[工具注册表](../../internal/tools/registry.go)

普通对话默认使用 Full，Native 直接执行获准工具，显式 `deny` 和 `ask` 仍会拦截或请求审批。详见[工具规则](configuration.md#权限档位与工具规则)。一般工具调用外层超时为 10 分钟，`shell` 自带计时，`ask_user` 继承调用的取消与截止时间。注册表默认输出上限为 160 KiB，普通 JSON 超限时保留首尾并标记 `truncated: true`。执行前校验必填项、未知字段和 null。

可选能力按[配置开关](configuration.md)注册，禁用后执行入口也无法找到对应工具。标记 `RootOnly` 的工具只向根会话列出并允许调用。

下表列出 Native 内置工具，括号内为可选参数，其余为必填字段。“两者”指 `plan` 和 `agent`。[Codex](architecture.md#codex-宿主子任务) 经 app-server 动态工具、[Claude Code](architecture.md#claude-宿主子任务) 经 SDK MCP、[通用 ACP](#acp-工具与审批) 经 stdio MCP 调用已注册的宿主工具。注册范围由当次调用、实际回调与权限决定。

## 文件、命令与网页

| 工具 | 参数 | 模式 | 行为 |
| --- | --- | --- | --- |
| `read` | `path`（可选 `offset`、`limit`、`page_only`、`offset_bytes`） | 两者 | 流式读取 UTF-8 普通文件，支持按行或原始字节分页 |
| `write` | `path`、`content`；（`expected_sha256`） | agent | 排他新建或经哈希校验后替换，最多 8 MiB。新建时自动创建父目录，返回新哈希和有界差异预览 |
| `edit` | `path`、`old_text`、`new_text`；（`expected_sha256`、`all`） | agent | 经哈希校验后精确替换。`old_text` 不能为空，零匹配或多匹配且未设 `all` 时失败。多匹配错误会列出匹配总数、部分行列位置和上下文。匹配兼容 LF / CRLF，保留 BOM 和未修改区域的换行 |
| `glob` / `grep` | `pattern`；（`path`、`limit`、`respect_gitignore`） | 两者 | 可以指定文件或目录，默认遵循 `.gitignore`。glob 支持 `*`、`?`、`**`，grep 使用 Go 正则 |
| `shell` | `command`；（`timeout_seconds`） | agent | 工作目录内运行命令；默认 300 秒、最多 1800 秒，返回合并输出和退出码 |
| `web_search` | `query`；（`limit`） | 两者；web 启用 | DDG / SearxNG / Tavily 搜索，默认 8 条、最多 20 条 |
| `web_extract` | `url` | 两者；web 启用 | HTTP(S) 获取网页并提取文字，不执行页面脚本 |

普通工作区中的 `read`、`write`、`edit` 以会话工作区解析相对路径，绝对路径可在工作区外，由 OS 权限决定。文件证明按规范化的目标目录项记录，父目录符号链接的别名共用证明。读取跟随末级符号链接，替换发布到链接所在的目录项，因此链接名和目标名各自取证。

对独立 worktree 节点和共享该目录的后代，`read`、`write`、`edit`、`glob`、`grep` 仅可访问该目录内的用户文件。这些工具要求工作区相对路径，拒绝绝对路径、`..`、`.git` 以及链接指向的仓外或受保护目标。隔离调用的有效权限清除 `Shell` 和 `MCP`，注册表过滤对应工具并拒绝直接调用。宿主准入请求显式要求这些权限会返回 `permission_unsupported`。[路径检查](../../internal/tools/worktree.go) · [工具权限](../../internal/tools/registry.go)

修改已有文件需要同一会话中 `read` 成功读取任一页或成功 `write`、`edit` 留下的 SHA-256，或者显式提供 `expected_sha256`。提供 `expected_sha256` 时须使用 64 位十六进制字符，大小写均可，空串会报错。两种证明同时存在时，都必须与锁内重读的原始字节匹配。进程重启或证明被淘汰后，重新读取或显式传入哈希。

带证明的目标或其父目录已删除时，修改报删除冲突并保留原证明。悬空的末级符号链接视为已有目录项。无证明且目标不存在时，`write` 以 `0644` 权限排他发布完整文件，竞争者抢先创建时调用报冲突并保留对方的内容。`edit` 要求文件存在。已有文件通过同目录临时文件替换并沿用权限。内置文件修改在进程内串行，外部编辑器和 shell 仍可在检查与发布之间改动文件。

`edit` 在构造替换结果前计算最终字节数，换行转换和 BOM 计入 8 MiB 上限。修改预览最多各 80 行删除和新增，最多 24 KiB。

### 读取与续页

`offset` 是从 1 开始的行号，默认 1。`limit` 是行数，默认且最多 2000，两个参数都接受正整数。`offset_bytes` 是从 0 开始的原始字节位置，与 `offset` 互斥。使用 `offset_bytes` 时，`page_only` 可省略或设为 `true`。正文移除文件头 BOM，将 CRLF 显示为 LF。

- **默认行页**。至多 8 MiB 的文件会从头扫描到 EOF，校验全部 UTF-8 字节，返回 `sha256`、`total_lines`、`offset` 和指定行的 `content`，并登记本会话的完整读证明。总行数等于 LF 数加一，空文件计一行，末尾换行后也计一行。正文以 LF 连接所选各行。有后续内容时，用 `next_offset` 续读整行，用 `next_offset_bytes` 从行内继续。
- **字节续页**。`page_only: true` 可按 `offset` 选起始行，也可用 `offset_bytes` 指定字节位置。结果包含 `page_only: true`、`sha256`、`content`、`next_offset_bytes` 和 `eof`，省略总行数。从 `offset_bytes: 0` 开始，逐页传回 `next_offset_bytes` 直到 `eof: true`。页面包含已消费的换行。游标落在文件末尾会返回空终页，超出文件或落在 BOM、UTF-8 字符、CRLF 内部会报错。
- **大文件**。超过 8 MiB 时自动使用字节续页格式，仍可直接传行号，例如 `{"path":"build.log","offset":50001,"limit":100}`。每页都流式计算原文件完整 SHA-256 并登记版本，读取期间检测到文件大小或修改时间变化会要求重读。写入和编辑仍有 8 MiB 限制。

每页的最终 JSON 最多 32 KiB，并受注册表输出上限约束。路径、转义和续读字段计入预算。预算无法容纳元数据或推进页游标时会报错。

### 工作区搜索

`path` 省略或为空串时从会话工作区开始。普通工作区可显式指定文件或目录的绝对路径，包括工作区外的起点。遍历按名称排序，深度优先。可跟随目标仍在允许范围内的目录符号链接和 Windows junction，跳过循环、文件链接和特殊文件。独立 worktree 仍受前述路径限制。

默认跳过 `.git`、`.cache` 和 `node_modules`。显式指定缓存或依赖目录可越过上层排除规则，目录内仍读取 `.gitignore`。`respect_gitignore: false` 关闭忽略规则和默认目录过滤，`.git/objects` 仍受保护。规则从搜索根开始逐层生效，目录进入后才加载该层 `.gitignore`。模式区分大小写，带首部或中部 `/` 时相对规则目录锚定，其余按文件名匹配，尾部 `/` 仅匹配目录。支持 `*`、`?`、`**`、字符类、`[!x]`、`\` 转义和 `!` 否定。同层最后匹配的规则生效，子层可覆盖祖先规则，被剪枝目录内的文件无法通过否定规则恢复。超 8 MiB、非 UTF-8、含 NUL、链接或不可读的规则文件整份跳过，畸形模式逐行跳过。每份坏规则文件计一次 `ignore_errors`。规则只读取 `.gitignore`，Git 索引、全局规则和 `.git/info/exclude` 不参与。

glob 的模式相对搜索起点匹配。起点是单个文件时，可用 `.` 或文件名匹配。例如对 `sub/found.txt` 使用 `found.txt`、`*.txt` 或 `**/found.txt` 都能命中，同一文件只返回一次。显式指定实际位于工作区外的单个文件时，搜索不加载其父目录的 `.gitignore`。

grep 对最多 8 MiB 的 UTF-8 文本按行匹配，含 NUL 的文件会跳过，每条正文预览保留以命中位置为中心的 2048 字节完整 UTF-8 窗口。`matches` 中普通工作区使用绝对路径，隔离 worktree 使用工作区相对路径。grep 在路径后附上行号与正文，格式为 `路径:行号:正文`，行号从 1 开始。零命中返回 `null`。

报告始终返回所有计数。`scanned_files` 统计通过过滤的普通文件，`skipped_ignored` 将每个剪枝目录计为一条，`skipped_non_regular` 统计无法跟随的链接和特殊文件，`skipped_unreadable` 统计取元数据、列目录或读正文失败的条目。`skipped_oversized` 和 `skipped_non_text` 分别统计 grep 跳过的超大文件与非文本文件。

`limit` 默认 200，接受 1–1000 的整数，越界回到默认。达到命中上限立即记录 `match_limit`，最多扫描 50,000 个文件，达到上限标记 `scan_limit_reached`，遇到下一个合格文件时停止并记录 `scan_limit`。跳过超大文件会标记 `file_size_limit_reached` 并记录 `file_size_limit`。最终 JSON 超过输出上限时从尾部减少命中，保留计数和已有原因，并记录 `output_limit`。`truncated` 表示 `truncation_reasons` 非空，结果完整时原因为 `[]`。零命中和正常截断均返回成功报告，参数、路径边界、工作区打开失败及取消走错误通道。

### 命令与网页

`shell` 在 Windows 优先用 pwsh，回退 powershell.exe，其他系统用 sh。标准输出和错误合并后首尾各保留 65,536 字节（64 KiB），JSON 转义后还受注册表上限约束。持久模式下，超出展示预算时会把完整输出写到系统临时目录，在 `output_file` 返回日志路径，写入失败时返回 `output_file_error`。日志可能包含敏感内容，请按需清理。`--ephemeral` 不写溢出日志。运行中最多每 250 毫秒发送一次有界进度，非零退出码作为结果返回，超时或取消时附加 `error`。

shell 的 `timeout_seconds` 只结束当次调用。整轮取消时，shell 在运行树共享的 3 秒宽限内尝试终止进程树、排空输出并回收进程。返回值会说明终止范围及清理失败原因。[取消和收尾](architecture.md#错误与取消)

网页请求超时 45 秒，搜索和提取响应上限分别为 2 和 4 MiB，提取正文最多 32000 字符。URL 必须是无 userinfo 的绝对 HTTP(S) 地址。HTTP 读取超限时，网页搜索会返回明确错误。`web_extract` 允许提取已读取的网页前缀，响应超限或正文被裁剪时返回 `truncated: true`。注册表还会单独限制最终结果的大小。

源码见[文件读取](../../internal/tools/read.go)、[文件修改](../../internal/tools/files.go)、[工作区搜索](../../internal/tools/search.go)、[忽略规则](../../internal/tools/gitignore.go)、[shell](../../internal/tools/shell.go)、[网页](../../internal/tools/web.go)、[网页搜索后端](../../internal/tools/web_helpers.go)和 [HTTP 请求](../../internal/tools/http.go)。

## 技能、问答与子任务

| 工具 | 参数 | 模式 / 注册条件 | 用途 |
| --- | --- | --- | --- |
| `skills_list` | 无 | 两者；skills 启用 | 列出技能 ID、描述和来源 |
| `skill_view` | `id`；（`file_path`） | 两者；skills 启用 | 读取[技能正文或目录内文件](skills.md) |
| `ask_user` | `question`（`options`、`multiple`） | 两者，Native 调用提供 `Ask` | 同步向用户提问，最多 12 个选项 |
| `task`（普通任务树） | 非空白 `prompt`（`profile_ref`、`kind`、`model`、`effort`、`task_id`、`independent`、`worktree`） | 两者，需启用 task 且当前节点有 `Task` 权限 | 分派子任务，支持新建和续接，未指定模板和角色时默认 `kind=general` |
| `list_models` | （`profile_ref`、`kind`、`worktree`、`offset`） | 两者，宿主分派普通子任务须有 `Task` 权限及目录回调 | 只读查询新子任务可选择的模型与推理档位 |
| `recall_context` | 单个 `ref` 或 `run_id`、`path`、`keyword` 至少一项，筛选时可带 `offset` | 两者，仅获准的普通主 Agent | [只读查回](#查回共享资料)同一对话的历史摘录 |
| `task_notebook` | `action` 和[对应参数](#任务记录) | 两者，仅获准的主 Agent 和星链恒星，独立于普通分派权 | 读取本会话记录，更新自己的计划、笔记和重要数据 |
| `generate_image` | 非空白 `prompt`（`use_attachment`） | 两者，仅[符合条件的普通根轮](#按需绘图)，独立于 `Task` | 按需请求一张图片 |
| `task`（工作流恒星） | `action` 和[对应参数](#工作流监督) | 两者，需宿主分派能力及 `Task` 权限 | 按冻结图监督执行，每次一个动作 |

`ask_user` 是经 `Registry.Execute` 执行的只读工具。持久 Core 和临时 TUI 的内存 Core 为原生 Agent 的主任务和子任务分别绑定 `Ask` 回调，每次执行独立生效，临时 CLI 默认关闭该工具。Codex 和 Claude 的原生提问也按每次执行独立绑定回调。问题用发起节点及其完整 `lineage` 登记到人工交互账本，发起提问的任务让槽后等待应答。[Core 人工交互](architecture.md#core-人工交互) · [Native 问答装配](../../internal/agent/features.go) · [临时 Core](../../internal/core/ephemeral.go)

Native `ask_user` 的 `question` 须含非空白正文，最多 4 KiB。`options` 可省略，接受至多 12 个非 `null` 字符串，每项最多 512 字节。`multiple` 默认 `false`。有选项时也可输入自由文本。单选提交选项标签，多选按原选项顺序用 `"; "` 拼接。Core 将非空且最多 8 KiB 的 UTF-8 `answer` 原样交给发起调用。[题面与答复校验](../../internal/core/interaction.go)

在 TUI 普通对话中按 `F6` 查看主任务和子任务的待审批、待回答卡片及发起来源。用 `←` / `→` 切卡，`↑` / `↓` 选择决定、选项或手输答案行，空格勾选多选项。按 `Enter` 提交单题答案或审批决定。结果未知时，原卡按 `Ctrl+R` 查回执，卡片已消失可用 [`F9` 核实](usage.md#运行控制与回执)。官方多题请求用 `Ctrl+P` / `Ctrl+N` 切题，末题按 `Enter` 整组提交。在[星链执行图](usage.md#介入与恢复)按 `F6` 后用 `Tab` 切卡，先核对待项和版本，再确认提交。从会话列表打开星链且已获 `workflows` 权限时，`F6` 也会进入同一核对页。Esc 收起面板，持久 TUI 断开后可从另一客户端应答同一待处理项。让槽等待及重新获槽前只暂停发起方本次执行的有效计时，墙钟截止继续计时。[TUI 快捷键](usage.md#快捷键与命令) · [卡片按键](../../internal/tui/core_interaction_keys.go)

### 任务记录

[桌面任务记录](installation.md#查看任务记录)和模型工具按同一会话、当前接收者和可见范围读取。Native 通过注册表执行 `task_notebook`，Codex 使用同名动态工具，Claude Code 使用 `mcp__starscode__task_notebook`。普通主 Agent（含角色模板）和星链恒星可在新建后端会话时登记。续接沿用原登记并复核权限。子任务、行星、独立选模、压缩和绘图调用没有这个工具。ACP 和 Antigravity CLI 不提供此工具。

每次只传当前动作需要的字段。**`offset` 和 `expected_version` 用非负整数，`attempt_no` 用正整数**，例如 `{"action":"read","section":"progress","offset":0}`。只有 `ack_requirements` 的 `through_seq` 用正十进制字符串，例如 `"42"`。任务记录操作不带工作流的 `state_seq`。

| `action` | 参数和用途 |
| --- | --- |
| `read` | 指定 `section` 为 `overview`、`requirements`、`progress`、`plan`、`notes` 或 `data`。从 `offset=0` 开始，按返回的 `next_offset` 续读。偏移按可见分片计，一条记录可能跨页。 |
| `write` | 用 `text` 整体替换当前接收者自己的 `plan`、`notes` 或 `data` 分区。须传 `section` 和 `expected_version`，首次版本为 0。正文非空白，最多 8 KiB（UTF-8）。版本冲突时先重读。 |
| `ack_requirements` | 仅恒星。按顺序读完并处理[补充要求](installation.md#给星链补充要求)后，以十进制字符串 `through_seq` 指明最后一条已处理的补充。 |
| `read_artifact` | 仅获准的恒星，可读本树内允许共享的行星文本和自己发布的[内联任务摘要](#工作流监督)。复制成功步骤的 `read_artifact` 数组中的单个对象，或按 `state.artifacts` 的 `delivery` 选取可读版本，原样复制 `node_id`、`attempt_no`、`port_id` 和 `sha256`。从 `offset=0` 开始，用返回的 `next_offset` 按 UTF-8 字节续页。不能读取路径或媒体。 |

单次工具结果连同 JSON 封装最多 10,000 字节。写入只更新私有会话数据，不修改项目文件，也不能改写用户要求、Core 记录或权限。模型给计划标记进度不会推进工作流。工具回显不公开参数和正文。[工具协议](../../internal/driver/notebook.go) · [读取与写入](../../internal/core/notebook.go) · [可见范围](database.md#任务记录与可见范围)

**读写失败时**，工具会在权限和记录足以确认原因时提示下一步。版本冲突先重读对应分区，不能直接覆盖。补充尚未连续读完时，从 `requirements` 首页按序读取并处理，摘要不算签收。产物返工后要重查生产尝试，即使 `sha256` 没变也不能沿用旧的 `attempt_no`。无法核实、未授权或涉及敏感内容时，仍只返回 `task_notebook_failed`。关闭行星共享后，获准的普通笔记读写仍可用。[产物读取](../../internal/core/workflow_result.go)

在 `plan` 分区里，每行可用 `[ ]`、`[/]`、`[x]`、`[?]` 加空格和任务说明，分别表示待办、进行中、已完成、待核验。桌面会按这些标记显示清单。例如 `[?] 验证导出失败后能否重试`。

### 查回共享资料

在普通对话中，可以请主 Agent “查一下先前关于 CSV 状态筛选的决定”。它能从同一工作区、同一棵树已结束的轮次查回获准片段，包括早于最近 16 轮、因预算省略或只收到过摘要的资料。也可由你在[桌面](installation.md#管理共享资料)或 [TUI](usage.md#终端交接与共享资料) 手动选入。

**注册与权限。** 仅 Native、Codex、Claude Code 的无模板普通根在新建后端会话时，按连接协商、已核实的身份和实际能力登记。Native 按 `ReadOnly` 和 `RootOnly` 注册，经 `Registry.Execute` 执行。Codex 使用动态工具，Claude 使用 `mcp__starscode__recall_context`，仍须遵守当次审批。查回独立于 `Task`，不创建子任务、不让出执行槽。子节点、冻结角色、群星、强制绘图、ACP 和 Antigravity CLI 都不提供此工具。

普通续聊、Native 内部换模和交接恢复保留原引用的注册集。换客户端不能补登记，已登记却缺少[共享授权](architecture.md#轮次交接请求)时拒绝续接。每次读取和确认回执都重新检查主任务的本次执行、目标绑定、租约、规则与交接签收、权限、预算、取消和截止。模型不能指定其他树或接手方、读取实时文件、修改资料、选回排除项或授权操作。

| 查询方式 | 示例与限制 |
| --- | --- |
| 精确片段 | `{"ref":"125:142:1"}`。单传“来源序号:版本序号:片号”，不带分页或其他条件。 |
| 筛选 | `{"keyword":"状态筛选","offset":0}`。`run_id` 是 32 位小写十六进制轮次 ID。`path` 精确匹配保存的工作区相对路径，用 `/`，最多 1024 字节。`keyword` 是片内不区分大小写的子串，最多 256 个 UTF-8 字节。组合条件须同时满足。 |
| 续页 | 返回 `items`，每项含 `ref`、`run_id`、`kind`、可选 `path` 和带引用标记的 `excerpt`。有 `next_offset` 时保留筛选条件，将该值作为下一次的非负整数 `offset`。 |

每轮最多 32 次查询，空页也计入。按来源序号、片号升序，每页最多 8 片，原摘录每片最多 4 KiB。`excerpt` 的引用提示按[本轮语言](skills.md#自带提示词的语言)生成，资料原文不翻译。整页 JSON 最多 10,000 字节，含提示、转义和分页字段。超限将整片移到下一页，单片编码仍放不下则报错。有效但已过期、不可见或不存在的编号均返回 `{"items":[]}`。

`offset` 只计算符合条件且当前可见的片段。同一轮按原条件连续翻页时，Core 从上一页未返回的首个匹配片段继续检查。跳页或改变条件会重新计数。桌面和 TUI 的共享资料列表使用独立游标，资料发生更正、排除或撤回后须从第一页重新读取。

即使界面只显示回复开头，Core 也会按顺序合并已提交的主回复片段，检查全文后才提供摘录。全文超过 5 MiB 时跳过这条回复。[分页与筛选](../../internal/core/shared_scan.go) · [全文检查](../../internal/core/shared_context.go)

**先筛选再匹配。** 先剔除无权、已撤回、整条对话或当前目标已排除的资料，复查全文和关联输入后才匹配路径和关键词。比如无分派权限时查不到子任务。工具证据仅限可核实的状态和短字段，不能据此还原完整命令、文件或工具回包。`kind` 说明原始来源。即使用户更正了摘录或确认了决定，查回结果仍保留原类型，且不会单独标记这两种操作。需要区分时，可在[交接预览](installation.md#预览与确认交接)中查看带标签的片段。摘录只供参考。查询参数和结果不进入公开历史、诊断或下一次选材。只有[精确回执](database.md#共享资料与查回记录)才能把查回的原片记为目标已知。

[工具参数](../../internal/driver/recall.go) · [Native 注册](../../internal/agent/features.go) · [Core 读取](../../internal/core/recall.go) · [Codex 回显](../../internal/driver/codex/events.go) · [Claude 回显](../../internal/driver/claude/projection.go)

### 普通任务分派

普通 Native、Codex、Claude Code 调用会收到本次身份、实际后端、完整模型引用、职责、生效模式及可用工具说明。主 Agent 决定自行完成或分工、核实并汇总结果。子代理只处理受托工作并向父节点报告。未获授权时，说明中会明确禁止分派子任务。ACP 和 Antigravity CLI 不注入这组说明。工作流恒星用[图监督动作](#工作流监督)推进，也可使用已注册的[任务记录](#任务记录)，工作流行星不能再分派。[身份与工具说明](../../internal/driver/host_tools.go)

普通任务树中的 Native、Codex、Claude Code 和符合条件的通用 ACP 父节点使用同一组 `task` 参数。根深度为 0，`chat.task.max_depth` 默认 2，允许两级子任务，设为 1 仅主任务可分派子任务，设为 0 禁止分派。有效权限含 `Task` 且深度低于上限的子节点可继续分派子任务。Core 先提交准入，再在子节点获槽并绑定工作区后打开 Native 私有会话、Codex 官方线程、Claude 官方会话或通用 ACP 会话。TUI 按 `F5` 可查看多级任务树，按子任务短 ID 找到节点，选中后可核对完整 ID。普通对话中按 [`C` 核对取消范围](usage.md#任务树与应答)，确认后取消本次子任务执行及活动后代。[Core 任务树准入](architecture.md#core-任务树准入) · [Native 子会话](../../internal/agent/feature_task.go)

`task`、`list_models` 和外部助手的 `task_batch` 需要后端支持由宿主分派子任务、启用子任务、当前权限含 `Task`，还须有实际注册与对应的宿主回调。官方会话按[原会话的注册集](database.md#轮次绑定与规则记录)续接。每次使用工具时重新核对发起方的本次执行与权限。提示文本、历史记录和目录本身不能授权。

**先看角色目录**。优先从[当轮目录](../../internal/core/task_directory.go)里选合适的行星，复制完整 `profile_ref={scope,profile_id,revision}`。Core 不会按职责名猜模板。没有合适行星时可用普通任务。行星列表为空也可以有可选模型。

目录 JSON 序列化后最多 32 KiB（含转义、字段名和截断标记），最多列出 128 个职责（含内置项）和 64 个行星。超限只移除整项，扫描提前停止或内容未列全时标记 `truncated`。Native 宿主工具的 `kind` 选项沿用当轮目录中的职责。职责和 `profile_id` 按[原文](configuration.md#名称与标识)传入，保留空格和斜线。

Core 按 ID 升序检查全局、工作区和项目合并后的前 200 个 ID，只列出在任务树所属工作区生效、支持文本输入输出且符合父任务本次执行的约束的行星。每项显示完整引用、职责、生效模式和目录策略。目录不含模板正文、路径或凭据。[目录格式](../../internal/driver/task_directory.go) · [投递方式](skills.md#运行规则)

新建子任务时可显式传入全局、工作区或项目层的有效行星引用，包括因目录截断未展示的行星。分派时 Core 重新核验父任务的本次执行、作用域、ID 和版本。项目覆盖同 ID 的角色后，被遮蔽的版本不可用。模板已改版时，旧引用会被拒绝。原父节点仍可按 `task_id` 续接已冻结的版本。

使用模板时传 `prompt` 和完整 `profile_ref`，不要传 `kind`、`effort` 或 `worktree`。分派普通子任务时，父模型可用 `list_models({profile_ref,offset?})` 查该行星的候选，按 `next_offset` 续页，不混用职责或目录条件。核对模式、权限和能力后，在首次 `task` 中同时给出 `profile_ref` 和精确的 `model`，也可省略 `model` 接受合规预选项。主模型直接分派，不另发选模请求。

分派普通子任务时，可为固定绑定的行星显式指定合规模型，原模板保持不变。工作流行星仍按冻结图处理。模板过期、被遮蔽或角色候选已耗尽时，不能绕过模板改派默认模型。仅新节点首次执行会按[候选策略](configuration.md#新建与编辑角色)选择备用项。已有输出或工具效果、结果不明时不会重发。[参数解析](../../internal/driver/task.go) · [模板准入](../../internal/core/profile_child.go)

**再查模型目录**。无合适模板时，用 `list_models({kind?,worktree?,offset?})` 查询，默认值依次为 `general`、`false`、`0`。例如要为只读分析选模型，先传 `{"kind":"explore"}`。结果的 `models` 按完整引用排序，每项只含 `model`、`driver` 和 `efforts`。[每页最多 64 项](../../internal/core/task_models.go)，整页 JSON [最多 24 KiB](../../internal/driver/task.go)，按整项截取。若有 `next_offset`，下次保持相同职责和目录条件，将它传给 `offset`。

[只读目录](../../internal/core/task_models.go)只取本轮快照中明确配置的引用，包括主模型、用途绑定和目录条目。空表透传、离线建议和账号发现都不能扩大范围。当前已知不可用或可能泄露敏感信息的条目会被过滤。普通无模板目录不读取凭据或探测程序、Git、网络。行星目录还会核对模板和本机程序可用性。两种查询都不启动模型、不新建节点或占用子任务槽。返回值不含服务地址、路径、规则正文或原始错误。

目录和实际分派共用[准入检查](../../internal/core/profile_child.go)，包括父级权限、职责与 Web 开关、树深与节点数、预算、后端能否作为子节点、严格只读、持久化、审批通道及隔离限制。实际分派时会再次核对并检查运行环境。列出模型不保证账号可用。

父任务要求[按需审批](configuration.md#官方连接权限)时，官方后代同样受限。首次按审批模式准入的官方子任务续接时仍使用审批模式。原生 Agent（Native）子任务受父级权限和工具规则约束。已有的 Plan 模式保持只读，其他模式在有人工交互通道时按 Work 执行。工作区内的普通写入不一定需要审批。默认情况下，写入工作区外的文件须获得同意，拒绝或取消待审批的子任务后，该次审批失效。没有交互通道时拒绝非 Plan 子任务。通用 ACP 不能落实强制按需审批，不会列入候选。角色候选和群星行星同样受限。[原生子任务审批](../../internal/core/interaction.go) · [续接限制](../../internal/core/session_binding.go)

**新建普通子任务**。传 `prompt`，按需指定 `kind`、`model`、`effort`、`worktree` 和 `independent`。例如当目录确实列出该模型和档位时，才可提交 `{"prompt":"只读检查配置加载","kind":"explore","model":"router/vendor/chat","effort":"high"}`。未显式选模时，新建的普通子任务和使用默认绑定的行星优先采用本轮的“临时子任务模型”（`subagent_model`），未设置时按原用途或角色选择。固定绑定、原任务续接和工作流不套用该临时默认值。显式模型必须精确命中同一条件下的目录，显式强度必须属于该项的 `efforts`。空列表只能继承，省略强度用目标偏好或后端默认。不要发送空值、`null`、重复或未知字段，也不要自行指定 Driver。

`worktree` 是可选布尔值。未选模板的新子任务省略或传 `false` 时继承父任务的实际目录。具有“分派子任务”权限的父节点可传 `true`，为 Native 子节点向持久化 Core 申请同级 worktree。首次分配要求父任务有 `Task` 且子节点的有效权限含 `FileWrite`。Native 的 `plan` 模式和 `explore` 角色可共享已有目录。隔离目录禁止嵌套申请，禁用 Shell 和 MCP。Codex、Claude 和通用 ACP 子节点要求使用非隔离工作区。`--ephemeral` 对 `true` 返回 `worktree_requires_persistent_host`。续接时省略 `worktree` 沿用已绑定工作区，显式传入该字段返回 `worktree_binding_mismatch`。[Core 同级 worktree](architecture.md#core-同级-worktree)

新子任务的 `kind` 可选 `general`、`explore` 或 `roles` 配置的自定义角色。`web` 的创建和续接均要求启用 web。`model` 使用完整 `provider/model` 引用，Core 按首个 `/` 前的实例选择 Driver。子任务权限受父轮和角色约束，`explore` 始终只读。[模型默认值与任务角色](configuration.md#模型角色) · [子节点模型选择](architecture.md#core-任务树准入)

**续接原任务**。原父节点用完整 `task_id` 和新的 `prompt` 续接同一任务树中没有活动执行的子节点。子任务 ID 不变，准入后会有新的执行号。禁止再传 `profile_ref`、`kind`、`model`、`effort` 或 `worktree`。沿用已生效的模型、强度、职责、模板与目录，权限不能超出首次准入和当前祖先上限。节点数已满仍能续接原节点。Codex 和 Claude Code 继续使用原官方 UUID。通用 ACP 还须能通过原生恢复方式续接已绑定的会话。[续接准入](../../internal/core/tree_tasks.go) · [Codex 线程续接](architecture.md#codex-宿主子任务) · [Claude 宿主子任务](architecture.md#claude-宿主子任务)

**启动前失败**时，父模型收到受限错误码，例如 `runtime_directory_error` 或 `official_permission_unavailable`，可在[任务历史](installation.md#逐级查看任务历史)核对。官方子任务首次启动未确认后端会话时，`task_id` 仅供查历史，续接返回 `task_not_resumable`。已经启动过的任务恢复失败时保留原绑定。请先核实本次执行，不要猜测 UUID 或自动重投。[回包处理](../../internal/driver/task.go)

子任务共享根轮的预算。Core 下每次执行还受本节点及祖先链的有效预算约束。Core 若已为节点记录首次显式绝对截止，续接也须遵守该截止。`task` 的外层超时只约束这次工具调用。[预算计量](../../internal/agent/budget.go) · [截止记录](../../internal/core/tree_tasks.go)

子任务同步返回 `result`、获准后的 `task_id` 和可选 `error`，子会话消息独立保存。宿主回执按最后实际准入的尝试给出 `model`、`driver` 和已记录的 `effort`，包含角色候选切换后的选择。空强度表示未向后端指定档位。该记录不依赖子任务自述，也不能证明官方程序内部未回退。[普通子任务结果](../../internal/driver/task_projection.go)的正文最多 24 KiB，按完整 UTF-8 字符截断。Native 用截断前的正文和安全错误计算摘要。已确认绑定 worktree 的子任务还返回 `worktree_key` 和 `base_commit`，可在 `<config>/platform/v2/worktrees/<worktree_key>` 找到成果。Codex 将这些字段编码为单个 `inputText` JSON 结果，以 `success` 表示工具是否成功。Claude 将同组字段编码为 `mcp__starscode__task` 的文本 JSON 结果，以 `isError` 标识失败。通用 ACP 在 MCP 的文本内容中返回 JSON，以外层 `isError` 标识失败。[Codex 工具结果](../../internal/driver/codex/tasks.go) · [Claude 工具结果](../../internal/driver/claude/tasks.go) · [ACP 工具结果](../../internal/driver/acp/mcp.go)

宿主完成子任务和父模型收到结果是两件事。如果回包时连接中断，子任务可能已经写入文件。请按原任务 ID 核对任务历史、产物和文件差异。宿主不会因为这次回包失败就重新分派子任务。外部程序自行调用的工具还须核对该程序的执行记录。

Codex 子任务的 `result` 不含标为 `commentary` 的进度或交互问题。普通回复可以包含多条消息，消息间空一行。要作为[共享资料](database.md#共享资料与查回记录)的可信子任务终答，最后一条消息还须在完成时明确标为 `final_answer`，且本次执行成功。缺少该标记时，普通回复仍能交给父任务。[消息归类](../../internal/driver/codex/events.go) · [终答确认](../../internal/driver/codex/turn.go)

**并行分派**。只有目标互不依赖、修改范围不重叠时，才给新建的 `task` 设置 `independent=true`。例如两个子任务可以分别排查前端和后端，复核修复结果的任务则要等修复完成。Core 让同一批子任务共享全局执行槽，按就绪顺序调度。`chat.task.max_concurrency` 默认 4，设为 1 时依次执行。每项单独核对权限、预算和截止时间，整批结算且父任务重新获槽后再交付结果。[执行槽与取消](architecture.md#core-执行槽调度)

- Native 将同一组工具调用中连续的独立任务合批，按声明顺序保存结果。取消后先保存已完成的真实结果，再为确定未执行的项补写 `not_executed`。收尾补写和文件会话 `io.lock` 等待使用运行树的截止时间。[Native 工具执行](../../internal/agent/execution.go)
- Codex、Claude Code 和获准的通用 ACP 对普通 `task` 只合并同一次父任务执行中，在队首已经连续到达的独立新任务。第一项立即分派，迟到的请求留到下一批。续接、未声明独立的任务、审批、提问及其他工具都会隔开批次。即使每项都标了独立，若后端逐条等待回包，仍会逐项执行。结果按请求原序返回。

**一次分派多个新任务**。新建的普通 Codex、Claude Code 和获准的通用 ACP 会话有分派权限时，可用 `task_batch` 一次提交 2 至 8 项。Claude 的全名为 `mcp__starscode__task_batch`。旧会话切回后仍用原工具。Native 沿用连续 `task` 合批。群星、Kimi Code 和 Antigravity CLI 不提供这个工具。

```json
{"tasks":[{"prompt":"检查前端请求字段","kind":"explore","independent":true},{"prompt":"检查后端接收字段","kind":"explore","independent":true}]}
```

每项都须提供非空白 `prompt` 和 `independent: true`，其余参数沿用普通新建任务。仅用于互不依赖、修改范围不重叠的任务，不能把写操作说成只读。任何一项含 `task_id`、嵌套批量、工作流动作或其他非法参数，都会在审批和执行前拒绝整单。[参数与回包](../../internal/driver/task_batch.go)

需要审批时按原序逐项决定。拒绝一项不会放行或取消其他项。通过结构检查后，每项仍单独核验角色、模型、权限和预算。用户取消某个子任务只影响该子树。通用 ACP 仍无法强制按需审批。

回包中的 `results` 按输入顺序排列，`index` 从 0 开始。逐项查看 `status`（`completed`、`failed`、`cancelled`、`denied`）、`result`、错误码和已分配的任务回执。外层成功只表示返回了整组结果。向父任务回包时，超过工具调用时限的项保留原索引和已分配的任务回执，正文为空，错误码为 `deadline_exceeded`。调用仍在时限内时，子任务耗尽自身预算会单独报告 `task_budget_exceeded`。任务树仍显示实际终态。每项正文最多 24 KiB，整包转义后超出帧预算时会进一步缩短正文，用 `truncated: true` 标明，保留索引、回执和状态。不要自动重发。

直接嵌入 Native Engine 且未连接宿主时，只能运行本地叶子任务，最多同时执行两个独立任务。此路径不提供宿主模型目录、角色模板、跨后端或独立工作树，也不用于绕过 Core 拒绝。[原生分派](../../internal/agent/feature_task.go) · [工具装配](../../internal/agent/features.go)

### 按需绘图

普通根轮在已协商 `media` 组的连接上启动，并通过[模型和角色检查](installation.md#绘图预览与另存)后，Native、Codex、Claude Code 的主模型可以调用 `generate_image({prompt,use_attachment?})`。只有 Native 可自绘。专用目标优先，未设置时才检查会话模型本身。普通子任务、ACP、Antigravity CLI 和群星工作流不提供这个工具。行星的图片产物按冻结图的端口单独执行。

在持久 TUI 中，[普通对话媒体](usage.md#普通对话媒体)按需单独协商 `media`。附图或申请回放视频也会申请这组权限。`D` 关闭不能单独禁止绘图，但新视频或需回放视频的轮次不会绘图。

- `prompt` 是独立的绘图指令，须为非空白 UTF-8，最多 8 KiB。内嵌图片、音频或视频的 data URL 会被拒绝，Native 会在保存工具调用前清除无效参数和相应的回放数据。`use_attachment` 默认 `false`，为 `true` 时本轮必须恰有一张已获准的用户图片，多图不会自动选择其中一张，且目标须支持识图。工具没有模型、路径、URL 或媒体 ID 参数，不能取用历史和交接源附件。
- 聊天请求本身不强制出图。工具发出实际请求前核实主任务的本次执行、规则和交接回执、预算与取消状态，并占用本轮唯一一次机会。失败、超时、限流和结果未知均不自动重试或改投。请求可能另行计费。
- 工具只返回状态。成功提交后才能[预览与另存](installation.md#绘图预览与另存)。绘图不授予文件写入、MCP、任务分派或媒体导出权限。[工具参数](../../internal/driver/image.go) · [生成请求](../../internal/core/drawing.go) · [目标选择](../../internal/core/drawing_binding.go)

## 工作流监督

[工作流](architecture.md#工作流运行与控制)中只有恒星能委派。[Native 注册表](../../internal/agent/feature_task.go)和 [Codex 动态工具](../../internal/driver/codex/tasks.go)提供 `task`，[Claude SDK MCP](../../internal/driver/claude/mcp.go) 提供 `mcp__starscode__task`。三者共用同一套[动作参数](../../internal/driver/workflow_task.go)。每次只提交一个动作，不能混用普通子任务参数。

**先查询，再按允许的动作推进。** 首次查询只传 `{"action":"state"}`，查询和翻页都不带 `state_seq`。其他动作都要带最新的 `state_seq`。它和 `review_seq`、`requirement_seq` 都是正十进制字符串，例如 `"42"`，不能填数字或自行递增。翻页时序号变化，回到首页重新读取。旧任务续接沿用启动时注册的工具，不增加 `brief`、`checks`、`ask` 或 `request_decision`。

**权限边界。** 新星链中，宿主对 Native 恒星隐藏并拒绝直接调用 `write`、`edit`、`shell` 和 MCP。只读工具、任务记录和图内委派仍按权限开放，原图行星继续按原授权及审批执行。Codex 和 Claude 恒星仍可选择，它们可能通过官方程序直接写入工作区，启动前请核对风险和授予的权限。[Native 工具权限](../../internal/agent/loop.go)

恒星每轮开始、查询普通状态或收到动作结果时，都能查看[本轮可用范围](../../internal/core/workflow_state_page.go)。

- `available_actions` 列出整张图当前允许的 `task` 动作，`next_action` 提示下一步。可选节点、回边和产物按页列出。例如第一页没有 `ready` 节点，但仍可 `step` 时，请继续翻页。
- `access` 区分两个工具的使用权限、审批要求、启动时的行星共享选择和接收者是否匹配。状态、引用和审批提示都不能代替获准读取。
- `artifacts` 的 `valid` 只表示该版本在图中有效。查阅权限看 `delivery`，与压缩后任务记录使用同一判据。`reference_only` 仅供引用，`readable` 可申请读取，`partial` 的 `offset` 是从头连续签收的字节数，可从该处续读。`delivered` 表示驱动已确认收到该版本全文。工具要求审批时仍须获准，拒绝后停止。
- `usage` 说明适用字段，方括号表示可选。`example` 只使用当页已知的值。参数不合要求时，三种驱动保留原错误码，并在能安全定位时说明需要更正的字段。宿主不会自动修改参数或重发。[动作校验与提示](../../internal/driver/action_args.go)
- `next_action=end_turn_and_wait_for_user` 时结束本轮等待用户处理。`complete_requested=true` 且 `next_action=final_answer` 时停止调用工具，给出最终答复。只有恒星正常结束后才能确认完成。

| `action` | 参数与效果 |
| --- | --- |
| `state` | 读取就绪节点、可选回边、产物引用、剩余额度和未满足项。将 `next_after_id` 原样填入下一页的 `after_id`。只有在查询已就绪且标记 `auto_model` 的行星候选模型时才加 `node_id`，翻页时保留它。 |
| `seed` | 恒星仅在 `can_seed=true` 时逐页读齐 `seed_outputs`，一次发布全部 `outputs`，每个声明端口恰好一次。发布前失败可由用户手动继续，发布成功后续轮沿用原产物。图片或视频端口只填 `port_id`、`type_id` 和 `modality`，宿主绑定启动时指定的原件。 |
| `step` | 用 `node_id` 推进 `ready` 中的行星或人工门。例如 `{"action":"step","state_seq":"42","node_id":"draft","brief":"核对错误示例"}`。可选的 `brief` 仅供本次行星参考，须非空白且不超过 8 KiB，不得用于人工门。宿主在准入后将它标为恒星建议，不代表用户指令、审查意见或新增权限。仅上述自动行星首次分派可带候选中的完整 `model`，省略则采用合规预选项。有启动权限方案时只能用已核准的模型。固定节点、人工门、有人工换模决定的节点和续接都不能带 `model`。续接行星也可用已绑定的 `task_id`，同时给出两个 ID 时必须匹配。 |
| `rework` | 从 `reworks` 选一条指向责任节点的回边，原样复制 `edge_id` 和当前 `review_seq`。同一次退回只能处理一次。新星链还须有回边次数及足够完成返工路线和剩余必经行星的总额度。 |
| `ask` | 先核对现有证据。仍有缺口时，用 `node_id`、正整数 `attempt_no`、`port_id` 和 `question` 对已完整交付的当前版本只读补查。须允许共享、能保证只读且有剩余额度。额外调用可能收费，答复不替换产物。拒绝、超时或结果未知时不自动重发。 |
| `request_decision` | 修改没有合法路线时，填写问题 `issue`、依据 `basis` 和拟改范围 `scope`，提交后结束本轮等待用户决定。任务记录的进度页显示私有请求和额外费用提示。继续不会新增权限。 |
| `complete` | 仅在 `can_complete=true` 时申请完成，可附逐项核对的 `checks`。所有终点、必经节点及其阶段和产物前置都须有效，且没有仍在执行的子任务、待答门或尚未确认处理的补充要求。获准后即使恒星仍为 `running`，也应停止调用工具，提交最终答复并说明局限。恒星正常结束本轮后，星链才算完成。 |

`checks` 如填写须为非空数组，每项用 `requirement_seq` 指向首轮启动或某条已提交补充的真实序号，同一要求只能出现一次。`verdict` 可取 `verified`、`failed` 或 `unverified`，可附核对依据 `basis` 和当前证据 `evidence_ref`（`node_id`、正整数 `attempt_no`、`port_id`）。标为 `verified` 必须同时提供两者。模型自述、送达或补查答复本身都不能证明通过。明确失败保留为失败，遗漏项记为未核实。开启严格验收后，用户明确接受的缺口仍保留缺口标记。`question`、`issue`、`basis` 和 `scope` 须为非空白短文，每项最多 1536 个 UTF-8 字节。

**只读补查。** 例如 `{"action":"ask","state_seq":"57","node_id":"draft","attempt_no":1,"port_id":"article","question":"哪一句支持这个结论？"}`。每次交付的每个端口最多补查一次。仅实际交付该文本的 Native 模型可接收问题。Core 单独发送问题和该端口已签收的内联全文，不携带工具、会话历史、简报、路径文件或其他端口。模型不能通过补查执行操作。

有新的用户补充时，恒星先从 `requirements` 首页连续读完待处理的内容，再判断是否需要补查。摘要或不连续的页面不能代替签收。Core 在补查发送前预扣一次总额度，为确认补充、必经步骤及 Native 收尾保留轮次。预算不足、连接改变或不能强制只读时保留证据缺口。

单次补查最多输出 1,024 token，模型有效上限更低时按较低值执行。等待时间最多 90 秒，同时不超过任务剩余时间的一半和工具截止时间。问题与答复编码为 JSON 后共用 8 KiB 的私有记录空间。超时或超出记录上限时，已发出的调用仍计入预算，原交付保持有效。这些限制只适用于补查。

`task` 或 `task_notebook` 要求逐次审批时，须另外确认本次补查的接收模型、版本、问题和费用风险，随后按读取权限查阅答复。允许自动交付且回包容得下时，`ask` 直接附上 `followup`。答复也可在任务记录的 `progress` 查阅。只保留当前仍获准的版本，原样照抄行星答复不能作为独立核实依据。[补查和计量](../../internal/core/workflow_ask.go) · [按版本恢复](../../internal/core/notebook_followup.go)

遇到 `write_unconfirmed` 时保留原请求并说明已知执行情况，结束本轮等待用户逐项核对。禁止自行重试、改投或用返工覆盖该次尝试。用户通过[当前待项与状态序号](architecture.md#挂起决策与失租裁决)作正式决定。聊天补充、查看进度和普通审批均不能消费待项。

**动作失败时**先核对最新状态、已产生的影响和剩余次数。参数或版本有误时先更正，节点尚未就绪时先处理前置条件。收到 `blocked` 时向用户说明原因和 `human_actions` 列出的可选操作，结束本轮等待处理。不要在条件未变时重复提交同一个动作。

**如何判断行星输出被截断？** Native 行星的末次模型调用明确报告[截断](provider-protocols.md#完成终态与工具派发)，且该次失败已记录时，恒星可在这次 `step` 结果中看到 `output_truncated`，并从 `supervision` 获知原因和请求输出预算。授权范围内，状态页节点的 `planet_failure` 只显示与当前尝试匹配的已提交详情。若 `check_tool_effects` 为真，先核实此前工具操作的实际影响。输出和推理 Token 数只列这次响应实际报告的项目，明确上报的零保留为 0，缺报的项目不估算。推理数不与输出数相加。请求预算不能用来推断服务端上限。[截断提示](../../internal/core/workflow_supervisor.go) · [桌面排查](installation.md#查看工作流进度)

恒星应向用户说明已知数值和未完成项。仅当节点仍在 `ready`、剩余次数允许且能精简交付时，才可再次 `step`。同一轮中，若同一行星上次因截断失败，输入版本、补充要求和返工状态均未变化，且没有一次性输入，下一次获准尝试可收到精简交付的提醒。提示不附带截断正文。换轮或重启后仍可按权限查看匹配的失败记录，不会据此自动重试。[行星重试](../../internal/core/workflow_planet.go)

Core 在树锁内核对根租约、图版本、唯一委派边、全部 `precedes` 前置和 `artifact` 输入。驱动须明确支持相应的[工作流角色](architecture.md#core-driver-注册与能力)。恒星还须具备 `HostTasks` 和 `Task`，行星须满足 `CanBeChild`、角色与祖先权限上限、深度、节点数、worktree 和执行预算。行星没有 `Task` 权限。续接沿用原父节点、角色、模型和目录绑定，错绑时拒绝。恒星收到更新的状态页。审批详情和行星的完整答复不随工具结果返回。授权后，成功的 `step` 可另带本次简报和内联文本产物。[行星模型分页](../../internal/core/workflow_state_page.go) · [监督分派](../../internal/core/workflow_supervisor.go) · [行星准入](../../internal/core/workflow_planet.go) · [权限收窄](../../internal/core/profile_child.go)

**任务摘要。** 委派本身不传正文。[快捷连线](configuration.md#快捷连线)用独立的产物边把恒星的 `task_summary` 送到相连行星。仅对这一精确声明，监督指令要求模型用非空白 `text` 概括本次目标、约束和交付要求，禁止转发完整历史。**非空要求只写在模型指令里。** Core 对该端口沿用普通文本规则，仍允许空内容或相对文件 `path`。行星只读本次准入锁定的输入版本。[监督指令](../../internal/driver/workflow_task.go) · [行星输入](../../internal/core/workflow_planet.go)

**查回自己的摘要。** 当 `artifacts` 中 `node_id` 等于 `star_id`、端口和类型均为 `task_summary`、模态为 `text` 且 `delivery=readable` 时，原恒星可通过 `task_notebook` 的 `read_artifact` 按需查阅。关闭行星共享也可用。续轮要复制产物的实际发布尝试号，不能用恒星当前尝试号替换。版本不符时重查 `state`。由 `path` 交付或没有来源记录时，改读 `requirements` 核对用户原要求，不要重复 `seed`。[自读校验](../../internal/core/workflow_task_summary.go)

摘要不会随步骤自动附送。即使恒星逐页读完全篇，它也最多标为 `readable`，没有行星的 `result_seq` 或签收记录，不能用作 `verified` 的证据或 `ask` 的目标。自读不会授权行星把摘要原文转回恒星。

**交付文本。** 行星用单个最终 JSON 对象交付全部文本端口。仅有出向返工边时需要 `review`。没有文本端口时给 `{"outputs":[]}`。仅生成图片且无需审阅决定时，可省略整个文字答复。例如[起草节点](configuration.md#工作流模板)可返回以下内容。

```json
{"outputs":[{"port_id":"draft","type_id":"article","modality":"text","text":"待审稿件"}]}
```

每个声明的文本端口恰好出现一次，`port_id`、`type_id` 和 `modality` 须匹配。`seed` 和行星输出均可将 `text` 换成 `path`，二者只能选一。文件须是生产者实际工作区或已核验 worktree 内的普通 UTF-8 文件，使用相对路径。拒绝 `..`、链接、目录联接、Git 管理区和宿主私有数据。每次交付的文本正文合计最多 128 KiB。下游一次注入多份产物时合计最多 256 KiB，单份仍限 128 KiB。下游读取[准入时锁定的副本](database.md#工作流实例与产物)，改写源文件不会改变已交付内容。[正文限额](../../internal/workflow/execution_records.go) · [端口校验](../../internal/core/workflow_artifacts.go) · [文件读取](../../internal/core/workflow_artifacts_file.go)

**交付媒体。** `step` 按产物边核验类型、模态及当前有效的生产节点、尝试号、输出端口和 SHA-256。同一版本可交给多个消费者。行星只接收本次准入的媒体，图片输出由宿主填入本次生成的 WebP，视频输出只能原样转交本次输入视频。模型不能用自报 ID、路径、URL 或摘要替代。媒体不占文本额度，仅客户端可请求预览和导出。[种子与产物](../../internal/core/workflow_artifacts.go) · [行星执行](../../internal/core/workflow_planet.go)

**简报和查阅。** [共享](installation.md#行星简报和文本产物)关闭时，恒星能看到行星状态和引用，不能通过这条通道取得行星简报和产物正文。已获准的普通任务记录仍可使用。开启共享后，行星可在最终对象顶层另附 `report` 字符串，或按下面的方式选填交付结论、实际检查和风险或缺口。新任务的简报按 UTF-8 合计最多保留 8 KiB，三个字段共用额度。启用这套监督机制前启动的任务仍限 1,536 字节。Core 先检查完整内容，再按字符边界截短超长简报。缺报、可选字段无效或超长都不影响合规的正式交付。必需端口、审阅决定、重复或多余的顶层字段仍按交付规则校验。

```json
{"outputs":[{"port_id":"draft","type_id":"article","modality":"text","text":"待审稿件"}],"report":{"summary":"已交付初稿","evidence":"核对了标题和段落数","gaps":"引用来源待核实"}}
```

仅当共享、接收方和两个工具的权限均允许自动发送时，成功的 `step` 才会优先附上本次有效的 `inline_artifacts` 全文。内联正文每步另有 8 KiB 上限，还受状态页、转义后的回包大小和已知上下文余量限制。放不下的产物尽量提供可复制的 `read_artifact` 参数。剩余空间放不下简报时，Core 尝试附上标有 `truncated: true` 的预览（最多 1,536 字节），仍放不下则省略简报。获准后可在 `progress` 中分页查阅保留的简报。复述简报或预览不能作为独立核实依据。`task` 或 `task_notebook` 需要逐次审批时不自动附上正文或简报，须按各自权限显式读取。[回包预算](../../internal/core/workflow_state_page.go) · [简报和读取校验](../../internal/core/workflow_result.go)

由 `path` 交付的文件仍可沿产物边传递，恒星不能通过共享通道取回文件正文。下游行星如果把本次收到的受限文件全文照抄进简报或内联端口，Core 会拦下对应的简报或端口正文，保留正常的正式交付。这项检查只识别完整原文，无法识别改写或零散摘录。[交付与原文检查](../../internal/core/workflow_artifacts.go)

行星的签收绑定节点、尝试和本次 `task_end` 的 `result_seq`。摘要、桌面查看、跳页及未确认的回包均不算全文送达。返工后重新核对版本。行星自述和送达回执均不能单独证明验收通过。启用这套监督机制前启动的实例沿用原授权和手动读取能力，不自动追加正文或签收。[签收规则](../../internal/core/workflow_artifact_receipt.go)

**补充和完成。** 待处理数随监督输入和状态页提供。恒星须从 `requirements` 首页连续读取，处理后再用 `ack_requirements` 确认。只有本次调用完整收到的连续部分可确认，自动摘录、跳页或桌面阅读都不计入。确认会更新 `state_seq`，不会消费更晚的补充。只剩补充要求时仍须处理，未清零前不能 `complete`。[确认规则](../../internal/core/workflow_supplement.go)

**审阅与返工。** 有出向返工边的行星须在完整最终答复顶层给出 `review`。通过用 `approved`。需要修改用 `changes_requested`，另附非空 `review_feedback`（最多 8 KiB），写明责任节点、问题、证据和修正要求。恒星按 `edge_id` 和 `review_seq` 只选一条合法回边。意见仅交给选中目标下一次获准的尝试，与人工 `rework_feedback` 分开传递。模型意见不能授权。Core 在截短简报前检查本次收发的返工意见，发现简报照抄了意见原文时，只隐藏简报，保留合规的交付结果。[意见来源](../../internal/core/workflow_planet.go)

没有出向返工边时，按文本端口正常交付报告，通常省略 `review`。独立审查明确未通过时，可在完整最终对象中写 `"review":"changes_requested"`。报告仍正常交付，Core 为当前尝试保留 `finding_failed`，不会新增返工路线，也不从自由文本、流式片段或工具回显猜测结论。

**人工验收。** 人工门通过 `step` 发起 `effects=0` 的单次审批，摘要列出门和输入产物信息。协商 `core` 组后，用 `get_interaction` 查询详情，再用 `answer_approval` 提交 `allow` 放行（`approved`）或 `deny` 退回（`changes_requested`）。另协商 [`media` 组](architecture.md#会话媒体)后可取得待审版本引用。预览不会作出决定，普通工具审批不能替代过门。返工获准后，目标及沿 `precedes`、`artifact` 可达的后继失去旧结果、产物和放行资格，即使新旧文件摘要相同也要重新准入、审阅和放行。独立分支保持有效。[门与返工](../../internal/workflow/runtime.go) · [人工交互](architecture.md#core-人工交互)

## ACP 工具与审批

`kimi-code@2.9.1` 使用官方工具。完全授权请求 `yolo`，按需审批请求 `default`。即使在 `default` 下，官方策略也可直接放行部分只读 Shell 命令、满足条件的 POSIX Git 工作区内 `Write` 和 `Edit` 调用及内建 `Agent` 工具。StarsCode 的人工审批只覆盖实际发出且经核验归属本轮的 `session/request_permission`，无额外的操作系统级沙箱或对直接放行路径的强制拦截。[ACP 原生审批](architecture.md#acp-原生审批)

权限审批核对活动会话和工具调用证据。Kimi Code 的 `Read`、`Glob` 和 `Grep` 对应只读审批，`Write`、`Edit` 对应 `FileWrite`，`Bash` 对应 `Shell`。客户端通过 Core 的 `answer_approval` 作单次批准或拒绝。工具记录提供类别，能核实的 Kimi Code 工具结果还显示完成或失败。审批摘要使用工具名与目标路径或工作目录，原始命令及文件差异不作为账本正文。Kimi Code 没有宿主 `ask_user` 入口。[审批分类](../../internal/driver/acp/permission.go) · [摘要与归属](../../internal/driver/acp/approval.go) · [事件投影](../../internal/driver/acp/projection.go) · [Core 人工交互](architecture.md#core-人工交互)

[通用 ACP 程序](configuration.md#通用-acp-程序)的登录和权限由程序管理。只有程序真实发出、能匹配当前会话和工具证据的单次审批才会显示。请核对实例、操作类别和标题后再决定。程序可能自行执行其他操作。取消整轮会请求程序停止，请自行核对已产生的影响。[审批核验](../../internal/driver/acp/permission.go)

程序通过 `elicitation/create` 请求简单表单时，宿主用 `Ask` 逐项提问，最多 8 个平铺字段，支持文字、字符串枚举、布尔、整数和数字。可用 `/decline` 拒答、`/cancel` 取消表单、`/skip` 跳过可选项。类型、范围、枚举或必填项不合要求时，按提示重填当前字段，之前的有效答案保留。答完逐页复核，长答案可用 `/next` 和 `/back` 翻页。选 `/edit` 从头重填，只有末页的 `/submit` 才提交整份表单。URL 模式和嵌套表单不受支持。

提问前会检查题面、字段名、描述和枚举选项，拦截 `mfa_code`、`cardCVV`、`user_pin` 等常见敏感标识。规则无法识别所有诱导性提问。**请勿在答案中填写密码、验证码或密钥。** [字段检查与提交](../../internal/driver/acp/elicitation.go)

两类 ACP 均须具备 `FileWrite | Shell | MCP`。StarsCode 不把 `mcp.servers` 注入 ACP。Kimi Code 只支持根轮，启动时发送 `mcpServers: []`。内建 `Agent` 的调用属于 Kimi Code 自身。[Kimi Code 实例配置](configuration.md#kimi-code-acp-实例)

**通用 ACP 的宿主任务**。持久化 Core 在普通任务树中可把 `local-command` 用作父节点或子节点。需要 `agent` 模式和可用的审批桥。两类 ACP 和 Antigravity CLI 可随输入接收规则，`chat.max_iterations` 仅限制 Native。不能强制按需审批，也不能作为严格只读、隔离工作区、角色模板或群星节点运行。子任务按 `list_models` 的实际目录显式选模，受父权限、树深、节点数与预算约束。

只有本轮具备 `Task` 权限且实际注册了宿主任务，Core 才在 `session/new`、`session/resume` 或 `session/load` 提供专用的 `starscode` stdio MCP 服务，按授权暴露 `task`、`list_models` 和 `task_batch`，不提供绘图、历史检索或群星工具。未注册时发送空列表。程序声明支持 HTTP 或 SSE 不会改变该传输方式。[任务桥](../../internal/driver/acp/mcp.go) · [Core 任务树准入](architecture.md#core-任务树准入)

本轮问题写入完成且必要的交接已签收后，繁忙时到达的工具请求会排队。待审批或待答题时可以入队，处理完当前交互后才继续分派。队列最多容纳 256 个请求、合计 2 MiB，包含执行中和等待回包的请求。超限会明确拒绝新请求。通过 `notifications/cancelled` 撤回请求时，按原始类型和数值匹配 `requestId`，例如数字 `71` 和字符串 `"71"` 是不同请求。撤回只影响该请求尚未完成的工作。撤回一个 `task_batch` 时，该请求中尚未结算的子任务一并撤回，不再回写该请求。`session/cancel` 则停止整轮。[排队与撤回](../../internal/driver/acp/mcp_queue.go)

## Antigravity CLI 工具与审批

[Antigravity CLI](architecture.md#antigravity-cli-驱动) 支持普通文本根轮和双向文字交接，不提供宿主 `task` 或审批桥，不能作为子节点或工作流节点。Core 要求 `agent` 和完整的 `FileWrite | Shell | MCP` 权限。完全授权时请求 `always-proceed`。按需审批时请先在官方 CLI 的 `/config` 选择 Default，运行时核对 `request-review`。[实例配置](configuration.md#antigravity-cli-实例)

工具由官方程序按[官方权限策略](https://antigravity.google/docs/permissions/?tab=cli)处理，已有允许或拒绝规则仍可生效。需要现场确认的请求在无界面模式下默认拒绝，StarsCode 不自动批准，也不会显示该请求的审批卡。拒绝后程序仍可能正常结束并返回文字。请核对实际结果，不能仅凭回复或退出码判断文件已修改或命令已执行。[无界面权限与退出码](https://antigravity.google/docs/cli/headless/)

## MCP

| 工具 | 参数 | 模式 / 注册条件 | 用途 |
| --- | --- | --- | --- |
| `mcp_<服务名>` | （`tool`、`arguments`） | agent；MCP 启用且配置对应服务 | 省略 tool 列出远端工具，否则调用工具；arguments 默认 `{}` |

MCP 在首次调用时连接，启动与首次握手、显式探测默认限时 30 秒，可按服务设置 `initialization_timeout_ms`。缺少某个服务的环境凭据时，仅在使用或探测该服务时报告。健康连接按会话和服务缓存，子任务正常结束后保留，使用同一 `task_id` 可续接原进程和服务端状态。调用失败后关闭失效连接。运行取消时，正在调用的 stdio 连接在共享宽限内关闭管道、尝试终止进程树并等待回收。Engine 关闭时先封住新连接发布，再在缓存锁外并发关闭已缓存连接。启动与握手也在缓存锁外执行。stdio 在会话工作区启动并应用配置的 env，远端支持 HTTP / SSE。Plan 不请求 MCP 工具列表。

Windows 上，每个本地 stdio 服务在独立的 Job Object 中启动。即使服务主进程先退出，StarsCode 也会清理同一 Job 中仍占用管道或端口的后代进程。系统拒绝绑定 Job 时，服务启动会报错。

stdio 消息和远端 JSON 响应最多 8 MiB；SSE 单行最多 4 MiB，单个事件的 data 行累计最多 8 MiB。响应按请求 ID 匹配，成功结果与远端错误必须明确区分；缺少结果、null 结果或错误与结果同时出现时返回协议错误。旧式 SSE 断流后，等待事件响应的调用优先接收已排队的匹配结果，否则立即返回断流原因；关闭连接会中断阻塞读取，不自动重连。

源码见 [MCP 复用](../../internal/agent/mcp.go)、[MCP stdio](../../internal/mcp/stdio.go)和 [MCP 远端](../../internal/mcp/remote.go)。
