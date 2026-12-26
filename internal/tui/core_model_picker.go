package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var coreModelDrivers = [...]string{driver.NativeID, providerconfig.CodexDriver, providerconfig.ClaudeDriver, providerconfig.ACPDriver, providerconfig.AntigravityDriver}

type coreModelRow struct {
	driverID   string
	ref        string
	instanceID string
	clear      bool
}

type coreModelPicker struct {
	options   *coreModelOptions
	stop      context.CancelFunc
	all       []coreModelRow
	rows      []coreModelRow
	names     map[coreModelRow]string
	declared  []providerconfig.ProviderInstance
	available bool
	focus     int
	search    coreAnswerEditor
	editor    *coreAnswerEditor
	notice    string
}

func (m *coreModel) loadModelSnapshot() *providerconfig.Snapshot {
	if m.cfg.ConfigDir == "" {
		return nil
	}
	inputs, err := providerconfig.ReadInputs(m.cfg.ConfigDir)
	if err != nil {
		return nil
	}
	// An unused default can lack a key. Core checks the actual selection.
	snapshot, _ := inputs.SelectionSnapshot()
	return snapshot
}

func (m *coreModel) openModelPicker() tea.Cmd {
	picker := &coreModelPicker{names: make(map[coreModelRow]string)}
	if snapshot := m.loadModelSnapshot(); snapshot != nil {
		picker.available = true
		picker.declared = snapshot.ProviderInstances()
		instances := make(map[string]providerconfig.CatalogInstance)
		for _, inst := range snapshot.Catalog().Instances {
			if inst.Enabled {
				instances[inst.ID] = inst
			}
		}
		for _, model := range snapshot.Models {
			if instance, key, ok := driver.SplitModelRef(model.ID); ok {
				id, _ := snapshot.ModelDriver(model.ID)
				row := coreModelRow{ref: model.ID, driverID: id}
				picker.rows = append(picker.rows, row)
				picker.names[row] = coreModelName(instances[instance], key)
			}
		}
		for _, instance := range picker.declared {
			if instance.Driver != driver.NativeID {
				row := coreModelRow{instanceID: instance.ID, driverID: instance.Driver}
				picker.rows = append(picker.rows, row)
				picker.names[row] = coreModelName(instances[instance.ID], "")
			}
		}
	}
	picker.rows = append(picker.rows, coreModelRow{})
	for _, id := range coreModelDrivers {
		picker.rows = append(picker.rows, coreModelRow{driverID: id})
	}
	picker.rows = append(picker.rows, coreModelRow{clear: true})
	picker.all = picker.rows
	m.setPanel(coreNoPanel)
	m.modelPicker = picker
	m.continuity = nil
	c := m.client
	if !c.HandoffNegotiated() || !c.Negotiated().Allows(localipc.ConfigCatalog) {
		m.refresh(false)
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	picker.stop = cancel
	m.refresh(false)
	return func() tea.Msg {
		defer cancel()
		reply := coreCatalogReply{picker: picker, client: c}
		items := make(map[coreModelRow]*localipc.HandoffContinuity)
		p := localipc.ConfigCatalogParams{View: "running"}
		var basis string
		for {
			v, err := c.ConfigCatalog(ctx, p)
			if err != nil || v.Catalog.View != p.View || v.Catalog.Basis != "running" && v.Catalog.Basis != "prospective" ||
				basis != "" && basis != v.Catalog.Basis {
				return reply
			}
			basis = v.Catalog.Basis
			for _, item := range v.Catalog.Items {
				key := coreModelRow{driverID: item.Driver, ref: item.Model}
				if item.Model == "" {
					key.instanceID = item.ProviderID
				} else if provider, _, ok := driver.SplitModelRef(item.Model); !ok || provider != item.ProviderID {
					return reply
				}
				if _, duplicate := items[key]; duplicate {
					return reply
				}
				items[key] = item.Capabilities.Continuity
			}
			if v.Catalog.NextCursor == "" {
				reply.items = items
				return reply
			}
			if p.Cursor == v.Catalog.NextCursor || len(v.Catalog.Items) == 0 {
				return reply
			}
			p.Cursor = v.Catalog.NextCursor
		}
	}
}

type coreCatalogReply struct {
	picker *coreModelPicker
	client *coreclient.Client
	items  map[coreModelRow]*localipc.HandoffContinuity
}

func (m *coreModel) stopCatalog() {
	m.stopModelRead()
	if p := m.modelPicker; p != nil && p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

func (m *coreModel) modelCommand(tail string) tea.Cmd {
	args := strings.Fields(tail)
	if len(args) == 0 {
		m.input.Reset()
		return m.openModelPicker()
	}
	// A provider name may start with "add " or "manage ". Only model references contain '/'.
	if !strings.Contains(tail, "/") && (args[0] == "add" || args[0] == "manage") {
		manage := args[0] == "manage"
		var product string
		if len(args) == 2 && !manage {
			switch args[1] {
			case "codex", "claude", "kimi", "antigravity", "acp", "openai", "anthropic", "gemini", "deepseek", "custom":
				product = args[1]
			}
		}
		if len(args) != 1 && product == "" {
			m.selectionNotice(m.ui().text("用法 /model add [codex|claude|kimi|antigravity|acp|openai|anthropic|gemini|deepseek|custom] 或 /model manage", "Use /model add [codex|claude|kimi|antigravity|acp|openai|anthropic|gemini|deepseek|custom] or /model manage"))
			return nil
		}
		m.input.Reset()
		return m.openConnect(product, manage)
	}
	// Consume just the argument delimiter so model references keep their exact bytes.
	_, n := utf8.DecodeRuneInString(tail)
	ref, driverID := tail[n:], ""
	if i := strings.IndexFunc(ref, unicode.IsSpace); i >= 0 && slices.Contains(coreModelDrivers[:], ref[:i]) {
		_, n := utf8.DecodeRuneInString(ref[i:])
		driverID, ref = ref[:i], ref[i+n:]
	}
	notice, err := m.stageModelFromConfig(ref, driverID)
	m.motion.result(err == nil)
	if err != nil {
		m.selectionNotice(err.Error())
		return nil
	}
	m.input.Reset()
	m.selectionNotice(notice)
	return nil
}

func (m *coreModel) stageModelFromConfig(ref, driverID string) (string, error) {
	var declared []providerconfig.ProviderInstance
	if driverID == "" {
		if snapshot := m.loadModelSnapshot(); snapshot != nil {
			declared = snapshot.ProviderInstances()
		}
	}
	return m.stageModel(ref, driverID, declared)
}

func (m *coreModel) modelPickerKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.modelPicker
	pressed := msg.String()
	if pressed == "esc" {
		if p.search.text != "" {
			p.editor, p.search, p.notice = nil, coreAnswerEditor{}, ""
			p.filter()
			m.refresh(false)
		} else {
			m.closePanel()
		}
		return nil
	}
	if p.editor != nil {
		if pressed == "enter" {
			row := p.rows[p.focus]
			ref := p.editor.text
			if row.instanceID != "" {
				ref = row.instanceID + "/" + ref
			}
			m.pickModel(ref, row.driverID)
		} else {
			before := p.editor.text
			p.editor.key(msg)
			if before != p.editor.text {
				p.notice = ""
			}
			m.refresh(false)
		}
		return nil
	}
	switch pressed {
	case "f10", "ctrl+t":
		if !msg.IsRepeat {
			return m.openModelOptions()
		}
		return nil
	case "f3":
		if !msg.IsRepeat {
			return m.openStarPicker()
		}
		return nil
	case "f2":
		return m.openConnect("", true)
	case "+", "shift++":
		return m.openConnect("", false)
	case "up", "down", "pgup", "pgdown":
		step := 1
		if pressed == "pgup" || pressed == "pgdown" {
			step = m.modelPageSize()
		}
		if pressed == "up" || pressed == "pgup" {
			step = -step
		}
		p.focus = max(0, min(len(p.rows)-1, p.focus+step))
	case "enter":
		if len(p.rows) == 0 {
			return nil
		}
		row := p.rows[p.focus]
		if row.clear {
			if m.draftKey == "" && m.starStartPending() {
				p.notice = m.ui().text("首轮待核实 · F3 查看", "First turn unverified · F3 to check")
				return nil
			}
			m.setModelSelection(nil)
			m.stopCatalog()
			m.modelPicker = nil
			m.motion.result(true)
			m.selectionNotice("")
			return nil
		}
		if m.needsPersistentDriver(row.driverID) {
			p.notice = row.driverID + m.ui().text(" 需要持久 Core", " requires persistent Core")
			m.motion.result(false)
			m.refresh(false)
			return nil
		}
		if row.ref != "" {
			m.pickModel(row.ref, "")
			return nil
		}
		p.editor = &coreAnswerEditor{}
	case "tab", "shift+enter", "ctrl+j":
		return nil
	default:
		if msg.Text == "+" {
			return m.openConnect("", false)
		}
		previous := p.search.text
		if pressed == "ctrl+u" {
			p.search = coreAnswerEditor{}
		} else {
			p.search.key(msg)
		}
		if previous != p.search.text {
			p.filter()
		}
	}
	p.notice = ""
	m.refresh(false)
	return nil
}

func (m *coreModel) pickModel(ref, driverID string) {
	notice, err := m.stageModel(ref, driverID, m.modelPicker.declared)
	m.motion.result(err == nil)
	if err != nil {
		m.modelPicker.notice = err.Error()
		m.refresh(false)
		return
	}
	m.stopCatalog()
	m.modelPicker = nil
	m.selectionNotice(notice)
}

// Use only catalog labels. Never search credentials, programs or connection URLs.
func coreModelName(inst providerconfig.CatalogInstance, model string) string {
	var parts []string
	switch inst.Driver {
	case providerconfig.ClaudeDriver:
		parts = append(parts, "Claude Code")
	case providerconfig.ACPDriver:
		if inst.Profile == providerconfig.KimiCodeACPProfile {
			parts = append(parts, "Kimi Code")
		}
	case providerconfig.AntigravityDriver:
		parts = append(parts, "Antigravity CLI")
	case driver.NativeID:
		parts = append(parts, "API "+inst.Protocol)
	}
	if inst.DisplayName != inst.ID {
		parts = append(parts, inst.DisplayName)
	}
	if label := inst.Models[model]; label != "" && label != model {
		parts = append(parts, label)
	}
	return modelSafeText(strings.Join(parts, " · "))
}

func (p *coreModelPicker) filter() {
	p.focus = 0
	if p.search.text == "" {
		p.rows = p.all
		return
	}
	terms := strings.Fields(strings.ToLower(p.search.text))
	p.rows = nil
	for _, row := range p.all {
		if row.clear {
			continue
		}
		text := strings.ToLower(strings.Join([]string{row.driverID, row.instanceID, row.ref, p.names[row]}, " "))
		if len(terms) != 0 && !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(text, term) }) {
			p.rows = append(p.rows, row)
		}
	}
}

