package core

import (
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// RootView returns the current committed root and its subscription boundary.
func (c *Core) RootView(params localipc.RootViewParams) (localipc.RootViewResult, error) {
	return commandHost{c, c.life}.RootView(params)
}

func (h commandHost) RootView(params localipc.RootViewParams) (localipc.RootViewResult, error) {
	c := h.Core
	var result localipc.RootViewResult
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	w, err := c.historyWorkspace(params.Workspace)
	if err != nil {
		return result, commandError(errInvalidWorkspace, err)
	}
	if !idPattern.MatchString(params.TreeID) {
		return result, errNotFound
	}
	t := c.tree(params.TreeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(c.life) {
		return result, errClosing
	}
	defer t.mu.Unlock()
	if c.life.Err() != nil {
		return result, errClosing
	}

	matchWorkspace := w.matches
	state := t.state
	if state != nil && state.view.Seq != 0 && !matchWorkspace(state.workspace, state.workspaceID) {
		return result, errNotFound
	}
	if t.problem != nil {
		return result, t.problem
	}
	if t.lease.Load() == nil {
		state, err = c.syncTree(c.life, t, matchWorkspace)
		if c.life.Err() != nil {
			return result, errClosing
		}
		if errors.Is(err, errUnsupportedTree) {
			return result, errNotFound
		}
		if err != nil {
			return result, err
		}
	}

	run := state.lastRun
	// An entirely rewound tree still needs an audit identity for control
	// commands. Its reply is empty and root_turns returns an empty page.
	if state.conversation.hidden[run] != 0 {
		for _, turn := range slices.Backward(state.conversation.turns) {
			if state.conversation.hidden[turn.meta.RunID] == 0 {
				run = turn.meta.RunID
				break
			}
		}
	}
	if run == "" {
		return result, errNotFound
	}
	if state.active != "" {
		lease := t.lease.Load()
		if state.instance != c.instance || lease == nil || lease.id != state.active {
			return result, errRunUnresolved
		}
		run = state.active
	}
	if state.selection.Driver == "" {
		return result, errUnsupportedTree
	}
	starts := state.ruleStarts[run]
	if len(starts) == 0 || starts[0].taskID != t.id {
		return result, commandError(errStorage, errors.New("committed run has no root start"))
	}
	view := state.view
	snapshot := localipc.RootViewSnapshot{
		TreeID: t.id, TreeKind: state.index.kind(), RunID: run, StartSeq: starts[0].seq, HeadSeq: view.Seq, State: state.runs[run],
		Selection: handoffSelection(state.selection), ArchivedAt: state.archivedAt, PinnedAt: state.pinnedAt,
		TreeState: slices.Clone(view.TreeState), Pending: slices.Clone(view.Pending),
	}
	if run != state.lastRun && state.active == "" {
		snapshot.TreeState[0].State = snapshot.State
	}
	binding := state.rootEvidence()
	snapshot.EffortLocked = new(state.workflow != nil)
	snapshot.Effort = binding.TurnEffort
	if binding.Candidate != nil && !binding.ExplicitEffort {
		snapshot.Effort = binding.Candidate.selected().Effort
	}
	if attempt, ok := state.handoffs[run]; ok {
		snapshot.HandoffState = attempt.deliveryState(snapshot.State)
	}
	for _, reply := range view.PartialText {
		if reply.TaskID == t.id {
			snapshot.RootReply = localipc.RootReply{Text: reply.Text, Truncated: reply.Truncated}
			break
		}
	}
	if !c.server.BindHistoryTree(h.command, t.id) {
		return result, errNotFound
	}
	return localipc.RootViewResult{RootView: snapshot}, nil
}
