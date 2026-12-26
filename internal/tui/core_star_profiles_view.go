package tui

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Check the whole field before shortening it for the terminal. Do not inspect
// local credentials or include server diagnostics in the profile UI.
var starSecret = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9_]{8,}|github_pat_\w+|AKIA[A-Z0-9]{16}|AIza[\w-]{35}|xox[baprs]-[\w-]+|Bearer\s+\S+|(?:authorization|cookie|password|api[_-]?key|(?:access|refresh|auth|api)[_-]?token|client[_-]?secret)["']?\s*[:=]\s*\S)|-----BEGIN (?:[A-Z0-9-]+ )*PRIVATE KEY|data:(?:image|audio|video)/[^,\s]+,`)

func starSensitive(s string) bool { return starSecret.MatchString(s) }
func starUnsafe(s string, multiline bool) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t')) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	})
}
func starText(s string) string {
	line := connectTextLine(s)
	if starSensitive(s) || s != line && starSensitive(line) {
		return "〔疑似凭据，已隐藏〕"
	}
	return line
}

func starProfileReadable(v agentprofile.ProfileV1) bool {
	if starSensitive(v.InitialPrompt) || starUnsafe(v.InitialPrompt, true) {
		return false
	}
	fields := []string{v.ProfileID, v.DisplayName, v.Role}
	for _, b := range v.Bindings() {
		fields = append(fields, b.Driver, b.Model, b.Effort)
	}
	for _, s := range fields {
		if starSensitive(s) || starUnsafe(s, false) {
			return false
		}
	}
	return true
}
func starScope(s driver.Scope) string {
	switch s {
	case driver.ProjectScope:
		return "项目"
	case driver.WorkspaceScope:
		return "工作区"
	case driver.GlobalScope:
		return "全局"
	}
	return "当前生效"
}
func starKind(k agentprofile.Kind) string {
	switch k {
	case agentprofile.Star:
		return "恒星"
	case agentprofile.Planet:
		return "行星"
	}
	return "全部角色"
}
func starState(s agentprofile.State) string {
	switch s {
	case agentprofile.Active:
		return "启用"
	case agentprofile.Archived:
		return "归档"
	}
	return "全部状态"
}
func starWorktree(w agentprofile.Worktree) string {
	if w == agentprofile.Isolated {
		return "独立检出"
	}
	return "继承目录"
}
func starOn(on bool) string {
	if on {
		return "[✓] 开"
	}
	return "[ ] 关"
}
func starLayers(row localipc.ProfileSummary) string {
	if row.ShadowedBy != "" {
		return "被" + starScope(row.ShadowedBy) + "遮蔽"
	}
	if len(row.Shadows) == 0 {
		return ""
	}
	var names []string
	for _, lower := range row.Shadows {
		names = append(names, starScope(lower))
	}
	return "遮蔽" + strings.Join(names, "、")
}

func (m *coreModel) starProfilePage() int { return max(1, m.height-4) }

