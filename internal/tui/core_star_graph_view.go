package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func graphNodeText(w workflow.WorkflowV1, n workflow.Node, details bool) string {
	kind := map[workflow.Kind]string{workflow.Star: "恒星", workflow.Planet: "行星", workflow.HumanGate: "人工门"}[n.Kind]
	text := kind + " " + n.NodeID
	if slices.Contains(w.TerminalIDs, n.NodeID) {
		text += " [终点]"
	}
	if n.Required != nil && !*n.Required {
		text += " [可选]"
	}
	if r := n.ProfileRef; r != nil {
		text += " · " + string(r.Scope) + "/" + r.ProfileID
		if details {
			text += " @" + r.Revision
		}
	} else if n.Kind != workflow.HumanGate {
		text += " · R 未绑定"
	}
	if n.Model != "" {
		text += " · 模型 " + n.Model
	}
	if details {
		if n.Kind == workflow.Planet {
			retry := w.Limits.DefaultNodeRetries
			if n.MaxRetries != nil {
				retry = *n.MaxRetries
			}
			text += " · 重试 " + strconv.Itoa(retry)
		}
		if n.Layout != nil {
			text += fmt.Sprintf(" · (%d,%d)", n.Layout.X, n.Layout.Y)
		}
		for i, ports := range [][]workflow.Port{n.Inputs, n.Outputs} {
			for _, port := range ports {
				text += " · " + []string{"入 ", "出 "}[i] + graphPortText(port)
			}
		}
	}
	return text
}

func graphPortText(port workflow.Port) string {
	return port.PortID + " [" + port.TypeID + " / " + port.Modality + "]"
}

func graphEdgeText(e workflow.Edge) string {
	kind := map[string]string{workflow.Delegate: "委派", workflow.Precedes: "前序", workflow.Artifact: "产物", workflow.Rework: "返工"}[e.Kind]
	from, to := e.From, e.To
	if e.Kind == workflow.Artifact {
		from += "." + e.OutputPort
		to += "." + e.InputPort
	}
	if e.Kind == workflow.Rework {
		kind += fmt.Sprintf(" ×%d", e.MaxReworks)
	}
	return kind + " " + from + " -> " + to + " · " + e.EdgeID
}

func graphDescription(w workflow.WorkflowV1) []string {
	rows := []string{w.DisplayName + " · " + w.WorkflowID + " · " + string(w.State),
		fmt.Sprintf("默认重试 %d · 每边返工 %d · 总尝试 %d", w.Limits.DefaultNodeRetries, w.Limits.MaxReworksPerEdge, w.Limits.MaxTotalAttempts)}
	for _, n := range w.Nodes {
		rows = append(rows, graphNodeText(w, n, true))
	}
	for _, e := range w.Edges {
		rows = append(rows, graphEdgeText(e))
	}
	for _, id := range w.TerminalIDs {
		rows = append(rows, "终点 "+id)
	}
	return rows
}

func (p *starGraph) targetLines() []string {
	return []string{"工作区 " + cmp.Or(p.workspace, "未指定"), "原层 " + string(p.scope) + " · " + p.graph.WorkflowID, "基准 " + p.expected()}
}

func (p *starGraph) reviewRows() []string {
	w := p.graph
	switch p.confirm {
	case "discard":
		return []string{"放弃未保存的草稿并返回目录？", "已保存模板和既有实例不变。"}
	case "remove":
		if p.page == "ports" {
			n := w.Nodes[p.cursor]
			port, _ := graphPort(n, p.focus)
			return []string{"移除端口及关联连线？", n.NodeID + " · " + graphPortText(port)}
		}
		return []string{"移除所选项？节点的关联连线和终点也会移除。", p.rootRows()[p.cursor], "Ctrl+Z 可撤销草稿修改"}
	}
	title := "保存草稿到原层"
	switch {
	case p.confirm == localipc.WorkflowDelete:
		title = "永久删除该层模板，无法撤销"
	case p.confirm == localipc.WorkflowArchive:
		title = "归档该层模板"
	case w.State == workflow.Archived:
		title = "恢复并保存为活动模板"
		w.State = workflow.Active
	case p.base == nil:
		title = "新建并启用模板"
	}
	rows := append([]string{title}, p.targetLines()...)
	rows = append(rows, "可能遮蔽或重新启用同 ID 下层模板。既有实例使用冻结副本。")
	if p.scope == "project" {
		rows = append(rows, "项目模板可随 Git 分享，请勿填写凭据或本机路径。")
	}
	return append(rows, graphDescription(w)...)
}

