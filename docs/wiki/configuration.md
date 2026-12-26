# 配置与模型

源码：[类型](../../internal/providerconfig/types.go)、[配置快照](../../internal/providerconfig/snapshot.go)、[解析](../../internal/providerconfig/resolve.go)、[chat 设置](../../internal/providerconfig/settings.go)。另见[配置示例](../../configs/agent.json.example)和 [JSON Schema](../../configs/agent.schema.json)。

## 加载与密钥

- 桌面端、持久和临时 TUI、轮次 CLI 都使用 `STARSCODE_HOME` 指定配置目录，默认 `~/.starscode`。相对路径基于启动目录。`--config-dir` 是内部 `core serve` 的专用参数。provider 配置只从配置目录加载。
- 优先 `agent.local.json`，其次 `agent.json`，两者不合并。配置文件最多 1 MiB，须为单个 UTF-8 JSON 对象，拒绝未知字段和重复键。
- 可选 `<config>/env` 使用 `KEY=value`，支持行首注释、`export ` 和一层引号，不执行 shell 展开。文件内容解析为本次加载的私有查找表，宿主进程环境保持原样。解析 Native 的 Provider、MCP 和 Web 配置中的 `{env:NAME}` 时，优先采用非空进程环境值，其次查表。[env 文件加载](../../internal/providerconfig/envfile.go) · [引用解析](../../internal/providerconfig/resolve.go)
- [持久 TUI](usage.md#tui-操作) 和 [Windows 桌面端](installation.md#配置与启动)支持首次设置。即使配置目录或两份 JSON 都不存在，也可启动持久 Core。启动本身不补模板，发送任务前仍需可用的配置。轮次 CLI 冷启动和临时模式仍要求已有配置。手工配置时可用 `starscode config validate` 补齐缺失的模板。[首次启动](installation.md#首次启动)
- provider 的 `apiKey` / `headers`、MCP 的 `env` / `headers`、当前搜索后端的 `searxng_url` / `tavily_key` 支持整个值为 `{env:NAME}` 或 `{file:path}`。相对文件基于配置目录，不支持嵌入字符串，认证头的引用值应包含完整 `Bearer ...`。读取凭据文件失败时，诊断只说明文件不存在、权限不足等原因，省略文件路径。
- 即使主模型缺密钥，仍可在 TUI 查看根树，通过 `Ctrl+L` 或 `/model` 暂存其他模型。缺凭据的可选 Native 模型也可暂存合法引用。
- 全局默认 HTTP 模型引用的密钥缺失时，明确选用其他可用模型仍可发起对话。角色或工作流已指定其他模型时也遵循此规则。切换不改全局默认。选择缺少凭据的模型或恢复继承后实际用到它时，Core 仍会拒绝请求。全局配置和模型声明须符合格式。未使用的 MCP 服务缺少凭据、压缩或绘图目标不可用时，仍可发起普通文字对话。
- Core 在每轮开始或交接预览时核对活动 JSON、`env` 和凭据引用。新对话、角色首轮和工作流启动采用当时已保存的配置。运行中的轮次及其子任务、压缩、网页和媒体调用共用该轮的快照。配置错误或所选模型不可用时会报错，不回退到之前的配置。禁用的 web / MCP 不解析专用密钥引用，未知 JSON 字段会报错。适配器按模型引用惰性创建。已启用的技能在每次运行开始发现，正文按需读取。[Core 生命周期](architecture.md#core-生命周期) · [文件技能](skills.md#文件技能)

TUI 可先连接已有 Core。模型选择器和 Native 补全从同一配置目录只读加载本地候选，读取失败时仍可手输模型，并通过已有 Core 查看轮次、发送消息及应答已协商的待项。轮次配置由 Core 校验。在持久 TUI 用 `/model manage` [管理实例、模型与凭据](usage.md#管理实例与凭据)，核对修改范围后手动确认。

桌面端[选择下一轮模型](installation.md#选择下一轮模型)时，通过 `config_catalog(view=running)` 查询本机 Core。目录列出新会话的候选。当前版本尚未加载时显示“新会话预览”，加载后显示“新会话已加载”。刷新目录只读取本机数据。已有会话按原绑定续聊，选择器不探测账号。选择模型需要 `turn_selection`，只改当前草稿，不会改写主模型或凭据。目录不可用时仍可手填后端和完整模型引用。

全局 `<config>` 和项目 `<workspace>/.starscode` 各可放置默认规则文件（文件名 `AGENTS`，扩展名 `.md`），并用各自的 `agents/index.json` 配置 Provider 实例、完整模型引用和任务角色的规则。主任务和子任务在每次模型尝试开始时读取规则。[运行规则](skills.md#运行规则) · [规则索引 Schema](../../configs/agents-index.schema.json)

`starscode config validate` 始终校验全局主模型和已启用功能依赖。即使能用其他模型发起对话，主模型缺少所需密钥时，校验仍会失败。其他不可用模型的原因写入 stderr。此命令只检查本地配置，不验证远端认证或模型能力，也不逐个创建适配器。JSON 结构错误、未知字段、非法任务角色名或模型用途槽引用格式错误仍会拒绝加载。

运行快照在构建模型列表时解析模型引用，主模型与已启用模型用途槽的校验复用同一结果。离线 `starscode models` 使用模型引用列表，涵盖主模型、用途槽模型和 provider 目录模型，无需解析密钥。用途槽模型包括仅由用途槽引用的透传模型。 [ListModelRefs](../../internal/providerconfig/load.go)

## 本机配置管理

[Windows 桌面端](installation.md#配置与启动)连接支持 `profiles` 的持久 Core 后即可管理本机配置，无需打开项目。两份配置都缺失时，可跟随“首次设置”添加主模型，或稍后打开 **设置 → 模型与连接**。也可从[对话模型选择器](installation.md#选择下一轮模型)点“添加模型”或“模型与连接”。保存只修改本机文件，不发起模型调用。

### 桌面设置

“设置”以浮层打开。左边选分类，右边编辑。可用方向键移动并按 `Enter` 进入分类，或从[命令面板](installation.md#命令面板)直达。点右上角 **×**、点击浮层外的遮罩或按 `Esc` 可关闭。打开选择器、子页或确认框时，先按 `Esc` 逐级返回。

在 **模型与连接** 中，左侧始终列出“官方 Agent”“直连 API”“其他 ACP”三组产品。搜索产品、连接名、实例 ID、后端或模型，点产品查看右侧详情。已有连接时，在名称旁的下拉框切换实例。要再加一个，选“＋ 新建连接”。尚未配置的产品可直接点选新建。

- 核对实例 ID，再点右侧的“已启用”或“已停用”切换状态。在“连接与权限”管理登录、凭据和程序，其他选项见“高级设置”。
- 在“模型目录”打开或关闭模型行的开关，按提示确认添加或移出。支持的模型可在行内调强度。对已保存或已绑定的模型，可点星形按钮设为默认主模型，或点“编辑提示词”进入[模型提示词](skills.md#模型提示词)。
- 桌面连接持久 Core 后就会按授权[检查实例与发现模型](#检查实例与发现模型)，可能启动本机程序并联网。打开设置或切换已保存的实例不会额外发起远端查询。

已有配置的有效修改会[自动保存](#自动保存与编辑草稿)。新建连接或模型、修改凭据等仍需确认。要调整不同用途的全局默认模型，在对话输入区打开 **Agent 选项 → [默认分配](#默认分配)**。

其他设置中可[管理归档会话](installation.md#改名与删除会话)、查看工具权限和[诊断日志](installation.md#查看诊断日志)、调整[工作台偏好](#工作台偏好)。[桌面更新](installation.md#桌面应用内更新)在“关于”中。断开 Core 后仍可调整外观或查看“关于”。

每个 `provider` 实例都支持以下字段。省略未编辑的字段会保留原值，布尔值可显式保存为 `false`。同一产品可添加多个实例，模型引用始终使用实例 ID。

| 字段 | 省略时 | 保存后的效果 |
| --- | --- | --- |
| `display_name` | 实例 ID | 只改显示名称，清空后重新使用实例 ID |
| `enabled` | `true` | 停用后仍可编辑，已运行的轮次继续。阻止新执行和续接，排除该实例的候选。原绑定保留，可在[默认分配](#默认分配)另选目标 |
| `usage_access` | `true` | 允许已启用实例查询支持的官方配额。关闭不影响模型与角色用量统计 |

**按实例授权配额查询。** 在官方实例的“连接与权限”中关闭“用量访问”，或停用实例。保存后 Core 立即清除该实例的内存配额缓存，拒绝后续配额查询，包括手动刷新。用量访问只控制配额读取，不授予登录、更新程序或修改凭据的权限。[配额显示](installation.md#用量与配额)与[模型限额](#模型元数据)相互独立。

删除入口使用红色描边，最终确认使用红色实心按钮。进入删除确认页时，焦点先落在“返回”或“取消”上。请核对目标和受影响的绑定再确认。

**[首次设置与新建连接](installation.md#配置与启动)。** 左侧直接点选产品，实例 ID 自动生成。在官方助手的模型目录中，按名称或 ID 搜索，打开模型行的开关即可加入目录。可以选多个模型。首次设置时，第一个选中的模型成为主模型，也可在其他已选行改选。移出主模型后，由仍在目录中最早选中的模型接替。新增连接时默认保留原主模型，勾选“同时设为新对话的默认主模型”才会切换。

[官方模型目录](../../desktop/ui/src/official-models.ts)支持手填原始模型 ID。选择推理强度时，该模型会自动加入目录。新建连接时，关闭模型行的开关会从本次选择中移除该模型和它的强度。

已保存的目录会自动读完各页。没有 `config_catalog` 或目录读取失败时，可展开“按 ID 或引用打开”，手填实例 ID 或完整模型引用。展开“版本详情”可对照保存版本和运行版本。输入区的[下一轮选择](installation.md#选择下一轮模型)只改草稿。

**从选择器添加模型。** 有目录和配置管理权限时，在支持创建的[模型选择器](installation.md#选择下一轮模型)中点“新建连接”，或进入实例点“添加到已有实例”。一次添加多个官方模型时，核对要带回原草稿的那一项，再点“创建并选用”。首次建立 HTTP 模型目录时按提示点“添加并选用”。需要另存本地密钥时，按[凭据步骤](#桌面凭据)核对并保存，点“完成并选用”。

窗口凭保存回执重读原目录，核对完整引用和当前用途后回填原字段。原草稿和附件保留。外层编辑仍按所在表单的规则保存，选用不会发送对话。取消、冲突、结果未知或来源已变时不回填。若提示已保存但无法核实，请在“模型与连接”核对后重选。取消选用不会撤销已保存的配置。[创建与回填](../../desktop/ui/src/model-choice.ts)

**返回与关闭。** 编辑模型时可点“返回”，从选择器创建时可点“取消选用”，首次设置可点“稍后配置”。切页或关闭设置时，会先处理排队中的自动保存。写入中请等待回执。未提交的修改按原对象保留为[编辑草稿](#自动保存与编辑草稿)，敏感输入可能需要重填。关闭不会撤销已生效的写入，也不会解除结果未知的请求。

| 操作 | 步骤 |
| --- | --- |
| 使用新连接 | 点尚未配置的产品，或在已有连接的下拉框选“＋ 新建连接”。也可手填新 ID 点“打开或新建”。“高级设置”可改 ID、变量名、请求头和路径等。新建不会覆盖同名连接。 |
| 复用官方连接 | 在“模型目录”选择程序返回的模型或离线建议，也可手填原始 ID，如 `kimi-code/kimi-for-coding`。新增条目要点“创建模型”。移出条目须确认，会清除对应的推理强度，保留已有用途绑定。 |
| 编辑实例 | 选择产品和实例，或输入已有实例 ID 点“打开或新建”。HTTP 直连可调整协议、基址和凭据引用。官方连接在“连接与权限”调整登录方式、程序位置或连接权限。用“选择程序…”选本机 `.exe`，或手填允许的程序路径。核对自动保存状态。 |
| 新建或编辑 HTTP 模型 | 选择候选或手填模型键。已保存的 Chat Completions 和 Responses 模型可在行内调强度。点“高级编辑”核对显示名、API 模型 ID、响应格式、媒体能力与[推理强度](#推理强度与可选档位)，按需调整温度和限额。新建时须确认，编辑已有条目会自动保存。 |
| 设置主模型 | 在已启用实例的模型行点“设为默认主模型”。保存成功后留在原目录，点回执中的“查看绑定”可核对[默认分配](#默认分配)。 |
| 删除实例或 HTTP 模型 | 点“删除实例…”或在模型高级编辑中点“删除模型…”。也可关闭已保存的 HTTP 模型行开关进入删除确认。核对目标、范围和受影响的绑定，包括未启用的用途。主模型须改绑，其他用途可改绑或清空。候选排除待删项及其别名。勾选“我已核对删除目标和绑定变更”后，点最终确认按钮即一并提交删除和绑定变更。 |

展开“程序来源与能力”，可核对所选程序、版本依据、登录与权限，以及当前连接下的续接、交接、审批、媒体和任务能力。通用 ACP 的版本和选项由程序自报。未检查或未报告时，不能据此推断可用。

官方模型目录最多保存 128 个不同的 ID。保存时可同时调整连接权限和对应模型的推理强度，不改程序、登录方式或用途绑定。移出目录后，已绑定的模型仍会出现在“模型目录”里，其他模型名仍可手填。发生版本冲突时请对照当前配置和草稿再继续。

HTTP 模型表为空时，模型名直接传给服务。首次设置和使用新连接时勾选“同时设为新对话的默认主模型”都使用透传。新连接保留原主模型时，选定模型再点“添加模型”会创建首个目录条目，留空点“仅添加连接”则保留透传。

**首次建表会结束透传。** 从模型行添加首个条目时，确认框会列出要一并保留的已绑定模型。若需改绑，可在“高级编辑”展开“同时调整用途绑定”，选“本次新增”或其他可用模型，可选用途也能清空。保存后该实例只接受表内的键。删除最后一项后恢复透传。删除 HTTP 实例会移除其模型和凭据引用，保留本地密钥。删除官方实例会保留登录资料。

已有文件损坏时请按诊断修复，能定位的无效字段可直接修改。JSON 格式错误、重复键或 `env` 格式错误请手动修复原文件后点“刷新”。`agent.local.json` 损坏时仍优先于 `agent.json`。

保存模型、连接或凭据后无需重启。已有会话默认保留已提交的后端、实例、模型和会话标识。仅轮换密钥时，下一轮使用新值，非空进程环境值仍优先。凭据缺失时请先补齐。删除连接、更换实际服务地址或模型 ID、改变认证范围都会暂停续聊。可恢复原连接，或在保留原绑定证据的普通会话中[选择新模型接手文字历史](installation.md#预览与确认交接)。在同一本机登录范围内换号时，StarsCode 会按原会话 ID 尝试恢复，是否支持由官方程序决定。缺少[连接身份摘要](database.md#轮次绑定与规则记录)的旧历史只读，须新建会话。

普通会话以首轮配置允许的工具范围为上限，后续配置只能在该范围内生效。首轮关闭 MCP 或任务分派，后来开启也不会给原会话新增相应权限。普通根手动续聊按本轮请求重新计算权限，上一轮选择的只读或受限档位不会锁定后续手动轮次。`explore` 保持只读，角色模板的权限约束继续生效。

**工具权限**显示当前轮次的生效模式和权限。断连或同步期间以“上次核实”为准。可前往“模型与连接”调整[官方连接权限](#官方连接权限)。需要限制写文件、Shell、MCP 或子任务时，进入“群星 → 管理 → 角色”编辑模板的权限上限。权限留空时该模板禁止这四类操作。模型提示词无法授权工具。

### 自动保存与编辑草稿

**已有内容。** 修改连接、模型、用途绑定、模型提示词、MCP 服务、角色和工作流时，有效更改按顺序保存。会话改名也会自动保存。开关和选项可立即提交，文本一般在停顿约 450 毫秒或移开焦点后提交，输入法组字期间先等候选上屏。缺少必填项或校验失败时，旧版本继续生效，按提示补全或放弃草稿。

**需要确认的操作。** 首次创建、复制为新条目、写入或删除凭据、清空提示词、删除对象仍需明确操作。更改连接目标、登录方式、程序和参数、凭据去向、扩大权限或遮蔽已有模板时，请先核对显示的变更并按提示确认。预设会保留填写进度，点“创建星链”或“创建并运行”才会按需创建角色和工作流。编辑模板不会自行启动任务。

**跨重启恢复。** 连接持久 Core 时，桌面端按工作区、作用范围和编辑对象区分草稿，将允许保存的非敏感字段、基准版本和必要的回执信息保存在本机 WebView 存储中。密钥、请求头值、程序参数、环境变量和识别出的敏感文本等只在本窗口处理。恢复草稿时按提示重填缺失项。若缺少程序路径，点“定位程序路径”，重新选择或填写程序。想用默认程序时，点“使用默认程序”。临时模式或本机存储不可用时，输入只在本窗口保留。请勿在普通文本字段中粘贴密钥。[对话正文草稿](installation.md#新建线程与发送下一轮)另行保存。

在 **设置 → 编辑草稿** 中查看未生效的编辑位置和原因。右键可复制原因或已有的请求编号。未锁定的草稿可点“放弃此稿”。恢复草稿、重新连接或采用当前版本都不会自动提交，请到原编辑处核对后继续编辑。

- **版本冲突**时，对照当前版本和保留的输入。支持“保留输入，采用当前版本”的表单可先换基准，再手动合并。放弃草稿不会撤销已经生效的写入。
- **结果待核实**时，回到原连接，点“核实原回执”或按提示在原编辑处核实。只查询原请求，不会重发。仍在处理、找不到回执或只看到当前值，都不足以认定原写入成功。
- **原请求已完成，当前版本与回执不同**时，暂停后续写入并保留草稿。请核对后来发生的更改，重新确认凭据目标等依赖该版本的操作。

[编辑队列](../../desktop/ui/src/edit-queue.ts) · [原回执核实](../../desktop/ui/src/edit-receipt.ts) · [草稿列表](../../desktop/ui/src/control-center.ts)

### 外观与字体

“界面语言 / Language”提供跟随系统、简体中文和 English。首次打开及跟随系统时，首选语言为中文就使用简体中文，其余使用英文。偏好在本机 `starscode.language` 中独立保存，下次开窗生效。窗口也据此确定[自带提示词的语言](skills.md#自带提示词的语言)。关闭前请先保留未发送的草稿。恢复默认外观不会重置语言。

在“设置 → 外观”预览配色，或按 `Ctrl+K` 直接切换。深色有石墨紫（默认）、松烟青和暖炭，浅色有瓷白紫、雾青和暖象牙。“跟随系统”可分别指定深浅两套，默认是石墨紫和瓷白紫。升级后保留原来的配色选择。

“强调色”可用取色器或输入 `#RRGGBB`。为保证文字清晰，屏幕上显示的颜色可能略有调整，保存和导出仍保留所选色值。点“使用配色默认值”可清除自选颜色。

“界面密度”默认选“标准”。选“紧凑”可缩小侧栏、对话、工作流和用量卡片的间距。按 `Ctrl+K` 选“切换紧凑显示密度”也可切换。窗口内容区高度不超过 680 px 时，部分区域自动缩小间距，不改动保存的密度偏好。

**减少动态效果。** 桌面端跟随系统的动画偏好。关闭 Windows 动画效果后，面板和控件直接切换到目标状态，流式文字直接显示。仍可通过文字、图标和焦点轮廓辨认当前操作和任务状态。

界面与代码可分别选本机字体和字号，缺少字体时使用系统默认。界面字号为 14–20 px，代码字号为 12–20 px，行距为 1.4–2.0 倍。“恢复默认外观”会恢复石墨紫、标准密度、系统字体、界面 16 px、代码 14 px 和 1.7 倍行距。

**分享外观。** 点“导出 JSON → 复制 JSON”。在另一窗口点“导入 JSON”，粘贴完整内容，点“应用外观”。只接受配色、密度和排版选项，最多 4096 个字符。缺项、重复项、额外字段或无效值都会保留原外观。导出内容不含语言、通知、快捷键、组合、项目或凭据。外观自动保存在本机，临时模式或存储不可用时只在本窗口生效。[外观设置](../../desktop/ui/src/appearance.ts)

### 工作台偏好

在 **设置 → 工作台偏好** 调整桌面窗口。持久模式下偏好保存在本机，不会修改 `agent.json`。临时模式或保存失败时，更改只在本窗口有效。

- **布局。** “专注”初始收起两侧，“日常”展开两侧，“审阅”加宽右栏。缩略图按 1920 px 宽的窗口示意已保存的布局，点“说明”可核对两侧显隐与右栏宽度。点缩略图或用 [`Ctrl+K`](installation.md#命令面板) 切换。宽屏下调好左右栏显隐和[右栏宽度](installation.md#项目与会话状态)，点对应布局的“保存当前”。要重置该项，点“恢复默认”再“切换”。窄窗切换只影响左栏，右侧用浮层，加宽后才可保存。群星详情仍按需打开。
- **侧栏会话信息。** 按需显示更新时间、分支、助手、工作流和模型。“模型”默认关闭。打开后，Agent 和群星侧栏显示最近核实的主任务模型键，例如 `team/vendor/main` 显示为 `vendor/main`。悬停、聚焦会话行或点“⋯”可查完整引用，屏幕阅读器也可读出。离线时标“上次”，证据不足时留空。这个开关不会更改模型选择。[查看逐轮用量](installation.md#查看逐轮用量)
- **输入区操作。** 调整添加附件、Agent 选项、草稿与引导的顺序。关闭开关后，对应操作会移到“更多输入操作”。当前选择、发送和停止仍保留。
- **快捷键。** 给列出的命令选 `Ctrl+Shift` 加主键盘数字 `1–9` 或字母 `A E F G H M`。已占用的组合不会被覆盖，`Ctrl+K` 等保留。编辑文字、输入法组字或打开弹窗时暂停自定义快捷键。选“未设置”清除一项，或点“重置全部快捷键”。

### 默认分配

在桌面端的普通对话输入区打开 **Agent 选项 → 全局设置 → 默认分配**。也可按 `Ctrl+K` 搜“默认分配”。连接支持配置管理的持久 Core 后，可在同一页分别设置 **主模型、子任务、网页、压缩、绘图**。主模型必填，其余可选“未指定”。各项可选的模型与留空时的行为见[模型角色](#模型角色)。

有效修改自动保存到本机配置，适用于各项目。已有会话保留原绑定。只想改下一轮时，请在[本次任务](installation.md#新建线程与发送下一轮)下调整模型或临时子任务模型。要给某个项目的新对话预填选择，请使用[常用组合](#常用组合)。

在持久 TUI 按 `Ctrl+L` → `F10` → [全局默认分配](usage.md#本轮选项与常用组合)，每次选择一项，确认后写入同一份本机配置。

### 常用组合

桌面端和 TUI 分别保存组合、项目默认、收藏和最近选用。持久 TUI 按 `Ctrl+L` → `F10` 进入[常用组合与项目默认](usage.md#本轮选项与常用组合)，本机文件为 `<config>/tui-models.json`。[终端语言和可选正文草稿](usage.md#命令搜索与终端偏好)另存于 `<config>/tui-preferences.json`。

桌面端连接持久 Core 后，在普通对话输入区的 **Agent 选项 → 常用组合** 复用模型和角色选择。

1. 选好主模型、强度、临时子任务模型、恒星或职责。点“用本轮选择新建”，取一个不重复的名称（1–64 个字符），点“保存组合”。只记录明确选择的内容，继承项仍沿用原绑定。恒星保留来源与版本，自动选模不会固定成预检时显示的模型。
2. 从列表选中组合先看摘要。点“切换到此组合”才会核对并一起替换本轮选择，保留正文、附件和临时提示词。缺少模型、档位不可用或恒星版本变化时，原稿不变，请重选。切换不会发送或确认交接。已有会话只能手动套用合适的组合，不能更换恒星。
3. 点“设为项目默认”后，同一项目及其 Worktree 的新空白对话只会预填一次。项目或目录专属恒星仍须匹配来源。已有草稿、恢复的输入和手动修改会保留。可[清除本轮选择](installation.md#查找模型)，或点“清除项目默认”停止后续预填。
4. 复制时沿用已存选择，副本可单独编辑。编辑时可“保留已存选择”或“改用本轮选择”。删除组合同时解除各项目的默认关联，不改已经套用的草稿。

组合和项目关联只存本机，可能含项目标识或目录路径。组合不保存正文、附件、临时提示词、凭据、权限或确认结果。名称中请勿填写密钥。若提示“仅本窗口”，关闭前请另行保留所需选择。

### 检查实例与发现模型

在 TUI [手动检查指定实例](usage.md#在终端添加和管理连接)，或单独[查询官方配额](usage.md#终端用量与配额)。两项都要先确认目标，桌面端的定时刷新设置不适用于终端。

**启动和定时刷新。** 桌面端启动或重连持久 Core 后，会读取本机目录，按权限检查所有已配置且启用的实例，无需打开项目、会话或设置。检查可能启动本机程序、使用已保存的凭据联网。不会发送对话、代为登录、安装或升级程序，也不会把候选自动写进配置。

在 **设置 → 模型与连接** 调整“定时刷新”。默认每 **30 分钟** 刷新一次，可选 5、10、15、30、60 或 120 分钟，也可关闭。关闭后仍会在启动或重连时读取，保留手动刷新和必要的[发送前强度复核](#推理强度与可选档位)。点“刷新全部”可立即检查下表中的获准项目。共用同一份本机偏好的桌面窗口会同步刷新间隔和自定义连接的自动获取授权。[公共模型目录](#模型元数据)仍按自己的周期更新。

| 已保存的连接 | 启动、定时和“刷新全部”会检查什么 |
| --- | --- |
| Codex、Claude Code、Antigravity CLI | 检查本机和上游版本。本机登录时，通过已校验的程序查询模型与可用档位。Codex 和 Claude Code 可读取脱敏账户。Codex 和 Antigravity CLI 开启“用量访问”后还会查询配额。隔离登录不借用本机账号。 |
| Kimi Code | 检查本机和上游版本。模型使用已保存的目录、离线建议或手填。 |
| 预置 HTTP 服务 | [协议和基址](provider-protocols.md#保存前查询预置模型)精确匹配预置，未自定义类型、请求头、补全路径、Anthropic 版本或响应格式，凭据就绪后可查询账号模型。 |
| 自定义 API | 默认跳过。请先核对地址与凭据，在该实例的“模型目录”单独勾选“允许自动获取此连接的模型”。 |
| 通用 ACP（含 Gemini CLI 预设） | 始终跳过。打开可信项目后，须手动[检查程序](#通用-acp-程序)，可能创建空会话。 |

**自定义 API 的授权。** 只有能核实完整地址和凭据引用、凭据就绪且有模型发现权限时，才能为该连接开启自动获取。密钥和请求头值可用具名环境变量引用。使用文件引用或字面量的自定义连接不参加自动查询或“刷新全部”，可在核对实例后单项手动刷新。若地址已脱敏，须先在“连接与权限”中核对并保存可验证的地址，才能查询模型。更换实例、协议、地址、请求头或凭据引用后，须为新组合单独开启。只轮换同一变量的值不会改变授权。

关闭自定义连接的自动获取后，排队中的自动查询会取消。已发出的请求无法撤回，稍后返回的结果会丢弃。若提示偏好保存失败，关闭操作仅在当前窗口生效，其他窗口或重启后仍可能自动获取。

**手动刷新与结果。** 在实例的“模型目录”中，HTTP 连接点“刷新账号模型”，官方模型点“重新获取”。若提示先核对实例地址，可用“联网检查（列表首页）”单独检查连通性。实例旁的刷新按钮用于重查版本和支持的账户。[官方配额页](installation.md#用量与配额)可刷新单项或全部配额。保存连接或凭据只更新本机目录，要立即查远端可手动刷新。

- 模型选择器、实例详情与配额页面共用当前连接保存在内存中的查询结果。同一实例的同一项检查正在进行时，会沿用已有请求。切换页面、关闭设置或重开选择器不会重新查询远端，也不会取消共享请求。
- 成功返回空列表会清除上次的远端候选。已保存项与离线建议仍可显示。网络中断、限流等短暂失败时，若来源仍一致，可看到带失败提示的上次结果。它仅供参考，不能用于核准新强度。
- 断开、停用、撤权，或发现程序、登录状态或账号变化后，相关结果失效。只改模型目录或默认分配等不影响来源和权限的配置时，可保留原结果供查看。
- 刷新时若发现其他窗口已修改配置，当前连接列表和详情会跟随新版本。还有未完成的编辑时，会保留草稿并提示核对。

**首次设置与新建连接。** 点选产品、浏览、搜索、切换页签和恢复草稿都不会启动程序或查询远端。未保存的草稿不参与定时刷新。新建本机登录的 Codex、Claude Code 或 Antigravity CLI 时，点“获取模型”才会[查询模型和强度](#官方-cli-版本检查)，可能联网。“检查本机”只检查支持的本机安装和策略。新建预置 API 时，填好密钥再点“获取账号模型”才会查询。自定义地址或请求头须先保存。

**检查已保存的实例。** 选中产品和实例，等自动保存完成再检查。Core 从已保存的配置解析实例和凭据。没有目录时可手填实例 ID，点“打开或新建”。若配置提示字段无效（`invalid_fields`），按钮显示“打开”，请先修复并保存已有配置。

没有配置管理权限时，不能新建连接或保存候选。有检查和目录权限时，可点“选择已保存的连接”。也可展开“按实例 ID 检查”，填写已保存的实例 ID，点“选择实例”。可用的检查项取决于本次连接的权限。“公共模型目录”无需选择实例。

**识别来源。** “远端账号列表”来自服务返回的结果或上次读取的结果，“已保存”目录来自本机配置。查询失败、无权限或离线时仍可用离线建议或手填。直连建议选自[内置目录](../../internal/modelcatalog/data/models.json)。复用官方连接时会合并已添加项和已绑定引用，离线建议来自 [Codex](https://developers.openai.com/codex/models/)、[Claude Code](https://code.claude.com/docs/en/model-config)、[Antigravity CLI](https://antigravity.google/docs/cli/headless/) 和 [Kimi Code CLI](https://www.kimi.com/code/docs/en/kimi-code-cli/configuration/config-files)。例如 Kimi 使用完整别名 `kimi-code/kimi-for-coding`，配置引用还会在前面加上实例 ID。离线建议不反映登录账号。任何候选都不能证明模型权限、媒体能力或限额。

| 操作 | 访问目标与结果 |
| --- | --- |
| 本机检查 | 在本机检查 HTTP 配置与凭据引用，或官方实例的声明与程序位置。分别查看配置、程序位置、网络和认证状态。 |
| 联网检查（列表首页） | Core 按已保存的 HTTP 地址和认证设置读取模型列表首页。网络可达并不代表认证通过，兼容服务返回列表时认证仍可能为“未知”。 |
| 刷新账号模型或联网发现模型 | Core 从同一 HTTP 服务[按协议读取模型列表](provider-protocols.md#实例探测与模型发现)，最多返回 512 个候选。完整空表、列表截断和接口不支持会分别提示。两种列表查询都不发起推理，列出 ID 也无法确认模型能力。 |
| [通用 ACP 检查](#通用-acp-程序) | 打开可信项目并核对命令，点“检查程序”才启动已保存的程序。可能联网、创建空会话，不发送任务。 |
| 官方 CLI 版本 | “检查本机版本”[核对程序来源和版本](#官方-cli-版本检查)。Windows 上可能在临时环境中运行已验签程序的 `--version`。启动、定时、刷新全部或手动刷新实例版本时还会匿名查询 GitHub（Codex、Kimi Code、Antigravity CLI）或 npm（Claude Code）的正式版。查询失败仍可查看本机结果，无法比较时不判断是否有更新。不会代为登录、下载安装包或升级。 |
| 公共模型目录 | 点“联网刷新目录”，Core 匿名同步[参考价格、上下文窗口和输出上限](#模型元数据)。“已更新”表示本机缓存已写入，“未改变”会说明目录过小或写入失败。每次开始检查桌面版本时也会同步，可在“关于”查看结果。 |

**保存 HTTP 模型。** 在可编辑的实例中勾选候选，或输入模型 ID 后点“＋ 添加模型”。首次建立模型目录时先核对已有绑定，再点“确认添加”。已有目录时点“创建模型”。要调整 API 模型 ID、响应格式或其他选项，可在模型行点“高级编辑”。模型键保留大小写和斜线。例如 `router` 返回 `vendor/model`，会优先核对已有的 `vendor/model` 键。

如果实例 `router` 的模型表里只有带实例前缀的键 `router/chat`，引用 `router/chat` 和 `router/router/chat` 都会选中这个条目。未填 `id` 时，两种引用实际发送的模型 ID 分别是 `chat` 和 `router/chat`，所以模型详情中的预算和目录建议可能不同。填写 `id` 后，两者都使用该值。点“采用限额并保存”会把固定限额写入选中的条目，使用同一条目的引用都会受影响。

新增短键 `chat` 后，引用 `router/chat` 优先选中短键，`router/router/chat` 仍选中原条目。遇到这种变化，请重新选择模型并核对限额。

编辑已有条目时，有效修改自动保存。首次添加会结束模型名透传，必要时展开“同时调整用途绑定”。发现和选择都不会修改凭据、切换下轮模型或发送任务。若配置或本地凭据已变化，请刷新设置，重新打开实例并再次发现、选择。

点“取消本次检查”“取消检查”或“取消目录刷新”，只请求取消对应操作，不影响其他检查或活动轮次。已写入的缓存不会回滚。若提示刷新结果未确认，缓存可能已经更新。请保留原请求 ID，在“模型与连接”核实后点“已核实，关闭提示”。核实前，本窗口暂停后续目录刷新。

**失败详情。** 保存、连接检查、版本、账户和更新操作返回结构化失败时，展开“诊断回执”可核对本地配置与环境、网络与代理或云端与协议等来源、阶段和建议。可重试提示不会重发操作。

[预置和离线建议](../../desktop/ui/src/model-presets.ts) · [保存前查询](../../desktop/ui/src/setup-models.ts) · [设置入口](../../desktop/ui/src/settings-inspections.ts) · [实例与候选](../../desktop/ui/src/provider-inspection.ts) · [版本与限额](../../desktop/ui/src/inspection-updates.ts) · [模型编辑](../../desktop/ui/src/model-editor.ts)

#### Codex 模型查询失败

首次设置、已保存的连接或模型选择器通过本机 Codex 获取模型失败时，先看报错摘要中的细码。若细码为 `protocol_invalid`，展开“诊断回执”可查看有证据的检查项。它说明哪一步没有通过校验，单凭这个错误码无法判断版本是否过旧或账号是否已登录。

本机登录、隔离登录和自动选模都允许 Codex 忽略它不再使用的配置项，例如旧版的 `features.rmcp_client`。不必为了这类提示清空配置。StarsCode 不会代改 `config.toml`，也不会自动改用其他账号。

| 细码 | 含义和处理 |
| --- | --- |
| `config_fallback` | Codex 报告配置加载失败并使用默认设置。检查配置语法、值类型和托管策略。 |
| `config_policy_conflict` | 已核实的生效配置与本次要求冲突。核对登录存储、服务商、工具及权限设置。 |
| `config_unverified` | 缺少关键设置已生效的证据。核对所选 CLI 版本和策略，保留脱敏摘要。 |

以下检查项只用于 `protocol_invalid`。

| 检查项 | 未通过校验的内容 |
| --- | --- |
| `version_probe` | 所选 CLI 的版本探测结果 |
| `initialize` | 旧回执只定位到握手阶段，无法区分下面五种情况 |
| `initialize_rpc` | 握手时收到的 RPC 消息超限、截断、格式无效或错误对象无效 |
| `initialize_response` | 握手结果不是对象、结构无效，或关键字段大小写不符 |
| `initialize_user_agent` | `userAgent` 缺失、类型错误或无法分出有效的产品名和版本 |
| `initialize_codex_home` | `codexHome` 缺失、类型错误、不是绝对路径或与所选账号目录不符 |
| `initialize_exchange` | 握手收发失败、收到意外的服务端请求或无法发送 `initialized` 通知 |
| `config_read` | 当前生效的配置与只读查询要求 |
| `config_hooks` | Hooks 是否已关闭，配置中是否仍有事件处理程序或无法识别的内容 |
| `config_requirements` | 托管要求及其与本机查询策略的兼容性 |
| `model_provider` | 默认提供方和各行 ID 是否有效，所选项是否唯一且地址匹配 |
| `account_read` | 查询模型时读取的登录状态 |
| `model_list` | 模型列表的分页或候选项 |
| `result_validation` | Core 对返回结果的最终校验 |

握手允许产品名中间有普通空格。若返回的版本与[所选 CLI](#官方-cli-版本检查) 不一致或不兼容，细码为 `version_mismatch`。遇到 `initialize_codex_home`，请核对所选程序和登录范围。诊断回执不显示原始产品标识或目录路径。

遇到 `config_hooks`，请核对 Codex 的 Hooks 开关和事件配置。关闭 Hooks 后，只读查询允许保留停用状态、信任记录和[符合命名规则的事件空列表](architecture.md#实例检查与元数据刷新)，包括新事件。无须为此清空配置。事件列表中仍有处理程序、开关冲突或托管策略不允许时，查询会停止。

点“复制摘要”可保留细码、检查项和已有的诊断关联号，便于[对照诊断日志](installation.md#查看诊断日志)。没有检查项时，按原错误提示排查。查询失败后仍可选择已保存的模型、离线建议或手填，不会自动换程序或代为登录。

### 桌面凭据

连接表单可复用已保存的凭据引用、请求头字段和环境变量名。选项不包含密钥值。首次设置或使用新连接时，只在“API 密钥”密码框输入密钥。预置自动生成独立的环境变量名，自定义地址输入密钥时也可使用独立变量名。确认添加模型或连接后，窗口先保存实例和引用，再从 Core 核对保存版本、实例、字段和键名，最后用同一版本单独提交本地值。已有本地值或进程环境覆盖时停止第二步并提示核实。密钥只在本窗口处理，连接、版本或目标改变后须重新核对。查询本身不保存密钥或模型列表。

1. **保存引用。** 编辑已有 HTTP 实例时，API 密钥和具名请求头可选“保留”“绑定环境变量”或“清除引用”。绑定时只填变量名，如 `ROUTER_KEY`，窗口写入 `{env:ROUTER_KEY}`。已脱敏的地址或路径仅在勾选重填时替换。清除引用会保留本地值。
2. **按需保存本地值。** 创建配置或保存新绑定后，在“第 2 步 · 本地凭据（可选）”选定目标，核对实例、字段和键名，在“新的本地值”密码框中输入密钥或完整请求头值，逐项点“确认添加本地值”或“确认替换本地值”。只需引用时可直接返回目录。已绑定的实例可重新打开，点“管理本地凭据”。界面不回显已保存的值。
3. **删除本地值。** 点“清除”，再点“确认删除本地值”，只清除本机 `env` 中对应的键，保留配置引用。若还要删除引用或实例，可先删除本地值。共享键须先解除其他引用。非空进程环境值优先，更新或删除本地值都不会改变该覆盖。

确认配置已保存、凭据写入失败时，只重试凭据这一步。如果输入框提示格式错误，直接重新输入单行值。版本、连接或目标已变时，请返回目录，重新打开实例并核对引用。若提示**结果未知**，保留请求 ID，先核实，切勿直接重试。“本地已设置”只能说明已有本地值，无法确认新值是否写入。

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

## 权限档位与工具规则

普通新对话和手动续聊默认以 `agent` 模式请求 **Full Access**。桌面输入栏没有分级开关。Native 在当前系统账户权限内直接执行工具，包括复杂 Shell 命令和工作区外的文件操作。顶层 `permissions` 中明确匹配的 `deny` 和 `ask` 仍分别拒绝或要求审批。严格只读请用 Native 的 `--mode plan`、`explore` 或只读角色，禁止写入、Shell 和 MCP。

本机 IPC 仍识别 `permission_tier` 的 `plan`、`work`、`full`。手动发起普通续轮或文字交接可从先前的 Work 或 Plan 切到 Full。首轮配置的工具范围、角色权限、官方已注册工具和[实例策略](#官方连接权限)仍须满足。子任务不能超出父任务权限，工作流、自动续轮和人工门保留各自约束。

[配置示例](../../configs/agent.json.example)的顶层 `permissions` 可按工具、路径、命令或 MCP 服务声明规则。例如下面的配置拒绝读取环境文件、写入私有目录和调用指定服务，每次运行测试命令都要确认。

```json
{
  "permissions": {
    "deny": ["Read(.env)", "Write(./private/**)", "Edit(./private/**)", "mcp(internal)"],
    "ask": ["Shell(go test *)"],
    "allow": ["Read(./docs/**)"]
  }
}
```

按 `deny`、`ask`、`allow` 顺序匹配。允许规则不能授予角色没有的工具。文件规则使用 `/`，`*` 不跨目录，`**` 可跨目录，`./` 从工作区根开始。裸文件名匹配任意层。Shell 按命令匹配，文件工具规则无法约束 Shell 内部的文件访问。`mcp(server)` 或 `mcp(server/*)` 匹配整个服务。`mcp(server:tool)` 或 `mcp(server/tool)` 指定工具，工具名区分大小写。无法实施限制的驱动会拒绝准入。修改规则后应重新核对续接资格。

[任务记录](tools.md#任务记录)的工具名为 `task_notebook`，不带括号或参数。把它列入 `ask` 或 `deny` 都会关闭任务记录正文的自动投递。支持逐次审批的模型使用 `ask` 时，你仍可[补充要求](installation.md#给星链补充要求)，恒星会收到待处理提示，调用工具前须获批准。若禁用 `task_notebook` 或 `task`，星链不再接收补充要求。[规则解析](../../internal/tools/permissions.go)

## 顶层与 provider

| 顶层字段 | 用途 |
| --- | --- |
| `$schema` | 编辑器提示，程序不下载 schema |
| `model` | 新会话默认模型 `provider/model` |
| `provider` | 按 ID 命名的 HTTP Provider、官方 Agent 实例或通用 ACP 程序 |
| `models` | 可选的模型用途槽 `subagent`、`compact`、`web`、`image` |
| `roles` | 可选的[自定义职责](#任务角色)名称数组，按原文匹配 |
| `chat` | 运行上限、压缩、技能、子任务、模板和网页设置 |
| `mcp` | MCP 总开关与服务配置 |

模型引用只按第一个 `/` 分隔，`router/vendor/model` 对应 provider `router`、模型 key `vendor/model`。每个 `provider.<id>` 使用下列两种形状之一，同一配置可同时声明 HTTP Provider 与本机程序实例。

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
| `maxTokens`、`limit.output` | 单次请求的输出上限，填非负整数。`maxTokens` 未填或为 0 时用 `limit.output`。两者都未填或为 0 时，采用目录中的正值，缺失时用 65,536。自动输出最多占窗口的一半（向下取整，至少 1）。 |
| `contextWindow`、`limit.context` | 上下文窗口，填非负整数。`contextWindow` 未填或为 0 时用 `limit.context`。两者都未填或为 0 时查模型目录，未命中时按 262,144 个 Token 估算。 |
| `reasoningEffort` | 仅 Chat / Responses；取值由服务支持情况决定 |
| `nativeCompaction` | 默认 false；仅 Responses，确认服务支持 `/responses/compact` 后设 true |
| `imageInput` | 默认 `false`。允许 `openai-chat`、`openai-responses`、`anthropic-messages` 或 `gemini-generate-content` 接收图片 |
| `imageOutput` | 默认 `false`。允许 `openai-responses` 按请求生成图片 |
| `videoInput` | 默认 `false`。允许 `gemini-generate-content` 接收短视频 |

三项彼此独立。空目录透传模型名时三项均关闭。请在实际选中的模型键下启用服务支持的能力，例如给 Responses 模型添加 `{"imageInput":true,"imageOutput":true}`。远端发现和限额目录都不会开启媒体能力。普通对话[按需绘图](installation.md#绘图预览与另存)另需连接许可和合格目标。[协议与限制](provider-protocols.md#图片与短视频) · [能力判定](../../internal/providerconfig/media.go)

Native 模型在桌面端[发送图片](installation.md#发送图片)需要在运行快照中开启 `imageInput`。下一轮模型目录不展示该开关。若使用角色首发，还须通过文本预检，并在角色中声明 `"input_modalities":["text","image"]`。工作流中的恒星只转交图片种子，消费图片的行星才需要识图模型。

桌面端[发送短视频与追问](installation.md#发送短视频与追问)需要当前 Native Gemini 模型启用 `videoInput`。选用角色时可声明 `"input_modalities":["text","video"]`，并保留文本输出。需要回放原视频时须继续使用有视频能力的模型。纯文字追问可以[跳过不兼容的旧附件](installation.md#发送图片)，新附件仍须单独通过校验。

在“设置 → 模型与连接”中点 HTTP 模型行的“高级编辑”，在“媒体能力”下开启“图片输出”。普通对话可将它设为[专用绘图模型](#模型角色)。若使用恒星，模板还须允许文本输入和 `"output_modalities":["text","image"]`。使用本轮参考图时，当前输入须恰有一张图片，会话模型和绘图模型都要支持 `imageInput`，角色也须允许图片输入。工作流中的绘图行星按自己的绑定和图片输出端口执行，不使用专用绘图设置。

**如何核对输出上限？** 在“设置 → 模型与连接”中点已保存的 HTTP 模型行的“高级编辑”。当前配置已加载时查看“当前生效预算”，尚未加载时查看“已保存预算预览”。窗口和单次输出分别注明手动设置、限额别名、[模型目录](#模型元数据)或回退。目录按实际 API 模型 ID 查询，命中条目也可能缺少输出限额。自动输出受窗口限制时会注明“按窗口裁剪”。预算不含未保存的修改。

**从目录采用限额。** “目录匹配”说明自动值的依据。“目录候选”列出尚未采用的建议，最多 8 项。同名模型可以来自不同服务商，请核对实际使用的服务。浏览或切换模型不会写入建议。点对应行的“采用限额并保存”才会把当前模型未设置的窗口或输出保存为**固定值**，保留已有正数和 `limit` 别名，不改 API 模型 ID、连接或用途绑定。建议已按最终窗口计算。例如已设 `limit.context = 8192`，即使目录输出很大，也只会补写 `maxTokens = 4096`。超出安全整数范围的建议只供查看。编辑后请等保存完成，再核对新建议。若要恢复自动计算，把对应字段和别名设为 0。[模型编辑](../../desktop/ui/src/model-editor.ts)

例如，目录没有输出限额且窗口为 8,192 时，自动输出为 4,096。窗口为 1,000,000 且目录输出为 384,000 时，直接采用 384,000。手填输出和别名的正值可以超过半个窗口，但**输出必须小于窗口**。如果服务拒绝自动限额，请在“高级参数 · 别名、API 模型 ID 与限额”中按服务商公布的值填写。预留输出越多，能容纳的输入和历史就越少。[限额解析](../../internal/providerconfig/resolve.go) · [协议参数](provider-protocols.md#路径与请求参数)

直连模型在 Agent 主对话、角色、子任务和群星的恒星、行星中共用这套规则，分别按每次调用的实际模型确定限额。自动选模、只读补查和摘要保留各自较低的专用上限。例如日常[文本摘要](../../internal/agent/compact.go)请求取 4096 和摘要模型输出上限中的较小值。对已知窗口，先扣除该请求的输出上限，剩余容量记为 `A = max(0, contextWindow - MaxOutputTokens)`。默认留白为输出上限夹在 1024 到 8192 之间后与 `floor(A / 4)` 取较小值，扣除留白即可得到可用输入 `U`。本地打包按实际输入用量校准该容量。见[上下文与压缩](architecture.md#上下文与压缩)。

### 官方 Agent 实例

官方条目接受 `driver`、`executable` 和可选的 `auth_mode`、`permission_mode`、`model_ids`、`model_efforts`、`supported_efforts`、`env`，ACP 另接受 `acp_profile`。[通用 ACP 程序](#通用-acp-程序)使用同一形状，另有专用字段和限制。这些字段与 HTTP 条目的 `type`、`protocol`、`options` 和 `models` 互斥。官方实例 ID 须匹配 `^[a-z][a-z0-9_-]{0,63}$`，并排除 `con`、`prn`、`aux`、`nul`、`com1`–`com9` 和 `lpt1`–`lpt9`。ID 对应模型引用首段和运行规则的 Provider 键。重复 ID、混用形状、未知字段（包括 `args` 和 `auth_dir`）、缺少必填字段及官方字段的显式 `null` 均会导致 `config_error`。[实例校验](../../internal/providerconfig/official.go) · [配置示例](../../configs/agent.json.example)

| 字段 | 约束 |
| --- | --- |
| `driver` | 必填，取 `codex`、`claude`、`acp` 或 `antigravity` |
| `auth_mode` | `isolated` 使用单独的实例目录，`local` 复用本机官方登录。Codex、Claude Code 和 Kimi Code 省略时为 `isolated`。Antigravity 仅支持 `local`，可以省略。通用 ACP 必须显式写 `local` |
| `permission_mode` | 仅四种官方连接使用，通用 ACP 禁填。`full`（默认）或 `approval`，按连接设置，见[官方连接权限](#官方连接权限) |
| `model_ids` | 可选，最多 128 个互不重复的原始模型 ID，如 `["kimi-code/kimi-for-coding"]`。保留模型自身的斜线，不加实例前缀，不填路径、凭据引用或首尾空白。已添加列表仍允许手填其他模型 |
| `model_efforts` | 适用于 Codex、Claude Code 和通用 ACP。按 `model_ids` 中的原始 ID 保存推理强度，如 `{"gpt-5.4":"high"}`。不指定时沿用官方设置。仅选该程序为对应模型提供的档位 |
| `supported_efforts` | 适用于 Codex、Claude Code 和通用 ACP。按 `model_ids` 中的精确 ID 列出允许显式选择的档位。与偏好[分开保存](#推理强度与可选档位) |
| `executable` | 必填，本机安装的绝对路径且无 `..` 路径段。Codex、Claude Code 和 Antigravity 也分别接受固定裸名 `codex`、`claude`、`agy`。ACP 必须使用绝对路径 |
| `acp_profile` | 仅 `driver: "acp"` 可填，可选 `"kimi-code"` 或 `"local-command"`。省略可通过配置校验，启动 ACP 轮次前会因缺少已验证的认证目录映射返回 `config_error` |
| `env` | 可选对象，键仅为 `LANG`、`LC_ALL`。值可用字面量或完整的同名引用 `{env:LANG}`、`{env:LC_ALL}`。同名引用只读宿主启动时捕获的变量，缺少该变量时装配报错。跨名引用、文件引用和其他环境变量均被拒绝 |

`model_ids` 用于已添加的目录。编辑实例时，省略该字段保留原列表，提交数组替换列表，`[]` 清空列表。已绑定的主模型和用途模型仍会出现在目录中。删除列表项不会解绑，也不会改变已启动的工作流。

`model_efforts` 省略时保留，提交对象时整体替换，`{}` 清空。移出模型时对应的强度偏好也会移除。Codex 在 `turn/start` 中传递 `effort`，Claude Code 使用 `--effort`。Antigravity CLI 的强度包含在模型名中，保存并发送程序提供的完整 ID。保存后新会话采用新的偏好，已经开始的调用沿用原值。

裸名先从宿主启动时捕获并清洗的绝对 `PATH` 目录中查找。在 Windows 本机登录模式下，找不到原生程序时，还会检查 npm 平台包、受支持的官方安装目录和官方 [Antigravity CLI 安装目录](https://antigravity.google/docs/cli/getting-started/)。不会执行 npm 启动脚本，也不会在原生程序校验失败后自动改用另一个版本。装配检查候选路径及链接最终目标，排除工作区、Git 工作树与管理目录、认证子树、系统桌面和临时目录。Windows 要求可直接启动的 `.exe`。Linux 和 macOS 要求可执行普通文件，仅隔离的 Codex 和 Claude Code 可使用经核验的非 shell 解释器脚本。装配交付解析后的绝对程序路径。[程序定位](../../internal/platform/agentenv/executable.go)

**四种官方程序的本机登录**需要先在 StarsCode 外用官方程序完成登录。启动时按系统和架构核对[原生程序 SHA-256](../../internal/platform/agentenv/release.go)。Windows 还可通过[官方签名和兼容版本检查](#官方-cli-版本检查)识别新版 Codex、Claude Code 和 Antigravity CLI。脚本或启动包装器不能使用本机登录。若裸名指向包装器，请填写对应原生程序的绝对路径。StarsCode 不提取或转存登录令牌，不整体继承父进程环境。临时文件放在实例的私有目录。

同一台电脑上的客户端建议使用同一版本。更改官方模型目录、登录方式、连接权限或添加 Antigravity CLI 需要持久 Core 的 `profiles` 权限。查询官方模型或写入 `model_efforts` 另需 `inspection`。

同产品的本机实例可共享账号登录、配置和历史。StarsCode 用产品、版本、认证方式及规范化目录标识作用域，无法据此确认登录者身份。切换账号后请新建会话。本机目录须已存在，归当前用户所有，不允许工作区重叠、重定向或非可信用户写入。发现常见本机配置、钩子、技能、项目指令、`.env`、`.mcp.json`、`.codex`、`.kimi-code` 或 `.gemini` 等入口时，宿主记录警告。请先确认信任项目和官方程序可能加载的设置。凭据、目录、可执行程序和强制策略仍须通过核验。[本机目录与作用域](../../internal/platform/agentenv/local.go) · [启动策略](../../internal/platform/agentenv/local_policy.go)

**隔离登录**的认证目录由宿主固定推导为 `<config>/platform/v2/auth/<driver>/<id>/`。`auth` 子树与工作区不得相互包含，实例目录须位于 Git 工作树、Git 管理目录、系统桌面和临时目录之外。首次装配时按需创建，复用前逐段校验目录并检查已知认证入口，拒绝链接、重定向和权限不符的条目。`--ephemeral` 模式在访问目录和探测程序之前拒绝官方实例，包括已存在登录资料的实例。[装配与认证隔离](architecture.md#官方实例环境与认证隔离)

`starscode config validate` 可接受仅声明官方实例的合法配置。程序定位和认证目录检查在装配时执行。生产 Driver 为 `native`（默认）、`codex`、`claude`、`acp` 和 `antigravity`，Native 模型由 HTTP Provider 解析。

#### 官方连接权限

**普通对话默认请求完全授权。** Codex、Claude Code、Kimi Code 和 Antigravity CLI 的连接省略 `permission_mode` 时，实例允许 `full`。角色、父任务和官方策略仍可收窄权限。程序可按当前系统账号运行命令并写入工作区外的文件。使用前请核对实例设置和[工具规则](#权限档位与工具规则)。[通用 ACP](#通用-acp-程序)的权限由程序管理。

- 如需审批，首次设置或添加模型时可在“连接权限”选择“按需审批”（`approval`）。已有连接可进入 **设置 → 模型与连接 → 选择实例 → 连接与权限 → 连接权限**，改选后核对自动保存状态。
- 保存后从下一轮生效，不改变登录身份、原会话绑定或已开始的调用。目标权限变化会使已有[交接预览](installation.md#预览与确认交接)失效。手工配置时，在对应的 `provider.<id>` 中写入 `"permission_mode": "approval"`。
- “按需审批”由官方程序决定哪些操作要询问，仍可能直接执行部分操作。需要严格只读时使用 Native 的 `plan`。StarsCode 不改写官方配置、不代为批准操作。实际发出的提问、审批和群星人工门仍需处理。

| 官方程序 | 完全授权 | 按需审批 |
| --- | --- | --- |
| Codex | `never` + `danger-full-access` | `untrusted` + `workspace-write` |
| Claude Code | `bypassPermissions` | `default` |
| Kimi Code（ACP） | `yolo` | `default` |
| Antigravity CLI | `--dangerously-skip-permissions`，核对 `always-proceed` | 官方 Agent Mode 选 `Default`，核对 `request-review`，无现场审批通道 |

官方强制策略仍有效。若提示 `official_permission_unavailable`，请核对官方策略和所选权限。若不允许完全授权，可改为按需审批。已发送的请求先核对实际结果，StarsCode 不会自动改模式重投。父调用要求审批时，[任务分派](tools.md#普通任务分派)也受此限制。

#### Codex 实例

在 `provider` 内可声明 `"codex-work": {"driver": "codex", "executable": "codex", "env": {"LANG": "C"}}`。使用 Codex 时，在协商 `turn_selection` 的本机 IPC 连接上将 `start_turn.driver` 设为 `codex`，并通过 `model` 提供完整模型引用。若引用为 `codex-work/vendor/model`，Core 选择 `provider.codex-work`，将 `vendor/model` 交给 app-server。Codex 的最低兼容版本为 `0.171.0`。[已验证的程序](#官方-cli-版本检查)还须通过 app-server 握手，线程报告的版本须与本次启动一致。要求持久化运行、`agent` 模式和 `mcp.enabled=true`。隔离登录固定使用文件存储。设置 `"auth_mode": "local"` 时使用 `CODEX_HOME`，默认 `~/.codex`，登录存储只允许 `file`、`keyring` 或 `auto`。MCP OAuth 存储始终为 `file`。发现常见项目配置和用户自定义入口时记录警告。[Codex app-server 驱动](architecture.md#codex-app-server-驱动)

本机登录时，首次选择 `codex-work/vendor/model` 后，续轮继续向原服务商请求 `vendor/model`，即使 Codex 的本机默认或同一线程在其他客户端选用了其他模型。这个操作仅作用于该线程。若已绑定的服务商、端点或认证作用域改变，StarsCode 会拒绝续接。

本机登录沿用 Codex 当前的服务商和模型设置。自定义服务商须使用官方认证（`requires_openai_auth=true`），不支持用认证命令、独立密钥或自定义请求头覆盖登录。可保留插件、市场、MCP 和通知配置。在 StarsCode 的进程中禁用钩子和插件、应用自动接入。对话时已有的 MCP 或通知配置可能联网或执行本机程序，查询模型时会临时禁用这些集成。服务商或端点变更后，可核对目标并发起文字交接。StarsCode 按[连接权限](#官方连接权限)核对机器策略、审批与沙箱，不会切换你的服务商。查询模型始终使用只读沙箱。

本机登录会核对机器和用户的 `config.toml`。在没有托管要求时，用户设置的 `cli_auth_credentials_store` 优先，用户未指定则沿用机器配置，两处都未指定才使用 `file`。`keyring` 要求系统钥匙串可用，`auto` 由 Codex 优先使用钥匙串，无法读取时可能[回退到文件](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/login/src/auth/storage.rs#L551-L575)。在 Linux 上，`keyring` 和 `auto` 均要求当前用户的标准 D-Bus 会话总线可用。若与托管策略冲突或无法核实，StarsCode 会拒绝启动。即使未创建机器配置文件，也会检查同一目录下的 `rules/*.rules`。这类规则可能让命令跳过审批，发现此类自定义入口时 StarsCode 会记录警告。

Windows 本机登录若报 `runtime_directory_error`，请检查[实例运行子目录](architecture.md#官方实例环境与认证隔离)及其访问权限。不要向沙箱组开放实例根目录或登录凭据。

#### Claude Code 实例

若诊断显示 `session_reset`，Claude Code 已重置会话。请先核对原会话和最后一次操作，StarsCode 不会自动续接到新会话。`tool_deferred` 表示工具调用已推迟，不能据此认定操作已完成。重新操作前先确认工具状态。

在 `provider` 内声明 `"claude-work": {"driver": "claude", "executable": "claude"}`。Claude Code 的[最低兼容版本](#官方-cli-版本检查)为 `2.1.332`，登录资料由 CLI 在 `CLAUDE_CONFIG_DIR=<config>/platform/v2/auth/claude/claude-work/` 对应的实例认证目录中管理。设置 `"auth_mode": "local"` 后使用官方默认 `~/.claude` 与 `~/.claude.json`，或已设置的 `CLAUDE_CONFIG_DIR`。两种登录方式均按[连接权限](#官方连接权限)启动，使用严格 MCP 配置。持久化运行才可装配该实例，`--ephemeral` 返回 `config_error`。[认证隔离](architecture.md#官方实例环境与认证隔离) · [版本校验](architecture.md#claude-code-官方-cli-驱动)

在协商 `turn_selection` 的本机 IPC 连接上设置 `start_turn.driver = "claude"`，并在 `start_turn.model` 填写 `claude-work/<模型名>`。完整引用按第一个 `/` 拆分，前缀须匹配声明为 `claude` 的实例，填写 `start_turn.provider` 时也须与前缀一致。引用两段均须为非空 UTF-8，且无首尾空白。模型段不得以 `-` 开头或含控制字符，余下内容原样传给 `--model`。非法引用返回 `invalid_selection`，实例缺失或 Driver 不匹配返回 `config_error`。普通续轮用树 ID 作为 `session_id` 并沿用绑定的实例和模型，变更官方实例或模型走根轮交接。[引用校验](../../internal/driver/selection.go) · [Claude 模型名校验](../../internal/driver/claude/driver.go) · [根轮选择](../../internal/core/selection.go) · [根轮交接](architecture.md#根轮交接与后端切换)

轮次要求 `agent` 模式、Core 人工交互桥，以及包含 `FileWrite | Shell | MCP` 的有效权限，因此须启用 `mcp.enabled`。Claude 进程只连接 StarsCode 注册的宿主 MCP 工具。关闭 `chat.task.enabled` 或将新树的 `chat.task.max_depth` 设为 `0` 时，普通根轮不注册 `task`、`list_models` 和 `task_batch`，仍可按绘图权限独立注册 `generate_image`。续接时保留原工具注册范围。`chat.max_duration` 约束根轮及子任务的有效耗时，等待人工应答仅暂停发起调用的计时，`start_turn.timeout_ms` 及继承的绝对截止继续按墙钟推进。持久 TUI 可在模型选择器选择官方实例，CLI 使用 `run --driver` 指定后端。[Claude 原生审批与提问](architecture.md#claude-原生审批与提问) · [Core 人工交互](architecture.md#core-人工交互) · [TUI 使用说明](usage.md#tui-操作)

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

隔离认证根为 `<config>/platform/v2/auth/acp/<id>/`。设置 `"auth_mode": "local"` 时改用本机 `KIMI_CODE_HOME`，默认 `~/.kimi-code`，支持官方国内和全球登录配置的文件凭据。宿主用固定的 `acp` 子命令启动程序，将 `KIMI_CODE_HOME` 指向该目录，设置 `KIMI_CODE_NO_AUTO_UPDATE=1`，并应用最小白名单环境。项目或关联主检出中的常见 MCP、指令和 Agent 配置会触发警告。Kimi 的机器级策略仍单独校验，受管配置冲突可阻止启动。[认证隔离](architecture.md#官方实例环境与认证隔离) · [启动装配](../../internal/platform/agentenv/prepare.go) · [外部配置校验](../../internal/platform/agentenv/kimi_policy.go) · [实例认证入口](../../internal/platform/agentenv/kimi_credentials.go)

本机模式请保留官方登录生成的 `managed:kimi-code` 配置。`default_permission_mode` 可为 `manual`、`auto` 或 `yolo`，实际对话会按[连接权限](#官方连接权限)重新选定并核对模式。用户自定义入口可能触发警告，所选托管登录的服务地址和认证信息仍须匹配。隔离模式下，用户在工作区外的中立目录复用该实例的隔离环境，独立执行 `<exe> acp --login` 完成登录。会话绑定收到 JSON-RPC `-32000` 时，Driver 返回脱敏的 `auth_required`，以实例 ID、profile、锁定版本和固定登录指引生成诊断。[登录诊断](../../internal/platform/agentenv/acp.go) · [错误映射](../../internal/driver/acp/process.go) · [绑定诊断](../../internal/driver/acp/driver.go)

在协商 `turn_selection` 的本机 IPC 连接上，将 `start_turn.driver` 设为 `acp`，`start_turn.model` 填写 `kimi-work/<模型 ID>`。模型引用只按第一个 `/` 拆分。若填写 `start_turn.provider`，须与引用的实例前缀一致。普通续轮以树 ID 作为 `session_id`，沿用同一实例和完整模型引用。更换实例或模型须走[文字交接](installation.md#预览与确认交接)。CLI 使用 `starscode run --driver acp --model "kimi-work/<模型 ID>" "任务"` 通过本机 Core 发起 ACP 根轮。[根轮选择](../../internal/core/selection.go) · [本机 IPC 线协议](architecture.md#本机-ipc-线协议)

轮次要求 `agent` 模式、Core 审批桥和恰为 `FileWrite | Shell | MCP` 的有效权限。`mcp.enabled` 须为 `true`，Kimi Code 发送空的 `mcpServers`，无宿主任务 MCP 注册。Kimi 随当轮输入接收附加规则。[ACP 模型与规则](architecture.md#acp-模型与规则) · [ACP 工具与审批](tools.md#acp-工具与审批)

#### 通用 ACP 程序

可连接自己安装并信任的 **ACP v1 标准输入输出（stdio）** 程序。桌面端提供[启动参数预设](../../desktop/ui/src/acp-command.ts)，不下载、不分发程序，也不校验其发行版本。请先按程序自己的方式登录。程序支持的操作以手动检查和实际连接为准。

持久 TUI 用 [`/model add acp`](usage.md#程序与工具管理) 填写程序绝对路径、有序参数和模型 ID，选 `@default` 可沿用程序默认模型。核对运行权限与参数，确认信任后保存。在可信项目中另行发起检查，可能启动程序、联网和创建空会话。

| 选择 | 依次传给程序的参数 |
| --- | --- |
| [OpenCode](https://opencode.ai/docs/cli/acp/) | `acp` |
| [GitHub Copilot CLI](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server) | `--acp`、`--stdio` |
| [Gemini CLI](https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/config/config.ts) | `--acp` |
| 自定义程序 | 按该程序的要求填写，也可用 Node.js 或 Python 启动已安装的适配器 |

1. 在“首次设置”或“设置 → 模型与连接”中，选 OpenCode、GitHub Copilot CLI、Gemini CLI (ACP) 或“其他 ACP 程序”。同一产品已有连接时，在实例下拉框选“＋ 新建连接”。保存后均为 `local-command`，归入“其他 ACP”。核对来源后，点“选择程序…”选本机 `.exe`，也可手填绝对路径。使用解释器时，第一项参数点“选择文件…”选适配器脚本。每次选择只填入一个文件的绝对路径，改动程序或参数后须重新确认信任。
2. 点“添加参数”，每项只填一个值，按顺序传递。空格和引号都是值的一部分，路径有空格也不用另外加引号。宿主不经 Shell，不展开变量。**参数会保存在本机并用于启动进程，禁止填写密钥。** 核对程序和参数，确认可信后勾选“我信任上面这个程序和这组参数”并保存。首次使用程序默认模型 `@default`。
3. 需要核对能力时，打开可信项目，在“设置 → 模型与连接”中点该连接。确认项目，展开“核对将启动的程序和参数”，再点“检查程序”。可点“取消检查”。在“程序来源与能力”中查看结果。**检查会启动程序**，可能读取本机登录、项目配置、联网或创建空会话。StarsCode 不代登录、不发任务。打开设置、选预设和保存均不会自动执行该 ACP 程序。
   - 查看程序声明的会话操作、提示词、附加目录、图像、音频、内嵌上下文、HTTP、SSE 和退出登录等 16 项能力。声明仅供核对，实际使用仍受 StarsCode 和每次会话的限制。
   - 检查失败时展开详情核对原因。若握手成功后要求认证，可看到程序信息与认证方式。`terminal` 要在终端中登录，StarsCode 不会把它发给 `authenticate`。登录后重新检查。
4. 用模型行的开关选择要保留的模型，也可手填精确模型 ID。移出目录会清除对应强度，保留用途绑定。根据检查结果选择“程序模式”。报告区分选择项、布尔项和旧式模型或模式列表。只采用该项目、程序和参数实际报告的模式，推理档位只适用于报告中的当前模型。程序模式不能证明权限。请核对自动保存状态。更换程序或参数请点“可执行文件路径”旁的路径或“默认路径 ›”（提示为“编辑运行环境和认证”），重新确认信任。编辑后模型和模式保留，原强度设置清除，请重新检查并新建对话。

**权限显示“由程序管理”。** 检查和对话时，程序以当前系统用户权限在项目下运行，能自行读取本机登录、项目配置和该用户可访问的文件。Windows 使用系统提供的用户 AppData。StarsCode 不向它注入其他连接的密钥，也不能保证每项操作都先询问。请逐项核对程序实际发来的[审批和简单表单](tools.md#acp-工具与审批)。原生模式可能改变权限，不代表严格只读。

通用 ACP 用于持久化、无角色模板的普通对话。使用 `agent` 模式，保留文件写入、Shell、MCP 权限，StarsCode 合成的[附加规则](skills.md#运行规则)可随输入传递。符合[任务树准入条件](tools.md#acp-工具与审批)时可分派和承接普通子任务。不能用于严格只读、强制按需审批、群星或[隔离选模](#自动分配模型)。

[发送图片](installation.md#发送图片)依赖 `promptCapabilities.image`。桌面只在当前连接、项目、实例和配置修订内使用检查结果。程序未声明识图时会禁用图片，换配置后请重新检查。支持[交接文字](installation.md#预览与确认交接)、取消整轮和[排队发送引导](installation.md#运行中发送引导)。原生续接优先 `session/resume`，其次为 `session/load`。具体支持哪种方式，要等程序初始化后才能确认。通用 ACP 程序缺少这两种能力时，若能接收文字并签收，可在[核对交接内容](installation.md#预览与确认交接)后新开后端线程。Kimi Code 需要其中一种恢复方式才能启动。上下文占用和会话累计费用只供参考，不能据此结算单轮账单。

**手动配置 ACP**

以下两个片段各展示顶层 `provider` 对象的内容，选一个合入已有配置。路径、参数、模式和模型均为占位示例，请按安装位置和程序返回值替换。只想用默认模型时，先省略模式、模型和强度字段。以第二个片段为例，主模型引用可填 `python-acp/@default`。[配置 Schema 与示例](../../configs/agent.schema.json)

**Windows 上用 Node.js 启动适配器**

```json
{
  "node-acp": {
    "driver": "acp",
    "acp_profile": "local-command",
    "auth_mode": "local",
    "executable": "C:\\Program Files\\nodejs\\node.exe",
    "acp_args": ["C:\\Example ACP\\adapter.js", "--stdio"],
    "acp_mode": "agent",
    "model_ids": ["@default", "vendor/model"],
    "supported_efforts": {"vendor/model": ["normal", "deep"]},
    "model_efforts": {"vendor/model": "deep"}
  }
}
```

**Linux 上用 Python 启动适配器**

```json
{
  "python-acp": {
    "driver": "acp",
    "acp_profile": "local-command",
    "auth_mode": "local",
    "executable": "/usr/bin/python3",
    "acp_args": ["/opt/example-acp/adapter.py", "--stdio"]
  }
}
```

- `driver`、`acp_profile`、`auth_mode` 和 `executable` 必填。不要设置 `permission_mode`。可选的 `acp_args` 为有序字符串数组，保留空参数，不允许 NUL。编辑时 `[]` 清空参数。
- 省略 `model_ids` 默认列出 `@default`，不向程序指定模型 ID。显式 `[]` 清空目录，仍可手填。保存列表不改变主模型绑定。省略 `acp_mode` 或在界面选择“程序默认”时沿用程序模式。如果程序报告了名为 `@default` 的模式，选中后会按此原生 ID 切换模式。
- 只把对应模型报告的 `thought_level` 值写入 `supported_efforts`。偏好 `model_efforts` 须命中同一模型的已保存档位。显式选项按模型、模式、强度依次核对。切换模型时，程序可以刷新可用档位。指定了强度时，若程序先返回空确认，StarsCode 会在原启动时限内等待新模型的选项通知，不会沿用旧模型的档位。若指定的强度在新列表中不可用，或模型和程序模式与选择不符，发送前会停止。
- 程序路径和参数参与[会话绑定](database.md#轮次绑定与规则记录)。程序模式变化会使原交接确认失效，并暂停原模式下排队的自动续发。管理连接需 `config_manage`、`official_local_auth` 和 `acp_local_command`，手动检查另需 [`acp_inspect`](architecture.md#实例检查与元数据刷新)，配置强度另需 `turn_effort`。

#### Antigravity CLI 实例

在 `provider` 内声明 `"gemini-local": {"driver": "antigravity", "executable": "agy", "auth_mode": "local"}`。Antigravity CLI 的[最低兼容版本](#官方-cli-版本检查)为 `1.5.30`，与 Gemini HTTP API、Kimi ACP 分开配置。程序通过系统钥匙串使用[本机登录](https://antigravity.google/docs/install/?tab=cli)，配置与历史位于用户的 `~/.gemini` 下。Linux 需要当前用户的标准 D-Bus 会话和可用的 Secret Service。宿主设置 `AGY_CLI_DISABLE_AUTO_UPDATE=true`，不自动更新程序。

在 Windows 上，若将官方压缩包解压到其他可信目录，可直接填写原生文件 `antigravity.exe` 的绝对路径。该文件同样须通过位置与来源/版本校验（已知摘要或官方 Authenticode 签名通道）。只在使用默认程序名 `agy` 时补查官方安装目录。

查询模型和完全授权模式都无需预先选择 Default。完全授权只为本次进程传入启动参数，遇到计划模式会拒绝启动。**按需审批**时，请先在官方 CLI 的 `/config` 中将 [Agent Mode](https://antigravity.google/docs/cli/modes/) 选为 **Default**，让 `~/.gemini/antigravity-cli/settings.json` 显式保存 `"agentMode": ""`。此时 `toolPermission` 可省略或设为 `"request-review"`。两种模式都须保留工作区限制与产物审核。

仅支持持久化的普通文本 `agent` 根轮和这类根轮间的[文字交接](installation.md#预览与确认交接)，要求 `mcp.enabled=true` 和完整文件写入、Shell、MCP 权限。工作区至仓库根目录的 `.agents` 等[自定义入口](https://antigravity.google/docs/customization-discovery/)会触发警告。附加规则随文字送达，仍受[官方权限规则](https://antigravity.google/docs/permissions/?tab=cli)限制。无界面模式无法现场审批，需人工确认的操作会被拒绝。

普通续聊沿用已绑定的官方会话。切换到其他模型再切回时，如果上次有可核对的文字问答，StarsCode 在实际发送前用同一个 Antigravity CLI 通过 [ACP](https://antigravity.google/docs/ide/extensions/acp/) 只读加载原会话。回放不发送新问题、不挂载宿主 MCP 服务、不调用模型。只有会话、末轮问答和回复步骤全部吻合，才会把交接内容发到原线程。可识别的展示和追踪信息不会改变比对结果。无法判定消息归属时会停止。查询目录、预览交接和重新打开工作台不会触发回放。

如果旧记录没有末轮证明、会话已在其他地方续写、回放包含无法核实的内容或程序不支持加载，须[核对并确认新开后端线程](installation.md#预览与确认交接)。回放最多 10 秒、4096 帧、共 16 MiB，每帧最多 1 MiB。超限时新问题尚未发送。若实际投递后未收到签收回执，请先核实原尝试，不能自动重发或改投。用量只计本轮已完成回复的有效上报，见[计量与进度记录](database.md#轮次交接记录)。

### 官方 CLI 版本检查

新建 Codex 或 Antigravity 连接时，若使用默认程序名和本机登录，且 Core 支持 `official_setup_check`，可在保存前点“检查本机”。初检按默认完全授权核对本机安装和策略。在 Windows 上，核对版本时可能在隔离目录运行已验签程序的 `--version`。检查不请求模型服务或读取登录令牌。初检无法验证登录状态。发起对话时会按所选权限和项目规则重新核对。

**选择版本与查询模型。** 新建连接时，选择本机登录的 Codex、Claude Code 或 Antigravity CLI，在“模型目录”点“获取模型”。支持 `official_models_discover` 的桌面端此时才会列出本机程序并查询模型。只有一个已校验版本、且本次查询用的就是它时，桌面端直接选中该版本，无需重复选择或查询。有多个版本时可自行切换。仅有图形界面或校验未通过的程序不可选。首选程序未通过校验时请手动选择其他已核实版本。

自动选择不会覆盖手填路径或已保存的连接。切换到隔离登录时，自动选择失效，手填或明确选择的程序保留。保存所选程序的绝对路径后，启动仍会复核文件。本机登录的会话绑定实际 CLI 版本。升级后旧会话只读，请新建会话。

查询可能联网，不创建对话、不提交提示词、不代登录。返回列表可能来自官方缓存或服务商的模型目录。可展开隐藏项或查看某个模型的强度。没有指定偏好或当轮强度时沿用程序设置。若未登录、超时、离线或程序不支持查询，可继续使用已保存的模型、建议或手填。首次查询超时时，点“重新获取”可再次加载安装版本和模型。StarsCode 不会因为查询失败而更换程序、账号或服务商。

**模型显示名可省略。** 如果程序返回的显示名缺失、为空、类型有误、超过 256 个 UTF-8 字节或未通过[文本检查](../../internal/driver/selection.go)，列表仍显示该模型的原始 ID，其他候选不受影响。选择和发送始终使用原始 ID。Antigravity CLI 的候选缺少有效显示名时单独列出，不按 ID 后缀推断强度分组。

`official_cli_check` 按已保存的 `driver` 和 `acp_profile` 确定产品，按 `executable` 定位安装。定位时检查受限 PATH、真实路径、工作区禁区及脚本解释器。`local.state` 可为 `detected`、`missing`、`unsafe`、`unknown` 或 `unsupported`。通用 ACP、未指定 profile 的 ACP 和 HTTP 实例不支持版本检查。

- 本机登录先按系统和架构比对原生程序 SHA-256。已知摘要直接确定版本。Linux、macOS 和所有平台的 Kimi Code（`2.9.1`）只接受已知摘要。
- Windows 上，其他版本的 `codex.exe`、`claude.exe`、`agy.exe` 或 `antigravity.exe` 须通过[系统 Authenticode 验签](../../internal/platform/agentenv/signature_windows.go)、对应发布者和 CLI 身份检查。验签使用本机缓存，不在线查询吊销状态。通过后可在临时私有目录运行 `--version`，不传入实例凭据或工作区。已注册的 Microsoft Store Codex 按随附 CLI 校验，桌面包版本不决定兼容性。
- Windows 签名通道的最低版本为 Codex `0.171.0`、Claude Code `2.1.332`、Antigravity CLI `1.5.30`。预发布版的主、次、修订版本组合必须高于最低版本。驱动仍会核验所需协议和权限，Codex 与 Claude Code 的握手版本须和已验证版本一致。
- 隔离登录的 Codex 和 Claude Code 也可使用通过上述检查的 Windows 原生程序。仅凭 `package.json` 可显示与命令直接绑定的包版本，不能据此放行更高版本。

`local.verification` 区分已知摘要（`known_sha256`）和 Windows 签名（`windows_signature`）。仅检测到安装包版本、Store 注册信息或上游版本都不能证明原生 CLI 已通过校验。检查失败时请按提示核对路径、文件权限和程序来源，必要时重选已校验的原生 CLI。程序校验也无法确认登录、凭据或模型权限。

`verified_version` 优先报告核实的程序版本，未核实时给出版本基准。`local.sha256` 沿用原有字段，`match` 表示通过原生程序校验，包含 Windows 签名通道。其他状态为 `mismatch`、`unsupported_platform`、`unknown` 或 `not_applicable`。本机版本与 `verified_version` 相同、不同或无法确认时，`compatibility` 分别为 `verified`、`unverified` 或 `unknown`。[本机版本证据](../../internal/platform/agentenv/inspection.go) 检查报告用 `+pre.` 标明预发布版，例如 `0.178.0-alpha.5` 显示为 `0.178.0+pre.alpha.5`。上游更新提示只比较三段数字。安装选择、会话绑定和握手保留原始版本。

`official_cli_check` 命令默认 `check_upstream=false`，支持的产品返回 `upstream.state=not_checked`。桌面端刷新实例版本时显式设置 `check_upstream=true`，每次只发一次匿名 HTTPS GET，最多 5 秒，解压后最多 1 MiB，不跟随重定向。Codex 和 Kimi Code 分别查询 GitHub 上 `openai/codex` 和 `MoonshotAI/kimi-code` 的最新正式发布，核对 `rust-v` 和 `@moonshot-ai/kimi-code@` 标签前缀。Antigravity CLI 查询 GitHub 上 `google-antigravity/antigravity-cli` 的最新正式发布。Claude Code 查询 npm 的 `@anthropic-ai/claude-code/latest` 并核对包名。

查到稳定版时上游状态为 `available`，查询失败时为 `unknown` 并保留本机结果。整个操作取消或到期则返回命令错误。`update_available` 仅在本机和上游版本均可比较时按 SemVer 判断上游是否较新，否则为 `null`。更新提示不会触发下载或安装，也不改变 Driver 启动时的版本和权限要求。[上游查询与比较](../../internal/agentrelease/release.go)

**只读账户。** 本机登录的 Codex 与 Claude Code 按[实例刷新规则](#检查实例与发现模型)请求 `official_account_read`。检查通过本机程序读取登录状态，可能联网。只显示脱敏邮箱、认证方式和套餐。缺失信息显示“未知”，其他产品可返回“不支持”。请在官方程序中管理登录。此操作不修改凭据，也不查询配额。

**检查并更新。** 发现上游新版本后，可点实例的“预览更新”。可执行的目标版本由 Core 核验，可能早于上游。也可点目录顶部的“预览 CLI 更新…”，先核对每个安装的来源、当前版本、目标版本、共同使用它的已启用实例和处理指引。同一安装只执行一次。请核对影响范围，点“确认更新”才会执行。预览可以直接取消。

- 仅支持在 Windows x64 上将符合条件的本机登录版全局 npm Codex 从 `0.171.0` 或 `0.177.1` 升至 `0.177.4`。已通过签名校验的更高版本不会自动降级。桌面应用随附的 CLI 请用对应桌面应用更新。其他安装按指引手动处理。通用 ACP 程序不参与自动更新。
- 执行中可请求取消，已发生的安装操作不会回滚。逐项核对已更新、失败、跳过、已取消或结果未验证，以及可用的执行后版本。安装占用时请等待任务结束，配置或安装变化时重新预览。若回执丢失（`run_unresolved`），**先重新检查已安装版本，切勿重复执行**。窗口不会自动重试。[安装与预览逻辑](../../internal/core/inspection_cli_update.go)

## 推理强度与可选档位

`provider.<id>.supported_efforts` 给每个**精确模型键**列出可显式选择的档位，例如 `"supported_efforts":{"vendor/chat":["medium","high"]}`。这里的键是 `实例/vendor/chat` 中的 `vendor/chat`，区分大小写，不能用服务端实际模型 ID 或其他实例的同名条目替代。数组内的值必须非空、不重复。

- Native 只接受 `openai-chat` 或 `openai-responses` 的 `models` 目录键。普通模型偏好仍用 `models.<key>.reasoningEffort`。
- Codex 和 Claude Code 的配置清单按 `model_ids` 中的原始 ID 保存，每个模型最多 32 个不同档位。档位区分大小写，匹配 `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`。以该模型实际报告的原值为准，不从显示名、默认标签或其他模型推断。删除目录键时相应档位也会移除。
- [通用 ACP 程序](#通用-acp-程序)使用对应模型的 `thought_level` 选项值。ID 最多 64 个字符，以英文字母或数字开头，其余可含英文字母、数字、`_`、`.` 或 `-`。
- `reasoningEffort` 和 `model_efforts` 是偏好，不能推出其他可用强度。普通子任务只能从[任务目录](tools.md#普通任务分派)声明的选项中选择。角色候选按[绑定与强度](#新建与编辑角色)核对，工作流按节点冻结。Antigravity CLI 用完整模型名区分变体。Kimi Code 的 `default` 和 `yolo` 由权限映射，不提供独立的推理强度或普通程序模式。

**本轮选择。** 本机登录的 Codex 和 Claude Code 可在普通对话中使用该模型刚报告的档位，无需先保存。选用清单外的档位须有 Core 的有效报告。**报告有效期为 5 分钟**，与定时刷新间隔分开计算。发送前若需要这份报告且缺失或过期，桌面端会按授权自动重新查询目标实例，即使已关闭定时刷新。能按已有配置核实的离线档位无需为此联网。

Core 启动轮次时还会核对程序安装、实例、版本、登录范围和精确模型 ID。档位缺失、来源变化或无法核实时保留草稿，停止发送，不会自动降档。请核对目标后重选强度或恢复默认。手填清单、角色绑定或安装预览都不能单独授权新增档位。

**离线配置。** Claude Code 已支持的离线值为 `low`、`medium`、`high`、`xhigh`、`max`，Codex 还包括 `none`、`minimal`、`ultra`、`persistent`。该范围仅用于核对离线配置，不代表每个模型都支持这些值，也不限制程序新报告的档位。[档位校验](../../internal/core/official_effort.go)

**保存偏好。** 查询不会自动改写配置。编辑对应的模型时，可保存偏好及该模型报告的清单。需要持久 Core 的 `profiles` 和 `inspection` 权限。查询失败或离线编辑时，同一来源保留仍在目录中的模型档位。更换驱动、官方程序或登录范围后须重新核对。[官方目录保存](../../desktop/ui/src/official-discovery.ts)

桌面端按实例和精确模型键列出档位。中英文界面都保留原始值，例如 `medium`、`high`、`xhigh`。程序默认、继承和未核实状态另行标注。未能核实的已存值会标注提示，核对后再决定保留、改选或继承。没有清单时，仅支持自定义强度的角色或模型编辑器会提供高级入口。用途绑定、工作流节点和启动选择只继承强度。

[普通对话](installation.md#选择下一轮模型)可在发送前为这一次选档。没有显式选择时用模型设置或后端默认，下一轮重新按此规则处理。已绑定角色、群星节点和续接的子任务不接受这种覆盖。

[校验](../../internal/providerconfig/official.go) · [目录与快照](../../internal/providerconfig/view.go) · [配置示例](../../configs/agent.json.example)

## 模型角色

顶层 `models` 按用途配置默认模型，值为 `provider/model`，空值视为未配置。主模型由顶层 `model` 指定，填写 `models.main` 会导致配置加载失败。

保存配置时，Core 检查所有已绑定的用途槽，包括已关闭的功能。主模型可使用 Native、Codex、Claude Code、ACP（Kimi Code 或通用程序）或 Antigravity CLI。`subagent` 和 `web` 可使用 Native、Codex 或 Claude Code，`compact` 仅支持 Native，`image` 仅支持开启 `imageOutput` 的 Native Responses 目录项。不支持的组合返回 `config_invalid`。这项限制适用于配置槽。普通任务可按当次 `list_models` 目录显式选择获准的通用 ACP 实例。

| key | 用途 | 未配置时 |
| --- | --- | --- |
| `subagent` | 非 web 子会话的默认模型及 web 子会话的回退 | 父会话模型 |
| `compact` | Native 日常文本摘要和[交接时的压缩](#交接时的压缩) | 日常摘要沿用该段首轮模型，压缩导入在本机精简 |
| `web` | web 子会话 | subagent → 父会话模型 |
| `image` | 普通对话专用绘图模型 | 仅当本轮会话模型自身具备同样的绘图能力时使用它 |

`models.subagent` 受 task 控制，`models.web` 需要 task 和 web 均启用，`models.compact` 受 `chat.compaction.enabled` 控制。未配置的用途槽按表选择目标。普通轮次的 `subagent_model` 只覆盖本次未另行选模且没有固定绑定的新子任务，详见[普通任务分派](tools.md#普通任务分派)。压缩和绘图的接收方在实际调用前核验。

**日常自动压缩。** 每段 Native 会话固定首轮的文本摘要目标。首轮未设置 `models.compact` 或关闭自动压缩时，目标是当时的主模型。后来开启压缩也只向它发送摘要请求。新增、改选或清空压缩槽只影响新会话和交接中新建的会话段。切回已核实的原线程时沿用原绑定。原目标仍可用时，旧会话可继续使用它，其他新选目标缺钥不会阻断旧会话。原目标被删、改址或实际模型变化时，压缩调用无法使用原目标，不会自动改投，普通文字续聊可继续。只换密钥时下一轮使用新值。

**专用绘图**。在“Agent 选项 → [默认分配](#默认分配) → 绘图”中选择符合条件的模型，例如 `"models":{"image":"art/studio"}`。须先在 `art` 实例为 `studio` 启用 `imageOutput`。留空或省略 `image` 时，Core 只检查当前生效的会话模型能否自绘。选择的是聊天模型，即使配置专用模型，普通聊天也不会改投。绘图另有[数据与计费边界](installation.md#绘图预览与另存)。

每个会话段固定绘图授权上限及专用目标。新增或更换用途绑定不会将旧对话改投新目标。首次或替代交接新建会话段，恢复原线程时核对原段，保留原段的绘图授权。已绑定的专用目标被删、改址、丢失凭据或失去绘图能力时，绘图请求会失败，未调用绘图的文字对话可继续。单独换钥按连接规则生效。未配置专用目标时，显式换模按新的生效模型重新判断自绘能力。[目标核验](../../internal/providerconfig/media.go) · [按段绑定](../../internal/core/drawing_binding.go) · [调用核验](../../internal/core/drawing.go)

未选角色模板的新子会话显式指定的 `task.model` 须命中[当轮可用目录](tools.md#普通任务分派)，优先于用途槽。续接子会话保留已绑定模型与强度，不再传入选模参数。网页搜索后端由 `chat.web.search` 控制。CLI / TUI 模型选择规则见[使用说明](usage.md)。

### 交接时的压缩

无模板的普通对话无法恢复或核实原线程时，选择[“继续切换并发送”](installation.md#预览与确认交接)才会为新线程精简交接资料。首次交接直接发送筛选过的资料，恢复原线程只补充它尚未收到的资料。预览不调用模型。

在[共享资料](installation.md#管理共享资料)中，展开来源的“更多操作”才会看到“永久撤回”。确认后所有目标都不能再查回该来源，可能收到过它的旧线程也不能复用。撤回无法撤销，已交付的外部副本仍会保留。

- **只在本地精简交接资料**时，在“Agent 选项 → [默认分配](#默认分配)”将“压缩”设为“未指定 · 交接时本地精简”并核对自动保存状态。也可在配置中省略 `models.compact`。这仍允许 Native 日常文本摘要使用该会话段的首轮模型。设置 `chat.compaction.enabled=false` 还会关闭日常自动压缩及其超限重试。
- **使用模型生成导入摘要**时，保留 `chat.compaction.enabled=true`（默认开启），并显式为 `models.compact` 选择一个 Native HTTP 模型，例如 `"models":{"compact":"router/summary"}`。即使想用当前主模型，也须显式选择。确认前核对预览中的完整引用。压缩模型会收到按本轮语言生成的摘要指令和双方都获准接收的选定原片段，可能**另行计费**。新问题、手写引文、附件和运行规则不随压缩请求发送。
- 本轮用同一配置快照。压缩模型最多调用一次，不换模型、不重试。可选摘要调用不可用、失败、返回不合格或超窗时，使用同一批材料在本机精简并显示[原因](architecture.md#压缩结果与签收)。最终目标仍要容纳新问题和精简结果。只要必需的原连接、认证范围、权限或已绑定的压缩与绘图目标失效，交接就会停止，不能用本地精简绕过。

新 Native 段的模型压缩收件人与该段绑定一致。官方目标即使使用 Native 模型生成导入摘要，也只为这次导入记录压缩收件人。预览后更改路由或授权要重新准备。仅轮换密钥时按轮使用新值。[摘要绑定](../../internal/core/compact_binding.go) · [导入范围与模型](../../internal/core/handoff_import.go) · [请求与回退](../../internal/core/scheduler_import.go)

## 任务角色

**职责**用于选择[运行规则](skills.md#运行规则)。默认 `general`，`explore` 始终只读，`web` 仅供子任务并要求同时启用 task 和 web。自定义职责沿用所在节点的模型与权限计算。选择名为“主代理”的职责不会自动套用同名角色模板。

自定义职责只取自本机有效配置的顶层 `roles`，例如 `"roles": ["reviewer", "主代理", "設計 / 🪐"]`。不能重复或使用上述三个内置名。名称会出现在提示与历史中，勿填凭据或 `{env:…}`、`{file:…}` 引用。打开项目不会登记职责。含未登记职责的模板可打开修复，执行前须先登记或改选。[配置示例](../../configs/agent.json.example) · [职责校验](../../internal/providerconfig/resolve.go)

**在终端登记。** 持久 TUI 用 [`/model manage` → 登记职责](usage.md#程序与工具管理)，确认后写入本机配置。登记与选用分开，结果未知时从原管理入口核实回执。

**在桌面登记**。新对话打开“Agent 选项 → 模型与职责 → 主任务职责”，角色编辑器展开“职责”。可选择内置或已登记项。缺少 `config_manage` 时仅列内置项。点“新建职责”，核对原名，再点“登记并选用”。同名时直接“选用已有职责”。登记立即写入本机配置，收到成功回执才回填。发送对话或[保存模板](#新建与编辑角色)仍是单独操作。取消模板或模板保存失败都不会撤销登记。

**断线或登记结果不明时**，填写的原名和待核实状态只保留在本窗口的原草稿中。移开焦点或收起浮层不会丢失原名。回到原工作区并恢复 `config_manage` 后，重新展开原对话的“主任务职责”。窗口会重读当前配置，按原文核对是否存在。配置变版或回执不明时，仍打开的选择器也会先重读。读取失败可点“重读职责”。已存在时手动点“选用已有职责”，未找到时请先核对配置。核实不会自动登记、重发或回填。

断线后的原模板窗口只读，可在其中查看职责原名和核实结果。恢复权限后可重读职责。请先记下需要保留的内容，再从目录重新打开编辑器，手动选择职责。取消选择、选用职责或放弃所属草稿会清除这份登记草稿，已写入的登记仍然有效。[职责选择器](../../desktop/ui/src/role-choice.ts) · [管理接口](architecture.md#配置目录与管理命令)

[轮次 CLI](usage.md#持久轮次)用 `--role`，普通根轮用 `start_turn.role`，[普通子任务](tools.md#普通任务分派)用 `task.kind`。普通手动续轮省略时沿用当前职责。`run --role` 或 `start_turn.role` 可以在普通续轮指定职责，桌面端与 TUI 沿用原职责。新登记不会改变正在运行的轮次和已准入的子任务。

### 名称与标识

自定义职责、角色模板 ID、工作流 ID、节点、连线、端口及类型 ID 均为 **1–64 个 Unicode 码点**，至少含一个非空白字符，拒绝控制字符和无效 Unicode。可用中文、日文、表情、空格和斜线。首尾空格保留，区分大小写，不作 Unicode 归一化。例如 `設計 / 🪐` 是一个完整 ID，预组合和分解写法也会被当作不同 ID。搜索可忽略大小写，选择和引用请保留原文。

这些规则不改变官方程序实例 ID、模型引用、规则目录别名、系统枚举、修订和会话 ID 的格式。[标识校验](../../internal/driver/profile.go) · [工作流字段](../../internal/workflow/codec.go)

## 模板作用域与版本

角色模板和工作流模板分别存为 `profiles/profile-<stem>.json` 和 `workflows/workflow-<stem>.json`。ID 匹配 `^[a-z][a-z0-9_-]{0,63}$` 时直接用原文作 `stem`，其余用下划线 `_` 加原始 UTF-8 字节的 SHA-256（64 位小写十六进制）。Core 会核对文件名和正文声明。不要把名称中的斜线当成目录，也不要把文件名摘要填进 ID 或引用。[文件名映射](../../internal/driver/profile.go) · [文件枚举](../../internal/templatestore/store.go)

同 ID 选优先级最高的 `active` 完整文件，不合并字段。`archived` 只撤下所在层。[目录校验](../../internal/templatestore/files.go) · [模板接口与预检](architecture.md#模板接口与预检)

| 作用域（从低到高） | 基础目录 | 适用范围 |
| --- | --- | --- |
| `global` | `<config>/` | 跨项目复用 |
| `workspace` | `<config>/workspaces/<key>/` | 私有模板。`key` 是已核验目录身份的 SHA-256，同目录别名共用，不同检出分开 |
| `project` | `<workspace>/.starscode/` | 可随项目共享。只放公开声明与提示词，勿放凭据、`{env:…}`、`{file:…}`、宿主路径、启动参数或 Provider 配置 |

文件为单个 UTF-8 JSON 对象，`schema_version` 为 `1`，原文件和规范化结果各限 128 KiB，拒绝未知字段和重复键。声明和引用均用[原始 ID](#名称与标识)。Core 从目录确定 `scope`，对规范化 JSON 计算小写 SHA-256 作为 `revision`，两者均不写入模板顶层。角色权限与模态排序，提示词的 CRLF 转为 LF。图按 ID 排序并补齐默认值，显示名、状态和布局也参与版本计算。模板路径拒绝链接、重定向及项目目标与私有配置目录重叠。[角色编码](../../internal/agentprofile/codec.go) · [图编码](../../internal/workflow/codec.go)

## 角色模板

角色模板可以复用提示词、模型绑定和权限上限。[开始新对话](installation.md#在新对话中选用角色)用**恒星**（`kind=star`），子任务用**行星**（`kind=planet`）。在 [Agent 输入区](installation.md#新建线程与发送下一轮)可用 `system_prompt` 临时替换角色初始提示词，或通过“临时子任务模型”（`subagent_model`）为本轮子任务指定默认模型。两者不改变角色文件、工具权限或全局用途绑定。[示例](../../configs/agent-profile.json.example)中的 `code-review` 是只读审查行星，使用前需在 `roles` 声明 `reviewer`。[角色 Schema](../../configs/agent-profile.schema.json)

### 浏览与预检角色

在交互式终端按 `F4` → `3` 浏览、预检和[管理角色](usage.md#选用和管理角色)。要用生效的恒星开启普通对话，在新对话按 `Ctrl+L` → `F3`。临时模式只能读取和使用已有模板。

在 Windows 桌面端点左侧“群星 → 管理 → 角色”。多个角色可绑定同一实例上的模型，各自保留提示词、职责和权限。未打开项目时仍可管理和恢复全局角色。[打开项目](installation.md#查看线程与任务树)后，“当前生效及归档”按**项目 → 工作区 → 全局**的顺序，为每个 ID 取第一份已启用的完整模板，并单列归档项。可通过“筛选或刷新目录”切到[具体层](#模板作用域与版本)查看被遮蔽的版本。

在左栏按名称或 ID 搜索，单击角色查看种类、职责、初始提示词、模型绑定及权限。也可从行尾“⋯”或右键菜单选“查看来源和版本”，直接展开并聚焦版本信息。窗口按来源层、ID 和版本（`profile_ref={scope,profile_id,revision}`）核对详情。若版本已变，请刷新角色目录后重选。

用**群星预设来源**可在当前范围跨页筛选。选[预设名称](#从群星预设新建)查看声明来自该预设的角色，选“未标注”查看没有 `workflow_preset` 的角色。来源不从名称或提示词推断，也不授予权限。一个角色可供多个工作流复用，使用前请核对当前指令、模型和权限。

打开角色详情后自动检查当前项目中已保存且生效的版本，可点“刷新预检”重查。窗口只检查文本输入和输出，不传父调用。结果显示“配置预览”或“运行快照”、权限上限、结论和原因。若已解析出模型，还可核对请求模式、生效模式和生效权限。通过检查的 Native 候选会显示预选预算。行星缺少父调用时可显示“有条件”（`parent_required`），已知限制会直接显示“已拒绝”。预检不会固定快照、选用角色或启动任务。[预检规则](architecture.md#模板接口与预检)

这些操作独立于 `config_manage`。浏览需 `agent_profiles_read`，预检另需 `agent_profiles_use`。写入需持久 Core 的 `agent_profiles_manage`。只有管理权限时可在具体层新建，无法查看或修改已有角色。[桌面桥](architecture.md#windows-桌面桥)

### 新建与编辑角色

在“群星 → 管理 → 角色”点 `＋`，选择“新建恒星”“新建行星”或“内置角色预设”。默认新建到全局，按具体层筛选时沿用该层。编辑已有角色可从右键菜单直达，或在详情中点“编辑”。

**12 个本地预设默认关闭，均自动分配模型。** 浏览预设不会写文件。点“启用预设…”打开已选“启用”的草稿，核对名称、职责、模型、初始提示词和启用状态，确认新建后才生效。已有同名项打开原配置，不会套用预设。空白新建默认“启用”和执行模式（agent），预选写文件和 Shell，恒星还预选“分派子任务”。保存前请核对权限，也可以改为“停用 · 归档”。

| 类型 | 预设 | 初始模式和预选权限上限 |
| --- | --- | --- |
| 恒星 | 主代理、交付协调 | `agent`，分派子任务、写文件、Shell |
| 恒星 | 需求规划、架构设计 | `plan`，只读 |
| 行星 | 代码探索、技术调研、代码审查 | `plan`，只读 |
| 行星 | 前端开发、后端开发、缺陷修复 | `agent`，写文件、Shell |
| 行星 | 文档编写 | `agent`，写文件 |
| 行星 | 测试验证 | `agent`，Shell |

“代码探索”使用 `explore`，其余预设使用 `general`。未列出的权限默认关闭。[预设内容](../../desktop/ui/src/profile-presets.ts)

**启用或恢复前请核对权限。** 展开“高级设置”可取消预选权限，确认页可返回“调整权限”。为下级预选的写入与 Shell 同样授权恒星自身，**Shell 也能修改文件**。未勾选“分派子任务”的恒星不能启动子任务。祖先权限、项目覆盖和后端能力还会收窄权限。只读或部分写入授权需选择能够强制执行这些限制的后端。窗口不会为适配后端自动补权或更改连接。

| 表单 | 填写方法 |
| --- | --- |
| 名称与模板 ID | 名称必填。新 ID 从名称预填，可在“高级设置”修改。同一层的 ID 须唯一，已有 ID 只读。 |
| 职责与初始提示词 | 选择或[登记职责](#任务角色)，仅行星可选 `web`。`role` 用于查找角色规则，`initial_prompt` 可留空，参与[运行规则](skills.md#运行规则)合成。当前[桌面角色编辑器](../../desktop/ui/src/profile-bindings.ts)给恒星显式绑定 Kimi Code 或 Antigravity 时，仍要求这里留空并关闭“分派子任务”。可在[普通对话](installation.md#新建线程与发送下一轮)单独指定当轮提示词。 |
| 模型绑定 | [“自动分配”](#自动分配模型)（`{"slot":"default"}`）从合规候选中选模型。也可点“指定模型”，从已保存目录选首选模型，或展开“高级 · 手填模型”填写后端和完整引用，如 `native` 和 `router/vendor/chat`。 |
| 请求模式与权限上限 | `mode` 选 `plan` 或 `agent`。`permission_ceiling` 可勾选写文件、Shell、MCP、子任务（`file_write`、`shell`、`mcp`、`task`）。**全不勾选即四项全禁**（`[]`）。勾选只设上限，实际权限由 Core 核定。 |
| 工作目录 | 恒星选“继承工作目录”（`worktree=inherit`）。“独立检出”（`isolated`）仅供持久 Core 中可写的 Native 行星使用，禁用 Shell 和 MCP。[权限与隔离](architecture.md#core-同级-worktree) |
| 输入与输出 | `input_modalities`、`output_modalities` 各至少选一项，默认均为 `["text"]`。可声明图片或视频，但不能扩展模型能力。桌面新对话需两边都保留文本。 |

**给角色设置多个模型。** 连接支持 `profile_model_candidates` 时，选“指定模型”，选好首选后在“高级设置”点“添加备用模型”。每项可单独选模型和强度，调整顺序时强度随该项移动。已存档位无法核实时请核对原值，重新选择或明确改为继承。改回自动分配后保存会移除指定模型、备用项和独立强度。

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

**指定了首选和备用模型时**，Core 按顺序选择，可跳过已确认缺失的实例、封闭目录中的模型键、凭据引用或官方程序。模型发现列表没列出某个名称，单凭这一点不会跳过它。配置错误、权限不足或不支持所需模态时停止。候选全部用尽会提示 `profile_candidates_exhausted`，请检查角色和对应连接。群星中这类角色在启动时按节点分别选定模型，分派和返工沿用[冻结结果](database.md#工作流实例与产物)。

**请求发出后何时换用备用模型？** 这项功能只用于普通新会话或新子任务首次执行多模型角色时。Native 直连的首次推理因限流或配额不足被拒绝，且[响应能证明请求尚未执行](provider-protocols.md#角色候选的切换条件)时，Core 才会按顺序尝试下一项。每次被服务拒绝消耗一步，沿用原任务和剩余预算。“角色候选切换”会开始新的模型尝试，子任务的执行号保持不变。没有备用项可用时显示“角色候选已耗尽”。切换前会重新核对权限、工作目录和模型能力。

已收到输出、思考或用量，已使用工具、发起审批或分派子任务时，Core 不会重发请求。取消、超时、断流、结果不明以及绘图和视频请求也不会重发。仅注册绘图工具不算已调用。角色候选切换会重新核对所选模型的工具与绘图能力，发出绘图请求后不会改用备用项。

官方程序没有提供这种未执行证明。Claude 自身的模型回退会单独提示。续聊和续接子任务沿用最后生效的模型与强度，不会从首选重新尝试。

普通子任务和 `profile_preflight` 按文本输入、文本输出检查。普通根轮按本次附件、待回放输入和请求的输出检查，工作流按实际端口检查。不支持所需模态时返回 `modality_unsupported`。[准入检查](../../internal/core/media_capabilities.go)

**要让主 Agent 自动选择行星，** 请把角色保存到全局或工作区，启用它并保留文本输入和输出。主 Agent 需要有“分派子任务”权限。每轮的[可用目录](tools.md#普通任务分派)会排除被项目同名角色遮蔽的模板。

**项目角色可随 Git 分享。** 生效的项目行星也可按目录和父任务权限参与[普通任务分派](tools.md#普通任务分派)。勿填凭据或本机配置。覆盖同 ID 的工作区或全局角色时，须沿用最近一层已启用版本的种类、职责、首选和所有备用项（含顺序与强度）以及目录策略，模式与权限只能收窄。换绑请用新 ID 并显式选择。[覆盖校验](../../internal/agentprofile/resolve.go)

新建时点“新建…”，核对工作区、物理层、模板 ID、模式和权限。点“创建”或“创建并启用”。新建要求该层尚无同 ID 文件（`absent`）。

已有角色的有效修改自动保存。扩大权限或启用后可能遮蔽下层同 ID 角色时，请核对提示，再点“确认生效”。保存会整份替换所读版本，不启动任务。启用后可在“当前生效及归档”中预检，再单独[选用角色](installation.md#在新对话中选用角色)。

### 自动分配模型

**恒星由谁选？** 使用“自动分配”的恒星首次启动时（包括未指定监督模型的群星工作流），Core 先按权限、任务类型和输入输出筛选已配置的模型。只有一个可用项就直接使用。多个可用项时，**StarsCode 会尝试向当前配置的主模型额外发送一次选模请求，可能单独计费**。普通角色预检只给出可行示例。星链请求[本次节点权限或简报共享](#星链启动权限)时，预检会确定一组模型，启动时复核这组选择。普通无模板聊天、显式固定模型、按顺序尝试备用项、续聊和恢复都不发这次请求。

- 选模只提供任务开头最多 4096 个 UTF-8 字节的文字节选、角色职责、是否监督工作流、输入类型和候选模型及能力。会遮盖识别出的路径，不附带历史、附件内容、规则或角色提示词。请先确认主模型适合接收这段文字。
- 主模型可用 Native 直连 API，或隔离、只读且禁用工具的 Codex、官方直连 Claude Code。Kimi Code、Antigravity CLI 和通用 ACP 不支持隔离选模。需要明确目标时可直接为角色指定模型，或在群星选择节点模型或“本次主模型”。
- 主模型不支持选模、调用失败或返回的目标不在候选中时，只要请求未取消，Core 就采用首个通过预检的候选执行一次，不会重发选模请求。失败的选模尝试仍可能计费。诊断中的 `core/model_route` 记录选模失败，实际轮次是否启动请查看 `core/turn_start`。若桌面收到 `model_route_failed` 并显示任务未启动，可核对列出的可用候选后点选提交。[选模请求](../../internal/core/star_route.go) · [启动选择](../../internal/core/turn.go)

**行星由谁选？** 正在执行的主 Agent 或群星恒星直接选择合规的行星模型，省略时采用合规预选项，无需另发选模请求。模型预选优先考虑对应[用途槽](#模型角色)和父模型。分派普通子任务时，可为新行星显式指定符合条件的已配置模型，包括原有固定绑定的行星。该选择仅影响本次任务。续接不能改派，群星还受冻结图和本次权限方案约束。[普通任务](tools.md#普通任务分派) · [群星监督](tools.md#工作流监督)

### 归档与删除角色

右键角色行或点“⋯”，选“移至已归档”保留文件，归档提示中可点“撤销”。展开“已归档”，从菜单点“恢复”或在详情点“恢复启用…”，核对配置并确认。未打开项目也可恢复全局角色。要直接移除活动或归档角色，选“永久删除…”，核对范围、ID 和版本，再点“永久删除”。此操作无法撤销，引用它的星链需重新绑定。角色模板不会随会话自动清理。

归档和删除只影响所选层。下层同 ID 的角色可能重新生效，恢复时又可能被遮蔽。请在“当前生效及归档”中核对并重新选择，旧引用不会自动改绑。已有会话继续使用[冻结副本](database.md#轮次绑定与规则记录)。

### 核实角色写入结果

“重读原目标”需要角色读取权限（`agent_profiles_read`）。若连接已更换，请先核实原目标，再从目录重新打开后编辑。

- **版本冲突**（`profile_conflict`）时，点“重读原目标”对照当前文件与保留的草稿或原版本。新建可选“保留草稿，另选 ID”。编辑时若文件仍在且启用状态未变，可选“保留草稿，改用此版本编辑”，核对后再编辑。状态已变或文件已移除时，请返回目录重新选择。
- **操作结果未知**时，回到原工作区，恢复读取和回执查询权限后点“核实原回执”。仅重读文件不能确认原写入结果。详见[编辑草稿](#自动保存与编辑草稿)。[角色管理](../../desktop/ui/src/profile-management.ts) · [编辑表单](../../desktop/ui/src/profile-editor.ts)

## 工作流模板

### 从群星预设新建

在交互式终端按 `F4` → `2`，用 `W` 选工作目录，`P` [从预设开始](usage.md#从预设或已有星链启动)。要自己[编辑星链图](usage.md#编辑星链图)，用 `N` 建空白图，`G` 建基础图，或选中已有图按 `E`。

在桌面端打开 **群星**，点“星链”旁的 `＋`，从空白星链、基础星链和六套内置预设中选择。六套流程默认未启用。浏览、切换和放弃未提交的草稿不会创建角色或工作流，也不请求模型。选中预设可核对步骤、要复用或补建的角色、权限和费用。

| 预设 | 必经阶段，最后一步为终点 | 交付重点 | 可退回的阶段 | `workflow_preset` |
| --- | --- | --- | --- | --- |
| 快速定位 | 代码探索 | 入口、触发条件、调用证据和待验证的假设 | 无 | `quick` |
| 独立审查 | 代码探索 → 代码审查 | 按严重程度列出问题和依据。发现阻断问题仍交付报告，保留未通过结论 | 无 | `review` |
| 缺陷修复 | 代码探索 → 缺陷修复 → 测试验证 | 根因、同类影响和回归证据 | 验证退回修复 | `fix` |
| 完整开发 | 代码探索 → 功能开发 → 代码审查 → 测试验证 | 逐项对照验收条件、实现、审查证据和待验项 | 审查或验证退回开发 | `delivery` |
| 前后端联调 | 后端开发 → 前端开发 → 测试验证 | 接口样例、异常处理、复现条件和责任方 | 验证退回后端或前端 | `fullstack` |
| 调研与文档 | 技术调研 → 文档编写 → 人工验收 | 一手来源、适用版本和未证实内容，由你验收 | 验收退回编写 | `docs` |

每图由一颗恒星向每颗行星[委派并传递任务摘要](#快捷连线)。相邻阶段另传各自的文本产物。带返工边的预设默认单边返工初始 2 次、运行期冻结上限 4 次，默认节点重试 2 次，全图最多尝试 128 次。人工验收由人放行或退回，无角色、模型或输出。[预设图](../../desktop/ui/src/workflow-presets.ts) · [审阅与返工](tools.md#工作流监督)

六套预设都要求恒星按图分派、逐项核对证据，并列出失败和待验项。行星按各自职责交付。恒星不得直接改文件或绕过连线，没有可用的修改路线时应请你决定。独立审查没有返工边，报告未通过也不会自动返工。

**已有相同工作流时**，窗口会跨页核对当前生效的完整图和角色版本。从预设进入时先选匹配项，点“直接使用”或“另建副本”。复用时填好任务，点“启动任务 →”按本次权限预检和启动，不重存图或角色，也不需要两项管理权限。改过连线或节点模型的图会保留原样，可从左栏[手动运行](installation.md#启动工作流)。

**新建时无需先建角色。** 图和补建的角色默认保存在全局，跨项目可用。按具体层筛选后，新建时沿用该层。可改“创建范围”，改动后会重新核对引用。在高级选项中核对 ID 和本次主模型，或手选角色。工作区模板只用于本机当前项目目录，**项目层的图和角色可能随 Git 分享**，勿填凭据或宿主配置。

- **自动配齐**。新角色只处理文本，继承工作目录，自动分配模型。窗口从图所在层及更低层查找各 ID 的最高优先级活动版本，只考虑当前项目生效的角色。只有一个角色符合上述设置，且种类、职责、中文或英文预设指令、模式和最小权限全部匹配时，才自动复用。没有或有多份时，默认用空闲 ID 新建。固定模型、自定义指令或额外权限须手动核对选用。复用不改原模板。
- **保存的权限**。快速定位、独立审查的协调恒星用 `general`、`plan`，只勾选“分派子任务”。其他恒星用 `general`、`agent`，再加下级需要的写文件或 Shell 权限。探索、审查、调研预设为只读。开发和修复预选写文件与 Shell，文档编写预选写文件，测试验证预选 Shell。新任务中，宿主禁止 Native 恒星直接写文件、执行 Shell 或调用 MCP，按图获准的行星保留相应能力。**Codex 和 Claude Code 官方恒星仍可能直接写入。Shell 也能修改文件。**
- **权限快捷方案**。只有明确要为所有阶段新建执行角色时，才在“高级选项”选“Native 开发”或“官方 CLI 完整执行”。两者都授予写入与 Shell，后者还包括 MCP。探索角色会改用 `general`。只想调整这一次运行，请用[星链启动权限](#星链启动权限)。
- **后续复用**。补建的是已启用的普通角色模板，可供其他工作流选用。恒星可用于[新对话](installation.md#在新对话中选用角色)。全局、工作区和项目行星还可按上级权限和目录规则参与[普通任务分派](tools.md#普通任务分派)。可显式给出有效的项目行星引用，被遮蔽的同名版本不可用。

**选择保存还是运行。** “创建星链”无需任务正文，只补建缺项并回读，有权限时自动预检，不调用模型、不启动。填写“本次任务”后点“创建并运行”或按 `Enter`，窗口先逐项保存角色，再用回执中的版本新建图，不覆盖已有文件。请先核对本次模型和[简报共享](installation.md#行星简报和文本产物)。若需新增权限，确认后才会运行。预检报告缺失、版本失效或有节点被拒绝时不能启动。“有条件”由 Core 在运行时核实。运行按用量计费，[自动选模](#自动分配模型)可能额外计费。

**来源和版本。** 从预设新建的图与补建的角色会记录上表中的可选字段 `workflow_preset`。已有和复用的模板不补写、不改修订。编辑、归档和恢复保留原声明。有值时它参与[修订计算](#模板作用域与版本)，省略时原有哈希不变。该字段可用于[筛选角色](#浏览与预检角色)，不能证明内容匹配，也不授予权限。

**写入可能部分成功。** 失败、断线或切换项目时，后续步骤停止。窗口保留草稿，已建项不回滚。请逐项核对“复用”“已新建”“已拒绝”“未提交”和“结果未知”。

**有步骤结果未知时**，请核实原请求。已创建的角色可能已被其他任务使用，不要重新创建整套预设。

1. 回到原项目和原预设，在待核实步骤点“查询原请求回执”。也可先“暂时收起”，从“查看操作”返回。
2. 核对每一步的结果与版本。仅重读当前文件不能证明是哪次写入生效。若原请求已完成、当前版本已变化，先处理版本冲突。
3. 确认已生效的角色和图后再处理缺项。核实回执不会启动任务。

若[启动结果未知](installation.md#启动工作流)，请在原项目核实，切勿换入口重发。[角色匹配](../../desktop/ui/src/workflow-preset-roles.ts) · [分步保存](../../desktop/ui/src/workflow-preset-batch.ts)

### 更新预设提示词

在已有星链的准备页或预设列表看到“查看预设更新”时，点开对照各节点的原提示词和新版提示词，核对角色来源、版本、权限和模型。窗口按实际图和角色版本识别前两版中英文预设，升级时保留原提示词的语言。仅名称相同或标了相同的来源，不能据此更新。

- 选“沿用当前版本”或关闭预览，原星链和角色不变。
- 选“另存新版副本”会创建另一条星链，只替换与旧预设精确匹配的角色提示词。可复用的新版角色直接引用，其余按需新建。自定义角色、模型选择、权限和预算保留。原图、共享角色和运行中的任务不变。
- 保存副本不会启动任务。点“使用新版副本”后再核对项目和权限。中断时按原请求逐项核实，再补缺项。单独的“更新预算…”只处理建议次数，不更新提示词。[副本比较与保存](../../desktop/ui/src/workflow-preset-update.ts)

### 星链启动权限

在桌面端已有星链的“权限与预检”或预设的“高级选项”里，按节点选择本次权限。在[终端准备页](usage.md#从预设或已有星链启动)用 `Tab` 选节点，`←` / `→` 调整权限，`R` 预检。选择只影响新启动的任务，不改普通对话、角色模板和已启动的星链。

| 选择 | 实际效果 |
| --- | --- |
| 沿用角色权限 | 按原模板核验。`plan` 和 `explore` 保持严格只读。 |
| 严格只读 | 要求后端强制禁用写文件、Shell 和 MCP。无法强制时阻止该模型运行。 |
| 只读优先 | Native 使用强制只读。**Codex、Claude Code 只能靠指令要求只读，仍可能写文件、执行命令和调用 MCP。** 启动按钮旁会标出相关模型和节点。 |
| 正常执行 | 依角色和实际后端核验执行权限。需要增加权限时，逐项列出差额。 |

内置预设中，探索、审查、调研和只读协调建议“只读优先”，开发、修复、验证、文档和可写协调建议“正常执行”。已有星链需核对图和角色后才套用建议。手写只读角色可沿用原权限。若整条星链都要禁止修改文件、执行命令和调用 MCP，请把恒星和各行星都设为“严格只读”，选择能强制执行的模型。

**确认前先看谁获得什么权限。** Codex 和 Claude Code 运行需要写文件、Shell 和 MCP。在这两个后端，采用“只读优先”的探索节点获准后按执行模式运行，仍保留原有只读职责和规则。为让行星运行，恒星也可能需要增加权限，界面会单独列出。恒星必须已有分派权，行星不能再次分派。严格只读的恒星不能带可写行星，连接审批、工具规则、功能开关和工作区限制仍生效。

**恒星能直接改文件吗？** 新启动的星链中，Native 恒星不能直接写文件、执行 Shell 或调用 MCP。它可以在已批准的权限内分派工作，写入由获准的行星执行。Codex 和 Claude Code 仍可担任恒星，现有后端无法强制阻止它们直接写入。需要宿主保证恒星不能直接写入时，请选择 Native。无论使用哪种恒星，Core 都只允许沿星链中已有的合法路线返工。

终端每次启动都要核对本次方案。桌面端已有授权覆盖时可在提示后启动。需要新增权限时，核对节点、模型和新增项，点“允许新增权限并启动”或取消。勾选“记住此项目中这条星链的权限”后，相同方案可免重复确认，仍显示风险提示。点“取消记住本星链的权限”可撤销记忆。临时模式只在本窗口记住。项目、星链或角色版本、模型连接、实际权限或共享方案变化时须重新核对。**记住启动权限不会代替工具审批或人工验收。** [预检与启动核验](architecture.md#模板接口与预检)

### 浏览与预检工作流

日常运行可直接在群星左栏[单击已启用工作流](installation.md#启动工作流)。**保存范围**决定哪些项目能使用模板。**工作目录**决定这次任务在哪里执行。全局模板既可以在选定的项目中使用，也可以在独立的全局工作目录中使用。浏览和预览都不会创建目录。首次使用全局工作目录时，请核对路径并点“创建并使用此目录”，再确认启动。

进入[群星](installation.md#管理工作流模板)，在左栏按名称或 ID 搜索。点“管理 → 浏览项目星链”切换要查看的项目。将“星链来源”设为“当前生效”时，按**项目 → 工作区 → 全局**取每个 ID 的首个活动版本。也可指定[物理层](#模板作用域与版本)查看被遮蔽的图。未打开项目仍可查看、编辑和恢复全局图。搜索框旁的归档按钮可查看已归档星链。单击可用星链打开准备页。要核对完整声明、来源、版本和预算，右键该行或点“⋯”，选“查看来源和版本”。

编辑已有图时自动预检已保存且生效的版本。可从画布“⋯ → 手动预检”查看完整结果，或在来源详情点“预检”。点结果定位节点、连线或字段。标识缺失或重复时请核对原声明。行星因恒星无法分派子任务而被拒绝时，先查恒星的“分派子任务”权限、全局任务开关、深度和节点上限，以及模型是否支持委派。模型、只读、审批或角色版本错误按对应节点处理。“有条件”可能需核验实际父调用、独立检出或人工审批，也可能表示行星获准运行但权限被恒星收窄。

**Native 只读分派**可用 `general` 恒星、`plan` 模式并只勾选“分派子任务”（`task`）。`explore` 始终只读。给只读恒星补上这项权限仍不能让行星使用 Shell。**测试需要 Shell** 时，验证行星须用 `agent` 并有 `shell`，恒星须用 `general`、`agent` 并至少有 `task` 和 `shell`。新星链中的 Native 恒星只能将命令交给获准的行星执行。Shell 命令可以改文件。

到“群星 → 管理 → 角色”核对权限。角色更新、归档或被遮蔽（`profile_conflict`）后，在报告指明的具体层编辑图，重选生效的角色版本，按需改选模型，保存后重新预检。[诊断原因](architecture.md#模板接口与预检)

“新会话预览”取自尚未加载的当前文件，“新会话已加载”对应当前已加载的保存版本。预检按实际端口核对模态，不固定快照，也不保证运行时准入。改稿、切换目标或重新连接后，请重新预检。

星链和预设在预检详情折叠时也会合并提示模型使用的回退限额。提示不会阻止启动或改变授权。展开详情可逐节点核对 Native 模型的预选预算，已有权限方案时按方案中的模型显示。未选出可用模型、官方后端和人工门不显示预算。自动选模或切换模型后，以实际调用为准。常规 Native 星链调用在 [`model.called`](../../internal/core/tree_model.go) 中随实际模型记录预算和来源。旧记录缺少预算时保留未知，压缩、路由和交接等专用请求沿用各自限额。

### 编辑工作流图

点群星左栏“星链”旁的 `＋`，选“空白星链”或带有恒星、行星、委派和任务摘要连线的“基础星链”。已有图右键或点“⋯”选“编辑”。新图可在标题栏改保存范围，已绑定的角色会重新核对。已有图按原物理层和所读版本保存，不迁移。**项目层可随 Git 分享，勿填凭据、宿主路径或本机配置。** 覆盖同 ID 活动宿主图时只能改显示名、布局或降低预算。

1. 点标题或按 `F2` 编辑显示名。点画布工具栏“⋯ → 星链设置”核对 ID 和次数上限。新图 ID 由名称预填，可修改，已有图的 ID 只读。节点、端口和连线也会预填可改的 ID。[多语标识](#名称与标识)在图和引用中均保留原文。新图的默认重试、单边返工上限、总尝试上限分别为 **2 / 4 / 128**。总尝试上限可在数字框输入 1–1024 的整数，也可选建议值。
2. 点“添加节点”选择恒星、行星或人工门。右侧属性面板默认收起，选中节点后可核对角色、提示词、模型和权限。未绑定时可新建角色。已绑定时，“编辑共享角色”会更新原角色，其他节点和工作流的旧版本引用需要重新绑定。“复制为新角色并绑定”会创建独立角色并改绑当前节点，保留原角色。候选只从图所在层及更低层取同 ID 的最高活动版本。图通过精确版本引用角色。缺少读取权限时仍可看原引用，不能选择新角色。

   在“节点模型”中为使用自动分配的角色指定模型，或点“自动分配”清除指定。同一角色可在不同节点使用不同模型。节点的 `model` 须为完整的 `实例 ID/模型键`。角色已固定时不能覆盖，人工门没有模型。恒星优先使用[本次主模型](installation.md#启动工作流)，其次用图中指定的模型。行星优先用图中指定的模型。其余按[自动分配](#自动分配模型)处理。

3. 选中最后一个阶段并点“设为终点”。可用[快捷连线](#快捷连线)，也可在节点属性中设置端口，再点“连线”。在“选择或新建类型”复用图内类型 ID 和对应模态，或点“自定义类型…”输入新值。用画布或下拉框选端点，指定关系、连线 ID 及适用的端口或返工次数。产物两端的类型 ID 和模态须匹配，一个输入只接一个生产者。新连线选定端点后点“添加连线”。从“⋯ → 完整连线列表”可定位各条连线。
4. 点节点、连线或“星链设置”按需展开右侧属性面板。窄窗中面板覆盖在画布上。点空白处、关闭按钮或按 `Esc` 收起。可缩放或点“适应画布”。拖动节点或聚焦后用方向键移动，按住 `Shift` 微调。自动排布只供查看，移动后的位置随图保存并参与版本计算。改节点或端口 ID 时，编辑器同步更新归属明确的引用。
5. 在草稿中删除单条连线、移除没有关联连线或终点的节点，或移除终点标记，都会立即更新草稿。下次改动草稿前可点“撤销”恢复刚移除的一项。移除端口或有关联的节点仍须核对影响并确认。
6. 新建或复制的图点“创建星链”后生效。已有图的节点、端口、角色、位置和连线一起校验，有效修改自动保存。若可能遮蔽下层同 ID 工作流，或无法核实下层，请核对工作区、物理层、ID、基准版本和整张图后再确认。

未完成的连线会随草稿保留。点“继续连线”补全或取消，收起面板不会取消连线。整图未通过校验时，原生效版本不变。恢复[编辑草稿](#自动保存与编辑草稿)不会自动提交。

### 快捷连线

在编辑画布上右键恒星或行星，也可聚焦源节点后按 `Shift+F10`。沿预览线点选高亮目标。有多种可用关系或端口时就地选择。按 `Esc` 取消。选定的连线随整张图校验和保存。“撤销连线”只撤回上次快捷操作新增的内容，保留后来修改或共用的部分。

从恒星连到行星会同时补齐 `delegate` 委派边和 `artifact` 产物边。恒星输出和行星输入都须精确为 `{"port_id":"task_summary","type_id":"task_summary","modality":"text"}`。完整组合在画布上显示为一条“委派 · 任务摘要”，点这条线可分别编辑或删除委派和任务摘要，也可同时删除两条连线。删除后可在下次改动前撤销。多个行星可共用恒星输出，重复连线不重复创建。如端口同名却类型不同、同向端口重名、输入已占用或超限，整次操作都不会更改草稿。请按提示修正后再连。

已有图不会自动改变。若恒星只向行星委派而没有传递摘要，窗口只作提示。可在画布点“补任务摘要”。其他文本端口仍按原用途传递。补线不会授予权限。[连线规则](../../desktop/ui/src/workflow-summary.ts) · [摘要如何送达](tools.md#工作流监督)

### 核实工作流写入结果

从工作流行的右键菜单或“⋯”选“移至已归档”，或聚焦后按 `Delete`。归档保留文件，不按时间清理。可在提示中点“撤销”，也可展开“已归档”，从原层的菜单点“恢复”。即使没有打开项目，也可恢复全局工作流。归档或删除可能让下层同 ID 的活动图重新生效。

活动和归档工作流都可从菜单选“永久删除…”。核对物理层、ID、版本和可能重新生效的下层版本，点“永久删除”后无法撤销。仍在核查运行记录，或已发现同一来源、同一 ID 的未结束实例时，删除入口禁用。可点“查看运行实例”处理未结束的任务。检查包括同一工作流的其他版本。已启动实例沿用[冻结副本](database.md#工作流实例与产物)。

- **保存成功**后，编辑器按回执更新当前版本，并对有效图预检。点“▶ 运行”进入[任务准备页](installation.md#启动工作流)。“▶ 运行生效版”使用已保存的版本。保存、预检和解决冲突都不会启动任务。
- **版本冲突**（`workflow_conflict`）时，回到原工作区，点“重读原目标”，对照原物理层、同一 ID 的文件和草稿。
- **结果未知**时，点“核实原回执”。仅查看当前文件无法确定上一次写入的结果。若原请求已完成、当前版本已变化，按版本冲突处理。
- **保留草稿**时，新图可选“保留草稿，另选 ID”。已有图仍在且启用状态未变时，可选“保留草稿，改用此版本编辑”。先手动合并差异，后续有效编辑会整份替换核对过的版本。

### 图结构与示例

[示例](../../configs/workflow.json.example)将起草、人工审阅和发布连成一张图。**保存前请用实际活动角色的完整 `profile_ref` 替换三处示例引用，示例版本均为占位值。** 示例节点未指定模型，按角色绑定或自动分配执行。要单独指定起草模型，可在使用自动分配角色的 `draft` 节点添加 `"model": "deepseek1/deepseek-chat"`，按实际配置替换实例和模型键。保存只认本层及更低层的有效角色，预检和启动按目标工作区全部三层核对。模板只定义图和上限，运行进度、用量和决策保存在实例中。[工作流 Schema](../../configs/workflow.schema.json) · [引用解析](../../internal/workflow/store.go)

通过本机 IPC 取有效版本 `workflow_ref={scope,workflow_id,revision}`，先用 `workflow_preflight` 检查，再用 `workflow_start` 启动。如果指定本次节点权限、允许简报共享或设置 `review_sharing=true`，启动时必须回传[预检方案摘要](architecture.md#模板接口与预检)。示例中 `draft` 交付 `article` 文本后，`gate` 才能审阅。放行后 `publish` 取得同一版稿件，退回后恒星可选 `revise` 让 `draft` 重写并重新过门。[工作流运行与控制](architecture.md#工作流运行与控制) · [产物格式](tools.md#工作流监督)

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
| `max_iterations` | `0` | 整数 0–256。省略或设为 0 时不限步数。正数仅限制 Native 本次提交共享的逻辑模型请求数。Codex、Claude Code、ACP 和 Antigravity CLI 忽略步数限制，仍受时间预算约束 |
| `max_duration` | `"60m"` | Go duration 字符串，范围 1 秒至 24 小时（含边界），如 `"1.5s"`、`"1m30s"`。人工交互期间仅暂停发起调用的有效耗时 |
| `repeat_limit` | `5` | 整数 2–8。相同工具批次连续达到此次数，或两个不同批次交替达到此对数，结束当前 Native 会话运行。成功的只读轮询不计入，失败读取仍计入 |
| `compaction.enabled` | `true` | 控制 Native 自动压缩、超限重试及[交接导入是否允许使用显式压缩模型](#交接时的压缩)。关闭后仍可在本机精简交接资料，基础上下文打包始终启用 |
| `skills.enabled` | `true` | 技能发现、有界提示词目录、工具、补全和技能 slash 展开。规则与 `chat.commands` 独立可用 |
| `task.enabled` | `true` | 子任务工具和委派提示 |
| `task.max_concurrency` | `4` | 整数 1–16。同一 Core 代次内所有工作区和任务树共用这些执行槽，由同一 FIFO 队列发放 |
| `task.max_depth` | `2` | 整数 0–8。根深度为 0，默认允许子任务再委派一级。设为 0 禁止分派子任务，设为 1 仅主任务可分派。子任务仍受父级权限限制 |
| `task.max_tree_nodes` | `128` | 整数 1–256。Core 按节点 ID 跨轮去重计数，包含根节点 |
| `web.enabled` | `true` | 内置网页工具、web 子任务入口及搜索后端初始化 |
| `commands.<name>.description` | 空 | 模板说明 |
| `commands.<name>.template` | 必填 | 非空，最多 8000 字符；见[模板规则](skills.md) |
| `web.search` | `ddg` | `ddg`、`searxng`、`tavily` |
| `web.searxng_url` | 空 | searxng 必填 HTTP(S) 基址，无 userinfo；末尾追加 `/search`，勿带尾斜杠或查询参数 |
| `web.tavily_key` | 空 | tavily 必填密钥 |

省略 `chat`、使用 `chat: null` 或省略单项时使用默认值。三个运行上限字段的显式 `null` 和错型值都会报错。Native 每次用户提交新建预算，父会话、子任务和自动压缩共享。TUI 的 `/compact` 仅提示使用自动压缩。Codex、Claude、ACP 和 Antigravity CLI 根轮受 `max_duration` 和已设置的 IPC 墙钟截止约束，子任务受祖先余量及更早的截止约束。[执行流程](architecture.md#执行流程) · [Core 任务树准入](architecture.md#core-任务树准入) · [本机 IPC 线协议](architecture.md#本机-ipc-线协议)

每次加载配置都会校验 `chat.task.max_concurrency`、`chat.task.max_depth` 和 `chat.task.max_tree_nodes`，包括 `chat.task.enabled` 为 `false` 时。显式 `null`、非整数或越界值会导致配置加载失败，Core 返回 `config_error`。深度和节点数上限在建树时冻结。所有工作区和版本共享本代 Core 首次成功加载时确定的执行槽数，调整槽数须重启 Core。[Core 任务树准入](architecture.md#core-任务树准入) · [执行槽调度](architecture.md#core-执行槽调度)

在获准[分派普通子任务](tools.md#普通任务分派)的新会话中，Codex、Claude Code 和通用 ACP 程序可用 `task_batch` 一次提交 2–8 项互不依赖的新任务。批量提交仍共用 `chat.task.max_concurrency` 个执行槽。设为 `1` 时，任务依次执行。续接原会话时沿用原有工具清单。Native 继续使用 `task` 合并独立任务。

启用技能后，提示词目录额度由本轮初始输入预算和工具定义大小计算。完整目录可通过技能工具及显式技能命令访问。见[技能目录额度](skills.md#文件技能)。

关闭可选能力会跳过对应装配与工具注册。已有会话与迁移历史继续保留。

## MCP

持久 TUI 用 [`/model manage` → 工具与 MCP](usage.md#程序与工具管理)，分别确认服务修改与手动探测。探测只检查已保存且启用的服务，可能启动本机程序或使用凭据联网。核对工作区和目标后再继续。

在桌面 **设置 → 工具与 MCP** 可启停全部服务，添加、编辑、停用或删除单个服务。可配置本机程序与参数、远程地址、环境变量或请求头的凭据引用。新建时点“确认创建服务”。已有服务的有效修改自动保存，更换目标或扩大工具范围等操作须核对后点“确认更改”。更换程序会清除原参数和环境变量，更换远程地址会清除原请求头，请重新指定。每个服务可设 `enabled`、`allow_tools` 和 `deny_tools`，按区分大小写的 glob 过滤工具。允许列表为空时允许全部，禁用规则优先。

选择项目，确认服务已保存并启用后，手动点“探测工具”。`mcp_probe` 按当前项目、保存版本和服务标识核对目标，可能启动本地进程或发起网络连接。只在信任该服务时探测。探测只握手、列举工具并展示过滤结果，不调用业务工具。配置已变更时请重新读取后再操作。

`mcp.enabled` 默认为 true。某个服务的环境变量或请求头凭据不可用时，在调用或探测该服务时报告，不影响其他服务和普通文字对话。设为 false 时不校验服务依赖、不解析其密钥、不注册工具或创建连接；JSON 字段和类型仍严格解码。

每个服务位于 `mcp.servers.<name>`，名称只含字母、数字、`_`、`-`。

| 字段 | 用途 |
| --- | --- |
| `type` | `stdio`、`http`、`sse`、`remote`；运行时另接受 local 作为 stdio 别名；省略时有 command 则 stdio，仅有 url 则 remote |
| `command`、`args`、`env` | stdio 的程序（必填）、参数数组、环境覆盖值 |
| `url`、`headers` | 远端必填的绝对 HTTP(S) URL、请求头 |
| `initialization_timeout_ms` | 启动与首次握手、手动探测的超时，默认 `30000` 毫秒，可按服务设置 1–600000 的整数，仍受更早的调用截止时间限制 |

`http` 使用 Streamable HTTP；`sse` 使用 HTTP+SSE；`remote` 先尝试前者，仅在确认不受支持时回退。首次调用时连接，按会话 / 服务复用，失败连接失效，Engine 退出时关闭。stdio 调用取消或超时时关闭管道、终止进程树并等待回收；下次调用重新连接。plan 禁止连接和调用，见[工具](tools.md)。

## 模型元数据

**直连模型在本地匹配。** 先用 `options.baseURL` 和完整的实际 API 模型 ID 核对服务目录。HTTPS 主机名忽略大小写，省略默认端口 443 和末尾斜杠，根路径和 `/v1` 等价。其他路径分别匹配。含账号、查询串或片段的 URL 不用于核对服务。自定义实例名、相似域名和本地模型别名都不能证明服务归属。

未命中服务时，依次查基础目录的完整 ID、去掉首段后的 ID、唯一末段，再看有明确规范目标的服务别名、日期版本、忽略分隔符的 ID 和唯一长子串。服务别名的规范目标或额度有分歧时停止自动匹配。短关键词只给建议。未能确定的项继续按手填值、限额别名或回退值计算。[匹配顺序](../../internal/modelcatalog/lookup.go) · [服务索引](../../internal/modelcatalog/services.go)

以内嵌目录中的 `deepseek-flash` 为例，`https://api.deepseek.com` 与 `https://api.deepseek.com/v1` 对应窗口 1,048,576，自动输出 393,216。未知代理即使取名 `deepseek` 也不能确定对应哪家同名服务。无法匹配且未手填时使用窗口 262,144、输出 65,536，可在模型详情核对候选。基础目录中的 `deepseek-v4-flash` 则是窗口 1,000,000、自动输出 384,000。

**参考价格只按服务端点和实际模型 ID 精确匹配。** 两者必须唯一指向一项报价。即使同名服务中只有一家给出价格，也不会据此选定服务。模型别名、相似名称和关键词不能用于计价。价格单位为美元 / 百万 Token，明确的零价与缺少费率分开处理。分档报价优先使用 `tiers` 中的实际上下文阈值，仅在没有实际分档时采用 `context_over_200k`。估算金额与服务商上报的金额在[用量与配额](installation.md#用量与配额)中分别显示。[报价匹配](../../internal/modelcatalog/price.go)

**何时联网。** 桌面端连接持久 Core 且具有 `inspection` 权限时，每次实际开始[检查桌面版本](installation.md#桌面应用内更新)都会同步目录，包括“立即检查”、首次自动检查和每小时自动检查。桌面更新改为“手动”可关闭这两项自动检查和同步。“模型与连接”里的定时刷新、刷新全部和官方 CLI 版本检查都不会触发公共目录同步。也可在“模型与连接 → 公共模型目录”单独刷新。两种入口共用一个刷新名额，忙时不排队，断线或取消后不自动重发。目录结果与桌面更新分别显示，目录下载失败不影响程序检查和下载。

| 刷新方式 | 匿名 GET 地址 | 内容与解压后上限 |
| --- | --- | --- |
| 桌面端的 `model_metadata_refresh` 带 `full_catalog: true`，或 [`starscode models refresh --full-catalog`](usage.md#模型列表与刷新) | `https://models.dev/catalog.json` | 一次下载基础模型和服务商目录，更新限额、服务索引和参考价格。32 MiB |
| `model_metadata_refresh` 省略 `full_catalog` 或设为 `false`，或 `starscode models refresh` | `https://models.dev/models.json` | 只更新基础限额，保留已有服务索引和报价。2 MiB |

两种请求均不发送凭据、本机模型清单或会话内容，不跟随重定向。只接受 HTTP 200 和 UTF-8 JSON。联合目录跳过没有限额的基础模型及不符合公开标识规则的条目。仅采用可核对的 ID、限额、端点与报价，不使用服务商提供的请求头、请求体或权限声明。上下文和输出上限须在非负 `int64` 范围内，只有正窗口能提供限额。`model_count` 按基础目录的规范化模型 ID 去重计算。同一 ID 的限额互相冲突时拒绝刷新。[目录校验](../../internal/modelcatalog/bundle.go)

通过校验且数量达标后，先写入同目录临时文件、同步并关闭，再原子替换缓存。成功时 IPC 返回 `cache=stored`、`effective_for=next_snapshot`。去重后少于内嵌条目数或写入失败时，返回 `cache=unchanged`、`effective_for=none`，原因分别为 `catalog_too_small` 和 `cache_write_failed`。无效响应、超限或发布前取消也保留旧缓存。

若异常退出后持续提示 `cache_write_failed`，检查缓存目录的写入权限和可用空间。确认没有 Core 或 CLI 正在刷新后，如果仍有遗留的 `<config>/cache/.models.dev.tmp`，可将该临时文件移出缓存目录再重试。保留正式缓存 `models.dev.json`。

**何时生效。** 新配置快照从自己的配置目录读取 `<config>/cache/models.dev.json`，读取时不联网。缓存缺失、无效、超限或条目不足时使用内嵌目录。内嵌基础目录有 734 项，含 16 项零窗口记录。仅有基础目录时使用内嵌服务索引，没有参考价格。

刷新保留[手填限额](#http-provider)、请求地址、模型能力和权限，不改配置版本。若只刷新了目录，可以重启 Core 采用新数据。沿用原快照的轮次仍按原价格和限额运行，包括首次解析的透传模型和 Anthropic 输出上限回退。新报价不改写历史费用。[快照构造](../../internal/providerconfig/snapshot.go) · [Anthropic 请求](../../internal/providers/anthropic/provider.go)

维护内嵌快照时，可用 `python scripts/refresh_modelcatalog.py models.json catalog.json` 从同批 [models.json](https://models.dev/models.json) 和 [catalog.json](https://models.dev/catalog.json) 离线重建。脚本校验两份基础目录一致、模型 ID 和非负 `int64` 限额后，按稳定顺序分别替换快照。基础表只保留 `id`、`limit.context` 和 `limit.output`。服务索引只保留可用的规范化端点、服务商 ID、实际模型 ID、已核对的规范 ID 和限额。缺少规范目标时只能按端点与完整 ID 使用该条目的限额。[生成脚本](../../scripts/refresh_modelcatalog.py) · [下载或离线重建](../../scripts/refresh-modelcatalog.sh) · [刷新运行时缓存](../../internal/modelcatalog/refresh.go)
