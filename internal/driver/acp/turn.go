package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errTurnUsed = errors.New("ACP handle already ran a turn")

type turnRequest struct {
	ctx   context.Context
	input string
	opts  driver.TurnOptions
	done  chan turnResult
}

type turnResult struct {
	text string
	err  error
}

func (h *Handle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	if !h.ran.CompareAndSwap(false, true) {
		return "", errTurnUsed
	}
	req := turnRequest{ctx: ctx, input: input, opts: opts, done: make(chan turnResult, 1)}
	t := h.transport
	select {
	case h.turns <- req:
		result := <-req.done
		return result.text, result.err
	case <-t.cleaned:
		if t.idleFault != nil {
			return "", t.idleFault
		}
		return "", errClosing
	}
}

func (h *Handle) serve() {
	t := h.transport
	used := false
	for {
		select {
		case <-t.work.Done():
		case <-t.closing.Done():
			if h.caps.Close && t.rootError(nil) == nil && t.work.Err() == nil {
				ctx, cancel := t.budget.protocolContext()
				_, t.idleFault = t.control(ctx, "session/close", map[string]string{"sessionId": h.ref})
				cancel()
			}
		case <-t.failed:
		case m := <-t.incoming:
			t.idleFault = h.idleMessage(m, !used)
			if t.idleFault == nil {
				continue
			}
		case req := <-h.turns:
			used = true
			text, err := h.runTurn(req)
			req.done <- turnResult{text, err}
			if err != nil {
				return
			}
			if t.idleFault == nil {
				continue
			}
		}
		if t.idleFault == nil {
			select {
			case <-t.failed:
				if !used || !peerExit(t.readFailure) {
					t.idleFault = t.readFailure
				}
			default:
				if !used {
					t.idleFault = t.rootError(nil)
				}
			}
		}
		if h.bridge != nil {
			h.bridge.close()
		}
		_ = t.reclaimAfter(t.work, t.idleFault)
		return
	}
}

func (h *Handle) idleMessage(m rpcMessage, checkModel bool) error {
	if m.method != "" && (m.id != nil || m.method == permissionMethod || m.method == elicitationMethod) {
		return h.transport.reject(m)
	}
	update, err := checkUpdateSession(m, h.ref)
	if err == nil && checkModel {
		h.notePrePromptTool(update, true)
		err = h.beforePrompt(update)
	}
	return err
}

func (h *Handle) localCancellation(ctx context.Context) error {
	t := h.transport
	var first driver.Cancellation
	for _, work := range []context.Context{ctx, t.work, t.closing} {
		if err := contextError(work); err != nil {
			signal := driver.Cancellation{At: cleanupStart(work, err), Cause: err}
			if cause := context.Cause(work); cause != nil && !errors.As(cause, &signal) {
				signal.Cause = cause
			}
			if first.Cause == nil || signal.At.Before(first.At) {
				first = signal
			}
		}
	}
	if first.Cause == nil {
		return nil
	}
	return first
}

