package claude

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	maxPendingRequests = 256
	maxBufferedOutput  = 2 << 20
	pipeSettleWait     = 75 * time.Millisecond
)

var (
	errWithdrawn           = errors.New("Claude Code withdrew an active control request")
	errUnresolved          = errors.New("Claude Code ended a turn with an unresolved control request")
	errWriteUnknown        = errors.New("Claude Code control response write outcome is unknown")
	errPendingRequestLimit = errors.New("Claude Code exceeded the pending control request limit")
)

// The turn loop owns the queue, tool bindings and delivery state. The one
// worker runs only bridge calls, which return after the host reacquires its slot.
type bridgeStep struct {
	approval      driver.ApprovalRequest
	approvalBatch *driver.TaskBatch
	requestID     string
	questions     []driver.Question
	task          *taskInvocation
	batch         []driver.TaskWork
}

type bridgeAnswer struct {
	decision  driver.ApprovalDecision
	answers   []string
	task      driver.TaskResult
	remaining []driver.TaskResult
	err       error
}

func (h *Handle) interactionWorker(ctx context.Context, opts driver.TurnOptions) (chan<- bridgeStep, <-chan bridgeAnswer) {
	steps := make(chan bridgeStep)
	answers := make(chan bridgeAnswer, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case step := <-steps:
				if err := h.checkLive(ctx); err != nil {
					answers <- bridgeAnswer{err: err}
					return
				}
				var answer bridgeAnswer
				switch {
				case step.approvalBatch != nil:
					// Allow the SDK to request the aggregate. Its immutable per-item
					// decisions are consumed only by the matching tools/call.
					answer.err = step.approvalBatch.Approve(ctx, opts, step.requestID)
					answer.decision = driver.Allow
				case len(step.batch) != 0:
					results, err := opts.Tasks.DispatchTasks(ctx, step.batch)
					answer.err = err
					if err == nil {
						answer.task, answer.remaining = results[0], results[1:]
					}
				case step.task != nil:
					if step.task.batch != nil {
						if step.task.approveBatch {
							answer.err = step.task.batch.Approve(ctx, opts, step.requestID)
						}
						if answer.err == nil {
							answer.task, answer.err = step.task.batch.Dispatch(ctx, opts.Tasks)
						}
					} else if step.task.recall != nil {
						answer.task = opts.RecallContext.Hosted(ctx, *step.task.recall, step.task.work.Deadline)
					} else if step.task.image != nil {
						answer.task = opts.GenerateImage.Hosted(ctx, *step.task.image, step.task.work.Deadline, opts.PromptLanguage)
					} else if step.task.models != nil {
						answer.task = opts.Tasks.ModelPage(ctx, *step.task.models, step.task.work.Deadline)
					} else if !time.Now().Before(step.task.work.Deadline) {
						answer.task.Err = context.DeadlineExceeded
					} else {
						answer.task, answer.err = opts.Tasks.DispatchTask(ctx, step.task.work)
					}
				case len(step.questions) != 0:
					answer.answers, answer.err = opts.AskQuestions(ctx, step.questions)
				default:
					answer.decision, answer.err = opts.Approve(ctx, step.approval)
				}
				answers <- answer
			}
		}
	}()
	return steps, answers
}

type runningInteraction struct {
	job         interactionJob
	taskAllowed bool
	batch       []driver.TaskWork
}

func (i *runningInteraction) step() bridgeStep {
	if i.job.task != nil {
		return bridgeStep{task: i.job.task, batch: i.batch, requestID: i.job.requestID}
	}
	if len(i.job.questions) == 0 {
		return bridgeStep{approval: i.job.approval, approvalBatch: i.job.approvalBatch, requestID: i.job.requestID}
	}
	questions := make([]driver.Question, len(i.job.questions))
	for j, q := range i.job.questions {
		questions[j] = q.detail
	}
	return bridgeStep{questions: questions}
}

type turnInteractions struct {
	toolIDs        map[string]bool
	taskApproved   map[string]bool
	taskTimeout    time.Duration
	pending        []interactionJob
	requestBytes   int
	active         *runningInteraction
	write          *responseWrite
	answer         *bridgeAnswer
	remaining      []driver.TaskResult
	output         []driver.Event
	outputSize     int
	outputOverflow bool
	errorReply     string
}

