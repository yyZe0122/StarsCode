package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) startScheduled(r *turn, seq int64, at time.Time, budget budgetRecord, handle driver.Handle, input string, adapter driverAdapter, handoff *driver.Handoff) {
	ready := make(chan struct{})
	c.mu.Lock()
	r.calls = make(map[string]*scheduledCall)
	root := c.newCallLocked(r, driver.ParentRef{TreeID: r.tree.id, RunID: r.id, TaskID: r.tree.id, Seq: seq}, nil, at, budget, adapter)
	if r.tree.state.calls[root.ref.TaskID].generateImage {
		root.image = new(imageGeneration)
	}
	r.root, root.launched = root, true
	c.turns[r] = struct{}{}
	if c.closing {
		c.cancelCallLocked(root, cancelClosing, driver.Cancellation{At: c.deadline.Add(-closeGrace), Cause: context.Canceled})
	} else {
		c.ready = append(c.ready, slotGrant{root, ready})
		c.grantSlotsLocked()
	}
	c.mu.Unlock()
	go c.runScheduledRoot(root, ready, handle, input, handoff)
}

func (c *Core) runScheduledRoot(root *scheduledCall, ready <-chan struct{}, handle driver.Handle, input string, handoff *driver.Handoff) {
	defer c.endActivity()
	r, t := root.run, root.run.tree
	defer c.releaseTree(t)
	var runErr error
	var invoked bool
	var exhausted *candidateExhaustion
	if c.waitSlot(root, ready) {
		runErr = c.markRunning(root)
		if runErr == nil && r.workflowProfiles != nil {
			t.mu.Lock()
			// Credentials can change while the supervisor waits for a slot.
			if t.state.workflow.RecoveringSeed && input != "" && !c.safeSharedText(input) {
				runErr = driver.PermissionUnsupported
			} else {
				input, runErr = t.state.workflowRootInput(input, r.snapshot.PermissionRules, handle)
			}
			t.mu.Unlock()
		}
		if runErr == nil && r.rootCandidates != nil && root.adapter.kind == nativeDriver {
			handle, exhausted, runErr = c.runCandidateRoot(root, handle, input)
		} else if runErr == nil && c.canExecute(root) {
			opts := c.turnOptions(root)
			opts.Steered = r.steered
			if r.steerReady != nil {
				opts.Steering = &driver.Steering{Ready: r.steerReady, Claim: func() (*driver.Steer, error) { return c.claimSteer(r) }}
			}
			c.rootMediaOptions(root, &opts)
			if root.adapter.kind != inProcessDriver || handoff != nil || r.material != nil {
				opts.RulesApplied = c.ruleReceipt(root, root.ref.Seq)
			}
			if handoff != nil || r.material != nil {
				opts.Handoff = handoff
				opts.HandoffApplied = c.handoffReceipt(root, handle)
			}
			if r.progress {
				opts.CommitProgress = c.progressReceipt(root, handle)
			}
			var prepared driver.Handle
			prepared, runErr = c.prepareRootHandle(root, handle, &opts, nil)
			if runErr == nil && c.canExecute(root) {
				invoked = true
				_, runErr = prepared.RunTurn(root.ctx, input, opts)
			}
		}
	}
	var generated *providerapi.MediaRef
	if root.image != nil {
		generated, runErr = c.finishImage(root, runErr)
	}
	state, runErr, interrupted := c.sealAndWaitForChildren(root, runErr)
	finish := finishRecord{RunID: r.id, BackendInterrupted: interrupted}
	var closeErr error
	if handle != nil {
		closeErr = c.closeHandle(root.cleanup, handle, root.adapter.id, &finish)
	}
	if closeErr != nil && state == completed {
		state = failed
	}
	collectInterruptedUsage(handle, root.adapter, &finish)
	if root.adapter.kind == officialDriver {
		if runErr == nil {
			runErr = context.Cause(root.ctx)
			// Close can also report a stream failure.
			if closeErr != nil && finish.ReclaimError != boundedTurnError(closeErr) {
				runErr = closeErr
			}
		}
		finish.Error = boundedTurnError(runErr)
		if r.steered && finish.Error != "" {
			finish.Error = "steered_turn_failed"
		}
		if r.workflowProfiles != nil {
			// Backend errors can quote the supervisor's private input.
			if finish.Error != "" {
				finish.Error = "workflow_turn_failed"
			}
			if finish.ReclaimError != "" {
				finish.ReclaimError = "reclaim_failed"
			}
		}
	}
	// Some official CLIs report the effective policy only after accepting input.
	if state == failed && r.workflowProfiles == nil && officialPermissionUnavailable(runErr) {
		finish.Error = string(driver.OfficialPermissionUnavailable)
	}

	t.mu.Lock()
	// An official driver's bridge worker can outlive RunTurn on cancellation.
	// The sealed root cannot start another host request. Keep its lease while
	// the worker settles the current one, within the existing cleanup cutoff.
	if done := root.hostReceipt; done != nil && root.adapter.kind == officialDriver {
		t.mu.Unlock()
		select {
		case <-done:
		case <-root.cleanup.Done():
		}
		t.mu.Lock()
	}
	c.writeCancellations(t, r)
	c.finishDormantChildren(root)
	finishErr := t.problem
	if finishErr == nil {
		if state == completed && t.state.calls[root.ref.TaskID].state != running {
			state = failed
		}
		if handoff != nil || r.material != nil {
			ready := t.state.handoffReady()
			if r.material != nil {
				// A Native engine enters RunTurn before resolving the import.
				// Only a sealed product could have reached either destination.
				invoked = t.state.handoffs[r.id].product != nil
			}
			finish.Error = handoffFinishError(runErr, invoked, ready)
			if state == completed && !ready {
				state = failed
			}
		}
		finish.State = state
		finish.Failure = terminalFailure(state, root.adapter, errors.Join(runErr, closeErr))
		if state == failed && root.reason == "" {
			finish.CandidateExhausted = exhausted
		}
		if state == completed {
			finish.Media = generated
			finish.AgyConversationID = conversationID(handle)
		}
		if r.checkpoint != nil {
			// All writers have stopped. Seal under the lease and shutdown
			// cutoff before run.finished can prompt a user to edit the files.
			// Snapshot failure affects rewind availability only.
			_, _ = r.checkpoint.Finish(c.cutoff)
		}
		_, finishErr = c.commitCleanup(root, runFinished, finish)
		if finishErr == errAppendDeadline {
			c.recordShutdownError(finishErr)
		} else if finishErr != nil {
			c.stopTree(t, finishErr)
		}
	}
	root.image.release()
	c.recordTurnDiagnostic(diagnostics.TurnFinish, r, turnFinishResult(state, root.reason, finishErr), finish.Failure)
	if t.problem != nil && !t.problemRecorded && c.recordShutdownError(t.problem) {
		t.problemRecorded = true
	}
	c.mu.Lock()
	canResume := finishErr == nil && !c.closing && t.lease.Load() == r
	resume := canResume && t.state.canResumeWorkflow(c.instance, r.id)
	params, next := r.continuation()
	clear(r.steerInputs)
	c.retireCallLocked(root)
	delete(c.turns, r)
	if !canResume || next == nil {
		t.lease.Store(nil)
	}
	c.grantSlotsLocked()
	c.mu.Unlock()
	t.mu.Unlock()
	if r.engine != nil {
		c.releaseWorkspace(r.engine)
	}
	if canResume && next != nil {
		c.resumeSteers(params, next)
	}
	c.releaseSnapshot(r.snapshot)
	if resume {
		c.continueWorkflow(r)
	}
}

