package tui

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const controlStale = "进度、待项或授权已变化，按 Esc 返回并重新核对"

type starControls struct {
	panel   *starControl
	drafts  map[controlDraftKey]*coreAnswerEditor
	pending []*starControlWrite
}

type controlDraftKey struct {
	instance, workspace, workspaceKey, tree string
	run, pending, node                      string
	version                                 int64
	evidence                                [32]byte
}

// The visit owns its reads and its frozen selection. Drafts and unresolved
// writes survive navigation independently of the Agent's conversation.
type starControl struct {
	watch         *starsWatch
	agentTurn     coreRunView
	row           localipc.WorkflowSessionSummary
	snapshot      coreclient.WorkflowSnapshot
	selected      *localipc.WorkflowNode
	page, note    string
	focus, scroll int
	read          *starControlRead
	editor        *coreAnswerEditor
	edit          controlOption
	review        *controlReview
	receipt       *starControlWrite
	manual, armed bool

	limits   map[string]int
	override string
	model    *localipc.CatalogItem
	models   []localipc.CatalogItem

	pending []localipc.Pending
	index   int
	card    *coreInteractionCard
	answers map[localipc.Pending]*coreInteractionCard
	gate    *localipc.WorkflowNode
	input   int
	preview *localipc.CheckpointReply
	media   *starMediaPreview
}

type controlOption struct {
	op, id, label string
	old, max      int
}

type controlReview struct {
	params            any
	label             string
	detail            []string
	effects, checked  bool
	terminate, second bool
	draft             controlDraftKey
}

func (s *starControls) close() {
	if p := s.panel; p != nil {
		if p.read != nil {
			p.read.stop()
		}
		p.closeMedia()
	}
	s.panel = nil
}

func (s *starControls) find(tree string) *starControlWrite {
	for _, w := range s.pending {
		if tree == "" || w.tree == tree {
			return w
		}
	}
	return nil
}

func (s *starControls) draft(key controlDraftKey) *coreAnswerEditor {
	if s.drafts == nil {
		s.drafts = make(map[controlDraftKey]*coreAnswerEditor)
	}
	if s.drafts[key] == nil {
		s.drafts[key] = &coreAnswerEditor{}
	}
	return s.drafts[key]
}

func (p *starControl) draftKey() controlDraftKey {
	return controlDraftKey{instance: p.snapshot.InstanceID, workspace: p.row.Workspace, workspaceKey: p.row.WorkspaceKey, tree: p.row.TreeID}
}

func (p *starControl) graph() *workflow.ExecutionGraph { return p.snapshot.Items["graph"].Graph }
func (p *starControl) state() *localipc.WorkflowState  { return p.snapshot.Items["state"].State }
func (p *starControl) decision() *localipc.WorkflowPending {
	return p.snapshot.Items["pending"].Pending
}
func (p *starControl) node(id string) *localipc.WorkflowNode {
	return p.snapshot.Items["node/"+id].Node
}
func (p *starControl) star() *localipc.WorkflowNode { return p.node(p.graph().StarID()) }
func (p *starControl) runID() string {
	if d := p.decision(); d != nil {
		return d.RunID
	}
	return p.state().RunID
}

func (p *starControl) current(m *coreModel) bool {
	s := &m.stars
	row, v, n, ok := m.starsTask()
	if !ok || s.controls.panel != p || s.watch != p.watch || s.client != m.client || s.controls.find(row.TreeID) != nil ||
		row.Workspace == "" || row.ArchivedAt != "" || !reflect.DeepEqual(row, p.row) || v.TreeID != row.TreeID ||
		v.InstanceID != m.client.Negotiated().InstanceID || v.InstanceID != p.snapshot.InstanceID ||
		v.StateSeq <= 0 || v.StateSeq != p.snapshot.StateSeq || !reflect.DeepEqual(v.Items, p.snapshot.Items) ||
		n.NodeID != p.selected.NodeID || !m.client.Negotiated().Allows(localipc.WorkflowView) ||
		p.media != nil && !p.mediaCurrent(m, p.media) {
		return false
	}
	st, star := p.state(), p.star()
	if st.Completed || st.Terminated || star == nil || star.TaskID != row.TreeID || star.AdmissionSeq <= 0 ||
		star.AdmissionSeq > v.StateSeq || star.RunID == "" {
		return false
	}
	if p.agentTurn.TreeID != "" && !p.currentAgentTurn(m) {
		return false
	}
	if d := p.decision(); d != nil {
		return d.RunID == star.RunID && d.PendingID != "" && (d.Kind == "needs_decision" && st.RunID == "" ||
			d.Kind == "lost_run" && d.RunID == st.RunID && slices.Equal(d.Actions, []string{"resolve_run"}))
	}
	return st.RunID == "" || st.RunID == star.RunID
}

func (p *starControl) canSupplement() bool {
	st, d := p.state(), p.decision()
	return st.CanSupplement && !st.CompleteRequested && (d == nil || d.Kind != "lost_run")
}

func (p *starControl) active() bool {
	return p.decision() == nil && p.state().RunID != "" && p.star().Status == workflow.NodeRunning && !p.star().CancelRequested
}

