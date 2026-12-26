package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (p *starChain) view(m *coreModel) tea.View {
	content := ""
	switch {
	case !p.accessible(m):
		content = ansi.Truncate("连接或权限已变，1 返回任务", m.width, "")
	case p.page == "graph":
		content = p.graph.view(m, m.width, m.height)
	default:
		content = p.render(m)
	}
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.KeyboardEnhancements.ReportEventTypes = true
	return v
}

func (p *starChain) render(m *coreModel) string {
	title, rows, focus, hints := p.lines()
	note := p.note
	if p.job != nil {
		note = m.waitMark() + " " + p.job.name + " · Esc 停止后续操作"
	}
	if m.client.Disconnected() {
		note = starsOffline
	}
	if p.help {
		title, focus, hints = "星链操作", -1, "↑↓ 滚动 · Esc 返回"
		rows = []string{
			"1 任务 · 2 星链 · 3 角色 · F4 返回普通对话 · Esc 上一级",
			"↑↓ 选择或滚动 · PgUp/PgDn 翻页 · Ctrl+↑↓ 逐行查看长条目",
			"目录 · Tab 或 ←→ 生效 / 全局 / 工作区 / 项目，A 只看归档，/ 搜索，R 刷新",
			"Enter 准备任务 · D 来源与完整版本 · E 编辑原层，编辑器内 A 归档/恢复、D 删除",
			"W 工作目录 · 选择已登记项目、工作树、全局目录，+ 手填绝对路径",
			"P 六套预设 · N 空白图 · G 基础图 · 新建沿用所选物理层，默认全局",
			"预设 · Enter 查找匹配项，直接使用不保存，N 另建，Tab 改保存范围",
			"S 只创建 · T 填任务，Enter 创建并运行 · B 分步结果，R 只查原回执",
			"准备 · T 编辑任务，Shift+Enter 或 Ctrl+J 换行，Enter 保留，Esc 取消编辑",
			"M 本次主模型 · S 共享行星简报和文本产物 · V 严格验收 · E 编辑图",
			"A 输入图片或视频绝对路径 · X 移除种子 · 确认后才上传",
			"Tab 切换节点，←→ 改本次权限，R 预检（不调用模型），Enter 查看启动核对单",
			"→ 再 Enter 确认 · ← 取消确认 · 关闭或返回不会重发",
			"U 启动回执 · Tab 切换 · R 核实 · V 逐笔人工核实 · O 打开原树 · N 另起空白任务",
		}
	}
	if p.editor != nil {
		title = map[string]string{"search": "搜索名称或 ID", "task": "本次任务", "path": "工作目录绝对路径", "model": "本次主模型 · 实例/模型键", "seed": "一件种子 · 本地文件绝对路径"}[p.field]
		line := coreAnswerEditorText(*p.editor, m.width)
		if starSensitive(p.editor.text) {
			line = "疑似凭据，内容已隐藏"
		}
		rows, focus, hints = []string{line}, 0, "Enter 保留 · Esc 取消 · Ctrl+U 清空"
		if p.field == "task" {
			hints = "Enter 保留 · Ctrl+J 换行 · Esc 取消"
		}
	}
	wrap := func(s string) []string { return strings.Split(ansi.Hardwrap(starText(s), m.width, true), "\n") }
	var bottom []string
	if note != "" {
		text := wrap(note)
		bottom = append(bottom, text[:min(len(text), max(1, m.height/4))]...)
		if len(text) > len(bottom) {
			rows = append(rows, "完整提示 · "+note)
		}
	}
	help := wrap(hints)
	bottom = append(bottom, help[:min(len(help), max(1, m.height/4))]...)
	bottom = bottom[:min(len(bottom), max(0, m.height-2))]
	top := []string{m.panelTitle(ansi.Truncate(starText("2 星链 · "+title), m.width, "…"))}
	if m.height < 2 {
		top = nil
	}
	n := max(1, m.height-len(top)-len(bottom))
	var body []string
	at := 0
	for i, row := range rows {
		if i == focus {
			at = len(body)
			row = "> " + row
		}
		for _, line := range wrap(row) {
			body = append(body, m.connectRow(ansi.Truncate(line, m.width, ""), i == focus))
		}
	}
	base := max(0, min(at-n/3, len(body)-n))
	offset := max(0, min(base+p.scroll, len(body)-n))
	p.scroll = offset - base
	lines := append(top, body[offset:min(offset+n, len(body))]...)
	for len(lines) < n+len(top) {
		lines = append(lines, "")
	}
	for _, line := range bottom {
		lines = append(lines, accent.Render(ansi.Truncate(line, m.width, "")))
	}
	return strings.Join(lines, "\n")
}

func chainIdentity(dir chainDirectory, ref workflow.Ref) []string {
	return []string{"工作目录 " + dir.path + " " + dir.branch, starScope(ref.Scope) + " / " + ref.WorkflowID, "版本 " + ref.Revision}
}

