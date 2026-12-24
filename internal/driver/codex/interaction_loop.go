package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

const (
	maxQueuedMessages = 256
	maxQueuedBytes    = 2 << 20
)

func (m rpcMessage) size() int {
	return len(m.ID) + len(m.Method) + len(m.Params)
}

type interactionAnswer struct {
	value any
	err   error
}

type interactionJob struct {
	serverInteraction
	batch []driver.TaskWork
}

type taskDispatchError struct{ cause error }

func (taskDispatchError) Error() string   { return "Codex task dispatch failed" }
func (e taskDispatchError) Unwrap() error { return e.cause }

func startInteractionWorker(ctx context.Context, opts driver.TurnOptions) (chan<- interactionJob, <-chan interactionAnswer, <-chan struct{}) {
	jobs := make(chan interactionJob, 1)
	answers := make(chan interactionAnswer, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-jobs:
				if workError(ctx) != nil {
					return
				}
				var value any
				var err error
				if len(job.batch) != 0 {
					value, err = opts.Tasks.DispatchTasks(ctx, job.batch)
				} else {
					value, err = job.answer(ctx, opts)
				}
				if err != nil && job.message.Method == taskCall {
					err = taskDispatchError{err}
				}
				answers <- interactionAnswer{value, err}
			}
		}
	}()
	return jobs, answers, done
}

type turnInteractions struct {
	steer         steerRPC
	tasks         driver.TaskHooks
	pending       []serverInteraction
	bytes         int
	seen          map[rpcID]json.RawMessage // Original ID retained while a reply is pending.
	callbacks     map[requestIdentity]bool
	active        *serverInteraction
	answer        *interactionAnswer
	remaining     []driver.TaskResult // Already dispatched, still at the front of pending.
	write         *pipeWrite
	events        []driver.Event
	eventBytes    int
	eventOverflow bool
	deniedCancel  bool
	completed     bool
	terminalErr   error
}

func (s *turnInteractions) written() <-chan error {
	if s.write == nil {
		return nil
	}
	return s.write.result
}

func (s *turnInteractions) pollWrite() error {
	if s.write != nil && s.write.done.Load() {
		return s.finishWrite(<-s.written())
	}
	select {
	case err := <-s.written():
		return s.finishWrite(err)
	default:
		return nil
	}
}

func (s *turnInteractions) finishWrite(err error) error {
	s.bytes -= s.active.requestBytes
	s.seen[s.active.key] = nil
	s.active, s.write = nil, nil
	if err != nil {
		return driver.RuntimeIssue{Reason: "receipt", Cause: fmt.Errorf("Codex server response write failed: %w", err)}
	}
	if len(s.remaining) != 0 {
		s.activateHead()
		s.answer = &interactionAnswer{value: s.remaining[0]}
		s.remaining = s.remaining[1:]
	}
	return nil
}

func (s *turnInteractions) activateHead() {
	head := s.pending[0]
	s.pending[0], s.pending = serverInteraction{}, s.pending[1:]
	s.active = &head
}

// Keep followers in pending until their own writes. The read loop still
// checks their identities, withdrawals and early completion individually.
func (s *turnInteractions) nextJob() (interactionJob, *serverInteraction) {
	head := s.pending[0]
	job := interactionJob{serverInteraction: head}
	if head.verify != nil && !head.verify() {
		return job, &head
	}
	if head.task != nil && head.task.IndependentNew() {
		for _, next := range s.pending[1:] {
			if next.task == nil || !next.task.IndependentNew() {
				break
			}
			if !next.verify() {
				return job, &next
			}
			if job.batch == nil {
				job.batch = []driver.TaskWork{*head.task}
			}
			job.batch = append(job.batch, *next.task)
		}
	}
	s.activateHead()
	return job, nil
}

func (h *Handle) requireWrittenReply(ctx context.Context, state *turnInteractions, reason error) error {
	overlap := driver.Cancellation{At: time.Now(), Cause: reason}
	if err := state.pollWrite(); err != nil || state.write == nil {
		return err
	}
	if state.write.delimiter.Load() {
		// A full-frame acknowledgement can race the final write's return to
		// Go. Harvest that result without draining any later protocol messages.
		wait, cancel := proctree.TeardownContext(ctx, overlap.At.Add(replyWait))
		defer cancel()
		select {
		case err := <-state.written():
			return state.finishWrite(err)
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-wait.Done():
		}
	}
	withdrawn := state.write.state.CompareAndSwap(writeReady, writeWithdrawn)
	failure := h.rpc.sealTurn(ctx, overlap)
	if withdrawn {
		return failure
	}
	// The failure is already sealed. Give the existing write a brief chance
	// to report its outcome while the transport keeps draining the peer.
	wait, cancel := proctree.TeardownContext(ctx, overlap.At.Add(replyWait))
	defer cancel()
	for wait.Err() == nil {
		select {
		case err := <-state.written():
			return errors.Join(failure, state.finishWrite(err))
		case _, ok := <-h.rpc.incoming:
			if !ok {
				return failure
			}
		case <-wait.Done():
			return failure
		}
	}
	return failure
}