func (m *coreModel) modelDetails(row coreModelRow, width int) []string {
	var lines []string
	if name := m.modelPicker.names[row]; name != "" {
		lines = append(lines, name)
	}
	if !m.modelPicker.available {
		lines = append(lines, m.ui().text("本地候选不可用", "Local candidates unavailable"))
	} else {
		lines = append(lines, m.ui().text("本地候选仅供参考，发送时由 Core 核验", "Local suggestions. Core verifies on send."))
	}
	if !row.clear {
		switch {
		case !m.client.HandoffNegotiated():
			lines = append(lines, m.ui().continuityText(nil))
		case m.modelPicker.stop != nil:
			lines = append(lines, m.ui().text("正在读取模型目录", "Loading model catalog"))
		case m.continuity[row] != nil:
			lines = append(lines, m.ui().text("目录上限 · ", "Catalog capability limits · ")+m.ui().continuityText(m.continuity[row]))
		default:
			lines = append(lines, m.ui().text("未取得该目标的目录能力，交接时由 Core 核实", "Target capabilities unknown. Core checks at handoff."))
		}
	}
	return coreWrappedLines(strings.Join(lines, "\n"), width)
}

const corePickerColumns = 106

func (m *coreModel) modelPageSize() int {
	// Keep the page stable when the catalog arrives or the focused row changes.
	reserve := 3
	if m.width < corePickerColumns {
		reserve += 5
	}
	return max(1, min(10, m.outputAndPanelHeight()-reserve))
}