func (p *starControl) canCancelTask() bool {
	n := p.selected
	def, _ := p.graph().Node(n.NodeID)
	return p.active() && def.Kind == workflow.Planet && p.state().InFlight == n.NodeID && n.Status == workflow.NodeRunning &&
		n.RunID == p.runID() && n.TaskID != "" && n.TaskID != p.row.TreeID && n.AdmissionSeq > p.star().AdmissionSeq &&
		n.AdmissionSeq <= p.snapshot.StateSeq && !n.CancelRequested
}

func (m *coreModel) openStarControl(key string) tea.Cmd {
	s := &m.stars
	if w := s.controls.find(s.watch.row.TreeID); w != nil {
		m.openControlReceipt(w)
		return nil
	}
	row, v, node, ok := m.starsTask()
	if !ok {
		s.note = "当前图不可操作，请核实任务回执和进度"
		return nil
	}
	p := &starControl{row: row, watch: s.watch, snapshot: v, selected: node, page: "menu"}
	s.controls.panel = p
	if !p.current(m) {
		s.controls.close()
		s.note = "任务已结束或进度未核实"
		return nil
	}
	s.epoch++
	s.note = ""
	m.motion.openPanel()
	switch key {
	case "a", "A":
		if !p.canSupplement() {
			s.controls.close()
			s.note = "当前不能补充要求"
			return nil
		}
		p.supplement(m)
	case "f6":
		return p.interactions(m)
	case "enter":
		p.page = "decision"
	}
	return nil
}

func (p *starControl) supplement(m *coreModel) {
	p.show("supplement")
	p.editor = m.stars.controls.draft(p.draftKey())
	p.edit = controlOption{op: "supplement", label: "补充要求", max: workflow.MaxPublicationBytes}
}

type starControlRead struct {
	stop  context.CancelFunc
	label string
}
type starControlReadMsg struct {
	media *starMediaPreview
	job   *starControlRead
	apply func(*coreModel, *starControl) tea.Cmd
	err   error
}

// Capture the read target before scheduling fn. A stream event can clear the
// live panel at any time. Only apply runs on the UI thread after revalidation.
func (p *starControl) query(label string, fn func(context.Context, *coreclient.Client) starControlReadMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(p.watch.ctx, 30*time.Second)
	job := &starControlRead{stop, label}
	p.read, p.note = job, ""
	client := p.watch.client
	return func() tea.Msg {
		defer stop()
		msg := fn(ctx, client)
		msg.job = job
		return msg
	}
}

func (m *coreModel) receiveStarControlRead(msg starControlReadMsg) tea.Cmd {
	p := m.stars.controls.panel
	if p == nil || p.read != msg.job || msg.job == nil {
		if msg.media != nil {
			_ = msg.media.client.Close()
		}
		return nil
	}
	p.read = nil
	if v := msg.media; v != nil {
		if !p.current(m) || !p.mediaCurrent(m, v) {
			_ = v.client.Close()
			p.show("expired")
			return nil
		}
		p.media, p.scroll = v, 0
		c := v.client
		return func() tea.Msg {
			<-c.Done()
			return starMediaClosed{}
		}
	}
	if !p.current(m) {
		return nil
	}
	if msg.err != nil {
		p.armed = false
		p.note = "核实失败，请返回重读"
		switch coreErrorCode(msg.err) {
		case localipc.CodeInteractionNotPending:
			p.note = "待项已失效或在另一端应答，未提交"
		case localipc.CodeWorkflowDecisionConflict:
			p.note = controlStale
		case localipc.CodeUnsupportedCommand:
			p.note = "当前连接未获授权"
		}
		// No unverified detail may survive a rejected recheck.
		if p.card != nil || p.review != nil {
			p.show("expired")
		}
		return nil
	}
	return msg.apply(m, p)
}

func (p *starControl) show(page string) {
	p.page, p.focus, p.scroll = page, 0, 0
	p.armed = false
	if page == "expired" {
		p.closeMedia()
		if p.read != nil {
			p.read.stop()
			p.read = nil
		}
		p.editor, p.review, p.card, p.gate, p.preview = nil, nil, nil, nil, nil
		p.pending, p.answers = nil, nil
	} else {
		p.note = ""
	}
}

func (p *starControl) confirm(r controlReview) {
	p.review, p.armed, p.scroll, p.note = &r, false, 0, ""
}

func (p *starControl) textEditor() *coreAnswerEditor {
	if p.read != nil || p.review != nil || p.preview != nil || p.receipt != nil {
		return nil
	}
	if p.card != nil && p.card.manuallyFocused() {
		return &p.card.editor
	}
	return p.editor
}

func (p *starControl) paste(m *coreModel, text string) {
	e := p.textEditor()
	if e == nil || !p.current(m) {
		return
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	before := *e
	e.insert(text)
	p.checkEdit(e, before)
}

func (p *starControl) checkEdit(e *coreAnswerEditor, before coreAnswerEditor) {
	limit := p.edit.max
	if p.card != nil && p.card.manuallyFocused() {
		limit = coreAnswerLimit
	}
	p.note = ""
	if p.edit.op == "total" || p.edit.op == "retry" || p.edit.op == "rework" {
		limit = 4
	}
	if !utf8.ValidString(e.text) || starUnsafe(e.text, true) || len(e.text) > limit {
		*e = before
		p.note = fmt.Sprintf("未写入。仅限 UTF-8 正文，最多 %d 字节", limit)
	}
}

func controlText(text string, limit int) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) && len(text) <= limit && !starUnsafe(text, true) && !starSensitive(text)
}