func chainRequestLines(w *chainWrite, armed bool) []string {
	key := w.key()
	status := "结果未知 · 锁定原请求，R 只查回执"
	if w.busy {
		status = "原请求进行中，不能重复提交"
	} else if armed {
		status = "仅在已逐笔核实实际结果后按 Enter 解锁。不会重发。"
	}
	return []string{status, "原实例 " + key.OriginInstance, "方法 " + key.Method, "请求 " + key.RequestID}
}

func (p *starChain) lines() (title string, rows []string, focus int, hints string) {
	hints, focus = "↑↓ 滚动 · ? 帮助 · Esc 返回", -1
	switch p.page {
	case "list":
		title = starScope(p.scope)
		if p.archived {
			title += " · 归档"
		}
		if p.filter != "" {
			title += " · /" + p.filter
		}
		hints = "P 预设 · W 目录 · N 空白 · G 基础 · ? 帮助 · Tab 来源 · Enter 准备 · D 详情 · E 编辑 · / 搜索"
		rows = []string{"1 任务 · 3 角色 · W " + p.dir.label + " " + p.dir.path + " " + p.dir.branch}
		if len(p.launches) > 0 {
			rows = append(rows, fmt.Sprintf("U 启动回执 %d", len(p.launches)))
		}
		if p.batch != nil {
			rows = append(rows, "B 创建记录 · "+p.batch.graph.Workflow.DisplayName)
		}
		if p.graph != nil && p.graph.locked() {
			rows = append(rows, "E 图写入待核实，不能重复提交")
		}
		if len(p.shown) == 0 {
			rows = append(rows, "暂无匹配的星链，按 P 看预设或 R 重读")
			break
		}
		focus = len(rows) + p.listFocus
		for _, r := range p.shown {
			label := starScope(r.Scope) + " · " + r.DisplayName + " / " + r.WorkflowID
			extra := starLayers(localipc.ProfileSummary{Shadows: r.Shadows, ShadowedBy: r.ShadowedBy})
			if extra != "" {
				label += " · " + extra
			}
			if r.State == workflow.Archived {
				label += " · 已归档"
			}
			if r.Diagnostic != nil {
				label += " · " + graphIssue(r.Diagnostic)
			}
			rows = append(rows, label)
		}
	case "detail":
		title, hints = "来源和版本", "E 编辑原层 · Enter 核对生效版 · ↑↓ 滚动"
		rows = chainIdentity(p.dir, chainRef(p.detail))
		if d := p.detail.Diagnostic; d != nil {
			rows = append(rows, graphIssue(d))
		}
		if tag := p.detail.Workflow.WorkflowPreset; tag != "" {
			rows = append(rows, "预设来源 "+tag)
		}
		rows = append(rows, graphDescription(p.detail.Workflow)...)
	case "dirs":
		title, focus, hints = "工作目录", p.focus, "Enter 选择 · + 输入路径 · Esc 返回"
		for _, d := range p.dirs {
			label := d.label
			if d.cleaned {
				label += "（已清理）"
			} else if d.global && d.info == nil {
				label += "（需确认创建）"
			}
			rows = append(rows, label+" "+d.branch+" · "+d.path)
		}
	case "createDir":
		title = "创建并使用全局工作目录"
		rows = []string{p.dirs[p.focus].path, "仅创建目录，不初始化 Git，不启动任务。"}
		hints = chainConfirmHint(p.armed)
	case "presets":
		title, focus, hints = "六套预设", p.focus, "Enter 查找匹配 · W 工作目录 · Esc 返回"
		for _, t := range chainPresets {
			rows = append(rows, t.name+" · "+t.purpose)
		}
		rows = append(rows, "浏览不会写入或调用模型。")
	case "matches":
		title, hints = p.preset.name, "Enter 使用所选项 · N 另建 · Esc 返回"
		rows = []string{p.preset.purpose, "工作目录 " + p.dir.path}
		focus = len(rows) + p.focus
		for _, v := range p.matches {
			rows = append(rows, "直接使用 · "+starScope(v.Scope)+" / "+v.Workflow.WorkflowID+" · "+v.Revision)
		}
		rows = append(rows, "另建副本 · 核对保存层与角色")
	case "propose", "create", "batch":
		b := p.proposal
		title, hints = "核对预设", "S 只创建 · T 任务 · Enter 创建并运行 · Tab 保存层 · ↑↓ 滚动"
		if p.page == "create" {
			title, hints = "确认只创建星链", chainConfirmHint(p.armed)
			if b.run {
				title = "确认创建并进入启动核对"
			}
		}
		if p.page == "batch" {
			b = p.batch
			title, hints = "逐步核实", "→ Enter 核实后补缺 · X 放弃余项 · W 目录"
			if b.pending != nil {
				hints = "R 只查回执 · V 已人工核实 · Esc 收起"
				rows = chainRequestLines(b.pending, p.armed)
			} else if b.complete {
				hints = "O 准备任务 · Esc 返回"
			} else if b.graphSaved {
				hints = "R 回读 · X 放弃余项 · Esc 返回"
			}
		}
		rows = append(rows, b.lines()...)
		if p.page != "batch" && p.draft.task != "" {
			rows = append(rows, "本次任务 "+p.draft.task)
		}
	case "prepare", "confirm":
		title, hints = "准备任务", "T 任务 · M 模型 · R 预检 · Enter 核对 · ? 帮助"
		rows, focus = p.startLines()
		if p.seedPort().PortID != "" {
			hints = "A 种子 · X 移除 · " + hints
		}
		if p.page == "confirm" {
			title, hints, focus = "核对并启动", chainConfirmHint(p.armed), -1
			if p.report.PermissionPlan.RequiresConfirmation {
				title = "允许新增权限并启动"
			}
		}
	case "models":
		title, hints, focus = "本次主模型", "Enter 选择 · I 输入完整引用 · Esc 返回", p.focus
		for _, model := range p.models {
			rows = append(rows, cmp.Or(model, "撤销指定 · 沿用图或自动分配"))
		}
	case "receipt":
		l := p.launches[p.focus]
		title = fmt.Sprintf("启动回执 %d/%d", p.focus+1, len(p.launches))
		hints = "R 核实 · V 已人工核实 · Tab 切换 · Esc 收起"
		if l.started.TreeID == "" {
			rows = chainRequestLines(l.write, p.armed)
			if l.write.step != "" {
				rows = append(rows, l.write.step)
			}
			if l.write.media != nil {
				rows = append(rows, "仅核实本步上传，不自动续传或启动。")
			}
		} else {
			rows = []string{"已启动 · 仅跟随原树，不会重发", "树 " + l.started.TreeID, "首轮 " + l.started.RunID}
			hints = "O 打开原树 · N 新任务 · Tab 切换 · Esc 返回"
		}
		rows = append(rows, chainIdentity(chainDirectory{path: l.target.workspace}, l.target.ref)...)
	}
	return
}