func (h *Handle) runTurn(req turnRequest) (string, error) {
	t := h.transport
	t.budget.addWork(req.ctx)
	ctx, cancel := context.WithCancel(req.ctx)
	defer cancel()
	stopWork := context.AfterFunc(t.work, cancel)
	stopClose := context.AfterFunc(t.closing, cancel)
	defer stopWork()
	defer stopClose()

	if err := h.preparePrompt(ctx, req); err != nil {
		cancel()
		if h.bridge != nil {
			h.bridge.close()
		}
		if cause := h.localCancellation(req.ctx); cause != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			err = cause
		}
		return "", errors.Join(err, t.reclaimAfter(req.ctx, err))
	}

	turn := promptTurn{
		turnProjection: turnProjection{
			caps: h.caps, images: req.opts.Attachments, taskKey: t.taskKey.Load(),
			tools: make(map[string]toolProjection), out: startOutput(req.opts.Emit),
			workspace: h.workspace, kimi: h.kimi, priorTools: h.priorTools, idleTurns: h.idleTurns,
		},
		rpcIDs: t.rpcIDs, toolIDs: make(map[string]*permissionRequest), hooks: req.opts.Tasks,
	}
	if h.local != nil {
		turn.instance = h.local.instance
		turn.canAsk = req.opts.Ask != nil
	}
	id := t.requestID()
	if handoff := req.opts.Handoff; handoff != nil {
		t.replay.Store(&userReplay{ref: h.ref, window: id})
		defer t.replay.Store(nil)
		req.input = handoff.UserMessage(req.input)
		// The receiver validates the entire first update before releasing
		// either its events or the approval worker to the host.
		turn.staging = true
		turn.applyHandoff = func() error {
			if err := h.localCancellation(req.ctx); err != nil {
				return err
			}
			return req.opts.HandoffApplied(handoff.SHA256())
		}
	}
	if h.inlineRules {
		req.input = h.rules.WithInput(req.input)
	}
	if len(req.opts.Attachments) > 0 {
		t.replay.Store(&userReplay{ref: h.ref, window: id, images: req.opts.Attachments})
		defer t.replay.Store(nil)
	}
	written, end := h.writePrompt(ctx, id, req.input, &turn, req.opts)
	if written && end.err == nil && ctx.Err() == nil {
		for _, update := range h.initial {
			if end.err = turn.update(update); end.err != nil {
				break
			}
		}
		h.initial = nil
	}
	worker, stopWorker := context.WithCancelCause(ctx)
	defer stopWorker(nil)
	if stop := h.promptCancellation(req.ctx, end.buffered); stop.terminal() {
		end.err, end.localCancel = stop.err, stop.localCancel
	} else if end.err == nil {
		jobs, answers := h.approvalWorker(worker, req.opts)
		end = h.receivePrompt(ctx, req.ctx, id, &turn, end.buffered, jobs, answers)
	}
	if h.bridge != nil {
		err := h.bridge.seal()
		if err != nil {
			t.budget.start(cleanupStart(req.ctx, err))
			if end.err == nil {
				end.err = err
			}
		}
		if end.err == nil && turn.tasks.calls != nil {
			// A final reply may have reached the peer before Write has
			// returned. A withdrawn branch may still be giving back its slot.
			end.err = turn.tasks.wait(ctx)
			if end.err == nil {
				end.err = turn.publishStaged()
			}
			if stop := h.promptCancellation(req.ctx, end.buffered); stop.terminal() {
				end.err, end.localCancel = stop.err, stop.localCancel
			}
		}
	}
	if end.err != nil {
		if turn.applyHandoff != nil && !end.localCancel {
			// A peer cancellation without delivery evidence cannot be
			// recorded as an interruption of an applied backend.
			if errors.Is(end.err, ErrInterrupted) {
				end.err = driver.HandoffUnconfirmed
			} else {
				end.err = errors.Join(driver.HandoffUnconfirmed, end.err)
			}
		}
		at := cleanupStart(req.ctx, end.err)
		t.budget.start(at)
		if !end.localCancel && (len(turn.pending) != 0 || turn.tasks.calls != nil || errors.Is(end.err, ErrInterrupted)) && req.opts.Tasks.Cancel != nil {
			// Core records the original cause before its synchronous approval
			// callback can observe the worker cancellation.
			req.opts.Tasks.Cancel(driver.Cancellation{At: at, Cause: end.err})
		}
		if turn.tasks.calls != nil {
			cancel()
		}
	}
	stopWorker(end.err)
	if h.bridge != nil {
		h.bridge.close()
	}
	return h.finishPrompt(ctx, req.ctx, id, written, &turn, end)
}

