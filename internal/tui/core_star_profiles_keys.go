package tui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) starProfilePaste(text string) {
	p := m.starProfiles.panel
	if p.current(m) && p.editor != nil && !p.help && p.job == nil {
		p.insert(text)
	}
}

func (p *starProfilePanel) insert(text string) {
	if !utf8.ValidString(text) || len(text)+len(p.editor.text) > agentprofile.MaxProfileBytes {
		p.note = "内容过长或编码无效，未插入"
		return
	}
	if p.field == "prompt" {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if starSensitive(text) || starUnsafe(text, p.field == "prompt") {
		p.note = "含疑似凭据、控制符或不适用的换行，未插入"
		return
	}
	p.editor.insert(text)
	p.note = ""
}

func (p *starProfilePanel) editorKey(msg tea.KeyPressMsg) {
	switch key := msg.String(); key {
	case "esc":
		p.form.manualDriver = ""
		p.field, p.editor, p.note = "", nil, ""
	case "enter":
		if starSensitive(p.editor.text) || starUnsafe(p.editor.text, p.field == "prompt") {
			p.note = "请先移除疑似凭据、控制符或不适用的换行"
			return
		}
		p.commitField()
	case "ctrl+u":
		*p.editor = coreAnswerEditor{}
		p.note = ""
	case "ctrl+j", "shift+enter":
		if p.field == "prompt" {
			p.insert("\n")
		}
	case "tab", "shift+tab":
		return
	default:
		if msg.Text != "" {
			p.insert(msg.Text)
		} else {
			p.editor.key(msg)
		}
	}
}

func (m *coreModel) starProfileKey(msg tea.KeyPressMsg) tea.Cmd {
	p, key := m.starProfiles.panel, msg.String()
	m.motion.key(key)
	if msg.IsRepeat {
		switch key {
		case "up", "down", "pgup", "pgdown":
		default:
			if p.editor == nil {
				return nil
			}
		}
	}
	if !p.current(m) {
		if key == "esc" {
			m.closeStarProfiles()
		}
		return nil
	}
	if m.stars.open && !p.picker && p.graph == nil && p.page == "list" && p.editor == nil && !p.help {
		switch key {
		case "1", "2", "f4":
			m.closeStarProfiles()
			if key == "2" && m.stars.chains.panel != nil {
				return nil
			}
			return m.starsKey(msg)
		}
	}
	if p.job != nil {
		if key == "esc" {
			if p.page == "form" || p.page == "detail" {
				p.job.stop()
				p.job = nil
			} else {
				m.closeStarProfiles()
			}
		}
		return nil
	}
	if p.editor != nil {
		p.editorKey(msg)
		return nil
	}
	key = strings.ToLower(key)
	if key == "?" || key == "shift+?" || msg.Text == "?" || key == "esc" && p.help {
		p.help, p.scroll, p.armed = !p.help, 0, false
		return nil
	}
	if p.help {
		m.scrollStarProfile(p, key)
		return nil
	}
	if key == "esc" {
		return m.starProfileBack(p)
	}
	if key == "x" && p.picker && p.page == "stop" && m.selections[""].profile != nil {
		m.clearStarProfile()
		return nil
	}
	if key == "r" && p.page != "receipt" && m.client.Disconnected() {
		p.note = "正在重新连接，请重新打开后核实"
		return m.reconnectStars()
	}
	page := m.starProfilePage()
	switch p.page {
	case "list":
		return m.starProfileListKey(p, key, page)
	case "presets":
		if key == "enter" {
			preset := starProfilePresets[p.focus]
			if i := preset.existing(p.all); i >= 0 {
				p.filter, p.state, p.kind, p.origin = "", "", "", ""
				p.applyFilter()
				p.page, p.listFocus = "list", i
				return p.inspect(m.ctx)
			}
			p.createProfile(preset.draft(preset.names[0]))
			p.note = "预设默认关闭，核对后保存才会创建"
		} else {
			p.focus = starsMove(key, p.focus, len(starProfilePresets), page)
		}
	case "detail":
		switch key {
		case "r":
			return p.inspect(m.ctx)
		case "s":
			if p.picker {
				m.chooseStarProfile(p)
			}
		case "e", "c", "a", "d", "delete":
			if !p.canManage(m, localipc.ProfileSave) {
				p.note = "此处不可修改。请用持久 Core 打开群星角色管理"
				return nil
			}
			switch key {
			case "e", "c":
				p.editExisting(key == "c")
			case "a":
				if p.detail.Profile.State == agentprofile.Archived {
					p.editExisting(false)
					p.form.profile.State = agentprofile.Active
					p.reviewChange(localipc.ProfileSave)
				} else {
					p.reviewChange(localipc.ProfileArchive)
				}
			default:
				p.reviewChange(localipc.ProfileDelete)
			}
		default:
			m.scrollStarProfile(p, key)
		}
	case "form":
		p.note = ""
		return p.formKey(m.ctx, key, page)
	case "roles":
		if key == "enter" {
			p.form.profile.Role = p.form.roles[p.focus]
			p.page, p.focus = "form", p.form.fromRow
		} else {
			p.focus = starsMove(key, p.focus, len(p.form.roles), page)
		}
	case "models":
		if key == "enter" {
			p.selectModel()
		} else {
			p.focus = starsMove(key, p.focus, len(p.form.models), page)
		}
	case "compare":
		if key == "b" && p.form.base != localipc.ProfileAbsent && p.form.latest.Profile.State == p.form.baseState {
			p.detail = p.form.latest
			p.check, p.checkNote = localipc.ProfilePreflightResult{}, "基准已更改，请刷新后重新预检"
			p.form.base, p.form.conflict = p.detail.Revision, false
			p.page, p.note = "form", "已手动改用新基准，请再次核对完整替换内容"
		} else {
			m.scrollStarProfile(p, key)
		}
	case "review", "manual":
		switch key {
		case "right":
			p.armed = true
		case "left":
			p.armed = false
		case "enter":
			if !p.armed {
				return nil
			}
			if p.page == "manual" {
				w := m.starProfiles.pending
				if w != nil && w.job == nil && w.workspace == p.workspace {
					m.starProfiles.pending = nil
					if w.selection.profile != nil {
						w.selection.profile.stale = true
					}
					p.page, p.note, p.scroll = "stop", "已按人工核实解除本笔锁定，未重发。请核对草稿与会话", 0
					m.refresh(false)
				}
				return nil
			}
			return m.submitStarProfile(p, p.action)
		default:
			m.scrollStarProfile(p, key)
		}
	case "receipt":
		switch key {
		case "enter", "r":
			return m.verifyStarProfile(p)
		case "v":
			w := m.starProfiles.pending
			if w != nil && w.job == nil && w.workspace == p.workspace {
				p.page, p.armed, p.scroll, p.note = "manual", false, 0, ""
			}
		default:
			m.scrollStarProfile(p, key)
		}
	case "saved":
		if key == "enter" {
			return p.load(m.ctx)
		}
		m.scrollStarProfile(p, key)
	default:
		m.scrollStarProfile(p, key)
	}
	return nil
}

func (m *coreModel) starProfileListKey(p *starProfilePanel, key string, page int) tea.Cmd {
	switch key {
	case "/":
		p.editField("search", p.filter)
	case "enter":
		if len(p.rows) > 0 {
			return p.inspect(m.ctx)
		}
	case "r":
		return p.load(m.ctx)
	case "x":
		if p.picker {
			m.clearStarProfile()
		}
	case "tab", "shift+tab", "left", "right":
		if !p.picker {
			p.scope = driver.Scope(connectCycle(starScopes, string(p.scope), key == "left" || key == "shift+tab"))
			p.state = ""
			return p.load(m.ctx)
		}
	case "n", "p":
		if !p.canManage(m, localipc.ProfileSave) {
			p.note = "新建角色需要持久 Core 的管理权限"
			return nil
		}
		if key == "p" {
			p.page, p.focus, p.note = "presets", 0, ""
		} else {
			v := starProfilePresets[0].draft("")
			v.InitialPrompt, v.DisplayName = "", ""
			p.createProfile(v)
		}
	case "u":
		if !p.picker {
			return p.loadUsage(m.ctx)
		}
	case "k", "a", "o":
		if p.picker {
			return nil
		}
		switch key {
		case "k":
			p.kind = agentprofile.Kind(connectCycle([]string{"", "star", "planet"}, string(p.kind), false))
		case "a":
			if p.scope == "" {
				p.note = "归档仅在物理层显示，请按 Tab 切换"
				return nil
			}
			p.state = agentprofile.State(connectCycle([]string{"", "active", "archived"}, string(p.state), false))
		case "o":
			p.origin = connectCycle([]string{"", "quick", "review", "fix", "delivery", "fullstack", "docs", "-"}, p.origin, false)
		}
		p.note = ""
		p.applyFilter()
	default:
		p.listFocus = starsMove(key, p.listFocus, len(p.rows), page)
	}
	return nil
}

func (m *coreModel) starProfileBack(p *starProfilePanel) tea.Cmd {
	p.scroll, p.note, p.armed = 0, "", false
	switch p.page {
	case "manual":
		p.page = "receipt"
	case "detail", "usage", "presets":
		p.page = "list"
		p.detail, p.check = localipc.ProfileGetResult{}, localipc.ProfilePreflightResult{}
	case "models", "roles":
		p.page, p.focus = "form", p.form.fromRow
	case "form":
		if p.graph != nil {
			m.closeStarProfiles()
			return nil
		}
		p.page, p.form = p.form.back, starProfileForm{}
		p.focus = 0
	case "compare":
		p.page = "form"
	case "review":
		if p.action == localipc.ProfileSave {
			p.page = "form"
		} else {
			p.page = "detail"
		}
	case "saved":
		return p.load(m.ctx)
	default:
		m.closeStarProfiles()
	}
	return nil
}

func (m *coreModel) scrollStarProfile(p *starProfilePanel, key string) {
	page := m.starProfilePage()
	p.scroll = starsMove(key, p.scroll, max(1, len(m.starProfileLines(p))-page+1), page)
}
