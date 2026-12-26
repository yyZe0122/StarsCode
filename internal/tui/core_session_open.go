package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func sessionByID(s localipc.SessionSummary, id string) int { return strings.Compare(s.TreeID, id) }

// A navigation query leaves the old subscription and editor in place until
// the full destination has been checked. Focus changes cancel this lookup.
func (m *coreModel) readSessionTarget(r sessionEntry, target CoreTarget, change *sessionConfirm) tea.Cmd {
	d := m.directory
	if !m.sessionOnline() || !m.client.Negotiated().Allows(localipc.RootView) || !sessionPathOK(r.workspace) {
		d.note = m.ui().text("无法确认项目或会话权限", "Cannot confirm project or session permissions.")
		return nil
	}
	if m.work != nil || m.resume != nil {
		d.note = m.ui().text("请等待当前 Core 请求完成", "Wait for the current Core request.")
		return nil
	}
	d.leave()
	ctx, stop := context.WithTimeout(m.ctx, 30*time.Second)
	q := &sessionRead{client: m.client, scope: d.scope(), stop: stop, entry: r, target: target, change: change}
	d.read = q
	// A lost lease has no readable root_view. Verify its status and head
	// again from the original workspace, starting after a known smaller ID.
	var after string
	if r.State == "unresolved" {
		rows := m.sessionBook.pages[sessionScope{workspace: r.workspace}].Sessions
		if i, found := slices.BinarySearchFunc(rows, r.TreeID, sessionByID); found && i > 0 {
			after = rows[i-1].TreeID
		}
	}
	return func() tea.Msg {
		defer stop()
		msg := sessionReadMsg{read: q}
		msg.view = locateCoreView(ctx, q.client, r.workspace, target, localipc.RootViewSnapshot{}, "")
		if r.State == "unresolved" && coreErrorCode(msg.view.err) == localipc.CodeRunUnresolved && change == nil {
			page, err := q.client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: r.workspace, AfterID: after, Limit: localipc.WorkspaceIndexLimit})
			msg.lost = err == nil && slices.ContainsFunc(page.Sessions, func(v localipc.SessionSummary) bool {
				return v.TreeKind == localipc.TreeKindAgent && v.TreeID == r.TreeID && v.ArchivedAt == "" && v.State == "unresolved" && v.HeadSeq == r.HeadSeq
			})
		}
		return msg
	}
}