func (p *starGraph) rootRows() []string {
	w := p.graph
	var rows []string
	for i, n := range w.Nodes {
		rows = append(rows, graphNodeText(w, n, i == p.cursor))
	}
	for _, e := range w.Edges {
		rows = append(rows, graphEdgeText(e))
	}
	for _, id := range w.TerminalIDs {
		rows = append(rows, "终点 "+id)
	}
	if len(rows) == 0 {
		rows = append(rows, "空白星链 · + 添加节点，G 设置名称和预算")
	}
	return rows
}

func (p *starGraph) rows(width int) (title string, rows []string, focus int, hint string) {
	focus = -1
	switch {
	case p.locked():
		key := p.edit.Key()
		rows = append(p.targetLines(), key.Method, "原实例 "+key.OriginInstance, "原请求 "+key.RequestID)
		if p.confirm == "verify" {
			hint = "→ 准备确认 · Esc 取消"
			if p.armed {
				hint = "Enter 解除此笔锁定 · ← 撤回 · Esc 取消"
			}
			return "已人工核对这笔写入的实际结果？", append(rows, "只解除该笔锁定，不标记成功，不会重发或替换草稿。"), -1, hint
		}
		return "写入待核实", rows, -1, "Enter 查原回执 · V 人工核实 · PgDn 翻页 · Esc 保留"
	case p.confirm != "":
		hint = "右键准备确认 · 上下滚动 · Esc 取消"
		if p.armed {
			hint = "Enter 确认 · 左键取消确认 · Esc 返回"
		}
		return "核对操作", p.reviewRows(), -1, hint
	case p.form != nil:
		f := p.form
		for i, field := range f.fields {
			value := field.value
			if len(field.options) > 0 {
				value = "< " + value + " >"
			}
			if f.editor != nil && i == f.at {
				value = "〔疑似凭据，已隐藏〕"
				if !starSensitive(f.editor.text) {
					value = coreAnswerEditorText(*f.editor, max(5, width-2))
				}
			}
			rows = append(rows, field.label+"  "+value)
		}
		rows = append(rows, "应用到草稿")
		hint = "Enter 编辑 · 左右切换 · Ctrl+S 应用 · Esc 取消"
		if f.editor != nil {
			hint = "Enter 完成 · Ctrl+U 清空 · Esc 取消"
		}
		return f.kind, rows, f.at, hint
	}
	switch p.page {
	case "help":
		return "星链编辑 · 键盘", []string{
			"上下 / Tab 选行 · Home / End 首尾 · PgUp / PgDn 翻页",
			"Ctrl + 上下逐行滚动，查看完整字段和诊断",
			"G 或 F2 名称、ID、新图保存层与预算",
			"+ 节点 · E 属性与布局 · M 指定模型或继承",
			"Alt + 方向键移动节点 · 也可在 E 中直接填写坐标",
			"star 恒星 · planet 行星 · human_gate 人工门",
			"R 选角 · C 复制后改绑 · E 编辑共享角色 · N 新建",
			"P 端口 · + 添加 · E 修改 · Delete 移除",
			"L 连线 · 摘要委派同时补委派与文本摘要端口",
			"delegate 委派 · precedes 前序 · artifact 产物 · rework 返工",
			"T 切换终点 · Delete 删除选中项 · Ctrl+Z 撤销",
			"V 校验并定位 · F5 核对原层和当前生效版",
			"表单中 Enter 编辑或完成，左右切换，Ctrl+S 应用到草稿",
			"主列表 Ctrl+S 保存 · A 归档或恢复 · D 永久删除",
			"先按右方向键再回车确认。仅保存模板，不启动任务。",
			"结果未知时 Ctrl+R 仅查询原回执。Esc 关闭并保留请求。",
		}, -1, "上下滚动 · Esc 返回"
	case "versions":
		return "原层与生效版", p.details, -1, "上下滚动 · Esc 返回草稿"
	case "ports":
		n := p.graph.Nodes[p.cursor]
		for _, v := range n.Inputs {
			rows = append(rows, "输入 "+graphPortText(v))
		}
		for _, v := range n.Outputs {
			rows = append(rows, "输出 "+graphPortText(v))
		}
		if len(rows) == 0 {
			rows = append(rows, "暂无端口 · + 添加")
		}
		return "端口 · " + n.NodeID, rows, p.focus, "+ 添加 · E 编辑 · Delete 移除 · Esc 返回"
	case "roles":
		for i, r := range p.roles {
			text := r.DisplayName + " · " + string(r.Scope) + "/" + r.ProfileID
			if i == p.focus {
				text += " @" + r.Revision
			}
			rows = append(rows, text)
		}
		if len(rows) == 0 {
			rows = append(rows, "无匹配的活动角色 · N 新建")
		}
		return "角色 · " + p.graph.Nodes[p.cursor].NodeID, rows, p.focus, "Enter 绑定 · C 复制 · E 改共享 · N 新建 · Esc 返回"
	case "models":
		rows = slices.Clone(p.models)
		rows[0] = "继承角色模型"
		return "节点模型", rows, p.focus, "Enter 应用 · Esc 返回 · E 可手填完整引用"
	}
	state := "已保存"
	if p.dirty() {
		state = "草稿"
	}
	if p.graph.State == workflow.Archived {
		state += " · 归档"
	}
	if p.conflict {
		state = "版本冲突"
	}
	title = state + " · " + string(p.scope) + " · " + p.graph.DisplayName
	hint = "? 帮助 · G 设置 · + 节点 · E 编辑 · L 连线 · R 角色 · P 端口 · T 终点 · V 校验 · Ctrl+S 保存"
	if width < 60 {
		hint = "? 帮助 · + 节点 · Ctrl+S 保存 · Esc 返回"
	}
	return title, p.rootRows(), p.cursor, hint
}

