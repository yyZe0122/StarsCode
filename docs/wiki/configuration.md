# 配置与模型

源码：[类型](../../internal/providerconfig/types.go)、[配置快照](../../internal/providerconfig/snapshot.go)、[解析](../../internal/providerconfig/resolve.go)、[chat 设置](../../internal/providerconfig/settings.go)。另见[配置示例](../../configs/agent.json.example)和 [JSON Schema](../../configs/agent.schema.json)。

## 加载与密钥

- 桌面端、持久和临时 TUI、轮次 CLI 都使用 `STARSCODE_HOME` 指定配置目录，默认 `~/.starscode`。相对路径基于启动目录。`--config-dir` 是内部 `core serve` 的专用参数。provider 配置只从配置目录加载。
- 优先 `agent.local.json`，其次 `agent.json`，两者不合并。配置文件最多 1 MiB，须为单个 UTF-8 JSON 对象，拒绝未知字段和重复键。
- 可选 `<config>/env` 使用 `KEY=value`，支持行首注释、`export ` 和一层引号，不执行 shell 展开。文件内容解析为本次加载的私有查找表，宿主进程环境保持原样。解析 Native 的 Provider、MCP 和 Web 配置中的 `{env:NAME}` 时，优先采用非空进程环境值，其次查表。[env 文件加载](../../internal/providerconfig/envfile.go) · [引用解析](../../internal/providerconfig/resolve.go)
- 用 `starscode config validate` 补齐缺失的配置模板。TUI 和轮次 CLI 拉起持久 Core 或建立临时 Core 时只读检查已有配置。[Windows 桌面端](installation.md#配置与启动)可创建缺失的配置目录，两份 JSON 都不存在时也可启动持久 Core。启动本身不补模板，发送任务前仍需可用的配置。[首次启动](installation.md#首次启动)
- provider 的 `apiKey` / `headers`、MCP 的 `env` / `headers`、当前搜索后端的 `searxng_url` / `tavily_key` 支持整个值为 `{env:NAME}` 或 `{file:path}`。相对文件基于配置目录，不支持嵌入字符串，认证头的引用值应包含完整 `Bearer ...`。读取凭据文件失败时，诊断只说明文件不存在、权限不足等原因，省略文件路径。
- 进入 Core TUI 时只需已有可读配置文件或能连接已运行的 Core，即使主模型缺密钥也可查看根树。通过 `Ctrl+L` 或 `/model` 暂存选择时，缺凭据的可选 Native 模型仍可暂存合法引用。
- 全局默认 HTTP 模型引用的密钥缺失时，明确选用其他可用模型仍可发起对话。角色或工作流已指定其他模型时也遵循此规则。切换不改全局默认。选择缺少凭据的模型或恢复继承后实际用到它时，Core 仍会拒绝请求。全局配置、模型声明以及已启用功能和用途槽的依赖仍须通过校验。
- Core 在每轮开始或交接预览时核对活动 JSON、`env` 和凭据引用。新对话、角色首轮和工作流启动采用当时已保存的配置。运行中的轮次及其子任务、压缩、网页和媒体调用共用该轮的快照。配置错误或所选模型不可用时会报错，不回退到之前的配置。禁用的 web / MCP 不解析专用密钥引用，未知 JSON 字段会报错。适配器按模型引用惰性创建。已启用的技能在每次运行开始发现，正文按需读取。[Core 生命周期](architecture.md#core-生命周期) · [文件技能](skills.md#文件技能)

TUI 可先连接已有 Core。模型选择器和 Native 补全从同一配置目录只读加载本地候选，读取失败时仍可手输模型，并通过已有 Core 查看轮次、发送消息及应答已协商的待项。轮次配置由 Core 校验。[TUI 使用说明](usage.md#tui-操作)

桌面端[选择下一轮模型](installation.md#选择下一轮模型)时，通过 `config_catalog(view=running)` 查询本机 Core。目录列出新会话的候选。当前版本尚未加载时显示“新会话预览”，加载后显示“新会话已加载”。刷新目录只读取本机数据。已有会话按原绑定续聊，选择器不探测账号。选择模型需要 `turn_selection`，只改当前草稿，不会改写主模型或凭据。目录不可用时仍可手填后端和完整模型引用。

全局 `<config>` 和项目 `<workspace>/.starscode` 各可放置默认 `AGENTS.md`，并用各自的 `agents/index.json` 配置 Provider 实例、完整模型引用和任务角色的规则。规则在每次根轮或子任务调用时读取。[运行规则](skills.md#运行规则) · [规则索引 Schema](../../configs/agents-index.schema.json)

`starscode config validate` 始终校验全局主模型和已启用功能依赖。即使能用其他模型发起对话，主模型缺少所需密钥时，校验仍会失败。其他不可用模型的原因写入 stderr。此命令只检查本地配置，不验证远端认证或模型能力，也不逐个创建适配器。JSON 结构错误、未知字段、非法任务角色名或模型用途槽引用格式错误仍会拒绝加载。

运行快照在构建模型列表时解析模型引用，主模型与已启用模型用途槽的校验复用同一结果。离线 `starscode models` 使用模型引用列表，涵盖主模型、用途槽模型和 provider 目录模型，无需解析密钥。用途槽模型包括仅由用途槽引用的透传模型。 [ListModelRefs](../../internal/providerconfig/load.go)

## 本机配置管理

[Windows 桌面端](installation.md#配置与启动)连接支持 `config_manage` 的持久 Core 后即可管理本机配置，无需打开项目。若两份配置都缺失，按“首次设置”提示添加主模型，也可以跳过。从左侧“设置”打开“添加模型”或“已添加”，也可以从[对话模型选择器](installation.md#选择下一轮模型)点“添加模型”或“管理已添加”。保存只修改本机文件，不发起模型调用。

### 桌面设置

“设置”在居中窗口中打开，左边选分类，右边编辑。用方向键在分类间移动，按 `Enter` 进入。侧栏的“恒星与行星”“群星系统”也直接打开对应页面。还可在这里预览[模型提示词](skills.md#模型提示词)，查看工具权限和[诊断日志](installation.md#查看诊断日志)。断开 Core 后仍可调整外观或查看“关于”。

打开“添加模型”后，从“本机官方程序”或“API 直连”选择来源，确认登录方式或填写 API 密钥，再选择或手填模型名，点“添加并设为主模型”或“添加模型”。实例 ID 自动生成。首次添加的模型会成为主模型。后续新建连接时，选定的官方模型也会加入目录，只有勾选“同时设为新对话的默认主模型”才会切换。若只需连接，保留原主模型并留空模型名，点“仅添加连接”。

保存[官方模型目录](../../desktop/ui/src/official-models.ts)需要 `config_manage` 和 `official_local_auth`。缺少后者时，目录只读。首次设置支持隔离登录的程序时，若明确选择“按实例隔离”，可点“仅设为主模型”保存首次绑定。后续要添加官方模型，请连接支持这两项能力的 Core。 通过官方程序查询模型或保存推理强度还需 `official_models_discover`。

已有配置时，点“已添加”直接浏览连接和模型，也可从添加表单点右上角的“已添加”。目录按**已保存**的文件列出条目，支持翻页和页内搜索。打开目录不会查询账号。没有 `config_catalog` 或目录读取失败时，仍可手填 ID 或引用。页面显示活动文件和加载状态，展开“版本详情”可对照保存版本和运行版本。输入区的[下一轮选择](installation.md#选择下一轮模型)只改草稿。

从添加表单点“已添加”或从编辑器点“返回目录”时，有改动需确认放弃草稿。按 `Esc` 先处理当前编辑器的确认，再关闭设置。离开模型页会清空凭据密码框，未提交的配置草稿仍保留在本窗口。添加和管理共用一份表单状态，首次设置、未完成的编辑、保存中的操作、待核实的回执和配置修复优先显示。若“设置”标出“待核实”，请保留请求 ID，按提示核实。

| 操作 | 步骤 |
| --- | --- |
| 使用新连接 | 在目录点“添加模型”，或手填新 ID 点“打开或新建”。“高级设置”可改 ID、变量名、请求头和路径等。新建不会覆盖同名连接。 |
| 复用官方连接 | 点“复用连接”或该连接下的模型，勾选要保留的条目、程序返回的模型或离线建议，也可手填一个原始 ID，如 `kimi-code/kimi-for-coding`。取消勾选可移出条目，全部取消可清空。点“保存模型目录”才写入。 |
| 编辑实例 | 点“复用连接”，或输入已有实例 ID 点“打开或新建”。HTTP 直连可调整协议、基址和凭据引用。官方连接再点“编辑实例”，可调整登录方式或程序位置。点“保存实例”。 |
| 新建或编辑 HTTP 模型 | 从实例的候选中选择，也可点已保存的模型或输入 `实例 ID/模型键`，如 `router/vendor/model`。核对显示名、API 模型 ID、温度或限额等，可勾选“同时设为主模型”，点“保存模型”。 |
| 调整用途 | 点主模型旁的“更改默认与用途”，填写完整引用，再点“保存绑定”。只需指定主模型。展开“高级用途绑定”可查看子任务、上下文压缩、网页任务和专用绘图模型的绑定，留空时按[模型角色](#模型角色)回退。上下文压缩只支持 HTTP，Kimi ACP 和 Antigravity CLI 只能作主模型。 |
| 删除实例或 HTTP 模型 | 打开条目，官方连接先点“编辑实例”。点“删除实例…”或“删除模型…”。逐项处理受影响的绑定，包括未启用的用途。主模型须改绑，其他用途可改绑或清空。核对后勾选确认，点“确认删除实例”或“确认删除模型”，绑定变更和删除一起保存。 |

官方模型目录最多保存 128 个不同的 ID。保存时可同时调整对应模型的推理强度，不改程序、登录方式或用途绑定。移出目录后，已绑定的模型仍会出现在“已添加”里，其他模型名仍可手填。若配置或凭据文件已变化，窗口会保留草稿供核对，重新打开连接后再按最新列表操作。

HTTP 模型表为空时，模型名直接传给服务。首次设置和使用新连接时勾选“同时设为新对话的默认主模型”都使用透传。新连接保留原主模型时，选定模型再点“添加模型”会创建首个目录条目，留空点“仅添加连接”则保留透传。添加第一个模型后，所有引用都须命中目录，可在新建模型时展开“同时调整用途绑定”。删除最后一项后恢复透传。删除 HTTP 实例会移除其模型和凭据引用，保留本地密钥。删除官方实例会保留登录资料。

若提示配置已变化，点“核实配置”重读，核对保留的草稿和最新值，再从目录重新打开。已有文件损坏时请按诊断修复，能定位的无效字段可直接修改。JSON 格式错误、重复键或 `env` 格式错误请手动修复原文件后点“刷新”。`agent.local.json` 损坏时仍优先于 `agent.json`。

保存模型、连接或凭据后无需重启。已有会话默认保留已提交的后端、实例、模型和会话标识。仅轮换密钥时，下一轮使用新值，非空进程环境值仍优先。凭据缺失时请先补齐。删除连接、更换实际服务地址或模型 ID、改变认证范围都会暂停续聊。恢复原连接或新建会话后再手动发送。在同一本机登录范围内换号时，StarsCode 会按原会话 ID 尝试恢复，是否支持由官方程序决定。缺少[连接身份摘要](database.md#轮次绑定与规则记录)的旧历史只读，须新建会话。

普通会话以首轮配置允许的工具范围为上限，后续配置只能在该范围内生效。首轮关闭 MCP 或任务派发，后来开启也不会给原会话新增相应权限。普通根仍能在允许范围内手动切换 `plan` 和 `agent`。`explore` 保持只读，角色模板的权限约束继续生效。

**工具权限**显示当前轮次的生效模式和权限。断连或同步期间以“上次核实”为准。需要限制写文件、Shell、MCP 或子任务时，进入“恒星与行星”编辑模板的权限上限。权限留空时该模板禁止这四类操作。模型提示词无法授权工具。

### 外观与字体

“界面语言 / Language”提供跟随系统、简体中文和 English。首次打开及跟随系统时，首选语言为中文就使用简体中文，其余使用英文。偏好在本机 `starscode.language` 中独立保存，下次开窗生效。关闭前请先保留未发送的草稿。恢复默认外观不会重置语言。

打开“设置 → 外观”，选择跟随系统、浅色或深色。界面和代码可分别选择字体，基础字号为 14–20 px，行距为 1.4–2.0 倍。预览会即时更新。只用列表中的本机字体，缺少时回到系统默认，不下载字体。

“恢复默认外观”会恢复跟随系统、系统字体、16 px 和 1.7 倍行距。窗口只将上述外观选项写入本机 `starscode.appearance`。本机存储不可用时仅本次打开有效。此偏好不保存提示词、项目路径、草稿、密钥或日志。[外观设置](../../desktop/ui/src/appearance.ts) · [设置导航](../../desktop/ui/src/control-center.ts)

### 检查实例与发现模型

点左侧“设置” → “已添加”，在目录中打开**已保存的实例**。没有目录时可手填实例 ID，点“打开或新建”。若配置提示字段无效（`invalid_fields`），按钮显示“打开”，请先修复并保存已有配置。若正在编辑，先保存更改或放弃草稿并返回目录，再打开实例。Core 从已保存的配置解析实例和凭据，检查不使用草稿或运行快照。

若只有检查权限，“添加模型”不可用。在“已添加”中填写“已保存的实例 ID”，点“选择实例”。此时可查看检查结果，不能保存候选。窗口按本次连接支持的操作显示“实例检查”“模型发现”或合并的“实例检查与模型发现”。官方程序另有“官方 CLI 版本”。“公共模型限额”无需选择实例。

**直连服务自动获取候选。** 首次设置或新建时，预置直连填入密钥后按回车或移到模型选择框，窗口通过 `preset_models_discover` 查询一次。打开已保存的实例时，有管理和发现权限且实例具备凭据，窗口通过 `provider_models_discover` 带上保存版本查询一次。自动查询只用于[预置协议和精确基址](provider-protocols.md#保存前查询预置模型)。自定义端口、路径、请求头、响应格式、版本头和已脱敏的地址不自动查询。启动、切换项目、刷新、保存和普通重连均不会触发查询。切换到高级设置不会触发查询。窗口隐藏时取消进行中的自动查询，返回后可手动重试。

**识别来源。** “远端账号列表”来自本次查询，“已保存”目录来自本机配置。查询失败、无权限或离线时仍可用离线建议或手填。直连建议选自[内置目录](../../internal/modelcatalog/data/models.json)。复用官方连接时会合并已添加项和已绑定引用，离线建议来自 [Codex](https://developers.openai.com/codex/models/)、[Claude Code](https://code.claude.com/docs/en/model-config)、[Antigravity CLI](https://antigravity.google/docs/cli/headless/) 和 [Kimi Code CLI](https://www.kimi.com/code/docs/en/kimi-code-cli/configuration/config-files)。例如 Kimi 使用完整别名 `kimi-code/kimi-for-coding`，配置引用还会在前面加上实例 ID。离线建议不反映登录账号。任何候选都不能证明模型权限、媒体能力或限额。

| 操作 | 访问目标与结果 |
| --- | --- |
| 本机检查 | 在本机检查 HTTP 配置与凭据引用，或官方实例的声明与程序位置。分别查看配置、程序位置、网络和认证状态。 |
| 联网检查（列表首页） | Core 按已保存的 HTTP 地址和认证设置读取模型列表首页。网络可达并不代表认证通过，兼容服务返回列表时认证仍可能为“未知”。 |
| 联网发现模型 | Core 从同一 HTTP 服务[按协议读取模型列表](provider-protocols.md#实例探测与模型发现)，最多返回 512 个候选。完整空表、列表截断和接口不支持会分别提示。两种列表查询都不发起推理，列出 ID 也无法确认模型能力。 |
| 官方 CLI 版本 | “检查本机版本”只读安装信息，和 [StarsCode 已验证的版本](#官方-cli-版本检查)对照。“联网查询上游版本”再匿名查询 GitHub（Codex、Kimi Code、Antigravity CLI）或 npm（Claude Code）的正式版。查询失败仍可查看本机结果，无法比较时不判断是否有更新。不会启动程序、登录、下载安装包或升级。 |
| 公共模型限额 | 点“联网刷新公共限额”，Core 匿名读取 `models.dev/models.json`，不发送实例凭据。“已更新”表示已写入[上下文和输出上限缓存](#模型元数据)。“未改变”会说明目录过小或写入失败。刷新不改变配置版本。构建快照时读取当时的缓存。若仅刷新缓存，已有快照须重启 Core 才能采用新限额。 |

**保存候选模型**时，在可编辑的 HTTP 实例下点候选旁的“选择”。窗口按完整 ID 查找模型键，保留大小写和斜线。例如 `router` 返回 `vendor/model`，会优先打开键 `vendor/model` 的原有设置，保留原来的 API 模型 ID。没有同名键才打开“新建模型”。

如果实例 `router` 的模型表里只有带实例前缀的键 `router/chat`，引用 `router/chat` 会回退到这个键。新增短键 `chat` 后，同一个引用会优先使用短键。保存前请核对两个键指向的 API 模型 ID。

核对后另点“保存模型”才写入。首次添加会结束模型名透传，必要时展开“同时调整用途绑定”。发现和选择都不会修改凭据、切换下轮模型或发送任务。若配置或本地凭据已变化，请刷新设置，重新打开实例并再次发现、选择。

点“取消本次检查”“取消版本检查”或“取消限额刷新”，只请求取消对应操作，不影响其他检查或活动轮次。已写入的缓存不会回滚。若提示刷新结果未确认，缓存可能已经更新，请保留本机请求 ID，先核实，勿重复刷新。

[预置和离线建议](../../desktop/ui/src/model-presets.ts) · [保存前查询](../../desktop/ui/src/setup-models.ts) · [设置入口](../../desktop/ui/src/settings-inspections.ts) · [实例与候选](../../desktop/ui/src/provider-inspection.ts) · [版本与限额](../../desktop/ui/src/inspection-updates.ts) · [模型编辑](../../desktop/ui/src/model-editor.ts)

### 桌面凭据

首次设置或使用新连接时，只在“API 密钥”密码框输入密钥。预置自动生成独立的环境变量名，自定义地址输入密钥时也可使用独立变量名。确认添加模型或连接后，窗口先保存实例和引用，再从 Core 核对保存版本、实例、字段和键名，最后用同一版本单独提交本地值。已有本地值或进程环境覆盖时停止第二步并提示核实。切换目标、后退、关闭或断线会清空密码。查询本身不保存密钥或模型列表。

1. **保存引用。** 编辑已有 HTTP 实例时，API 密钥和具名请求头可选“保留”“绑定环境变量”或“清除引用”。绑定时只填变量名，如 `ROUTER_KEY`，窗口写入 `{env:ROUTER_KEY}`。已脱敏的地址或路径仅在勾选重填时替换。清除引用会保留本地值。
2. **按需保存本地值。** 创建配置或保存新绑定后，在“第 2 步 · 本地凭据（可选）”选定目标，核对实例、字段和键名，在“新的本地值”密码框中输入密钥或完整请求头值，逐项点“保存本地值”或“更新本地值”。只需引用时可直接返回目录。已绑定的实例可重新打开，点“管理本地凭据”。密码框在提交、切换目标或离开时清空，界面不回显原值。
3. **删除本地值。** 点“删除本地值…”并确认，只清除本机 `env` 中对应的键，保留配置引用。若还要删除引用或实例，可先删除本地值。共享键须先解除其他引用。非空进程环境值优先，更新或删除本地值都不会改变该覆盖。

看到“配置已保存，凭据未保存”时，只重试凭据这一步。如果输入框提示格式错误，直接重新输入单行值。若出现“核实凭据目标”，先点它检查引用，再重新输入。版本、连接或目标已变时，请返回目录，重新打开实例并核对引用。若提示**结果未知**，保留请求 ID，先核实，切勿直接重试。“本地已设置”只能说明已有本地值，无法确认新值是否写入。

### 本机管理命令

管理客户端用 `config_get` 查看当前文件、主模型、用途槽和所选条目。缺少主模型密钥仍可查看和编辑。文件缺失时状态为 `missing`，可编辑时为 `editable`。状态为 `invalid` 时，能明确定位的字段可通过替换修复。语法损坏或重复键会给出活动文件名和字节位置，请手动修复原件并刷新。Core 不会改写另一份配置。

`config_get` 返回 `saved_revision`。只有当前保存版本已加载时，`runtime_revision` 才与它相同，此时 `config_catalog(view=running)` 返回 `basis=running`。首次加载前或换版待加载时，`runtime_revision` 为 `null`，目录按当前文件预览并标记 `basis=prospective`。模型、连接和凭据保存返回 `restart_required=false`。配置与凭据逐步生效，第二步失败时第一步的修改仍然有效。桌面端与其他 IPC 客户端可另行协商[实例检查](architecture.md#实例检查与元数据刷新)，检查已保存的声明和所选实例的凭据，不加载或替换运行快照。

`config_init` 只在两份配置都不存在时创建 `agent.json`。`provider` 包含 `id` 和 `fields`，`main` 必须属于该实例。可仅声明官方实例，未选[角色模板](#角色模板)时首轮须显式传对应的 `driver`。下面的初始化参数只绑定引用。

```json
{
  "expected_revision": "<saved_revision>",
  "provider": {
    "id": "router",
    "fields": {
      "protocol": "openai-chat",
      "options": {"baseURL": "https://example.invalid/v1", "apiKey": "{env:ROUTER_KEY}"}
    }
  },
  "main": "router/vendor/model"
}
```

`config_apply` 的 `ops` 按顺序编辑原始 JSON。`put_provider` 和 `put_model` 以 `provider_id` 选实例，模型操作还需 `model_key`，如 `vendor/model`。`fields` 采用对应的配置字段，省略保留。`delete_provider` 和 `delete_model` 使用相同定位字段。`set_binding` 使用 `slot` 和 `ref`，`main` 必填，`subagent`、`compact`、`web`、`image` 可用空字符串清除。删除官方声明保留认证目录。

删除实例或显式模型时，须在同批中处理所有引用。主模型必须改绑，其他用途槽可以改绑或清空。Core 按编辑前各槽实际选中的目录项检查引用。例如，`router` 的目录同时有 `m` 和 `router/m` 时，绑定 `router/m` 优先选择 `m`。单独删除 `m` 会返回 `config_in_use`。删除目录中最后一个被引用的模型也受此限制。[编辑与引用保护](../../internal/providerconfig/edit.go)

管理视图仅显示凭据来源、合法环境键名、本地设置状态和进程环境覆盖状态。带认证信息或查询参数的 URL 仅显示安全来源。`apiKey` 和具名 `headers` 只能保留、用空串清除或改绑 `{env:KEY}`。旧字面值与文件引用可原样保留。`credential_set` 和 `credential_delete` 只修改本地 `env`，目标为 `{"provider_id":"router","field":"apiKey"}` 或 `{"provider_id":"router","field":"headers","header":"Authorization"}`。目标必须已经引用同一个键，共用键须先解除其他引用。

键名须匹配 `[A-Za-z_][A-Za-z0-9_]*`。仅 `credential_set.value` 接收非空 UTF-8 明文，拒绝回车、换行、NUL 和首尾空白。更新保留其他行，Windows 对目标键忽略大小写并合并重复项。删除只清除本地匹配行，非空进程变量仍优先。发布采用同目录私有临时文件，Unix 权限为 `0600`，Windows 使用当前用户 SID 独占的受保护 DACL。[凭据写入](../../internal/providerconfig/credentials.go) · [配置 IPC](architecture.md#配置目录与管理命令)

## 顶层与 provider

| 顶层字段 | 用途 |
| --- | --- |
| `$schema` | 编辑器提示，程序不下载 schema |
| `model` | 新会话默认模型 `provider/model` |
| `provider` | 按 ID 命名的 HTTP Provider 和官方 Agent 实例 |
| `models` | 可选的模型用途槽 `subagent`、`compact`、`web`、`image` |
| `roles` | 可选的自定义任务角色名数组 |
| `chat` | 运行上限、压缩、技能、子任务、模板和网页设置 |
| `mcp` | MCP 总开关与服务配置 |

模型引用只按第一个 `/` 分隔，`router/vendor/model` 对应 provider `router`、模型 key `vendor/model`。每个 `provider.<id>` 使用下列两种形状之一，同一配置可同时声明 HTTP Provider 和官方实例。

### HTTP Provider

HTTP 条目必填 `options` 对象并在其中提供 `baseURL`。`type: "claude"` 表示 Anthropic Messages HTTP 协议。HTTP Provider 的模型目录为空时透传模型段，非空时必须命中目录。

[远端模型发现](provider-protocols.md#实例探测与模型发现)只提供候选，不修改配置或当前选择。例如实例 `router` 返回 `vendor/model` 时，完整引用为 `router/vendor/model`。要保存目录项，另行调用 `config_apply`，把发现结果的 `saved_revision` 传给 `expected_revision`，在 `ops` 中加入 `{"op":"put_model","provider_id":"router","model_key":"vendor/model","fields":{}}`。更改默认模型可在同批加入 `set_binding`。

| `provider.<id>` 字段 | 含义 / 默认值 |
| --- | --- |
| `protocol`、`type` | [协议及别名](provider-protocols.md)；默认 `openai-chat`，同时填写时必须等价 |
| `options.baseURL` | 必填，绝对 HTTP(S) API 基址 |
| `options.apiKey` | 可选密钥，认证方式由协议决定 |
| `options.completionPath` | 覆盖默认请求路径 |
| `options.responseFormat` | 仅 Chat：`auto`（默认）、`json_schema`、`json_object` |
| `options.anthropicVersion` | Anthropic 版本头，默认 `2023-06-01` |
| `options.headers` | 自定义请求头，覆盖同名默认头。配置管理按大小写不敏感的名称检查重复项，如 `Authorization` 和 `authorization` 不能并存。修复时按原拼写将多余的头设为空串 |
| `models` | 以下模型目录项 |
| `supported_efforts` | 可选。[显式推理档位](#推理强度与可选档位)仅适用于已配置模型键的 OpenAI Chat 和 Responses |

| `provider.<id>.models.<key>` 字段 | 含义 / 默认值 |
| --- | --- |
| `name`、`id` | 显示名、实际 API 模型 ID；id 省略时用引用的模型段 |
| `responseFormat` | 覆盖 Provider 的 Chat 格式，可选 `auto`、`json_schema`、`json_object`。在 `config_apply` 中将模型级字段设为空串会移除该键，恢复继承 Provider 设置 |
| `temperature` | 0–2，省略时不传 |
| `maxTokens`、`limit.output` | 非负输出上限；maxTokens 为 0 才采用别名，均为 0 则取目录上限、16384 和窗口四分之一的最小值；目录无输出上限时用 4096 |
| `contextWindow`、`limit.context` | 非负上下文窗口；contextWindow 为 0 才采用别名，均为 0 则查模型目录 |
| `reasoningEffort` | 仅 Chat / Responses；取值由服务支持情况决定 |
| `nativeCompaction` | 默认 false；仅 Responses，确认服务支持 `/responses/compact` 后设 true |
| `imageInput` | 默认 `false`。允许 `openai-chat` 或 `openai-responses` 接收图片 |
| `imageOutput` | 默认 `false`。允许 `openai-responses` 按请求生成图片 |
| `videoInput` | 默认 `false`。允许 `gemini-generate-content` 接收短视频 |

三项彼此独立。空目录透传模型名时三项均关闭。请在实际选中的模型键下启用服务支持的能力，例如给 Responses 模型添加 `{"imageInput":true,"imageOutput":true}`。远端发现和限额目录都不会开启媒体能力。普通对话[按需绘图](installation.md#绘图预览与另存)另需连接许可和合格目标。[协议与限制](provider-protocols.md#图片与短视频) · [能力判定](../../internal/providerconfig/media.go)

桌面端[发送图片](installation.md#发送图片)需要运行快照里的实际模型开启 `imageInput`。下一轮模型目录不展示该开关。若使用角色首发，还须通过文本预检，并在角色中声明 `"input_modalities":["text","image"]`。工作流中的恒星只转交图片种子，消费图片的行星才需要识图模型。

桌面端[发送短视频与追问](installation.md#发送短视频与追问)需要当前 Native Gemini 模型启用 `videoInput`。选用角色时可声明 `"input_modalities":["text","video"]`，并保留文本输出。普通续轮沿用冻结角色，纯文字追问也会检查待回放视频。需要换角色或改用图片时请新建对话。

在“设置 → 已添加”中编辑 HTTP 模型，在“媒体能力”下开启“图片输出”。普通对话可将它设为[专用绘图模型](#模型角色)。若使用恒星，模板还须允许文本输入和 `"output_modalities":["text","image"]`。使用本轮参考图时，会话模型和绘图模型都要支持 `imageInput`，角色也须允许图片输入。工作流中的绘图行星按自己的绑定和图片输出端口执行，不使用专用绘图设置。

目录查询使用实际模型 ID，未命中时窗口回退为 32768 tokens；应按服务限制显式填写。窗口用于本地估算，不发送给 API。输出上限必须小于窗口；未知模型的默认值是保守预算，不代表服务实际能力。参数映射和结构化输出限制见[协议说明](provider-protocols.md)。

主对话请求使用已解析的输出上限。文本摘要请求最多生成 2048 tokens，compact 模型有更小的正输出上限时使用该值。对已知窗口，先扣除该请求的输出上限，剩余容量记为 `A = max(0, contextWindow - MaxOutputTokens)`。默认留白为输出上限夹在 1024 到 8192 之间后与 `floor(A / 4)` 取较小值，扣除留白即可得到可用输入 `U`。本地打包按实际输入用量校准该容量。见[上下文与压缩](architecture.md#上下文与压缩)。

### 官方 Agent 实例

官方条目接受 `driver`、`executable` 和可选的 `auth_mode`、`model_ids`、`model_efforts`、`supported_efforts`、`env`，ACP 另接受 `acp_profile`。这些字段与 HTTP 条目的 `type`、`protocol`、`options` 和 `models` 互斥。官方实例 ID 须匹配 `^[a-z][a-z0-9_-]{0,63}$`，并排除 `con`、`prn`、`aux`、`nul`、`com1`–`com9` 和 `lpt1`–`lpt9`。ID 对应模型引用首段和运行规则的 Provider 键。重复 ID、混用形状、未知字段（包括 `args` 和 `auth_dir`）、缺少必填字段及官方字段的显式 `null` 均会导致 `config_error`。[实例校验](../../internal/providerconfig/official.go) · [配置示例](../../configs/agent.json.example)

| 字段 | 约束 |
| --- | --- |
| `driver` | 必填，取 `codex`、`claude`、`acp` 或 `antigravity` |
| `auth_mode` | `isolated` 使用单独的实例目录，`local` 复用本机官方登录。Codex、Claude Code 和 Kimi Code 省略时为 `isolated`。Antigravity 仅支持 `local`，可以省略 |
| `model_ids` | 可选，最多 128 个互不重复的原始模型 ID，如 `["kimi-code/kimi-for-coding"]`。保留模型自身的斜线，不加实例前缀，不填路径、凭据引用或首尾空白。已添加列表仍允许手填其他模型 |
| `model_efforts` | 仅 Codex 和 Claude Code。按 `model_ids` 中的原始 ID 保存推理强度，如 `{"gpt-5.4":"high"}`。不指定时沿用官方设置。仅选该程序为对应模型提供的档位 |
| `supported_efforts` | 仅 Codex、Claude Code。按 `model_ids` 中的精确 ID 列出允许显式选择的档位。与偏好[分开保存](#推理强度与可选档位) |
| `executable` | 必填，本机安装的绝对路径且无 `..` 路径段。Codex、Claude Code 和 Antigravity 也分别接受固定裸名 `codex`、`claude`、`agy`。ACP 必须使用绝对路径 |
| `acp_profile` | 仅 `driver: "acp"` 可填，目前唯一支持 `"kimi-code"`。省略可通过配置校验，启动 ACP 轮次前会因缺少已验证的认证目录映射返回 `config_error` |
| `env` | 可选对象，键仅为 `LANG`、`LC_ALL`。值可用字面量或完整的同名引用 `{env:LANG}`、`{env:LC_ALL}`。同名引用只读宿主启动时捕获的变量，缺少该变量时装配报错。跨名引用、文件引用和其他环境变量均被拒绝 |

`model_ids` 用于已添加的目录。编辑实例时，省略该字段保留原列表，提交数组替换列表，`[]` 清空列表。已绑定的主模型和用途模型仍会出现在目录中。删除列表项不会解绑，也不会改变已启动的工作流。

`model_efforts` 省略时保留，提交对象时整体替换，`{}` 清空。移出模型时对应的强度偏好也会移除。Codex 在 `turn/start` 中传递 `effort`，Claude Code 使用 `--effort`。Antigravity CLI 的强度包含在模型名中，保存并发送程序提供的完整 ID。保存后新会话采用新的偏好，已经开始的调用沿用原值。

裸名先从宿主启动时捕获并清洗的绝对 `PATH` 目录中查找。在 Windows 本机登录模式下，找不到原生程序时，还会检查 npm 平台包、受支持的官方安装目录和官方 [Antigravity CLI 安装目录](https://antigravity.google/docs/cli/getting-started/)。不会执行 npm 启动脚本，也不会在原生程序校验失败后自动改用另一个版本。装配检查候选路径及链接最终目标，排除工作区、Git 工作树与管理目录、认证子树、系统桌面和临时目录。Windows 要求可直接启动的 `.exe`。Linux 和 macOS 要求可执行普通文件，仅隔离的 Codex 和 Claude Code 可使用经核验的非 shell 解释器脚本。装配交付解析后的绝对程序路径。[程序定位](../../internal/platform/agentenv/executable.go)

**本机登录**需要先在 StarsCode 外用官方程序完成登录。启动时按系统和架构核对[原生程序 SHA-256](../../internal/platform/agentenv/release.go)，脚本、启动包装器或其他版本不能使用本机登录。若裸名指向包装器，请填写对应原生程序的绝对路径。StarsCode 不提取或转存登录令牌，不整体继承父进程环境。临时文件放在实例的私有目录。

同一台电脑上的客户端建议使用同一版本。更改已添加的官方模型目录、修改登录方式或添加 Antigravity CLI 须协商 `config_manage` 和 `official_local_auth`。写入 `model_efforts` 另需 `official_models_discover`。

同产品的本机实例可共享账号登录、配置和历史。StarsCode 用产品、版本、认证方式及规范化目录标识作用域，无法据此确认登录者身份。切换账号后请新建会话。本机目录须已存在，归当前用户所有，不允许工作区重叠、重定向或非可信用户写入。遇到与产品策略冲突的认证、钩子或权限设置时，宿主可拒绝启动，不会改写官方设置或自动切换认证方式。[本机目录与作用域](../../internal/platform/agentenv/local.go) · [启动策略](../../internal/platform/agentenv/local_policy.go)

**隔离登录**的认证目录由宿主固定推导为 `<config>/platform/v2/auth/<driver>/<id>/`。`auth` 子树与工作区不得相互包含，实例目录须位于 Git 工作树、Git 管理目录、系统桌面和临时目录之外。首次装配时按需创建，复用前逐段校验目录并检查已知认证入口，拒绝链接、重定向和权限不符的条目。`--ephemeral` 模式在访问目录和探测程序之前拒绝官方实例，包括已存在登录资料的实例。[装配与认证隔离](architecture.md#官方实例环境与认证隔离)

`starscode config validate` 可接受仅声明官方实例的合法配置。程序定位和认证目录检查在装配时执行。生产 Driver 为 `native`（默认）、`codex`、`claude`、`acp` 和 `antigravity`，Native 模型由 HTTP Provider 解析。

#### Codex 实例

在 `provider` 内可声明 `"codex-work": {"driver": "codex", "executable": "codex", "env": {"LANG": "C"}}`。使用 Codex 时，在协商 `turn_selection` 的本机 IPC 连接上将 `start_turn.driver` 设为 `codex`，并通过 `model` 提供完整模型引用。若引用为 `codex-work/vendor/model`，Core 选择 `provider.codex-work`，将 `vendor/model` 交给 app-server。Codex 支持官方 `0.171.0`，Windows x64 的本机登录还支持独立版及桌面版随附的 `0.177.1` 和 [0.177.4](https://github.com/openai/codex/releases/tag/rust-v0.177.4)。要求持久化运行、`agent` 模式、`mcp.enabled=true` 和 `chat.max_iterations=0`。隔离登录固定使用文件存储。设置 `"auth_mode": "local"` 时使用 `CODEX_HOME`，默认 `~/.codex`，登录存储只允许 `file`、`keyring` 或 `auto`。MCP OAuth 存储始终为 `file`。额外的 `.env`、执行规则、危险钩子或项目配置可能阻止启动。[Codex app-server 驱动](architecture.md#codex-app-server-驱动)

本机登录时，首次选择 `codex-work/vendor/model` 后，续轮继续向原服务商请求 `vendor/model`，即使 Codex 的本机默认或同一线程在其他客户端选用了其他模型。这个操作仅作用于该线程。若已绑定的服务商、端点或认证作用域改变，StarsCode 会拒绝续接。

本机登录沿用 Codex 当前的服务商和模型设置。自定义服务商须使用官方认证（`requires_openai_auth=true`），不支持用认证命令、独立密钥或自定义请求头覆盖登录。可保留插件、市场、MCP 和通知配置。在 StarsCode 的进程中禁用钩子和插件、应用自动接入。对话时已有的 MCP 或通知配置可能联网或执行本机程序，查询模型时会临时禁用这些集成。服务商或端点变更后请新建会话。StarsCode 保留机器策略、人工审批和工作区沙箱核验，不会切换你的服务商。

本机登录会核对机器和用户的 `config.toml`。在没有托管要求时，用户设置的 `cli_auth_credentials_store` 优先，用户未指定则沿用机器配置，两处都未指定才使用 `file`。`keyring` 要求系统钥匙串可用，`auto` 由 Codex 优先使用钥匙串，无法读取时可能[回退到文件](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/login/src/auth/storage.rs#L551-L575)。在 Linux 上，`keyring` 和 `auto` 均要求当前用户的标准 D-Bus 会话总线可用。若与托管策略冲突或无法核实，StarsCode 会拒绝启动。即使未创建机器配置文件，也会检查同一目录下的 `rules/*.rules`。这类规则可能让命令跳过审批，检测到时 StarsCode 会拒绝以本机登录方式启动该实例。

#### Claude Code 实例

在 `provider` 内声明 `"claude-work": {"driver": "claude", "executable": "claude"}`。使用本机官方 Claude Code `2.1.332`，其登录资料由 CLI 在 `CLAUDE_CONFIG_DIR=<config>/platform/v2/auth/claude/claude-work/` 对应的实例认证目录中管理。设置 `"auth_mode": "local"` 后使用官方默认 `~/.claude` 与 `~/.claude.json`，或已设置的 `CLAUDE_CONFIG_DIR`。仍使用默认权限、严格 MCP 与逐次审批。持久化运行才可装配该实例，`--ephemeral` 返回 `config_error`。[认证隔离](architecture.md#官方实例环境与认证隔离) · [版本校验](architecture.md#claude-code-官方-cli-驱动)

在协商 `turn_selection` 的本机 IPC 连接上设置 `start_turn.driver = "claude"`，并在 `start_turn.model` 填写 `claude-work/<模型名>`。完整引用按第一个 `/` 拆分，前缀须匹配声明为 `claude` 的实例，填写 `start_turn.provider` 时也须与前缀一致。引用两段均须为非空 UTF-8，且无首尾空白。模型段不得以 `-` 开头或含控制字符，余下内容原样传给 `--model`。非法引用返回 `invalid_selection`，实例缺失或 Driver 不匹配返回 `config_error`。普通续轮用树 ID 作为 `session_id` 并沿用绑定的实例和模型，变更官方实例或模型走根轮交接。[引用校验](../../internal/driver/selection.go) · [Claude 模型名校验](../../internal/driver/claude/driver.go) · [根轮选择](../../internal/core/selection.go) · [根轮交接](architecture.md#根轮交接与后端切换)

轮次要求 `agent` 模式、Core 人工交互桥、`chat.max_iterations=0`，以及包含 `FileWrite | Shell | MCP` 的有效权限，因此须启用 `mcp.enabled`。Claude 进程只连接 StarsCode 注册的宿主 MCP 工具。关闭 `chat.task.enabled` 或将新树的 `chat.task.max_depth` 设为 `0` 时，普通根轮不注册 `task` 和 `list_models`，仍可按绘图权限独立注册 `generate_image`。续接时保留原工具注册范围。`chat.max_duration` 约束根轮及子任务的有效耗时，等待人工应答仅暂停发起调用的计时，`start_turn.timeout_ms` 及继承的绝对截止继续按墙钟推进。持久 TUI 可在模型选择器选择官方实例，CLI 使用 `run --driver` 指定后端。[Claude 原生审批与提问](architecture.md#claude-原生审批与提问) · [Core 人工交互](architecture.md#core-人工交互) · [TUI 使用说明](usage.md#tui-操作)

#### Kimi Code ACP 实例

在 `provider` 中加入下例的 `kimi-work` 条目，并将 `executable` 替换为本机安装的原生程序绝对路径。下例使用 Windows 路径，Linux 和 macOS 上可写成 `/opt/kimi-code/kimi-code` 这样的绝对路径。装配锁定官方 Kimi Code CLI `2.9.1`，核验 Windows、Linux 和 macOS 各自的 `amd64`、`arm64` 原生二进制 SHA-256。[配置 Schema](../../configs/agent.schema.json) · [版本与平台哈希](../../internal/platform/agentenv/acp.go)

使用 `auth_mode=local` 时，StarsCode 根据 Kimi 官方托管配置核对国内或全球服务区域。切换服务区域后，请为新区域新建会话。要续接原会话，须使用原区域和原登录目录。无法核实区域或原记录没有绑定区域时，旧会话只可查看。隔离登录不受影响。

```json
{
  "kimi-work": {
    "driver": "acp",
    "acp_profile": "kimi-code",
    "executable": "C:/Tools/kimi-code/kimi-code.exe"
  }
}
```

隔离认证根为 `<config>/platform/v2/auth/acp/<id>/`。设置 `"auth_mode": "local"` 时改用本机 `KIMI_CODE_HOME`，默认 `~/.kimi-code`，支持官方国内和全球登录配置的文件凭据。宿主用固定的 `acp` 子命令启动程序，将 `KIMI_CODE_HOME` 指向该目录，设置 `KIMI_CODE_NO_AUTO_UPDATE=1`，并应用最小白名单环境。装配拒绝 Kimi 可读取的机器策略和外部项目配置，包括项目 MCP、指令、Agent 与技能入口。关联的主检出及工作区相关目录也纳入检查。实例认证根内出现 `mcp.json` 也会阻止启动。[认证隔离](architecture.md#官方实例环境与认证隔离) · [启动装配](../../internal/platform/agentenv/prepare.go) · [外部配置校验](../../internal/platform/agentenv/kimi_policy.go) · [实例认证入口](../../internal/platform/agentenv/kimi_credentials.go)

本机模式请保留官方登录生成的 `managed:kimi-code` 配置和手动审批模式。自定义服务地址、替代密钥、自动批准、额外 Agent 或技能目录会阻止启动。隔离模式下，用户在工作区外的中立目录复用该实例的隔离环境，独立执行 `<exe> acp --login` 完成登录。会话绑定收到 JSON-RPC `-32000` 时，Driver 返回脱敏的 `auth_required`，以实例 ID、profile、锁定版本和固定登录指引生成诊断。[登录诊断](../../internal/platform/agentenv/acp.go) · [错误映射](../../internal/driver/acp/process.go) · [绑定诊断](../../internal/driver/acp/driver.go)

在协商 `turn_selection` 的本机 IPC 连接上，将 `start_turn.driver` 设为 `acp`，`start_turn.model` 填写 `kimi-work/<模型 ID>`。模型引用只按第一个 `/` 拆分。若填写 `start_turn.provider`，须与引用的实例前缀一致。续轮以树 ID 作为 `session_id`，沿用同一实例和完整模型引用，改动任一绑定返回 `binding_mismatch`。CLI 使用 `starscode run --driver acp --model "kimi-work/<模型 ID>" "任务"` 通过本机 Core 发起 ACP 根轮。[根轮选择](../../internal/core/selection.go) · [本机 IPC 线协议](architecture.md#本机-ipc-线协议)

轮次要求 `agent` 模式、Core 审批桥、`chat.max_iterations=0` 和恰为 `FileWrite | Shell | MCP` 的有效权限。`mcp.enabled` 须为 `true`，ACP 发送空的 `mcpServers`，无宿主任务 MCP 注册。Kimi 在打开或续接前要求最终规则包为空，包括角色提示词。续接还须有同一绑定历次均为空包的证据。[ACP 模型与规则](architecture.md#acp-模型与规则) · [ACP 工具与审批](tools.md#acp-工具与审批)

#### Antigravity CLI 实例

在 `provider` 内声明 `"gemini-local": {"driver": "antigravity", "executable": "agy", "auth_mode": "local"}`。使用官方 Antigravity CLI `1.5.30`，与 Gemini HTTP API、Kimi ACP 分开配置。程序通过系统钥匙串使用[本机登录](https://antigravity.google/docs/install/?tab=cli)，配置与历史位于用户的 `~/.gemini` 下。Linux 需要当前用户的标准 D-Bus 会话和可用的 Secret Service。宿主设置 `AGY_CLI_DISABLE_AUTO_UPDATE=true`，不自动更新程序。

在 Windows 上，若将官方压缩包解压到其他可信目录，可直接填写原生文件 `antigravity.exe` 的绝对路径。该文件同样须通过位置和发行摘要校验。只在使用默认程序名 `agy` 时补查官方安装目录。

仅查询模型无需设置对话模式。发起对话前，请在官方 CLI 的 `/config` 中将 [Agent Mode](https://antigravity.google/docs/cli/modes/) 选为 `default`，确认 `~/.gemini/antigravity-cli/settings.json` 中显式保存了 `"agentMode": ""`。从 1.5.7 起，[无界面模式](https://antigravity.google/docs/cli/headless/)省略该字段时可能自动批准，因此缺失时 StarsCode 会拒绝启动。`toolPermission` 可省略或设为 `"request-review"`。请保留工作区限制与产物审核。StarsCode 不改写官方设置。

仅支持持久化、无额外系统规则的普通文本 `agent` 根轮，要求 `chat.max_iterations=0`、`mcp.enabled=true` 和完整文件写入、Shell、MCP 权限。工作区至仓库根目录的 `.agents` 等[自定义入口](https://antigravity.google/docs/customization-discovery/)会阻止启动。已有[官方权限规则](https://antigravity.google/docs/permissions/?tab=cli)中的 `deny`、`ask` 和 `allow` 继续生效，需要现场确认的操作由无界面模式默认拒绝。

### 官方 CLI 版本检查

在添加模型时选择默认程序名和本机登录的 Codex 或 Antigravity，支持 `official_setup_check` 的 Core 可在首次保存前检查本机安装和默认配置。这个检查不执行程序、访问网络或读取登录令牌。程序通过校验后，登录状态仍为未验证，具体项目的规则和权限在发起对话时核对。

**选择版本与查询模型。** 选中本机登录的 Codex、Claude Code 或 Antigravity CLI 后，支持 `official_models_discover` 的桌面端会列出本机程序，并通过选中的已校验版本查询模型和强度。仅有 GUI 或校验未通过的程序不可选。首选程序未通过校验时请手动选择其他已核实版本。保存所选程序的绝对路径后，启动仍会复核文件。新建连接时，从本机登录切换到隔离登录会撤回自动填入的路径，保留手填或明确选择的程序。隔离登录的 Codex 要求 CLI `0.171.0`。

查询可能联网，不创建对话、不提交提示词、不代登录。返回列表可能来自官方缓存或服务商的模型目录。可展开隐藏项或查看某个模型的强度。未返回档位时沿用程序设置。若未登录、超时、离线或程序不支持查询，可继续使用已保存的模型、建议或手填。首次查询超时时，点“重新获取”可再次加载安装版本和模型。StarsCode 不会因为查询失败而更换程序、账号或服务商。

`official_cli_check` 按已保存的 `driver` 和 `acp_profile` 确定产品，按 `executable` 定位安装。定位时检查受限 PATH、真实路径、工作区禁区及脚本解释器。检查不启动程序（包括 `--version`），不创建 HOME 或认证目录。`local.state` 可为 `detected`、`missing`、`unsafe`、`unknown` 或 `unsupported`。未指定 profile 的 ACP 和 HTTP 实例不支持版本检查。

- 隔离模式的 Codex 和 Claude Code 只读取安装目录中的 `package.json`。包名必须分别为 `@openai/codex` 和 `@anthropic-ai/claude-code`，`bin` 中对应的命令须指向解析出的同一文件，版本须为三段数字。找到了程序却无法确认绑定或版本时返回 `unknown`。
- Kimi Code 和所有本机登录实例只读原生文件，比对当前系统和架构的 SHA-256。`local.sha256` 只报告 `match`、`mismatch`、`unsupported_platform` 或 `unknown`，仅匹配才确认版本。其他产品为 `not_applicable`。

`verified_version` 是 StarsCode 已验证的版本，分别为 Codex `0.171.0`（Windows x64 本机登录按原生程序摘要也可匹配`0.177.1`（含桌面版随附程序） 或 `0.177.4`）、Claude Code `2.1.332`、Kimi Code `2.9.1` 和 Antigravity CLI `1.5.30`。本机版本与它相同、不同或无法确认时，`compatibility` 分别为 `verified`、`unverified` 或 `unknown`。[本机版本证据](../../internal/platform/agentenv/inspection.go)

默认 `check_upstream=false`，支持的产品返回 `upstream.state=not_checked`。显式设置 `check_upstream=true` 后只发一次匿名 HTTPS GET，最多 5 秒，解压后最多 1 MiB，不跟随重定向。Codex 和 Kimi Code 分别查询 GitHub 上 `openai/codex` 和 `MoonshotAI/kimi-code` 的最新正式发布，核对 `rust-v` 和 `@moonshot-ai/kimi-code@` 标签前缀。Antigravity CLI 查询 GitHub 上 `google-antigravity/antigravity-cli` 的最新正式发布。Claude Code 查询 npm 的 `@anthropic-ai/claude-code/latest` 并核对包名。

查到稳定版时上游状态为 `available`，查询失败时为 `unknown` 并保留本机结果。整个操作取消或到期则返回命令错误。`update_available` 仅在本机和上游版本均可比较时按 SemVer 判断上游是否较新，否则为 `null`。更新提示不会触发下载或安装，也不改变 Driver 启动时的版本和权限要求。[上游查询与比较](../../internal/agentrelease/release.go)

## 推理强度与可选档位

`provider.<id>.supported_efforts` 给每个**精确模型键**列出可显式选择的档位，例如 `"supported_efforts":{"vendor/chat":["medium","high"]}`。这里的键是 `实例/vendor/chat` 中的 `vendor/chat`，区分大小写，不能用服务端实际模型 ID 或其他实例的同名条目替代。数组内的值必须非空、不重复。

- Native 只接受 `openai-chat` 或 `openai-responses` 的 `models` 目录键。普通模型偏好仍用 `models.<key>.reasoningEffort`。
- Codex 和 Claude Code 只接受 `model_ids` 已添加的原始 ID。Claude Code 可声明 `low`、`medium`、`high`、`xhigh`、`max`。Codex 还可声明 `none`、`minimal`、`ultra`、`persistent`。只填该模型确实支持的子集。删除目录键时相应档位也会移除。
- `reasoningEffort` 和 `model_efforts` 是偏好，不能推出其他可用强度。没有清单或列表为空时，普通根轮与[普通子任务](tools.md#普通任务分派)只能继承。角色候选使用自己的[绑定与强度](#新建与编辑角色)，工作流按节点冻结。Antigravity CLI 的强度变体仍使用原始模型 ID。

在桌面端使用本机登录的 Codex 或 Claude Code 查询目录，成功获取模型列表后，保存时可随已添加的 ID 写入已报告的档位。需要 `config_manage`、`official_local_auth`、`official_models_discover` 和 `turn_effort`。查询本身不写入。查询失败或离线编辑时，同一来源保留仍在目录中的模型档位。更换驱动、官方程序或登录范围会清除原来源的档位，保存时可同时写入新来源的清单。[官方目录保存](../../desktop/ui/src/official-discovery.ts)

[普通对话](installation.md#选择下一轮模型)可在发送前为这一次选档。没有显式选择时用模型设置或后端默认，下一轮重新按此规则处理。已绑定角色、群星节点和续接的子任务不接受这种覆盖。

[校验](../../internal/providerconfig/official.go) · [目录与快照](../../internal/providerconfig/view.go) · [配置示例](../../configs/agent.json.example)

## 模型角色

顶层 `models` 按用途配置默认模型，值为 `provider/model`，空值视为未配置。主模型由顶层 `model` 指定，填写 `models.main` 会导致配置加载失败。

保存配置时，Core 检查所有已绑定的用途槽，包括已关闭的功能。主模型可使用 Native、Codex、Claude Code、Kimi ACP 或 Antigravity CLI。`subagent` 和 `web` 可使用 Native、Codex 或 Claude Code，`compact` 仅支持 Native，`image` 仅支持开启 `imageOutput` 的 Native Responses 目录项。不支持的组合返回 `config_invalid`。

| key | 用途 | 未配置时 |
| --- | --- | --- |
| `subagent` | 非 web 子会话的默认模型及 web 子会话的回退 | 父会话模型 |
| `compact` | 通用摘要压缩 | 当前会话模型 |
| `web` | web 子会话 | subagent → 父会话模型 |
| `image` | 普通对话专用绘图模型 | 仅当本轮会话模型自身具备同样的绘图能力时使用它 |

加载快照时解析已启用功能对应的用途槽凭证和模型设置。`models.subagent` 受 task 控制，`models.web` 需要 task 和 web 均启用，`models.compact` 受 `chat.compaction.enabled` 控制。未配置的用途槽按表回退。新会话和独立预检要求已启用的压缩目标可用。

每段 Native 会话固定首轮的文本摘要目标。首轮未设置 `models.compact` 或关闭自动压缩时，目标是当时的主模型。后来开启压缩也只向它发送摘要请求。新增、改选或清空压缩槽只影响新会话和确认交接后的新段。原目标仍可用时，旧会话可继续使用它，其他新选目标缺钥不会阻断旧会话。原目标被删、改址或实际模型变化时暂停续聊。只换密钥时下一轮使用新值。

**专用绘图**。在“设置 → 已添加 → 更改默认与用途 → 高级用途绑定”中填写完整引用，例如 `"models":{"image":"art/studio"}`。须先在 `art` 实例为 `studio` 启用 `imageOutput`。留空或省略 `image` 时，Core 只检查当前生效的会话模型能否自绘。选择的是聊天模型，即使配置专用模型，普通聊天也不会改投。绘图另有[数据与计费边界](installation.md#绘图预览与另存)。

每个会话段固定绘图授权上限及专用目标。新增或更换用途绑定不会将旧对话改投新目标。新会话或已确认的交接使用新段，首轮未获权的会话不能借续聊提权。新段中专用目标缺少密钥会禁用绘图，仍可正常进行符合条件的文字对话。已绑定的专用目标被删、改址、丢失凭据或失去绘图能力会阻断续聊，请恢复原目标或新建对话。单独换钥按连接规则生效。未配置专用目标时，显式换模按新的生效模型重新判断自绘能力。[目标核验](../../internal/providerconfig/media.go) · [按段绑定](../../internal/core/drawing_binding.go) · [续聊核验](../../internal/core/session_binding.go)

未选角色模板的新子会话显式指定的 `task.model` 须命中[当轮可用目录](tools.md#普通任务分派)，优先于用途槽。续接子会话保留已绑定模型与强度，不再传入选模参数。网页搜索后端由 `chat.web.search` 控制。CLI / TUI 模型选择规则见[使用说明](usage.md)。

## 任务角色

顶层 `roles` 是可省略的字符串数组，例如 `"roles": ["reviewer"]`。名称区分大小写，须匹配 `^[a-z][a-z0-9_-]{0,63}$`。非法名称、重复条目以及使用内置保留名 `general`、`explore`、`web` 都会导致配置加载失败，Core 返回 `config_error`。[角色校验](../../internal/providerconfig/resolve.go)

自定义任务角色可通过 Core 的 `start_turn.role` 或工具的 `task.kind` 选择，沿用所在节点的默认模型和权限计算。未选模板和角色时默认 `general`，`explore` 始终只读。`web` 是子任务角色，需同时启用 task 和 web。[轮次准入](architecture.md#driver-生命周期与轮次准入) · [子任务工具](tools.md)

## 模板作用域与版本

角色模板和工作流模板分别存为 `profiles/profile-<profile_id>.json` 和 `workflows/workflow-<workflow_id>.json`。同 ID 选优先级最高的 `active` 完整文件，不合并字段。`archived` 只撤下所在层。[目录校验](../../internal/templatestore/files.go) · [模板接口与预检](architecture.md#模板接口与预检)

| 作用域（从低到高） | 基础目录 | 适用范围 |
| --- | --- | --- |
| `global` | `<config>/` | 跨项目复用 |
| `workspace` | `<config>/workspaces/<key>/` | 私有模板。`key` 是已核验目录身份的 SHA-256，同目录别名共用，不同检出分开 |
| `project` | `<workspace>/.starscode/` | 可随项目共享。只放公开声明与提示词，勿放凭据、`{env:…}`、`{file:…}`、宿主路径、启动参数或 Provider 配置 |

文件为单个 UTF-8 JSON 对象，`schema_version` 为 `1`，原文件和规范化结果各限 128 KiB，拒绝未知字段和重复键。ID 须匹配 `^[a-z][a-z0-9_-]{0,63}$`，模板 ID 与文件名一致。Core 从目录确定 `scope`，对规范化 JSON 计算小写 SHA-256 作为 `revision`，两者均不写入模板顶层。角色权限与模态排序，提示词的 CRLF 转为 LF。图按 ID 排序并补齐默认值，显示名、状态和布局也参与版本计算。模板路径拒绝链接、重定向及项目目标与私有配置目录重叠。[角色编码](../../internal/agentprofile/codec.go) · [图编码](../../internal/workflow/codec.go)

## 角色模板

角色模板可以复用提示词、模型绑定和权限上限。[开始新对话](installation.md#在新对话中选用角色)用**恒星**（`kind=star`），子任务用**行星**（`kind=planet`）。[示例](../../configs/agent-profile.json.example)中的 `code-review` 是只读审查行星，使用前需在 `roles` 声明 `reviewer`。[角色 Schema](../../configs/agent-profile.schema.json)

### 浏览与预检角色

在 Windows 桌面端点“设置 → 恒星与行星”或侧栏的“恒星与行星”。多个角色可绑定同一实例上的模型，各自保留提示词、职责和权限。未打开项目时只可访问“全局”。[打开项目](installation.md#查看线程与任务树)后，“有效”按**项目 → 工作区 → 全局**的顺序，为每个 ID 取第一份已启用的完整模板。切到[具体层](#模板作用域与版本)还可看已归档或被遮蔽的版本。文件损坏或项目覆盖违规时，分层读取也可能失败。

列表按 ID 升序显示来源层、状态、遮蔽关系和版本前 12 位，用“上一页”“下一页”翻页。点一项查看种类、职责、初始提示词、模型绑定、权限和完整版本。窗口按来源层、ID 和版本（`profile_ref={scope,profile_id,revision}`）核对详情。若版本已变，请刷新角色目录后重选。

点“预检”检查当前项目中已保存且生效的版本。窗口只检查文本输入和输出，不传父调用。结果显示“配置预览”或“运行快照”、权限上限、结论和原因。若已解析出模型，还可核对请求模式、生效模式和生效权限。行星缺少父调用时可显示“有条件”（`parent_required`），已知限制会直接显示“已拒绝”。预检不会固定快照、选用角色或启动任务。[预检规则](architecture.md#模板接口与预检)

这些操作独立于 `config_manage`。浏览需 `agent_profiles_read`，预检另需 `agent_profiles_use`。写入需持久 Core 的 `agent_profiles_manage`。只有管理权限时可在具体层新建，无法查看或修改已有角色。[桌面桥](architecture.md#windows-桌面桥)

### 新建与编辑角色

在“恒星与行星”中切到“全局”“工作区”或“项目”，点“新建”，或打开已有角色点“编辑”。例如，已配置 Native 主模型时，可新建恒星 `read-project`，填写显示名，保留默认的通用职责、只读模式、空权限、继承工作目录、默认槽和文本输入输出。

| 表单 | 填写方法 |
| --- | --- |
| 角色 ID、显示名、种类 | 同一层的 ID 须唯一，编辑时只读。显示名必填。按根任务或子任务选择恒星或行星。 |
| 职责与初始提示词 | 选 `general`、`explore`、`web`（仅子任务），或点“自定义职责…”填写已配置的[任务角色](#任务角色)。`role` 用于查找角色规则，`initial_prompt` 可留空，参与[运行规则](skills.md#运行规则)合成。 |
| 模型绑定 | “使用默认槽”（`{"slot":"default"}`）让恒星取主模型，行星按职责查[用途槽](#模型角色)，缺省时回退到父模型。选“指定后端和模型”后，可点“从已保存目录选择”（需 `config_catalog`），也可手填后端 `native` 和完整引用 `router/vendor/chat`。仅第一个 `/` 分隔实例与模型。 |
| 请求模式与权限上限 | `mode` 选 `plan` 或 `agent`。`permission_ceiling` 可勾选写文件、Shell、MCP、子任务（`file_write`、`shell`、`mcp`、`task`）。**全不勾选即四项全禁**（`[]`）。勾选只设上限，实际权限由 Core 核定。 |
| 工作目录 | 恒星选“继承工作目录”（`worktree=inherit`）。“独立检出”（`isolated`）仅供持久 Core 中可写的 Native 行星使用，禁用 Shell 和 MCP。[权限与隔离](architecture.md#core-同级-worktree) |
| 输入与输出 | `input_modalities`、`output_modalities` 各至少选一项，默认均为 `["text"]`。可声明图片或视频，但不能扩展模型能力。桌面新对话需两边都保留文本。 |

**给角色设置多个模型。** 连接支持 `profile_model_candidates` 时，选“指定后端和模型”，填好首选后点“添加备用”。选中一项可编辑、上移、下移或删除。第一项始终是首选。保存前核对每项的实例、模型键和推理强度。使用默认槽的角色只能继承，不能同时保存备用项或独立强度。

如果角色已设置备用模型或独立推理强度，缺少该能力的客户端无法覆盖它。保存时遇到 `unsupported_command`，请用支持角色候选的客户端连接支持该能力的 Core，重新打开角色后再编辑。

在角色文件中，`binding` 指定首选，`fallbacks` 按尝试顺序列出备用项。下面的片段假设两个实例都已配置，首选使用支持推理强度的 OpenAI 兼容协议。

```json
{
  "binding": { "driver": "native", "model": "router/vendor/chat", "effort": "high" },
  "fallbacks": [
    { "driver": "native", "model": "backup/review" }
  ]
}
```

每项的 `effort` 只影响该次调用。留空时取模型偏好，未配置偏好就由后端决定。可单独指定强度的后端包括 Native 的 OpenAI Chat 和 Responses、Codex、Claude Code。两个候选的后端、引用和强度不能全部相同。实际解析为同一实例、同一模型 ID 和同一强度的项只尝试一次。

若使用目录选模，桌面提交前会逐项核对已保存的模型键和后端。目录已变化且该键不可用时，会保留草稿供重新选择。手填引用保存时核对实例和后端，新会话启动时按已保存的配置重新核验。

**预检和首次选择。** 按顺序选择模型时，Core 可跳过已确认缺失的实例、封闭目录中的模型键、凭据引用或官方程序。模型发现列表没列出某个名称，单凭这一点不会跳过它。配置错误、权限不足或不支持所需模态时停止。候选全部用尽会提示 `profile_candidates_exhausted`，请检查角色和对应连接。群星启动时按节点分别选定模型，派发和返工沿用[冻结结果](database.md#工作流实例与产物)。

**请求发出后何时换用备用模型？** 这项功能只用于普通新会话或新子任务首次执行多模型角色时。Native 直连的首次推理因限流或配额不足被拒绝，且[响应能证明请求尚未执行](provider-protocols.md#原始状态、压缩与错误)时，Core 才会按顺序尝试下一项。每次被服务拒绝消耗一步，沿用原任务和剩余预算。切换前会重新核对权限、工作目录和模型能力。

已收到输出、思考或用量，已使用工具、发起审批或派发任务时，Core 不会重发请求。取消、超时、断流、结果不明以及绘图和视频请求也不会重发。仅注册绘图工具不算已调用。候选切换会重新核对所选模型的工具与绘图能力，发出绘图请求后不会改用备用项。

官方程序没有提供这种未执行证明。Claude 自身的模型回退会单独提示。续聊和续接子任务沿用最后生效的模型与强度，不会从首选重新尝试。

普通子任务和 `profile_preflight` 按文本输入、文本输出检查。普通根轮按本次附件、待回放输入和请求的输出检查，工作流按实际端口检查。不支持所需模态时返回 `modality_unsupported`。[准入检查](../../internal/core/media_capabilities.go)

**要让主 Agent 自动选择行星，** 请把角色保存到全局或工作区，启用它并保留文本输入和输出。主 Agent 需要有派发权限。每轮的[可用目录](tools.md#普通任务分派)会排除被项目同名角色遮蔽的模板。

**项目角色可随 Git 分享。** 项目角色只供手选和群星使用。勿填凭据或本机配置。覆盖同 ID 的工作区或全局角色时，须沿用最近一层已启用版本的种类、职责、首选和所有备用项（含顺序与强度）以及目录策略，模式与权限只能收窄。换绑请用新 ID 并显式选择。[覆盖校验](../../internal/agentprofile/resolve.go)

填好后点“新建…”或“保存…”，核对工作区、物理层、角色 ID 和基准版本，再点“确认新建”或“确认保存”。新建要求该层尚无同 ID 文件（`absent`），编辑会整份替换所读版本。草稿不能预检，保存后仍需单独[选用角色](installation.md#在新对话中选用角色)。

### 归档与删除角色

在具体层打开角色，点“归档…”或“永久删除…”，核对目标和版本后分别点“确认归档”或“确认永久删除”。归档保留文件，编辑后仍为归档状态。要重新启用，点“恢复…” → “确认恢复”。永久删除无法撤销。

归档和删除只影响所选层。下层同 ID 的角色可能重新生效，恢复时又可能被遮蔽。请在“有效”中核对并重新选择，旧引用不会自动改绑。已有会话继续使用[冻结副本](database.md#轮次绑定与规则记录)。

### 核实角色写入结果

“重读原目标”需要角色读取权限（`agent_profiles_read`）。若连接已更换，请先核实原目标，再从目录重新打开后编辑。

- **版本冲突**（`profile_conflict`）时，点“重读原目标”对照当前文件与保留的草稿或原版本。新建可选“保留草稿，修改 ID”。编辑时若文件仍在且启用状态未变，可选“保留草稿，改用此版本编辑”，再手动合并需要的内容并确认保存。状态已变或文件已移除时，请返回目录重新选择。
- **操作结果未知**时，保留请求 ID，切勿重复提交。可点“暂时收起”，再从“查看操作”返回。回到原工作区并恢复读取权限后，点“重读原目标”核实该层文件，再点“已核实，返回目录”。重读不会重发写入。[角色管理](../../desktop/ui/src/profile-management.ts) · [编辑表单](../../desktop/ui/src/profile-editor.ts)

## 工作流模板

### 浏览与预检工作流

在 Windows 桌面端点左侧[“群星系统”](installation.md#管理工作流模板)。打开项目后，“有效”按项目、工作区、全局的顺序，取每个 ID 的首个活动版本。切到[具体层](#模板作用域与版本)还可查看归档、被遮蔽或引用失效的图。“上一页”“下一页”按 ID 翻页。点一项核对完整版本、预算、终点、节点和连线。若有效目录读取失败，可在具体层查找可安全读取的声明。

点“预检”只检查当前工作区已保存且生效的图。结果按节点列出可解析的后端、结论和原因。点结果或可定位的诊断可跳到相应节点、连线或字段。标识缺失或重复时请核对原声明。角色被更新、归档或遮蔽时，对应节点会显示“已拒绝”（`profile_conflict`），须自行核对并重选角色。父调用、独立检出或人工审批尚待确认时可显示“有条件”。

“配置预览”取自尚未加载的当前文件，“运行快照”对应当前已加载的保存版本。预检按实际端口核对模态，不固定快照，也不保证运行时准入。改稿、切换目标或重新连接后，请重新预检。[预检规则](architecture.md#模板接口与预检)

### 编辑工作流图

在具体层点“新建”或打开已有工作流点“编辑”。只有管理权限而没有读取权限时，只能新建。**项目层可随 Git 分享，勿填凭据、宿主路径或本机配置。** 覆盖同名活动宿主图时只能改显示名、布局或降低预算。

1. 在“工作流与预算”填写 ID、显示名和次数上限。已有图的 ID 只读。新图的默认重试、单边返工上限、总尝试上限分别为 0、2、64。
2. 点“添加恒星”“添加行星”或“添加人工门”。为恒星和行星选择对应模板，核对种类、模态、权限和提示词后点“绑定此版本”。候选只从图所在层及更低层取同 ID 的最高活动版本。图通过精确版本引用角色。缺少角色读取权限时仍可看原引用，不能选择新角色。

   在“节点模型”中选择已保存的模型，或点“恢复继承”。同一角色可在不同节点使用不同模型，不会改动角色模板。角色已固定模型时不能覆盖，人工门没有模型。节点的可选 `model` 是完整的 `实例 ID/模型键`。恒星优先使用[本次启动选择](installation.md#启动工作流)，其次使用图中的模型，最后使用主模型。行星优先使用节点模型，否则按[用途槽](#模型角色)回退到首次恒星模型。

3. 在节点属性中设置输入和输出端口，选中最后一个阶段并点“设为终点”。点“添加连线”，在画布点选端点或用下拉框选起点和目标，指定关系、连线 ID 及适用的端口或返工次数。点“确认添加”才写入草稿。在“连线”列表选中一条可修改或删除。按 `Esc` 取消正在编辑的连线。
4. 用“节点属性”或“连线”收起和展开侧面板。拖动节点或聚焦画布中的节点后用方向键移动，按住 `Shift` 微调。自动排布只供查看，移动后的位置随图保存并参与版本计算。改节点或端口 ID 时，编辑器同步更新归属明确的引用。删除前请核对关联连线和终点。
5. 点“新建…”或“保存…”，核对工作区、物理层、ID、基准版本和整张图，再点“确认新建”或“确认保存”。先确认或取消未完成的连线。未保存的改动不能预检。保存后请从“有效”重选并预检。点“返回”时可保留或明确放弃改动，关窗不会保存草稿。

### 核实工作流写入结果

在具体层点“归档…”保留文件，或点“永久删除…”移除文件，分别核对目标后确认。即使角色已失效，也能按图自身版本撤下。下层同 ID 的活动图可能重新生效。编辑归档图会保留归档状态，须单独点“恢复…” → “确认恢复”才重新启用。已启动实例沿用[冻结副本](database.md#工作流实例与产物)。

- **操作成功**后，有读取权限时窗口重读原层，有工作区时还会核对有效版本。重读不会自动改选工作流。
- **版本冲突**（`workflow_conflict`）或连接更换后，可点“查看草稿”检查画布和未确认的连线。需要重新连接或切回原工作区时，点“暂时收起”，再从“查看操作”返回。恢复读取权限后，点“重读原目标”对照原物理层、同一 ID 的文件和草稿。
- **结果未知**时，保留原请求 ID，核实前切勿重复提交。重读只能确认当前文件，无法证明哪次操作改变了它。核实后可点“已核实，返回目录”，也可保留草稿继续编辑。
- **保留草稿**需要原工作区的管理权限。新建时若该层没有同 ID 文件，点“保留草稿，继续编辑”可沿用原 ID。已有同名文件时请修改 ID。尚未填写合法 ID 的新稿可直接继续填写。编辑已有图时，只有文件仍在且启用状态未变，才能选“保留草稿，改用此版本编辑”。请手动合并更改并重新确认，保存会整份替换刚核对的版本。

### 图结构与示例

[示例](../../configs/workflow.json.example)将起草、人工审阅和发布连成一张图。**保存前请用实际活动角色的完整 `profile_ref` 替换三处示例引用，示例版本均为占位值。** 示例节点默认继承。要单独指定起草模型，可在使用默认槽角色的 `draft` 节点添加 `"model": "deepseek1/deepseek-chat"`，按实际配置替换实例和模型键。保存只认本层及更低层的有效角色，预检和启动按目标工作区全部三层核对。模板只定义图和上限，运行进度、用量和决策保存在实例中。[工作流 Schema](../../configs/workflow.schema.json) · [引用解析](../../internal/workflow/store.go)

通过本机 IPC 取有效版本 `workflow_ref={scope,workflow_id,revision}`，可先用 `workflow_preflight` 检查，再用 `workflow_start` 启动。示例中 `draft` 交付 `article` 文本后，`gate` 才能审阅。放行后 `publish` 取得同一版稿件，退回后恒星可选 `revise` 让 `draft` 重写并重新过门。[工作流运行与控制](architecture.md#工作流运行与控制) · [产物格式](tools.md#工作流监督)

每图最多 64 个节点、256 条边，节点 ID 和边 ID 各自唯一。恰有一个恒星、至少一个行星，两者均须引用同种类的角色。人工门 `human_gate` 表示需要人工决定，可收审阅输入，不能绑定角色、声明输出或自动重试。行星与人工门默认 `required=true`。

| 边 | 校验与含义 |
| --- | --- |
| `delegate` | 每颗行星恰有一条来自恒星的委派边。示例中的发布节点即使获委派，也仍依赖审阅和稿件。 |
| `precedes` | 指向行星或人工门，所有前置条件都要满足。 |
| `artifact` | `output_port` 和 `input_port` 的 `type_id`、`modality` 须一致，且模态符合对应角色的输出与输入声明。每个输入恰有一个生产者。 |
| `rework` | 行星或人工门只能退回 `precedes` 或 `artifact` 路径上的严格前驱行星。固定 `on=changes_requested`，同一对端点不重复，`max_reworks` 从 1 到每边上限。 |

去掉返工边后图须无环，所有节点从恒星可达。`terminal_ids` 至少列出一个非恒星终点，不能重复，终点不能再有阶段或产物后继。每个必经阶段须能抵达某个终点或自身就是终点。

`limits` 三项必填。默认重试数 `default_node_retries` 和单边返工上限 `max_reworks_per_edge` 各为 0–8，行星可用 `max_retries`（0–8）覆盖默认值。`max_total_attempts` 为 1–1024，至少覆盖恒星一次、各终点及其全部前置中的每颗行星各一次。项目覆盖最近的同名活动宿主图只可改显示名、布局或降低预算，不能替换角色引用、删门或提高节点和边的有效额度。[图与预算校验](../../internal/workflow/validate.go)

### 媒体端口示例

把下表中的字段分别合入角色模板和工作流节点，省略的模态字段沿用文本默认值。恒星保留 `task` 权限，三颗行星分别绑定开启对应能力的 Native 模型。角色更新后用新的 `profile_ref` 保存图。

| 节点 | 角色字段 | 节点端口 |
| --- | --- | --- |
| 恒星 `supervisor` | `{"output_modalities":["text","video"]}` | `{"outputs":[{"port_id":"clip","type_id":"footage","modality":"video"}]}` |
| 视频分析 `analyze` | `{"input_modalities":["text","video"]}` | `{"inputs":[{"port_id":"clip","type_id":"footage","modality":"video"}],"outputs":[{"port_id":"brief","type_id":"summary","modality":"text"}]}` |
| 绘图 `draw` | `{"output_modalities":["text","image"]}` | `{"inputs":[{"port_id":"brief","type_id":"summary","modality":"text"}],"outputs":[{"port_id":"cover","type_id":"poster","modality":"image"}]}` |
| 识图 `inspect` | `{"input_modalities":["text","image"]}` | `{"inputs":[{"port_id":"cover","type_id":"poster","modality":"image"}]}` |

从恒星到每颗行星各连一条 `delegate` 边。用 `artifact` 边依次连接同名端口 `clip`、`brief`、`cover`，以 `inspect` 为终点。在桌面[启动工作流](installation.md#启动工作流)时按提示选择一个视频种子，窗口提交 `seed_attachment`，其中 `port_id` 为 `clip`，`media_id` 取视频提交回执。恒星只转交视频，分析行星把文字摘要交给绘图行星，识图行星接收本次生成的图片。[端口要求](../../internal/workflow/execution.go) · [种子与交付](tools.md#工作流监督)

## chat

以下字段相对于 `chat`；均可省略，模板项的 template 除外。

| 字段 | 默认值 | 约束 |
| --- | --- | --- |
| `max_iterations` | `0` | 整数 0–256。省略或设为 0 时不限步数。正数限制 Native 本次提交共享的逻辑模型请求数，Core 对 Codex、Claude 和 ACP 调用拒绝有限步数 |
| `max_duration` | `"30m"` | Go duration 字符串，范围 1 秒至 24 小时（含边界），如 `"1.5s"`、`"1m30s"`。人工交互期间仅暂停发起调用的有效耗时 |
| `repeat_limit` | `3` | 整数 2–8。相同工具批次连续达到此次数，或两个不同批次交替达到此对数，结束当前 Native 会话运行 |
| `compaction.enabled` | `true` | 控制 Native 自动压缩和超限重试。基础上下文打包始终启用 |
| `skills.enabled` | `true` | 技能发现、有界提示词目录、工具、补全和技能 slash 展开。规则与 `chat.commands` 独立可用 |
| `task.enabled` | `true` | 子任务工具和委派提示 |
| `task.max_concurrency` | `2` | 整数 1–16。同一 Core 代次内所有工作区和任务树共用这些执行槽，由同一 FIFO 队列发放 |
| `task.max_depth` | `1` | 根深度为 0。默认只有主 Agent 可以派发。设为 0 禁止派发，设为 2–8 允许在已有权限内多层派发 |
| `task.max_tree_nodes` | `128` | 整数 1–256。Core 按节点 ID 跨轮去重计数，包含根节点 |
| `web.enabled` | `true` | 内置网页工具、web 子任务入口及搜索后端初始化 |
| `commands.<name>.description` | 空 | 模板说明 |
| `commands.<name>.template` | 必填 | 非空，最多 8000 字符；见[模板规则](skills.md) |
| `web.search` | `ddg` | `ddg`、`searxng`、`tavily` |
| `web.searxng_url` | 空 | searxng 必填 HTTP(S) 基址，无 userinfo；末尾追加 `/search`，勿带尾斜杠或查询参数 |
| `web.tavily_key` | 空 | tavily 必填密钥 |

省略 `chat`、使用 `chat: null` 或省略单项时使用默认值。三个运行上限字段的显式 `null` 和错型值都会报错。Native 每次用户提交新建预算，父会话、子任务和自动压缩共享。TUI 的 `/compact` 仅提示使用自动压缩。Codex、Claude 和 ACP 根轮受 `max_duration` 和已设置的 IPC 墙钟截止约束，子任务受祖先余量及更早的截止约束。[执行流程](architecture.md#执行流程) · [Core 任务树准入](architecture.md#core-任务树准入) · [本机 IPC 线协议](architecture.md#本机-ipc-线协议)

每次加载配置都会校验 `chat.task.max_concurrency`、`chat.task.max_depth` 和 `chat.task.max_tree_nodes`，包括 `chat.task.enabled` 为 `false` 时。显式 `null`、非整数或越界值会导致配置加载失败，Core 返回 `config_error`。深度和节点数上限在建树时冻结。所有工作区和版本共享本代 Core 首次成功加载时确定的执行槽数，调整槽数须重启 Core。[Core 任务树准入](architecture.md#core-任务树准入) · [执行槽调度](architecture.md#core-执行槽调度)

启用技能后，提示词目录额度由本轮初始输入预算和工具定义大小计算。完整目录可通过技能工具及显式技能命令访问。见[技能目录额度](skills.md#文件技能)。

关闭可选能力会跳过对应装配与工具注册。已有会话与迁移历史继续保留。

## MCP

`mcp.enabled` 默认为 true。设为 false 时不校验服务依赖、不解析其密钥、不注册工具或创建连接；JSON 字段和类型仍严格解码。

每个服务位于 `mcp.servers.<name>`，名称只含字母、数字、`_`、`-`。

| 字段 | 用途 |
| --- | --- |
| `type` | `stdio`、`http`、`sse`、`remote`；运行时另接受 local 作为 stdio 别名；省略时有 command 则 stdio，仅有 url 则 remote |
| `command`、`args`、`env` | stdio 的程序（必填）、参数数组、环境覆盖值 |
| `url`、`headers` | 远端必填的绝对 HTTP(S) URL、请求头 |

`http` 使用 Streamable HTTP；`sse` 使用 HTTP+SSE；`remote` 先尝试前者，仅在确认不受支持时回退。首次调用时连接，按会话 / 服务复用，失败连接失效，Engine 退出时关闭；连接初始化限时 15 秒。stdio 调用取消或超时时关闭管道、终止进程树并等待回收；下次调用重新连接。plan 禁止连接和调用，见[工具](tools.md)。

## 模型元数据

每份运行快照从自己的配置目录读取 `<config>/cache/models.dev.json`，不自动联网。缓存须可解析、大小不超过 2 MiB 且条目数不少于内嵌目录，否则使用内嵌目录。旧版全量缓存仍可读取。

`model_metadata_refresh` 和独立的 [`starscode models refresh`](usage.md#模型列表与刷新) 都向 `https://models.dev/models.json` 发起匿名 GET，不携带 Provider 凭据，不跟随重定向。只接受 HTTP 200、解压后不超过 2 MiB 的 UTF-8 JSON 目录。每项的键和 `id` 须非空，`limit.context` 必填，上下文和输出上限均须在非负 `int64` 范围内，至少一项的上下文窗口须为正。`model_count` 按规范化后的 ID 去重计算。

通过校验且数量达标后，先写入同目录临时文件、同步并关闭，再原子替换缓存。成功时 IPC 返回 `cache=stored`、`effective_for=next_snapshot`。去重后少于内嵌条目数或写入失败时，返回 `cache=unchanged`、`effective_for=none`，原因分别为 `catalog_too_small` 和 `cache_write_failed`。无效响应、超限或发布前取消也保留旧缓存。

刷新不改 Provider 配置、凭据或配置版本。新构建的配置快照读取当时的缓存。单独刷新缓存不会让 Core 重建已加载的快照，需要重启才能采用新限额。沿用原快照的轮次仍按原限额运行，包括首次解析的透传模型和 Anthropic 输出上限回退。[快照构造](../../internal/providerconfig/snapshot.go) · [Anthropic 请求](../../internal/providers/anthropic/provider.go)

内嵌快照刷新脚本保留 `id`、`limit.context` 和 `limit.output`，校验模型 ID 和 `int64` 上限。最终目录至少有一个正上下文窗口才会原子替换快照。零窗口条目也会保留，查询未命中正窗口时回退默认值。 [刷新脚本](../../scripts/refresh-modelcatalog.sh) · [模型目录](../../internal/modelcatalog/) · [刷新运行时缓存](../../internal/modelcatalog/refresh.go)
