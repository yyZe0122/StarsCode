package core

import (
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// The outer scheduler owns the final handle. A rejected Native handle must
// be closed before the cursor can advance, including on exhaustion.
func (c *Core) runCandidateRoot(call *scheduledCall, handle driver.Handle, input string) (driver.Handle, *candidateExhaustion, error) {
	r := call.run
	start := call.ref.Seq
	for {
		if !c.canExecute(call) {
			return handle, nil, interactionCancellation(call)
		}
		opts := c.turnOptions(call)
		c.rootMediaOptions(call, &opts)
		opts.RulesApplied = c.ruleReceipt(call, start)
		var remaining *driver.TaskBudget
		if call.adapter.kind == nativeDriver {
			budget, err := c.candidateBudget(call, []string{call.ref.TaskID})
			if err != nil {
				return handle, nil, err
			}
			remaining = &budget
		}
		prepared, err := c.prepareRootHandle(call, handle, &opts, remaining)
		if err != nil {
			return handle, nil, err
		}
		text, err := prepared.RunTurn(call.ctx, input, opts)
		if remaining == nil || text != "" || driver.CandidateRejectionReason(err) == "" {
			return handle, nil, err
		}
		if closeErr := c.closeHandle(call.cleanup, handle, call.adapter.id, nil); closeErr != nil {
			return nil, nil, errors.Join(err, closeErr)
		}
		next, exhausted, err := c.advanceCandidate(call, r.rootCandidates, nil, NodeSpec{}, err)
		if err != nil {
			return nil, exhausted, err
		}
		start, handle = next.start, next.handle
	}
}

// A Native parent supplies work.Run, sharing its live ancestor quotas. An
// official parent starts a Native segment over the same admitted child ID.
func (c *Core) runCandidateChild(child childDispatch, work driver.TaskWork, opts driver.TurnOptions, out *driver.TaskResult, finish *finishRecord) driver.Handle {
	call := child.call
	for {
		node := out.Node
		node.Budget, out.Err = c.candidateBudget(call, node.Lineage)
		if out.Err != nil {
			return nil
		}
		opts.Candidate = true
		if call.adapter.reuseTaskRun && work.Run != nil {
			out.Text, out.Err = work.Run(call.ctx, node, opts)
		} else {
			out.Text, out.Err = c.runNativeChild(child, node, work, opts)
		}
		if out.Text != "" || driver.CandidateRejectionReason(out.Err) == "" {
			return nil
		}
		next, exhausted, err := c.advanceCandidate(call, child.candidates, &node, work.Spec, out.Err)
		if err != nil {
			out.Err, finish.CandidateExhausted = err, exhausted
			return nil
		}
		out.Node.Selection = next.spec.Selection
		out.Node.Effort = next.spec.Effort
		out.Node.CompactModel = next.evidence.Compact.Model
		if call.adapter.kind == officialDriver {
			out.Node.PreviousCandidateModel = ""
			opts = c.optionsWithDirectory(call, &next.spec.Directory)
			opts.RulesApplied = c.ruleReceipt(call, next.start)
			if c.canExecute(call) {
				out.Text, out.Err = next.handle.RunTurn(call.ctx, work.Prompt, opts)
			} else {
				out.Err = interactionCancellation(call)
			}
			cleanup, stop := proctree.TeardownContext(call.ctx, time.Now().Add(closeGrace))
			defer stop()
			if closeErr := c.closeHandle(cleanup, next.handle, call.adapter.id, finish); closeErr != nil {
				out.Err = errors.Join(out.Err, closeErr)
			}
			return next.handle
		}
		out.Node.PreviousCandidateModel = node.Selection.Model
		opts = c.turnOptions(call)
		opts.TaskRules = &next.spec.Rules
		opts.TaskStarted = c.switchedTaskStart(call, next.start)
	}
}

// task_start has already confirmed ownership of the Native session. The
// callback verifies the actual bundle against the new, committed start.
func (c *Core) switchedTaskStart(call *scheduledCall, start int64) func(driver.RuleSummary) (driver.RuleReceipt, error) {
	t, ref := call.run.tree, call.ref
	started := false
	return func(summary driver.RuleSummary) (driver.RuleReceipt, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lease.Load() != call.run {
			return nil, driver.RulesError
		}
		starts := t.state.ruleStarts[ref.RunID]
		i := nextRuleStart(starts, start-1)
		if started || i == len(starts) || starts[i].seq != start || starts[i].taskID != ref.TaskID || starts[i].ended ||
			!reflect.DeepEqual(starts[i].rules, (*rulesRecord)(&summary)) || !c.canExecute(call) {
			return nil, driver.RulesError
		}
		started = true
		return c.ruleReceipt(call, start), nil
	}
}

func (c *Core) candidateBudget(call *scheduledCall, path []string) (driver.TaskBudget, error) {
	t := call.run.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	if !c.canExecute(call) {
		return driver.TaskBudget{}, interactionCancellation(call)
	}
	at, remaining := c.sampleBudget(call.run, t.state, path)
	if !remaining.available(at) {
		return driver.TaskBudget{}, driver.TaskBudgetExceeded
	}
	return driver.TaskBudget(remaining), nil
}

type candidateAttempt struct {
	spec         driver.TurnSpec
	adapter      driverAdapter
	binding      driverBinding
	evidence     sessionBinding
	handle       driver.Handle // nil for hosted Native children
	registration string
	start        int64
}

func (c *Core) advanceCandidate(call *scheduledCall, q *profileCandidates, node *AdmittedNode, req NodeSpec, rejected error) (candidateAttempt, *candidateExhaustion, error) {
	var none candidateAttempt
	r, ref := call.run, call.ref
	t := r.tree
	workspace := r.workspace
	if node != nil {
		workspace = node.Workspace
	}
	t.mu.Lock()
	current := t.state.rejectedCandidate(ref)
	eligible := current != nil && current.equal(&profileCandidate{Source: q.source, Steps: q.steps}) &&
		t.lease.Load() == r && t.problem == nil && call.meter == nil && call.clock == nil && c.canExecute(call)
	t.mu.Unlock()
	if !eligible {
		return none, nil, rejected
	}
	pick, err := q.next(c, workspace, rejected)
	if !c.canExecute(call) {
		return none, nil, interactionCancellation(call)
	}
	if err == errCandidatesExhausted {
		var cause error = driver.SelectionError(errCandidatesExhausted)
		if f := providerapi.FailureOf(rejected); f != nil {
			cause = providerapi.WithFailure(cause, f)
		}
		return none, &candidateExhaustion{AdmissionSeq: ref.Seq, Source: q.source, Steps: slices.Clone(q.steps)},
			cause
	}
	if err != nil {
		return none, nil, bindingFailure(err)
	}
	if node != nil {
		if _, err := c.candidateBudget(call, node.Lineage); err != nil {
			return none, nil, err
		}
	}
	next, err := c.prepareCandidate(call, q, pick, node, req)
	if err != nil {
		return none, nil, bindingFailure(err)
	}
	if err := c.openCandidate(call, &next); err != nil {
		return none, nil, bindingFailure(err)
	}
	return next, nil, nil
}

func (c *Core) prepareCandidate(call *scheduledCall, q *profileCandidates, pick *profileCandidate, node *AdmittedNode, req NodeSpec) (candidateAttempt, error) {
	var none candidateAttempt
	r, ref := call.run, call.ref
	t := r.tree
	t.mu.Lock()
	s := t.state
	current := s.calls[ref.TaskID]
	drawingAllowed := s.firstBinding.Drawing.Allowed
	limits, profile := s.limits, s.rootProfile
	var parent childParent
	if node != nil {
		parent = s.childParent(node.ParentTaskID, call.parent.adapter)
		parent.nodes-- // Rechecking the existing admission cannot consume another slot.
		parent.candidate = pick
		profile = s.nodes[ref.TaskID].profile
	}
	t.mu.Unlock()
	if current.budget.LimitedSteps && current.budget.Steps <= 1 && pick.selected().Driver == driver.NativeID {
		return none, driver.TaskBudgetExceeded
	}
	if err := r.profileAccess.check(q.template); err != nil {
		return none, err
	}
	if _, id, err := directoryInfo(r.workspace); err != nil || id != r.workspaceID {
		return none, errWorkspaceMismatch
	}
	if node == nil {
		base := rootCandidate{selection: pick.selection(q.template), profile: profile, template: &q.template,
			limit: &current.selection.Permission, ceiling: &current.selection, limits: limits, candidate: pick}
		base.selection.Role = current.selection.Role
		params := localipc.StartTurnParams{PromptLanguage: r.promptLanguage, NoAntigravity: r.profileAccess.noAntigravity, MediaOutput: drawingAllowed}
		var items []localipc.MediaAttachment
		for _, media := range r.rootInputMedia {
			items = append(items, localipc.MediaAttachment{MediaID: media.MediaID})
		}
		if err := params.SetAttachments(items); err != nil {
			return none, err
		}
		choice, err := c.admitRoot(r.snapshot, params, r.workspace, base, false)
		if err != nil {
			return none, err
		}
		if err := c.applyTurnPrompt(&choice, r.overrides.systemPrompt); err != nil {
			return none, err
		}
		if err := c.checkMediaInputs(choice, nil, r.rootInputMedia, r.rootInputBytes); err != nil {
			return none, err
		}
		for _, media := range r.rootInputMedia {
			if _, err := c.media.Read(workspaceKey(r.workspaceID), ref.TreeID, media); err != nil {
				return none, mediaError(err)
			}
		}
		return candidateAttempt{spec: choice.spec, adapter: choice.adapter, binding: choice.binding, evidence: choice.evidence}, nil
	}

	// Explicit target hints were checked against the first selection. The
	// frozen cursor alone chooses subsequent targets. Keep the original
	// permission and workspace restrictions, even at the tree node limit.
	req.Selection = driver.Selection{}
	req.ProfileRef = &profile.Ref
	req.Permission = &current.selection.Permission
	choice, err := c.prepareChild(r.snapshot, parent, req, taskNode{}, ref.TaskID, &q.template)
	if err != nil {
		return none, err
	}
	if node.WorktreeKey != "" {
		if err := c.bindTaskWorkspace(call, node); err != nil {
			return none, err
		}
	}
	selected := choice.binding.selection
	if err := selected.CheckPermissionCeiling(current.selection); err != nil {
		return none, err
	}
	rules, err := c.resolveProfileRules(r.promptLanguage, node.Workspace, selected, choice.adapter.kind, profile.Ref, q.template.InitialPrompt)
	if err != nil {
		return none, err
	}
	spec := driver.TurnSpec{Workspace: node.Workspace, Selection: selected,
		PromptLanguage:  r.promptLanguage,
		RequireApproval: choice.evidence.PermissionMode == "approval",
		Effort:          pick.effort(), Rules: rules,
		HostTools: choice.evidence.HostTools, Child: true}
	return candidateAttempt{spec: spec, adapter: choice.adapter, binding: choice.binding, evidence: choice.evidence}, nil
}

// Obtain the actual reference before publishing a switch. Ownership of an
// opened handle transfers to the scheduler only after the row is confirmed.
func (c *Core) openCandidate(call *scheduledCall, next *candidateAttempt) (err error) {
	r, ref := call.run, call.ref
	t, adapter := r.tree, next.adapter
	if adapter.kind == officialDriver {
		t.mu.Lock()
		parent := t.state.childParent(ref.TaskID, adapter)
		t.mu.Unlock()
		parent.selection = next.spec.Selection
		parent.requireApproval = next.spec.RequireApproval
		next.spec.Directory = c.taskDirectory(call.ctx, r.snapshot, r.profileAccess, parent)
	}
	var w *workspace
	if adapter.kind == nativeDriver {
		w, err = c.nativeWorkspace(r)
		if err != nil {
			return err
		}
	}
	backend, err := adapter.bind(next.binding, driverOpen{workspace: w, spec: next.spec, evidence: next.evidence})
	if err != nil {
		return err
	}
	if call.parent != nil && adapter.kind == nativeDriver {
		return c.commitCandidate(call, next)
	}
	if !c.canExecute(call) {
		return interactionCancellation(call)
	}
	handle, err := backend.Open(call.ctx, next.spec)
	var reclaim *proctree.CleanupError
	if handle != nil {
		defer func() {
			if next.handle == nil {
				cleanup, stop := proctree.TeardownContext(call.ctx, time.Now().Add(closeGrace))
				defer stop()
				if closeErr := c.closeDriverHandle(cleanup, handle, adapter.id, nil, reclaim); closeErr != nil {
					err = errors.Join(err, closeErr)
				}
			}
		}()
	}
	if err != nil {
		reclaim = c.driverStartCleanup(handle, adapter.id, err)
		if reclaim != nil {
			c.recordShutdownError(reclaim)
		}
		return err
	}
	next.spec.Selection.BackendRef = handle.Ref()
	if opened, ok := handle.(driver.RegistrationReporter); ok && call.parent == nil && next.evidence.HostTools.NotebookRegistered {
		next.registration = opened.RegistrationSHA256()
	}
	if err := c.commitCandidate(call, next); err != nil {
		return err
	}
	next.handle = handle
	return nil
}

func (c *Core) commitCandidate(call *scheduledCall, next *candidateAttempt) error {
	t, ref := call.run.tree, call.ref
	t.mu.Lock()
	defer t.mu.Unlock()
	if !next.adapter.validRef(next.spec.Selection.BackendRef) || call.meter != nil || call.clock != nil {
		return driver.BindingMismatch
	}
	path, err := t.state.parentPath(ref)
	if err != nil {
		return err
	}
	at, remaining := c.sampleBudget(call.run, t.state, path)
	if !remaining.available(at) {
		return driver.TaskBudgetExceeded
	}
	rules := rulesRecord(next.spec.Rules.Summary())
	row := candidateSwitchRecord{RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq,
		Selection: selectionRecord(next.spec.Selection), Rules: &rules, Binding: next.evidence,
		CodexToolsSHA256: next.registration,
		OfficialScope:    next.binding.scope, ACPProfile: next.binding.profile}
	if err := c.commitRunning(call, candidateSwitched, row); err != nil {
		return err
	}
	next.start = t.state.view.Seq
	if call.parent == nil {
		call.run.rootDirectory = next.spec.Directory
	}
	call.directory = next.spec.Directory
	c.mu.Lock()
	call.adapter, call.binding = next.adapter, next.binding
	c.mu.Unlock()
	return nil
}