func (h *Handle) preparePrompt(ctx context.Context, req turnRequest) error {
	opts := req.opts
	if opts.Media != nil && (len(opts.Attachments) != 1 || opts.Attachments[0] != *opts.Media) {
		return driver.ModalityUnsupported
	}
	if len(opts.Attachments) > 0 && (!h.caps.Image || opts.ReadMedia == nil || len(opts.Attachments) > providerapi.MaxImagesPerTurn) {
		return driver.ModalityUnsupported
	}
	if h.bridge != nil && !h.bridge.ready(opts) {
		return driver.PermissionUnsupported
	}
	if opts.RecallContext != nil || opts.WriteImage != nil || opts.GenerateImage != nil ||
		opts.WorkflowPlanet || opts.Tasks.WorkflowStar || h.child != (opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID) {
		return driver.PermissionUnsupported
	}
	if req.opts.Approve == nil {
		return driver.ApprovalUnavailable
	}
	if err := h.localCancellation(req.ctx); err != nil {
		return err
	}
	if h.modelErr != nil {
		return h.modelErr
	}
	if h.ruleErr != nil {
		return h.ruleErr
	}
	if req.opts.ResolveImport != nil {
		return driver.InvalidHandoff
	}
	if opts := req.opts; opts.Handoff != nil {
		if h.resuming || opts.HandoffApplied == nil || opts.Handoff.Bytes() == 0 || !driver.ValidHandoffInput(req.input) || opts.Media != nil || len(opts.Attachments) != 0 ||
			opts.WriteImage != nil || opts.WorkflowPlanet || opts.Tasks.WorkflowStar || opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID {
			return driver.InvalidHandoff
		}
	}
	if !utf8.ValidString(req.input) {
		return errors.New("ACP user input is not valid UTF-8")
	}
	if err := h.drainIdle(ctx); err != nil {
		return err
	}
	if err := h.confirmSelection(ctx); err != nil {
		return err
	}
	if err := h.drainIdle(ctx); err != nil {
		return err
	}
	if h.kimi && h.mode != h.modeID {
		return errPermissionMode
	}
	if h.rules.Text != "" {
		if err := h.commitRules(ctx, req); err != nil {
			return err
		}
	}
	if err := h.drainIdle(ctx); err != nil {
		return err
	}
	return h.localCancellation(req.ctx)
}

func (h *Handle) drainIdle(ctx context.Context) error {
	t := h.transport
	for {
		if err := t.checkLive(ctx); err != nil {
			return err
		}
		select {
		case m := <-t.incoming:
			if err := h.idleMessage(m, true); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

func (h *Handle) commitRules(ctx context.Context, req turnRequest) error {
	if req.opts.RulesApplied == nil {
		return fmt.Errorf("%w: ACP rule receipt callback is missing", driver.RulesError)
	}
	if err := h.localCancellation(req.ctx); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		if err := contextError(ctx); err != nil {
			done <- err
			return
		}
		done <- req.opts.RulesApplied(h.rules.SHA256())
	}()
	t := h.transport
	for {
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("%w: ACP rule receipt commit failed", driver.RulesError)
			}
			return nil
		case m := <-t.incoming:
			if err := h.idleMessage(m, true); err != nil {
				return err
			}
		case <-t.failed:
			return t.readFailure
		case <-ctx.Done():
			return contextError(ctx)
		}
	}
}

type promptParams struct {
	SessionID string       `json:"sessionId"`
	Prompt    [1]textBlock `json:"prompt"`
}

type promptEnd struct {
	stopped, localCancel bool
	unsafeWrite          bool
	err                  error
	rejectID             json.RawMessage
	invalidParams        bool
	buffered             []rpcMessage
}

func (end promptEnd) terminal() bool { return end.stopped || end.err != nil }

func (h *Handle) promptCancellation(work context.Context, buffered []rpcMessage) promptEnd {
	cause := h.localCancellation(work)
	if cause == nil {
		return promptEnd{}
	}
	t := h.transport
	select {
	case <-t.failed:
		if t.readFailure.At.Before(cleanupStart(work, cause)) {
			return promptEnd{err: t.readFailure}
		}
	default:
	}
	return promptEnd{err: cause, localCancel: true, buffered: buffered}
}

