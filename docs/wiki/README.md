# StarsCode Wiki

[下载 StarsCode v2.1.0](installation.md#下载-v210) · [发布说明](../history/changelog/v2.1.0.md) · [升级前核对](installation.md#升级前核对)

Windows [桌面工作台](installation.md#切换工作台)有两个主面板。**Agent** 用于对话和委派，**群星** 用于运行星链、管理角色和编辑工作流。Windows、macOS 和 Linux 也可使用 [CLI 与 TUI](usage.md)。三端共用按需启动的本机 Core。

> **请同步升级桌面端、终端和 Core。** 当前源码版的普通新对话和手动续聊默认使用 [Full Access](configuration.md#权限档位与工具规则)，可以直接执行命令和写入工作区外的文件。首次发送前请核对[官方连接权限](configuration.md#官方连接权限)。Codex、Claude Code、Kimi Code 和 Antigravity CLI 默认请求完全授权，包括未填写 `permission_mode` 的已有连接。需要审批时，先改为“按需审批”并确认自动保存成功。[通用 ACP](configuration.md#通用-acp-程序) 由程序管理权限。

**v2.2 开发版**默认使用曜石黑，提供 [6 套配色与跟随系统](configuration.md#外观与字体)。[全窗口设置](configuration.md#桌面设置)支持串行自动保存。进入智能体提供方页时按需检查版本和账户，结果在内存中缓存 5 分钟。用量访问默认开启，可按实例关闭，配额不在后台轮询。

双击 `docs/wiki/index.html` 可离线阅读和搜索。在仓库根目录运行 `start-wiki.cmd` 或 `python scripts/serve_wiki.py` 可本地预览。

| 页面 | 内容 |
| --- | --- |
| [安装与启动](installation.md) | 六种系统与架构组合的终端包、[Windows x64 未签名桌面安装包](installation.md#windows-桌面安装包)、[切换界面语言](installation.md#桌面语言与外观)、[配置与启动](installation.md#配置与启动)、[手工升级与卸载](installation.md#手工升级与卸载)、[桌面配对构建](installation.md#windows-桌面开发版)、安装目录与[升级前核对](installation.md#升级前核对) |
| [用量与配额](installation.md#用量与配额)（v2.2 开发版） | [管理实例授权](configuration.md#桌面设置)、[官方配额、模型与缓存、角色用量](installation.md#用量与配额)、[右侧常驻概览、外部编辑器与独立子仓改动](installation.md#项目与会话状态)、[调用统计与存储](database.md#模型调用与独立选模) |
| [Windows 对话工作台](installation.md#桌面连接与操作) | [`Ctrl+K` 命令面板](installation.md#命令面板)、[切换工作台](installation.md#切换工作台)、[项目与会话折叠树、任务树](installation.md#查看线程与任务树)、[查看项目改动](installation.md#查看项目改动)、[置顶、归档、改名与删除会话](installation.md#改名与删除会话)、[角色和子代理临时覆盖](installation.md#新建线程与发送下一轮)、[运行中发送引导](installation.md#运行中发送引导)、[选择下一轮模型与强度](installation.md#选择下一轮模型)、[单卡分页审批和提问](installation.md#处理审批与提问)、[触顶加载、返回实时对话、消息操作与工具活动](installation.md#阅读根输出与历史)、[逐级查看任务历史](installation.md#逐级查看任务历史)、[取消单次调用或整轮](installation.md#取消与结果核实)、[换模与文字交接](installation.md#预览与确认交接) |
| [共享资料与交接](installation.md#管理共享资料) | [切回原线程与暂停确认](installation.md#预览与确认交接)、[选择压缩模型与费用](configuration.md#交接时的压缩)、[终端 F7 和 F8](usage.md#终端交接与共享资料)、[主 Agent 只读查回](tools.md#查回共享资料)、[投递回执](database.md#轮次交接记录) |
| [群星 → 星球角色](configuration.md#角色模板) | [登记职责](configuration.md#任务角色)、[多语名称与标识](configuration.md#名称与标识)、[12 个预设与权限确认](configuration.md#新建与编辑角色)、[自动分配模型与计费](configuration.md#自动分配模型)、[按群星预设来源筛选与预检](configuration.md#浏览与预检角色)、[归档、恢复与删除](configuration.md#归档与删除角色)、[在新对话中选用角色](installation.md#在新对话中选用角色) |
| [桌面图片与视频](installation.md#发送图片) | 多图和图文、[短视频与追问](installation.md#发送短视频与追问)、[按需绘图、预览与另存](installation.md#绘图预览与另存)、角色准入、暂存与重选、[工作流种子与行星绘图](installation.md#启动工作流)、[待审视频播放](installation.md#查看工作流进度) |
| [群星 → 执行台](installation.md#切换工作台) | [启动任务、选择项目或全局目录](installation.md#启动工作流)、[星链工作流与内置预设](installation.md#管理工作流模板)、[六套内置预设、角色复用和权限](configuration.md#从群星预设新建) |
| [群星 → 星链工作流](configuration.md#浏览与预检工作流) | [高级筛选、逐节点预检与改绑](configuration.md#浏览与预检工作流)、[空白新建与画布编辑](configuration.md#编辑工作流图)、[快捷连线与撤销](configuration.md#快捷连线)、[任务摘要与产物](tools.md#工作流监督)、[归档、恢复、删除与冲突核实](configuration.md#核实工作流写入结果) |
| [桌面工作流进度](installation.md#查看工作流进度) | 查看冻结执行图、依赖和产物版本，处理[挂起决策](installation.md#处理工作流决策)与[失租裁决](installation.md#裁决失租轮次) |
| [通用 ACP 程序](configuration.md#通用-acp-程序) | OpenCode、GitHub Copilot CLI、Gemini CLI、Node.js 和 Python 适配器示例、手动检查、权限与[简单表单](tools.md#acp-工具与审批) |
| [桌面检查与诊断](installation.md#查看诊断日志) | [检查实例与发现模型](configuration.md#检查实例与发现模型)、[公共模型限额](configuration.md#模型元数据)、[本机官方程序、版本和推理强度](configuration.md#官方-cli-版本检查)、[筛选诊断日志、实时跟随与断线补读](installation.md#查看诊断日志) |
| [CLI 与 TUI](usage.md) | Core 入口、[`--role` 与轮次参数](usage.md#持久轮次)、v2 会话选择、快捷键、[跨端续聊与接管](usage.md#跨端续聊与接管)、取消、事件输出 |
| [配置与模型](configuration.md) | [桌面首次设置](installation.md#配置与启动)、[实例、模型和用途绑定](configuration.md#桌面设置)、[官方连接权限](configuration.md#官方连接权限)、[本地凭据](configuration.md#桌面凭据)、[本机配置管理](configuration.md#本机配置管理)、[外观与字体](configuration.md#外观与字体)、[模型推理强度](configuration.md#推理强度与可选档位)、配置字段、功能开关、启动校验、模型目录与运行快照、模型角色和 MCP |
| [工具](tools.md) | [普通任务分派](tools.md#普通任务分派)、[按需绘图](tools.md#按需绘图)、[查回共享资料](tools.md#查回共享资料)、工具目录、参数、启用条件和模式限制 |
| [规则、技能与模板](skills.md) | [自带提示词的语言](skills.md#自带提示词的语言)、[全局默认规则](skills.md#运行规则)、[模型提示词](skills.md#模型提示词)、规则路径、技能加载和 slash 模板 |
| [架构与上下文](architecture.md) | 依赖方向、[Windows 桌面桥与冷启动校验](architecture.md#windows-桌面桥)、可选能力的拆卸范围、执行流程、子会话和压缩 |
| [Provider 协议](provider-protocols.md) | 协议、凭证快照、认证、[实例探测与模型发现](provider-protocols.md#实例探测与模型发现)、路径和消息回放 |
| [会话存储](database.md) | v2 任务树、Native 私有会话、临时存储和备份 |
| [Wiki 使用与维护](wiki.md) | 离线阅读、本地预览和内容更新 |

其他入口：[执行边界](../../SECURITY.md) · [贡献指南](../../CONTRIBUTING.md) · [发布流程](../release.md) · [当前审核与优化待办](../backlog/current.md)。Wiki 描述已实现行为，尚未实施的修复和模块优化只列在待办中。