const maxTurnErrorBytes = 1024

const handoffTurnFailed = "handoff_turn_failed"

func handoffFinishError(err error, invoked, applied bool) string {
	switch {
	case applied && errors.Is(err, driver.HandoffHistoryUnverified):
		return string(driver.HandoffHistoryUnverified)
	case !applied && errors.Is(err, driver.HandoffResumeUnverified) && !errors.Is(err, driver.HandoffUnconfirmed):
		return string(driver.HandoffResumeUnverified)
	case !applied && errors.Is(err, driver.HandoffContextOverflow) && !errors.Is(err, driver.HandoffUnconfirmed):
		return string(driver.HandoffContextOverflow)
	case !applied && invoked:
		return string(driver.HandoffUnconfirmed)
	case officialPermissionUnavailable(err):
		return string(driver.OfficialPermissionUnavailable)
	case err == nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ""
	default:
		return handoffTurnFailed
	}
}

func validHandoffFinishError(state, detail string, applied bool) bool {
	switch detail {
	case "":
		return true
	case string(driver.HandoffHistoryUnverified):
		return state != completed && applied
	case string(driver.HandoffResumeUnverified), string(driver.HandoffContextOverflow), string(driver.HandoffUnconfirmed):
		return state != completed && !applied
	case handoffTurnFailed, string(driver.OfficialPermissionUnavailable):
		return state != completed
	default:
		return false
	}
}

func boundedTurnError(err error) string {
	if err == nil {
		return ""
	}
	if f := knownFailure(err); f != nil {
		return f.Code
	}
	return "turn_failed"
}

func (c *Core) turnOptions(call *scheduledCall) driver.TurnOptions {
	return c.optionsWithDirectory(call, nil)
}

