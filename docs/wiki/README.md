# StarsCode Wiki

[下载 StarsCode](installation.md#下载) · [常见问题与注意事项](faq.md) · [升级前核对](installation.md#升级前核对)

Windows [桌面工作台](installation.md#切换工作台)有两个主面板。**Agent** 用于对话和委派，**群星** 用于运行星链、管理角色和编辑工作流。Windows、macOS 和 Linux 用户也可以在交互式终端按 `F1` [搜索普通对话命令](usage.md#命令搜索与终端偏好)，按 `F4` 进入[群星](usage.md#终端群星工作台)，或用 [CLI](usage.md#cli) 从脚本发起普通轮次。三端共用按需启动的本机 Core。

在[桌面设置](configuration.md#桌面设置)管理[模型连接](configuration.md#检查实例与发现模型)和[权限](configuration.md#权限档位与工具规则)，调整[外观与字体](configuration.md#外观与字体)、[布局和快捷键](configuration.md#工作台偏好)。

双击 `docs/wiki/index.html` 可离线阅读和搜索。在仓库根目录运行 `start-wiki.cmd` 或 `python scripts/serve_wiki.py` 可本地预览。

| 页面 | 内容 |
| --- | --- |
| [常见问题与注意事项](faq.md) | 下载校验、执行权限、数据外发、跨 Agent 交接、投递核实、回滚与升级备份 |
| [安装与启动](installation.md) | [Windows x64 桌面版（含终端）](installation.md#windows-桌面安装包)、[用 Scoop 或 Homebrew 安装独立终端](installation.md#包管理器)、[安装脚本](installation.md#下载发布包的安装器)与[终端压缩包](installation.md#终端压缩包)、[接入助手或 API](installation.md#配置与启动)、[界面语言](installation.md#桌面语言与外观)、[应用内更新](installation.md#桌面应用内更新)、[更新失败与恢复](faq.md#桌面更新暂停或失败)、[手工升级与卸载](installation.md#手工升级与卸载)、[配对构建](installation.md#windows-桌面开发版) |
| [用量与配额](installation.md#用量与配额) | [逐轮用量](installation.md#查看逐轮用量)、[实例授权](configuration.md#桌面设置)、[官方配额、模型与缓存、角色用量](installation.md#用量与配额)、[调用统计与存储](database.md#模型调用与独立选模) |
| [Windows 对话工作台](installation.md#桌面连接与操作) | [命令面板](installation.md#命令面板)、[项目与任务树](installation.md#查看线程与任务树)、[会话管理](installation.md#改名与删除会话)、[发送与 Agent 选项](installation.md#新建线程与发送下一轮)、[常用组合](configuration.md#常用组合)、[模型与强度](installation.md#选择下一轮模型)、[运行中引导](installation.md#运行中发送引导)、[取消与结果核实](installation.md#取消与结果核实) |
| [概览与审阅](installation.md#项目与会话状态) | [待办与失败清单](installation.md#待办与失败清单)、[提问与审批](installation.md#处理审批与提问)、[查看和引用 Git 改动](installation.md#查看项目改动)、[轮次模型与规则](installation.md#核对本轮模型与规则)、[历史与工具活动](installation.md#阅读根输出与历史)、[任务历史](installation.md#逐级查看任务历史) |
| [任务记录](installation.md#查看任务记录) | [用户要求与进度](installation.md#查看任务记录)、[计划和笔记](tools.md#任务记录)、[压缩后如何恢复](architecture.md#上下文与压缩)、[换模后的可见范围](database.md#任务记录与可见范围) |
| [共享资料与交接](installation.md#管理共享资料) | [预览与确认交接](installation.md#预览与确认交接)、[续聊与切回的区别](faq.md#能在原会话续聊为什么切回来还要确认)、[选择压缩模型与费用](configuration.md#交接时的压缩)、[终端 F7 和 F8](usage.md#终端交接与共享资料)、[主 Agent 只读查回](tools.md#查回共享资料)、[投递回执](database.md#轮次交接记录) |
| [群星 → 管理 → 角色](configuration.md#角色模板) | [登记职责](configuration.md#任务角色)、[多语名称与标识](configuration.md#名称与标识)、[12 个预设与权限确认](configuration.md#新建与编辑角色)、[自动分配模型与计费](configuration.md#自动分配模型)、[按群星预设来源筛选与预检](configuration.md#浏览与预检角色)、[归档、恢复与删除](configuration.md#归档与删除角色)、[在新对话中选用角色](installation.md#在新对话中选用角色) |
| [桌面图片与视频](installation.md#发送图片) | 多图和图文、[短视频与追问](installation.md#发送短视频与追问)、[按需绘图、预览与另存](installation.md#绘图预览与另存)、角色准入、暂存与重选、[工作流种子与行星绘图](installation.md#启动工作流)、[待审视频播放](installation.md#查看工作流进度) |
| [群星 → 当前任务](installation.md#切换工作台) | [选择项目和启动星链](installation.md#启动工作流)、[六套预设与角色复用](configuration.md#从群星预设新建)、[对照提示词并另存新版副本](configuration.md#更新预设提示词)、[只读优先和新增权限](configuration.md#星链启动权限) |
| [群星 → 星链](configuration.md#浏览与预检工作流) | [高级筛选、逐节点预检与改绑](configuration.md#浏览与预检工作流)、[空白新建与画布编辑](configuration.md#编辑工作流图)、[快捷连线与撤销](configuration.md#快捷连线)、[任务摘要与产物](tools.md#工作流监督)、[归档、恢复、删除与冲突核实](configuration.md#核实工作流写入结果) |
| [群星 → 任务](installation.md#查看工作流进度) | [补充要求](installation.md#给星链补充要求)、[行星简报和文本产物](installation.md#行星简报和文本产物)、[挂起决策](installation.md#处理工作流决策)与[失租裁决](installation.md#裁决失租轮次) |
| [通用 ACP 程序](configuration.md#通用-acp-程序) | OpenCode、GitHub Copilot CLI、Gemini CLI、Node.js 和 Python 适配器示例、手动检查、权限与[简单表单](tools.md#acp-工具与审批) |
| [桌面检查与诊断](installation.md#查看诊断日志) | [检查实例与发现模型](configuration.md#检查实例与发现模型)、[模型限额与参考价格](configuration.md#模型元数据)、[本机官方程序、版本和推理强度](configuration.md#官方-cli-版本检查)、[筛选诊断日志、实时跟随与断线补读](installation.md#查看诊断日志) |
| [CLI](usage.md#cli) | [`--role` 与轮次参数](usage.md#持久轮次)、会话选择、[跨端续聊与接管](usage.md#跨端续聊与接管)、取消、事件输出 |
| [终端普通对话](usage.md#tui-操作) | [添加和管理连接](usage.md#在终端添加和管理连接)、[本轮选项与常用组合](usage.md#本轮选项与常用组合)、[跨项目会话](usage.md#跨项目会话目录)、[引导、排队与回执](usage.md#运行控制与回执)、[审批与提问](usage.md#任务树与应答)、[审阅与引用](usage.md#审阅记录和差异)、[媒体](usage.md#普通对话媒体)、[工作树](usage.md#终端工作树)、[用量与配额](usage.md#终端用量与配额)、[日志](usage.md#诊断日志) |
| [终端群星工作台](usage.md#终端群星工作台) | [选用和管理角色](usage.md#选用和管理角色)、[从预设或已有星链启动](usage.md#从预设或已有星链启动)、[星链媒体](usage.md#星链媒体)、[编辑星链图](usage.md#编辑星链图)、[核对执行与验收](usage.md#核对执行与验收)、[介入与恢复](usage.md#介入与恢复)、[核实群星写入](usage.md#核实群星写入) |
| [配置与模型](configuration.md) | [桌面首次设置](installation.md#配置与启动)、[模型与连接](configuration.md#桌面设置)、[默认分配](configuration.md#默认分配)、[官方连接权限](configuration.md#官方连接权限)、[自动保存与编辑草稿](configuration.md#自动保存与编辑草稿)、[本地凭据](configuration.md#桌面凭据)、[本机配置管理](configuration.md#本机配置管理)、[外观与字体](configuration.md#外观与字体)、[模型推理强度](configuration.md#推理强度与可选档位)、配置字段、功能开关、启动校验、模型目录与运行快照、模型角色和 MCP |
| [工具](tools.md) | [普通任务分派](tools.md#普通任务分派)、[按需绘图](tools.md#按需绘图)、[查回共享资料](tools.md#查回共享资料)、工具目录、参数、启用条件和模式限制 |
| [规则、技能与模板](skills.md) | [自带提示词的语言](skills.md#自带提示词的语言)、[全局默认规则](skills.md#运行规则)、[模型提示词](skills.md#模型提示词)、规则路径、技能加载和 slash 模板 |
| [架构与上下文](architecture.md) | 依赖方向、[Windows 桌面桥与冷启动校验](architecture.md#windows-桌面桥)、可选能力的拆卸范围、执行流程、子会话和压缩 |
| [Provider 协议](provider-protocols.md) | 协议、凭证快照、认证、[实例探测与模型发现](provider-protocols.md#实例探测与模型发现)、路径和消息回放 |
| [会话存储](database.md) | v2 任务树、Native 私有会话、临时存储和备份 |
| [Wiki 使用与维护](wiki.md) | 离线阅读、本地预览和内容更新 |

其他入口：[执行边界](../../SECURITY.md) · [贡献指南](../../CONTRIBUTING.md) · [发布流程](../release.md) · [当前审核与优化待办](../backlog/current.md)。Wiki 描述已实现行为，尚未实施的修复和模块优化只列在待办中。