func (h *Handle) receiveTurn(ctx context.Context, turn *turnProjection, early []rpcMessage, jobs chan<- interactionJob, answers <-chan interactionAnswer, tasks driver.TaskHooks) (err error) {
	defer turn.finishMessages(false) // The transport may stop before turn/completed.
	state := turnInteractions{seen: make(map[rpcID]json.RawMessage), callbacks: make(map[requestIdentity]bool), tasks: tasks}
	defer func() {
		if settleErr := state.steer.end(); settleErr != nil {
			err = errors.Join(err, settleErr)
		}
		if err != nil && state.write != nil {
			err = errors.Join(err, state.pollWrite())
			if state.write == nil {
				return
			}
			state.write.state.CompareAndSwap(writeReady, writeWithdrawn)
			if state.write.state.Load() == writeSending {
				select {
				case writeErr := <-state.write.result:
					if writeErr != nil {
						err = errors.Join(err, fmt.Errorf("Codex server response write failed: %w", writeErr))
					}
				default:
					err = errors.Join(err, errors.New("Codex server response write outcome is unknown"))
				}
			}
		}
	}()
	emit := turn.emit
	turn.emit = func(event driver.Event) {
		if state.active == nil {
			emit(event)
			return
		}
		// Keep projecting notifications while the host owns the slot handoff.
		size := len(event.Type) + len(event.Tool) + len(event.Text)
		if state.eventOverflow || len(state.events) == maxQueuedMessages || size > maxQueuedBytes-state.eventBytes {
			state.eventOverflow = true
			return
		}
		state.events = append(state.events, event)
		state.eventBytes += size
	}
	flushEvents := func() error {
		for _, event := range state.events {
			if err := workError(ctx); err != nil {
				return err
			}
			emit(event)
		}
		state.events, state.eventBytes = nil, 0
		return nil
	}
	for {
		if err := state.pollWrite(); err != nil {
			return err
		}
		if err := workError(ctx); err != nil {
			return err
		}
		if state.active == nil && state.terminalErr == nil {
			if err := flushEvents(); err != nil {
				return err
			}
		}
		if state.completed {
			return state.terminalErr
		}
		if len(early) != 0 {
			message := early[0]
			early[0], early = rpcMessage{}, early[1:]
			if err := h.handleTurnMessage(ctx, turn, &state, message); err != nil {
				return err
			}
			continue
		}
		// Process a message already read from the wire before dispatching a
		// pending interaction or submitting a human decision to the pipe.
		select {
		case read, ok := <-h.rpc.incoming:
			if err := h.handleTurnRead(ctx, turn, &state, read, ok); err != nil {
				return err
			}
			// A continuous stream of deltas must also give steering and its
			// timeout a chance to run. Preserve priority for server requests.
			if turn.steering == nil || state.completed || state.active != nil || len(state.pending) != 0 {
				continue
			}
		default:
		}
		select {
		case <-h.rpc.process.Done():
			return h.rpc.exitFailure()
		default:
		}
		switch {
		case state.active == nil && len(state.pending) != 0 && !state.deniedCancel:
			job, invalid := state.nextJob()
			if invalid != nil {
				return h.rpc.rejectRequest(ctx, invalid.message, errors.New("Codex server request target could not be verified"))
			}
			jobs <- job
		case state.answer != nil && state.steer.write == nil:
			job, answer := state.active, *state.answer
			if answer.err != nil {
				return answer.err
			}
			if job.verify != nil && !job.verify() {
				return h.rpc.rejectRequest(ctx, job.message, errors.New("Codex server request target changed before the response"))
			}
			if err := workError(ctx); err != nil {
				return err
			}
			if len(state.events) != 0 {
				if err := flushEvents(); err != nil {
					return err
				}
				// The peer may have withdrawn a request while Emit was blocked.
				continue
			}
			state.answer = nil
			if results, ok := answer.value.([]driver.TaskResult); ok {
				answer.value, state.remaining = results[0], results[1:]
			}
			if result, ok := answer.value.(driver.TaskResult); ok {
				reply := job.taskResponse(result, h.promptLanguage)
				answer.value = reply
				if page := result.Recall; page != nil && page.Received != nil && reply.Success && len(reply.Content) == 1 && reply.Content[0].Text == page.JSON {
					turn.items[job.identity.item].recall = result.Recall.Receipt(ctx, job.task.Deadline, func() error {
						if state.active == job {
							return h.requireWrittenReply(ctx, &state, runtimeProtocolFailure(result.Recall.ReceiptError(), "receipt"))
						}
						return nil
					})
				}
			}
			if decision, ok := answer.value.(map[string]string); ok && decision["decision"] == "cancel" {
				state.deniedCancel = true
			}
			state.write, err = h.rpc.beginSend(ctx, rpcResult{job.message.ID, answer.value}, true)
			if err != nil {
				return fmt.Errorf("Codex server response write failed: %w", err)
			}
		}
		var steerReady <-chan struct{}
		if turn.steering != nil && state.steer.item == nil && state.steer.write == nil && state.active == nil && len(state.pending) == 0 && !state.deniedCancel {
			steerReady = turn.steering.Ready
		}
		select {
		case <-steerReady:
			if err := state.steer.start(ctx, h.rpc, turn); err != nil {
				return err
			}
		case writeErr := <-state.steer.written():
			if err := state.steer.finishWrite(writeErr); err != nil {
				return err
			}
		case <-state.steer.timeout:
			if state.steer.write != nil && !state.steer.write.done.Load() {
				return errors.New("Codex steering write timed out")
			}
			if err := state.steer.end(); err != nil {
				return err
			}
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-h.rpc.configFallback:
			return errConfigFallback
		case <-h.rpc.process.Done():
			return h.rpc.exitFailure()
		case <-h.rpc.draining:
			return errors.New("Codex transport is closing")
		case read, ok := <-h.rpc.incoming:
			if err := h.handleTurnRead(ctx, turn, &state, read, ok); err != nil {
				return err
			}
		case answer := <-answers:
			state.answer = &answer
		case err := <-state.written():
			if err := state.finishWrite(err); err != nil {
				return err
			}
		}
	}
}

