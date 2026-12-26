package tui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) sessionDirectoryKey(msg tea.KeyPressMsg) tea.Cmd {
	d := m.directory
	key := strings.ToLower(msg.String())
	move := key == "up" || key == "down" || key == "pgup" || key == "pgdown" || key == "home" || key == "end"
	if msg.IsRepeat && !move && d.edit == "" {
		return nil
	}
	switch key {
	case "ctrl+s":
		m.closePanel()
		return nil
	case "f4":
		m.closePanel()
		return m.openStars()
	case "esc":
		switch {
		case d.edit != "" || d.confirm != nil || d.help || d.detail || d.read != nil:
			d.leave()
		case d.filter != "":
			d.leave()
			d.filter = ""
			m.filterSessionDirectory()
		case d.page != sessionActive:
			return m.sessionPage(sessionActive)
		case d.fromRecent:
			return m.openSessions()
		default:
			m.closePanel()
		}
		return nil
	}
	if d.edit != "" {
		return m.sessionEditorKey(msg)
	}
	if d.help || d.detail || d.confirm != nil {
		if move {
			d.scroll = starsMove(key, d.scroll, max(1, len(m.sessionDetailLines())-m.starsPage()+1), m.starsPage())
		} else if c := d.confirm; c != nil {
			switch key {
			case "right", "left":
				c.armed = key == "right"
			case "enter":
				return m.confirmSessionChange()
			}
		}
		return nil
	}
	switch key {
	case "tab", "shift+tab", "right", "left":
		step := 1
		if key == "left" || key == "shift+tab" {
			step = -1
		}
		return m.sessionPage((min(d.page, sessionFailures) + step + 4) % 4)
	case "w":
		return m.sessionPage(sessionProjects)
	case "t":
		return m.sessionPage(sessionTodo)
	case "f":
		return m.sessionPage(sessionFailures)
	case "u":
		return m.sessionPage(sessionReceipts)
	case "c":
		return m.sessionPage(sessionCleanup)
	case "?":
		d.leave()
		d.help = true
		return nil
	}
	if d.read != nil {
		return nil
	}
	r := d.selected()
	if move {
		next := starsMove(key, d.focus, len(d.rows), m.starsPage())
		if next != d.focus {
			d.leave()
			d.focus = next
		}
		return nil
	}
	if key == "r" && m.client.Disconnected() {
		if m.cfg.Persistent && m.cfg.Redial != nil && m.work == nil && m.resume == nil && m.stream == nil {
			d.leave()
			d.note = m.ui().text("正在重新连接，原请求仍锁定", "Reconnecting. Original requests remain locked.")
			m.phase = coreReconnecting
			return m.advance()
		}
		d.note = m.ui().text("连接不可用，请等待重连", "Connection unavailable. Wait for reconnection.")
		return nil
	}
	if !m.sessionOnline() {
		d.note = m.ui().text("目录不可用，请核对连接与权限 · R 重连", "Directory unavailable. Check connection and permissions · R reconnect")
		return nil
	}
	if key == "space" && r.workspace != "" {
		d.leave()
		d.detail = true
		return nil
	}
	if d.page == sessionReceipts || d.page == sessionCleanup {
		return m.sessionReceiptKey(key, r)
	}
	switch key {
	case "r":
		if (d.page == sessionTodo || d.page == sessionFailures) && r.workspace != "" {
			d.workspace = r.workspace
		}
		return m.loadSessionPage(false)
	case "m":
		if d.page == sessionActive || d.page == sessionArchived || d.page == sessionProjects {
			return m.loadSessionPage(true)
		}
	case "/":
		d.leave()
		d.edit, d.editor = "/", coreAnswerEditor{text: d.filter, cursor: len(d.filter)}
	case "n":
		path := d.workspace
		if d.page == sessionProjects {
			path = r.workspace
		}
		if d.page == sessionProjects || d.page == sessionActive || d.page == sessionArchived {
			return m.switchWorkspace(path, CoreTarget{})
		}
	case "i":
		if d.page == sessionActive || d.page == sessionArchived {
			d.leave()
			d.edit = "i"
		}
	case "enter":
		if r.workspace == "" {
			return nil
		}
		if d.page == sessionProjects {
			d.workspace = r.workspace
			return m.sessionPage(sessionActive)
		}
		return m.readSessionTarget(r, CoreTarget{TreeID: r.TreeID}, nil)
	case "f2", "p", "a", "d", "delete":
		if r.TreeID == "" || d.page != sessionActive && d.page != sessionArchived {
			return nil
		}
		if key == "f2" {
			if !m.canChangeSession(&sessionConfirm{entry: r, method: localipc.RenameRoot}) {
				d.note = m.ui().text("仅可改名空闲、未归档且无待核实写入的会话", "Rename only idle, unarchived sessions with no unverified writes.")
				return nil
			}
			d.leave()
			d.edit = key
			if !starSensitive(r.Title) && !starUnsafe(r.Title, false) {
				d.editor = coreAnswerEditor{text: r.Title, cursor: len(r.Title)}
			}
			return nil
		}
		return m.prepareSessionChange(key, "")
	}
	return nil
}