func (end promptEnd) withPending(turn *promptTurn) promptEnd {
	if end.stopped && end.err == nil && len(turn.pending) != 0 {
		end.err = errUnresolved
	}
	return end
}

func (h *Handle) writePrompt(ctx context.Context, id int64, input string, turn *promptTurn, opts driver.TurnOptions) (bool, promptEnd) {
	ctx, abort := context.WithCancel(ctx)
	defer abort()
	var end promptEnd
	var confirmed bool
	var pendingFault error
	var faultTimeout *time.Timer
	bufferedBytes := 0
	request := rpcRequest{Version: rpcVersion, ID: id, Method: "session/prompt", Params: promptParams{
		SessionID: h.ref, Prompt: [1]textBlock{{Type: "text", Text: input}},
	}}
	var frame any = request
	if len(opts.Attachments) > 0 {
		wire, err := encodeImagePrompt(ctx, request, input, opts)
		if err != nil {
			return false, promptEnd{err: err}
		}
		frame = imagePrompt{id, wire}
	}
	// Image reads can take time. Check notifications that arrived during
	// encoding against the same pins immediately before touching stdin.
	modelID := h.modelID
	if h.local != nil {
		if err := h.drainIdle(ctx); err != nil {
			return false, promptEnd{err: err}
		}
		if err := h.local.accept(h.local.options); err != nil {
			return false, promptEnd{err: err}
		}
		if model, ok := findOption(h.local.options, "model"); modelID == "@default" && ok && model.Type != "boolean" {
			modelID = model.CurrentValue
		}
	}
	dispatch := func() error {
		return opts.ModelCall.Start("", modelID, "", false)
	}
	pendingPrompt := func() bool {
		return len(end.buffered) != 0 && !confirmed && end.err == nil && pendingFault == nil
	}
	written, err := h.transport.writeFrame(ctx, frame, dispatch, pendingPrompt, func(m rpcMessage) {
		if m.window != id {
			if m.method != "" {
				end = h.promptFrame(m, id, turn, nil)
				if end.err != nil {
					abort()
				}
			}
			return
		}
		// The delimiter is in flight. Retain candidate frames in wire order
		// without letting them reach Emit before delivery is confirmed.
		bufferedBytes += len(m.id) + len(m.method) + len(m.params) + len(m.result)
		if len(end.buffered) == maxPendingApprovals || bufferedBytes > maxStagedOutput {
			end.err = errEventBacklog
			abort()
			return
		}
		end.buffered = append(end.buffered, m)
		if m.method == "" && m.numberID == id && promptResponse(m).stopped {
			// The peer consumed the complete request, even if the final Write
			// has yet to report completion locally.
			confirmed = true
			abort()
			return
		}
		if pendingFault == nil {
			if m.method != "" && m.id != nil && m.method != permissionMethod && !(h.local != nil && m.method == elicitationMethod) {
				pendingFault = errClientRequest
			} else {
				_, pendingFault = checkUpdateSession(m, h.ref)
			}
			if pendingFault != nil {
				// Give the delimiter a bounded chance to complete so rejection
				// can be written safely after the prompt.
				faultTimeout = time.AfterFunc(replyWait, abort)
			}
		}
	})
	if faultTimeout != nil {
		faultTimeout.Stop()
	}
	if !written && !confirmed {
		end.buffered = nil
		if end.err == nil {
			end.err = pendingFault
			if end.err == nil {
				end.err = err
			}
		}
	}
	return written || confirmed, end
}