func (s *turnInteractions) enqueue(job interactionJob) error {
	count := len(s.pending)
	if s.active != nil {
		count++
	}
	if count == maxPendingRequests {
		return errPendingRequestLimit
	}
	if job.bytes > maxBufferedOutput-s.requestBytes {
		return errors.New("Claude Code pending control requests exceeded the interaction buffer limit")
	}
	s.pending = append(s.pending, job)
	s.requestBytes += job.bytes
	return nil
}

func (s *turnInteractions) start(next *runningInteraction) {
	s.pending[0] = interactionJob{}
	s.pending = s.pending[1:]
	s.active = next
}

func (s *turnInteractions) buffer(event driver.Event) {
	size := len(event.Type) + len(event.Tool) + len(event.Text) + 64
	if event.Notification != nil {
		size += len(event.Notification.Message)
	}
	if s.outputOverflow || len(s.output) == maxPendingRequests || size > maxBufferedOutput-s.outputSize {
		s.outputOverflow = true
		return
	}
	s.outputSize += size
	s.output = append(s.output, event)
}

func (s *turnInteractions) flush(ctx context.Context, emit func(driver.Event)) error {
	for _, event := range s.output {
		if err := workError(ctx); err != nil {
			return err
		}
		emit(event)
	}
	s.output, s.outputSize = nil, 0
	return nil
}

