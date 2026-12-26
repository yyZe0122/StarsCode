package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Only the directory's verified loss of an ordinary lease has an exact head
// and no live run ID. A broken stream or an unknown receipt is not evidence.
func (m *coreModel) agentLostTarget() bool {
	r := m.root
	if m.phase != coreBlocked || r.TreeKind != localipc.TreeKindAgent || r.State != localipc.CodeRunUnresolved {
		return false
	}
	h := m.client.Negotiated()
	return r.RunID == "" && r.HeadSeq > 0 && r.TreeID != "" && r.TreeID == m.draftKey && r.ArchivedAt == "" &&
		!m.sessionBook.locked(r.TreeID) && m.terminalWorkspaceBlock(m.cfg.Workspace) == "" && !m.client.Disconnected() &&
		h.Allows(localipc.ListSessions) && h.Allows(localipc.GetTurnSteers) && h.Allows(localipc.ResolveRootRun)
}

func (m *coreModel) reviewAgentResolve() tea.Cmd {
	p := m.agentControl.panel
	if !m.agentLostTarget() {
		p.note = m.ui().text("先从项目会话列表打开已确证失租的普通会话，断线不能裁决", "Open a chat with a confirmed lost lease from project sessions. Disconnection alone is insufficient.")
		return nil
	}
	if m.agentSessionLocked(p.workspace, p.turn.TreeID) {
		p.note = m.ui().agentVerifyNotice()
		return nil
	}
	tree, head, c := m.root.TreeID, m.root.HeadSeq, p.client
	rows := m.sessionBook.pages[sessionScope{workspace: p.workspace}].Sessions
	var after string
	if i, ok := slices.BinarySearchFunc(rows, tree, sessionByID); ok && i > 0 {
		after = rows[i-1].TreeID
	}
	p.review = &agentReview{write: &agentWrite{agentScope: m.agentScope(), label: m.ui().text("失租裁决 · 记为失败", "Lost lease · Mark failed"), head: head},
		params: localipc.ResolveRootRunParams{Workspace: p.workspace, TreeID: tree, BaseHeadSeq: head, State: "failed"},
		scope:  m.ui().text("仅记录结局，不停止进程，不撤销改动，不重发。先查原进程和外部任务，确认均已停止、不会再写文件，并核对已有改动与外部影响。", "This only records the outcome. It cannot stop processes, undo changes or resend. Verify the original process and external tasks have stopped, cannot write files, and check existing changes and external effects.")}
	p.scroll, p.checked, p.armed = 0, false, false
	return p.read(m, "resolve", func(ctx context.Context) agentControlMsg {
		page, err := c.ListSessions(ctx, localipc.ListSessionsParams{Workspace: p.workspace, AfterID: after, Limit: localipc.WorkspaceIndexLimit})
		if err != nil || !slices.ContainsFunc(page.Sessions, func(r localipc.SessionSummary) bool {
			return r.TreeID == tree && r.TreeKind == localipc.TreeKindAgent && r.State == "unresolved" && r.HeadSeq == head && r.ArchivedAt == ""
		}) {
			return agentControlMsg{err: localipc.Error{Code: localipc.CodeHeadConflict}}
		}
		v, err := c.GetTurnSteers(ctx, localipc.GetTurnSteersParams{Workspace: p.workspace, TreeID: tree})
		return agentControlMsg{steers: v, err: err}
	})
}

// Include collapsed descendants. Unrelated text events may advance the head
// while the operator is reading. A different admission or path expires it.
func (m *coreModel) agentTaskScope(task string) string {
	path := m.interactionPath(task)
	if len(path) < 2 || !m.agentLive() || m.sessionReadOnly() || m.inCancelledScope(task) ||
		!m.client.Negotiated().Allows(localipc.CancelTask) {
		return ""
	}
	for _, id := range path {
		if driver.TaskTerminal(m.root.TreeState[m.tasks.index[id]].State).Valid() {
			return ""
		}
	}
	var children []string
	for _, node := range m.root.TreeState {
		if node.TaskID != task && !driver.TaskTerminal(node.State).Valid() && slices.Contains(m.interactionPath(node.TaskID), task) {
			children = append(children, node.TaskID+m.ui().executionSuffix(m.root.TreeID, node.TaskID, m.tasks.executions[node.TaskID].admission))
		}
	}
	return fmt.Sprintf(m.ui().text("仅取消本次执行及所有活动后代（当前 %d 个）。父任务和兄弟分支继续，已有改动不会撤销。\n路径 %s\n%s", "Cancel only this execution and its active descendants (%d now). Parent and sibling branches continue. Existing changes remain.\nPath %s\n%s"),
		len(children), strings.Join(path, " → "), strings.Join(children, "\n"))
}

func (m *coreModel) openAgentCancel() tea.Cmd {
	task := m.tasks.focus
	scope := m.agentTaskScope(task)
	if scope == "" || !m.readyToWrite() {
		m.selectionNotice(m.ui().text("请在已同步的普通活动轮选择未取消的子任务", "Choose a subtask that has not been cancelled in a synced, active chat turn."))
		return nil
	}
	p := m.newAgentPanel()
	a := &agentWrite{agentScope: m.agentScope(), run: p.turn.RunID, task: task, label: m.ui().text("取消子任务本次执行", "Cancel this subtask execution"),
		head: m.root.HeadSeq, admission: m.tasks.executions[task].admission}
	p.review = &agentReview{write: a, scope: scope}
	if a.admission != 0 {
		p.finishTaskLookup(m, agentControlMsg{status: "open", admission: a.admission})
		return nil
	}
	if !p.client.Negotiated().Allows(localipc.TaskHistory) {
		p.review, p.note = nil, m.ui().text("无执行号及历史权限，不能取消", "Cannot cancel without the execution ID or history access.")
		return nil
	}
	params := localipc.TaskHistoryParams{Workspace: a.workspace, TreeID: a.tree, TaskID: task, HeadSeq: a.head}
	l := m.ui()
	return p.read(m, "cancel", func(ctx context.Context) agentControlMsg {
		return l.readAgentExecution(ctx, p.client, params, a.run)
	})
}

