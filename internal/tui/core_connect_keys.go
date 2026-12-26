package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (m *coreModel) connectKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.connect.panel
	key := msg.String()
	defer m.refresh(false)
	if key == "esc" {
		m.connectBack()
		return nil
	}
	if !p.current(m) {
		// Consume further typing until Esc, including the tail of any paste
		// in progress when the grant or owning conversation changed.
		p.password = coreAnswerEditor{}
		return nil
	}
	if m.connectWaiting() || p.page == "stop" {
		return nil
	}
	if p.page == "receipt" {
		if key == "enter" {
			return m.verifyConnect()
		}
		return nil
	}
	if p.edit != "" {
		p.editKey(msg)
		return nil
	}
	if p.page == "review" || p.page == "query" {
		switch key {
		case "right":
			p.armed = true
		case "left":
			p.armed = false
		case "enter":
			if !p.armed {
				return nil
			}
			if p.page == "query" {
				return m.runConnectQuery()
			}
			return m.submitConnect()
		default:
			m.scrollPanel(&p.scroll, key, p.confirmLines(m.width), []string{""})
		}
		return nil
	}
	rows := p.options()
	p.focus = min(p.focus, len(rows)-1)
	row := rows[p.focus]
	p.note = ""
	switch key {
	case "up", "down", "tab", "shift+tab", "pgup", "pgdown":
		delta := 1
		if key == "pgup" || key == "pgdown" {
			delta = max(1, m.outputAndPanelHeight()-6)
		}
		if key == "up" || key == "shift+tab" || key == "pgup" {
			delta = -delta
		}
		p.focus = max(0, min(len(rows)-1, p.focus+delta))
	case "home":
		p.focus = 0
	case "end":
		p.focus = len(rows) - 1
	case "backspace":
		if row.action == "model" && p.inspection && !p.form.native() && p.form.efforts[row.value] != "" {
			p.form.efforts[row.value] = ""
		}
	case "enter", "space", " ", "left", "right":
		if key == "enter" {
			switch row.action {
			case "product":
				p.newForm(connectProducts[p.focus])
				return nil
			case "instance":
				return p.manageForm(m.ctx, row.value)
			case "manage", "add":
				p.manage, p.focus = !p.manage, 0
				return nil
			case "id", "url", "env", "program", "password", "manual":
				p.edit = row.action
				p.editor = coreAnswerEditor{text: row.value, cursor: len(row.value)}
				if p.edit == "password" {
					p.password = coreAnswerEditor{}
				}
				return nil
			case "account", "browse", "install", "discover":
				p.prepareQuery(row.action, row.value)
				return nil
			case "review":
				p.review()
				return nil
			case "model":
				p.form.selectModel(row.value, true)
				p.review()
				return nil
			}
		}
		p.toggle(row, key)
	}
	return nil
}

func (m *coreModel) connectBack() {
	p := m.connect.panel
	switch {
	case p.job != nil && p.job.kind == "查询":
		p.job.stop()
		p.job = nil
		p.password = coreAnswerEditor{}
		p.note = "已取消查询"
	case p.job != nil || !p.current(m):
		m.closeConnect()
	case p.edit != "":
		if p.edit == "password" {
			p.password = coreAnswerEditor{}
		}
		p.edit, p.editor, p.note = "", coreAnswerEditor{}, ""
	case p.page == "query" || p.page == "review":
		p.page, p.armed, p.note = "form", false, ""
		if p.password.text != "" {
			p.password = coreAnswerEditor{}
			p.note = "已清除密钥，请重新输入"
		}
	case p.page == "form" && !p.repair:
		p.clearCredentials()
		p.form = connectForm{}
		p.page, p.focus, p.note = "choose", p.previous, ""
	default:
		m.closeConnect()
	}
}

func (p *connectPanel) clearCredentials() {
	// Both user-supplied and generated env names belong to the old target.
	p.password, p.form.env = coreAnswerEditor{}, ""
	p.request, p.plan = connectQuery{}, connectPlan{}
}

func (p *connectPanel) resetTarget() {
	p.clearCredentials()
	p.form.resetSource()
}

func connectCycle(values []string, current string, back bool) string {
	i := slices.Index(values, current) + 1
	if back {
		i -= 2
	}
	return values[(i+len(values))%len(values)]
}

