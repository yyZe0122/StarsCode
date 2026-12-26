# Provider 协议

源码：[工厂](../../internal/providers/factory.go)、[统一接口](../../pkg/providerapi/provider.go)、[HTTP 路径与请求头](../../internal/providers/internal/providerhttp/http.go)。配置字段见[配置与模型](configuration.md)。

## 支持范围

| protocol / 实现 | 默认路径 | apiKey 认证 | 实际流式输出 |
| --- | --- | --- | --- |
| [openai-chat](../../internal/providers/openai/provider.go) | `/v1/chat/completions` | Bearer | SSE 正文和思考增量，工具调用收齐后交付 |
| [openai-responses](../../internal/providers/openairesponses/provider.go) | `/v1/responses` | Bearer | SSE 正文和推理摘要增量，终态确认工具调用 |
| [anthropic-messages](../../internal/providers/anthropic/provider.go) | `/v1/messages` | x-api-key | SSE 内容块和思考增量，终态确认工具调用 |
| [gemini-generate-content](../../internal/providers/gemini/provider.go) | `/v1beta/models/{model}:generateContent` | x-goog-api-key | streamGenerateContent SSE 文本和思考增量 |

四者均支持文本消息和工具调用转换。默认响应头等待上限 180 秒、请求总时限 20 分钟，调用方可设更短期限。非流式响应上限 4 MiB，流式响应统一采用 16 MiB SSE 上限。统一事件为 delta、thinking_delta、tool_call、complete，由 Engine 转成前端事件。用量包含输入、输出、总 token 及服务返回的缓存读写量。见[前端事件](usage.md)。

protocol 推荐使用上表规范名，与 JSON Schema 一致。运行时 protocol / type 也接受以下别名，不区分大小写；都省略时默认 Chat，同时填写必须等价：

| 协议 | 别名 |
| --- | --- |
| Chat | `openai-chat-completions`、`chat-completions`、`openai-compatible`、`openai-compat`、`ollama`、`lmstudio`、`llamacpp`、`vllm`、`litellm` |
| Responses | `openai`、`responses` |
| Anthropic | `anthropic`、`anthropic-compatible`、`claude` |
| Gemini | `gemini`、`google`、`google-generative-ai` |