func (c *Core) optionsWithDirectory(call *scheduledCall, directory *driver.TaskDirectory) driver.TurnOptions {
	r, t, ref := call.run, call.run.tree, call.ref
	opts := driver.TurnOptions{
		PromptLanguage: r.promptLanguage,
		TaskStarted: func(summary driver.RuleSummary) (driver.RuleReceipt, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.lease.Load() != r {
				return nil, context.Canceled
			}
			return c.commitChildStart(call, t.state.calls[ref.TaskID].selection, summary)
		},
		Tasks: driver.TaskHooks{
			Parent:       ref,
			WorkflowStar: call.parent == nil && r.workflowProfiles != nil,
			BindMeter: func(meter driver.BudgetMeter) {
				t.mu.Lock()
				defer t.mu.Unlock()
				if c.canExecute(call) && call.meter == nil && meter != nil {
					call.meter = meter
					if call.clock == nil {
						if sample, ok := meter(call.ref); ok {
							c.mu.Lock()
							c.tightenMeterBudgetLocked(call, sample)
							c.mu.Unlock()
						}
					}
				}
			},
			Lookup: func(taskID string) (driver.Selection, bool) {
				t.mu.Lock()
				defer t.mu.Unlock()
				if t.lease.Load() != r || t.problem != nil || !c.canExecute(call) ||
					t.state.nodes[taskID].parent != ref.TaskID ||
					t.state.calls[ref.TaskID].selection.Permission&driver.Task == 0 {
					return driver.Selection{}, false
				}
				return t.state.nodes[taskID].selection, true
			},
			Admit: func(ctx context.Context, req driver.NodeSpec) (AdmittedNode, error) {
				return c.admitChild(ctx, ref, req)
			},
			Dispatch: func(ctx context.Context, batch []driver.TaskWork) ([]driver.TaskResult, error) {
				return c.dispatchBatch(ctx, call, batch)
			},
			Cancel: func(signal driver.Cancellation) {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.expireCallLocked(call, signal.At)
				if !call.retired {
					reason := cancelFailure
					if cause := call.adapter.interrupted; cause != nil && errors.Is(signal.Cause, cause) {
						reason = cancelBackendInterrupted
					}
					c.cancelCallLocked(call, reason, signal)
					c.grantSlotsLocked()
				}
			},
		},
	}
	if call.parent == nil && r.workflowProfiles == nil {
		c.offerDrawing(call, &opts)
	}
	var tools driver.HostTools
	if r.workflowProfiles == nil && (call.image == nil || call.image.optional) && call.adapter.caps.HostTasks {
		t.mu.Lock()
		tools = t.state.taskTools(ref.TaskID)
		attempt := len(t.state.calls[ref.TaskID].rejectedTargets)
		t.mu.Unlock()
		if tools.ListModelsRegistered {
			opts.Tasks.ListModels = func(ctx context.Context, args driver.ListModelsArguments) (string, error) {
				return c.listTaskModels(ctx, call, attempt, args)
			}
		}
	}
	if call.image != nil && !call.image.optional {
		c.requestImage(call, &opts)
	} else if directory != nil {
		opts.Tasks.Directory = *directory
	} else if call.parent == nil && call.adapter.kind == officialDriver {
		opts.Tasks.Directory = r.rootDirectory
	} else if r.workflowProfiles == nil {
		// Copy the committed policy, then inspect templates outside the lock.
		t.mu.Lock()
		parent := t.state.childParent(ref.TaskID, call.adapter)
		t.mu.Unlock()
		opts.Tasks.Directory = c.taskDirectory(call.ctx, r.snapshot, r.profileAccess, parent)
	}
	t.mu.Lock()
	opts.Tasks.RetainedWorkflowTools = opts.Tasks.WorkflowStar && t.state.strictAcceptance == nil
	if t.state.strictAcceptance != nil && call.parent != nil && call.adapter.kind == nativeDriver {
		opts.Tasks.BeforeWorkflowEffect = func(start int64) error { return c.recordWorkflowEffect(call, start) }
	}
	attempt := len(t.state.calls[ref.TaskID].rejectedTargets)
	dispatch := c.recordModelCall(call, attempt)
	opts.ModelCall = func(model, modelID, purpose string, inclusive bool) error {
		_, err := dispatch(model, modelID, purpose, inclusive)
		return err
	}
	if call.adapter.kind == nativeDriver {
		opts.NativeCall = dispatch
		target := t.state.nodes[ref.TaskID].binding.Compact
		if call.parent == nil {
			selected := t.state.calls[ref.TaskID].selection
			target = t.state.rootBackends[identityOf(selected)].binding.Compact
		}
		opts.CheckCompact = func() error { return c.verifyCompact(r.snapshot, target) }
	}
	opts.CommitUsageBaseline = func(backendRef string, total providerapi.Usage) error {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lease.Load() != r {
			return context.Canceled
		}
		prior := t.state.backendUsage(ref.TaskID)
		prior.Reported = 0
		if prior == total {
			return nil
		}
		return c.commitRunning(call, backendBaseline, usageBaselineRecord{
			RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq, BackendRef: backendRef, Total: strictUsage(total),
		})
	}
	opts.Emit = func(event driver.Event) { c.emitAttempt(call, attempt, event) }
	call.directory = opts.Tasks.Directory
	if call == r.root && call.parent == nil && call.adapter.caps.TaskNotebook && opts.WriteImage == nil {
		opts.Notebook, opts.NotebookContext = c.taskNotebook(call)
	}
	if call == r.root && call.parent == nil && call.adapter.caps.ContextRecall && t.state.allowsShared() && opts.WriteImage == nil {
		opts.RecallContext = c.recallContext(call)
	}
	if call.parent == r.root && call.parent != nil && t.state.allowsShared() {
		call.childFinal = nil
		attempt := len(t.state.calls[ref.TaskID].rejectedTargets)
		opts.ChildFinal = func(answer string) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.lease.Load() != r {
				return
			}
			projected := t.state.calls[ref.TaskID]
			if projected.seq != ref.Seq || projected.state != running ||
				len(projected.rejectedTargets) != attempt || !c.canExecute(call) {
				return
			}
			if call.childFinal != nil {
				*call.childFinal = sharedExcerpt{}
				return
			}
			call.childFinal = new(c.privateSharedProse(answer))
		}
	}
	t.mu.Unlock()
	if c.bindInteractions != nil && call.adapter.usesInteractions() {
		c.bindInteractions(call, &opts)
	}
	if narrow := call.adapter.taskHooks; narrow != nil {
		opts.Tasks = narrow(opts.Tasks, tools)
	}
	return opts
}

