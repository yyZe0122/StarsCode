package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreModelOption struct {
	label  string
	choose func() tea.Cmd
}

type coreModelOptions struct {
	lang              uiLanguage
	scope             coreModelScope
	selection         coreTurnSelection
	input             string
	focused           coreModelRef
	page, title, note string
	rows              []coreModelOption
	focus, scroll     int
	editor            *coreAnswerEditor
	edit              func(string) tea.Cmd
	reload            func() tea.Cmd
	review            []string
	confirm           func() tea.Cmd
	armed             bool
	saving            *connectWrite
}

func (o *coreModelOptions) show(page, title string) {
	o.page, o.title, o.note = page, title, ""
	o.rows, o.editor, o.edit, o.reload = nil, nil, nil, nil
	o.focus, o.scroll = 0, 0
	o.review, o.confirm, o.armed = nil, nil, false
}

func (o *coreModelOptions) add(label string, action func() tea.Cmd) {
	o.rows = append(o.rows, coreModelOption{label, action})
}

func (o *coreModelOptions) editText(page, title, text string, done func(string) tea.Cmd) {
	o.show(page, title)
	o.editor = &coreAnswerEditor{text: text, cursor: len(text)}
	o.edit = done
}

func (o *coreModelOptions) ask(lines []string, confirm func() tea.Cmd) {
	o.note, o.scroll, o.armed = "", 0, false
	o.review, o.confirm = lines, confirm
}

func (m *coreModel) newModelOptions() *coreModelOptions {
	p := m.modelPicker
	o := &coreModelOptions{lang: m.ui(), scope: m.modelScope(), selection: m.selections[m.draftKey], input: m.input.Value()}
	if len(p.rows) > 0 {
		row := p.rows[p.focus]
		o.focused = coreModelRef{row.driverID, row.ref}
	}
	p.options = o
	return o
}

// Used by both the picker and ordinary chat's command palette.
func (m *coreModel) openModelOptions() tea.Cmd {
	var cmd tea.Cmd
	if m.modelPicker == nil {
		if m.hasPanel() || m.stars.open {
			return nil
		}
		cmd = m.openModelPicker()
	}
	if m.modelPicker.editor != nil || m.modelPicker.options != nil {
		return nil
	}
	m.newModelOptions()
	m.modelOptionsMenu()
	m.refresh(false)
	return cmd
}

func (m *coreModel) modelOptionsMenu() {
	o := m.modelPicker.options
	o.show("menu", m.ui().text("Agent 选项 · 本轮、模型提示词与默认分配", "Agent options · Turn, model prompts and defaults"))
	caps := m.client.Negotiated()
	if m.connect.pending != nil {
		o.add(m.ui().text("核实原写入 · 按原请求查询", "Check original write receipt"), func() tea.Cmd { return m.openConnect("", true) })
	}
	if m.root.TreeKind != localipc.TreeKindWorkflow && caps.Allows("start_turn") {
		o.add(m.ui().text("本轮强度", "Turn effort"), func() tea.Cmd { return m.turnOptionList(true) })
		o.add(m.ui().text("临时系统提示", "Temporary system prompt"), m.editTemporaryPrompt)
		o.add(m.ui().text("本轮子任务模型", "Subtask model for this turn"), func() tea.Cmd { return m.turnOptionList(false) })
		if o.selection.systemPrompt != nil {
			o.add(m.ui().text("撤销临时提示 · 恢复继承", "Remove temporary prompt · Inherit"), func() tea.Cmd {
				next := o.selection
				next.systemPrompt = nil
				return m.stageModelOptions(next, m.ui().text("已恢复继承初始提示词", "Initial prompt inherited"))
			})
		}
	}
	label := starText(o.focused.Model)
	if !o.focused.valid() {
		label = m.ui().text("未选中目录模型", "No catalog model selected")
	}
	if caps.Allows(localipc.ConfigCatalog) && caps.Allows("start_turn") {
		o.add(m.ui().text("更换操作对象 · 不切换主模型", "Change target without switching main model"), m.focusModelOption)
	}
	o.add(m.ui().text("全局模型提示词 · ", "Global model prompt · ")+label, func() tea.Cmd { return m.openModelRule(driver.GlobalScope) })
	o.add(m.ui().text("项目模型提示词 · ", "Project model prompt · ")+label, func() tea.Cmd { return m.openModelRule(driver.ProjectScope) })
	o.add(m.ui().text("全局默认分配 · 五种用途", "Global defaults · Five uses"), m.openModelDefaults)
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		o.note = m.ui().starsReadOnly()
		return
	}
	if caps.Allows(localipc.ConfigCatalog) && caps.Allows("start_turn") {
		o.add(m.ui().text("常用组合与项目默认", "Presets and project defaults"), m.openModelPresets)
		o.add(m.ui().text("收藏 · 增删或选用", "Favorites · Edit or select"), func() tea.Cmd { return m.openModelHistory(false) })
		o.add(m.ui().text("最近选用", "Recent models"), func() tea.Cmd { return m.openModelHistory(true) })
	} else {
		o.note = m.ui().text("模型目录、组合和记录需要 core 与 profiles 权限", "Catalog, presets and history require core and profiles permissions.")
	}
	o.add(m.ui().text("清除本轮选择", "Clear turn choices"), func() tea.Cmd {
		o.ask([]string{m.ui().text("清除本轮的模型、模式、强度、临时提示、子任务模型、恒星和职责。保留消息正文。", "Clear model, mode, effort, temporary prompt, subtask model, Star and role for this turn. Keep the message.")}, func() tea.Cmd {
			return m.stageModelOptions(coreTurnSelection{}, m.ui().text("已清除本轮选择", "Turn choices cleared"))
		})
		return nil
	})
}

