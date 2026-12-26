package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (m *coreModel) connectKey(msg tea.KeyPressMsg) tea.Cmd {
	tr := m.ui().text
	p := m.connect.panel
	key := msg.String()
	defer m.refresh(false)
	if msg.IsRepeat && (key == "enter" || key == "esc" || key == "ctrl+u" || p.page == "review" || p.page == "query" || p.page == "unlock") {
		return nil
	}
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
		if w := m.connect.pending; key == "ctrl+u" && w.job == nil && w.late == nil && w.query.RequestID != "" {
			p.manualReceipt, p.page, p.armed, p.scroll = w, "unlock", false, 0
		}
		return nil
	}
	if p.page == "report" {
		m.scrollPanel(&p.scroll, key, m.connectReportLines(), []string{""})
		return nil
	}
	if p.edit != "" {
		p.editKey(msg)
		return nil
	}
	if p.page == "review" || p.page == "query" || p.page == "unlock" {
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
			if p.page == "unlock" {
				if w := m.connect.pending; w == p.manualReceipt && w.job == nil {
					m.connect.pending = nil
					p.manualReceipt, p.page, p.note = nil, "stop", tr("已按人工核实解除本笔锁定，未重发或选用", "Manually verified and unlocked this write. No resend or model selection.")
				}
				return nil
			}
			return m.submitConnect()
		default:
			m.scrollPanel(&p.scroll, key, p.confirmLines(m.width, m.ui()), []string{""})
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
	case "f2":
		if row.action == "model" {
			return p.readModel(m.ctx, row.value)
		}
	case "backspace":
		if row.action == "model" && (p.inspection || p.form.acp()) && !p.form.native() && p.form.efforts[row.value] != "" {
			p.form.efforts[row.value] = ""
		}
	case "enter", "space", " ", "left", "right":
		if key == "enter" {
			switch row.action {
			case "acp":
				p.newForm(connectACP)
				return nil
			case "product":
				p.newForm(connectProducts[p.focus])
				return nil
			case "instance":
				return p.manageForm(m.ctx, row.value)
			case "manage", "add":
				p.manage, p.focus = !p.manage, 0
				return nil
			case "id", "url", "env", "program", "password", "manual", "display", "path", "version", "args",
				"name", "wireID", "temperature", "contextWindow", "maxTokens", "context", "output", "reasoningEffort",
				"role", "serverID", "command", "serverURL", "timeout", "serverArgs", "allowTools", "denyTools", "replacement", "ref", "newRef":
				p.edit = row.action
				value := row.value
				switch p.edit {
				case "password":
					p.password = coreAnswerEditor{}
				case "ref", "newRef":
					p.refName, value = row.value, ""
				case "serverArgs":
					if p.server.args != nil {
						value = connectList(p.server.args)
					}
				case "replacement":
					p.refName, value = row.value, p.remove.replacements[row.value]
				}
				if !p.rejectPrivateInput(value, "") {
					p.editor = coreAnswerEditor{text: value, cursor: len(value)}
				}
				return nil
			case "account", "browse", "install", "discover", "inspectACP", "probe":
				p.prepareQuery(row.action, row.value)
				return nil
			case "review", "saveOnly":
				p.review(row.action == "saveOnly")
				return nil
			case "model":
				p.form.selectModel(row.value, true)
				p.review(false)
				return nil
			case "advanced":
				return p.readModel(m.ctx, row.value)
			case "saveModel":
				p.reviewModel()
				return nil
			case "removeProvider":
				p.beginRemoval("")
				return nil
			case "removeModel":
				p.beginRemoval(p.model.key)
				return nil
			case "delete":
				p.reviewRemoval()
				return nil
			case "back":
				m.connectBack()
				return nil
			case "credential":
				p.openCredential(row.value)
				return nil
			case "setKey", "deleteKey":
				p.reviewCredential(row.action == "deleteKey")
				return nil
			case "roles", "mcp":
				return p.readSection(m.ctx, row.action == "mcp")
			case "permissions":
				p.openReport(nil)
				return nil
			case "addRole":
				p.reviewRole()
				return nil
			case "mcpEnabled":
				on := !p.view.MCP.Enabled
				p.reviewOps("MCP 总开关 · "+connectOn(on), "全部服务", []providerconfig.Operation{{Op: "set_mcp", Fields: providerconfig.Fields{"enabled": on}}},
					tr("影响本机所有项目。开启后，已启用服务可在后续轮次按权限启动程序或联网。", "Affects all local projects. Once enabled, active servers may launch programs or go online in future turns as permitted."))
				return nil
			case "server":
				p.openServer(row.value)
				return nil
			case "saveServer":
				p.reviewServer()
				return nil
			case "deleteServer":
				p.reviewOps("删除 MCP 服务", p.server.id, []providerconfig.Operation{{Op: "delete_mcp_server", ServerID: p.server.id}},
					tr("删除本机所有项目共用的服务、参数、过滤和认证引用。原配置中的明文无法恢复，保留本地 env。", "Remove this shared server, arguments, filters and credential references for all local projects. Plaintext in the configuration cannot be recovered. Local env is kept."))
				return nil
			}
		}
		p.toggle(row, key)
	}
	return nil
}