// The caller holds the tree lock. Binding and the transition to running are
// published together, before the driver can deliver rules or run inference.
func (c *Core) commitChildStart(call *scheduledCall, selected driver.Selection, summary driver.RuleSummary) (driver.RuleReceipt, error) {
	t, ref := call.run.tree, call.ref
	rules := rulesRecord(summary.Clone())
	record := outputRecord{
		RunID: ref.RunID, Event: driver.Event{Type: "task_start", TaskID: ref.TaskID, Text: selected.Role},
		Selection: selectionRecord(selected), Rules: &rules, AdmissionSeq: &ref.Seq,
	}
	if err := c.commitRunning(call, driverOutput, record); err != nil {
		return nil, err
	}
	return c.ruleReceipt(call, t.state.view.Seq), nil
}

func (c *Core) markRunning(call *scheduledCall) error {
	t := call.run.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	return c.commitRunning(call, taskState, taskStateRecord{
		RunID: call.ref.RunID, TaskID: call.ref.TaskID, Seq: call.ref.Seq, State: running,
	})
}

func (c *Core) emit(call *scheduledCall, event driver.Event) {
	c.emitAttempt(call, -1, event)
}

func (c *Core) emitAttempt(call *scheduledCall, attempt int, event driver.Event) {
	t, ref := call.run.tree, call.ref
	if event.ToolCallSeq != 0 {
		return // Only Core may assign a public sequence.
	}
	if event.IsSnapshot() && (!event.ValidSnapshot(call.adapter.caps) || call.run.workflowProfiles != nil && event.ContextUsage == nil ||
		c.withholdSnapshot(event, call.run.rootInputMedia)) {
		return
	}
	if event.Type == "steer" || event.Purpose == "image" || event.Type == "task_start" || event.Type == "task_end" || event.TaskID != "" && event.TaskID != ref.TaskID {
		return
	}
	if !c.canExecute(call) {
		return
	}
	if call.adapter.kind == nativeDriver && (privateQuestionEvent(event) || c.withholdNativeArguments(event)) {
		event.Text = ""
	}
	if privateContextTool(event.Tool) {
		event.Text, event.ToolEvidence = "", nil
	}
	evidence := event.ToolEvidence
	event.ToolEvidence = nil
	record := outputRecord{RunID: ref.RunID, Event: event}
	if call.parent != nil {
		record.Event.TaskID = ref.TaskID
		record.AdmissionSeq = &ref.Seq
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lease.Load() != call.run {
		return
	}
	s := t.state
	current := s.calls[ref.TaskID]
	if s.active != ref.RunID || current.seq != ref.Seq || attempt >= 0 && len(current.rejectedTargets) != attempt {
		return
	}
	if event.ContextUsage != nil {
		if ref.TaskID != ref.TreeID || call != call.run.root || event.TaskID != "" || !s.handoffReady() || current.selection != s.selection || current.mainCall == 0 || call.adapter.kind == nativeDriver {
			return
		}
		record.ContextBinding = strconv.FormatInt(s.selectionSeq, 10)
	}
	marker := event.ToolCall
	if marker != nil {
		if event.Type == "tool_start" {
			record.Event.ToolCallSeq = s.view.Seq + 1
		} else {
			record.Event.ToolCallSeq = marker.StartSeq.Load()
		}
	}
	if s.checkTaskOutput(record, c.history) != nil {
		return
	}
	if marker != nil && event.Type == "tool_start" {
		// Reserve even against a duplicate start from another tree. Publish
		// the number to later callbacks only after a confirmed append.
		if marker.StartSeq.CompareAndSwap(0, -1) {
			seq := record.Event.ToolCallSeq
			if c.commitRunning(call, driverOutput, record) != nil {
				seq = 0
			}
			marker.StartSeq.Store(seq)
		}
		return
	}
	if call.parent == nil && event.Type == "tool_end" && event.Tool != "task" && evidence != nil {
		record.Shared = c.sharedTool(t.state, *evidence)
	}
	_ = c.commitRunning(call, driverOutput, record)
}

// Native emits arguments before validation or approval. Inspect the original
// text and the decoded fields together, before committing the public event.
func (c *Core) withholdNativeArguments(event driver.Event) bool {
	if event.Type != "tool_start" || event.Text == "" {
		return false
	}
	if c.withholdTaskArguments(event) {
		return true
	}
	raw := event.Text
	if !strings.ContainsAny(raw, "\\\r\n") {
		return c.shouldWithholdInput(raw)
	}

	// Token preserves even shadowed keys. Keep each key beside its value so
	// escaped header names and assignments still match the input rules.
	var scan strings.Builder
	scan.WriteString(raw)
	scan.WriteByte('\n')
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	for {
		before := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			return c.shouldWithholdInput(scan.String())
		}
		if err != nil {
			return true
		}
		value, ok := token.(string)
		if !ok {
			value = strings.TrimLeft(raw[before:d.InputOffset()], ",: \t\r\n")
		}
		scan.WriteString(value)
		if strings.HasPrefix(strings.TrimLeft(raw[d.InputOffset():], " \t\r\n"), ":") {
			scan.WriteString(": ")
		} else {
			scan.WriteByte('\n')
		}
	}
}