func (h *Handle) receiveTurn(ctx context.Context, turn *turnProjection, opts driver.TurnOptions, seal func(error, turnFailure) error) (err error) {
	h.receiving.Store(true)
	defer h.receiving.Store(false)
	worker, stopWorker := context.WithCancelCause(ctx)
	defer func() { stopWorker(err) }()
	// The stdout reader can lose the stream while the turn loop is inside Emit.
	go func() {
		select {
		case <-h.streamFailed:
			seal(h.streamErr, turnFailure{})
		case <-worker.Done():
		}
	}()
	steps, answers := h.interactionWorker(worker, opts)
	state := turnInteractions{
		toolIDs: make(map[string]bool), taskApproved: make(map[string]bool), taskTimeout: opts.Tasks.ToolTimeout,
	}
	defer func() {
		if err == nil {
			return
		}
		// EOF or interruption can win the select after the writer published
		// its result. Collect it in this turn without advancing another write.
		writeErr := state.pollWrite()
		interrupt := errors.Is(err, errWithdrawn) && state.write == nil
		var unknown bool
		if state.write != nil {
			if state.write.cutoff != nil {
				state.write.cutoff.Stop()
			}
			phase := state.write.stopBeforeDelimiter()
			unknown = phase != responseSkipped && phase != responseComplete
		}
		err = seal(err, turnFailure{replyID: state.errorReply, interrupt: interrupt})
		if writeErr != nil {
			err = errors.Join(err, writeErr)
		}
		if unknown && !errors.Is(err, errWriteUnknown) {
			err = errors.Join(err, errWriteUnknown)
		}
	}()
	publish := turn.publish
	emit := func(event driver.Event) {
		if event.Type == "delta" && !turn.workflowPlanet {
			turn.text.WriteString(event.Text)
		}
		if publish != nil {
			publish(event)
		}
	}
	turn.publish = func(event driver.Event) {
		if state.active != nil {
			state.buffer(event)
		} else {
			emit(event)
		}
	}

	exit := h.process.Done()
	var exitAt time.Time
	var exitTimer *time.Timer
	var cutoff <-chan time.Time
	defer func() {
		if exitTimer != nil {
			exitTimer.Stop()
		}
	}()
	observeExit := func() {
		exit, exitAt = nil, time.Now()
		// Allow a final result already written to stdout to reach the reader.
		exitTimer = time.NewTimer(pipeSettleWait)
		cutoff = exitTimer.C
	}
	handle := func(frame streamFrame) (bool, error) {
		return h.handleTurnFrame(ctx, turn, &state, frame, emit)
	}
	stoppingError := func() error {
		// An early stream failure can trigger shutdown before this loop starts.
		select {
		case <-h.streamFailed:
			return h.streamErr
		default:
			return errClosing
		}
	}
	for {
		if err := workError(ctx); err != nil {
			return err
		}
		if err := state.pollWrite(); err != nil {
			return err
		}
		// Prefer work already read from the pipe to a new ledger entry or reply.
		select {
		case <-h.streamFailed:
			return h.streamErr
		case <-h.stopping:
			return stoppingError()
		case <-cutoff:
			return driver.Cancellation{At: exitAt, Cause: errProcessExit}
		default:
		}
		if state.active == nil {
			if err := state.flush(ctx, emit); err != nil {
				return err
			}
		}
		if frame, ok := h.dequeueTurnFrame(); ok {
			if done, err := handle(frame); done || err != nil {
				return err
			}
			continue
		}
		select {
		case <-exit:
			observeExit()
		default:
		}
		var dispatch chan<- bridgeStep
		var next *runningInteraction
		var step bridgeStep
		if exit != nil {
			switch {
			case state.active == nil && len(state.pending) != 0:
				var err error
				next, err = h.prepareNextInteraction(turn, &state)
				if err != nil {
					return err
				}
				if next != nil {
					if next.job.reply == nil {
						dispatch, step = steps, next.step()
					} else {
						state.start(next)
						state.write, err = h.beginResponse(ctx, next.job.reply, next.job)
						if err != nil {
							return err
						}
					}
				}
			case state.answer != nil:
				if err := h.checkDecision(ctx, turn, &state); err != nil {
					return err
				}
				if len(state.output) != 0 {
					if err := state.flush(ctx, emit); err != nil {
						return err
					}
					// A cancellation or tool result may have arrived during Emit.
					continue
				}
				if err := h.deliverDecision(ctx, turn, &state); err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-h.streamFailed:
			return h.streamErr
		case <-h.stopping:
			return stoppingError()
		case <-exit:
			observeExit()
		case <-cutoff:
			return driver.Cancellation{At: exitAt, Cause: errProcessExit}
		case <-h.turnReady:
			if frame, ok := h.dequeueTurnFrame(); ok {
				if done, err := handle(frame); done || err != nil {
					return err
				}
			}
		case dispatch <- step:
			// Until the worker takes the request, a withdrawal just removes it.
			state.start(next)
		case answer := <-answers:
			state.answer = &answer
		case err := <-state.written():
			if err := state.finishWrite(err); err != nil {
				return err
			}
		case at := <-state.writeCutoff():
			if err := state.pollWrite(); err != nil {
				return err
			}
			if write := state.write; write != nil {
				if write.timeoutGrace && (write.state.Load() == responseReady || write.timeoutReply.Load()) {
					write.timeoutGrace = false
					write.cutoff.Reset(interruptWriteWait)
					continue
				}
				return driver.Cancellation{At: at, Cause: errors.Join(context.DeadlineExceeded, errWriteUnknown)}
			}
		}
	}
}

func (h *Handle) handleTurnFrame(ctx context.Context, turn *turnProjection, state *turnInteractions, frame streamFrame, emit func(driver.Event)) (bool, error) {
	if err := workError(ctx); err != nil {
		return false, err
	}
	switch frame.Type {
	case "rate_limit_event":
		if n := rateLimitNotice(frame.RateLimitInfo, h.promptLanguage); n != nil && *n != turn.lastLimit {
			turn.lastLimit = *n
			turn.emit(driver.Event{Type: driver.EventNotification, Notification: n})
		}
	case "system":
		if frame.fallbackScope != "" {
			turn.lastCall = contextReading{}
			turn.emit(driver.Event{Type: driver.ModelFallback, Text: frame.fallbackScope})
		}
	case "control_request":
		if err := h.queueInteraction(ctx, turn, state, frame); err != nil {
			return false, err
		}
	case "control_cancel_request":
		return false, h.withdrawInteraction(ctx, state, frame)
	case "stream_event":
		if err := turn.partial(frame.Event); err != nil {
			return false, err
		}
	case "assistant":
		if err := turn.assistant(frame); err != nil {
			return false, err
		}
	case "user":
		if !frame.IsReplay {
			if err := turn.toolResults(frame.Message); err != nil {
				return false, err
			}
		}
	case "result":
		if frame.IsError != nil && frame.interrupted() {
			at := time.Now()
			usage, err := h.resultUsage(frame)
			if err != nil {
				return true, err
			}
			// The turn seals on return. The host commits usage with the finish.
			h.interruptedUsage = usage
			return true, driver.Cancellation{At: at, Cause: ErrInterrupted}
		}
		if err := state.settleWrite(ctx, errUnresolved); err != nil {
			return true, err
		}
		if state.active != nil || len(state.pending) != 0 {
			return true, errUnresolved
		}
		if err := state.flush(ctx, emit); err != nil {
			return true, err
		}
		if h.initTools.Load() == nil {
			return true, errPermissionPolicy
		}
		return true, h.finish(turn, frame)
	}
	if state.outputOverflow {
		return false, errors.New("Claude Code output exceeded the interaction buffer limit")
	}
	if state.active != nil {
		if _, err := turn.checkOwner(state.active.job.toolRequest); err != nil {
			if err := state.settleWrite(ctx, err); err != nil {
				return false, err
			}
		}
	}
	for _, job := range state.pending {
		if _, err := turn.checkOwner(job.toolRequest); err != nil {
			if job.task == nil && job.reply == nil {
				state.errorReply = job.requestID
			}
			return false, err
		}
	}
	return false, nil
}

func (h *Handle) queueInteraction(ctx context.Context, turn *turnProjection, state *turnInteractions, frame streamFrame) error {
	if frame.mcp != nil {
		job, err := h.mcpInteraction(ctx, turn, state, frame)
		if err != nil {
			return err
		}
		return state.enqueue(job)
	}
	request, err := h.parseToolRequest(frame)
	if err != nil {
		state.errorReply = request.requestID
		return err
	}
	state.errorReply = request.requestID
	if state.toolIDs[request.toolID] {
		return errToolOwnership
	}
	if tool := turn.tools[request.toolID]; tool != nil && tool.taskCalled {
		return errToolOwnership
	}
	job := interactionJob{toolRequest: request, bytes: frame.bytes}
	if request.name == hostTaskBatchTool {
		deadline := frame.receivedAt.Add(driver.HostToolTimeout(true, state.taskTimeout))
		job.approvalBatch, err = driver.ParseTaskBatch(request.input, deadline, nil)
		if err != nil || !frame.handoffReady || !frame.taskPolicyReady || h.workflowStar {
			job.reply = controlResponse(request.requestID, map[string]string{"behavior": "deny", "message": "Invalid task batch"})
		}
	}
	if err := state.enqueue(job); err != nil {
		return err
	}
	state.toolIDs[request.toolID] = true
	state.errorReply = ""
	return nil
}

func (h *Handle) withdrawInteraction(ctx context.Context, state *turnInteractions, frame streamFrame) error {
	if !frame.rootControl(h.ref) || !controlID.MatchString(frame.RequestID) {
		return errControlRequest
	}
	if err := state.pollWrite(); err != nil {
		return err
	}
	if state.active != nil && state.active.job.requestID == frame.RequestID {
		at := time.Now()
		err := state.settleWrite(ctx, errWithdrawn)
		if errors.Is(err, errWithdrawn) {
			return driver.Cancellation{At: at, Cause: err}
		}
		return err
	}
	for i, job := range state.pending {
		if job.requestID == frame.RequestID {
			if state.active != nil && i+1 < len(state.active.batch) {
				// Followers have already entered the same host dispatch.
				return driver.Cancellation{At: time.Now(), Cause: errWithdrawn}
			}
			state.requestBytes -= job.bytes
			state.pending = slices.Delete(state.pending, i, i+1)
			break
		}
	}
	return nil
}

func (h *Handle) prepareNextInteraction(turn *turnProjection, state *turnInteractions) (*runningInteraction, error) {
	job := state.pending[0]
	if job.toolID != "" {
		owned, err := turn.checkOwner(job.toolRequest)
		if err != nil {
			if job.task == nil && job.reply == nil {
				state.errorReply = job.requestID
			}
			return nil, err
		}
		if !owned {
			return nil, nil
		}
	}
	if job.task == nil && job.reply == nil {
		policy := h.initTools.Load()
		if policy == nil {
			return nil, nil
		}
		if !slices.Contains(*policy, job.name) {
			state.errorReply = job.requestID
			return nil, errPermissionPolicy
		}
		var err error
		job, err = h.prepareInteraction(job)
		if err != nil {
			state.errorReply = job.requestID
			return nil, err
		}
	}
	next := &runningInteraction{job: job}
	if job.task != nil && job.task.work.IndependentNew() {
		for _, follower := range state.pending[1:] {
			if follower.task == nil || !follower.task.work.IndependentNew() {
				break
			}
			owned, err := turn.checkOwner(follower.toolRequest)
			if err != nil || !owned {
				return nil, errToolOwnership
			}
			if next.batch == nil {
				next.batch = []driver.TaskWork{job.task.work}
			}
			next.batch = append(next.batch, follower.task.work)
		}
	}
	return next, nil
}

func (h *Handle) checkDecision(ctx context.Context, turn *turnProjection, state *turnInteractions) error {
	job := state.active.job
	if err := state.answer.err; err != nil {
		operation := "approval"
		if job.task != nil {
			operation = "task dispatch"
		}
		return bridgeFailure{operation, err}
	}
	owned, err := turn.checkOwner(job.toolRequest)
	if err != nil || !owned {
		return errToolOwnership
	}
	if !h.verifyTargets(job) {
		state.errorReply = job.requestID
		return errApprovalTarget
	}
	return h.checkLive(ctx)
}

func (h *Handle) deliverDecision(ctx context.Context, turn *turnProjection, state *turnInteractions) error {
	active, answer := state.active, *state.answer
	state.answer = nil
	if active.job.task != nil {
		state.remaining = answer.remaining
		if page := answer.task.Recall; active.job.task.recall != nil && page != nil && page.Received != nil {
			turn.tools[active.job.toolID].recall = page.Receipt(ctx, active.job.deadline, func() error {
				if state.active == active {
					return state.settleWrite(ctx, errUnresolved)
				}
				return nil
			})
		}
		var err error
		state.write, err = h.beginResponse(ctx, answer.task, active.job)
		return err
	}
	var payload any
	if len(active.job.questions) != 0 {
		answers := make(map[string]string, len(answer.answers))
		for i, q := range active.job.questions {
			answers[q.key] = answer.answers[i]
		}
		payload = map[string]any{
			"behavior":     "allow",
			"updatedInput": map[string]any{"questions": active.job.originalQuestions, "answers": answers},
		}
	} else {
		switch answer.decision {
		case driver.Allow:
			if active.job.approvalBatch != nil {
				turn.tools[active.job.toolID].approvalBatch = active.job.approvalBatch
			}
			active.taskAllowed = active.job.name == hostTaskTool || active.job.name == hostListModelsTool ||
				active.job.name == hostTaskBatchTool || active.job.name == hostGenerateImageTool || active.job.name == hostRecallTool
			payload = map[string]any{"behavior": "allow", "updatedInput": active.job.input}
		case driver.Deny:
			payload = map[string]string{"behavior": "deny", "message": h.promptLanguage.Text("用户拒绝了此操作。", "User denied this operation")}
		default:
			return errors.New("Claude Code received an invalid decision from the approval bridge")
		}
	}
	var err error
	state.write, err = h.beginResponse(ctx, controlResponse(active.job.requestID, payload), active.job)
	return err
}

type bridgeFailure struct {
	operation string
	cause     error
}

func (e bridgeFailure) Error() string { return "Claude Code " + e.operation + " bridge failed" }
func (e bridgeFailure) Unwrap() error { return e.cause }

const (
	responseReady = iota
	responseBody
	responseDelimiter
	responseComplete
	responseSkipped
	responseWithdrawn
)

type responseWrite struct {
	state        atomic.Uint32
	result       chan error
	cutoff       *time.Timer
	timeoutReply atomic.Bool
	timeoutGrace bool
}

// Both the initial and final write boundaries honor withdrawal. Only the
// newline makes the JSONL decision visible to the peer.
func (h *Handle) beginResponse(ctx context.Context, message any, job interactionJob) (*responseWrite, error) {
	select {
	case h.writeSlot <- struct{}{}:
	default:
		return nil, errors.New("Claude Code already has a stdin write in progress")
	}
	write := &responseWrite{result: make(chan error, 1)}
	if !job.deadline.IsZero() {
		remaining := time.Until(job.deadline)
		if job.task != nil || len(job.mcpID) != 0 {
			write.timeoutGrace = remaining > 0
			if remaining <= 0 {
				// A timeout response still needs a short write once the parent has a slot.
				remaining = interruptWriteWait
			}
		}
		write.cutoff = time.NewTimer(remaining)
	}
	go func() {
		err := h.writeResponse(ctx, write, message, job)
		<-h.writeSlot
		if err == nil {
			write.state.Store(responseComplete)
		}
		write.result <- err
	}()
	return write, nil
}

func (h *Handle) writeResponse(ctx context.Context, write *responseWrite, message any, job interactionJob) error {
	if !h.verifyTargets(job) {
		return errApprovalTarget
	}
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	deadline := job.deadline
	var result driver.TaskResult
	if job.task != nil {
		result = message.(driver.TaskResult)
		message = h.taskReply(job.requestID, job.task.id, result)
	}
	line, err := encodeFrame(message)
	if err != nil {
		return err
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		if job.task == nil && len(job.mcpID) == 0 {
			return driver.Cancellation{At: deadline, Cause: context.DeadlineExceeded}
		}
		id := job.mcpID
		if job.task != nil {
			id = job.task.id
		}
		result.Err, result.Text, result.StartReason = context.DeadlineExceeded, "", ""
		line, err = encodeFrame(h.taskReply(job.requestID, id, result))
		if err != nil {
			return err
		}
		write.timeoutReply.Store(true)
		deadline = time.Time{}
	}
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	if !write.state.CompareAndSwap(responseReady, responseBody) {
		return errWithdrawn
	}
	h.partialResponse.Store(true)
	if err := h.writeStdin(line); err != nil {
		return errors.Join(err, errWriteUnknown)
	}
	if !h.verifyTargets(job) {
		return errApprovalTarget
	}
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return errors.Join(context.DeadlineExceeded, errWriteUnknown)
	}
	if !write.state.CompareAndSwap(responseBody, responseDelimiter) {
		return errWithdrawn
	}
	if err := h.writeStdin([]byte{'\n'}); err != nil {
		return errors.Join(err, errWriteUnknown)
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return errors.Join(context.DeadlineExceeded, errWriteUnknown)
	}
	h.partialResponse.Store(false)
	return nil
}

