package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) sessionDirectoryView() tea.View {
	tr := m.ui().text
	d, b := m.directory, &m.sessionBook
	name := [...]string{tr("会话", "Sessions"), tr("归档", "Archived"), tr("待办", "Pending"), tr("失败", "Failures"), tr("项目", "Projects"), tr("待核实", "Verify"), tr("待清理", "Cleanup")}[d.page]
	title := name + tr(" · Tab 切换  W 项目  ? 帮助", " · Tab switch  W projects  ? help")
	if n, c := len(b.pending), len(b.cleanup); n+c != 0 {
		title = fmt.Sprintf(tr("%s · U 待核实 %d  C 待清理 %d  ? 帮助", "%s · U verify %d  C cleanup %d  ? help"), name, n, c)
	}
	scope, hints := m.sessionListScope()
	r := d.selected()
	info, note := starText(r.workspace), d.note
	if r.TreeID != "" {
		info = r.TreeID + " · " + info
	}
	var lines []string
	switch {
	case d.help || d.detail || d.confirm != nil:
		lines = m.starsScrolled(m.sessionDetailLines(), d.scroll)
		hints = tr("↑↓ / PgUp/PgDn 滚动  Esc 返回", "↑↓ / PgUp/PgDn scroll  Esc back")
		if c := d.confirm; c != nil {
			title = tr("核对 · ", "Review · ") + c.label
			hints = tr("→ 准备确认  Esc 取消  ↑↓ 滚动", "→ select confirm  Esc cancel  ↑↓ scroll")
			if c.armed {
				hints = tr("Enter 确认  ← 取消确认  Esc 返回", "Enter confirm  ← deselect  Esc back")
			}
		}
	default:
		if d.edit != "" {
			title = map[string]string{"/": tr("搜索已加载项", "Search loaded items"), "i": tr("会话 ID [轮次 ID]", "Session ID [Turn ID]"), "f2": tr("重命名 · 最多 64 个字符", "Rename · Up to 64 characters")}[d.edit]
			scope = coreAnswerEditorText(d.editor, m.width)
			hints = tr("Enter 应用  Esc 取消  Ctrl+U 清空", "Enter apply  Esc cancel  Ctrl+U clear")
		}
		if d.read != nil {
			note = tr("正在读取 · Esc 取消", "Loading · Esc cancel")
		}
		if len(d.rows) == 0 {
			lines = append(lines, ansi.Truncate(tr("已加载范围内暂无匹配项", "No matching items loaded"), m.width, "…"))
		}
		start := max(0, min(d.focus-m.starsPage()/2, len(d.rows)-m.starsPage()))
		for i := start; i < min(len(d.rows), start+m.starsPage()); i++ {
			row := d.rows[i]
			mark := "  "
			if i == d.focus {
				mark = "› "
			}
			if row.PinnedAt != "" {
				mark += "★ "
			}
			if b.locked(row.TreeID) {
				mark += tr("锁 ", "Locked ")
			}
			text := mark + m.sessionRowText(row)
			lines = append(lines, m.connectRow(ansi.Truncate(text, m.width, "…"), i == d.focus))
		}
	}
	if !m.sessionOnline() {
		note = tr("目录不可用，按 R 重连或核对权限", "Directory unavailable. R reconnect or check permissions.")
	}
	note = cmp.Or(note, tr("空格 详情   R 重读   M 更多   Esc 返回   F4 群星", "Space details  R reload  M more  Esc back  F4 Stars"))
	clip := func(s string) string { return ansi.Truncate(s, m.width, "…") }
	out := []string{m.panelTitle(clip(title)), clip(scope)}
	out = append(out, lines...)
	for len(out) < m.height-3 {
		out = append(out, "")
	}
	if m.height >= 6 {
		out = append(out, muted.Render(coreAbbreviate(info, m.width)))
	}
	out = append(out, caution.Render(clip(note)), accent.Render(clip(hints)))
	content := strings.Join(out[:min(m.height, len(out))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.KeyboardEnhancements.ReportEventTypes = true
	return view
}

func (m *coreModel) sessionRowText(r sessionEntry) string {
	tr := m.ui().text
	switch m.directory.page {
	case sessionProjects:
		mark := ""
		if r.workspace == m.cfg.Workspace {
			mark = tr("当前 · ", "Current · ")
		}
		if r.WorktreeState == "cleaned" {
			mark += tr("只读 · ", "Read only · ")
		}
		return mark + starText(r.workspace) + "  " + starText(r.Branch)
	case sessionReceipts, sessionCleanup:
		return r.write.label + " · " + starText(filepath.Base(r.workspace)) + " · " + r.TreeID
	case sessionFailures, sessionTodo:
		return r.status(m.ui()) + " · " + starText(r.Title) + " · " + starText(filepath.Base(r.workspace)) + " · " + r.TreeID
	}
	return r.status(m.ui()) + " · " + starText(r.Title) + " · " + r.Agent + " · " + r.TreeID
}

func (m *coreModel) sessionListScope() (string, string) {
	tr := m.ui().text
	d, b := m.directory, &m.sessionBook
	scope := tr("已加载 · ", "Loaded · ") + starText(d.workspace)
	var more, partial bool
	hints := tr("Enter 打开  / 搜索  I 按 ID  N 新对话  F2 改名  P 置顶  A 归档  U 核实  C 续清", "Enter open  / find  I ID  N new  F2 rename  P pin  A archive  U verify  C cleanup")
	switch d.page {
	case sessionProjects:
		scope, more, partial = tr("已加载项目与本窗口草稿", "Loaded projects and drafts in this window"), b.projects.Truncated, b.projects.Partial
		hints = tr("Enter 浏览会话  N 切换到空白页  M 更多  / 搜索", "Enter browse  N blank draft  M more  / search")
	case sessionTodo, sessionFailures:
		scope = tr("仅已加载的跨项目会话与当前任务树", "Loaded sessions across projects and current task tree only")
		for key, page := range b.pages {
			if !key.archived {
				partial = partial || page.Partial || page.Truncated
			}
		}
		hints = tr("Enter 定位  / 搜索  W 浏览其他项目  R 刷新所选项目", "Enter locate  / find  W projects  R refresh selected project")
	case sessionReceipts:
		scope = tr("仅本窗口的原请求，不会自动重发", "Original requests in this window only. No automatic resend.")
		hints = tr("R 查询原回执  V 人工核实  空格 详情", "R check receipt  V verify manually  Space details")
	case sessionCleanup:
		scope = tr("已移出，清理未完成", "Removed, cleanup incomplete")
		hints = tr("Enter 核对续清  V 人工核实清理完成", "Enter review cleanup  V verify completion manually")
	default:
		page := b.pages[d.scope()]
		more, partial = page.Truncated, page.Partial
		if d.page == sessionArchived {
			hints = tr("Enter 只读打开  A 恢复  D 永久删除  C 待清理  / 搜索", "Enter read only  A restore  D delete forever  C cleanup  / find")
		}
	}
	if d.filter != "" {
		scope = tr("搜索 ", "Search ") + starText(d.filter) + " · " + scope
	}
	if partial {
		scope = tr("部分 · ", "Partial · ") + scope
	}
	if more {
		scope = tr("M 更多 · ", "M more · ") + scope
	}
	return fmt.Sprintf(tr("%d 项 · %s", "%d items · %s"), len(d.rows), scope), hints
}

func (m *coreModel) sessionDetailLines() []string {
	tr := m.ui().text
	d := m.directory
	if d.help {
		return m.starsWrap(
			tr("Tab / ← → 会话、归档、待办、失败   W 项目   T 待办   F 失败", "Tab / ← → sessions, archive, pending, failures   W projects   T pending   F failures"),
			tr("项目内 Enter 浏览，N 切换到该项目的空白草稿，打开会话才切换订阅", "Enter browses a project. N switches to its blank draft. Open a session to follow it."),
			tr("↑↓ 移动   PgUp/PgDn 翻页   Home/End 首尾   空格 核对完整 ID", "↑↓ move   PgUp/PgDn page   Home/End first/last   Space full ID"),
			tr("/ 搜索已加载的标题、状态、Agent、项目、分支和 ID。M 追加下一页，每页最多 50 项", "/ search loaded titles, states, agents, projects, branches and IDs. M loads up to 50 more."),
			tr("R 从首页重读。I 输入完整会话 ID，可追加轮次 ID。Enter 打开并跟随会话", "R reload from first page. I full session ID and optional turn ID. Enter open and follow."),
			tr("F2 改名   P 置顶或取消   A 归档或恢复   D 永久删除已归档的会话", "F2 rename   P pin or unpin   A archive or restore   D permanently delete archived session"),
			tr("U 原请求，R 只查回执，V 逐笔人工核实。C 已移出但清理未完的会话", "U original requests, R receipt only, V verify individually. C unfinished cleanup."),
			tr("待办与失败只覆盖已加载的普通会话。当前同步的任务树可定位题卡和失败子任务", "Pending and failures cover loaded chats only. Locate questions and failed subtasks on the synced task tree."),
			tr("Esc 逐层返回   Ctrl+S 关闭目录   F4 群星", "Esc back   Ctrl+S close directory   F4 Stars"))
	}
	r := d.selected()
	var lines []string
	if c := d.confirm; c != nil {
		r = c.entry
		switch {
		case c.manual:
			lines = append(lines, tr("仅当已在其他端逐笔核实下列原请求及影响后确认。将解除本笔锁定，不会重发。", "Confirm only after checking this original request and its effects on another client. This unlocks only this request without resending."))
			if d.page == sessionCleanup {
				lines = []string{tr("已人工核实清理完成？只移除此笔清理提示。", "Have you verified cleanup is complete? This removes only this reminder.")}
			}
		case c.original != nil:
			lines = append(lines, tr("会话已移出。按原树与基准继续清理剩余记录，无法撤销。", "Session removed. Resume irreversible cleanup for the original tree and revision."))
		case c.method == localipc.DeleteRoot:
			lines = append(lines, tr("永久删除已归档会话、历史记录和该会话的本机草稿，无法撤销。", "Permanently delete the archived session, its history and its local draft. This cannot be undone."))
		case c.method == localipc.RenameRoot:
			lines = append(lines, tr("新标题将同步到其他端 · ", "New title will sync to other clients · ")+starText(c.title))
		case c.method == localipc.SetRootArchived && r.ArchivedAt == "":
			lines = append(lines, tr("归档后会话只读，同时取消置顶。保留历史，可恢复。", "Archiving makes this session read only and unpins it. History stays available for restoration."))
		case c.method == localipc.SetRootArchived:
			lines = append(lines, tr("恢复到普通会话列表，允许续聊，不恢复置顶。", "Restore to the active list and allow follow-up turns. The session stays unpinned."))
		default:
			lines = append(lines, c.label+tr("影响目录排序，最近续聊仍按活动时间选择。", " changes list order. Resume still uses recent activity."))
		}
	}
	lines = append(lines, tr("项目 ", "Project ")+starText(r.workspace))
	if r.TreeID != "" {
		lines = append(lines, tr("会话 ", "Session ")+r.TreeID, fmt.Sprintf(tr("基准 #%d · %s", "Base #%d · %s"), r.HeadSeq, starText(r.Title)))
	}
	if w := r.write; w != nil {
		lines = append(lines, "Core "+w.key.OriginInstance, tr("方法 ", "Method ")+w.key.Method, tr("请求 ", "Request ")+w.key.RequestID)
		if w.job != nil {
			lines = append(lines, tr("正在等待原请求", "Waiting for the original request"))
		}
	} else {
		lines = append(lines, r.status(m.ui())+"  "+r.Agent+"  "+r.UpdatedAt+"  "+starText(r.Branch))
		if r.run != "" {
			lines = append(lines, tr("轮次 ", "Turn ")+r.run)
		}
		if task := cmp.Or(r.failedTask, r.pending.TaskID); task != "" {
			lines = append(lines, tr("任务 ", "Task ")+task)
		}
	}
	return m.starsWrap(lines...)
}