func chainConfirmHint(armed bool) string {
	if armed {
		return "Enter 确认 · ← 撤销确认 · Esc 取消"
	}
	return "→ 准备确认 · ↑↓ 核对 · Esc 取消"
}

func (b *chainBatch) lines() []string {
	rows := chainIdentity(b.dir, chainRef(b.graph))
	if b.graph.Scope == "project" {
		rows = append(rows, "项目模板可能随 Git 分享，勿填凭据。")
	}
	rows = append(rows, "新角色将启用，也可供其他任务使用。仅创建不会启动模型，运行和自动选模可能额外计费。")
	if b.rejected != "" {
		rows = append(rows, "上一步被拒绝或未提交 · "+b.rejected)
	}
	status := func(i int, reuse, saved, verified bool) string {
		if b.pending != nil && b.index == i {
			return "待核实"
		}
		if b.rejected != "" && b.index == i {
			return "已拒绝或未提交"
		}
		if reuse {
			if verified {
				return "已核实复用"
			}
			return "复用"
		}
		if verified {
			return "已创建并核实"
		}
		if saved {
			return "已创建，待回读"
		}
		return "未提交"
	}
	for i, s := range b.roles {
		rows = append(rows, status(i, s.reuse, s.saved, s.verified)+" · "+s.ref.ProfileID+" · "+starScope(s.ref.Scope))
	}
	rows = append(rows, status(len(b.roles), false, b.graphSaved, b.complete)+" · 星链 "+b.graph.Workflow.WorkflowID)
	rows = append(rows, graphDescription(b.graph.Workflow)...)
	for _, s := range b.roles {
		rows = append(rows, starProfileDescription(s.profile, s.ref.Scope, s.ref.Revision)...)
	}
	return rows
}

func chainIntentLabel(intent string) string {
	return map[string]string{"": "沿用角色", localipc.WorkflowStrictReadOnly: "严格只读", localipc.WorkflowPreferReadOnly: "只读优先", localipc.WorkflowExecute: "正常执行"}[intent]
}

func chainGrants(keys []string) string {
	names := map[string]string{"task": "分派子任务", "shell": "执行命令", "mcp": "调用 MCP", "file_write": "写文件"}
	var out []string
	for _, k := range keys {
		out = append(out, names[k])
	}
	return cmp.Or(strings.Join(out, "、"), "无")
}