// Keep the executor's additional task checks for enhanced history, too.
func (c *Core) withholdTaskArguments(event driver.Event) bool {
	if event.Type != "tool_start" {
		return false
	}
	if event.Tool == "list_models" {
		_, err := driver.ParseListModelsArguments([]byte(event.Text))
		return err != nil || c.shouldWithholdInput(event.Text)
	}
	if event.Tool != "task" {
		return false
	}
	args, err := driver.ParseTaskArguments([]byte(event.Text))
	return err != nil || c.shouldWithholdInput(args.Prompt) ||
		args.Model != nil && c.shouldWithholdInput(*args.Model) || args.Effort != nil && c.shouldWithholdInput(*args.Effort)
}

func (c *Core) ruleReceipt(call *scheduledCall, startSeq int64) driver.RuleReceipt {
	return func(sha256 string) error {
		if !c.canExecute(call) {
			return context.Canceled
		}
		t, ref := call.run.tree, call.ref
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lease.Load() != call.run {
			return context.Canceled
		}
		row := rulesReceiptRecord{RunID: ref.RunID, TaskID: ref.TaskID, StartSeq: startSeq, SHA256: sha256}
		if err := t.state.checkRulesReceipt(row); err != nil {
			return commandError(errStorage, err)
		}
		return c.commitRunning(call, rulesApplied, row)
	}
}

func conversationID(handle driver.Handle) string {
	if reporter, ok := handle.(interface{ ConversationID() string }); ok {
		return reporter.ConversationID()
	}
	return ""
}

func (c *Core) handoffReceipt(call *scheduledCall, handle driver.Handle) driver.HandoffReceipt {
	backendRef := handle.Ref()
	return func(sha256 string) error {
		conversation := conversationID(handle)
		t, ref := call.run.tree, call.ref
		t.mu.Lock()
		defer t.mu.Unlock()
		return c.commitRunning(call, handoffApplied, handoffReceiptRecord{
			RunID: ref.RunID, TaskID: ref.TaskID, StartSeq: ref.Seq, BackendRef: backendRef, SHA256: sha256,
			AgyConversationID: conversation,
		})
	}
}

func (c *Core) progressReceipt(call *scheduledCall, handle driver.Handle) func(driver.ResumePoint) error {
	ref, backend := call.ref, handle.Ref()
	return func(point driver.ResumePoint) error {
		t := call.run.tree
		t.mu.Lock()
		defer t.mu.Unlock()
		return c.commitRunning(call, backendProgress, progressRecord{
			RunID: ref.RunID, TaskID: ref.TaskID, StartSeq: ref.Seq, BackendRef: backend, Point: point,
		})
	}
}

// The caller holds the tree lock. A cancelled append may finish before the
// cancellation marker, but a new append cannot start after the call is sealed.
func (c *Core) commitRunning(call *scheduledCall, typ string, record any) error {
	t := call.run.tree
	if t.lease.Load() != call.run || !c.canExecute(call) {
		return context.Canceled
	}
	if t.problem != nil {
		return t.problem
	}
	err := c.commitWithConfirmation(call.ctx, call.cleanup, t, typ, record)
	if err == nil || callAppendCanceled(call.ctx, err) {
		return err
	}
	if !errors.Is(err, errStorage) {
		err = commandError(errStorage, err)
	}
	c.mu.Lock()
	if call.reason == "" {
		c.cancelCallLocked(call, cancelFailure, driver.Cancellation{At: time.Now(), Cause: err})
		c.grantSlotsLocked()
	}
	c.mu.Unlock()
	return err
}

type childDispatch struct {
	index int
	call  *scheduledCall
	node  AdmittedNode
	ready chan struct{}
	// Kept only for this dispatch, outside the persistent node and scheduler.
	create        bool
	planet        *workflowPlanet
	candidates    *profileCandidates
	profileRef    driver.ProfileRef
	initialPrompt string
}

type childCompletion struct {
	index  int
	result driver.TaskResult
}

func (c *Core) dispatchBatch(ctx context.Context, parent *scheduledCall, batch []driver.TaskWork) ([]driver.TaskResult, error) {
	if parent.run.workflowProfiles != nil {
		return c.dispatchWorkflow(ctx, parent, batch)
	}
	for i := range batch {
		work := batch[i]
		if work.Workflow != nil || parent.adapter.kind == officialDriver && len(batch) > 1 &&
			(!work.IndependentNew() || strings.TrimSpace(work.Prompt) == "" || work.Run != nil || work.RunWorkflow != nil) {
			return rejectWorkflowBatch(batch)
		}
	}
	return c.dispatchChildren(ctx, parent, batch)
}

