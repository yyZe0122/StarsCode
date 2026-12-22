# 规则、技能与模板

参阅[规则](../../internal/providerconfig/agents.go)、[技能发现](../../internal/skillcatalog/catalog.go)、[技能工具与目录额度](../../internal/agent/feature_skills.go)和[命令展开](../../internal/agent/commands.go)。

## 自带提示词的语言

桌面端在[打开窗口](installation.md#桌面语言与外观)时确定简体中文或英文。每轮以发起窗口为准。各级子任务、候选切换、压缩和重试、排队引导合并的续轮及群星自动续轮沿用原轮语言。重连、接管或审批不会改变在途调用。手动续聊、确认交接或作出会启动新轮的工作流决策时，使用发起新轮的窗口语言。CLI、TUI 和临时调用默认用英文。

StarsCode 据此生成 Native 身份与模式说明、技能目录和调用提示、宿主工具及参数说明、自动选模和群星指令。Codex 和 Claude Code 的当轮注入说明也随之切换。**Codex 已注册的动态工具保留首次注册时的语言**，切回原线程也不会因切换语言重新注册。Kimi Code、通用 ACP 和 Antigravity CLI 会随本轮输入接收合成的非空规则。

切换语言不会强制模型用该语言回复，也不会翻译用户内容、模型输出、第三方工具描述或实际结果。角色预设只在新建时预填。保存的角色提示词、模型规则、技能正文、命令模板和手改引文都保留原文，包括留空或与预设相同的内容。[交接与压缩](provider-protocols.md#交接与导入摘要) · [查回共享资料](tools.md#查回共享资料) · [本机请求](architecture.md#本机-ipc-线协议) · [规则与回执](database.md#轮次绑定与规则记录)

例如，你在中文窗口更正一条共享资料，在说明后附了一段代码块。从英文窗口交接这条资料时，接手方会看到中文说明和英文的代码省略提示。压缩导入和查回直属子任务结论时，StarsCode 同样按接收轮的语言生成省略和截断提示。

## 运行规则

主任务和子任务在每次模型尝试开始时合成规则包。[角色候选切换](configuration.md#新建与编辑角色)后可按新的尝试起始序号核对规则。全局 `<config>` 与项目 `<workspace>/.starscode` 各按默认规则文件（文件名 `AGENTS`，扩展名 `.md`）、Provider 实例、完整模型引用、任务角色的顺序读取。选择[角色模板](configuration.md#角色模板)时，在全局角色之后、项目默认之前插入唯一的 `profile` 来源，正文取冻结的 `initial_prompt`。普通对话传入 `system_prompt` 时，临时提示词记作 `turn` 来源，替代本轮初始提示词。原模板引用、全局和项目规则仍然保留。[规则合成](../../internal/providerconfig/agents.go)

[初始化配置](../../internal/providerconfig/ensure.go)时，只有 `<config>` 下的默认规则文件缺失才会新建文件并在首行写入 `<!-- starscode:defaults -->`。读取时，只有全局默认文件首行的这一标记会按本轮语言展开为五条初始规则，随后照常处理你的原文。删除标记即可停用。已有文件不会被迁移或按内容猜测来源，空文件保持为空。切换语言不改写文件。

[默认指令](../../internal/providerconfig/agents.go)要求模型先确认任务范围和已有改动，按实际工具与审批执行，区分原始要求和设计选择，按授权验证，并在交付时列出证据、失败和未验证项。没有新证据或可行调整时应停止重试。角色提示词进一步说明各自的职责，星链运行时另提供当前端口、可用动作和交付格式。可在[预设更新](configuration.md#更新预设提示词)中比较旧角色与新版提示词。

新节点按任务树发起工作区选择模板，项目规则则取自节点实际执行的目录。隔离子节点和共享其目录的后代都读检出内的 `.starscode`。StarsCode 不把工作区根或父目录的默认规则文件纳入此合成过程。官方程序启动时发现项目规则文件或 `.env` 会告警，文件存在本身不阻断启动。程序仍可能读取这些配置，请先确认项目可信。重试、日常压缩后重建主请求和纠偏复用本次规则包，下次调用重新读取规则文件。[压缩导入](configuration.md#交接时的压缩)的摘要模型只接收按本轮语言生成的摘要指令与获准片段。交接引文和[查回资料](tools.md#查回共享资料)不参与规则合成，也不授予工具权限。[子节点选择](../../internal/core/profile_child.go) · [启动时合成](../../internal/core/scheduler_turn.go)

同一作用域的 `agents/index.json` 用 `provider`、`model`、`role` 三个可选对象映射选择值，按键精确匹配并区分大小写。映射值是符合 `^rule-[a-z0-9][a-z0-9_-]{0,47}$` 的目录别名。例如在 `model` 下配置 `"router/vendor/chat": "rule-vendor-chat"`，匹配完整模型引用后读取同一作用域的 `agents/rule-vendor-chat/` 中的同名规则文件。缺少默认文件、索引或匹配项时跳过对应层级。初始化配置时会补齐缺失的全局默认规则文件。[索引 Schema](../../configs/agents-index.schema.json) · [索引示例](../../configs/agents-index.json.example)

例如在 `agents/index.json` 写入 `{"role":{"設計 / 🪐":"rule-design"}}`，用[已登记的同名职责](configuration.md#任务角色)开始对话时会查找 `agents/rule-design/` 下的同名规则文件。职责键保留原文，斜线属于名称。模板提示词按[实际映射文件名和原始引用](database.md#轮次绑定与规则记录)记录来源。

用独立行 `<!-- starscode:block <name> -->` 和 `<!-- starscode:end -->` 定义具名块。名称匹配 `^[a-z][a-z0-9_-]{0,63}$`。高优先级的同名块会覆盖低级定义，空白块会清除先前定义。普通行和胜出块的正文保留原顺序和位置。

覆盖后正文合计最多保留 32,000 个 Unicode 码点。先从高到低为各来源保留前缀，再从低到高输出。前言按本轮语言生成，只有 `profile` 或 `turn` 正文仍有保留时才追加“指令冲突时，以靠后的章节为准”的说明。SHA-256 覆盖含前言与层级标题的最终 UTF-8 字节，空包取空串哈希。规则不会扩大工具权限。[轮次准入](architecture.md#driver-生命周期与轮次准入)

索引和单份 Markdown 各限 128 KiB，须为有效 UTF-8。索引格式错误、命中目标缺失或不可读、规则路径含符号链接或重定向、块标记无效或指令扫描拒收时，以 `rules_error` 阻断调用。保存或读取角色模板时先扫描完整提示词并解析块，截断部分也会检查。仅告警的内容仍可使用。模板相关错误不回显提示词。[模板检查](../../internal/agentprofile/store.go)

Native 的第一条 system 消息将非空规则放在技能目录之前。Codex 禁用仓库规则自动发现，通过 `thread/inject_items` 投递当轮规则或清空声明。Claude 禁用外部设置来源自动发现，通过 `initialize.appendSystemPrompt` 投递当轮内容。Kimi Code 2.9.1、[通用 ACP](configuration.md#通用-acp-程序) 和 Antigravity CLI 将非空规则与当轮输入一起传递。非空包通过 `rules.applied` 回执确认。通用 ACP 程序仍可自行读取项目配置。[Native 提示词](../../internal/agent/prompt.go) · [Codex app-server 驱动](architecture.md#codex-app-server-驱动) · [Claude Code 官方 CLI 驱动](architecture.md#claude-code-官方-cli-驱动) · [规则回执](database.md#轮次绑定与规则记录)

普通 Native、Codex 与 Claude Code 每次调用都按实际选择和可用工具刷新[身份与工具说明](tools.md#普通任务分派)，有分派权限时附角色目录。Native 把它放在第二条动态 system 消息中，Codex 放在当轮 developer 消息的首个 `input_text` 中，非空规则正文单独占一项。Claude 初始化时把目录段放在规则正文之前，规则为空时可只发送目录段。目录与用户输入分开，不计入规则哈希，空规则仍不签发回执。续轮沿用已确认的官方工具注册状态。

## 模型提示词

在桌面端打开 **设置 → 模型提示词**。有写入权限时，也可在[模型选择器](installation.md#查找模型)中，在可选的已配置模型旁点“编辑提示词”。收藏和最近选用中的已配置行也可右键或按 `Shift+F10` 打开菜单。窗口按保存版本和完整模型引用核对目标，打开和返回不改变已选模型、强度、对话、正文或附件。

为每个模型分别设置全局和当前项目的指令。比如同一个审查模型在所有项目中都要求列出文件位置，在某个项目中还可要求按该项目的模块分组。

1. 在“作用范围”选“全局”或“当前项目”，点“选择已配置模型”搜索模型，选中已保存的条目后自动读取正文。也可展开“手填完整引用”输入后按 Enter 或点“读取”。离线建议须先[保存为目录项](configuration.md#桌面设置)才能从列表选用。`router/vendor/chat` 是一个区分大小写的键，只有第一个 `/` 分隔实例和模型。项目层须先打开项目。编辑全局时也可打开“预览时包含当前项目”。
2. 编辑正文。已打开项目且有模板读取和使用权限时，可在“搭配恒星或行星预览”选择生效版本。指定模型的模板须包含目标后端与模型。点“预览”。预览按[实际合成顺序](#运行规则)列出来源、保留与合并字符数、命名块覆盖或清空、截断、扫描提示、字节数和 SHA-256。项目指令排在模板之后。Kimi Code、通用 ACP 和 Antigravity CLI 也可设置非空指令。
3. 非空修改会在输入停顿或失焦时自动核对预览并串行保存。清空当前层的正文需点“确认清空正文”。改稿、切换模板或更改项目预览范围后，请重新核对来源。若配置、索引、正文、模板或其他合成来源发生冲突，请重新读取，对照已保存内容，决定保留还是放弃草稿。结果未知时先[核实原回执](configuration.md#自动保存与编辑草稿)，切勿直接重发。
4. 预览与保存复核采用同一窗口语言，不调用模型，不改变权限。换语言后请重新预览。源文件版本与语言无关，实际合成的字节数和 SHA-256 可能不同。下次调用按当轮语言、实际目录、职责、模型和冻结模板重新读取。规则会随模型调用投递，项目内文件可能被共享，请勿填写凭据。

要核对过去一轮，打开[轮次详情 → 查看规则来源](installation.md#核对本轮模型与规则)。这里读取当时的来源摘要和应用记录，不展示正文。当前预览无法还原过去的输入。

Core 只处理指定层 `agents/index.json` 的 `model` 映射和受控别名目录下的规则文件。模型键不用作路径。没有映射或多个目标共用别名时，为本模型创建独立正文，确认正文可用后才发布新映射。其他目标的映射和正文保留。拒绝目录穿越、链接和配置根与项目规则根重叠。预览只返回合成摘要，读取仅返回目标层正文，正文不进诊断日志或外观偏好。

[编辑器](../../desktop/ui/src/model-prompts.ts) · [本机接口](architecture.md#模型提示词接口) · [目标与模板校验](../../internal/core/model_rules.go) · [分离与保存](../../internal/providerconfig/agents_model.go)

## 文件技能

用户技能在 `<config>/skills/<id>/SKILL.md`，项目技能在 `<workspace>/.starscode/skills/<id>/SKILL.md`；项目同 ID 优先。只发现一层目录，目录名就是调用 ID。最小示例：

```markdown
---
name: Review
description: Review the current change for correctness
---
Read the changed files and report concrete defects.
```

`name`、`description` 必填，元数据采用单行 `key: value`。发现阶段只读元数据。无效技能被跳过，运行 info 事件和 Native TUI 的 `/skills` 面板分别显示发现诊断。一次运行的工具、提示词目录及 slash 展开共用同一份发现结果。

系统前缀按 ID 升序列出能放下的完整 ID 和描述。已知窗口时，用扣除输出、留白和工具定义后的初始输入预算，取八分之一，向下取整并限制在 0 至 1024 tokens。未知窗口时使用 1024 tokens。额度包含标题、分隔符和省略提示，在本轮固定。装不下全部技能时，保留能与省略提示一起放下的最长连续前缀。额度很小时可能只显示省略提示，或省去整个目录。额度仅作用于系统前缀。下列入口均基于完整已发现目录，其中工具返回另受工具输出上限约束。

发现阶段限制 frontmatter 总读取量为 1 MiB，技能 ID、名称和描述经过现有文本扫描。[文本扫描](../../internal/injectscan/scan.go)保留多语言连接符、表情组合和变体选择符。无效 UTF-8、禁止的控制字符（含 U+202A–U+202E、U+2066–U+2069）或超出扫描预算的文本会被拒绝，可疑指令词只产生诊断。正文仍在明确加载时读取。

| 入口 | 用法 |
| --- | --- |
| `/skills` / `skills_list` | 分别在 Native TUI 和 Native 工具中查看技能目录 |
| `/<id> [参数]` | 把技能正文与参数展开为用户消息；CLI 可用 `starscode run "/review 当前修改"` |
| `skill_view` | `{"id":"review"}` 读取去掉 frontmatter 的正文；加 `"file_path":"references/checklist.md"` 读取目录内文件 |

关联文件必须是技能目录内的相对普通文件，不要求预先登记。拒绝越界、目标符号链接及 `SKILL.md`、`SKILL.md.draft`、`SKILL.md.bak.*`；技能目录和 SKILL.md 的直接符号链接也被跳过。正文与关联文件经过文本校验；可疑指令词只产生诊断，不因普通文本中出现 system 等词自动拒绝。模式限制和路径包含检查由代码独立执行。

技能编辑后，下次发现或读取即使用新内容。TUI 按当前视图及下一轮后端读取候选，重新打开 `/skills` 可刷新技能目录。正文读取检查整个 SKILL.md 最多 1 MiB，关联文件也最多 1 MiB；传入文本扫描的正文或关联内容另受 200000 字符限制。`skill_view` 受工具输出上限限制，slash 展开不受该上限限制。

`chat.skills.enabled=false` 会跳过技能目录扫描、提示词目录、技能工具、技能补全和技能展开。Native 的 `/skills` 面板会提示禁用。运行规则和 Native 的 `chat.commands` 模板仍可用。

## Slash 模板

Core TUI 的 `/skills` 面板和 `chat.commands` 模板补全面向 Native，按暂存的下一轮后端或当前绑定判断。各后端均可补全内置命令。[TUI 快捷键与命令](usage.md#快捷键与命令) · [本地候选](../../internal/tui/core_skills.go)

在 `chat.commands` 中添加模板项，设置可选 `description` 和必填 `template`，例如：

```json
{"explain": {"description":"解释代码", "template":"解释以下代码：$ARGUMENTS"}}
```

名称只含字母、数字、`_`、`-`，不能与内置命令重名；模板非空且最多 8000 字符。描述和模板经过指令扫描。输入 `/explain internal/agent` 即生成消息，不执行脚本。

模板优先替换 `$ARGUMENTS`，其次替换 `$0`。没有占位符时，参数在一个空行后追加。TUI 先处理内置命令。Native 用首词查找配置模板，先精确匹配，再尝试忽略大小写。命中模板后始终使用其展开结果。模板未命中时，优先按首词查找技能。首词未命中技能时，匹配命令开头最长的技能 ID。技能 ID 可以含空格，ID 和参数之间用空格分隔。输入展开后为空白且没有附件时提示 `message is required`。通过[本机 IPC](architecture.md#会话媒体)提交的附件独立于文字展开。非空展开保留原字节。忙时输入保留为下一轮草稿，提交后才执行展开。