func (p *starChain) startLines() ([]string, int) {
	d, g, plan := p.draft, p.detail.Workflow, p.report.PermissionPlan
	rows := []string{g.DisplayName + " · W " + p.dir.path + " " + p.dir.branch,
		"T 本次任务 · " + cmp.Or(d.task, "待填写"), "M 本次主模型 · " + cmp.Or(d.model, p.roles()[0].Model, "沿用角色或自动分配") + " · 沿用模型强度",
		"S 行星简报与文本产物共享 " + starOn(d.share) + " · V 严格验收 " + starOn(d.strict)}
	if d.strict {
		rows = append(rows, "证据不足时需补证或明确接受缺口。")
	}
	rows = append(rows, "运行按用量计费，多候选自动选模可能另计费用。", "严格只读由后端强制。只读优先在 Codex、Claude Code 上仅靠指令，仍可能写文件、执行命令或调用 MCP。", "Native 恒星不能直接写入，官方恒星可能直接写入。Shell 也能修改文件。")
	rows = append(rows, p.mediaLines()...)
	rows = append(rows, "Tab 切节点 · ←→ 更改本次权限 · R 重新预检")
	focus := -1
	if p.selection >= 0 {
		focus = len(rows) + p.selection
	}
	for _, n := range p.roles() {
		rows = append(rows, starsKind(n.Kind)+" "+n.NodeID+" / "+n.ProfileRef.ProfileID+" · "+chainIntentLabel(d.intents[n.NodeID]))
	}
	if p.report.Ref.Valid() {
		basis := "新会话预览"
		if p.report.Basis == "running" {
			basis = "已加载配置"
		}
		rows = append(rows, "逐节点预检 · "+basis)
		for _, r := range p.report.Nodes {
			rows = append(rows, chainPreflightLine(r))
			if b := r.Budget; b != nil {
				rows = append(rows, fmt.Sprintf("预选上下文 %d (%s) · 单次输出 %d (%s) %s", b.ContextWindow, b.ContextSource, b.MaxTokens, b.OutputSource, b.ClippedBy))
			}
		}
	} else {
		rows = append(rows, "尚未核准本次方案，按 R 预检。")
	}
	if plan != nil {
		if plan.RequiresConfirmation {
			rows = append(rows, "须确认以下逐节点新增权限")
		}
		for _, v := range plan.Nodes {
			n := g.Nodes[graphNodeIndex(g, v.NodeID)]
			rows = append(rows, n.NodeID+" · "+v.Driver+" / "+v.Model+" · "+v.Mode+" · 实际 "+chainGrants(v.Permissions)+" · 新增 "+chainGrants(v.AddedPermissions))
			if v.ReadOnly == "instruction" {
				rows = append(rows, "仅靠指令只读 · "+n.NodeID+" 仍可能直接写入")
			}
			if d.share {
				owner := starScope(n.ProfileRef.Scope) + "/" + n.ProfileRef.ProfileID + " · " + v.Model
				if n.Kind == workflow.Star {
					rows = append(rows, "接收恒星 "+n.NodeID+" · "+owner)
				} else {
					var ports []string
					for _, port := range n.Outputs {
						if port.Modality == agentprofile.Text {
							ports = append(ports, port.PortID+" ["+port.TypeID+"]")
						}
					}
					rows = append(rows, "发送行星 "+n.NodeID+" · "+owner+" · 简报及文本端口 "+cmp.Or(strings.Join(ports, "、"), "无"))
				}
			}
		}
		if d.share {
			rows = append(rows, "仅共享行星简报和文本产物，不共享图片或视频。共享范围 "+plan.ShareScope)
		}
		rows = append(rows, "权限方案 "+plan.Digest)
	}
	rows = append(rows, chainIdentity(p.dir, chainRef(p.detail))...)
	rows = append(rows, graphDescription(g)...)
	return rows, focus
}

func chainPreflightLine(n localipc.WorkflowNodePreflight) string {
	label := map[string]string{"allowed": "通过", "blocked": "阻断", "conditional": "有条件"}[n.State]
	reason := map[string]string{"supported": "支持", "human_approval_required": "需要人工审批", "parent_call_required": "需实际父调用",
		"worktree_check_required": "执行时核实工作树", "parent_permission_narrowed": "父级收窄了权限", "parent_delegation_blocked": "恒星无法分派",
		"profile_conflict": "角色版本失效", "star_task_missing": "恒星缺少分派权", "task_disabled": "未启用任务分派", "host_tasks_unsupported": "后端不支持分派",
		"strict_plan_unsupported": "无法强制只读", "permission_unsupported": "不支持所需权限", "modality_unsupported": "不支持所需模态",
		"model_unavailable": "模型不可用", "approval_unavailable": "无法提供审批", "tree_depth_limit": "超过任务深度", "tree_node_limit": "超过节点上限",
		"credential_unavailable": "凭据不可用", "config_error": "配置不可用"}[n.Reason]
	return label + " · " + n.NodeID + " " + n.Driver + " · " + cmp.Or(reason, n.Reason)
}