func (m *coreModel) focusModelOption() tea.Cmd {
	o := m.modelPicker.options
	return m.readModelOptions(m.ui().text("读取操作对象", "Loading targets"), m.ui().readTurnModels, func(d coreModelData) tea.Cmd {
		o.show("focus", m.ui().text("选择提示词和收藏的目标 · 不切换主模型", "Choose target for prompts and favorites. Main model stays unchanged."))
		for _, item := range d.catalog.Items {
			ref := modelRef(item)
			o.add(ref.Model+" · "+ref.Driver, func() tea.Cmd {
				o.focused = ref
				m.modelOptionsMenu()
				o.note = m.ui().text("操作对象 · ", "Target · ") + ref.Model
				return nil
			})
		}
		if len(o.rows) == 0 {
			o.note = m.ui().text("没有可用的已配置模型", "No configured model available")
		}
		return nil
	})
}

func (m *coreModel) stageModelOptions(next coreTurnSelection, notice string) tea.Cmd {
	if m.starStartPending() && m.draftKey == "" || m.pendingHandoffs[m.draftKey] != nil {
		m.modelPicker.options.note = m.ui().text("提交待核实，请先核实原请求", "Verify the original submission first.")
		return nil
	}
	if next.model != nil {
		m.rememberModel(next.model.reference(m.currentDriver()))
	}
	m.saveSelection(m.draftKey, next)
	if next.model != nil || next.profile != nil || next == (coreTurnSelection{}) {
		m.initialModelError = ""
	}
	m.setPanel(coreNoPanel)
	m.selectionNotice(notice + m.ui().text(" · 未发送", " · Not sent"))
	return nil
}

func (m *coreModel) editTemporaryPrompt() tea.Cmd {
	o := m.modelPicker.options
	var initial string
	if s := o.selection.systemPrompt; s != nil {
		initial = *s
	}
	o.editText("temporary", m.ui().text("临时提示 · 本轮替换初始提示词，勿填密钥", "Temporary prompt · Overrides this turn’s initial prompt. No secrets."), initial, func(text string) tea.Cmd {
		next := o.selection
		next.systemPrompt = new(text)
		notice := m.ui().text("已暂存本轮系统提示", "System prompt staged for this turn")
		if text == "" {
			notice = m.ui().text("本轮用空提示替换初始提示词", "Empty prompt overrides the initial prompt this turn")
		}
		return m.stageModelOptions(next, notice)
	})
	return nil
}

