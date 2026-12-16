# StarsCode

**Gemini 看录屏提炼需求，Codex 写代码，Claude Code 做审查。**

StarsCode 让直连模型 API 的**原生 Agent** 与**官方 Agent** 分工协作。你可以为每个模型定制提示词，把常用分工保存成能自动交付的**群星工作流**。

[English](README.md) · [下载 v2.1.0](#下载-v210) · [发布说明](docs/history/changelog/v2.1.0.md#主要变化) · [Wiki](docs/wiki/README.md)

> **v2.1.0 默认权限变化。** Codex、Claude Code、Kimi Code 和 Antigravity CLI 默认请求**完全授权**，包括未填写 `permission_mode` 的已有连接。程序可能以当前系统账号运行命令、写入工作区外的文件。首次发送前请核对[官方连接权限](docs/wiki/configuration.md#官方连接权限)。需要审批时，选“按需审批”并保存，从下一轮生效。

> **本机运行，零遥控。** StarsCode 在本机调度任务、保存会话，不提供远程控制入口，也不向项目方上报使用统计。你选用的云端模型、官方 Agent 和联网工具可能将任务内容发送给各自的服务。[安全与隐私说明](SECURITY.md)

## 三个 Agent 如何协作开发订单导出功能

1. **Gemini（原生 Agent）** 分析一段[订单筛选录屏](docs/wiki/installation.md#发送短视频与追问)，结合仓库代码列出验收条件。导出的 CSV 只应包含当前用户有权查看且符合筛选条件的订单。
2. **Codex** 按验收条件实现导出，补上测试并运行。
3. **Claude Code** 独立复核。发现导出漏掉了状态筛选，就退回给 Codex 修改。复核通过后，工作流交付代码、改动清单和验证结果。

你也可以让 Claude Code 写代码、Codex 做审查，或让主 Agent 自行分派。普通对话中，Gemini 还可以按需调用你配置的[绘图模型](docs/wiki/installation.md#绘图预览与另存)生成配图。

**Kimi Code 和 Antigravity CLI** 也能独立处理任务，目前尚未接入子任务分派和群星工作流。[查看各 Agent 支持的功能](docs/wiki/architecture.md#core-driver-注册与能力)

## 用群星系统自动交付

在[群星画布](docs/wiki/installation.md#管理工作流模板)上，把角色、依赖和返工路径连成可复用的模板。**恒星**负责调度，**行星**各自完成一步，把产物交给后续角色。

权限已满足、无需现场审批时，整条流程可以全自动跑完。你也可以在交付前加一道人工确认，看过改动再放行或退回。

## 按模型写指令，按角色配权限

**[一模型一套提示词](docs/wiki/skills.md#模型提示词)**。让审查模型始终“为每个问题给出文件位置和复现步骤”，再为订单项目加一条“检查导出是否遵守列表的访问权限”。

每个[角色](docs/wiki/configuration.md#角色模板)都可以单独指定首选模型、备用模型、推理强度和工具权限。比如让原生 Agent 以只读模式分析需求，把写入权限留给实现角色。

## 轻量桌面与终端接力

Windows 桌面端复用系统 WebView2，后台 Core 按需启动，空闲后退出。关窗后任务继续运行，你可以在同一台机器上用相同账户和配置从[终端接手](docs/wiki/usage.md#跨端续聊与接管)。

## v2.1.0 新功能

### 从群星首页运行工作流

- **[运行已有工作流](docs/wiki/installation.md#启动工作流)**。即使没有执行记录，也能在群星首页点已启用工作流旁的“运行…”。选择项目或独立的全局工作目录，核对路径、填写任务，点“新建并运行”。首次使用全局目录时，点“创建并使用此目录”才会创建。
- **[从六套内置预设开始](docs/wiki/installation.md#管理工作流模板)**。点“群星 → 使用预设”，选择“独立审查”等流程。“仅启用”会保存工作流并补建缺少的角色，不调用模型。“启用并运行”会在预检未阻断时启动。已有匹配的流程可直接点“运行”，多份匹配时先选一份。
- **[管理模板与权限](docs/wiki/configuration.md#从群星预设新建)**。预设会复用匹配的角色。请核对恒星自身的写入和 Shell 权限，Shell 也能修改文件。新建默认全局，可在“高级选项”改保存范围，项目模板可能随 Git 分享。在[画布](docs/wiki/configuration.md#快捷连线)右键恒星连接行星，可同时委派并传递任务摘要。
- **[选择角色](docs/wiki/configuration.md#新建与编辑角色)**。12 个角色预设默认关闭，均采用自动选模。可按“群星预设来源”筛选角色，来源标签不授予权限。职责可用中文等多种语言单独登记，终端通过 [`run --role` 或 `tui --role`](docs/wiki/usage.md#持久轮次) 选择。
- **[自动分配模型](docs/wiki/configuration.md#自动分配模型)**。恒星首次启动有多个合规候选时，StarsCode 会尝试向主模型发送一次包含任务文字节选的选模请求，**可能单独计费**。只有一个候选或已指定模型时跳过这次请求。主 Agent 直接为行星选模。

### 跟进对话和任务

- **[切换工作台](docs/wiki/installation.md#切换工作台)**。在“Agent”聊天，在“群星”查看当前项目的执行进度，在“恒星与行星”查看本机各项目的角色用量。可定位[失败的子任务](docs/wiki/installation.md#逐级查看任务历史)，从对话或审批卡片[只读查看带行号的 Git 差异](docs/wiki/installation.md#查看项目改动)。
- **[查看本轮状态](docs/wiki/installation.md#阅读根输出与历史)**。等待首字时，对话末尾显示“执行中”和计时。查不到本轮起点时，“已观察”只表示本窗口观察到的时长。流式更新不会重复播放入场动画。
- **Windows 稳定性改进**。修复了[查看历史时的读写冲突](docs/wiki/database.md#v2-树事件日志)，避免已结束的轮次仍显示执行中。也修复了关闭本地 MCP 服务后子进程仍占用端口的问题。
- **[运行中补充要求](docs/wiki/installation.md#运行中发送引导)**。普通文字对话中，点“引导”切换草稿，按 `Ctrl+Enter` 发送。排队项可逐条撤回。本轮正常结束后，余下排队项合并为一次续轮，**可能额外计费**。投递不明时不会自动重发。
- **[查找模型](docs/wiki/installation.md#选择下一轮模型)**。跨连接搜索、收藏、使用最近选用的模型，按轮次选择推理强度。选模或添加模型时可一步返回，保留原对话草稿。[自带提示词](docs/wiki/skills.md#自带提示词的语言)跟随发起本轮的窗口语言，终端默认英文。你填写的内容保持原文。

### 在同一条对话中换 Agent

- **[接入其他 ACP 程序](docs/wiki/configuration.md#通用-acp-程序)**。在“设置 → 添加模型”选择 OpenCode、GitHub Copilot CLI、Gemini CLI 预设或自定义程序。请自行安装可信程序。它以当前系统账号运行，自行管理登录和权限，仅用于无模板的普通文字对话。
- **[交接文字](docs/wiki/installation.md#预览与确认交接)**。无角色模板的普通对话首次交接时带上筛选后的资料，附件不转交。切回已核实的 Native 或 Codex 线程时只补差。无法核实则暂停，可取消或选择“压缩并新开会话”。
- **[核对压缩费用](docs/wiki/configuration.md#交接时的压缩)**。自动压缩默认开启。确认新开会话后，指定的压缩模型可能收到选定片段并**单独计费**。未指定模型、关闭自动压缩或调用失败时，StarsCode 在本机精简同一批资料。
- **[管理共享资料](docs/wiki/installation.md#管理共享资料)**。桌面点“资料”，TUI 按 `F8`，可查找、确认、更正、排除或永久撤回资料。获准的 Native、Codex、Claude Code 主 Agent 可[只读查回](docs/wiki/tools.md#查回共享资料)。交接历史最多 5 MiB，新问题另限 1 MiB，仍受目标窗口限制。

## 下载 v2.1.0

[Windows x64 桌面安装包（未签名）](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode-desktop_2.1.0_windows_amd64_unsigned.exe) · [SHA-256 校验](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/checksums.txt) · [发布页](https://github.com/yyZe0122/StarsCode/releases/tag/v2.1.0)

| 终端版 | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.1.0/starscode_2.1.0_linux_arm64.tar.gz) |

安装前请核对 SHA-256。首次配置与源码构建见[安装指南](docs/wiki/installation.md)。

**[从 v2.0.0 升级](docs/wiki/installation.md#升级前核对)** 时，等活动轮结束，退出各端并等 Core 空闲退出，备份配置与会话。桌面端使用完整安装包，另装的终端也请更新到同版。缺少连接身份摘要的 v2 历史只读。若从 v1 切换，请单独保留原配置，重新设置模型并新建对话，v1 会话与 v2 不兼容。

[Wiki](docs/wiki/README.md) · [Apache-2.0 许可](LICENSE) · [参与贡献](CONTRIBUTING.md) · [安全说明](SECURITY.md)
