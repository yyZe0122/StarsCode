package tui

import (
	"context"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Keep receipt evidence separate from the current graph. Neither a later
// state_seq nor a disappearing interaction proves who submitted a command.
type starControlWrite struct {
	media                                        *coreclient.WorkflowMediaWrite
	mediaClient                                  *coreclient.Client
	attempt                                      *coreclient.WorkflowControlAttempt
	agent                                        *agentControlReceipt
	workspace, tree, run, pending, label, target string
	seq                                          int64
	draft                                        controlDraftKey
	job                                          *starControlWriteJob
}
type starControlWriteJob struct {
	gen    uint64
	host   string
	client *coreclient.Client
	panel  *starControl
	check  bool
}
type starControlWriteMsg struct {
	write *starControlWrite
	job   *starControlWriteJob
	err   error
}

func (p *starControl) commit(m *coreModel) tea.Cmd {
	r := p.review
	if !p.current(m) || !p.armed || r.effects && !r.checked || r.terminate && !r.second {
		return nil
	}
	p.armed = false
	if reason := m.terminalWorkspaceBlock(p.row.Workspace); reason != "" {
		p.note = reason
		return nil
	}
	switch v := r.params.(type) {
	case localipc.MediaExportParams:
		return p.commitExport(v)
	case localipc.WorkflowResolveRunParams:
		v.Confirmed, v.Terminate = r.checked, r.terminate
		r.params = v
		return p.send(m)
	case localipc.WorkflowSupplementParams:
		return p.send(m)
	case localipc.WorkflowDecideParams:
		v.PromptLanguage = m.promptLanguage()
		r.params = v
		if v.Args.Model == "" {
			return p.send(m)
		}
	}
	// Ordinary answers and cancellations have no graph CAS. Re-read the
	// authorized root and exact interaction before the final UI-side check.
	frozen := *p
	return p.query("重新核对目标和授权", func(ctx context.Context, c *coreclient.Client) starControlReadMsg {
		err := frozen.verifyTarget(ctx, c)
		return starControlReadMsg{err: err, apply: func(m *coreModel, p *starControl) tea.Cmd { return p.send(m) }}
	})
}

func (p *starControl) verifyTarget(ctx context.Context, c *coreclient.Client) error {
	if v, ok := p.review.params.(localipc.WorkflowDecideParams); ok {
		def, _ := p.graph().Node(v.Args.NodeID)
		items, err := p.readModels(ctx, c, def)
		if err != nil {
			return err
		}
		provider, _, ok := driver.SplitModelRef(v.Args.Model)
		if !ok || !p.modelAllowed() || !slices.ContainsFunc(items, func(item localipc.CatalogItem) bool {
			if !c.Negotiated().Allows(localipc.ConfigCatalog) {
				return p.model.Manual && p.model.Driver == "" && item.Manual
			}
			return item.ProviderID == provider && item.Driver == p.model.Driver &&
				(item.Model == v.Args.Model || item.Model == "" && item.Manual && p.model.Manual)
		}) {
			return controlConflict
		}
		return nil
	}
	root, err := p.readRoot(ctx, c)
	if err != nil {
		return err
	}
	if p.card != nil {
		if err := p.verifyInteraction(ctx, c, root); err != nil {
			return err
		}
	}
	if v, ok := p.review.params.(localipc.CancelTaskParams); ok {
		if !p.canCancelTask() || !slices.ContainsFunc(root.TreeState, func(n localipc.TreeNode) bool {
			return n.TaskID == v.TaskID && n.ParentTaskID == root.TreeID && (n.State == "running" || n.State == "waiting" || n.State == "admitted" || n.State == "queued")
		}) {
			return controlConflict
		}
	}
	return c.CheckWorkflowControlView(ctx, p.row.Workspace, p.snapshot)
}

func (p *starControl) send(m *coreModel) tea.Cmd {
	if !p.current(m) {
		return nil
	}
	r := p.review
	a, err := m.client.PrepareWorkflowControl(r.params)
	if err != nil {
		p.note = "请求或授权无效，未提交"
		return nil
	}
	w := &starControlWrite{attempt: a, workspace: p.row.Workspace, tree: p.row.TreeID, run: p.runID(), seq: p.snapshot.StateSeq,
		label: r.label, draft: r.draft}
	if d := p.decision(); d != nil {
		w.pending = d.PendingID
	}
	if r.terminate && a.Key().Method == localipc.WorkflowResolveRun {
		w.label += "并永久终止实例"
	}
	if p.card != nil {
		w.target = "任务 " + p.card.key.TaskID + " · " + interactionName(p.card.key.Pending)
	}
	if p.gate != nil {
		w.target += " · 人工门 " + p.gate.NodeID
	}
	if a.Key().Method == localipc.CancelTask {
		w.target = fmt.Sprintf("任务 %s · 执行 #%d", p.selected.TaskID, p.selected.AdmissionSeq)
	}
	if v, ok := r.params.(localipc.WorkflowDecideParams); ok && v.Args.NodeID != "" {
		w.target = "节点 " + v.Args.NodeID
	}
	c := &m.stars.controls
	c.pending = append(c.pending, w)
	m.openControlReceipt(w)
	return c.panel.write(m, false)
}

func (m *coreModel) openControlReceipt(w *starControlWrite) {
	if w == nil {
		m.stars.note = "没有待核实的控制请求"
		return
	}
	m.stars.controls.close()
	m.stars.epoch++
	m.stars.controls.panel = &starControl{receipt: w}
}

func (p *starControl) write(m *coreModel, check bool) tea.Cmd {
	w := p.receipt
	if w.job != nil {
		return nil
	}
	job := &starControlWriteJob{client: m.client, panel: p, check: check, gen: m.gen, host: m.cfg.Workspace}
	w.job = job
	parent, dial := m.ctx, m.cfg.Redial
	p.manual, p.armed, p.note = false, false, ""
	return func() tea.Msg {
		ctx, stop := context.WithTimeout(parent, 30*time.Second)
		defer stop()
		msg := starControlWriteMsg{write: w, job: job}
		if w.media != nil {
			msg.err = w.export(ctx, job, dial)
		} else if w.agent != nil {
			msg.err = w.agent.check(ctx, job.client)
		} else if job.check {
			msg.err = job.client.CheckWorkflowControl(ctx, w.attempt)
		} else {
			msg.err = w.attempt.WriteOnce(ctx)
		}
		return msg
	}
}

func (m *coreModel) receiveStarControlWrite(msg starControlWriteMsg) tea.Cmd {
	w, job := msg.write, msg.job
	if job == nil || w.job != job {
		return nil
	}
	w.job = nil
	p := m.stars.controls.panel
	// Closing or switching away revokes this view's right to apply a reply,
	// even after reopening the same request or returning to the same tree.
	if !m.stars.open || p != job.panel || p.receipt != w || job.client != m.client ||
		m.gen != job.gen || m.cfg.Workspace != job.host {
		return nil
	}
	code := coreErrorCode(msg.err)
	if msg.err != nil && (code == localipc.CodeRunUnresolved || code == "") {
		p.note = "结果未知，锁定本笔。R 查回执"
		if m.client.Disconnected() {
			return m.reconnectStars()
		}
		return nil
	}
	note := w.label + "已确认"
	switch code {
	case "":
		switch w.receiptQuery().Method {
		case localipc.MediaExport:
			note = "生成图已导出，未提交审批"
		case localipc.WorkflowSupplement:
			note = "Core 已收下补充，处理进度以待处理数为准"
		case "cancel_run", localipc.CancelTask:
			note = "取消请求已收下，等待实际结算"
		case "answer_approval", localipc.WorkflowGateAnswer:
			note = "审批已提交，验收结论以任务记录为准"
		}
	case localipc.CodeInteractionNotPending:
		note = "本笔未生效，待项已失效或被其他端处理"
	case localipc.CodeWorkflowDecisionConflict:
		note = "图或待项已变化，未提交，请重新核实"
	case localipc.CodeCancelled:
		note = "未提交，请核实连接后重新操作"
	default:
		note = "Core 拒绝本笔请求 · " + code
	}
	m.motion.result(msg.err == nil)
	m.settleControl(w, note, msg.err == nil)
	return nil
}

func (m *coreModel) settleControl(w *starControlWrite, note string, clearDraft bool) {
	c := &m.stars.controls
	if clearDraft {
		delete(c.drafts, w.draft)
	}
	c.pending = slices.DeleteFunc(c.pending, func(v *starControlWrite) bool { return v == w })
	c.close()
	m.stars.note = note
}

func (p *starControl) receiptKey(m *coreModel, key string) tea.Cmd {
	list, w := m.stars.controls.pending, p.receipt
	switch key {
	case "esc":
		if p.manual {
			p.manual, p.armed = false, false
		} else {
			m.stars.controls.close()
		}
	case "up", "down", "pgup", "pgdown", "home", "end":
		p.move(m, key)
	case "tab", "shift+tab":
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		m.openControlReceipt(list[(slices.Index(list, w)+step+len(list))%len(list)])
	case "r", "R":
		if w.job == nil && !p.manual {
			if m.client.Disconnected() {
				return m.reconnectStars()
			}
			return p.write(m, true)
		}
	case "v", "V":
		if w.job == nil {
			p.manual, p.armed, p.scroll = true, false, 0
		}
	case "right":
		p.armed = p.manual
	case "left":
		p.armed = false
	case "enter":
		if p.manual && p.armed && w.job == nil {
			m.settleControl(w, "仅按人工核实解除本笔锁定，未重发，保留原草稿", false)
		}
	}
	return nil
}