func (h *Handle) receivePrompt(ctx, work context.Context, id int64, turn *promptTurn, buffered []rpcMessage,
	jobs chan<- approvalJob, answers <-chan approvalAnswer) promptEnd {
	t := h.transport
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var answer *approvalAnswer
	var bridgeOpen bool
	for {
		if end := h.promptCancellation(work, buffered); end.terminal() {
			return end
		}
		by, expired := turn.evidenceDeadline()
		if expired.terminal() {
			expired.buffered = buffered
			return expired
		}
		if h.bridge != nil && !bridgeOpen && turn.applyHandoff == nil && t.checkLive(ctx) == nil {
			h.bridge.open(turn.hooks.ToolTimeout)
			bridgeOpen = true
		}
		active := turn.tasks.calls != nil
		if len(buffered) == 0 && turn.tasks.settled == nil && turn.tasks.written == nil {
			// Give frames already available, especially tool terminal updates,
			// precedence over opening a ledger item or delivering a decision.
			if m, ok := t.poll(ctx); ok {
				buffered = append(buffered, m)
			}
		}
		if len(buffered) != 0 {
			if end := h.promptCancellation(work, buffered); end.terminal() {
				return end
			}
			m := buffered[0]
			buffered[0] = rpcMessage{}
			buffered = buffered[1:]
			if end := h.promptFrame(m, id, turn, nil); end.terminal() {
				end.buffered = buffered
				return end.withPending(turn)
			}
			continue
		}

		var dispatch chan<- approvalJob
		var changed <-chan struct{}
		var outputIdle, rootExited <-chan struct{}
		if h.bridge != nil {
			changed = h.bridge.wake
			ready := !active && bridgeOpen && len(turn.pending) == 0 && !turn.staging
			busy := turn.out.pending.Load() != 0
			calls, err := h.bridge.take(ready && !busy)
			if err != nil {
				return promptEnd{err: err}
			}
			switch {
			case len(calls) != 0:
				if err := t.checkLive(ctx); err != nil {
					if end := h.promptCancellation(work, nil); end.terminal() {
						return end
					}
					return promptEnd{err: err}
				}
				turn.staging = true
				turn.tasks.start(ctx, calls, turn.hooks)
			case turn.tasks.settled != nil || turn.tasks.written != nil:
				// Keep consuming ACP frames while Core or the writer is busy.
			case busy:
				outputIdle = turn.out.idle
			case active:
				turn.tasks.write(ctx, h.bridge)
			}
		}
		var request approvalJob
		var evidenceTimeout <-chan time.Time
		if !by.IsZero() {
			left := time.Until(by)
			if timer == nil {
				timer = time.NewTimer(left)
			} else {
				timer.Reset(left)
			}
			evidenceTimeout = timer.C
		}
		if len(turn.pending) != 0 {
			if err := t.checkLive(ctx); err != nil {
				if end := h.promptCancellation(work, nil); end.terminal() {
					return end
				}
				return promptEnd{err: err}
			}
			rootExited = t.process.Done()
			job := turn.pending[0]
			var ready bool
			var err error
			request.form = job.form
			if request.approval, ready, err = turn.approval(job); err != nil {
				return permissionFault(job.id, err)
			}
			switch {
			case answer != nil:
				end := h.deliverApproval(ctx, work, id, turn, *answer)
				if end.terminal() {
					return end
				}
				answer = nil
				continue
			case active || turn.staging || !ready:
			case turn.out.pending.Load() != 0:
				outputIdle = turn.out.idle
			default:
				dispatch = jobs
			}
		}
		select {
		case <-changed:
			// Poll ACP again before taking the queue, especially if a
			// permission request became ready on the other channel.
		case result := <-turn.tasks.settled:
			// Dispatch returns after Core reacquires the parent slot.
			turn.tasks.settled = nil
			if result.err != nil {
				if end := h.promptCancellation(work, nil); end.terminal() {
					return end
				}
				return promptEnd{err: result.err}
			}
			turn.tasks.items = result.items
			if err := turn.publishStaged(); err != nil {
				return promptEnd{err: err}
			}
		case err := <-turn.tasks.written:
			turn.tasks.written = nil
			if err != nil {
				if end := h.promptCancellation(work, nil); end.terminal() {
					end.err = errors.Join(end.err, err)
					return end
				}
				return promptEnd{err: err}
			}
			turn.tasks = mcpBatch{}
		case m := <-t.incoming:
			buffered = append(buffered, m)
		case <-ctx.Done():
		case <-t.failed:
			if end := h.promptCancellation(work, nil); end.terminal() {
				return end
			}
			return promptEnd{err: t.readFailure}
		case <-rootExited:
			return promptEnd{err: errProcessExit}
		case dispatch <- request:
			turn.pending[0].presented = request.approval
			turn.staging = true
		case decided := <-answers:
			answer = &decided
		case <-evidenceTimeout:
		case <-outputIdle:
		}
	}
}

