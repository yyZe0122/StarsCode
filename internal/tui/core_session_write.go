package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type sessionConfirm struct {
	entry                sessionEntry
	method, label, title string
	original             *sessionWrite
	manual, armed        bool
}

// A receipt outlives the directory and its connection, without retaining a
// title or a copy of the submitted parameters. Cleanup has its own request.
type sessionWrite struct {
	key     localipc.GetCommandReceiptParams
	mode    localipc.Mode
	target  localipc.DeleteRootParams
	label   string
	cleanup bool
	job     *sessionWriteJob
}

type sessionWriteJob struct {
	client *coreclient.Client
	epoch  uint64
	panel  *sessionDirectory
}

type sessionWriteMsg struct {
	write *sessionWrite
	job   *sessionWriteJob
	key   localipc.GetCommandReceiptParams
	err   error
}

func (b *sessionBook) locked(tree string) bool {
	return slices.ContainsFunc(b.pending, func(w *sessionWrite) bool { return w.target.TreeID == tree })
}

func (m *coreModel) prepareSessionChange(key, title string) tea.Cmd {
	d := m.directory
	r := d.selected()
	c := &sessionConfirm{entry: r}
	switch key {
	case "f2":
		if !localipc.ValidSessionTitle(title) || starUnsafe(title, false) || starSensitive(title) {
			d.note = m.ui().text("标题须为 1–64 个字符，不能含凭据、控制符或只有空白", "Use 1–64 characters. No secrets, control characters or blank titles.")
			return nil
		}
		c.method, c.label, c.title = localipc.RenameRoot, m.ui().text("重命名", "Rename"), title
	case "p":
		c.method, c.label = localipc.SetRootPinned, m.ui().text("置顶", "Pin")
		if r.PinnedAt != "" {
			c.label = m.ui().text("取消置顶", "Unpin")
		}
	case "a":
		c.method, c.label = localipc.SetRootArchived, m.ui().text("归档", "Archive")
		if r.ArchivedAt != "" {
			c.label = m.ui().text("恢复", "Restore")
		}
	case "d", "delete":
		c.method, c.label = localipc.DeleteRoot, m.ui().text("永久删除", "Delete permanently")
	default:
		return nil
	}
	switch {
	case m.sessionBook.locked(r.TreeID):
		d.note = m.ui().text("本会话有写入待核实，按 U 查看原请求", "Unverified session write. U to see the original request.")
	case m.agentSessionLocked(r.workspace, r.TreeID):
		d.note = m.ui().text("本会话有执行请求待核实，请回到原项目按 F9 查看", "Unverified action. Return to the original project and press F9.")
	case m.pendingHandoffs[r.TreeID] != nil:
		d.note = m.ui().text("请先回到原会话按 F7 核实交接", "Return to the original session and verify the handoff with F7.")
	case c.method == localipc.DeleteRoot && r.ArchivedAt == "":
		d.note = m.ui().text("只能永久删除已归档的会话", "Only archived sessions can be permanently deleted.")
	case !m.canChangeSession(c):
		d.note = m.ui().text("请核对会话、树头和权限，仅可操作空闲会话 · R 重读", "Check the session, tree head and permissions. Idle sessions only · R reload")
	default:
		return m.readSessionTarget(r, CoreTarget{TreeID: r.TreeID}, c)
	}
	return nil
}

func (m *coreModel) canChangeSession(c *sessionConfirm) bool {
	d, b, r := m.directory, &m.sessionBook, c.entry
	if !m.sessionOnline() || !m.client.Negotiated().Allows(c.method) || d.selected() != r ||
		m.work != nil || m.resume != nil || b.locked(r.TreeID) || m.agentSessionLocked(r.workspace, r.TreeID) || m.pendingHandoffs[r.TreeID] != nil ||
		r.workspace != d.workspace || r.TreeKind != localipc.TreeKindAgent || r.HeadSeq <= 0 ||
		r.WorktreeState == "cleaned" || m.terminalWorkspaceBlock(r.workspace) != "" ||
		r.State != "completed" && r.State != "failed" && r.State != "cancelled" {
		return false
	}
	if m.cfg.Workspace == r.workspace && m.root.TreeID == r.TreeID && (m.root.HeadSeq > r.HeadSeq || m.busy()) {
		return false
	}
	rows := b.pages[d.scope()].Sessions
	i, ok := slices.BinarySearchFunc(rows, r.TreeID, sessionByID)
	if !ok || rows[i] != r.SessionSummary {
		return false
	}
	switch c.method {
	case localipc.RenameRoot, localipc.SetRootPinned:
		return r.ArchivedAt == "" && d.page == sessionActive
	case localipc.SetRootArchived:
		return d.page == sessionActive && r.ArchivedAt == "" || d.page == sessionArchived && r.ArchivedAt != ""
	case localipc.DeleteRoot:
		return d.page == sessionArchived && r.ArchivedAt != ""
	}
	return false
}

