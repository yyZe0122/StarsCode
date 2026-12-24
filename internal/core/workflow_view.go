package core

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// A reader may inspect an unresolved run. No executor, private snapshot or
// interaction details participate in validating the committed projection.
func (c *Core) withWorkflowTree(ctx context.Context, workspace, id string, read func(context.Context, *turnTree) error) error {
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()
	w, err := c.historyWorkspace(workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	if !idPattern.MatchString(id) {
		return errNotFound
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()
	t := c.tree(id)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(ctx) {
		return context.Cause(ctx)
	}
	defer t.mu.Unlock()
	if s := t.state; s != nil && s.view.Seq != 0 {
		if !w.matches(s.workspace, s.workspaceID) || s.workflow == nil {
			return errNotFound
		}
	} else {
		first, err := c.log.FirstEvent(ctx, id)
		if errors.Is(err, fs.ErrNotExist) || err == nil && first.Type != runStarted {
			return errNotFound
		}
		if err != nil {
			return commandError(errStorage, err)
		}
		start, err := decodeFirstRoot(first, c.history)
		if err != nil {
			return commandError(errStorage, err)
		}
		if start.WorkflowVersion == 0 || !w.matches(start.Workspace, start.WorkspaceID) {
			return errNotFound
		}
	}
	if t.problem != nil {
		return t.problem
	}
	if t.lease.Load() == nil {
		_, err = c.syncTree(ctx, t, w.matches)
	}
	if c.life.Err() != nil {
		return errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return err
	}
	if t.graph == nil || !c.server.BindHistoryTree(ctx, id) {
		return errNotFound
	}
	return read(ctx, t)
}

func (c *Core) WorkflowView(ctx context.Context, p localipc.WorkflowViewParams) (localipc.WorkflowViewResult, error) {
	var snapshot workflowSnapshot
	err := c.withWorkflowTree(ctx, p.Workspace, p.TreeID, func(ctx context.Context, t *turnTree) error {
		if p.HeadSeq < 0 || (p.HeadSeq == 0) != (p.AfterKey == "") {
			return errInvalidHistoryCursor
		}
		if p.HeadSeq == 0 {
			p.HeadSeq = t.state.view.Seq
		}
		if p.HeadSeq > t.state.view.Seq {
			return errWorkflowAhead
		}
		if p.HeadSeq >= t.state.workflow.StateSeq {
			snapshot = c.workflowSnapshot(t, t.state)
			return nil
		}
		for _, v := range slices.Backward(t.graph.versions) {
			if v.StateSeq <= p.HeadSeq {
				snapshot = v
				return nil
			}
		}
		var err error
		snapshot, err = c.replayWorkflowPage(ctx, t, p.HeadSeq)
		return err
	})
	if err != nil {
		return localipc.WorkflowViewResult{}, err
	}
	return snapshot.page(p)
}

// A page can outlive the subscription window. Rebuild only its already
// confirmed prefix, without seeding or publishing a second time.
func (c *Core) replayWorkflowPage(ctx context.Context, t *turnTree, head int64) (workflowSnapshot, error) {
	s := emptyTree(t.id)
	for s.view.Seq < head {
		rows, err := c.log.ReadPage(ctx, t.id, head, s.view.Seq+1, int(min(head-s.view.Seq, 64)))
		if err != nil {
			return workflowSnapshot{}, commandError(errStorage, err)
		}
		for _, row := range rows {
			record, err := decodeVersionedTreeRecord(row, s.interactionVersion)
			if err != nil {
				return workflowSnapshot{}, commandError(errStorage, err)
			}
			view, err := s.project(row.Seq, record, c.history)
			if err != nil {
				return workflowSnapshot{}, commandError(errStorage, err)
			}
			s.apply(view, record, c.history)
		}
	}
	return c.workflowSnapshot(t, s), nil
}

type workflowSnapshot struct {
	*workflow.Runtime
	lostID           string
	goalUnavailable  bool
	canSupplement    bool
	strictAcceptance bool
	acceptance       *localipc.WorkflowAcceptance
}

func (c *Core) workflowSnapshot(t *turnTree, s *treeState) workflowSnapshot {
	v := workflowSnapshot{Runtime: s.workflow, canSupplement: c.canSupplement(t, s)}
	// Recovery needs the same recipient and tool access as supplements.
	// Only admission opens and filters the private text.
	v.goalUnavailable = !v.canSupplement && s.workflow.SeedRecoveryPending()
	v.strictAcceptance = s.strictAcceptance != nil && *s.strictAcceptance
	if s.acceptance != nil {
		v.acceptance = new(s.acceptance.counts)
	}
	if s.active != "" && s.instance != c.instance && t.lease.Load() == nil {
		v.lostID = s.workflow.LostPendingID(s.instance)
	}
	return v
}

func (v workflowSnapshot) page(p localipc.WorkflowViewParams) (localipc.WorkflowViewResult, error) {
	items := v.items()
	if p.AfterKey != "" {
		i, found := slices.BinarySearchFunc(items, p.AfterKey, func(item localipc.WorkflowItem, key string) int {
			return strings.Compare(item.Key, key)
		})
		if !found || i+1 == len(items) {
			return localipc.WorkflowViewResult{}, errInvalidHistoryCursor
		}
		items = items[i+1:]
	}
	page := localipc.WorkflowPage{TreeID: v.TreeID, HeadSeq: p.HeadSeq, StateSeq: v.StateSeq}
	for n := min(len(items), 64); n > 0; n /= 2 {
		page.Items = items[:n]
		if n < len(items) {
			page.NextAfterKey = items[n-1].Key
		}
		if _, err := localipc.WorkflowViewSize(page); err == nil {
			return localipc.WorkflowViewResult{WorkflowView: page}, nil
		} else if !errors.Is(err, localipc.ErrFrameSize) {
			return localipc.WorkflowViewResult{}, localipc.CommandError("invalid_result")
		}
	}
	return localipc.WorkflowViewResult{}, localipc.CommandError("receipt_too_large")
}

// The list and full graph share exactly the same decision and lease state.
func (v workflowSnapshot) status() (workflow.Actions, localipc.WorkflowState, *localipc.WorkflowPending) {
	r := v.Runtime
	a := r.Actions()
	remaining := a.RemainingAttempts
	if r.NeedsDecision != nil || v.lostID != "" {
		// Reserve a possible successor when displaying redirect targets,
		// but report only attempts actually spent.
		a = r.DecisionActions()
	}
	return a, localipc.WorkflowState{
		RunID: r.Root.RunID, InFlight: r.InFlight, TotalAttempts: r.TotalAttempts,
		FollowupAttempts: r.FollowupAttempts, RemainingAttempts: remaining,
		CanSeed: a.CanSeed, CanComplete: a.CanComplete, CompleteRequested: r.CompleteRequested,
		CanSupplement: v.canSupplement, PendingRequirements: r.PendingRequirements(), RequirementsSeq: r.RequirementsSeq,
		StrictAcceptance: v.strictAcceptance, Acceptance: v.acceptance,
		Completed: r.Completed, Terminated: r.Terminated,
	}, v.pending(a, remaining)
}

// Only public execution metadata crosses the wire. The graph's canonical
// edge and node order also gives the lexical order of the complete keys.
func (v workflowSnapshot) items() []localipc.WorkflowItem {
	r := v.Runtime
	a, state, pending := v.status()
	items := make([]localipc.WorkflowItem, 0, len(r.Graph.Edges)+len(r.Graph.Nodes)+3)
	for _, e := range r.Graph.Edges {
		// Every non-rework input is mandatory at admission, including
		// gate requests. Invalidation does not erase that traversal.
		edge := &localipc.WorkflowEdge{EdgeID: e.EdgeID, Traversed: r.Nodes[e.To].AdmissionSeq != 0}
		if e.Kind == workflow.Rework {
			edge.Reworks, edge.RemainingReworks = r.Reworks[e.EdgeID], a.RemainingReworks[e.EdgeID]
			edge.Traversed = edge.Reworks != 0
			for _, action := range a.Reworks {
				if action.EdgeID == e.EdgeID {
					edge.ReviewSeq = action.ReviewSeq
					break
				}
			}
		}
		items = append(items, localipc.WorkflowItem{Key: "edge/" + e.EdgeID, Edge: edge})
	}
	items = append(items, localipc.WorkflowItem{Key: "graph", Graph: &r.Graph})
	for _, n := range r.Graph.Nodes {
		id := n.NodeID
		s := r.Nodes[id]
		items = append(items, localipc.WorkflowItem{Key: "node/" + id, Node: &localipc.WorkflowNode{
			NodeID: id, Status: s.Status, Valid: s.Valid, RunID: s.RunID, TaskID: s.TaskID, AdmissionSeq: s.AdmissionSeq,
			AttemptNo: s.AttemptNo, Retries: s.Retries, RemainingRetries: a.RemainingRetries[id],
			Ready: slices.Contains(a.Ready, id), Unmet: slices.Contains(a.Unmet, id), CancelRequested: s.CancelRequested,
			InteractionID: s.InteractionID, Review: s.Review, ReviewSeq: s.ReviewSeq,
			Inputs: s.Inputs, Outputs: s.Outputs, OutputAttemptNo: s.OutputAttemptNo,
		}})
	}
	if pending != nil {
		items = append(items, localipc.WorkflowItem{Key: "pending", Pending: pending})
	}
	return append(items, localipc.WorkflowItem{Key: "state", State: &state})
}

func (v workflowSnapshot) pending(a workflow.Actions, remaining int) *localipc.WorkflowPending {
	if v.lostID != "" {
		return &localipc.WorkflowPending{Kind: "lost_run", PendingID: v.lostID, RunID: v.Root.RunID, Actions: []string{"resolve_run"}}
	}
	d := v.NeedsDecision
	if d == nil {
		return nil
	}
	p := &localipc.WorkflowPending{
		Kind: "needs_decision", PendingID: v.PendingID(), RunID: v.Nodes[v.Graph.StarID()].RunID,
		Reason: d.Reason, NodeID: d.NodeID, EdgeID: d.EdgeID, AttemptNo: d.AttemptNo, ReviewSeq: d.ReviewSeq,
	}
	if v.goalUnavailable {
		p.Actions = []string{"terminate"}
		return p
	}
	if workflow.IsResumeRejection(d.Reason) {
		p.Actions = []string{"continue", "terminate"}
		return p
	}
	control := workflow.Control{PendingID: p.PendingID, ExpectedStateSeq: v.StateSeq, Action: "continue"}
	_, err := v.ControlAttempt(control)
	if v.SeedRecoveryPending() {
		// Recovery has a single way forward. Only a shortage of total
		// attempts allows amendment, and only that limit may change.
		if err != nil {
			control.Action, control.MaxTotalAttempts = "amend", new(1024)
			_, err = v.ControlAttempt(control)
		}
		if err == nil {
			p.Actions = append(p.Actions, control.Action)
		}
		p.Actions = append(p.Actions, "terminate")
		return p
	}
	if err == nil {
		p.Actions = append(p.Actions, "continue")
	}
	if len(a.Ready)+len(a.Reworks) > 0 {
		p.Actions = append(p.Actions, "redirect")
	}
	if err == nil || v.canRaiseLimits(control, a, remaining) {
		p.Actions = append(p.Actions, "amend")
	}
	p.Actions = append(p.Actions, "terminate")
	return p
}

// When ordinary continuation is blocked, even an amendment must permit a
// legal next action. Probe the highest legal budgets on a private candidate.
func (v workflowSnapshot) canRaiseLimits(c workflow.Control, a workflow.Actions, remaining int) bool {
	c.Action = "amend"
	if v.TotalAttempts+remaining < 1024 {
		c.MaxTotalAttempts = new(1024)
	}
	for id, left := range a.RemainingRetries {
		if v.Nodes[id].Retries+left < 8 {
			if c.MaxRetries == nil {
				c.MaxRetries = make(map[string]int)
			}
			c.MaxRetries[id] = 8
		}
	}
	for id, left := range a.RemainingReworks {
		if v.Reworks[id]+left < v.Graph.Limits.MaxReworksPerEdge {
			if c.MaxReworks == nil {
				c.MaxReworks = make(map[string]int)
			}
			c.MaxReworks[id] = v.Graph.Limits.MaxReworksPerEdge
		}
	}
	_, err := v.ControlAttempt(c)
	return err == nil
}