func (m *coreModel) applySessionTarget(msg sessionReadMsg) tea.Cmd {
	d, q := m.directory, msg.read
	r, root := q.entry, msg.view.root
	if m.work != nil || m.resume != nil || !m.client.Negotiated().Allows(localipc.RootView) {
		d.note = m.ui().text("当前请求或权限已变化，请重新选择", "Request or permissions changed. Select again.")
		return nil
	}
	if msg.lost {
		if r.workspace == m.cfg.Workspace && r.TreeID == m.root.TreeID && (r.HeadSeq < m.root.HeadSeq || m.root.ArchivedAt != "") {
			d.note = m.ui().text("会话已变化，按 R 重新核对失租状态", "Session changed. R to verify lost lease again.")
			return nil
		}
		m.changeDraftWorkspace(r.workspace)
		m.resetView(q.target)
		m.replaceRoot(localipc.RootViewSnapshot{TreeKind: localipc.TreeKindAgent, TreeID: r.TreeID, HeadSeq: r.HeadSeq, State: "run_unresolved"})
		m.phase = coreBlocked
		m.notice = m.ui().text("失租待核实 · 会话 ", "Lost lease · Verify session ") + r.TreeID + m.ui().text(" · 请先核实进程与外部影响，再按 F9", " · Check process and external effects first, then F9")
		m.refresh(true)
		return nil
	}
	if msg.view.err != nil {
		d.note = m.ui().text("会话不可用，按 R 重新读取", "Session unavailable. R reload.")
		switch coreErrorCode(msg.view.err) {
		case localipc.CodeRunUnresolved:
			d.note = m.ui().text("轮次未核实，请从项目会话列表重新核对失租状态", "Turn unverified. Recheck lease loss from the project list.")
		case localipc.CodeInvalidWorkspace, localipc.CodeUnsupportedCommand:
			m.sessionBook.invalidate(r.workspace)
			m.filterSessionDirectory()
		case localipc.CodeNotFound:
			m.sessionBook.forget(r.workspace, r.TreeID)
			m.filterSessionDirectory()
		}
		return nil
	}
	if root.TreeID == "" && q.target.Continue {
		return m.switchWorkspace(r.workspace, CoreTarget{})
	}
	if root.TreeKind == localipc.TreeKindWorkflow {
		d.note = m.ui().text("群星任务请按 F4 打开", "Open workflows with F4.")
		return nil
	}
	sameTree := r.workspace == m.cfg.Workspace && root.TreeID == m.root.TreeID
	sameCard := m.phase == coreReady && r.pending.ID != "" && sameTree && root.RunID == m.root.RunID && r.matchesAttention(m.root)
	if r.TreeID != "" && (root.TreeID != r.TreeID || root.HeadSeq < r.HeadSeq || (root.ArchivedAt != "") != (r.ArchivedAt != "")) ||
		sameTree && root.HeadSeq < m.root.HeadSeq && !sameCard {
		d.note = m.ui().text("会话或归档状态已变化，按 R 重新读取", "Session or archive state changed. R reload.")
		return nil
	}
	if c := q.change; c != nil {
		if !m.canChangeSession(c) || root.HeadSeq != r.HeadSeq || root.PinnedAt != r.PinnedAt || root.State == "running" {
			d.note = m.ui().text("树头、状态或授权已变化，未提交 · R 重读", "Tree head, state or permissions changed. Nothing submitted · R reload")
			return nil
		}
		d.confirm = c
		return nil
	}
	if d.page == sessionTodo || d.page == sessionFailures {
		if !r.matchesAttention(root) {
			d.note = m.ui().text("原待办或失败记录已变化，请重新核对", "Pending item or failure changed. Check again.")
			return nil
		}
		// Preserve a live card's answers, execution numbers and task history.
		if m.phase == coreReady && sameTree && root.RunID == m.root.RunID && (root.HeadSeq == m.root.HeadSeq || sameCard) {
			if !r.matchesAttention(m.root) {
				d.note = m.ui().text("当前会话尚未同步，请重新核对", "Current session not synced. Check again.")
				return nil
			}
			m.closePanel()
			m.focusSessionAttention(r)
			return nil
		}
	}
	m.changeDraftWorkspace(r.workspace)
	m.resetView(CoreTarget{TreeID: root.TreeID, RunID: q.target.RunID})
	m.finishLoad(msg.view, nil)
	if d.page == sessionTodo || d.page == sessionFailures {
		m.focusSessionAttention(r)
	}
	m.refresh(true)
	return m.advance()
}

func (r sessionEntry) matchesAttention(root localipc.RootViewSnapshot) bool {
	if r.run != "" && r.run != root.RunID || r.TreeID != root.TreeID || root.ArchivedAt != "" {
		return false
	}
	switch {
	case r.pending.ID != "":
		return slices.Contains(root.Pending, r.pending)
	case r.failedTask != "":
		return root.HeadSeq == r.HeadSeq && slices.ContainsFunc(root.TreeState, func(node localipc.TreeNode) bool {
			return node.TaskID == r.failedTask && node.State == "failed"
		})
	case r.State == "waiting":
		return root.HeadSeq == r.HeadSeq && len(root.Pending) > 0
	case r.State == "failed":
		return root.HeadSeq == r.HeadSeq && root.State == "failed"
	}
	return false
}

func (m *coreModel) focusSessionAttention(r sessionEntry) {
	switch {
	case r.pending.ID != "" || r.failedTask == "" && r.State == "waiting":
		if !m.supportsInteractions() {
			m.notice = m.ui().unsupported()
			break
		}
		focus := 0
		if r.pending.ID != "" {
			focus = m.interactions.index(r.pending)
		}
		if focus < 0 || focus >= len(m.interactions.cards) {
			m.notice = m.ui().text("该待处理项已失效", "Pending item expired.")
			break
		}
		m.setPanel(coreInteractionPanel)
		m.interactions.focus, m.interactions.hidden = focus, false
		m.interactions.cards[focus].retryDetail()
	case r.failedTask != "":
		t := &m.tasks
		for id := t.parent(m.root.TreeState, r.failedTask); id != ""; id = t.parent(m.root.TreeState, id) {
			t.expanded[id] = true
		}
		t.focus, t.candidateOffset = r.failedTask, 0
		t.rebuildRows(m.root.TreeState)
		m.setPanel(coreTasksPanel)
	default:
		m.notice = m.ui().text("失败轮次 ", "Failed turn ") + m.root.RunID
	}
	m.refresh(false)
}
