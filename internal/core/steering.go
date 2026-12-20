package core

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const errSteerStale = localipc.CommandError("steer_stale")

type liveSteer struct {
	text   string
	grants localipc.StartTurnParams
}

func (r *turn) wakeSteering() {
	select {
	case r.steerReady <- struct{}{}:
	default:
	}
}

func (c *Core) steerMode(t *turnTree, run string) string {
	s, r := t.state, t.lease.Load()
	if s.active != run || s.instance != c.instance || r == nil || r.id != run || r.root == nil || !s.acceptsSteering() {
		return "disabled"
	}
	c.mu.Lock()
	deadline := r.root.nextDeadline()
	allowed := !c.closing && !r.root.sealed && !r.root.retired && r.root.reason == "" && (deadline.IsZero() || time.Now().Before(deadline))
	c.mu.Unlock()
	if !allowed {
		return "disabled"
	}
	if len(s.pendingSteers) > 0 && s.steers[s.pendingSteers[0]].state == steerDeferred {
		return "queue"
	}
	if r.steerReady != nil {
		return "live"
	}
	return "queue"
}

// Always authorize the workspace before disclosing any run or item. Only
// this query and withdrawal can inspect an abandoned lease after restart.
func (c *Core) lockSteering(ctx context.Context, t *turnTree, workspace string) error {
	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	if !idPattern.MatchString(t.id) {
		return errNotFound
	}
	if !t.mu.lockUntil(ctx) {
		return context.Cause(ctx)
	}
	match := func(path, stored string) bool { return id == stored && workspaceMatches(path, info, stored) }
	if t.state != nil && t.state.view.Seq > 0 && !match(t.state.workspace, t.state.workspaceID) {
		err = errNotFound
	} else if t.problem != nil {
		err = t.problem
	} else if t.lease.Load() == nil {
		_, err = c.syncTree(ctx, t, match)
	}
	if err == nil && (t.state == nil || t.state.lastRun == "" || !match(t.state.workspace, t.state.workspaceID) || !c.server.BindHistoryTree(ctx, t.id)) {
		err = errNotFound
	}
	if err != nil {
		t.mu.Unlock()
	}
	return err
}

func (c *Core) SteerTurn(id string, p localipc.SteerTurnParams) (localipc.SteerTurnResult, error) {
	return commandHost{c, c.life}.SteerTurn(id, p)
}

func (h commandHost) SteerTurn(id string, p localipc.SteerTurnParams) (localipc.SteerTurnResult, error) {
	c := h.Core
	var zero localipc.SteerTurnResult
	if !c.beginActivity() {
		return zero, errClosing
	}
	defer c.endActivity()
	if !localipc.ValidSteerID(id) || len(p.Input) > localipc.HistoryInputInlineBytes || !utf8.ValidString(p.Input) || strings.TrimSpace(p.Input) == "" {
		return zero, localipc.CommandError("invalid_input")
	}
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if err := c.lockSteering(c.life, t, p.Workspace); err != nil {
		return zero, err
	}
	defer t.mu.Unlock()
	s, r := t.state, t.lease.Load()
	if s.archivedAt != "" {
		return zero, errSessionArchived
	}
	if c.steerMode(t, p.RunID) == "disabled" || p.StartSeq != s.calls[t.id].seq || p.BindingSeq != s.selectionSeq {
		return zero, errSteerStale
	}
	if s.steers[id].seq != 0 {
		return zero, localipc.CommandError("request_id_conflict")
	}
	if len(s.pendingSteers) >= localipc.MaxSteers {
		return zero, localipc.CommandError("steer_full")
	}
	input, err := c.admissionInput(r, t.id, p.Input)
	if err != nil {
		return zero, err
	}
	row := steerQueuedRecord{p.RunID, id, p.StartSeq, p.BindingSeq, input}
	if err := c.commitWithConfirmation(localipc.WithCommand(r.root.ctx, h.command), r.root.cleanup, t, steerQueued, row); err != nil {
		if t.problem != nil {
			return zero, errRunUnresolved
		}
		if r.root.ctx.Err() != nil {
			return zero, errSteerStale
		}
		return zero, errStorage
	}
	if r.steerInputs == nil {
		r.steerInputs = make(map[string]liveSteer)
	}
	r.steerInputs[id] = liveSteer{p.Input, p.Grants}
	r.wakeSteering()
	return localipc.SteerTurnResult{SteerID: id, QueuedSeq: s.view.Seq}, nil
}

func (c *Core) WithdrawSteer(p localipc.WithdrawSteerParams) error {
	return commandHost{c, c.life}.WithdrawSteer(p)
}