func (c *Core) dispatchChildren(ctx context.Context, parent *scheduledCall, batch []driver.TaskWork) ([]driver.TaskResult, error) {
	t, r := parent.run.tree, parent.run
	results := make([]driver.TaskResult, len(batch))
	settled := make(chan childCompletion, len(batch))
	t.mu.Lock()
	var children []childDispatch
	var seqs []int64
	for i, work := range batch {
		if ctx.Err() != nil || !c.canExecute(parent) {
			settled <- childCompletion{index: i}
			continue
		}
		if work.Workflow == nil && work.Run == nil && work.Prompt == "" {
			settled <- childCompletion{i, driver.TaskResult{Err: driver.InvalidSelection}}
			continue
		}
		child, err := c.admitLocked(t, r, parent.ref, work, ctx)
		if err != nil {
			if errors.Is(err, errCandidatesExhausted) {
				err = driver.SelectionError(errCandidatesExhausted)
			}
			settled <- childCompletion{i, driver.TaskResult{Err: err}}
			continue
		}
		node := child.node
		child.call.settle = func(out driver.TaskResult) {
			if out.Node.TaskID == "" {
				out.Node = node
			}
			// A pre-existing binding without a frozen effort inherits this
			// attempt's preference. Report it without changing that binding.
			if out.Node.Effort == nil && child.planet == nil && child.call.adapter.kind != inProcessDriver {
				out.Node.Effort = new(child.call.binding.effort)
			}
			settled <- childCompletion{i, out}
		}
		child.index, child.ready = i, make(chan struct{})
		children = append(children, child)
		seqs = append(seqs, node.Seq)
	}
	var resume chan struct{}
	var handoffErr error
	if len(children) != 0 {
		handoffErr = c.commitRunning(parent, taskState, taskStateRecord{
			RunID: r.id, TaskID: parent.ref.TaskID, Seq: parent.ref.Seq, State: waiting, Children: seqs,
		})
		c.mu.Lock()
		if !parent.sealed {
			if handoffErr == nil {
				resume = make(chan struct{})
				parent.resume = resume
				c.releaseSlotLocked(parent)
			}
			for _, child := range children {
				child.call.launched = true
				if handoffErr == nil && c.allowedLocked(child.call) {
					c.ready = append(c.ready, slotGrant{child.call, child.ready})
				}
			}
			c.grantSlotsLocked()
		} else {
			// The sealed parent finishes these admissions without starting them.
			children = nil
		}
		c.mu.Unlock()
		for _, child := range children {
			go c.runScheduledChild(child, batch[child.index], handoffErr)
		}
	}
	t.mu.Unlock()

	for range batch {
		item := <-settled
		results[item.index] = item.result
		if onSettled := batch[item.index].Settled; onSettled != nil {
			onSettled(item.result)
		}
	}
	if resume != nil && c.waitSlot(parent, resume) {
		handoffErr = c.markRunning(parent)
	}
	if handoffErr == nil {
		handoffErr = context.Cause(ctx)
	}
	if handoffErr == nil && !c.canExecute(parent) {
		handoffErr = interactionCancellation(parent)
	}
	return results, handoffErr
}

func (c *Core) runScheduledChild(child childDispatch, work driver.TaskWork, batchErr error) {
	call := child.call
	out := driver.TaskResult{Node: child.node, Err: batchErr}
	var finish finishRecord
	var handle driver.Handle
	if out.Err == nil && c.waitSlot(call, child.ready) {
		out.Err = c.bindTaskWorkspace(call, &out.Node)
		if out.Err == nil && child.planet != nil {
			if child.planet.generateImage {
				call.image = new(imageGeneration)
			}
			work.Prompt, out.Err = c.workflowPlanetPrompt(call.ctx, call.ref.TreeID, child.planet, call.run.promptLanguage)
		}
		if out.Err == nil && call.adapter.kind == inProcessDriver {
			out.Err = c.markRunning(call)
		}
		var taskRules *driver.RuleBundle
		if out.Err == nil && call.adapter.kind == nativeDriver && c.canExecute(call) {
			taskRules, out.Err = c.nativeTaskRules(child, out.Node)
		}
		if out.Err == nil && c.canExecute(call) {
			out.Executed = true
			opts := c.turnOptions(call)
			opts.TaskRules = taskRules
			var checkpoint *TurnCheckpoint
			if child.planet != nil {
				checkpoint = c.beginPlanetCheckpoint(call, out.Node.Workspace, child.planet.attempt)
				opts.WorkflowPlanet = true
				if child.planet.media != nil {
					opts.Media = new(*child.planet.media)
					opts.ReadMedia = c.mediaReader(call, *opts.Media)
				}
			}
			if call.run.checkpoint != nil && call.adapter.kind == nativeDriver && sameWorktreePath(out.Node.Workspace, call.run.workspace) {
				call.ctx.Context = call.run.checkpoint.withAttempt(call.ctx.Context, checkpoint)
			}
			switch {
			case child.candidates != nil && call.adapter.kind == nativeDriver:
				handle = c.runCandidateChild(child, work, opts, &out, &finish)
			case call.adapter.reuseTaskRun && work.Run != nil:
				node := out.Node
				if out.Err = c.narrowChildDuration(call, &node); out.Err == nil {
					out.Text, out.Err = work.Run(call.ctx, node, opts)
				}
			case call.adapter.kind == nativeDriver:
				out.Text, out.Err = c.runNativeChild(child, out.Node, work, opts)
			default:
				out.Text, handle, out.Err = c.runBoundChild(child, &out.Node, work, opts, &finish)
			}
			if checkpoint != nil {
				// An incomplete slot remains unavailable. Capture failures
				// must not turn a delivered attempt into a retry.
				_, _ = checkpoint.Finish(call.cleanup)
			}
		}
	}
	t := call.run.tree
	var publication outputRecord
	if child.planet != nil {
		if call.image != nil {
			publication.Media, out.Err = c.finishImage(call, out.Err)
		}
		if out.Err == nil {
			out.Err = c.stagePlanetResult(call, child.planet, out.Text, &publication)
		} else if errors.Is(out.Err, errStorage) {
			// The encoder hides the underlying error from errors.As.
			out.Err = errStorage
		}
		out.Text = ""
		if finish.ReclaimError != "" {
			finish.ReclaimError = "reclaim_failed"
		}
	}
	state, err, interrupted := c.sealAndWaitForChildren(call, out.Err)
	out.Err, finish.BackendInterrupted = err, interrupted
	collectInterruptedUsage(handle, call.adapter, &finish)
	t.mu.Lock()
	defer t.mu.Unlock()
	c.writeCancellations(t, call.run)
	c.finishDormantChildren(call)
	c.finishChildResult(call, state, out, finish, publication)
}