func (turn *promptTurn) confirmHandoff() error {
	apply := turn.applyHandoff
	turn.applyHandoff = nil
	if err := apply(); err != nil {
		return err
	}
	return turn.publishStaged()
}

func (h *Handle) promptFrame(m rpcMessage, id int64, turn *promptTurn, settling *permissionRequest) promptEnd {
	switch {
	case m.method != "" && (m.id != nil || m.method == permissionMethod || m.method == elicitationMethod):
		if h.bridge != nil {
			h.bridge.barrier()
		}
		if !turn.rpcIDs.claim(m) {
			return permissionFault(nil, errPermission)
		}
		if m.method == permissionMethod {
			return turn.enqueue(m, h.ref, m.window == id)
		}
		if m.method == elicitationMethod && h.local != nil {
			return turn.enqueueForm(m, h.ref, m.window == id)
		}
		return promptEnd{err: errClientRequest, rejectID: m.id}
	case m.method == "session/update":
		update, err := checkUpdateSession(m, h.ref)
		if err == nil && m.window != id {
			h.notePrePromptTool(update, true)
			return promptEnd{err: h.beforePrompt(update)}
		}
		if err == nil {
			err = h.checkSelectionUpdate(update)
		}
		if err != nil {
			return promptEnd{err: err}
		}
		toolID := toolUpdateID(update)
		if turn.applyHandoff != nil && toolID != "" && turn.knownOutsidePrompt(toolID) {
			return promptEnd{}
		}
		before := len(turn.staged)
		if err := turn.update(update); err != nil {
			return promptEnd{err: err}
		}
		if h.local != nil && toolID != "" && terminalToolStatus(turn.tools[toolID].status) {
			for _, job := range turn.pending {
				if job != settling && job.form != nil && job.form.tool == toolID {
					return permissionFault(job.id, errPermission)
				}
			}
		}
		if job := turn.toolIDs[toolID]; job != nil && job != settling {
			if !job.by.IsZero() && !time.Now().Before(job.by) {
				return permissionFault(job.id, errPermission)
			}
			if req, ready, err := turn.approval(job); err != nil {
				return permissionFault(job.id, err)
			} else if job.presented.Summary != "" && (!ready || req != job.presented) {
				return permissionFault(job.id, errPermission)
			} else if ready {
				job.by = time.Time{}
			}
		}
		// A permission request may precede its tool. Wait for the matching
		// tool evidence, but never wait for end_turn before showing it.
		// A thought can already be staged. Only this frame's reply or
		// validated tool event is evidence of delivery.
		if turn.applyHandoff != nil {
			for _, event := range turn.staged[before:] {
				if toolID != "" && turn.tools[toolID].evidence.invalid {
					return promptEnd{err: errToolUpdate}
				}
				if toolID != "" || event.Type == "delta" && (h.local == nil || strings.TrimSpace(event.Text) != "") {
					return promptEnd{err: turn.confirmHandoff()}
				}
			}
		}
		return promptEnd{}
	case m.method == "" && m.numberID == id && m.window == id:
		end := promptResponse(m)
		if turn.applyHandoff != nil && end.stopped && end.err == nil && len(turn.pending) == 0 {
			end.err = turn.confirmHandoff()
		}
		return end
	default:
		return promptEnd{}
	}
}