func (m *coreModel) confirmSessionChange() tea.Cmd {
	d, b := m.directory, &m.sessionBook
	c := d.confirm
	if !c.armed {
		return nil
	}
	d.leave()
	r := c.entry
	if original := c.original; original != nil {
		if !m.receiptAvailable(original) || d.selected().write != original || original.job != nil {
			d.note = m.ui().text("原请求或权限已变化，请重新核实", "Request or permissions changed. Verify again.")
			return nil
		}
		if c.manual {
			if d.page == sessionReceipts {
				b.pending = slices.DeleteFunc(b.pending, func(w *sessionWrite) bool { return w == original })
			} else if !b.locked(original.target.TreeID) {
				b.cleanup = slices.DeleteFunc(b.cleanup, func(w *sessionWrite) bool { return w == original })
			} else {
				d.note = m.ui().text("续清结果未知，按 U 先核实原请求", "Cleanup outcome unknown. Press U to check the original request first.")
				return nil
			}
			b.invalidate(original.target.Workspace)
			d.note = m.ui().text("已按人工核实移除此笔提示，未发送请求", "Manually verified. Removed only this reminder. Nothing sent.")
			m.filterSessionDirectory()
			return nil
		}
		if d.page != sessionCleanup || !slices.Contains(b.cleanup, original) || b.locked(original.target.TreeID) {
			d.note = m.ui().text("无法继续清理，按 U 核实原请求", "Cannot continue cleanup. Use U to verify the original request.")
			return nil
		}
	} else if !m.canChangeSession(c) {
		d.note = m.ui().text("会话、树头或权限已变化，未提交 · R 重读", "Session, tree head or permissions changed. Nothing submitted · R reload")
		return nil
	}
	target := localipc.DeleteRootParams{Workspace: r.workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq}
	var params any = target
	switch c.method {
	case localipc.RenameRoot:
		params = localipc.RenameRootParams{Workspace: r.workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq, Title: c.title}
	case localipc.SetRootPinned:
		params = localipc.SetRootPinnedParams{Workspace: r.workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq, Pinned: r.PinnedAt == ""}
	case localipc.SetRootArchived:
		params = localipc.SetRootArchivedParams{Workspace: r.workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq, Archived: r.ArchivedAt == ""}
	}
	attempt, err := m.client.PrepareSessionChange(params)
	if err != nil {
		d.note = m.ui().text("参数或权限无效，未提交", "Invalid parameters or permissions. Nothing submitted.")
		return nil
	}
	w := &sessionWrite{key: attempt.Key(), mode: m.client.Negotiated().Mode, target: target, label: c.label, cleanup: c.original != nil}
	b.pending = append(b.pending, w)
	return m.sessionWriteCommand(w, attempt)
}

func (m *coreModel) receiptAvailable(w *sessionWrite) bool {
	ack := m.client.Negotiated()
	return m.sessionOnline() && ack.Mode == w.mode && (ack.Mode == localipc.ModePersistent || ack.InstanceID == w.key.OriginInstance) &&
		ack.Allows(w.key.Method) && ack.Allows(localipc.GetCommandReceipt)
}

func (m *coreModel) sessionWriteCommand(w *sessionWrite, attempt *coreclient.SessionChange) tea.Cmd {
	d := m.directory
	if w.job != nil || attempt == nil && !m.receiptAvailable(w) {
		d.note = m.ui().text("请等待原请求完成或核对授权", "Wait for the original request or check permissions.")
		return nil
	}
	job := &sessionWriteJob{client: m.client, panel: d, epoch: d.epoch}
	w.job = job
	d.note = m.ui().text("正在", "Submitting ") + w.label + m.ui().text(" · 离开后按 U 核实原请求", " · U to check the original request after leaving")
	if attempt == nil {
		d.note = m.ui().text("正在查询原回执，不会重发", "Checking the original receipt. No resend.")
	}
	key := w.key
	return func() tea.Msg {
		ctx, stop := context.WithTimeout(m.ctx, 30*time.Second)
		defer stop()
		msg := sessionWriteMsg{write: w, job: job, key: key}
		if attempt != nil {
			msg.err = attempt.WriteOnce(ctx)
		} else {
			msg.err = job.client.CheckSessionChange(ctx, key)
		}
		return msg
	}
}