func (c *Core) sealAndWaitForChildren(call *scheduledCall, err error) (string, error, bool) {
	c.mu.Lock()
	c.expireCallLocked(call, time.Now())
	var pending []<-chan struct{}
	for _, child := range call.run.calls {
		if child.parent == call && child.launched && !child.retired {
			pending = append(pending, child.done)
		}
	}
	if len(pending) != 0 && call.reason == "" {
		if err == nil {
			err = errors.New("parent returned before dispatched children finished")
		}
		var signal driver.Cancellation
		if !errors.As(err, &signal) {
			err = driver.Cancellation{At: time.Now(), Cause: err}
		}
	}
	state := c.sealCallLocked(call, err)
	interrupted := call.reason == cancelBackendInterrupted
	c.grantSlotsLocked()
	c.mu.Unlock()
	// Status and Close enforce the cutoff. Keep the lease until every child
	// releases it, even when a driver or an append is still returning past it.
	for _, done := range pending {
		<-done
	}
	return state, err, interrupted
}

func (c *Core) finishDormantChildren(parent *scheduledCall) {
	for _, call := range c.dormantChildren(parent.run, parent) {
		err := errors.New("parent finished before dispatching the admitted task")
		c.mu.Lock()
		state := c.sealCallLocked(call, err)
		c.mu.Unlock()
		c.writeCancellations(parent.run.tree, parent.run)
		c.finishChild(call, state, driver.TaskResult{Err: err}, finishRecord{})
	}
}

func (c *Core) finishCancelledAdmissions(t *turnTree, r *turn) {
	if t.lease.Load() != r {
		return
	}
	for _, call := range c.dormantChildren(r, nil) {
		c.mu.Lock()
		state := c.sealCallLocked(call, nil)
		c.mu.Unlock()
		c.finishChild(call, state, driver.TaskResult{}, finishRecord{})
	}
}

func (c *Core) dormantChildren(r *turn, parent *scheduledCall) []*scheduledCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	var dormant []*scheduledCall
	for _, call := range r.calls {
		if !call.launched && !call.retired && (call.parent == parent && parent != nil || parent == nil && call.reason != "") {
			dormant = append(dormant, call)
		}
	}
	return dormant
}

// Hand off only known uncommitted rows. A subtree cancellation may walk
// the parent chain subject to any earlier cutoff on the branch.
func (c *Core) commitCleanup(call *scheduledCall, typ string, row any) (expired bool, err error) {
	t := call.run.tree
	var media *providerapi.MediaRef
	switch result := row.(type) {
	case finishRecord:
		media = result.Media
	case outputRecord:
		media = result.Media
	}
	for owner := call; owner != nil; owner = owner.parent {
		var preserve bool
		// A write begun before the cutoff still owns it through confirmation.
		owner.cleanup.writing.Store(owner.cleanup.Err() == nil)
		preserve, err = c.commitTreeRecord(owner.cleanup, t, typ, row, func(event session.TreeEvent) (session.TreeEvent, error) {
			return c.confirmTreeEvent(owner.cleanup, t, event)
		})
		owner.cleanup.writing.Store(false)
		if preserve && media != nil && !media.IsVideo() {
			call.image.claim.Seal()
		}
		if err != errAppendDeadline {
			return expired, err
		}
		expired = true
		parent := owner.parent
		c.mu.Lock()
		retry := c.canSettleAdmissionLocked(owner) || owner.reason == cancelSubtree && parent != nil &&
			(parent.cleanup.deadline.IsZero() || !parent.cleanup.deadline.After(owner.cleanup.deadline))
		c.mu.Unlock()
		if !retry {
			break
		}
	}
	return expired, err
}

// Dormant admissions never have a publication.
func (c *Core) finishChild(call *scheduledCall, state string, out driver.TaskResult, finish finishRecord) {
	c.finishChildResult(call, state, out, finish, outputRecord{})
}

// Only classify typed causes. Driver, file and process errors can contain
// private details, including when joined with a shutdown error.
func taskStartReason(err error) string {
	if code := launchFailureCode(err); code != "" {
		return string(code)
	}
	switch {
	case errors.Is(err, driver.RulesError):
		return string(driver.RulesError)
	case errors.Is(err, driver.WorktreeUnresolved):
		return string(driver.WorktreeUnresolved)
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, driver.TaskBudgetExceeded):
		return string(driver.TaskBudgetExceeded)
	case errors.Is(err, driver.BindingMismatch):
		return string(driver.BindingMismatch)
	case errors.Is(err, errWorktreeRoot):
		return string(errWorktreeRoot)
	case errors.Is(err, errWorktreeCheckout):
		return string(errWorktreeCheckout)
	case errors.Is(err, errWorktreeLost):
		return string(errWorktreeLost)
	default:
		return "task_start_failed"
	}
}