func (m *coreModel) starProfilesView() tea.View {
	p := m.starProfiles.panel
	title, summary, note, hint := "群星 · 3 角色", p.workspace, p.note, "↑↓ 滚动  ? 帮助  Esc 返回"
	if p.picker {
		title = "首轮 · 选择恒星"
	} else if p.page == "list" && m.stars.open {
		title = "群星 · 3 角色   1 任务   2 星链   F4 返回 Agent"
	}
	var body []string
	page := m.starProfilePage()
	switch {
	case !p.current(m):
		title, summary, note, hint = "角色", "目标或授权已变更", "", "Esc 关闭后重新打开"
		body = coreWrappedLines("旧资料已隐藏。未核实的原请求仍锁定。", m.width)
	case p.job != nil:
		summary, hint = m.waitMark()+" "+p.job.name, "Esc 关闭"
		body = []string{}
		if p.page == "form" || p.page == "detail" {
			hint = "Esc 取消读取"
		}
		if m.starProfiles.pending != nil {
			body = coreWrappedLines("请求已锁定，关闭后请核实原回执。", m.width)
		}
	case p.help:
		summary, note, hint = "键盘操作", "", "↑↓ 滚动  Esc 返回"
	case p.editor != nil:
		summary = "编辑 · " + p.field
		hint = "Enter 确定  Ctrl+U 清空  Esc 取消"
		if p.field == "prompt" {
			hint = "Ctrl+J 换行  Enter 确定  Ctrl+U 清空  Esc 取消"
		}
		line := "〔疑似凭据，已隐藏〕"
		if !starSensitive(p.editor.text) {
			line = handoffEditorText(*p.editor, m.width)
		}
		body = []string{starText(line)}
		if p.field == "role" {
			body = append(body, coreWrappedLines("请使用 general、explore、行星 web 或已登记的职责。", m.width)...)
		}
		if p.field == "effort" {
			body = append(body, coreWrappedLines("留空继承。填写后端支持的推理强度。", m.width)...)
		}
	case p.page == "list":
		summary = fmt.Sprintf("%s · %s · %s · %d 项", starScope(p.scope), starKind(p.kind), starState(p.state), len(p.rows))
		if p.origin != "" {
			summary = "来源 " + p.origin + " · " + summary
		}
		if p.filter != "" {
			summary = "/ " + p.filter + " · " + summary
		}
		hint = "? 帮助  Tab 分层  / 搜索  Enter 详情  N 新建  P 预设  U 用量  R 刷新  Esc 返回"
		if p.picker {
			hint = "? 帮助  Enter 详情  X 清除  / 搜索  R 刷新  Esc 返回"
		}
		if !p.canManage(m, localipc.ProfileSave) && !p.picker {
			note = cmp.Or(note, "只读 · 可浏览与预检，管理需要持久 Core")
		}
		body = m.starProfileChoices(len(p.rows), p.listFocus, func(i int) string {
			r := p.rows[i]
			name := r.DisplayName
			if name != r.ProfileID {
				name += " / " + r.ProfileID
			}
			if r.State == agentprofile.Archived {
				name = "[归档] " + name
			}
			if r.ShadowedBy != "" {
				name = "[被遮蔽] " + name
			}
			return starKind(r.Kind) + " · " + starScope(r.Scope) + "  " + name + "  " + starLayers(r)
		})
		if len(p.rows) == 0 {
			body = coreWrappedLines("当前条件下没有角色。按 / 调整搜索或按 ? 查看操作。", m.width)
		}
		if p.picker && m.selections[""].profile != nil {
			note = cmp.Or(note, "X 清除 · "+m.selections[""].profile.label(m))
		}
	case p.page == "presets":
		summary, hint = "内置预设 · 只创建草稿", "Enter 查看同名或起草  Esc 返回"
		body = m.starProfileChoices(len(starProfilePresets), p.focus, func(i int) string {
			s := starProfilePresets[i]
			state := "默认关闭"
			if s.existing(p.all) >= 0 {
				state = "同名已存在"
			}
			return starKind(s.kind) + " · " + s.names[0] + " · " + state
		})
		note = starProfilePresets[p.focus].prompts[0]
	case p.page == "roles":
		summary, hint = "内置与已登记职责", "Enter 选用  Esc 返回"
		body = m.starProfileChoices(len(p.form.roles), p.focus, func(i int) string { return p.form.roles[i] })
	case p.page == "models":
		summary, hint = "已保存的模型 · ↑↓ 选择", "Enter 选用  Esc 返回"
		body = m.starProfileChoices(len(p.form.models), p.focus, func(i int) string {
			item := p.form.models[i]
			return item.Driver + " · " + cmp.Or(item.Model, item.ProviderID+"/手填") + " " + item.Name
		})
	case p.page == "form":
		rows := p.form.rows()
		summary = fmt.Sprintf("角色草稿 · %s · %d/%d", starScope(p.form.scope), p.focus+1, len(rows))
		if p.form.conflict {
			summary = "冲突 · R 对照原目标 · " + summary
		}
		body = m.starProfileChoices(len(rows), p.focus, func(i int) string { return rows[i].label + "  " + rows[i].value })
		hint = "S 核对  ? 帮助  Enter 编辑  ←→ 切换  Esc 放弃"
		if p.form.conflict {
			hint = "R 对照  S 核对  ? 帮助  Esc 放弃"
		}
		if rows[p.focus].index >= 0 && rows[p.focus].key != "in" && rows[p.focus].key != "out" {
			note = cmp.Or(note, "模型按空格选目录 · + 添加 · - 移除 · [ ] 排序")
		}
		if rows[p.focus].key == "role" {
			note = cmp.Or(note, "空格选已登记职责 · Enter 手填 · ←→ 内置职责")
		}
	case p.page == "detail":
		if p.picker {
			hint = "S 选用  ↑↓ 滚动  R 预检  Esc 返回"
		} else if p.canManage(m, localipc.ProfileSave) {
			hint = "? 帮助  E 编辑  C 复制  A 归档/恢复  D 删除  R 预检  Esc 返回"
		}
		if p.checkNote != "" {
			note = cmp.Or(note, p.checkNote)
		}
	case p.page == "review" || p.page == "manual":
		hint = "→ 准备确认  ↑↓ 滚动  Esc 返回"
		if p.armed {
			hint = "Enter 确认  ← 取消确认  Esc 返回"
		}
		summary = "请核对原项目、目标与影响"
	case p.page == "receipt":
		summary, hint = "原请求仍锁定", "R 核实原回执  V 人工核实  Esc 关闭"
	case p.page == "compare":
		summary, hint = "版本冲突 · 对照原目标", "↑↓ 滚动  Esc 保留原稿"
		if p.form.base != localipc.ProfileAbsent && p.form.latest.Profile.State == p.form.baseState {
			hint = "B 改用新基准  Esc 保留原稿"
		}
	case p.page == "usage":
		summary = "角色用量 · 全部项目"
		if p.usage.Partial {
			summary = "部分记录 · " + summary
		}
	case p.page == "saved", p.page == "stop":
		summary, note, hint = "操作结果", "", "↑↓ 滚动  Esc 返回"
		if p.picker && m.selections[""].profile != nil && !m.starStartPending() {
			hint = "X 清除恒星  ↑↓ 滚动  Esc 返回"
		}
	}
	if body == nil {
		lines := m.starProfileLines(p)
		start := min(p.scroll, max(0, len(lines)-page))
		body = lines[start:min(len(lines), start+page)]
		if len(lines) > page {
			title += fmt.Sprintf(" · %d–%d/%d", start+1, start+len(body), len(lines))
		}
	}
	clip := func(s string) string { return ansi.Truncate(starText(s), m.width, "…") }
	lines := []string{m.panelTitle(clip(title)), clip(summary)}
	for len(body) < page {
		body = append(body, "")
	}
	lines = append(lines, body...)
	lines = append(lines, caution.Render(clip(note)), accent.Render(clip(hint)))
	content := strings.Join(lines[:min(m.height, len(lines))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.KeyboardEnhancements.ReportEventTypes = true
	return view
}

func (m *coreModel) starProfileChoices(n, focus int, label func(int) string) []string {
	page := m.starProfilePage()
	start := min(max(0, focus-page/2), max(0, n-page))
	lines := make([]string, 0, min(n, page))
	for i := start; i < min(n, start+page); i++ {
		prefix := "  "
		if i == focus {
			prefix = "› "
		}
		text := prefix + coreAbbreviate(starText(label(i)), m.width-2)
		lines = append(lines, m.connectRow(text, i == focus))
	}
	return lines
}

func (m *coreModel) starProfileLines(p *starProfilePanel) []string {
	var lines []string
	add := func(items ...string) {
		for _, s := range items {
			lines = append(lines, coreWrappedLines(starText(s), m.width)...)
		}
	}
	if p.help {
		add("↑↓ 选择或滚动 · PgUp/PgDn 翻页 · Home/End 首尾 · Esc 逐层返回", "/ 搜索名称、ID 或预设来源，Enter 应用，Ctrl+U 清空", "Enter 读详情并预检 · R 刷新，不会调用模型")
		if p.picker {
			add("S 选用当前恒星 · X 在列表清除。仅空白首轮可选；行星只用于分派。")
		} else {
			add("Tab 或 ←→ 切换生效、全局、工作区、项目层。实际优先级为项目 > 工作区 > 全局。", "K 筛选类型 · A 在具体层筛选启用或归档 · O 按星链来源筛选，- 为未标注。", "N 起草新角色 · P 浏览 12 个默认关闭的预设 · U 查看跨项目用量", "详情 E 编辑 · C 复制 · A 归档或恢复 · D 永久删除", "表单 Enter 编辑 · ←→ 切换 · 空格勾选 · Ctrl+J 在提示词中换行。职责可手填已登记名称。", "模型行空格打开已保存目录，Enter 手填 实例/模型键。强度留空继承或按 ←→ 切换目录档位。", "+ 添加备用 · - 删除候选 · [ ] 调整顺序，强度跟随模型移动", "S 打开保存确认，→ 后 Enter 提交一次。冲突时 R 对照文件，不自动换版。")
		}
		add("R 只查原请求回执 · V 仅在已逐笔人工核实后解除锁定。不会重发。")
		return lines
	}
	switch p.page {
	case "detail":
		d := p.detail
		if layers := starLayers(p.rows[p.listFocus]); layers != "" {
			add(layers)
		}
		if !starProfileReadable(d.Profile) {
			add("角色含疑似凭据或不可见字符，不可直接选用或保存。")
		}
		if p.picker {
			add("选用将替换草稿中的模型、模式与职责，保留聊天内容。")
		}
		if p.checkNote != "" {
			add(p.checkNote)
		}
		if v := p.check; v.State != "" {
			basis := "运行快照"
			if v.Basis == "prospective" {
				basis = "配置预览"
			}
			add("文本预检 · " + basis + " · " + v.State + " / " + v.Reason)
			if s := v.Selection; s != nil {
				add(s.Driver+" · "+s.Model+" · "+s.RequestedMode+" → "+s.Mode, "生效权限 · "+coreEffects(driver.Permission(s.Permission)))
			}
			if b := v.Budget; b != nil {
				add(fmt.Sprintf("预选预算 · 窗口 %d · 输出 %d tokens", b.ContextWindow, b.MaxTokens))
			}
		}
		add(starProfileDescription(d.Profile, d.Scope, d.Revision)...)
	case "review":
		switch p.action {
		case localipc.ProfileSave:
			f := p.form
			label := "整份替换当前物理版本"
			if f.base == localipc.ProfileAbsent {
				label = "创建新角色，要求该层 ID 不存在"
			}
			if p.graphRole != nil {
				add("保存并绑定节点 " + p.graphRole.NodeID)
				if p.graphRole.Action == "edit" {
					add("更新共享角色后，其他节点和星链的旧引用需重新绑定。")
				}
			}
			add(label, "项目层可能随 Git 分享。启用可能遮蔽下层。权限上限也授予角色自身，Shell 可改文件。", "工作区 "+p.workspace)
			if f.profile.Mode == driver.Plan || f.profile.Role == driver.RoleExplore {
				add("Plan 或 explore 会禁用写文件、Shell 和 MCP。")
			}
			if f.profile.Permissions()&driver.MutatingEffects == driver.MutatingEffects {
				add("完整执行可修改文件、运行命令和调用 MCP。官方 CLI 不提供严格只读沙箱。")
			}
			add(starProfileDescription(f.profile, f.scope, f.base)...)
		case localipc.ProfileArchive, localipc.ProfileDelete:
			label := "归档"
			if p.action == localipc.ProfileDelete {
				label = "永久删除，不可撤销。引用此版本的星链需重新绑定"
			}
			add(label, "仅影响所选层，下层同名角色可能重新生效。已有会话仍用冻结版本。", "工作区 "+p.workspace)
			add(starProfileDescription(p.detail.Profile, p.detail.Scope, p.detail.Revision)...)
		}
	case "receipt", "manual":
		w := m.starProfiles.pending
		if p.page == "manual" {
			add("仅在已逐笔核实外部效果后确认。此操作只解除锁定，不代表成功，也不会重复提交。")
		}
		if w.job != nil {
			add("请求仍在处理，请等待结果")
		}
		add(w.method+" · "+starScope(w.target.Scope)+" / "+w.target.ProfileID, "原工作区 "+w.workspace, "原版本 "+w.target.Revision, "原实例 "+w.instance, "请求 "+w.receipt.Query().RequestID)
	case "compare":
		f := p.form
		add("磁盘当前版本")
		add(starProfileDescription(f.latest.Profile, f.latest.Scope, f.latest.Revision)...)
		add("保留的草稿 · 改用新基准后仍需单独核对和确认保存")
		add(starProfileDescription(f.profile, f.scope, f.base)...)
	case "usage":
		add("按类型、层、ID 和工作区汇总各版本。仅正数报告计入 Token；未报告的调用不能按零计算。")
		for _, row := range p.usage.Usage {
			add(starKind(row.Kind) + " · " + starScope(row.Scope) + " / " + row.ProfileID)
			if row.WorkspaceKey != "" {
				add("工作区 " + row.WorkspaceKey)
			}
			total := "无报告"
			if row.ReportedCalls > 0 {
				total = fmt.Sprintf("%d tokens", row.TotalTokens)
			}
			add(fmt.Sprintf("执行 %d · 已报告 %d · %s", row.Calls, row.ReportedCalls, total))
		}
		if len(p.usage.Usage) == 0 {
			add("未取得角色用量记录")
		}
	default:
		add(p.note)
	}
	return lines
}

func starProfileDescription(v agentprofile.ProfileV1, scope driver.Scope, base string) []string {
	lines := []string{
		starKind(v.Kind) + " · " + v.DisplayName + " · " + starState(v.State),
		starScope(scope) + " / " + v.ProfileID, "基准 " + base,
		"职责 " + v.Role + " · " + string(v.Mode) + " · " + starWorktree(v.Worktree),
		"权限上限 · " + coreEffects(v.Permissions()),
		"输入 " + strings.Join(v.InputModalities, " / ") + " · 输出 " + strings.Join(v.OutputModalities, " / "),
	}
	if v.WorkflowPreset != "" {
		lines = append(lines, "星链预设来源 "+v.WorkflowPreset)
	}
	if v.Binding.Slot != "" {
		lines = append(lines, "自动分配 · 预检仅为示例")
		if v.Kind == agentprofile.Star {
			lines = append(lines, "多候选首发可能另计一次选模费用，主模型会收到任务开头节选、职责与候选能力。")
		}
	} else {
		for i, b := range v.Bindings() {
			name := "首选"
			if i > 0 {
				name = fmt.Sprintf("备用 %d", i)
			}
			lines = append(lines, name+" · "+b.Driver+" · "+b.Model+" · 强度 "+cmp.Or(b.Effort, "继承"))
		}
	}
	if v.Kind == agentprofile.Planet {
		lines = append(lines, "行星只供分派，不可开始普通对话")
	}
	return append(lines, "初始提示词", cmp.Or(v.InitialPrompt, "（空）"))
}