func (m *coreModel) turnOptionList(effort bool) tea.Cmd {
	o := m.modelPicker.options
	s := o.selection
	title := m.ui().text("本轮子任务模型 · 未单独选模的新任务", "Subtask model · New tasks without a model override")
	if effort {
		title = m.ui().text("本轮强度", "Turn effort")
	}
	o.show("choice", title)
	o.add(m.ui().text("恢复默认", "Restore default"), func() tea.Cmd {
		next := s
		if effort {
			next.effort = nil
		} else {
			next.child = nil
		}
		return m.stageModelOptions(next, m.ui().text("已恢复默认", "Default restored"))
	})
	if effort && (s.profile != nil && s.model == nil || m.root.TreeID != "" && (m.root.EffortLocked == nil || *m.root.EffortLocked)) {
		o.note = m.ui().text("模板选模或强度未解锁，不能覆盖", "Template model or effort is locked.")
		return nil
	}
	return m.readModelOptions(m.ui().text("读取可选模型与档位", "Loading models and effort levels"), m.ui().readTurnModels, func(data coreModelData) tea.Cmd {
		page := data.catalog
		if effort {
			ref := m.turnModelRef(s, page)
			item, ok := findTurnModel(page, ref)
			if !ok || !m.allowsTurnModel(item, s) {
				o.note = m.ui().text("当前模型不可用，请先暂存主模型", "Current model unavailable. Stage a main model first.")
				return nil
			}
			ref = modelRef(item)
			o.title = m.ui().text("本轮强度 · ", "Effort for this turn · ") + ref.Driver + " · " + ref.Model
			for _, level := range item.Efforts {
				if !driver.SelectionValue(level) || starUnsafe(level, false) || modelSensitive(level) {
					continue
				}
				o.add(level, func() tea.Cmd {
					next := s
					if next.model == nil {
						next.model = ref.target()
					} else {
						next.model = new(*next.model)
					}
					next.effort = &coreTurnEffort{ref, level}
					if problem := m.checkTurnModels(next, page); problem != "" {
						o.note = problem
						return nil
					}
					return m.stageModelOptions(next, m.ui().text("已暂存模型与本轮强度", "Model and effort staged for this turn"))
				})
			}
		} else {
			for _, item := range page.Items {
				if !modelAllowed(item.Capabilities.Child) {
					continue
				}
				ref := modelRef(item)
				o.add(ref.Model+" · "+ref.Driver, func() tea.Cmd {
					next := s
					next.child = new(ref)
					if problem := m.checkTurnModels(next, page); problem != "" {
						o.note = problem
						return nil
					}
					return m.stageModelOptions(next, m.ui().text("已暂存本轮子任务模型", "Subtask model staged for this turn"))
				})
			}
		}
		if len(o.rows) == 1 {
			o.note = m.ui().text("没有可用选项，未发起联网检查", "No options available. No network check performed.")
		}
		return nil
	})
}

// The existing F3 chooser replaces the model and role. Retain independent
// overrides, including explicit empty prompts, when it accepts a new star.
func (m *coreModel) modelProfileKey(msg tea.KeyPressMsg) tea.Cmd {
	before := m.selections[""]
	if p := m.starProfiles.panel; p.picker && p.page == "detail" && msg.String() == "s" && before.effort != nil {
		p.note = m.ui().text("选用恒星将替换强度目标，请先在 Ctrl+L → F10 恢复默认强度", "Star selection changes the effort target. Reset effort in Ctrl+L → F10 first.")
		m.refresh(false)
		return nil
	}
	cmd := m.starProfileKey(msg)
	next := m.selections[""]
	if next.profile != nil && next.profile != before.profile {
		next.systemPrompt, next.child = before.systemPrompt, before.child
		m.saveSelection("", next)
		m.refresh(false)
	}
	return cmd
}