func (h *Handle) handleTurnRead(ctx context.Context, turn *turnProjection, state *turnInteractions, read rpcRead, ok bool) error {
	message, err := h.rpc.received(read, ok)
	if err != nil {
		return err
	}
	return h.handleTurnMessage(ctx, turn, state, message)
}

// Dynamic tool framing violations already fail as protocol errors. Other
// interactions keep their original turn failure and attach the same evidence.
func interactionIssue(dynamic bool, reason string, cause error) error {
	if dynamic {
		return runtimeProtocolFailure(cause, reason)
	}
	return driver.RuntimeIssue{Reason: reason, Cause: cause}
}

func (h *Handle) handleTurnMessage(ctx context.Context, turn *turnProjection, state *turnInteractions, message rpcMessage) error {
	if err := workError(ctx); err != nil {
		return err
	}
	if message.Method == "" && state.steer.item != nil && string(message.ID) == state.steer.id {
		return state.steer.response(turn.turnID, message)
	}
	if message.serverRequest() {
		key, _ := parseRPCID(message.ID) // validated by the transport
		if id, seen := state.seen[key]; seen {
			reason := interactionIssue(message.Method == taskCall, "request_duplicate", errors.New("Codex repeated a server request ID"))
			// A ready write can still be withdrawn. Once sending starts, its
			// outcome may be unknown and the ID must never get a second reply.
			if id == nil || (state.active != nil && state.active.key == key && state.write != nil &&
				!state.write.state.CompareAndSwap(writeReady, writeWithdrawn)) {
				return h.rpc.sealTurn(ctx, reason)
			}
			return h.rpc.rejectReply(ctx, rpcMessage{ID: id, Error: invalidServerRequest}, reason)
		}
		count := len(state.pending)
		if state.active != nil {
			count++
		}
		if state.completed || count == maxQueuedMessages || state.bytes+message.size() > maxQueuedBytes {
			return h.rpc.rejectRequest(ctx, message, errors.New("Codex sent a server request outside its active queue"))
		}
		job, err := h.interaction(turn, message, key, state.tasks)
		if err != nil {
			return h.rpc.rejectRequest(ctx, message, err)
		}
		if job.verify != nil && !job.verify() {
			return h.rpc.rejectRequest(ctx, message, errors.New("Codex approval target could not be verified"))
		}
		if job.identity != (requestIdentity{}) {
			if state.callbacks[job.identity] {
				reason := interactionIssue(message.Method == taskCall, "request_duplicate", errors.New("Codex repeated an interaction callback"))
				return h.rpc.rejectRequest(ctx, message, reason)
			}
			state.callbacks[job.identity] = true
		}
		state.seen[key] = message.ID
		job.requestBytes = message.size()
		state.bytes += job.requestBytes
		state.pending = append(state.pending, job)
		return nil
	}
	if message.Method == requestResolved {
		return h.observeResolution(ctx, state, message)
	}
	if h.resumeTurn != "" && unexpectedTurn(message, turn.threadID, turn.turnID) {
		h.active.Store(nil)
		if historyChanged(message.Method) {
			// Delivery is already committed. The interrupted turn will skip
			// the final history check, so invalidate the resume point here.
			return driver.HandoffHistoryUnverified
		}
		return errors.New("Codex thread changed during a delivered handoff")
	}
	done, err := turn.project(message)
	if done {
		h.active.Store(nil)
		if errors.Is(err, ErrInterrupted) {
			// Latch the backend cause before draining replies or reclaiming the process.
			return h.rpc.sealTurn(ctx, err)
		}
	}
	if state.eventOverflow {
		return errors.New("Codex protocol: projected notifications exceeded the interaction buffer limit")
	}
	if done || message.Method == "item/completed" {
		// A peer can observe a frame before the reader selects its result.
		if writeErr := state.pollWrite(); writeErr != nil {
			return writeErr
		}
	}
	if !done {
		if err == nil && message.Method == "item/completed" {
			return h.checkTaskCompletion(ctx, state)
		}
		return err
	}
	if state.write != nil {
		reason := interactionIssue(state.active.message.Method == taskCall, "receipt",
			errors.New("Codex completed the turn before its server response was written"))
		if err := h.requireWrittenReply(ctx, state, reason); err != nil {
			return err
		}
	}
	if state.active != nil || len(state.pending) != 0 {
		dynamic := state.active != nil && state.active.message.Method == taskCall ||
			slices.ContainsFunc(state.pending, func(job serverInteraction) bool { return job.message.Method == taskCall })
		return h.rpc.sealTurn(ctx, interactionIssue(dynamic, "receipt",
			errors.New("Codex completed the turn with an unresolved server request")))
	}
	state.completed, state.terminalErr = true, err
	return nil
}

