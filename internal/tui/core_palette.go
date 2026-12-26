package tui

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type corePalette struct {
	panel, copying *palettePanel
	lastKey        string
	lastPress      time.Time
}

type palettePanel struct {
	target                  reviewTarget
	scope                   agentScope
	search                  coreAnswerEditor
	focus, scroll           int
	action, note            string
	copy                    paletteCopy
	armed, expired, invalid bool
}

type paletteCommand struct {
	id, zh, en, keywords string
}

// Search is entirely local. Never interpret the query as a slash command
// or put it in the ordinary composer to simulate a keyboard shortcut.
var paletteCommands = []paletteCommand{
	{"sessions", "项目与会话目录", "Projects and sessions", "archive rename delete pin restore directory 置顶 归档 恢复 改名 删除 待办 失败"},
	{"recent", "最近会话", "Recent conversations", "/sessions /resume ctrl+s 续聊"},
	{"new", "打开空白会话", "Open blank chat", "/new 新会话 新对话"},
	{"model", "选择下一轮模型", "Choose next model", "/model ctrl+l"},
	{"mode", "切换下一轮模式", "Toggle next turn mode", "/mode tab agent plan"},
	{"options", "Agent 选项", "Agent options", "model effort prompts presets role defaults child intensity favorite 模型选项 提示词 强度 收藏 组合 默认 子任务 职责"},
	{"connect", "管理连接与凭据", "Manage connections and credentials", "/model manage provider api mcp acp 配置 账号 密钥"},
	{"control", "引导、取消与核实", "Steer, cancel and verify", "f9 queue pending receipt control 排队 回执 待核实"},
	{"media", "媒体附件与绘图导出", "Media attachments and image export", "image video upload draw 图片 视频 上传"},
	{"usage", "逐轮与模型用量", "Turn and model usage", "cost tokens cache 费用 缓存"},
	{"quota", "官方配额", "Official quotas", "limits 额度 限额"},
	{"worktree", "Git 工作树", "Git worktrees", "branch 分支 工作区"},
	{"logs", "诊断日志", "Diagnostic logs", "diagnostics"},
	{"tasks", "任务树", "Task tree", "f5 子任务"},
	{"h", "主任务执行历史", "Root execution history", "history failures 失败详情"},
	{"b", "任务记录", "Task notebook", "progress notes 进度 需求 笔记"},
	{"r", "本轮规则", "Turn rules", "prompts 来源"},
	{"d", "项目与轮次差异", "Project and turn diffs", "git changes 引用 改动"},
	{"interactions", "审批与提问", "Approvals and questions", "f6 pending 待办 回答"},
	{"handoff", "交接详情与核实", "Handoff details and verification", "f7 回执 切换"},
	{"shared", "共享资料", "Shared context", "f8 历史"},
	{"output", "浏览输出", "Browse output", "ctrl+o 工具 思考"},
	{"rewind", "预览回滚", "Preview rewind", "/rewind rollback"},
	{"skills", "文件技能", "File skills", "/skills native"},
	{"stars", "群星工作台", "Stars workbench", "f4 /stars workflow 星链 角色 模板 工作流"},
	{"reply", "复制可见回复段", "Copy visible reply block", "clipboard response 答复 剪贴板"},
	{"id", "复制当前会话 ID", "Copy session ID", "clipboard tree 剪贴板"},
	{"draft", "复制普通草稿", "Copy chat draft", "clipboard input 剪贴板 输入"},
	{"ui", "界面语言", "Interface language", "ui 中文 英文 简体中文 english chinese"},
	{"prompts", "内置提示词语言", "Built-in prompt language", "自带 中文 英文 简体中文 english chinese"},
	{"drafts", "明文草稿持久化", "Save drafts in plain text", "preferences storage autosave persistent 偏好 保存 记住 自动保存"},
}

