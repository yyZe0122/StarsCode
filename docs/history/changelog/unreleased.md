# Unreleased

## Highlights

- **Windows desktop.** A Tauri 2 window uses the system WebView2 runtime and connects to an on-demand Go Core. Read Markdown replies, collapse reasoning and tool activity, inspect tasks and answer approvals or questions in place. Review staged and unstaged Git changes separately. Settings brings together model setup, connections, permissions, themes and fonts.
- **Model prompts.** Give each exact model reference its own global and project instructions. Preview which sources apply, which blocks override others and what gets truncated. Preview stays local. Changes to the draft or its sources require a fresh preview before saving.
- **Stars, planets and workflows.** Save reusable roles with ordered model choices, reasoning preferences and permissions. For new conversations or tasks using a role, Core can try the next model after the first Native request only if a rate limit or quota rejection proves the request never ran. Use a star to lead the conversation and planets to handle tasks. Connect nodes on a canvas, check each binding, follow progress and accept or return work at a human gate. Workflows keep their chosen models through rework.
- **Delegation and reasoning.** By default only the main agent delegates. It prefers eligible global or workspace planets. Project profiles remain available for manual selection and workflows. With no suitable template, the agent can query eligible models and supported effort levels for a task. In ordinary chats you can also choose an advertised effort for just one turn. Changing models clears that choice. Existing tasks keep their model, effort and permission limits.
- **Drawing in chat.** Describe the image you want. The manual drawing switch is gone. With permission, the model can make at most one drawing request per ordinary turn. A dedicated target takes priority. Only an unset target allows a capable chat model to draw directly. Both paths require a Native OpenAI Responses target with `imageOutput` enabled. The target receives the generated prompt and any explicitly selected current image. Separate charges may apply. Failures never trigger a retry or a switch to another model.
- **Desktop and terminal continuity.** The Windows installer and six CLI/TUI archives are built from one tagged `main` commit with the same Core version. `terminal` retains an independent maintenance baseline. On the same machine and OS account, use the same `STARSCODE_HOME` and project to follow or resume persistent work. Switching clients preserves permission limits. Old Codex and Claude Code sessions cannot acquire new host tools by resuming. The CLI reports pending requests that an authorized desktop or TUI can answer.
- **Windows MCP cleanup.** Closing a connection no longer sends an early end-of-input signal when the write pipe lacks deadline support. This avoids reporting a cleanup failure after a successful tool session. Core still reports failures when it cannot confirm process tree cleanup.

## 主要变化

- **Windows 对话工作台**。Tauri 2 复用系统 WebView2，Go Core 按需启动。在对话里阅读 Markdown、折叠思考和工具记录、查看任务、处理审批和提问。项目改动分开显示已暂存和未暂存的差异。设置集中管理模型、连接、权限、主题和字体。
- **一模型一提示词**。为完整模型引用分别设置全局和项目规则。本地预览显示来源、命名块覆盖与截断。草稿或合成来源变化后需重新预览才能保存。
- **恒星、行星和群星工作流**。用恒星主持对话，按任务派发行星。角色可设置首选、按顺序尝试的备用模型、推理强度和权限。普通新对话或新任务使用角色时，首次 Native 请求发出后，只有确认因限流或配额不足未执行才会尝试备用项。工作流支持画布连线、逐节点预检、跟踪进度、人工放行和退回。返工沿用启动时选定的模型。
- **任务分派和推理强度**。默认只有主 Agent 可以分派，优先选用合适的全局或工作区行星。项目角色保留给手选和工作流。没有合适模板时，可按任务查询允许的模型和档位。普通对话也可从目标支持的档位中单独选择本轮强度，换模清除旧选择。续接子任务沿用已生效的模型、强度和权限上限。
- **按需绘图**。移除手动绘图开关，直接在对话中描述需求。权限允许时，模型可自行决定是否绘图，普通对话每轮最多请求一次。专用绘图模型优先，只有留空时才允许会话模型自绘。目标须为开启 `imageOutput` 的 Native OpenAI Responses 模型。绘图指令和工具明确选用的本轮图片会发给该目标，可能单独计费。失败不自动重试或改投。
- **跨端续聊与接管**。Windows 安装包和六份 CLI/TUI 归档从 `main` 同一标签构建，使用同版 Core。`terminal` 保留独立维护基线。同一机器和账户下，使用相同 `STARSCODE_HOME` 和原项目可跟随或续接持久会话。接管不会扩权，旧 Codex、Claude Code 会话沿用原 UUID 的工具注册范围。CLI 提示待项，可由有权限的桌面端或 TUI 应答。
- **Windows MCP 关停**。修复子任务成功续接后，部分工具因输入管道过早关闭而被误报清理失败的问题。无法确认进程树已回收时，Core 仍会报告失败。