func (m *coreModel) sessionReceiptKey(key string, r sessionEntry) tea.Cmd {
	d, w := m.directory, r.write
	if w == nil {
		return nil
	}
	if !m.receiptAvailable(w) || w.job != nil {
		d.note = m.ui().text("请等待原请求完成或核对权限", "Wait for the original request or check permissions.")
		return nil
	}
	switch key {
	case "r", "enter":
		if d.page == sessionReceipts {
			d.leave()
			return m.sessionWriteCommand(w, nil)
		}
		if key == "enter" && !m.sessionBook.locked(w.target.TreeID) {
			d.leave()
			d.confirm = &sessionConfirm{entry: r, method: localipc.DeleteRoot, label: m.ui().text("继续清理", "Resume cleanup"), original: w}
		} else {
			d.note = m.ui().text("按 Enter 核对续清，若结果未知请先按 U 核实", "Enter review cleanup. For unknown results, press U to verify first.")
		}
	case "v":
		d.leave()
		d.confirm = &sessionConfirm{entry: r, label: m.ui().text("人工核实", "Verify manually"), original: w, manual: true}
	}
	return nil
}

func (d *sessionDirectory) paste(text string) {
	if d.edit != "" {
		next := d.editor
		next.insert(text)
		d.acceptEditor(next)
	}
}

func (d *sessionDirectory) acceptEditor(next coreAnswerEditor) {
	switch {
	case !utf8.ValidString(next.text) || starUnsafe(next.text, false) || starSensitive(next.text):
		d.editor = coreAnswerEditor{}
		d.note = "检测到控制符、无效文字或疑似凭据，输入已清除"
	case len(next.text) > 512:
		d.note = "输入过长"
	default:
		d.editor, d.note = next, ""
	}
}

func (m *coreModel) sessionEditorKey(msg tea.KeyPressMsg) tea.Cmd {
	d := m.directory
	switch msg.String() {
	case "ctrl+u":
		d.acceptEditor(coreAnswerEditor{})
	case "enter":
		text := d.editor.text
		switch d.edit {
		case "/":
			d.leave()
			d.filter, d.focus = strings.TrimSpace(text), 0
			m.filterSessionDirectory()
		case "i":
			fields := strings.Fields(text)
			if len(fields) == 0 || len(fields) > 2 || !coreID.MatchString(fields[0]) || len(fields) == 2 && !coreID.MatchString(fields[1]) {
				d.note = m.ui().text("请输入完整会话 ID [轮次 ID]，均为 32 位小写十六进制", "Enter full session ID [turn ID]. Each is 32 lowercase hex digits.")
				return nil
			}
			target := CoreTarget{TreeID: fields[0]}
			if len(fields) == 2 {
				target.RunID = fields[1]
			}
			return m.switchWorkspace(d.workspace, target)
		case "f2":
			return m.prepareSessionChange("f2", text)
		}
	default:
		next := d.editor
		next.key(msg)
		d.acceptEditor(next)
	}
	return nil
}
