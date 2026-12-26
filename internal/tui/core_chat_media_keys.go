package tui

import (
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (p *chatMediaPanel) editingPath() bool { return p.page == "add" || p.page == "save" }

func (p *chatMediaPanel) editPath(next coreAnswerEditor) {
	if next.text != "" && !chatMediaPathOK(next.text) {
		p.note = p.lang.text("路径含控制符、疑似凭据或超过 4096 字节", "Path contains controls, possible secrets or exceeds 4096 bytes.")
		return
	}
	p.editor, p.note = next, ""
}

func (m *coreModel) chatMediaPaste(text string) {
	p := m.chatMedia.panel
	if p.query == nil && p.editingPath() && p.current(m) {
		next := p.editor
		if len(text) > 4096 {
			p.note = m.ui().text("路径最多 4096 字节", "Path limit is 4096 bytes.")
			return
		}
		next.insert(text)
		p.editPath(next)
	}
}

func (m *coreModel) chatMediaKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.chatMedia.panel
	key := strings.ToLower(msg.String())
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" &&
		(!p.editingPath() || key == "enter" || key == "esc") {
		return nil
	}
	if key == "esc" {
		if p.query == nil && p.current(m) {
			p.note, p.scroll, p.armed = "", 0, false
			switch p.page {
			case "export":
				p.page = "save"
				return nil
			case "save":
				p.page, p.editor, p.path = "outputs", coreAnswerEditor{}, ""
				return nil
			case "history", "outputs", "add":
				p.release()
				p.page = "draft"
				return nil
			}
		}
		if p.query != nil {
			m.selectionNotice(m.ui().text("已停止后续步骤，已确认的暂存保留，待核实请求见 F9", "Further steps stopped. Confirmed uploads retained. F9 for unverified requests."))
		}
		m.closeChatMedia()
		m.refresh(false)
		return nil
	}
	if !p.current(m) || p.query != nil {
		return nil
	}
	if p.editingPath() {
		switch key {
		case "ctrl+u":
			p.editPath(coreAnswerEditor{})
		case "enter":
			path := filepath.FromSlash(p.editor.text)
			if p.page == "add" {
				return p.selectFile(m, path)
			}
			if !chatMediaExportPath(path) {
				p.note = m.ui().text("请输入项目内新建 .webp 的相对路径，不含上级目录、链接或私有目录", "Enter a new project-relative .webp path without parent, link or private directories.")
			} else if m.chatExportLocked(p.scope, p.outputs[p.focus].ref.MediaID, path) {
				p.note = m.ui().text("此图或目标已有待核实的另存，请先按 F9 查原请求", "Unverified export for this image or target. Check F9 first.")
			} else {
				p.page, p.note, p.path, p.armed = "export", "", path, false
			}
		default:
			next := p.editor
			next.key(msg)
			p.editPath(next)
		}
		return nil
	}
	if p.page == "draft" || p.page == "outputs" {
		switch key {
		case "up", "down", "tab", "shift+tab":
			n := len(p.draft.files)
			if p.page == "outputs" {
				n = len(p.outputs)
			}
			if n != 0 {
				step := 1
				if key == "up" || key == "shift+tab" {
					step = -1
				}
				p.focus = (p.focus + step + n) % n
				p.scroll, p.note = 0, ""
			}
			return nil
		}
	}
	switch key {
	case "pgup", "pgdown", "home", "end", "up", "down":
		height := max(1, m.height-3)
		last := max(0, len(m.chatMediaRows(p))-height)
		switch key {
		case "pgup":
			p.scroll -= height
		case "pgdown":
			p.scroll += height
		case "up":
			p.scroll--
		case "down":
			p.scroll++
		case "home":
			p.scroll = 0
		case "end":
			p.scroll = last
		}
		p.scroll = max(0, min(p.scroll, last))
		return nil
	}
	switch p.page {
	case "draft":
		p.editDraft(m, key)
	case "outputs":
		switch key {
		case "n":
			if p.before > 0 {
				return p.loadOutputs(m, p.before)
			}
		case "r":
			return p.loadOutputs(m, 0)
		case "s":
			if len(p.outputs) > 0 && p.media.Negotiated().Allows(localipc.MediaExport) {
				p.page, p.note, p.scroll = "save", "", 0
			}
		}
	case "send", "history", "export":
		switch key {
		case "right":
			p.armed = true
		case "left":
			p.armed = false
		case "enter":
			if !p.armed {
				return nil
			}
			p.armed = false
			switch p.page {
			case "send":
				return p.checkTurn(m, "confirm")
			case "history":
				return p.loadOutputs(m, 0)
			case "export":
				return p.exportImage(m)
			}
		}
	}
	return nil
}

func (p *chatMediaPanel) editDraft(m *coreModel, key string) {
	d := p.draft
	p.note, p.scroll = "", 0
	switch key {
	case "a":
		p.page = "add"
		return
	case "x":
		if len(d.files) == 0 {
			return
		}
		d.files = slices.Delete(d.files, p.focus, p.focus+1)
		p.focus = max(0, min(p.focus, len(d.files)-1))
		p.note = m.ui().text("本地已移除，未认领的暂存由 Core 到期清理", "Removed locally. Core expires unclaimed uploads.")
	case "d":
		if !d.draw && (d.video || len(d.files) > 0 && d.files[0].video()) {
			p.note = m.ui().text("视频轮不能绘图", "Drawing is unavailable in video turns.")
			return
		}
		d.draw = !d.draw
	case "v", "k":
		if key == "v" && d.video {
			d.video = false
		} else if key == "k" && d.skip {
			d.skip = false
		} else if p.scope.tree == "" || m.binding.selection.Driver != driver.NativeID {
			p.note = m.ui().text("仅 Native 续聊支持选择历史媒体范围", "Only Native follow-ups can select media history.")
			return
		} else if key == "v" {
			if d.skip || d.draw || len(d.files) > 0 && !d.files[0].video() {
				p.note = m.ui().text("历史视频不能与跳过旧附件、绘图或新图片同时使用", "Video history conflicts with skipping old files, drawing or new images.")
				return
			}
			d.video = true
		} else if d.video {
			p.note = m.ui().text("请先关闭历史视频", "Turn off video history first.")
			return
		} else {
			d.skip = true
		}
	case "g":
		if !m.handoffBoundary() || m.root.HeadSeq <= 0 || m.binding.selection != m.root.Selection ||
			m.root.HandoffState != m.binding.handoffState || m.treeSync.needed || m.treeSync.selection || m.treeSync.ahead != nil {
			p.note = m.ui().text("请打开最新已结束的普通会话，待绑定同步后核对生成图", "Open the latest completed chat and wait for the binding to sync.")
			return
		}
		p.page, p.head, p.binding = "history", m.root.HeadSeq, m.binding
		return
	default:
		return
	}
	m.saveChatMedia(p)
}