func (m *coreModel) receiveSessionWrite(msg sessionWriteMsg) tea.Cmd {
	d, b, w, job := m.directory, &m.sessionBook, msg.write, msg.job
	if job == nil || job != w.job || !slices.Contains(b.pending, w) {
		return nil
	}
	w.job = nil
	// Late responses can end the wait, never the original request lock.
	if d == nil || d != job.panel || d.epoch != job.epoch || d.owner != m.turnView() || d.host != m.cfg.Workspace ||
		job.client != m.client || msg.key != w.key || !m.receiptAvailable(w) {
		return nil
	}
	code := coreErrorCode(msg.err)
	if msg.err != nil && (code == "" || code == localipc.CodeRunUnresolved) {
		d.note = m.ui().text("结果未知，已锁定该会话 · U 逐笔核实", "Unknown outcome. Session locked · U to verify individually")
		return nil
	}
	b.pending = slices.DeleteFunc(b.pending, func(p *sessionWrite) bool { return w == p })
	m.motion.result(msg.err == nil)
	note := w.label + m.ui().text("已确认", " confirmed")
	switch code {
	case "":
		if w.cleanup {
			b.cleanup = slices.DeleteFunc(b.cleanup, func(p *sessionWrite) bool { return p.target == w.target })
		}
	case localipc.CodeDeleteIncomplete:
		if !w.cleanup {
			b.cleanup = append(b.cleanup, w)
		}
		note = m.ui().text("会话已移出，清理未完成 · C 查看待清理项", "Session removed. Cleanup incomplete · C for details")
	case "head_conflict", "session_archived", "not_archived", "not_found":
		note = m.ui().text("目标已变化，未执行", "Target changed. Skipped ") + w.label + m.ui().text(" · 请重新核实", " · Verify again")
	case "invalid_title":
		note = m.ui().text("标题无效或包含敏感内容，未修改", "Title invalid or sensitive. No change.")
	case "run_busy":
		note = m.ui().text("会话仍在执行，未提交更改", "Session busy. Changes not submitted.")
	default:
		note = w.label + m.ui().text("未提交，请核实权限与项目", " not submitted. Check project and permissions.")
	}
	b.invalidate(w.target.Workspace)
	current := m.cfg.Workspace == w.target.Workspace && m.root.TreeID == w.target.TreeID
	if w.key.Method == localipc.DeleteRoot && !w.cleanup && (msg.err == nil || code == localipc.CodeDeleteIncomplete) {
		m.removeSessionDraft(w.target)
		if current {
			cmd := m.enterView(CoreTarget{})
			m.notice = note
			m.refresh(false)
			return cmd
		}
	}
	m.filterSessionDirectory()
	var reload, sync tea.Cmd
	if (d.page == sessionActive || d.page == sessionArchived) && d.workspace == w.target.Workspace {
		reload = m.loadSessionPage(false)
	}
	d.note = note
	if current && m.root.HeadSeq <= w.target.BaseHeadSeq && m.phase == coreReady && m.work == nil && msg.err == nil {
		sync = m.rebuildView()
	}
	return tea.Batch(reload, sync)
}

func (m *coreModel) removeSessionDraft(target localipc.DeleteRootParams) {
	scope := agentScope{target.Workspace, target.TreeID}
	m.forgetDraft(scope)
	delete(m.agentControl.drafts, scope)
	delete(m.chatMedia.drafts, scope)
	drafts := m.otherDrafts[target.Workspace]
	if target.Workspace == m.cfg.Workspace {
		drafts = m.coreSessionDrafts
		if m.draftKey == target.TreeID {
			m.input.Reset()
		}
	}
	delete(drafts.drafts, target.TreeID)
	delete(drafts.selections, target.TreeID)
	delete(drafts.unresolved, target.TreeID)
}
