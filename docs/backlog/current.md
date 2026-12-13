# 当前优化待办

待办表仅记录尚未实施的事项，完成后移除。当前行为以 [Wiki](../wiki/README.md) 和链接的源码为准。以下优化应逐项确认范围，保持具体类型、小函数和显式组合。

## 本机平台演进

M3.1–M3.6、M4.1–M4.2 已交付，M4.3 根轮接入已实现。生产 Driver 为 `native`（默认）、`codex`、`claude` 和 `acp`。

M3.1 增加官方实例声明、认证目录和最小子进程环境装配。M3.2 增加交互式 stdio 托管和 Core 自有 Git 命令的整树回收。M3.3 支持 Codex app-server 生命周期、版本与策略核验、官方线程绑定、规则投递和事件投影。[官方实例环境与认证隔离](../wiki/architecture.md#官方实例环境与认证隔离) · [受管子进程启动与回收](../wiki/architecture.md#受管子进程启动与回收) · [Codex app-server 驱动](../wiki/architecture.md#codex-app-server-驱动)

M3.4A 将 Codex 原生审批和提问接入 Core 账本与 IPC 1.4，并在新建和续接时核验完整沙箱策略。[Codex 原生审批与提问](../wiki/architecture.md#codex-原生审批与提问) · [Core 人工交互](../wiki/architecture.md#core-人工交互)

M3.4T 接入 Codex 宿主子任务和等待让槽，支持原节点续接及单槽 `Native → Codex → Native` 三层混合任务树。[Codex 宿主子任务](../wiki/architecture.md#codex-宿主子任务) · [Core 执行槽调度](../wiki/architecture.md#core-执行槽调度)

M3.6 交付 IPC 1.7 可选能力 `root_history`、TUI 三页历史窗口和 50 ms 增量流式绘制。[根线程历史查询](../wiki/architecture.md#根线程历史查询) · [历史与实时输出](../wiki/usage.md#历史与实时输出)

M4.1 通过本机 IPC 1.5 支持在空闲根轮边界确认交接摘要并切换后端。[根轮交接与后端切换](../wiki/architecture.md#根轮交接与后端切换)

M4.2 接入 Claude Code 官方本机 CLI，支持隔离启动、会话续接、规则投递、根轮交接、原生审批和提问。SDK MCP 宿主任务支持原节点续接、单槽混合任务树及 Native 子节点的同级 worktree。[Claude Code 官方 CLI 驱动](../wiki/architecture.md#claude-code-官方-cli-驱动) · [Claude 原生审批与提问](../wiki/architecture.md#claude-原生审批与提问) · [Claude 宿主子任务](../wiki/architecture.md#claude-宿主子任务)

M4.3 接入本机 ACP v1 根轮，支持 Kimi Code CLI `2.9.1` 的隔离启动、模型与权限模式核验、空规则会话续接、单次审批和冷重放。[ACP 官方本机实例驱动](../wiki/architecture.md#acp-官方本机实例驱动) · [Kimi Code 实例配置](../wiki/configuration.md#kimi-code-acp-实例)

M1.9 通过本机 IPC 1.6 提供按工作区查询最近活跃 v2 根线程的只读接口 `latest_root`。[最近根查询](../wiki/architecture.md#最近根查询)

M1.4 已实现 CLI 的 Core 接入，包括按需后台启动、`run` 的 v2 最近根续接、`attach`、`cancel` 和 Native 临时内存 Core。CLI 可观察人工待项。[CLI 使用说明](../wiki/usage.md#cli)

阶段 3 遗留清理已完成，移除了旧直连 TUI、旧会话 CLI 命令与 v1 会话桥接。[CLI 与 TUI 使用说明](../wiki/usage.md)

| 范围 | 待实现 |
| --- | --- |
| ACP 交接（M4.3H） | 接入 ACP 根轮双向交接，包括转出、转入、同实例换模与跨实例切换。 |
| ACP 宿主子任务 MCP（M4.3T） | 接入 ACP 宿主子任务 MCP，核验任务派发及 ACP 子节点准入。 |
| 桌面端角色与工作流 | 接入[模板接口与预检](../wiki/architecture.md#模板接口与预检)和[工作流运行与控制](../wiki/architecture.md#工作流运行与控制)，提供角色选择、分层编辑、图连线、逐节点诊断、启动与进度展示、挂起决策和失租裁决。 |
| Windows 桌面根输出（M3.8B） | 在[线程视图](../wiki/installation.md#查看线程与任务树)中接入根回复、思考与工具记录的实时显示和[双向分页历史](../wiki/architecture.md#根线程历史查询)。 |
| Windows 桌面轮次控制（M3.8C） | 通过[桌面桥](../wiki/architecture.md#windows-桌面桥)接入草稿编辑、下一轮选择、新建与续轮发送、整轮取消确认、交接预览与确认和交接详情。 |
| Windows 桌面审批与提问（M3.8D） | 接入[人工待项](../wiki/architecture.md#core-人工交互)详情，展示任务路径，支持逐项审批和回答问题。 |
| 桌面端首次设置与配置管理 | 接入受信窗口的配置管理桥、首次设置、模型选择与凭据独立重试，沿用 [Core 配置命令](../wiki/architecture.md#配置目录与管理命令)。 |
| Windows 桌面交付（M3.9） | 制作安装包，配对桌面程序与 Go 二进制版本，完成桌面端、TUI 与 CLI 的联合验证，覆盖断连后跟随同一轮次和接管人工待项。 |
| 桌面端实例检查 | 为受信本地窗口接入[实例检查与元数据刷新](../wiki/architecture.md#实例检查与元数据刷新)的类型化 IPC 桥和 GUI。提供本地与远端探测、候选模型选择与单独保存、公共目录刷新、官方 CLI 版本及可选的上游更新提示，支持单项取消。 |
| 桌面端诊断日志 | 为受信本地窗口接入[诊断日志查询与订阅](../wiki/architecture.md#诊断日志查询与订阅)的类型化 IPC 桥和日志视图，支持筛选、历史翻页、实时跟随、断线续查和缺口提示。 |
| 桌面端会话管理 | 为受信本地窗口接入[工作区与会话管理](../wiki/architecture.md#工作区与会话管理)和[任务历史与取消](../wiki/architecture.md#任务历史与取消)的类型化 IPC 桥与界面，支持按标题打开会话、恢复用户输入、逐级查看和取消单次子任务调用，以及改名和删除。 |
| 桌面端媒体与画布 | 为受信本地窗口接入[会话媒体](../wiki/architecture.md#会话媒体)的类型化 IPC 桥，在会话和工作流画布中提供附件选择、视频分片上传、绘图请求、端口连线、待审版本预览和生成图另存。 |

## 可独立评估的精简

| 范围 | 最小方案 | 完成边界 |
| --- | --- | --- |
| [CLI](../../cmd/starscode/main.go) | 单独评估轮次超时和脚本退出码。 | 超时语义和退出码约定在实施前确认。 |
| [Agent 装配](../../internal/agent/engine.go)、[主循环](../../internal/agent/loop.go) | 收拢可选能力的初始化、提示、运行结束与关闭接入点 | 使用具体结构体和显式调用；保留执行、持久化和压缩顺序。 |

## 本机平台首版后评估

| 项目 | 待评估内容 | 约束 |
| --- | --- | --- |
| [MCP 子会话连接](../../internal/agent/mcp.go) | 决定子任务结束后是否释放连接 | 当前保留至 Engine 退出，支持 task_id 续接时复用服务端状态；提前回收会丢失临时状态，实施前确认。 |
| [模型缓存选择](../../internal/modelcatalog/refresh.go) | 评估是否按更新时间选择模型缓存 | 当前按条目数与内嵌目录比较。调整前确认缓存优先规则。 |
| [Provider 传输](../../internal/providers/) | 评估 SSE 流式读取复用，梳理 Prompt 缓存和用量字段。 | 仅归并相同机制。按各协议处理事件、错误、缓存用量、思考签名、消息回放和兼容回退。 |
| [工具输出](../wiki/tools.md) | 评估工具输出溢出处理和渐进披露。 | 结合现有工具结果的保存与回放机制。 |

后续代码变更在同批直接同步相关 Wiki 和必要的 README，保留用户数据。测试执行、测试代码修改和真实服务验证按用户明确要求安排。