func (m *coreModel) reviewModelTurn(input string, s coreTurnSelection) tea.Cmd {
	m.setPanel(coreNoPanel)
	m.modelPicker = &coreModelPicker{}
	o := m.newModelOptions()
	o.show("turn", m.ui().text("复核下一轮", "Review next turn"))
	head := m.root.HeadSeq
	caps := m.client.Negotiated()
	catalog := s.checksCatalog() || s.model == nil && s.profile == nil && m.root.TreeID == "" && caps.Allows(localipc.ConfigCatalog)
	read := m.ui().readModelTurnReview(catalog)
	proceed := func(ref coreModelRef) tea.Cmd {
		if !m.readyToWrite() || m.busy() || m.root.HeadSeq != head || input != m.input.Value() ||
			s != m.selections[m.draftKey] || o.scope != m.modelScope() {
			o.note = m.ui().text("对话或草稿已变化，未发送", "Conversation or draft changed. Nothing sent.")
			return nil
		}
		m.setPanel(coreNoPanel)
		return m.startSelectedTurn(input, &ref)
	}
	present := func(data coreModelData) tea.Cmd {
		ref := m.turnModelRef(s, data.catalog)
		if data.catalog.View != "" {
			if problem := m.checkTurnModels(s, data.catalog); problem != "" {
				o.note = problem
				return nil
			}
			if item, ok := findTurnModel(data.catalog, ref); ok {
				ref = modelRef(item)
			}
		}
		lines := []string{m.ui().text("工作区 · ", "Workspace · ") + starText(m.cfg.Workspace)}
		if m.root.TreeID != "" {
			lines = append(lines, m.ui().text("对话 · ", "Session · ")+m.root.TreeID)
		}
		if s.profile != nil {
			lines = append(lines, s.profile.label(m))
			if s.model == nil {
				lines = append(lines, m.ui().text("按恒星主备候选选模，预检目标 · ", "Use Star candidates · Preflight target · ")+s.profile.selection.Driver+" · "+s.profile.selection.Model)
			}
		}
		if ref.Model != "" {
			lines = append(lines, m.ui().text("主模型 · ", "Main model · ")+starText(ref.Driver+" · "+ref.Model))
		} else if s.profile == nil {
			lines = append(lines, m.ui().text("主模型 · 继承 Core 默认", "Main model · Inherit Core default"))
		}
		if s.mode != nil {
			lines = append(lines, m.ui().text("模式 · ", "Mode · ")+string(*s.mode))
		}
		if s.role != nil {
			lines = append(lines, m.ui().text("职责 · ", "Role · ")+*s.role)
		}
		lines = append(lines, s.modelOptions(m.ui())...)
		if revision := data.config.SavedRevision; revision != "" {
			lines = append(lines, m.ui().text("配置修订 · ", "Configuration revision · ")+revision)
		}
		lines = append(lines, m.ui().text("提交本轮消息与上述选择，可能外发和计费。需要交接时先预览。", "Submit this message and these choices. External delivery and charges are possible. Review any handoff before sending."))
		o.ask(lines, func() tea.Cmd {
			if !catalog && data.config.SavedRevision == "" {
				return proceed(ref)
			}
			return m.readModelOptions(m.ui().text("核对发送目标", "Checking recipient"), read, func(latest coreModelData) tea.Cmd {
				if latest.config.SavedRevision != data.config.SavedRevision || latest.catalog.Basis != data.catalog.Basis {
					o.note = m.ui().text("配置或目录基准已变，请取消后重新核对", "Configuration or catalog changed. Cancel and review again.")
					return nil
				}
				if !catalog {
					return proceed(ref)
				}
				_, present := findTurnModel(latest.catalog, ref)
				if s.model == nil && s.profile == nil && m.root.TreeID == "" && (latest.catalog.Main != ref.Model || !present) {
					o.note = m.ui().text("默认模型已变，未发送", "Default model changed. Nothing sent.")
					return nil
				}
				if problem := m.checkTurnModels(s, latest.catalog); problem != "" {
					o.note = problem
					return nil
				}
				return proceed(ref)
			})
		})
		return nil
	}
	defer m.refresh(false)
	if !catalog && !caps.Allows(localipc.ConfigGet) {
		return present(coreModelData{})
	}
	return m.readModelOptions(m.ui().text("核对本轮模型", "Checking turn model"), read, present)
}