func (m *coreModel) connectBack() {
	tr := m.ui().text
	p := m.connect.panel
	switch {
	case p.job != nil && p.job.kind == "查询":
		p.job.stop()
		p.job = nil
		p.password = coreAnswerEditor{}
		p.note = tr("已取消查询", "Query cancelled.")
	case p.job != nil || !p.current(m):
		m.closeConnect()
	case p.edit != "":
		if p.edit == "password" {
			p.password = coreAnswerEditor{}
		}
		p.edit, p.editor, p.note, p.editBlocked = "", coreAnswerEditor{}, "", false
	case p.page == "unlock":
		p.manualReceipt, p.page, p.armed = nil, "receipt", false
	case p.page == "query" || p.page == "review" || p.page == "report":
		p.page, p.armed, p.note = p.from, false, ""
		p.report = nil
		if p.password.text != "" {
			p.password = coreAnswerEditor{}
			p.note = tr("已清除密钥，请重新输入", "Key cleared. Enter it again.")
		}
	case p.page == "remove":
		p.page, p.focus, p.note = "form", p.remove.focus, ""
		if p.remove.key != "" {
			p.page = "advanced"
		}
		p.remove = connectRemoval{}
	case p.page == "advanced" || p.page == "credential" || p.page == "server":
		if p.page == "server" {
			p.page = "mcp"
		} else {
			p.page = "form"
		}
		p.password, p.model, p.server = coreAnswerEditor{}, connectModelEdit{}, connectServer{}
		p.focus, p.note = p.sectionFocus, ""
	case (p.page == "form" || p.page == "mcp" || p.page == "roles") && !p.repair:
		p.clearCredentials()
		p.form = connectForm{}
		p.role = ""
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
	if f := &p.form; f.native() {
		f.headers.reset()
		if f.original != nil {
			f.auth = "choose"
			p.note = p.lang.text("目标变更，已移除原认证与请求头，请重选", "Target changed. Authentication and headers cleared. Choose again.")
		}
	}
	p.form.resetSource()
}

func connectCycle(values []string, current string, back bool) string {
	i := slices.Index(values, current)
	if i < 0 {
		if back {
			return values[len(values)-1]
		}
		return values[0]
	}
	i++
	if back {
		i -= 2
	}
	return values[(i+len(values))%len(values)]
}

func (p *connectPanel) toggle(row connectOption, key string) {
	tr := p.lang.text
	f := &p.form
	back := key == "left"
	if p.page == "advanced" {
		p.model.toggle(row.action, back)
		return
	}
	switch row.action {
	case "enabled":
		f.enabled = !f.enabled
		if !f.enabled {
			f.bind = false
			p.password = coreAnswerEditor{}
			f.remote = nil
		}
	case "usage":
		f.usage = !f.usage
	case "trust":
		f.trusted = !f.trusted
	case "acpMode":
		f.mode = connectCycle(append([]string{""}, f.modes...), f.mode, back)
	case "format":
		f.format = connectCycle(connectFormats, f.format, back)
	case "serverEnabled":
		p.server.enabled = !p.server.enabled
	case "transport":
		p.server.cycle(back)
	case "replacement":
		p.cycleReplacement(row.value, back)
	case "login":
		f.login = connectCycle([]string{"local", "isolated"}, f.login, back)
		p.resetTarget()
	case "permission":
		f.permission = connectCycle([]string{"full", "approval"}, f.permission, back)
	case "protocol":
		values := connectProtocols
		if f.original == nil && f.product.id == "openai" {
			values = values[:2]
		}
		f.protocol = connectCycle(values, f.protocol, back)
		p.resetTarget()
	case "auth":
		choices := []string{"secret", "env", "none"}
		if f.original != nil && !f.endpointChanged() {
			choices = append(choices, "keep")
			cred := f.original.Options.APIKey
			if cred.Source == "env" && connectVariable(cred.Key) && !cred.ProcessOverride && !cred.LocalSet {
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
			if f.aliases[row.value] != "" {
				p.note = tr("请按 F2 编辑实际模型键", "Press F2 to edit the actual model key.")
				return
			}
			levels := p.effortChoices(row.value)
			if len(levels) == 0 {
				p.note = tr("没有可选档位，请核对程序或服务支持", "No effort levels available. Check program or service support.")
				return
			}
			f.selectModel(row.value, false)
			f.efforts[row.value] = connectCycle(append([]string{""}, levels...), f.efforts[row.value], back)
			if row.value == f.observedModel && f.efforts[row.value] != "" {
				f.levels[row.value] = levels
			}
		} else if f.native() && f.original != nil && slices.ContainsFunc(p.items, func(item localipc.CatalogItem) bool { return item.Model == f.id+"/"+row.value }) {
			p.note = tr("已保存的直连模型请按 F2 后删除并处理绑定", "Press F2 to remove a saved API model and review its assignments.")
		} else {
			f.toggleModel(row.value)
		}
	}
}

func (p *connectPanel) review(onlySave bool) {
	if p.repair {
		if !providerconfig.ValidPresetAPIKey(p.password.text) {
			p.note = p.lang.text("请先重新输入密钥", "Re-enter the key first.")
			return
		}
	} else {
		plan, problem := p.form.buildPlan(p.view, p.items, p.password.text, p.inspection, onlySave)
		if problem != "" {
			p.note = problem
			return
		}
		p.plan = plan
	}
	p.reviewPlan(p.plan)
}

func (p *connectPanel) activeEditor() *coreAnswerEditor {
	if p.edit == "password" {
		return &p.password
	}
	return &p.editor
}

// A terminal can deliver a paste as individual key presses. Once a
// credential is detected, do not accept its remaining bytes as a new value.
func (p *connectPanel) rejectPrivateInput(text, inserted string) bool {
	if !connectPrivateInput(p.edit, text) && (inserted == "" || inserted == text || !connectPrivateInput(p.edit, inserted)) {
		return false
	}
	p.editor, p.editBlocked = coreAnswerEditor{}, true
	p.note = p.lang.connectPrivateNote() + p.lang.text("Ctrl+U 重新输入，Esc 取消。", " Ctrl+U to start over, Esc to cancel.")
	return true
}

func (m *coreModel) connectPaste(text string) {
	tr := m.ui().text
	p := m.connect.panel
	if !p.current(m) {
		p.password = coreAnswerEditor{}
		m.refresh(false)
		return
	}
	if p.edit == "" || p.editBlocked || p.job != nil {
		return
	}
	defer m.refresh(false)
	if !connectLine(text) || p.edit == "password" && !providerconfig.ValidPresetAPIKey(text) {
		p.note = tr("仅接受单行输入，请核对内容后再粘贴", "One line only. Check the text before pasting.")
		return
	}
	if (p.edit == "url" || p.edit == "serverURL" || p.edit == "path") && strings.ContainsAny(text, "?#@") {
		p.note = tr("基址不能包含登录信息、查询参数或片段", "Base URL cannot include credentials, query or fragment.")
		return
	}
	next := *p.activeEditor()
	next.insert(text)
	if p.rejectPrivateInput(next.text, text) {
		return
	}
	switch p.edit {
	case "env", "ref":
		if !connectEnvName.MatchString(next.text) {
			p.note = tr("只可粘贴环境变量名，实际值请在掩码框中输入", "Paste only a variable name. Enter the value in the masked field.")
			return
		}
	case "newRef":
		var check connectRefs
		if problem := check.edit("", next.text, p.page == "server" && p.server.local(), p.lang); problem != "" {
			p.note = problem
			return
		}
	}
	*p.activeEditor() = next
	p.note = ""
}

func (p *connectPanel) editKey(msg tea.KeyPressMsg) {
	if p.editBlocked && msg.String() != "ctrl+u" {
		return
	}
	e := p.activeEditor()
	p.note = ""
	switch msg.String() {
	case "ctrl+u":
		*e, p.editBlocked = coreAnswerEditor{}, false
	case "enter":
		if p.note = p.acceptEdit(e.text); p.note == "" {
			p.edit, p.editor = "", coreAnswerEditor{}
		}
	case "tab", "shift+enter", "ctrl+j":
	default:
		if connectLine(msg.Text) {
			next := *e
			next.key(msg)
			if !p.rejectPrivateInput(next.text, msg.Text) {
				*e = next
			}
		}
	}
}

func (p *connectPanel) acceptEdit(text string) string {
	tr := p.lang.text
	f := &p.form
	if !connectLine(text) {
		return tr("仅接受不含控制字符的单行文本", "Use a single line without control characters.")
	}
	if connectPrivateInput(p.edit, text) {
		return p.lang.connectPrivateNote()
	}
	if p.page == "advanced" {
		return p.model.accept(p.edit, text, p.lang)
	}
	switch p.edit {
	case "display":
		f.display = strings.TrimSpace(text)
	case "path":
		if text != "" && (!strings.HasPrefix(text, "/") || strings.HasPrefix(text, "//") || strings.ContainsAny(text, "?#@\\ ")) {
			return tr("请使用以 / 开头的请求路径，留空恢复默认", "Start the request path with / or leave blank for the default.")
		}
		if f.path != text {
			f.path = text
			p.resetTarget()
		}
	case "version":
		f.version = text
	case "args":
		args, problem := p.lang.connectReadList(text, false)
		if problem != "" {
			return problem
		}
		if f.keepsPrivateArgs() || !slices.Equal(f.args, args) {
			f.args = args
			p.resetTarget()
		}
	case "ref", "newRef":
		if problem := p.refs().edit(p.refName, text, p.page == "server" && p.server.local(), p.lang); problem != "" {
			return problem
		}
		if p.page == "form" {
			p.password = coreAnswerEditor{}
			f.remote = nil
		}
	case "role":
		p.role = text
	case "replacement":
		if !p.canReplace(p.refName, text) {
			return tr("请指定其他已启用的完整模型引用。主模型不可清空", "Enter another enabled model’s full reference. Main model is required.")
		}
		p.remove.replacements[p.refName] = text
	case "serverID", "command", "serverURL", "serverArgs", "allowTools", "denyTools", "timeout":
		return p.server.edit(p.edit, text, p.lang)
	case "password":
		if !providerconfig.ValidPresetAPIKey(text) {
			return tr("密钥不能为空，不接受引用、控制字符或首尾空白", "Enter a key without references, control characters or surrounding spaces.")
		}
		if f.original == nil {
			f.remote = nil
		}
	case "manual":
		if !driver.SelectionValue(text) || !connectLine(text) || !f.native() && !driver.ValidOfficialText(text) {
			return tr("请输入有效模型 ID，不含路径、控制字符或首尾空白", "Enter a valid model ID without paths, control characters or surrounding spaces.")
		}
		if !slices.Contains(f.manual, text) {
			f.manual = append(f.manual, text)
		}
		f.selectModel(text, true)
	case "env":
		if !connectVariable(text) {
			return tr("请只填写有效的环境变量名", "Enter a valid environment variable name only.")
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
			return tr("请填写绝对路径或该产品的默认程序名，不含 .. 路径段", "Use an absolute path without .. segments or the product’s default command.")
		}
		if f.program != text {
			if f.acp() && f.program != "" {
				f.args = []string{}
			}
			f.program = text
			p.resetTarget()
		}
	case "url":
		if !connectAddress(text) {
			return tr("请输入 HTTP(S) 基址，不含登录信息、查询参数或片段", "Enter an HTTP(S) base URL without credentials, query or fragment.")
		}
		if f.address != text {
			f.address = text
			p.resetTarget()
		}
	}
	return ""
}
