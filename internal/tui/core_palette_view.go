package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func (m *coreModel) palettePage() int { return max(1, m.height-4) }

func (m *coreModel) paletteLabel(row paletteCommand) string {
	t := m.ui().text
	name := t(row.zh, row.en)
	switch row.id {
	case "ui":
		if m.englishUI() {
			return name + " · English → 中文"
		}
		return name + " · 中文 → English"
	case "prompts":
		if m.promptLanguage() == promptlang.ZH {
			return name + " · 中文 → English"
		}
		return name + " · English → 中文"
	case "drafts":
		if !m.persistentPreferences() {
			return name + t(" · 不可用", " · Unavailable")
		}
		return name + " · " + m.ui().on(m.preferences.SaveDrafts)
	}
	return name
}

func (m *coreModel) paletteReview(p *palettePanel) []string {
	t := m.ui().text
	var lines []string
	switch p.action {
	case "ui":
		lines = append(lines, t("将终端界面切换为英文。保留用户内容、命令与提示词语言。", "Switch the terminal UI to Chinese. Keep user content, commands and the prompt language."))
	case "prompts":
		if m.promptLanguage() == promptlang.ZH {
			lines = append(lines, t("将自带提示词切换为英文。", "Switch built-in prompts to English."))
		} else {
			lines = append(lines, t("将自带提示词切换为中文。", "Switch built-in prompts to Chinese."))
		}
		lines = append(lines, t("仅影响之后发起的调用。已有轮次、界面和用户内容保持原样。", "Applies to new calls. Keeps active turns, the UI and user text unchanged."))
	case "drafts":
		if m.preferences.SaveDrafts {
			lines = append(lines, t("关闭持久化，并删除本配置下所有项目和会话的已保存明文草稿。已载入本窗口的草稿仍留在内存。", "Turn off saving and delete all saved text drafts for every project and chat in this configuration. Loaded drafts stay in this window."))
		} else {
			lines = append(lines,
				t("开启后，本配置下各项目的普通未发正文将以明文保存在本机。可读取配置目录的人都能看到。", "Save unsent chat text in plain text for all projects using this configuration. Anyone with access to the directory can read it."),
				t("只处理当前和之后打开的可写对话，按工作区和会话分别保存，包含空白页。重开只恢复文字，不会发送。", "Only this and subsequently opened writable chats, per workspace and chat, including blank pages. Restores text without sending."),
				t("每稿最多 64 KiB。附件、临时提示、引导、答案及斜杠命令不保存。请勿输入密钥。", "Up to 64 KiB per draft. Excludes files, temporary prompts, steering, answers and slash commands. Keep secrets out."))
		}
	default:
		tree := m.root.TreeID
		if tree == "" {
			tree = t("空白页", "Blank page")
		}
		lines = append(lines, t("会话 · ", "Chat · ")+tree)
		switch p.action {
		case "reply":
			lines = append(lines, t("复制当前轮最后一个可见定稿回复段，仅限聊天窗口内的行，含折行。", "Copy only the on-screen lines of the last visible finalized reply block in this turn, including display line breaks."), t("轮次 · ", "Turn · ")+p.copy.block.RunID)
		case "draft":
			lines = append(lines, t("仅复制当前普通输入框的全部正文。", "Copy all text from the current chat composer."))
		case "id":
			lines = append(lines, t("仅复制完整会话 ID。", "Copy the full chat ID only."))
		}
		lines = append(lines, fmt.Sprintf(t("%d 字节 · 通过系统接口或本地工具写入剪贴板，其他应用可能读取。", "%d bytes · Write to the local clipboard through system APIs or utilities. Other apps may read it."), p.copy.size))
		return m.starsWrap(lines...)
	}
	if m.persistentPreferences() {
		lines = append(lines, t("保存至本地配置目录 · tui-preferences.json", "Save in the local configuration directory · tui-preferences.json"))
	} else {
		lines = append(lines, t("仅对本窗口生效，退出后丢弃", "This window only. Discarded on exit."))
	}
	return m.starsWrap(lines...)
}

func (m *coreModel) paletteView() tea.View {
	p, t := m.palette.panel, m.ui().text
	clip := func(s string) string { return ansi.Truncate(s, m.width, "…") }
	title := t("F1 命令面板", "F1 Command palette")
	hint := t("↑↓ 选择  Enter 打开  Esc 返回  Ctrl+U 清空", "↑↓ Select  Enter Open  Esc Back  Ctrl+U Clear")
	note := p.note
	var summary string
	var body []string
	page := m.palettePage()
	switch {
	case p.expired:
		title = t("命令面板已失效", "Commands expired")
		body = m.starsWrap(t("会话、连接或权限已变化，请按 Esc 后重新打开。", "Chat, connection or permissions changed. Press Esc and reopen."))
		hint = t("Esc 返回", "Esc Back")
	case p.action != "":
		title = t("核对操作", "Review action")
		for _, row := range paletteCommands {
			if row.id == p.action {
				summary = m.paletteLabel(row)
				break
			}
		}
		lines := m.paletteReview(p)
		start := min(p.scroll, max(0, len(lines)-page))
		body = lines[start:min(len(lines), start+page)]
		note = fmt.Sprintf(t("↑↓ 滚动 · %d/%d", "↑↓ Scroll · %d/%d"), start+len(body), len(lines))
		hint = t("→ 准备确认  Esc 取消", "→ Arm  Esc Cancel")
		if start+len(body) < len(lines) {
			hint = t("↓ 阅读完整说明  Esc 取消", "↓ Read to the end  Esc Cancel")
		} else if p.armed {
			hint = t("Enter 确认  ← 取消确认  Esc 返回", "Enter Confirm  ← Disarm  Esc Back")
		}
	default:
		summary = coreAnswerEditorText(p.search, m.width)
		if p.search.text == "" {
			summary = t("▏输入中文或英文筛选", "▏Search in Chinese or English")
		}
		rows := p.matches()
		switch {
		case p.invalid:
			body = m.starsWrap(t("Ctrl+U 清空。搜索不能包含密钥、换行或超过 512 字节。", "Ctrl+U to clear. No secrets or line breaks. Limit 512 bytes."))
		case len(rows) == 0:
			body = []string{clip(t("没有匹配命令", "No matching commands"))}
		default:
			start := max(0, min(p.focus-page/2, len(rows)-page))
			for i := start; i < min(len(rows), start+page); i++ {
				mark := "  "
				if i == p.focus {
					mark = "› "
				}
				body = append(body, m.connectRow(clip(mark+m.paletteLabel(rows[i])), i == p.focus))
			}
			title += fmt.Sprintf("  %d/%d", p.focus+1, len(rows))
		}
		if note == "" {
			note = m.preferenceWarning()
		}
		if note == "" {
			note = t("输入只用于筛选，保留原草稿。", "Search keeps your chat draft intact.")
		}
		if m.width < 40 {
			hint = "↑↓  Enter  Esc"
		}
	}
	out := make([]string, 0, m.height)
	if m.height >= 5 {
		out = append(out, m.panelTitle(clip(title)))
	}
	if m.height >= 4 {
		out = append(out, clip(summary))
	}
	out = append(out, body[:min(page, len(body))]...)
	for len(out) < m.height-2 {
		out = append(out, "")
	}
	if m.height >= 3 {
		out = append(out, caution.Render(clip(note)))
	}
	if m.height >= 2 {
		out = append(out, accent.Render(clip(hint)))
	}
	content := strings.Join(out, "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen, view.KeyboardEnhancements.ReportEventTypes = true, true
	return view
}