func (m *coreModel) modelOptionKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.modelPicker
	o := p.options
	key := msg.String()
	defer m.refresh(false)
	if msg.IsRepeat && !slices.Contains([]string{"up", "down", "pgup", "pgdown", "backspace", "delete"}, key) {
		return nil
	}
	if key == "esc" {
		switch {
		case o.page == "expired" || o.page == "turn" || o.saving != nil:
			m.closePanel()
		case m.models.read != nil:
			m.stopModelRead()
			o.note = m.ui().text("已取消读取", "Read cancelled")
		case o.review != nil:
			o.review, o.confirm, o.armed, o.scroll, o.note = nil, nil, false, 0, ""
		case o.page == "menu":
			p.options = nil
		default:
			m.modelOptionsMenu()
		}
		return nil
	}
	if m.models.read != nil || o.saving != nil || o.page == "expired" {
		return nil
	}
	if o.review != nil {
		if m.outputAndPanelHeight() < 3 || m.width < 8 {
			o.armed = false
			return nil
		}
		switch key {
		case "right":
			o.armed = o.confirm != nil
		case "left":
			o.armed = false
		case "enter":
			if o.armed {
				o.armed = false
				return o.confirm()
			}
		default:
			actions := []string{""}
			if o.note != "" {
				actions = append(actions, "")
			}
			m.scrollPanel(&o.scroll, key, o.reviewLines(m.width), actions)
		}
		return nil
	}
	if o.editor != nil {
		switch key {
		case "enter":
			if problem := o.editProblem(o.editor.text); problem != "" {
				o.note = problem
				return nil
			}
			return o.edit(o.editor.text)
		case "ctrl+u":
			*o.editor = coreAnswerEditor{}
		case "ctrl+r":
			if o.reload != nil {
				return o.reload()
			}
		case "up", "down", "pgup", "pgdown":
			distance := 1
			if key == "pgup" || key == "pgdown" {
				distance = m.panelPage([]string{"", ""})
			}
			moveModelEditor(o.editor, key == "up" || key == "pgup", distance)
		default:
			o.editor.key(msg)
		}
		o.note = ""
		return nil
	}
	if len(o.rows) == 0 {
		return nil
	}
	if key == "enter" {
		return o.rows[o.focus].choose()
	}
	o.focus = starsMove(key, o.focus, len(o.rows), m.panelPage([]string{""}))
	return nil
}

func (o *coreModelOptions) editProblem(value string) string {
	if !utf8.ValidString(value) || starUnsafe(strings.ReplaceAll(value, "\r\n", "\n"), o.page != "name") || modelSensitive(value) {
		return o.lang.text("含控制字符或疑似凭据，未采用", "Control characters or possible secrets rejected")
	}
	if len(value) > localipc.MaxSystemPromptBytes {
		return o.lang.text("提示词最多 128 KiB", "Prompt limit is 128 KiB")
	}
	return ""
}

func (m *coreModel) modelOptionPaste(text string) {
	o := m.modelPicker.options
	if o.editor == nil || o.review != nil || m.models.read != nil || o.saving != nil {
		return
	}
	e := *o.editor
	e.insert(text)
	o.note = o.editProblem(e.text)
	if o.note == "" {
		*o.editor = e
	}
	m.refresh(false)
}

func (o *coreModelOptions) hints() string {
	switch {
	case o.saving != nil:
		return o.lang.text("Esc 关闭 · F2 从模型选择器核实", "Esc close · F2 verify from picker")
	case o.page == "expired":
		return o.lang.text("Esc 关闭", "Esc close")
	case o.review != nil:
		if o.armed {
			return o.lang.text("Enter 确认 · ← 撤销 · Esc 取消", "Enter confirm · ← deselect · Esc cancel")
		}
		if o.confirm == nil {
			return o.lang.text("↑↓ 滚动 · Esc 返回", "↑↓ scroll · Esc back")
		}
		return o.lang.text("→ 准备确认 · ↑↓ 滚动 · Esc 取消", "→ select confirm · ↑↓ scroll · Esc cancel")
	case o.editor != nil:
		if o.page == "rule" {
			return o.lang.text("Enter 预览 · Ctrl+R 对照 · Ctrl+J 换行 · Ctrl+U 清空 · Esc 放弃", "Enter preview · Ctrl+R compare · Ctrl+J newline · Ctrl+U clear · Esc discard")
		}
		if o.page == "name" {
			return o.lang.text("Enter 复核 · Esc 返回", "Enter review · Esc back")
		}
		return o.lang.text("Enter 暂存 · Ctrl+J 换行 · Ctrl+U 清空 · Esc 取消", "Enter stage · Ctrl+J newline · Ctrl+U clear · Esc cancel")
	case len(o.rows) == 0:
		return o.lang.text("Esc 返回", "Esc back")
	}
	return o.lang.text("↑↓ 选择 · Enter 继续 · PgUp/PgDn 翻页 · Esc 返回", "↑↓ select · Enter continue · PgUp/PgDn page · Esc back")
}