func (w *responseWrite) stopBeforeDelimiter() uint32 {
	w.state.CompareAndSwap(responseReady, responseSkipped)
	w.state.CompareAndSwap(responseBody, responseWithdrawn)
	return w.state.Load()
}

func (s *turnInteractions) written() <-chan error {
	if s.write == nil {
		return nil
	}
	return s.write.result
}

func (s *turnInteractions) writeCutoff() <-chan time.Time {
	if s.write == nil || s.write.cutoff == nil {
		return nil
	}
	return s.write.cutoff.C
}

func (s *turnInteractions) pollWrite() error {
	if s.write != nil && s.write.state.Load() == responseComplete {
		return s.finishWrite(nil)
	}
	select {
	case err := <-s.written():
		return s.finishWrite(err)
	default:
		return nil
	}
}

func (s *turnInteractions) finishWrite(err error) error {
	if s.write.cutoff != nil {
		s.write.cutoff.Stop()
	}
	s.write = nil
	if err == nil {
		if s.active.taskAllowed {
			s.taskApproved[s.active.job.toolID] = true
		}
		s.requestBytes -= s.active.job.bytes
		if len(s.remaining) == 0 {
			s.active = nil
		} else {
			// The followers keep their own control and MCP identities in the
			// FIFO. Advance one reply only after the preceding write succeeded.
			s.start(&runningInteraction{job: s.pending[0], batch: s.active.batch[1:]})
			s.answer = &bridgeAnswer{task: s.remaining[0], remaining: s.remaining[1:]}
			s.remaining = nil
		}
	}
	return err
}

func (s *turnInteractions) settleWrite(ctx context.Context, overlap error) error {
	current := s.active
	if err := s.pollWrite(); err != nil {
		return err
	}
	if s.active == nil || s.active != current {
		return nil
	}
	if s.write == nil {
		return overlap
	}
	switch s.write.stopBeforeDelimiter() {
	case responseComplete:
		return s.pollWrite()
	case responseDelimiter:
	default:
		return overlap
	}
	// A peer that observed the newline can finish or withdraw before Write returns.
	timer := time.NewTimer(pipeSettleWait)
	defer timer.Stop()
	select {
	case err := <-s.written():
		if err := s.finishWrite(err); err != nil {
			return errors.Join(overlap, err)
		}
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		if err := s.pollWrite(); err != nil {
			return errors.Join(overlap, err)
		}
		if s.active != current {
			return nil
		}
		return errors.Join(overlap, errWriteUnknown)
	}
}