func promptResponse(m rpcMessage) promptEnd {
	if m.code != nil {
		return promptEnd{err: rpcFailure(*m.code)}
	}
	fields, _ := decodeObject(m.result)
	reason, _ := readString(fields["stopReason"])
	switch reason {
	case "end_turn":
		return promptEnd{stopped: true}
	case "cancelled":
		return promptEnd{stopped: true, err: ErrInterrupted}
	case "max_tokens", "max_turn_requests", "refusal":
		return promptEnd{stopped: true, err: providerapi.WithFailure(errors.New("ACP prompt stopped"), providerapi.OfficialFailure(ID, "turn_failed"))}
	default:
		return promptEnd{err: providerapi.WithFailure(errors.New("ACP prompt has no recognized stop reason"), providerapi.OfficialFailure(ID, "protocol_invalid"))}
	}
}

func (h *Handle) finishPrompt(ctx, work context.Context, id int64, written bool, turn *promptTurn, end promptEnd) (string, error) {
	t := h.transport
	firstErr := end.err
	drainOnExit := written && !end.stopped && !end.localCancel && !end.unsafeWrite && peerExit(firstErr) &&
		!turn.staging && len(turn.pending) == 0 && turn.tasks.calls == nil
	if !end.stopped && !end.localCancel && !drainOnExit {
		// A protocol fault seals the published prefix immediately.
		turn.out.seal()
	}
	var protocolCtx context.Context
	if firstErr != nil {
		t.budget.start(cleanupStart(work, firstErr))
		var cancel context.CancelFunc
		protocolCtx, cancel = t.budget.protocolContext()
		defer cancel()
	}
	if written && !end.unsafeWrite && !drainOnExit && (end.localCancel || !end.stopped) {
		stopped, drainErr := h.cancelAndDrain(protocolCtx, id, turn, end)
		if end.localCancel {
			end.stopped = stopped
		}
		if drainErr != nil {
			firstErr = errors.Join(firstErr, drainErr)
		}
	}
	if firstErr != nil && turn.tasks.calls != nil {
		if err := turn.tasks.wait(protocolCtx); err != nil && !errors.Is(err, context.Canceled) {
			firstErr = errors.Join(firstErr, err)
		}
	}
	t.promptWindow.Store(0)
	turn.out.finish()
	if firstErr != nil && (end.stopped || drainOnExit) {
		// No more output can be admitted. Reclaim while the host drains
		// the ordered queue, preserving the original failure even on EOF.
		var interrupted <-chan struct{}
		if drainOnExit {
			interrupted = ctx.Done()
		}
		reclaimed := make(chan error, 1)
		go func() { reclaimed <- t.reclaimProcess() }()
		select {
		case <-turn.out.done:
		case <-interrupted:
		case <-protocolCtx.Done():
		}
		text := turn.out.seal()
		reclaimErr := <-reclaimed
		// Keep live deadline sources until the publisher is drained or sealed.
		t.finishCleanup()
		return text, errors.Join(firstErr, reclaimErr)
	}
	if end.stopped {
		outputCtx, cancel := context.WithTimeout(ctx, teardownWait-reclaimReserve)
		defer cancel()
		if err := h.finishOutput(outputCtx, turn.out, end.buffered); err != nil {
			firstErr = errEventTimeout
			if cause := h.localCancellation(work); cause != nil {
				firstErr = cause
			}
		}
	}
	text := turn.out.seal()
	if firstErr != nil {
		cause := firstErr
		if t.idleFault != nil {
			cause = errors.Join(t.idleFault, firstErr)
		}
		return text, errors.Join(firstErr, t.reclaimAfter(work, cause))
	}
	return text, nil
}