func (p *agentControlPanel) taskCurrent(m *coreModel) bool {
	r := p.review
	a := r.write
	live := m.tasks.executions[a.task].admission
	return m.readyToWrite() && m.tasks.focus == a.task && a.admission > m.root.StartSeq && a.admission <= a.head &&
		m.root.HeadSeq >= a.head && (live == 0 || live == a.admission) && r.scope == m.agentTaskScope(a.task)
}

func (p *agentControlPanel) finishTaskLookup(m *coreModel, msg agentControlMsg) {
	a := p.review.write
	a.admission = msg.admission
	if msg.status != "open" || !p.taskCurrent(m) {
		p.review, p.note = nil, m.ui().text("未核实到原活动执行或范围已变，返回任务树重选", "Original execution unverified or scope changed. Reselect in task tree.")
		return
	}
	p.review.params = localipc.CancelTaskParams{Workspace: p.workspace, TreeID: a.tree, RunID: a.run, TaskID: a.task, AdmissionSeq: a.admission}
	sameExecution := func(w *agentWrite) bool {
		return a.agentScope == w.agentScope && a.run == w.run && a.task == w.task && a.admission == w.admission
	}
	for _, w := range m.agentControl.pending {
		if w.method() == localipc.CancelTask && sameExecution(w) {
			p.showReceipt(w)
			return
		}
	}
	if w := m.agentControl.lastCancel; w != nil && sameExecution(w) {
		p.review, p.execution, p.note = nil, w, m.ui().text("已受理本次取消，按 H 核实执行记录", "Cancellation accepted. H to check execution history.")
	}
}

// Walk backwards on a fixed head, stopping at the newest invocation. During
// verification AdmissionSeq is also pinned, even if the task has since resumed.
func (l uiLanguage) readAgentExecution(ctx context.Context, c *coreclient.Client, params localipc.TaskHistoryParams, run string) agentControlMsg {
	var admission int64
	if params.AdmissionSeq != nil {
		admission = *params.AdmissionSeq
	}
	invalid := agentControlMsg{err: localipc.Error{Code: localipc.CodeInvalidResult}}
	for {
		page, err := c.TaskHistory(ctx, params)
		if err != nil {
			return agentControlMsg{err: err}
		}
		h := page.TaskHistory
		for _, row := range slices.Backward(h.Records) {
			if admission == 0 {
				admission = row.AdmissionSeq
			}
			if row.RunID != run || row.AdmissionSeq != admission {
				return invalid
			}
			switch {
			case row.Type == "task_end", row.Type == "task.state" && driver.TaskTerminal(row.State).Valid():
				return agentControlMsg{admission: admission, status: l.taskStateName(row.State)}
			case row.Type == "task.cancel_requested":
				return agentControlMsg{admission: admission, status: l.text("已记录取消请求，未见终态", "Cancellation recorded, no terminal state seen")}
			case row.Type == "task.admitted" && row.Seq == admission:
				return agentControlMsg{admission: admission, status: "open"}
			}
		}
		if !h.HasMore || h.NextBeforeSeq <= 1 || params.BeforeSeq != nil && h.NextBeforeSeq >= *params.BeforeSeq {
			return invalid
		}
		params.BeforeSeq = new(h.NextBeforeSeq)
	}
}

func (m *coreModel) checkAgentExecution(a *agentWrite) tea.Cmd {
	p := m.agentControl.panel
	c := p.client
	h := c.Negotiated()
	if a == nil || a.method() != localipc.CancelTask || a.workspace != p.workspace || !a.receipt.CanCheck(c) ||
		!h.Allows(localipc.RootView) || !h.Allows(localipc.TaskHistory) {
		p.note = m.ui().text("当前无法核实原执行", "Cannot verify original execution now.")
		return nil
	}
	l := m.ui()
	return p.read(m, "history", func(ctx context.Context) agentControlMsg {
		v, err := c.RootView(ctx, localipc.RootViewParams{Workspace: a.workspace, TreeID: a.tree})
		root := v.RootView
		if err != nil || root.TreeID != a.tree || root.TreeKind != localipc.TreeKindAgent || root.HeadSeq < a.head {
			return agentControlMsg{err: localipc.Error{Code: localipc.CodeInvalidResult}}
		}
		r := l.readAgentExecution(ctx, c, localipc.TaskHistoryParams{Workspace: a.workspace, TreeID: a.tree,
			TaskID: a.task, HeadSeq: root.HeadSeq, AdmissionSeq: new(a.admission)}, a.run)
		if r.status == "open" {
			r.status = l.text("未见取消或终态", "No cancellation or terminal state seen")
		}
		r.status = fmt.Sprintf(l.text("截至 #%d · 任务 %s · 执行 #%d · %s", "Through #%d · Task %s · Execution #%d · %s"), root.HeadSeq, a.task, a.admission, r.status)
		return r
	})
}
