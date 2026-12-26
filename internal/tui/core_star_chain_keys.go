package tui

import (
	"cmp"
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (p *starChain) edit(field, value string) {
	p.editor = &coreAnswerEditor{text: value, cursor: len(value)}
	p.field, p.note, p.armed = field, "", false
}

func (p *starChain) paste(m *coreModel, text string) {
	if !p.accessible(m) {
		return
	}
	if p.page == "graph" {
		p.graph.paste(m, text)
		return
	}
	if p.editor == nil {
		return
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if starUnsafe(text, p.field == "task") || len(text)+len(p.editor.text) > localipc.MaxInputBytes {
		p.note = "包含控制字符、换行或内容过长"
		return
	}
	p.editor.insert(text)
}

func (p *starChain) editKey(m *coreModel, msg tea.KeyPressMsg) tea.Cmd {
	e := p.editor
	switch msg.String() {
	case "esc":
		p.editor, p.field, p.note = nil, "", ""
	case "ctrl+u":
		*e = coreAnswerEditor{}
	case "enter":
		if msg.IsRepeat {
			return nil
		}
		s := e.text
		if starSensitive(s) || starUnsafe(s, p.field == "task") {
			p.note = "疑似凭据或控制字符，请移除"
			return nil
		}
		switch p.field {
		case "search":
			p.filter, p.listFocus = s, 0
			p.filterRows()
		case "task":
			if s != p.draft.task {
				p.draft.task = s
				p.invalidate()
			}
		case "seed":
			port := p.seedPort()
			p.editor, p.field = nil, ""
			p.draft.seed = starSeed{}
			p.invalidate()
			return p.read(m, "核对本地种子", func(_ context.Context, _ *coreclient.Client) chainMsg {
				seed, _, err := readStarSeed(s, port)
				return chainMsg{err: err, apply: func(p *starChain, _ *coreModel) tea.Cmd {
					p.draft.seed, p.scroll, p.selection = seed, 0, -1
					p.note = "已选择，尚未上传 · R 预检"
					return nil
				}}
			})
		case "path":
			p.editor = nil
			return p.selectDirectory(m, chainDirectory{path: strings.TrimSpace(s), label: "自选项目"})
		case "model":
			if s != "" && !workflow.ValidModel(s) {
				p.note = "请输入完整的 实例/模型键"
				return nil
			}
			p.draft.model = s
			p.invalidate()
			p.show("prepare")
		}
		p.field, p.note, p.editor = "", "", nil
	default:
		before := *e
		e.key(msg)
		if len(e.text) > localipc.MaxInputBytes || starUnsafe(e.text, p.field == "task") {
			*e = before
			p.note = "输入超限或当前字段不支持该字符"
		}
	}
	return nil
}

func (p *starChain) key(m *coreModel, msg tea.KeyPressMsg) tea.Cmd {
	key := strings.ToLower(msg.String())
	if msg.Text != "" && (msg.Mod == 0 || msg.Mod == tea.ModShift) {
		key = strings.ToLower(msg.Text)
	}
	if !p.accessible(m) {
		if key == "esc" || key == "1" {
			m.stars.leave()
			return m.loadStarsList(false)
		}
		return nil
	}
	if p.editor != nil {
		return p.editKey(m, msg)
	}
	if p.page == "graph" && p.graph.form != nil && p.graph.form.editor != nil {
		return p.graphAfter(m, p.graph.key(m, msg))
	}
	if msg.IsRepeat && !slices.Contains([]string{"up", "down", "pgup", "pgdown"}, key) {
		return nil
	}
	switch key {
	case "1":
		m.stars.leave()
		return m.loadStarsList(false)
	case "3":
		p.stop()
		p.armed = false
		p.invalidate()
		if p.page == "confirm" {
			p.show("prepare")
		}
		if p.page == "graph" && p.graph.job != nil {
			p.graph.resume(m)
		}
		if m.starProfiles.pending != nil {
			return m.openStarProfiles()
		}
		panel := m.newProfilePanel(false)
		panel.workspace = p.dir.path
		if p.page == "graph" {
			panel.workspace = p.graph.workspace
		}
		return panel.load(m.ctx)
	}
	if p.page == "graph" {
		return p.graphAfter(m, p.graph.key(m, msg))
	}
	if p.job != nil {
		if key == "esc" {
			p.stop()
			p.note = "已停止后续操作，写入请核实原回执"
			if p.batch != nil {
				p.batch.run = false
			}
		}
		return nil
	}
	if key == "?" || p.help && key == "esc" {
		p.help, p.scroll, p.armed = !p.help, 0, false
		return nil
	}
	if p.help {
		p.move(m, key)
		return nil
	}
	if key == "esc" {
		return p.back(m)
	}
	if key == "r" && m.client.Disconnected() {
		return m.reconnectStars()
	}
	if slices.Contains([]string{"up", "down", "pgup", "pgdown", "home", "end", "ctrl+up", "ctrl+down"}, key) {
		p.move(m, key)
		return nil
	}
	p.note = ""
	switch key {
	case "u":
		if len(p.launches) > 0 {
			p.show("receipt")
		} else {
			p.note = "暂无启动回执"
		}
		return nil
	case "b":
		if p.batch != nil {
			p.show("batch")
		} else {
			p.note = "暂无预设创建记录"
		}
		return nil
	case "w":
		if p.page == "list" || p.page == "prepare" || p.page == "detail" || p.page == "presets" || p.page == "batch" {
			return p.directories(m)
		}
	}
	switch p.page {
	case "list":
		if key == "e" && p.graph != nil && p.graph.locked() {
			return p.editGraph(m, nil, false)
		}
		switch key {
		case "tab", "left", "right", "shift+tab":
			p.scope = driver.Scope(connectCycle(starScopes, string(p.scope), key == "left" || key == "shift+tab"))
			p.archived, p.listFocus = false, 0
			return p.load(m)
		case "a":
			p.archived = !p.archived
			if p.archived && p.scope == "" {
				p.scope = driver.GlobalScope
				return p.load(m)
			}
			p.filterRows()
		case "r":
			return p.load(m)
		case "/":
			p.edit("search", p.filter)
		case "n", "+":
			return p.editGraph(m, nil, false)
		case "g":
			return p.editGraph(m, nil, true)
		case "p":
			p.show("presets")
		case "enter", "d", "e":
			if len(p.shown) == 0 {
				return nil
			}
			r := p.shown[p.listFocus]
			ref := workflow.Ref{Scope: r.Scope, WorkflowID: r.WorkflowID, Revision: r.Revision}
			if key == "e" {
				return p.inspect(m, ref, r.Scope, "edit")
			}
			if key == "enter" && r.State == workflow.Active && r.ShadowedBy == "" && r.Diagnostic == nil {
				return p.inspect(m, ref, "", "prepare")
			}
			return p.inspect(m, ref, r.Scope, "detail")
		}
	case "detail":
		switch key {
		case "e":
			return p.editGraph(m, &p.detail, false)
		case "enter", "r":
			return p.inspect(m, chainRef(p.detail), "", "prepare")
		}
	case "presets":
		if key == "enter" {
			return p.matchPreset(m)
		}
	case "matches":
		switch key {
		case "enter":
			if p.focus < len(p.matches) {
				return p.inspect(m, chainRef(p.matches[p.focus]), "", "prepare")
			}
			return p.propose(m, cmp.Or(p.scope, driver.GlobalScope))
		case "n":
			return p.propose(m, cmp.Or(p.scope, driver.GlobalScope))
		}
	case "propose":
		switch key {
		case "tab", "shift+tab":
			return p.propose(m, driver.Scope(connectCycle(starScopes[1:], string(p.proposal.graph.Scope), key == "shift+tab")))
		case "t":
			p.edit("task", p.draft.task)
		case "s", "enter":
			if key == "enter" && !p.draft.hasTask() {
				p.note = "请先按 T 填写任务，或按 S 只创建"
				return nil
			}
			p.proposal.run = key == "enter"
			p.show("create")
		}
	case "create", "createDir", "confirm":
		switch key {
		case "right":
			p.armed = true
		case "left":
			p.armed = false
		case "enter":
			if !p.armed {
				p.note = "请先核对，再按 → 准备确认"
				return nil
			}
			p.armed = false
			switch p.page {
			case "create":
				return p.beginBatch(m, p.proposal.run)
			case "createDir":
				return p.selectDirectory(m, p.dirs[p.focus])
			default:
				return p.launch(m)
			}
		}
	case "batch":
		return p.batchKey(m, key)
	case "receipt":
		return p.receiptKey(m, key)
	case "dirs":
		switch key {
		case "enter":
			if len(p.dirs) > 0 {
				return p.selectDirectory(m, p.dirs[p.focus])
			}
		case "+", "a":
			p.edit("path", "")
		}
	case "prepare":
		switch key {
		case "a":
			if p.seedPort().PortID == "" {
				p.note = "恒星没有媒体输出端口"
			} else if !m.canDialStarMedia() {
				p.note = starMediaUnavailable
			} else {
				p.edit("seed", "")
			}
		case "x":
			if p.draft.seed.path != "" {
				p.draft.seed = starSeed{}
				p.invalidate()
				p.note = "已移除本次种子"
			}
		case "t":
			p.edit("task", p.draft.task)
		case "m":
			return p.chooseModel(m)
		case "r":
			return p.preflight(m)
		case "s":
			p.draft.share = !p.draft.share
			p.invalidate()
		case "v":
			p.draft.strict = !p.draft.strict
			p.invalidate()
		case "tab", "shift+tab":
			step := 1
			if key == "shift+tab" {
				step = -1
				p.selection = max(0, p.selection)
			}
			p.selection = (p.selection + step + len(p.roles())) % len(p.roles())
			p.scroll = 0
		case "left", "right":
			p.changeIntent(key == "left")
		case "enter":
			return p.review(m)
		case "e":
			return p.editGraph(m, &p.detail, false)
		}
	case "models":
		switch key {
		case "enter":
			p.draft.model = p.models[p.focus]
			p.invalidate()
			p.show("prepare")
		case "i":
			p.edit("model", p.draft.model)
		}
	}
	return nil
}

func (p *starChain) back(m *coreModel) tea.Cmd {
	switch p.page {
	case "list":
		if p.filter != "" {
			p.filter = ""
			p.filterRows()
			return nil
		}
		m.stars.leave()
		return m.loadStarsList(false)
	case "dirs":
		p.show(p.directoryBack)
	case "createDir":
		p.page, p.armed, p.scroll = "dirs", false, 0
	case "create":
		p.show("propose")
	case "confirm", "models":
		p.show("prepare")
	case "matches":
		p.show("presets")
		p.focus = max(0, slices.IndexFunc(chainPresets, func(v chainPreset) bool { return v.key == p.preset.key }))
	case "propose":
		p.show("matches")
	default:
		return p.load(m)
	}
	return nil
}

func (p *starChain) move(m *coreModel, key string) {
	if !p.help && key != "ctrl+up" && key != "ctrl+down" {
		count := -1
		focus := &p.focus
		switch p.page {
		case "list":
			count, focus = len(p.shown), &p.listFocus
		case "dirs":
			count = len(p.dirs)
		case "presets":
			count = len(chainPresets)
		case "models":
			count = len(p.models)
		case "matches":
			count = len(p.matches) + 1
		}
		if count >= 0 {
			*focus = starsMove(key, *focus, count, m.starsPage())
			p.scroll = 0
			return
		}
	}
	page := max(1, m.height-5)
	switch key {
	case "up", "ctrl+up":
		p.scroll--
	case "down", "ctrl+down":
		p.scroll++
	case "pgup":
		p.scroll -= page
	case "pgdown":
		p.scroll += page
	case "home":
		p.scroll = -localipc.MaxInputBytes
	case "end":
		p.scroll = localipc.MaxInputBytes
	}
}
