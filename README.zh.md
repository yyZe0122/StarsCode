# StarsCode

**Gemini 看录屏提炼需求，Codex 写代码，Claude Code 做审查。**

StarsCode 让直连模型 API 的**原生 Agent** 与**官方 Agent** 分工协作。你可以为每个模型定制提示词，把常用分工保存成能自动交付的**群星工作流**。

[English](README.md) · [下载 v2.0.0](#下载-v200) · [Wiki](docs/wiki/README.md)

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

## 下载 v2.0.0

[Windows x64 桌面安装包（未签名）](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode-desktop_2.0.0_windows_amd64_unsigned.exe) · [SHA-256 校验](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/checksums.txt) · [发布页](https://github.com/yyZe0122/StarsCode/releases/tag/v2.0.0)

| 终端版 | x64 | arm64 |
| --- | --- | --- |
| Windows | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_amd64.zip) | [ZIP](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_windows_arm64.zip) |
| macOS | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_darwin_arm64.tar.gz) |
| Linux | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_amd64.tar.gz) | [tar.gz](https://github.com/yyZe0122/StarsCode/releases/download/v2.0.0/starscode_2.0.0_linux_arm64.tar.gz) |

安装前请核对 SHA-256，首次配置与源码构建见[安装指南](docs/wiki/installation.md)。从旧版 v1 切换时请保留原配置并新建对话，v1 会话与 v2 不兼容，详见[升级说明](docs/wiki/installation.md#升级前核对)。

[Wiki](docs/wiki/README.md) · [Apache-2.0 许可](LICENSE) · [参与贡献](CONTRIBUTING.md) · [安全说明](SECURITY.md)