// The tree lock covers the terminal event and any publication it carries.
func (c *Core) finishChildResult(call *scheduledCall, state string, out driver.TaskResult, finish finishRecord, publication outputRecord) {
	t, ref := call.run.tree, call.ref
	planet := t.state.workflow != nil
	if cause := context.Cause(call.ctx); cause != nil && !errors.Is(out.Err, cause) {
		out.Err = errors.Join(out.Err, cause)
	}
	projected := t.state.calls[ref.TaskID]
	if !projected.started {
		if state == completed {
			state = failed
			out.Err = errors.New("child returned without recording its actual start")
		}
		if state == failed {
			out.StartReason = taskStartReason(out.Err)
		}
	}
	if t.problem == nil {
		var typ string
		var record any
		if projected.started {
			if state == completed && projected.state != running {
				state = failed
				out.Err = errors.New("parent finished before reacquiring its slot")
			}
			end := outputRecord{
				RunID: ref.RunID, AdmissionSeq: &ref.Seq,
				ReclaimScope: finish.ReclaimScope, ReclaimError: finish.ReclaimError, BackendInterrupted: finish.BackendInterrupted,
			}
			if planet && state == completed {
				if t.state.cancelledScope(ref.TaskID) {
					state, out.Err = cancelled, context.Canceled
				} else if result := publication.WorkflowResult; result != nil && result.bind(ref, t.state.view.Seq+1, publication.Review) != nil {
					state, out.Err = failed, workflow.ErrInvalid
				} else {
					end.Outputs, end.Review, end.Media = publication.Outputs, publication.Review, publication.Media
					end.FindingFailed = publication.FindingFailed
					end.WorkflowResult = result
				}
			}
			end.Failure = terminalFailure(state, call.adapter, out.Err)
			end.Event = driver.Event{Type: "task_end", TaskID: ref.TaskID, State: driver.TaskTerminal(state), Text: state}
			if finish.BackendInterrupted {
				end.Event.Usage = finish.Usage
			}
			if out.Err != nil && !planet {
				end.Event.Text = boundedTurnError(out.Err)
			}
			if state == failed && call.reason == "" {
				end.CandidateExhausted = finish.CandidateExhausted
				if end.CandidateExhausted != nil {
					end.Event.Text = string(errCandidatesExhausted)
				}
			}
			if planet && state == failed && (call.reason == "" ||
				call.reason == cancelFailure && errors.Is(context.Cause(call.ctx), driver.TaskBudgetExceeded)) {
				end.PlanetFailure = t.state.planetFailure(end, out.Err)
			}
			if !planet && state == completed && out.Err == nil && out.Executed && !t.state.cancelledScope(ref.TaskID) &&
				call.childFinal != nil && call.childFinal.text != "" && t.state.canShareChild(ref.TaskID) {
				end.Shared = t.state.childEvidence(ref.TaskID, *call.childFinal)
			}
			call.childFinal = nil
			typ, record = driverOutput, end
		} else {
			typ, record = taskState, taskStateRecord{
				Failure: terminalFailure(state, call.adapter, out.Err), RunID: ref.RunID, TaskID: ref.TaskID, Seq: ref.Seq, State: state, Reason: out.StartReason,
			}
		}
		expired, err := c.commitCleanup(call, typ, record)
		if err == nil && state == failed {
			var failure *providerapi.Failure
			switch row := record.(type) {
			case outputRecord:
				failure = row.Failure
			case taskStateRecord:
				failure = row.Failure
			}
			c.recordDiagnostic(diagnostics.Error, diagnostics.TurnFinish, diagnostics.Failed, diagnostics.Fields{TreeID: t.id, RunID: ref.RunID, TaskID: ref.TaskID, Failure: failure})
		}
		if expired && !errors.Is(out.Err, context.DeadlineExceeded) {
			out.Err = errors.Join(out.Err, context.DeadlineExceeded)
		}
		// An unconfirmed terminal event or a cancellation takes precedence
		// over the driver's provisional failure.
		if planet && state != completed {
			switch {
			case err != nil:
				out.Err = err
			case call.reason != "" && errors.Is(out.Err, driver.OutputTruncated):
				out.Err = context.Cause(call.ctx)
			}
		}
		if err != nil {
			stop := err != errAppendDeadline || finish.BackendInterrupted
			if !stop {
				c.mu.Lock()
				stop = c.allowedLocked(call.run.root)
				c.mu.Unlock()
			}
			if stop {
				c.stopTree(t, err)
			}
		}
	}
	call.image.release()
	if t.problem != nil {
		out.Err = errors.Join(out.Err, t.problem)
	}
	parent := call.parent
	c.mu.Lock()
	c.retireCallLocked(call)
	if t.problem == nil && parent.resume != nil && t.state.calls[parent.ref.TaskID].state == queued && c.allowedLocked(parent) {
		c.ready = append(c.ready, slotGrant{parent, parent.resume})
		parent.resume = nil
	}
	c.grantSlotsLocked()
	c.mu.Unlock()
	if call.settle != nil {
		// Cancellation can win while the official process is still starting.
		// Do not send any joined launch diagnostics back with that cancellation.
		if state == cancelled && !projected.started && call.adapter.kind == officialDriver {
			switch cause := context.Cause(call.ctx); {
			case errors.Is(cause, context.DeadlineExceeded):
				out.Err = context.DeadlineExceeded
			case errors.Is(cause, driver.TaskBudgetExceeded):
				out.Err = driver.TaskBudgetExceeded
			default:
				out.Err = context.Canceled
			}
		}
		call.settle(out)
	}
}