func (h *Handle) cancelAndDrain(ctx context.Context, id int64, turn *promptTurn, end promptEnd) (bool, error) {
	t := h.transport
	stopped := end.stopped
	// The pinned profile only exchanges cancellation outcomes on a host
	// cancellation. Local commands also settle requests on protocol faults.
	flush := end.localCancel || h.local != nil
	var fault error
	if len(turn.pending) != 0 || turn.staging {
		turn.out.seal()
	}
	receive := func(m rpcMessage) {
		switch {
		case flush && (m.method == permissionMethod || h.local != nil && m.method == elicitationMethod) && m.window == id:
			if fault == nil {
				fault = turn.receiveCancelled(m, h.ref)
			}
			turn.out.seal()
		case m.method == "" && m.numberID == id:
			stopped = stopped || promptResponse(m).stopped
		}
	}
	for _, m := range end.buffered {
		receive(m)
	}
	if !end.localCancel && end.rejectID != nil {
		if written, err := t.replyError(ctx, end.rejectID, end.invalidParams, receive); !written || err != nil {
			return stopped, err
		}
	}
	if m, ok := t.poll(ctx); ok {
		receive(m)
	}
	if stopped && !end.localCancel {
		return stopped, fault
	}
	if !stopped && !h.sendCancel(ctx, receive) {
		return stopped, fault
	}
	if !end.localCancel {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, replyWait)
		defer cancel()
	}
	for {
		for flush && len(turn.pending) != 0 {
			job := turn.pending[0]
			// A rejected request has already received its single RPC response.
			if (end.localCancel || !bytes.Equal(job.id, end.rejectID)) && !sendCancelledPermission(ctx, t, job, receive) {
				return stopped, fault
			}
			turn.pending[0] = nil
			turn.pending = turn.pending[1:]
		}
		if stopped || fault != nil {
			return stopped, fault
		}
		m, err := t.next(ctx)
		if err != nil {
			turn.out.seal()
			return stopped, fault
		}
		receive(m)
	}
}

func sendCancelledPermission(ctx context.Context, t *transport, job *permissionRequest, receive func(rpcMessage)) bool {
	ctx, cancel := context.WithTimeout(ctx, replyWait)
	defer cancel()
	var frame any = permissionResult(job.id, "")
	if job.form != nil {
		frame = formResult(job.id, formAnswer{Action: "cancel"})
	}
	written, _ := t.write(ctx, frame, receive)
	return written
}

func (h *Handle) sendCancel(ctx context.Context, receive func(rpcMessage)) bool {
	ctx, cancel := context.WithTimeout(ctx, replyWait)
	defer cancel()
	written, _ := h.transport.write(ctx, rpcNotification{
		Version: rpcVersion, Method: "session/cancel", Params: map[string]string{"sessionId": h.ref},
	}, receive)
	return written
}

func (h *Handle) finishOutput(ctx context.Context, output *turnOutput, buffered []rpcMessage) error {
	t := h.transport
	incoming := t.incoming
	failed := t.failed
	recordFailed := func() {
		if t.idleFault == nil && !peerExit(t.readFailure) {
			t.idleFault = t.readFailure
			t.budget.start(cleanupStart(t.work, t.idleFault))
		}
	}
	tick := time.NewTicker(cutoffPoll)
	defer tick.Stop()
	for {
		var m rpcMessage
		if len(buffered) > 0 {
			m, buffered = buffered[0], buffered[1:]
		} else {
			select {
			case <-output.done:
				return nil
			default:
			}
			if t.budget.started() && !time.Now().Before(t.budget.protocolDeadline()) {
				select {
				case <-failed:
					recordFailed()
				default:
				}
				return context.DeadlineExceeded
			}
			select {
			case <-output.done:
				return nil
			case <-ctx.Done():
				select {
				case <-failed:
					recordFailed()
				default:
				}
				select {
				case <-output.done:
					return nil
				default:
					return contextError(ctx)
				}
			case <-tick.C:
				continue
			case <-failed:
				recordFailed()
				failed, incoming, buffered = nil, nil, nil
				continue
			case m = <-incoming:
			}
		}
		if err := h.idleMessage(m, false); err != nil {
			if t.idleFault == nil {
				t.idleFault = err
				t.budget.start(cleanupStart(t.work, err))
			}
			failed, incoming, buffered = nil, nil, nil
		}
	}
}