func (o *coreModelOptions) reviewLines(width int) []string {
	var lines []string
	for _, line := range o.review {
		lines = append(lines, coreWrappedLines(modelSafeText(line), width)...)
	}
	return lines
}

func moveModelEditor(e *coreAnswerEditor, up bool, distance int) {
	start := strings.LastIndexByte(e.text[:e.cursor], '\n') + 1
	col := utf8.RuneCountInString(e.text[start:e.cursor])
	for range distance {
		if up {
			if start == 0 {
				break
			}
			start = strings.LastIndexByte(e.text[:start-1], '\n') + 1
		} else {
			n := strings.IndexByte(e.text[start:], '\n')
			if n < 0 {
				break
			}
			start += n + 1
		}
	}
	e.cursor = start
	for ; col > 0 && e.cursor < len(e.text) && e.text[e.cursor] != '\n'; col-- {
		_, n := utf8.DecodeRuneInString(e.text[e.cursor:])
		e.cursor += n
	}
}

func modelEditorLines(e coreAnswerEditor, width, page int) []string {
	lines := strings.Split(e.text, "\n")
	row := strings.Count(e.text[:e.cursor], "\n")
	start := max(0, min(row-page/2, len(lines)-page))
	col := e.cursor - 1 - strings.LastIndexByte(e.text[:e.cursor], '\n')
	lines[row] = handoffEditorText(coreAnswerEditor{text: lines[row], cursor: col}, width)
	return lines[start:min(len(lines), start+page)]
}

func (m *coreModel) modelOptionText() string {
	o := m.modelPicker.options
	width, budget := m.width, max(1, m.outputAndPanelHeight()-1)
	var lines []string
	add := func(text string) { lines = append(lines, ansi.Truncate(modelSafeText(text), width, "…")) }
	if o.review != nil && (budget < 2 || width < 8) {
		add(m.ui().text("请扩大窗口后复核", "Enlarge the window to review."))
		return lines[0]
	}
	if q := m.models.read; q != nil {
		add(m.ui().text("正在", "Working · ") + q.label + "…")
	} else if o.saving != nil {
		add(m.ui().text("写入中 · 关闭后仍须核实，勿重发", "Saving · Verify even after closing. Do not resubmit."))
	} else if o.note != "" {
		add(o.note)
	}
	if len(lines)+1 < budget || o.review == nil {
		add(o.title)
	}
	left := max(1, budget-len(lines))
	switch {
	case o.review != nil:
		rows := o.reviewLines(width)
		start := min(o.scroll, max(0, len(rows)-left))
		lines = append(lines, rows[start:min(len(rows), start+left)]...)
	case o.editor != nil:
		e := *o.editor
		if o.editProblem(e.text) != "" {
			add(m.ui().text("内容不可预览，请修改", "Cannot preview. Edit the text."))
		} else {
			for _, line := range modelEditorLines(e, width, max(1, left-1)) {
				add(line)
			}
			add(fmt.Sprintf(m.ui().text("%d 字节 · 光标 %d", "%d bytes · cursor %d"), len(e.text), e.cursor))
		}
	case len(o.rows) > 0:
		start := max(0, min(o.focus-left/2, len(o.rows)-left))
		for i := start; i < min(len(o.rows), start+left); i++ {
			prefix := "  "
			if i == o.focus {
				prefix = "› "
			}
			line := prefix + coreAbbreviate(modelSafeText(o.rows[i].label), width-2)
			lines = append(lines, m.connectRow(ansi.Truncate(line, width, "…"), i == o.focus))
		}
	}
	return strings.Join(lines[:min(len(lines), budget)], "\n")
}
