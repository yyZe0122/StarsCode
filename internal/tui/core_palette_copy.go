package tui

import (
	"crypto/sha256"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Retain only a fingerprint while the user reviews the destination.
// Recompute the authorized projection immediately before writing.
type paletteCopy struct {
	block  coreBlockID
	digest [32]byte
	size   int
}

type paletteCopyMsg struct {
	panel *palettePanel
	ok    bool
}

func (m *coreModel) paletteReply() (coreBlockID, string) {
	if m.root.TreeKind != localipc.TreeKindAgent || !coreID.MatchString(m.root.RunID) || m.root.State != "completed" ||
		m.history.pendingHead != 0 || m.output.tailLost || m.truncated {
		return coreBlockID{}, ""
	}
	// Copy only the rendered assistant rows inside the chat viewport.
	// Neither Markdown link targets nor the hidden seam, raw escape sequences,
	// previews, tool/process details or a fallback excerpt are copy sources.
	for i := m.viewport.height - 1; i >= 0; i-- {
		b, row, _ := m.outputRow(m.viewport.offset + i)
		if b == nil || b.kind != "delta" || row >= len(b.lines) {
			continue
		}
		if b.id.RunParams != m.turnView().RunParams || b.id.seq <= 0 || b.lastSeq > m.root.HeadSeq ||
			!b.sealed || b.dirty || b.truncated || b.foldable() || b.stream == nil ||
			b.prefix != nil && b.prefix.id.RunParams != b.id.RunParams {
			break
		}
		// Check before wrapping as well. A line break in the middle of a
		// key, or a Markdown rendering change, must not defeat redaction.
		body := string(b.stream.body)
		if b.prefix != nil {
			body = string(b.prefix.stream.body) + body[b.prefixBytes:]
		}
		if privateText(body) || privateText(strings.Join(b.lines, "")) {
			break
		}
		return b.id, strings.Join(b.lines[max(0, row-i):row+1], "\n")
	}
	return coreBlockID{}, ""
}

func (m *coreModel) paletteCopySource(id string) (paletteCopy, string) {
	var source paletteCopy
	var text string
	if !m.ordinaryDraftReady() || m.client.Disconnected() || m.treeSync.needed || m.treeSync.ahead != nil {
		return source, ""
	}
	switch id {
	case "id":
		text = m.root.TreeID
	case "draft":
		text = m.input.Value()
		if strings.HasPrefix(strings.TrimSpace(text), "/") {
			return source, ""
		}
	case "reply":
		source.block, text = m.paletteReply()
	}
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || starUnsafe(text, true) || privateText(text) {
		return paletteCopy{}, ""
	}
	source.digest, source.size = sha256.Sum256([]byte(text)), len(text)
	return source, text
}

func (m *coreModel) reviewPaletteAction(p *palettePanel, id string) {
	t := m.ui().text
	switch id {
	case "ui", "prompts":
	case "drafts":
		if !m.persistentPreferences() {
			p.note = t("仅可在持久模式和可用的本地配置目录开启", "Requires persistent mode and a writable local configuration directory.")
			return
		}
	default:
		if m.palette.copying != nil {
			p.note = t("请等待剪贴板操作完成", "Wait for the clipboard operation to finish.")
			return
		}
		source, text := m.paletteCopySource(id)
		if text == "" {
			p.note = t("不可复制。请核对当前会话、已定稿可见正文与敏感内容。", "Cannot copy. Check this chat, finalized visible text and sensitive content.")
			return
		}
		p.copy = source
	}
	p.action, p.armed, p.scroll, p.note = id, false, 0, ""
}

func (m *coreModel) confirmPaletteAction(p *palettePanel) tea.Cmd {
	m.syncPalette()
	if p.expired || p != m.palette.panel || !p.armed {
		return nil
	}
	id := p.action
	p.action, p.armed, p.scroll = "", false, 0
	switch id {
	case "ui", "prompts", "drafts":
		if id != "drafts" || m.persistentPreferences() {
			m.applyPreference(id)
		}
		t := m.ui().text
		switch {
		case m.preferences.failed:
			p.note = m.preferenceWarning()
		case !m.persistentPreferences():
			p.note = t("仅对本窗口生效，退出后丢弃", "Applies to this window only.")
		default:
			p.note = t("已保存本地偏好", "Local preferences saved.")
		}
		return nil
	}
	source, text := m.paletteCopySource(id)
	if text == "" || source != p.copy || m.palette.copying != nil {
		p.note = m.ui().text("对象或权限已变，未复制。请重新选择。", "Content or permissions changed. Select again to copy.")
		return nil
	}
	m.palette.copying = p
	p.note = m.ui().text("正在写入本机剪贴板…", "Writing to the local clipboard…")
	return func() tea.Msg {
		return paletteCopyMsg{panel: p, ok: clipboard.WriteAll(text) == nil}
	}
}

func (m *coreModel) receivePaletteCopy(msg paletteCopyMsg) {
	p := msg.panel
	if p == nil || p != m.palette.copying {
		return
	}
	m.palette.copying = nil
	m.syncPalette()
	if p != m.palette.panel || p.expired {
		return
	}
	m.motion.result(msg.ok)
	if msg.ok {
		p.note = m.ui().text("已复制到本机剪贴板", "Copied to the local clipboard.")
	} else {
		p.note = m.ui().text("复制失败，请检查本机剪贴板及系统工具", "Copy failed. Check the local clipboard and system utilities.")
	}
}