func (h *Handle) checkTaskCompletion(ctx context.Context, state *turnInteractions) error {
	completed := func(job serverInteraction) bool { return job.message.Method == taskCall && !job.verify() }
	err := runtimeProtocolFailure(errors.New("Codex completed a dynamic tool item before its task response was written"), "tool_completion")
	if state.active != nil && completed(*state.active) {
		if state.write == nil {
			return h.rpc.sealTurn(ctx, err)
		}
		if err := h.requireWrittenReply(ctx, state, err); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(state.pending, completed) {
		return h.rpc.sealTurn(ctx, err)
	}
	return nil
}

func (h *Handle) observeResolution(ctx context.Context, state *turnInteractions, message rpcMessage) error {
	resolved := readRPCObject(message.Params, "threadId", "requestId")
	thread := resolved.text("threadId")
	if !ValidThreadID(thread) {
		return runtimeProtocolFailure(errors.New("invalid Codex server request resolution"), "receipt")
	}
	if thread != h.ref {
		return nil
	}
	key, ok := parseRPCID(resolved["requestId"])
	if !ok {
		return runtimeProtocolFailure(errors.New("invalid Codex server request resolution ID"), "receipt")
	}
	if err := state.pollWrite(); err != nil {
		return err
	}
	withdrawn := driver.RuntimeIssue{Reason: "request_withdrawn", Cause: errors.New("Codex withdrew a pending server request")}
	if state.active != nil && state.active.key == key {
		if state.write == nil {
			return h.rpc.sealTurn(ctx, withdrawn)
		}
		return h.requireWrittenReply(ctx, state, withdrawn)
	}
	for i, job := range state.pending {
		if job.key == key {
			if state.deniedCancel && job.message.Method != taskCall {
				state.bytes -= job.requestBytes
				state.pending = append(state.pending[:i], state.pending[i+1:]...)
				state.seen[key] = nil
				return nil
			}
			return h.rpc.sealTurn(ctx, withdrawn)
		}
	}
	return nil
}