func (h commandHost) WithdrawSteer(p localipc.WithdrawSteerParams) error {
	c := h.Core
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if err := c.lockSteering(c.life, t, p.Workspace); err != nil {
		return err
	}
	defer t.mu.Unlock()
	s, r := t.state, t.lease.Load()
	if s.archivedAt != "" {
		return errSessionArchived
	}
	e, ok := s.steers[p.SteerID]
	if !ok || e.RunID != p.RunID {
		return errNotFound
	}
	if !e.pending() && e.state != steerHeld || r != nil && s.active == "" {
		return localipc.CommandError("steer_not_withdrawable")
	}
	if err := c.commit(localipc.WithCommand(c.life, h.command), t, steerState, steerStateRecord{e.RunID, e.SteerID, steerWithdrawn}); err != nil {
		if t.problem != nil {
			return errRunUnresolved
		}
		return errStorage
	}
	if r != nil && r.id == p.RunID {
		delete(r.steerInputs, p.SteerID)
		r.wakeSteering()
	}
	return nil
}

func (t *turnTree) appliedSteer(ctx context.Context, row steerStateRecord, seq int64) (steerEntry, error) {
	if !t.mu.lockUntil(ctx) {
		return steerEntry{}, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	e := t.state.steers[row.SteerID]
	if e.RunID != row.RunID || e.state != steerApplied || e.updated != seq {
		return steerEntry{}, errStorage
	}
	return e, nil
}

func (c *Core) GetTurnSteers(ctx context.Context, p localipc.GetTurnSteersParams) (localipc.TurnSteersResult, error) {
	var zero localipc.TurnSteersResult
	if !c.beginActivity() {
		return zero, errClosing
	}
	defer c.endActivity()
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if err := c.lockSteering(ctx, t, p.Workspace); err != nil {
		return zero, err
	}
	v, items, err := c.steerSnapshot(t, p)
	t.mu.Unlock()
	if err != nil {
		return zero, err
	}
	for _, e := range items {
		in, err := c.projectInput(ctx, e.Input)
		if err != nil {
			return zero, err
		}
		v.Items = append(v.Items, localipc.SteerItem{SteerID: e.SteerID, QueuedSeq: e.seq, UpdatedSeq: e.updated, State: e.state, TargetRunID: e.target, Input: in})
	}
	if err := t.checkHistoryRead(ctx); err != nil {
		return zero, err
	}
	return v, nil
}

func (c *Core) steerSnapshot(t *turnTree, p localipc.GetTurnSteersParams) (localipc.TurnSteersResult, []steerEntry, error) {
	s, r := t.state, t.lease.Load()
	run := p.RunID
	if run == "" {
		run = s.steers[p.SteerID].RunID
	}
	if run == "" {
		run = s.lastRun
	}
	starts := s.ruleStarts[run]
	if len(starts) == 0 {
		return localipc.TurnSteersResult{}, nil, errNotFound
	}
	v := localipc.TurnSteersResult{RunID: run, StartSeq: starts[0].seq, HeadSeq: s.view.Seq, Mode: c.steerMode(t, run), Items: []localipc.SteerItem{}}
	v.BindingSeq = v.StartSeq
	if a, ok := s.handoffs[run]; ok {
		v.BindingSeq = max(a.record.Source.Seq, a.appliedSeq)
	}
	if run == s.lastRun {
		v.BindingSeq = s.selectionSeq
	} else if len(starts) > 1 {
		for _, start := range starts[1:] {
			if start.taskID == t.id {
				v.BindingSeq = start.seq
			}
		}
	}
	// Report a cold replay conservatively without writing or dispatching.
	live := r != nil && r.id == run && s.active == run && s.instance == c.instance
	var items []steerEntry
	for _, e := range s.steers {
		if e.RunID != run || p.SteerID != "" && p.SteerID != e.SteerID {
			continue
		}
		if !live {
			if e.state == steerSending {
				e.state = steerUnknown
			}
			if e.pending() {
				e.state = steerHeld
				// The old lease is reserved through follow-up admission. Never
				// advertise a recoverable draft while the batch can still start.
				if r != nil && s.active == "" && s.lastRun == run && s.instance == c.instance {
					e.state = steerSending
				}
			}
		}
		items = append(items, e)
	}
	// Pending entries win over recent results. Return the chosen rows in FIFO order.
	slices.SortFunc(items, func(a, b steerEntry) int {
		unresolved := func(e steerEntry) bool {
			return e.pending() || e.state == steerSending || e.state == steerUnknown || e.state == steerHeld
		}
		if unresolved(a) != unresolved(b) {
			if unresolved(a) {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.seq, a.seq)
	})
	items = items[:min(len(items), localipc.MaxSteers)]
	slices.SortFunc(items, func(a, b steerEntry) int { return cmp.Compare(a.seq, b.seq) })
	return v, items, nil
}

func (c *Core) claimSteer(r *turn) (*driver.Steer, error) {
	t := r.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	if t.problem != nil {
		return nil, t.problem
	}
	if t.lease.Load() != r || len(s.pendingSteers) == 0 || c.steerMode(t, r.id) != "live" {
		return nil, nil
	}
	id := s.pendingSteers[0]
	if s.steers[id].state != queued {
		return nil, nil
	}
	if err := c.commitWithConfirmation(r.root.ctx, r.root.cleanup, t, steerState, steerStateRecord{r.id, id, steerSending}); err != nil {
		return nil, err
	}
	return &driver.Steer{Text: r.steerInputs[id].text, Settle: func(outcome driver.SteerOutcome) error {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lease.Load() != r || t.problem != nil || t.state.steers[id].state != steerSending {
			return errSteerStale
		}
		if _, err := c.commitCleanup(r.root, steerState, steerStateRecord{r.id, id, string(outcome)}); err != nil {
			return err
		}
		if outcome != driver.SteerDeferred {
			delete(r.steerInputs, id)
		}
		if outcome == driver.SteerApplied {
			r.wakeSteering()
		}
		return nil
	}}, nil
}

// The completed root keeps the lease until admission transfers it, or
// releases it after recording that the unsent inputs require a decision.
type steerContinuation struct {
	owner    *turn
	source   steerSource
	withheld bool
}

func (r *turn) continuation() (localipc.StartTurnParams, *steerContinuation) {
	s := r.tree.state
	if s.runs[r.id] != completed || len(s.pendingSteers) == 0 {
		return localipc.StartTurnParams{}, nil
	}
	next := &steerContinuation{owner: r, source: steerSource{RunID: r.id, IDs: slices.Clone(s.pendingSteers)}}
	p := localipc.StartTurnParams{Workspace: r.workspace, SessionID: new(r.tree.id), PromptLanguage: r.promptLanguage, MediaOutput: true, VideoInput: true, AllowRecall: true}
	// Preserve requested and effective policy even when the role itself
	// forces Plan. The committed selection must still match exactly.
	p.Mode = new(string(s.selection.RequestedMode))
	if s.selection.EffectiveTier().Mode() == s.selection.RequestedMode {
		p.PermissionTier = new(string(s.selection.EffectiveTier()))
	}
	if b := s.rootEvidence(); b.ExplicitEffort {
		p.Effort = new(b.TurnEffort)
	}
	var parts []string
	for _, id := range next.source.IDs {
		e := s.steers[id]
		item, ok := r.steerInputs[id]
		if !ok || !e.pending() || e.BindingSeq != s.selectionSeq {
			return localipc.StartTurnParams{}, nil
		}
		parts = append(parts, item.text)
		next.withheld = next.withheld || e.Input.State == inputWithheld
		p.MediaOutput = p.MediaOutput && item.grants.MediaOutput
		p.VideoInput = p.VideoInput && item.grants.VideoInput
		p.AllowRecall = p.AllowRecall && item.grants.AllowRecall
		p.NoAntigravity = p.NoAntigravity || item.grants.NoAntigravity
		p.NoProfileCandidates = p.NoProfileCandidates || item.grants.NoProfileCandidates
	}
	p.Input = strings.Join(parts, "\n\n")
	return p, next
}

// Binding identity intentionally permits key rotation for manual turns.
// Automatic submissions must not change the credentials used for text,
// compaction or generated images.
func (s *treeState) steerCredentials(before, after *providerconfig.Snapshot) bool {
	if before == after {
		return true
	}
	b := s.rootEvidence()
	var refs []string
	for _, target := range []compactBinding{b.Compact, b.Drawing.Dedicated} {
		if target.Unavailable == "" && target.Model != "" {
			refs = append(refs, target.Model)
		}
	}
	if s.selection.Driver == driver.NativeID {
		refs = append(refs, s.selection.Model)
	}
	for _, ref := range refs {
		old, previousErr := before.Resolve(ref)
		current, err := after.Resolve(ref)
		if err != nil && ref != s.selection.Model {
			continue // An unavailable auxiliary service cannot receive this turn.
		}
		if previousErr != nil || err != nil || old.APIKey != current.APIKey || old.CompletionPath != current.CompletionPath || !maps.Equal(old.Headers, current.Headers) {
			return false
		}
	}
	return true
}

func (c *Core) resumeSteers(p localipc.StartTurnParams, next *steerContinuation) {
	if _, err := c.startTurnWithSteers(c.life, p, nil, next); err == nil {
		return
	}
	t := next.owner.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lease.Load() != next.owner {
		return
	}
	defer t.lease.Store(nil)
	if t.problem != nil || t.state.lastRun != next.owner.id {
		return
	}
	for _, id := range next.source.IDs {
		if err := c.commit(c.life, t, steerState, steerStateRecord{next.owner.id, id, steerHeld}); err != nil {
			return
		}
	}
}

func (r *turn) configureSteering(start startRecord, adapter driverAdapter) {
	r.steered = start.SteeredFrom != nil
	if adapter.liveSteering && start.WorkflowAttempt == nil && !start.hasMedia() && start.CandidateCount == 0 {
		r.steerReady = make(chan struct{}, 1)
	}
}