func (m *coreModel) modelRow(i, width int) string {
	p := m.modelPicker
	row := p.rows[i]
	cursor := "  "
	if i == p.focus {
		cursor = "› "
	}
	prefix := fmt.Sprintf("%s%2d  ", cursor, i+1)
	if row.ref != "" {
		if cur := m.binding.selection; cur.Driver == row.driverID && cur.Model == row.ref {
			prefix += m.ui().text("[当前] ", "[Current] ")
		}
		if next := m.selections[m.draftKey].model; next != nil && next.ref == row.ref && next.targetDriver(m.currentDriver()) == row.driverID {
			prefix += m.ui().text("[下轮] ", "[Next] ")
		}
	}
	text := prefix + coreAbbreviate(m.modelPickerLabel(row), width-ansi.StringWidth(prefix))
	return m.connectRow(ansi.Truncate(text, width, "…"), i == p.focus)
}

func (m *coreModel) modelPickerText() string {
	p := m.modelPicker
	if p.options != nil {
		return m.modelOptionText()
	}
	budget := max(1, m.outputAndPanelHeight()-1)
	title := m.ui().text("选择下一轮模型", "Choose next model")
	if m.blankStarDraft() || m.starStartPending() {
		title = m.ui().text("F3 恒星 · ", "F3 Star · ") + title
	}
	if len(p.rows) != 0 {
		title += fmt.Sprintf("  %d/%d", p.focus+1, len(p.rows))
	}
	lines := []string{ansi.Truncate(title, m.width, "…")}
	if p.notice != "" {
		lines = append(lines, danger.Render(ansi.Truncate(cleanCoreText(p.notice), m.width, "…")))
	}
	if p.editor != nil {
		row := p.rows[p.focus]
		prompt := m.ui().text("输入 provider/model", "Enter provider/model")
		if row.instanceID != "" {
			prompt = m.ui().text("输入 ", "Enter a model for ") + row.instanceID + m.ui().text(" 的模型名", "")
		} else if row.driverID != "" {
			prompt += " · " + row.driverID
		}
		lines = append(lines, coreAbbreviate(modelSafeText(prompt), m.width), m.ui().modelPickerInput(*p.editor, m.width))
		lines = append(lines, m.modelDetails(row, m.width)...)
		return strings.Join(lines[:min(len(lines), budget)], "\n")
	}
	query := m.ui().text("筛选  ▏助手、实例或模型", "Filter  ▏Agent, instance or model")
	if p.search.text != "" {
		query = m.ui().text("筛选", "Find") + m.ui().modelPickerInput(p.search, max(4, m.width-4))
	}
	lines = append(lines, ansi.Truncate(query, m.width, "…"))
	if len(p.rows) == 0 {
		lines = append(lines, ansi.Truncate(m.ui().text("无匹配 · Esc 清空筛选，或按 + 添加连接", "No matches · Esc clear filter, + add connection"), m.width, "…"))
		return strings.Join(lines[:min(len(lines), budget)], "\n")
	}
	wide := m.width >= corePickerColumns
	listWidth, detailWidth := m.width, m.width
	if wide {
		listWidth = m.width * 2 / 5
		detailWidth = m.width - listWidth - 3
	}
	detail := m.modelDetails(p.rows[p.focus], detailWidth)
	if wide {
		detail = append([]string{m.ui().text("焦点 · ", "Focus · ") + coreAbbreviate(m.modelPickerLabel(p.rows[p.focus]), detailWidth-ansi.StringWidth(m.ui().text("焦点 · ", "Focus · ")))}, detail...)
	}
	visible := min(len(p.rows), m.modelPageSize(), max(1, budget-len(lines)))
	start := min(max(0, p.focus-visible/2), len(p.rows)-visible)
	count := visible
	if wide {
		count = min(max(count, len(detail)), max(1, budget-len(lines)))
	}
	for i := 0; i < count; i++ {
		line := ""
		if i < visible {
			line = m.modelRow(start+i, listWidth)
		}
		if wide {
			line += strings.Repeat(" ", listWidth-ansi.StringWidth(line)) + muted.Render(" │ ")
			if i < len(detail) {
				line += detail[i]
			}
		}
		lines = append(lines, line)
	}
	if !wide {
		lines = append(lines, detail...)
	}
	return strings.Join(lines[:min(len(lines), budget)], "\n")
}

func (l uiLanguage) modelPickerInput(e coreAnswerEditor, width int) string {
	if modelSensitive(e.text) {
		return ansi.Truncate(l.text("疑似凭据，已隐藏", "Possible secret hidden"), width, "…")
	}
	return handoffEditorText(e, width)
}

func (m *coreModel) modelPickerLabel(row coreModelRow) string {
	l := m.ui()
	label := l.text("手输 provider/model", "Enter provider/model")
	switch {
	case row.clear:
		label = l.text("清除模型选择", "Clear model selection")
	case row.ref != "":
		label = row.ref
		if row.driverID != "" {
			label += " · " + row.driverID
		}
	case row.instanceID != "":
		label = l.text("实例 ", "Instance ") + row.instanceID + " · " + row.driverID
	case row.driverID != "":
		label += l.text(" · 指定 ", " · Use ") + row.driverID
	}
	if m.needsPersistentDriver(row.driverID) {
		label = l.text("需要持久 Core · ", "Requires persistent Core · ") + label
	}
	return modelSafeText(label)
}