// Rows are wrapped before cropping. PgUp/PgDn also expose long identifiers,
// version hashes and review details on monochrome and narrow terminals.
func (p *starGraph) view(m *coreModel, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	if !p.current(m) || !m.client.Negotiated().Allows(localipc.WorkflowGet) {
		return ansi.Truncate("连接或权限已变 · Esc 返回", width, "")
	}
	title, rows, focus, hint := p.rows(width)
	if p.job != nil {
		title = m.waitMark() + " 正在" + p.job.name
		hint = "Esc 返回"
	}
	wrap := func(s string) []string { return strings.Split(ansi.Hardwrap(starText(s), width, true), "\n") }
	top := []string{m.panelTitle(ansi.Truncate(starText(title), width, "…"))}
	var bottom []string
	if p.notice != "" {
		lines := wrap(p.notice)
		bottom = append(bottom, lines[:min(len(lines), max(1, height/3))]...)
		if len(bottom) < len(lines) {
			rows = append(slices.Clone(rows), "完整提示 · "+p.notice)
		}
	}
	lines := wrap(hint)
	bottom = append(bottom, lines[:min(len(lines), max(1, height/4))]...)
	bottom = bottom[:min(len(bottom), max(0, height-2))]
	space := max(1, height-len(top)-len(bottom))
	var preview []string
	if !m.motion.plain && width >= 100 && p.page == "" && p.form == nil && p.confirm == "" && !p.locked() && p.job == nil {
		preview = p.diagram(width/2-3, space)
		if preview != nil {
			width -= width / 2
			for i := range p.graph.Nodes {
				rows[i] = fmt.Sprintf("%02d %s", i+1, rows[i])
			}
		}
	}
	var body []string
	start := 0
	for i, row := range rows {
		if i == focus {
			start = len(body)
			row = "> " + row
		}
		for _, line := range wrap(row) {
			body = append(body, m.connectRow(ansi.Truncate(line, width, ""), i == focus))
		}
		if i == focus && p.form != nil && p.form.editor != nil {
			start = len(body) - 1
		}
	}
	offset := max(0, min(start-space/3, max(0, len(body)-space)))
	offset = max(0, min(offset+p.scroll, max(0, len(body)-space)))
	body = body[offset:min(len(body), offset+space)]
	for i, line := range preview {
		if i == len(body) {
			body = append(body, "")
		}
		body[i] += strings.Repeat(" ", width-ansi.StringWidth(body[i])) + " │ " + line
	}
	if height == 1 {
		top = nil
	}
	out := append(top, body...)
	out = append(out, bottom...)
	text := strings.Join(out, "\n")
	if m.motion.plain {
		text = ansi.Strip(text)
	}
	return text
}