func (p *palettePanel) matches() []paletteCommand {
	if p.invalid {
		return nil
	}
	terms := strings.Fields(strings.ToLower(p.search.text))
	if len(terms) == 0 {
		return paletteCommands
	}
	var rows []paletteCommand
next:
	for _, row := range paletteCommands {
		text := strings.ToLower(row.zh + " " + row.en + " " + row.keywords)
		for _, term := range terms {
			if !strings.Contains(text, term) {
				continue next
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func (m *coreModel) openPalette() {
	if m.hasPanel() || m.stars.open || m.root.TreeKind == localipc.TreeKindWorkflow || m.confirm.gen != 0 {
		return
	}
	m.motion.openPanel()
	m.palette.panel = &palettePanel{target: m.reviewTarget(), scope: m.agentScope()}
}

func (m *coreModel) closePalette() {
	if p := m.palette.panel; p != nil {
		p.search = coreAnswerEditor{}
	}
	m.palette.panel = nil
}

func (m *coreModel) syncPalette() {
	p := m.palette.panel
	if p != nil && !p.expired && (p.target != m.reviewTarget() || p.scope != m.agentScope() ||
		m.root.TreeKind == localipc.TreeKindWorkflow || m.client.Disconnected()) {
		// A lookup can finish between the paste and Enter. Keep swallowing
		// both until Esc, including when a replacement view has the same ID.
		*p = palettePanel{expired: true}
	}
}

func (p *palettePanel) edit(next coreAnswerEditor) {
	p.focus, p.note = 0, ""
	p.invalid = len(next.text) > 512 || !utf8.ValidString(next.text) || starUnsafe(next.text, false) || privateText(next.text)
	if p.invalid {
		next = coreAnswerEditor{}
	}
	p.search = next
}

func (m *coreModel) palettePaste(s string) {
	p := m.palette.panel
	if p.expired || p.invalid || p.action != "" || p == m.palette.copying {
		p.armed = false
		return
	}
	next := p.search
	next.insert(s)
	p.edit(next)
}

// This runs before global shortcuts. Some terminals lack repeat flags, so
// also consume a burst of the same closing key in the destination panel.
func (m *coreModel) paletteKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	state := &m.palette
	key := msg.Keystroke()
	if state.lastKey != "" {
		if key == state.lastKey && time.Since(state.lastPress) < 350*time.Millisecond {
			state.lastPress = time.Now()
			return nil, true
		}
		state.lastKey = ""
	}
	p := state.panel
	if p == nil {
		if key != "f1" || msg.Text != "" || m.hasPanel() || m.stars.open {
			return nil, false
		}
		if !msg.IsRepeat {
			m.openPalette()
		}
		return nil, true
	}
	m.syncPalette()
	if msg.Text != "" {
		m.palettePaste(msg.Text)
		return nil, true
	}
	if msg.Mod == 0 && unicode.IsPrint(msg.Code) {
		m.palettePaste(string(msg.Code))
		return nil, true
	}
	if key == "ctrl+c" {
		return tea.Quit, true
	}
	move := key == "up" || key == "down" || key == "pgup" || key == "pgdown"
	if msg.IsRepeat && !move && key != "backspace" && key != "delete" {
		return nil, true
	}
	m.motion.key(key)
	if key == "esc" {
		if p.action != "" && p != state.copying {
			p.action, p.note, p.copy, p.armed, p.scroll = "", "", paletteCopy{}, false, 0
		} else {
			state.lastKey, state.lastPress = key, time.Now()
			m.closePalette()
			m.refresh(false)
		}
		return nil, true
	}
	if p.expired || p == state.copying {
		return nil, true
	}
	if p.invalid && key != "ctrl+u" {
		return nil, true
	}
	if p.action != "" {
		last := max(0, len(m.paletteReview(p))-m.palettePage())
		switch key {
		case "left", "right":
			p.armed = key == "right" && p.scroll >= last
		case "enter":
			if p.armed && p.scroll >= last {
				return m.confirmPaletteAction(p), true
			}
		default:
			p.scroll = starsMove(key, p.scroll, last+1, m.palettePage())
			p.armed = false
		}
		return nil, true
	}
	if move {
		p.focus = starsMove(key, p.focus, len(p.matches()), m.palettePage())
		p.note = ""
		return nil, true
	}
	switch key {
	case "ctrl+u":
		p.edit(coreAnswerEditor{})
	case "backspace", "delete", "left", "right", "home", "end", "ctrl+a", "ctrl+e":
		next := p.search
		next.key(msg)
		p.edit(next)
	case "enter":
		if rows := p.matches(); p.focus < len(rows) {
			id := rows[p.focus].id
			switch id {
			case "reply", "id", "draft", "drafts", "ui", "prompts":
				m.reviewPaletteAction(p, id)
			default:
				state.lastKey, state.lastPress = key, time.Now()
				m.closePalette()
				m.refresh(false)
				return m.runPaletteCommand(id), true
			}
		}
	}
	return nil, true
}

func (m *coreModel) runPaletteCommand(id string) tea.Cmd {
	switch id {
	case "sessions":
		return m.openSessionDirectory()
	case "recent":
		return m.openSessions()
	case "new":
		return m.switchWorkspace(m.cfg.Workspace, CoreTarget{})
	case "model":
		return m.openModelPicker()
	case "mode":
		m.toggleMode()
	case "options":
		return m.openModelOptions()
	case "connect":
		return m.openConnect("", true)
	case "control":
		return m.openAgentControl()
	case "media":
		return m.openChatMedia()
	case "usage", "quota", "worktree", "logs":
		return m.openTerminal(id)
	case "tasks":
		m.togglePanel(coreTasksPanel)
	case "h", "b", "r", "d":
		return m.openReview(id)
	case "interactions":
		return m.toggleInteractions()
	case "handoff":
		return m.openHandoffInfo()
	case "shared":
		return m.openShared()
	case "output":
		m.togglePanel(coreOutputPanel)
	case "rewind":
		if m.sessionReadOnly() {
			m.selectionNotice(m.sessionReadOnlyReason())
			return nil
		}
		return m.openRewind()
	case "skills":
		// The slash entry consumes "/skills". F1 must keep even a
		// multiline draft and the cursor that was active before searching.
		editor := m.input
		m.openSkills()
		m.input = editor
		m.refresh(false)
	case "stars":
		return m.openStars()
	}
	return nil
}