这里的 Gemini 是 Native 通过 HTTP 调用的 Gemini API。[Gemini CLI 的 ACP 预设](configuration.md#通用-acp-程序)使用自行安装的程序和该程序的登录。也可以单独配置 [Antigravity CLI](configuration.md#antigravity-cli-实例)（`driver: "antigravity"`）。它通过本机官方程序处理普通文本对话，选模时可通过 `agy` [获取模型与强度](configuration.md#官方-cli-版本检查)，也可使用已保存的引用、离线建议或手填名称。桌面“其他 ACP”中的 Gemini CLI (ACP) 只提供 `--acp` 参数预设，按 `local-command` 核对程序与参数。它不获得内置程序的版本验证、账户查询或安装更新权限。

## 图片与短视频

普通轮次可按顺序发送一组非空的 PNG、JPEG 或 WebP，或一段短视频。上传只在 Core 暂存。后端按本次授权取回并校验原件。Native 使用[所选模型的开关](configuration.md#http-provider)，流式和非流式使用相同的输入映射。表中的请求限额按实际编码后的整条消息或请求计算，包括文字、Base64 和随请求回放的历史。各项上限不能直接相乘。

| 后端 | 每轮图片数 × 单张上限 | 含图请求上限 | 图片编码 |
| --- | --- | --- | --- |
| `openai-chat` | 64 × 10 MiB | 50 MiB | 可选 `text` 后接 `image_url.url` 数据 URL |
| `openai-responses` | 64 × 10 MiB | 50 MiB | 可选 `input_text` 后接 `input_image.image_url` 数据 URL |
| `anthropic-messages` | 64 × 5 MiB | 32 MiB | `image.source`，含 `type=base64`、`media_type` 和 `data` |
| `gemini-generate-content` | 64 × 10 MiB | 20 MiB | `inlineData`，含 `mimeType` 和 Base64 `data` |
| Codex | 16 × 10 MiB | 本地文件引用 | `localImage` 使用本轮私有临时副本，结束时清理 |
| Claude Code | 16 × 5 MiB | 20 MiB | `stream-json` 用户消息中的 Base64 图片块，计入行尾 |
| ACP | 64 × 10 MiB | 32 MiB | `session/prompt` 图片块，须在握手中声明 `promptCapabilities.image` |

**识图**。四种 Native 协议均须显式启用 `imageInput`。Core 核对 MIME 和文件头魔数，不解码像素。程序后端只获得本轮授权的图片，ACP 的[桌面选图上限](installation.md#发送图片)还取决于检查结果。Antigravity Headless 只收文字。Native 续轮可用 `skip_history_media=true` 跳过历史媒体。本轮无新附件且旧媒体未通过能力或容量预检时，Core 可在发请求前仅用文字重新预检。不会丢弃本轮新附件，也不会在服务拒图后去图重试。[续轮预检](../../internal/core/media_turn.go) · [图片校验](../../pkg/providerapi/media.go) · [协议上限](../../internal/providerconfig/media.go) · [图片编码](../../internal/providers/internal/providerhttp/image.go)

**绘图请求**。普通对话保留聊天协议和工具循环。主模型可按需调用 [`generate_image`](tools.md#按需绘图)。Core 最多发起一次独立绘图请求，只发送绘图指令以及通过 `use_attachment=true` 明确选用的本轮用户图（本轮须恰有一张），不自动携带整段历史、规则包或工具记录。绘图服务可能另行计费。专用 `models.image` 优先，只有未设置时才允许符合相同条件的会话模型自绘。调用前才校验专用目标，缺少该目标的密钥不阻止普通文字续聊。专用目标不可用或请求失败均不会换模型。工作流单独由行星的图片输出端口触发。

绘图目标必须是启用 `imageOutput` 的 Native `openai-responses` 模型。独立绘图请求使用 `store=false`，只提供 `image_generation` 工具并强制选用它，指定 `action=generate` 和 `output_format=webp`。`Stream` 和 `Complete` 均只发一次非流式请求。顶层状态须为 `completed`，且恰有一个 `completed` 的 `image_generation_call`。严格解码 `result` 并核对格式及 WebP 魔数，成图仍限 512 KiB。拒绝、截断、部分图或多图均不发布。适配器返回随附文字和用量，普通绘图工具只反馈状态，图片单独交给 Core，绘图响应不写入 `Replay`。普通 Responses 调用和原生压缩会拒绝意外的图像块。[绘图响应](../../internal/providers/openairesponses/generation.go) · [输出校验](../../internal/providers/openairesponses/image.go)

**视频理解。** 桌面端可[上传视频并追问](installation.md#发送短视频与追问)。单个 MP4 或 WebM 最多 8 MiB、60 秒，须通过[容器检查](database.md#媒体副本)。不转码、不本地抽帧、不调用 Files API，也不生成视频。续轮默认回放当前绑定下的用户视频。若请求跳过历史媒体，或纯文字追问的客户端未协商视频能力，则省略历史媒体。Gemini 含视频请求的**完整 UTF-8 JSON 最多 12 MiB**，包括全部历史视频的 Base64、转义文本、系统提示、工具和 Schema。编码前按空数据请求体加各视频 `4 × ceil(bytes / 3)` 预估，发送前复核实际长度，超限不发请求。收到媒体块或视频载荷回显时，在发出该帧增量或保存回放前拒绝。[视频编码与校验](../../internal/providers/gemini/video.go)

## 认证与装配

构建[配置快照](../../internal/providerconfig/snapshot.go)时一次解析 provider 的密钥和请求头，并记录解析错误。[工厂](../../internal/providers/factory.go)把已解析的 `APIKey` 和 headers 直接交给适配器。同一轮内不再读取 env 或密钥文件，首次使用其他模型也沿用该轮快照。后续轮次重新核对配置和凭据引用，仅轮换密钥时使用新值，进程环境变量优先。Core 在向后端发送历史前核验[连接身份](database.md#轮次绑定与规则记录)。缺少未使用的默认 HTTP 模型凭据时，可明确选择其他可用模型。所选模型仍须通过本地配置解析。摘要和绘图等辅助目标在使用相应功能时核验。

Engine 启动时创建主模型适配器，其余按需创建并复用。`starscode config validate` 不创建适配器、不请求服务，因此不能确认远端认证、模型能力或服务兼容性。

工厂依赖 providerconfig 的已解析配置，各适配器使用 providerapi 消息与协议类型，不依赖 tools。四种协议共用 providerhttp 的路径、请求头、有界读取、SSE 帧读取、网络错误分类和 Retry-After 解析。Chat 在本地根据服务错误中的消息、错误码和 `param` 等信息判断是否回退响应格式。Anthropic 从运行快照绑定的[模型元数据](configuration.md#模型元数据)中获取备用输出上限。

配置了 API 密钥、自定义请求头或带查询参数的请求路径时，适配器用本地诊断替换 HTTP 和流式错误中的服务端原文，未识别的结束原因显示为 `unknown`。错误仍保留可用的 HTTP 状态码、错误分类、重试信息和上下文超限标记。此处理只针对诊断信息，模型正常输出的正文保持原样。[错误处理](../../internal/providers/internal/providerhttp/http.go) · [流式错误与结束原因](../../internal/providers/internal/providerhttp/stream.go)

## 实例探测与模型发现

在 Windows 桌面端点“设置 → 模型与连接”，[打开已保存的实例](configuration.md#检查实例与发现模型)。“本机检查”和“联网检查（列表首页）”分别对应本地和远端探测。预置服务可按权限自动查询模型。自定义 API 需能识别完整地址和凭据引用，并为每个连接[单独开启自动获取](configuration.md#检查实例与发现模型)。已有模型表的 HTTP 实例须先创建新键才能选用。[持久 TUI](usage.md#在终端添加和管理连接)仅按用户操作查询模型，轮次 CLI 和临时 TUI 不请求这些检查。[`starscode models refresh`](usage.md#模型列表与刷新) 刷新公共基础限额，加 `--full-catalog` 还会同步服务索引和参考价格，两种方式都不查询账号模型。

### 保存前查询预置模型

首次设置或新建实例时，选定下表中的预置并提供密钥后，点“获取账号模型”，桌面端才通过持久 Core 的 IPC 2.0 `inspection` 组调用 `preset_models_discover`，查询一次账号模型列表。查询无需已有配置或主模型。自定义地址不走这条命令。已保存的实例仍用 `provider_models_discover`，协商 `profiles` 组时须带上保存版本。

| `preset_id` | 保存时的 `protocol` | 固定的 `options.baseURL` |
| --- | --- | --- |
| `openai-chat` | `openai-chat` | `https://api.openai.com` |
| `openai-responses` | `openai-responses` | `https://api.openai.com` |
| `anthropic` | `anthropic-messages` | `https://api.anthropic.com` |
| `gemini` | `gemini-generate-content` | `https://generativelanguage.googleapis.com` |
| `deepseek` | `openai-chat` | `https://api.deepseek.com/v1` |

命令只接受 `preset_id`、本次输入的非空单行 `api_key`，以及可选整数 `timeout_ms`（1–30000，默认 10000）。密钥不得含首尾空白或控制字符。Core 按[固定预置](../../internal/providerconfig/inspection.go)构造 GET，不接受地址、请求头、变量名或文件引用。所有分页共用截止时间，可单独取消。密钥只用于本次查询，诊断只记录结果码和可用的候选数量。发现不发起推理、不保存密钥或列表，也不改配置。明确保存时另行绑定[本地凭据](configuration.md#桌面凭据)。

成功回执的 `preset_models_discover` 对象含 `preset_id`、UTC 时间 `checked_at`、`state`、`ids` 和可选的固定原因码 `reason`。两种发现命令共用下述列表路径、分页限制和结果状态。

### 已保存实例的探测与发现

`provider_probe` 默认 `scope=local`，分别报告 `config`、`executable`、`network` 和 `auth`。每项都含 `state`（`ok`、`failed`、`unknown` 或 `unsupported`）和 `checked_at`，可另带原因码 `reason`。未执行的检查时间为 `null`。

- HTTP 实例在本地校验已保存的地址、请求头及凭据引用。`executable` 为 `unsupported`，未联网时 `network` 和 `auth` 为 `unknown`。凭据引用无法解析时，`config` 为 `failed`，原因是 `credential_unavailable`，不发送请求。
- `provider_probe` 对本机程序只检查声明和程序位置。即使指定 `scope=remote`，网络和认证仍为 `unsupported`，不启动程序或验证登录。程序位置检查不判断[官方 CLI 版本](configuration.md#官方-cli-版本检查)。另行点[“检查程序”](configuration.md#通用-acp-程序)会启动通用 ACP 实例。 `acp_inspect` 以协议版本 1 握手，优先使用已声明的 `session/options`，否则创建空会话，并在支持时调用 `session/close`。检查不发提示词、不注册宿主任务，也不会代为登录。[检查报告](architecture.md#实例检查与元数据刷新)
- `official_models_discover` 只向已通过[来源和版本检查](configuration.md#官方-cli-版本检查)的选中程序查询模型。Windows 支持已知 SHA-256，Codex、Claude Code 和 Antigravity CLI 还可核对发布者签名、CLI 身份及最低版本。程序校验失败时，`failure.source` 为 `agentenv`，不会发出模型请求。登录、权限、进程退出和协议错误保留驱动返回的分类，配额查询也保留这些信息。仅本机 Codex 查询模型出现 `protocol_invalid` 时，可另带一个[检查项](configuration.md#codex-模型查询失败)，指出实际未通过的步骤。
- 版本对照、[只读账户和安装更新](configuration.md#官方-cli-版本检查)各走独立命令。账户查询按实例与修订读取 Codex 或 Claude Code 的脱敏摘要。更新按共享安装聚合，确认仅引用预览计划。以上操作都不接受任意 HTTP 地址或临时程序参数。`usage_access` 本身不会访问服务。

对 HTTP 实例，`scope=remote` 只读取模型列表首页，`provider_models_discover` 则按协议读取候选。两者都只用 GET 查询列表，不调用推理接口。请求沿用该实例的 `baseURL`、认证和合法覆盖头，保留基路径，末段已有对应的 `v1` 或 `v1beta` 时只拼一次。基址不得含用户信息、查询串或片段。禁止覆盖请求目标或方法，也禁止代理认证头。忽略 `completionPath`，不跟随重定向、`Link` 或响应中的下一页 URL。

| HTTP 协议 | 列表路径与默认认证 | 提取与分页 |
| --- | --- | --- |
| OpenAI Chat 和 Responses | `/v1/models`，`Authorization: Bearer …` | 取 `data[].id`，只读一页。兼容服务提示还有下一页时标 `truncated` |
| Anthropic Messages | `/v1/models?limit=100`，`x-api-key` 和 `anthropic-version` | 取 `data[].id`。仅在 `has_more=true` 时将 `last_id` 编码为同路径的 `after_id` |
| Gemini Generate Content | `/v1beta/models?pageSize=100`，`x-goog-api-key` | 仅取 `supportedGenerationMethods` 含 `generateContent` 的 `models[].name`，去掉一个 `models/` 前缀。将 `nextPageToken` 编码为同路径的 `pageToken` |

收到目标 HTTP 响应即可记为 `network.state=ok`，TLS 连接失败或代理返回 407 时为 `failed`。只有请求发往对应的官方 HTTPS 列表端点（`api.openai.com`、`api.anthropic.com`、`generativelanguage.googleapis.com` 的标准端口和路径），覆盖后的认证头符合协议且成功响应包含合法列表，才记 `auth.state=ok`。[请求与认证判定](../../internal/providers/model_list.go)

401 表示认证失败（`failed`，`auth_required`）。匿名或兼容网关查询成功，或收到 403、429、5xx 时，认证仍为 `unknown`。404、405、501 的 `auth.reason` 为 `unsupported`。发现命令也用固定码报告错误，如 `forbidden`、`rate_limited`、`remote_unavailable` 和 `redirect_blocked`。

每页解压后最多 1 MiB，一次发现最多读取 16 页，返回最多 1024 个唯一 ID。过滤空值、含空白或控制字符的 ID、URL、超过 256 字节的 ID 和凭据回显。保留大小写和 `vendor/model` 等层级，按原值去重排序。缺少必需游标、游标循环或待发送的游标含凭据时返回 `response_invalid`，单页超限返回 `response_too_large`，失败不返回部分列表。

完整结果为 `complete`，合法空表返回 `ids=[]`。受页数或数量限制未取完时为 `truncated`。若选择官方 Agent 实例，或列表接口返回 404、405、501，结果为 `unsupported`。发现结果仅供选择，列出某个 ID 无法证明模型可用或支持特定推理能力。[候选过滤与分页](../../internal/providers/discovery.go) · [桌面选择与保存](configuration.md#检查实例与发现模型) · [通过 IPC 保存模型](configuration.md#http-provider)

## 路径与请求参数

baseURL 必须为绝对 HTTP(S)，不得带 userinfo、查询参数或 fragment。completionPath 是以 `/` 开头的路径，可带查询参数。与基址路径拼接时只消除重复的 `/v1`。Gemini 基址通常只写服务根，自定义路径必须含 `{model}` 和 `:generateContent`。流式调用替换为 `:streamGenerateContent?alt=sse`。

建议通过 `apiKey` 或认证请求头配置凭据。手写查询串时，常见认证参数（如 `api_key`、`api_token`、`auth_token`、`access_token`）的原值和 URL 解码值用于敏感内容检查。连接摘要只记录这类参数的名称及是否有值，单独轮换密钥后可继续使用原会话。`api-version` 等路由参数仍参与地址核验。自定义参数名请先核对[识别范围](../../internal/providerconfig/credential_match.go)。

headers 覆盖同名默认头。Anthropic 默认版本头为 `2023-06-01`，可用 anthropicVersion 覆盖。

| 模型设置 | Chat | Responses | Anthropic | Gemini |
| --- | --- | --- | --- | --- |
| temperature | temperature | temperature | temperature | generationConfig.temperature |
| maxTokens | max_tokens | max_output_tokens | max_tokens | generationConfig.maxOutputTokens |
| reasoningEffort | reasoning_effort | reasoning.effort | 不支持 | 不支持 |

`maxTokens` 限定单次请求的输出，调用方另设更低上限时取较小值。直连模型未显式设置时，Engine 按[模型配置](configuration.md#http-provider)读取模型目录。缺少窗口或输出限额时，分别回退到 262,144 和 65,536。自动输出最多占窗口的一半（最少 1）。手填的正上限优先，仍须小于窗口。压缩等辅助请求另按各自的预算执行。

Chat 的 responseFormat 在内部请求带 ResponseSchema 时生效。auto 先用 json_schema，遇到对应不支持错误再回退 json_object。当前主循环和压缩使用普通回复，CLI `--json` 只控制事件封装。

## 完成终态与工具派发

流式与非流式适配器提供统一终态和协议结束原因。主循环只派发终态完整且调用 ID 唯一的批次。

| 协议 | 完整 | 截断 |
| --- | --- | --- |
| Chat | `stop`、`tool_calls`、`function_call` | `length` |
| Responses | `completed` | `incomplete` 且原因为 `max_output_tokens` |
| Anthropic | `end_turn`、`tool_use`、`stop_sequence` | `max_tokens`、`model_context_window_exceeded` |
| Gemini | `STOP` | `MAX_TOKENS` |

Chat 用 `choice.index=0` 定位正文、思考和工具调用。单候选可以省略索引。同一条流中出现非零索引或多候选帧时，整条流的候选都须给出索引，混用会返回协议错误。空 `choices` 帧不参与判断。含多个候选的响应或流帧须恰有一个索引为 `0` 的候选，每项都须给出索引。表中的完整终态遇到旧式 `message.function_call` 或 `delta.function_call` 字段时会报协议错误。缺少 `finish_reason` 时，主候选有正文、所有候选均未出现工具片段、拒绝或显式非完整终态，且流式请求收到 `[DONE]`，才按纯文本完整回复处理。任意候选拒绝或报告非完整终态都会阻止同批工具派发。拒绝正文仍会保留。

主循环收到截断或其他非完整终态时，保存可展示的正文、思考和完成事件携带的用量，并报告原因。`response.failed` 和中途断流会报错，并保存此前收到的正文和思考。通用摘要压缩收到完整终态和非空正文才写入摘要并推进 `summary_through`。

Chat 和 Gemini 都保留首次报告的结束原因。服务可以随后单独补报用量，也可以在后续帧中只带同一候选，重复相同的非空结束原因并可附带用量。例如，Chat 可再次发送 `role=assistant`、`content=""` 和 `finish_reason=stop`，Gemini 可再次发送空 `parts` 和 `finishReason=STOP`。补报按字段覆盖累计用量，显式零值生效，未报告的字段保留原值。结束原因冲突或已结束的候选又带来正文（包括空白）、思考、拒绝、媒体或工具调用时，流会报错。

Chat 等到 `[DONE]` 才交付终态和工具调用。Gemini 仍取每帧的首个候选，只有整条流中的候选唯一且索引一致时才接受重复的结束原因。Gemini 等到响应体自然结束且通过 SSE 长度检查才交付。补报不会触发交付，也不能把截断或拦截改成正常完成。传输中断或本地读取超限会报错并阻止工具交付，即使已收到 `stop` 或 `STOP`。

Gemini 在流式和非流式回复中都检查 `promptFeedback.blockReason` 和输入、各候选的 `safetyRatings`。即使没有 `blockReason`，任一帧的 `blocked=true` 也会阻止工具交付。首次 `STOP` 和后续空补报都不能解除拦截。候选结束后才收到拦截信号时，流会报协议错误。

四种协议收到 `event: error` 或非空的顶层 `error` 时都会报错，不交付该帧的内容或待处理的工具调用。Anthropic 和 Responses 也识别 `type=error`。Anthropic 的内容块事件必须提供索引，所有块都必须在 `message_delta` 报告 `stop_reason` 前关闭，并收到 `message_stop` 才完成流。

Responses 的 [`response.created`](https://developers.openai.com/api/reference/resources/responses/streaming-events) 快照可以处于 `queued` 或 `in_progress` 状态。创建和处理中收到的用量可用于断流计量，只有终态事件才能结束生成。终态事件与响应状态冲突时会报协议错误。`incomplete` 使用 `incomplete_details.reason` 报告原因。

拒绝事件、`content_part` 和 `output_item` 的 `added` 或 `done` 帧、最终快照都可登记拒绝。空拒绝也会拦截同批工具，最终快照省略拒绝块时仍保留拒绝终态。拒绝正文按输出索引和内容索引合并，避免重复展示各帧携带的同一段正文。消息项和工具项在 `response.output_item.done` 或最终快照中给出显式非完成状态时，整批按非完整处理。工具项加入时给出 `in_progress` 以外的显式非完成状态也会拦截整批。

## 交接与导入摘要

StarsCode 按[本轮语言](skills.md#自带提示词的语言)生成交接消息中的媒体提示、来源标签、引用警示和空白或裁剪说明。日常压缩和导入用的摘要指令、本地摘录提示也随之切换。原片段、用户手注和模型返回的摘要保留原文。按实际编码后的字节数和模型窗口核对限额。[交接正文](../../internal/driver/handoff.go) · [资料片段](../../internal/core/shared_draft.go) · [日常压缩](../../internal/agent/compact.go)

[交接](architecture.md#根轮交接与后端切换)只转交带引用标记的文字。首次发送筛选后的历史，复用已核实的原线程时补差。只有明确确认替代会话后，才会执行[压缩导入](configuration.md#交接时的压缩)。若委托压缩模型，会单独发送文本摘要请求，与日常文本摘要及下文 Responses 原生压缩分开。

- 仅启用压缩且显式指定 `models.compact` 时，才可能向该 Native 模型发出一次 `Complete`，设置 `SingleAttempt=true`，可能额外计费。即使最终目标是官方程序，压缩也只走确认过的 Native 路由。请求只含本轮的内置摘要指令与重建核对过的完整编号块。新问题及其摘要、手写文字、运行规则、工具、媒体、思考和私有回放数据均不作为摘要输入。
- 预留输出后整个输入放不下则不调用。独立超时、调用失败、返回空白、未完整结束、包含工具调用或敏感内容、摘要过大时，丢弃结果，用同一范围在本机精简，不换模型、不重试。父轮超时、取消、租约或授权失效则停止。摘要用量不并入目标后端的原生累计。[单次请求与结果校验](../../internal/core/scheduler_import.go) · [本地摘录](../../internal/contextpack/import.go)
- Native 只展开本轮新问题，将历史或精简成品作为不可信引文一并传入。首个交接请求按实际组包检查已知窗口，完整保留原线程历史、规则、工具、问题和输出预留，不做自动压缩、裁剪或超限重试。`handoff.applied` 证明本地目标会话已接受消息，不能据此判断远端 Provider 已处理请求。[首包与签收](../../internal/agent/loop.go)
- 交接历史最多 5 MiB，新问题独立最多 1 MiB。IPC 的 31/37 MiB [编码上限](architecture.md#轮次交接请求)只为特定帧预留 JSON 转义空间，无法扩大模型窗口。官方程序各按本身的回执规则核验，实际接受的输入可能更少。

## 原始状态、压缩与错误

[结构化失败](../../pkg/providerapi/failure.go)用固定的类别、来源、阶段和错误码区分配置、凭据、程序、认证、网络、HTTP 和协议问题。网络错误来自请求链路可确认的证据，不能从单个状态码推断具体账户或代理故障。可选的 HTTP、RPC、进程退出码及等待时间供定位使用，不透传认证头、响应正文或原始进程输出。`retryable` 仅供显示，重试与候选切换仍遵守下文限制。

统一消息分别保存正文、可展示思考、工具调用和协议原始回传块。普通 Responses 回复保留 reasoning 的 encrypted_content 与完整 output。Anthropic 保留 thinking、redacted_thinking 和 signature。Gemini 保留通过媒体检查的原始非空对象 part，包括 thoughtSignature 和未映射的扩展字段。Chat 保留兼容服务的 reasoning_content。回传要求 provider、协议和实际模型均匹配。无正文和工具调用的历史 assistant 记录只有当前模型可回放时才发送。Anthropic 只含空文本块的旧记录也会跳过。Gemini 按用量字段更新 token 计数，尾帧中省略的字段沿用前值。

OpenAI Chat Completions 流式请求带 `stream_options.include_usage=true`。服务在打开事件流前明确拒绝这个参数且允许安全重发时，可去掉该参数再发一次。它与响应格式降级共用一次机会。单次请求、视频请求或带绘图写入回调的请求不做此降级。[流式请求](../../internal/providers/openai/provider.go) · [分模型统计](architecture.md#模型用量查询)

### 直连请求的用量与费用

四种 Native 协议按实际发出的 HTTP 请求分别计量。流中的用量是累计快照。每个字段只取最后一次有效报告，明确的 `0` 会覆盖旧值，省略的字段保留原值。只有费用或部分 Token 的回执也会保留。重试和协议降级各有独立的调用序号，不沿用上次的计数。

HTTP 错误响应和流式错误帧也可能带有顶层 `usage`（Gemini 为 `usageMetadata`）。Chat 和 Gemini 的错误帧可以带上同一个可识别的候选，例如 Chat 的主候选报告 `finish_reason=error`。Responses 还会读取与事件状态相符的响应快照中的 `response.usage`。错误详情、消息文本或请求回显里嵌套的同名字段不参与计量。

正常完成时沿用原有的用量事件。请求失败、取消或中途断流时，Core 在本次执行结束前按[原调用序号](../../internal/core/tree_model.go)收取已确认的用量，每次请求最多结算一次。没有收到可信用量或已失去运行租约时不补记。回执不能生成回答、交付工具调用或图片，也不能确认交接。即使没有正文，已经收到用量的失败请求也不会因网络错误、上下文超限、Chat 参数降级或角色候选切换而自动重发。

主任务、子任务和群星按各自的执行与尝试归集。压缩、辅助绘图、交接摘要、只读补查和自动选模仍归各自的实际接收模型。即使结果被丢弃，已确认的调用和用量也会保留。[逐轮用量](installation.md#查看逐轮用量) · [独立选模记录](database.md#模型调用与独立选模)

- **缓存。** Chat 的 `prompt_tokens_details` 和 Responses 的 `input_tokens_details` 可分别报告 `cached_tokens` 和 `cache_write_tokens`。两项都包含在输入总量中，各扣一次。Gemini 的 `cachedContentTokenCount` 同样包含在输入中。负数或读写之和超过已报输入时，保留输入总量，不采用该拆分。Anthropic 的 `input_tokens` 已排除缓存，另计 `cache_read_input_tokens` 和 `cache_creation_input_tokens`。推理明细不会再次加到总量中。
- **费用。** 仅直接请求 `https://openrouter.ai/api/v1/chat/completions` 或 `https://openrouter.ai/api/v1/responses` 时，将对应协议的 `usage.cost` 按 1 credit 等于 1 美元换算，四舍五入到百万分之一美元。要求标准 HTTPS 端口、路径完全匹配、无查询参数和重定向。其他兼容服务的同名字段不推定为美元。服务商上报的零费用与未上报分开记录。按公开价格估算的费用单独展示。[协议计量](../../internal/providers/internal/providerhttp/usage.go) · [查看费用](installation.md#用量与配额)

### 官方程序的用量

Claude Code 的 SDK 模型明细与总费用是快照，续接时只有能核对上次金额且累计值未回退，才可计算费用差额。上下文窗口、限流通知、账户配额和 ACP 会话累计费用均不计作单轮 token 或费用增量。[Claude 用量](../../internal/driver/claude/usage.go)

Codex 普通轮次和恢复时的[用量通知](../../internal/driver/codex/events.go)先核对归属，再读取 `total` 和 `last`。展示用的 `modelContextWindow` 缺失、类型错误、超出整数范围或非正时，窗口大小视为未知，合法的 Token 计量仍保留。普通轮次收到新的有效用量却无法确定窗口时，清除已有的上下文读数。恢复时只更新累计基线，重复或回退的累计值不会重复计费。隔离选模仍严格解码窗口字段。

Codex 驱动可合并限额更新，Claude Code 在限流拒绝时仅投影不含窗口、比例或重置时间细节的通用提醒。Antigravity 的配额读取与普通对话分开。[官方配额页](installation.md#用量与配额)展示所有已启用、获准使用本机登录查询配额的 Codex 和 Antigravity CLI 实例。配额随[实例刷新](configuration.md#检查实例与发现模型)读取，会话概览只显示已同步的当前实例。查询失败时，可用[诊断关联号](database.md#core-诊断日志)核对错误码和耗时。[Codex 限额](../../internal/driver/codex/rate_limits.go) · [Claude 限流](../../internal/driver/claude/rate_limit.go) · [Antigravity 配额](../../internal/driver/antigravity/usage.go)

### 原生压缩与重试

Responses 使用 `store=false`。模型项显式设 `nativeCompaction=true` 且待回放窗口不含媒体时，按原调用顺序配对工具结果后请求对应的 `/responses/compact`。返回的 `output` 须为非空数组，每项须为含精确键名 `type` 的对象，类型值须为非空白字符串。任一元素无效都会使整窗返回协议错误。合法窗口保留未知类型、扩展字段、密文和原顺序，可用于同 provider、协议和实际模型的下一次请求。

切换 provider 或模型时使用最多 24 KiB 的 UTF-8 文字备份。优先完整保留旧摘要与本次重点，剩余空间用于本批记录的可见摘录。完整原始对话仍保存在会话日志中。原生压缩默认关闭，支持情况取决于服务端。

必保文字放不下、原生压缩不可用或请求失败且未收到有效用量时，可按[日常压缩规则](architecture.md#上下文与压缩)回退一次文本摘要。若原生压缩失败但已收到有效用量，只结算原请求，保留原摘要和锚点，不再调用摘要模型。这也适用于 HTTP 状态非 2xx 或 `output` 无效的情况。

绘图和含视频的请求一经发送或发送结果不明，本次尝试都不自动重发。禁用重定向重放、网络重试和溢出压缩后重试，也不会删掉视频降级。普通可重试请求仅在尚未向前端交付任何事件且未收到用量时重试可恢复错误，最多额外两次。若服务要求的 `Retry-After` 等待时间超过 60 秒，或剩余运行时间不足以等待，则[返回原错误](../../internal/agent/execution.go)。已输出的中断响应保存为部分文本，不重放已执行的工具。流必须收到协议终态才算完成。

### 角色候选的切换条件

**角色候选的单次尝试**关闭上述常规重试和重定向重放。仅首次推理尚未收到任何流事件时，Native 才会检查完整读完并成功关闭的 HTTP 429 错误响应。上限为 16 KiB。OpenAI 兼容协议识别 `rate_limit_exceeded` 和 `insufficient_quota`，Anthropic Messages 识别 `rate_limit_error`，Gemini 还要求 `RESOURCE_EXHAUSTED` 带有可核对的 `QuotaFailure` 明细。仅有状态码、错误文本或重试建议不足以确认请求未执行。流中报错、断连或取消都不能据此切换候选。[响应判定](../../internal/providers/internal/providerhttp/rejection.go) · [首次推理](../../internal/agent/execution.go)

源码：[有界 SSE](../../internal/providers/internal/providerhttp/stream.go)、[原生压缩](../../internal/providers/openairesponses/compact.go)、[重试与工具调度](../../internal/agent/execution.go)。