func (p *connectPanel) toggle(row connectOption, key string) {
	f := &p.form
	back := key == "left"
	switch row.action {
	case "login":
		f.login = connectCycle([]string{"local", "isolated"}, f.login, back)
		p.resetTarget()
	case "permission":
		f.permission = connectCycle([]string{"full", "approval"}, f.permission, back)
	case "protocol":
		values := connectProtocols
		if f.product.id == "openai" {
			values = values[:2]
		}
		f.protocol = connectCycle(values, f.protocol, back)
		p.resetTarget()
	case "auth":
		choices := []string{"secret", "env", "none"}
		if f.original != nil {
			choices = append(choices, "keep")
			cred := f.original.Options.APIKey
			if cred.Source == "env" && cred.Key != "" && !cred.ProcessOverride && !cred.LocalSet {
				choices = append(choices, "fill")
			}
		}
		f.auth = connectCycle(choices, f.auth, back)
		p.clearCredentials()
		f.remote = nil
		if f.auth == "fill" {
			f.env = f.original.Options.APIKey.Key
		}
	case "bind":
		f.bind = !f.bind
	case "model":
		if key == "left" || key == "right" {
			levels := p.effortChoices(row.value)
			if len(levels) == 0 {
				p.note = "没有可选档位，请核对程序或服务支持"
				return
			}
			f.selectModel(row.value, false)
			f.efforts[row.value] = connectCycle(append([]string{""}, levels...), f.efforts[row.value], back)
		} else {
			f.toggleModel(row.value)
		}
	}
}

func (p *connectPanel) review() {
	if p.repair {
		if !providerconfig.ValidPresetAPIKey(p.password.text) {
			p.note = "请先重新输入密钥"
			return
		}
	} else {
		plan, problem := p.form.plan(p.view, p.items, p.password.text, p.inspection)
		if problem != "" {
			p.note = problem
			return
		}
		p.plan = plan
	}
	p.page, p.armed, p.scroll = "review", false, 0
}

func (p *connectPanel) activeEditor() *coreAnswerEditor {
	if p.edit == "password" {
		return &p.password
	}
	return &p.editor
}

func (m *coreModel) connectPaste(text string) {
	p := m.connect.panel
	if !p.current(m) {
		p.password = coreAnswerEditor{}
		m.refresh(false)
		return
	}
	if p.edit == "" || p.job != nil {
		return
	}
	defer m.refresh(false)
	if !connectLine(text) || p.edit == "password" && !providerconfig.ValidPresetAPIKey(text) {
		p.note = "仅接受单行输入，请核对内容后再粘贴"
		return
	}
	if p.edit == "url" && strings.ContainsAny(text, "?#@") {
		p.note = "基址不能包含登录信息、查询参数或片段"
		return
	}
	p.activeEditor().insert(text)
	p.note = ""
}

func (p *connectPanel) editKey(msg tea.KeyPressMsg) {
	e := p.activeEditor()
	p.note = ""
	switch msg.String() {
	case "ctrl+u":
		*e = coreAnswerEditor{}
	case "enter":
		if p.note = p.acceptEdit(e.text); p.note == "" {
			p.edit, p.editor = "", coreAnswerEditor{}
		}
	case "tab", "shift+enter", "ctrl+j":
	default:
		if connectLine(msg.Text) {
			e.key(msg)
		}
	}
}

func (p *connectPanel) acceptEdit(text string) string {
	f := &p.form
	switch p.edit {
	case "password":
		if !providerconfig.ValidPresetAPIKey(text) {
			return "密钥不能为空，不接受引用、控制字符或首尾空白"
		}
		if f.original == nil {
			f.remote = nil
		}
	case "manual":
		if !driver.SelectionValue(text) || !connectLine(text) || !f.native() && !driver.ValidOfficialText(text) {
			return "请输入有效模型 ID，不含路径、控制字符或首尾空白"
		}
		if !slices.Contains(f.manual, text) {
			f.manual = append(f.manual, text)
		}
		f.selectModel(text, true)
	case "env":
		if !connectEnvName.MatchString(text) {
			return "请只填写有效的环境变量名"
		}
		f.env = text
	case "id":
		if problem := f.validateID(text, p.items); problem != "" {
			return problem
		}
		if f.id != text {
			f.id = text
			p.resetTarget()
		}
	case "program":
		if !f.validProgram(text) {
			return "请填写绝对路径或该产品的默认程序名，不含 .. 路径段"
		}
		if f.program != text {
			f.program = text
			p.resetTarget()
		}
	case "url":
		if !connectAddress(text) {
			return "请输入 HTTP(S) 基址，不含登录信息、查询参数或片段"
		}
		if f.address != text {
			f.address = text
			p.resetTarget()
		}
	}
	return ""
}
