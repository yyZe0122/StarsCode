package claude

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxProtocolLine = 1 << 20
	maxVersionBytes = 512
	teardownWait    = 3 * time.Second
)

var (
	errProcessExit = providerapi.WithFailure(errors.New("unexpected exit or EOF from Claude Code"), providerapi.OfficialFailure(ID, "process_exit"))
	errClosing     = errors.New("Claude Code session is closing")
)

func launchCommand(launch agentenv.Launch, args ...string) *exec.Cmd {
	cmd := exec.Command(launch.Path, args...)
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	return cmd
}

func startManaged(cmd *exec.Cmd) (*proctree.InteractiveProcess, <-chan bool, error) {
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return nil, nil, providerapi.WithFailure(errors.New("could not start managed Claude Code process"), providerapi.OfficialFailure(ID, "process_start"))
	}
	// A restricted CLI can refuse bypass before the first JSON frame.
	// Only the refusal bit may escape stderr, which can contain secrets.
	refused := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(io.LimitReader(p.Stderr, 8<<10))
		blocked := false
		for scanner.Scan() {
			if bypassRefused(scanner.Text()) {
				blocked = true
				break
			}
		}
		refused <- blocked
		_, _ = io.Copy(io.Discard, p.Stderr)
	}()
	return p, refused, nil
}

func matchesVersion(expected string, reported any) bool {
	return reported == expected && agentenv.CompatibleVersion(ID, expected)
}

func probeVersion(ctx context.Context, launch agentenv.Launch) (err error) {
	if err := workError(ctx); err != nil {
		return err
	}
	p, _, err := startManaged(launchCommand(launch, "--version"))
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := failureCleanup(ctx)
		defer cancel()
		err = errors.Join(err, reclaimError("Claude Code version probe", p.ShutdownContext(cleanup)))
	}()

	type output struct {
		data []byte
		err  error
	}
	out := make(chan output, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(p.Stdout, maxVersionBytes+1))
		out <- output{data, err}
		if len(data) > maxVersionBytes {
			_, _ = io.Copy(io.Discard, p.Stdout)
		}
	}()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case got := <-out:
		if got.err != nil || len(got.data) > maxVersionBytes {
			return providerapi.WithFailure(errors.New("invalid or oversized version output"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		}
		if state, err := p.WaitContext(ctx); err != nil {
			if cause := workError(ctx); cause != nil {
				return cause
			}
			f := providerapi.OfficialFailure(ID, "process_exit")
			if state != nil {
				f.ExitCode = new(int32(state.ExitCode()))
			}
			return providerapi.WithFailure(errors.New("version probe exited unsuccessfully"), f)
		}
		version := string(got.data)
		if line, ok := strings.CutSuffix(version, "\n"); ok {
			version = strings.TrimSuffix(line, "\r")
		}
		if !matchesVersion(launch.ClaudeVersion, strings.TrimSuffix(version, " (Claude Code)")) {
			return providerapi.WithFailure(errors.New("unexpected Claude version"), providerapi.OfficialFailure(ID, "version_mismatch"))
		}
		return workError(ctx)
	}
}

type queuedTurnFrame struct {
	frame streamFrame
	bytes int
}

type Handle struct {
	use            agentenv.InstallationUse
	promptLanguage promptlang.Language
	ref            string
	model          string
	account        agentenv.Account
	effortPermit   *agentenv.EffortPermit
	priorCost      providerapi.Cost
	usageSnapshot  UsageSnapshot
	workspace      string
	permissionMode string
	hostTools      driver.HostTools
	workflowStar   bool
	// Frozen on the workflow's first launch, even if this process is new.
	retainedWorkflowTools bool

	taskApprovalRequired map[string]bool
	initTools            atomic.Pointer[reportedTools]
	rules                driver.RuleBundle
	resuming             bool
	process              *proctree.InteractiveProcess
	work                 context.Context
	stopping             chan struct{}
	stopOnce             sync.Once
	stopWork             func() bool
	ran                  atomic.Bool
	userStarted          atomic.Bool
	userComplete         atomic.Bool
	handoffReady         atomic.Bool
	receiving            atomic.Bool
	turnUser             atomic.Pointer[userFrame]
	turnDone             chan struct{}
	interruptedUsage     *providerapi.Usage
	turnMu               sync.Mutex
	turnQueue            []queuedTurnFrame
	turnQueueBytes       int
	turnQueueRequests    int
	turnReady            chan struct{}
	writeSlot            chan struct{}
	partialResponse      atomic.Bool
	stdoutDone           chan struct{}
	streamFailed         chan struct{}
	streamErr            error // published by closing streamFailed
	reclaimed            atomic.Pointer[proctree.Termination]
}

var _ driver.Handle = (*Handle)(nil)

func newHandle(work context.Context, process *proctree.InteractiveProcess, ref string) *Handle {
	h := &Handle{
		ref: ref, process: process, work: work, stopping: make(chan struct{}),
		turnDone: make(chan struct{}), turnReady: make(chan struct{}, 1), writeSlot: make(chan struct{}, 1),
		stdoutDone: make(chan struct{}), streamFailed: make(chan struct{}),
	}
	// An already canceled work context can start the callback before AfterFunc returns.
	watchReady := make(chan struct{})
	h.stopWork = context.AfterFunc(work, func() {
		<-watchReady
		cleanup, cancel := failureCleanup(work)
		defer cancel()
		if h.ran.Load() {
			// RunTurn forwards binding cancellation and gives interrupt the first write.
			select {
			case <-h.turnDone:
			case <-h.stopping:
			case <-cleanup.Done():
			}
		}
		_ = h.shutdown(cleanup)
	})
	close(watchReady)
	return h
}

func (h *Handle) Ref() string { return h.ref }

// InterruptedUsage returns any usage reported by the interrupting result after RunTurn returns.
func (h *Handle) InterruptedUsage() *providerapi.Usage { return h.interruptedUsage }

func (h *Handle) Close(ctx context.Context) error {
	defer h.use.Release()
	if ctx == nil {
		ctx = context.Background()
	}
	err := h.shutdown(ctx)
	select {
	case <-h.streamFailed:
		return errors.Join(err, h.streamErr)
	default:
		return err
	}
}

func (h *Handle) shutdown(cleanup context.Context) error {
	// Keep Claude's three-second limit and any earlier live upstream cutoff.
	upstream := proctree.WithTeardownContextSource(context.Background(), func() context.Context { return cleanup })
	bounded, cancel := proctree.TeardownContext(upstream, time.Now().Add(teardownWait))
	defer cancel()
	defer h.stopWork()
	h.stopOnce.Do(func() { close(h.stopping) })
	// The managed process owns the single cleanup worker and keeps the earliest cutoff.
	result := h.process.ShutdownContext(bounded)
	if result.Err == nil {
		// Pipe closure can be observed before the reader finishes its last frame.
		select {
		case <-h.stdoutDone:
		case <-bounded.Done():
		}
	}
	h.reclaimed.Store(&result)
	return reclaimError("Claude Code session", result)
}

// ReclaimScope reports the result once the managed shutdown has returned.
func (h *Handle) ReclaimScope() string {
	if result := h.reclaimed.Load(); result != nil {
		return result.Scope
	}
	return proctree.Unconfirmed
}

func (h *Handle) readStdout(binding chan<- streamFrame, bound <-chan struct{}) {
	defer close(h.stdoutDone)
	r := bufio.NewReaderSize(h.process.Stdout, maxProtocolLine)
	controlIDs := make(map[string]bool)
	mcpIDs := make(map[[sha256.Size]byte]bool)
	fallbacks := make(map[string]bool)
	var turnStarted bool
read:
	for {
		line, readErr := r.ReadSlice('\n')
		// Decoding and dispatch may straddle delivery. A frame received
		// before the input was written cannot become fresh while it waits.
		userComplete := h.userComplete.Load()
		receivedAt := time.Now()
		handoffReady := h.handoffReady.Load()
		user := h.turnUser.Load()
		if readErr == bufio.ErrBufferFull && user != nil {
			switch {
			case user.ClientComposed || h.resuming && !turnStarted:
				line, readErr = driver.ReadHandoffLine(r, line)
			case len(user.images) != 0:
				line, readErr = user.readImageLine(r, line)
			}
		}
		frame, err := h.decodeFrame(line, readErr)
		if err != nil {
			if err != io.EOF {
				h.failStream(err)
			}
			break
		}
		size := len(line)
		verifiedEcho := false
		if size > maxProtocolLine || user != nil && len(user.images) != 0 && frame.Type == "user" && frame.IsReplay && frame.UUID == user.UUID {
			if h.resuming && !turnStarted && frame.UUID != user.UUID && frame.rootOf(h.ref) && ValidSessionID(frame.UUID) {
				if _, ok := frame.replay(size); ok {
					continue // A prior text or image message cannot open the gate.
				}
			}
			if !frame.rootOf(h.ref) || !user.ClientComposed && len(user.images) == 0 || !frame.replays(user, size) {
				h.failStream(providerapi.WithFailure(errReplay, providerapi.OfficialFailure(ID, "protocol_invalid")))
				break
			}
			if !userComplete || turnStarted {
				continue // An early echo or a duplicate cannot start this turn.
			}
			verifiedEcho = true
		}
		if err := h.observePolicy(frame); err != nil {
			h.failStream(err)
			break
		}
		if consumed, err := h.consumeNotice(frame, line, user); err != nil {
			h.failStream(err)
			break
		} else if consumed {
			continue
		}
		if frame.Type == "control_request" {
			request, key, err := h.decodeMCP(frame)
			if err != nil || controlIDs[frame.RequestID] {
				h.failStream(errControlRequest)
				break
			}
			controlIDs[frame.RequestID] = true
			if key != "" {
				id := sha256.Sum256([]byte(key))
				if mcpIDs[id] {
					h.failStream(errControlRequest)
					break
				}
				mcpIDs[id] = true
			}
			if request != nil {
				frame.mcp, frame.Request = request, nil
			}
			frame.taskPolicyReady = h.initTools.Load() != nil
			frame.handoffReady = handoffReady
			frame.receivedAt, frame.bytes = receivedAt, len(line)
		}
		select {
		case binding <- frame:
			continue
		case <-bound:
		case <-h.stopping:
			continue
		}
		fresh := user != nil && !h.resuming && !user.ClientComposed && userComplete
		switch frame.Type {
		case "control_request", "control_cancel_request":
			if frame.Type == "control_cancel_request" && user != nil &&
				(!frame.belongsToUser(user.UUID) || (frame.UserUUID != "" && frame.UserUUID != user.UUID)) {
				continue
			}
			if frame.mcp != nil && user != nil && !frame.belongsToUser(user.UUID) {
				h.failStream(errControlRequest)
				break read
			}
			if !turnStarted && !fresh {
				if frame.Type == "control_cancel_request" {
					continue
				}
				if frame.mcp == nil {
					h.failStream(errControlRequest)
					break read
				}
				ctx, cancel := context.WithTimeout(h.work, startupWait)
				err := h.replyBeforeTurn(ctx, frame)
				cancel()
				if err != nil {
					h.failStream(err)
					break read
				}
				continue
			}
		case "rate_limit_event":
			// Like a fallback, a quota update cannot establish a new turn.
			if !turnStarted && !fresh || frame.IsReplay || !frame.rootOf(h.ref) ||
				!frame.belongsToUser(user.UUID) || frame.UserUUID != "" && frame.UserUUID != user.UUID {
				continue
			}
		case "system":
			if !frame.rootOf(h.ref) {
				continue
			}
			switch frame.Subtype {
			case "init":
				if !turnStarted {
					continue
				}
			case "model_refusal_fallback":
				// Like fresh output, a notice may precede a late echo. Never
				// let a notice open the replay gate for resume or handoff.
				if !turnStarted && !fresh ||
					frame.IsReplay || !ValidSessionID(frame.UUID) || !frame.belongsToUser(user.UUID) ||
					frame.UserUUID != "" && frame.UserUUID != user.UUID {
					continue
				}
				scope := fallbackScope(line)
				if scope == "" || fallbacks[scope] {
					continue
				}
				fallbacks[scope] = true
				frame = streamFrame{Type: "system", fallbackScope: scope}
			default:
				continue
			}
		case "stream_event", "assistant", "result", "user":
			if frame.Type == "result" && !h.resuming && !userComplete && frame.rootOf(h.ref) && !frame.IsReplay {
				h.failStream(errUnexpectedFrame)
				break read
			}
			if user == nil || !frame.rootOf(h.ref) || !frame.belongsToUser(user.UUID) ||
				(frame.IsReplay && (frame.Type != "user" || user.ClientComposed && turnStarted)) {
				continue
			}
			if !turnStarted {
				switch {
				case verifiedEcho || userComplete && frame.replays(user, size):
					turnStarted = true
					if user.ClientComposed || len(user.images) != 0 {
						frame = streamFrame{Type: "user", UUID: user.UUID, IsReplay: true}
						size = len(user.UUID) + len(frame.Type) + 1
					}
				case fresh && frame.Type != "user":
					// Fresh sessions can stream ahead of their replay.
					turnStarted = true
				case user.ClientComposed && frame.Type != "user":
					h.failStream(errUnexpectedFrame)
					break read
				default:
					continue
				}
			} else if frame.IsReplay {
				continue
			}
		default:
			h.failStream(errUnexpectedFrame)
			break read
		}
		if err := h.enqueueTurnFrame(frame, size); err != nil {
			h.failStream(err)
			break read
		}
		if frame.Type == "result" {
			break
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

func (h *Handle) failStream(err error) {
	signal := driver.Cancellation{At: time.Now(), Cause: err}
	receiving := h.receiving.Load()
	h.streamErr = signal
	close(h.streamFailed)
	if !h.isStopping() && !receiving {
		cleanup, cancel := failureCleanupAt(h.work, signal.At)
		go func() {
			defer cancel()
			_ = h.shutdown(cleanup)
		}()
	}
}

func (h *Handle) decodeFrame(line []byte, err error) (frame streamFrame, _ error) {
	switch {
	case errors.Is(err, bufio.ErrBufferFull):
		return frame, providerapi.WithFailure(errors.New("Claude Code stdout line exceeds 1 MiB"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	case err != nil && h.isStopping():
		return frame, io.EOF
	case errors.Is(err, io.EOF) && len(line) == 0:
		return frame, errProcessExit
	case errors.Is(err, io.EOF):
		return frame, providerapi.WithFailure(errors.New("truncated Claude Code stdout frame"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	case err != nil:
		return frame, errors.New("could not read Claude Code stdout")
	case !utf8.Valid(line) || frame.decode(line) != nil || frame.Type == "":
		// A type mismatch in optional notice metadata (e.g. uuid) is
		// ignorable. Invalid JSON or UTF-8 never populates the envelope.
		if frame.Type == "system" && frame.Subtype == "model_refusal_fallback" || frame.Type == "rate_limit_event" {
			return streamFrame{Type: frame.Type, Subtype: frame.Subtype}, nil
		}
		return frame, providerapi.WithFailure(errors.New("invalid Claude Code stdout frame"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	default:
		return frame, nil
	}
}

func encodeFrame(message any) ([]byte, error) {
	limit := maxProtocolLine
	if user, ok := message.(*userFrame); ok && user.ClientComposed {
		limit = driver.MaxHandoffLineBytes
	}
	line, err := json.Marshal(message)
	if err != nil || len(line)+1 > limit {
		return nil, errors.New("invalid or oversized Claude Code input frame")
	}
	return line, nil
}

func (h *Handle) send(ctx context.Context, message any, startTurn bool) error {
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	line, err := encodeFrame(message)
	if err != nil {
		return err
	}
	return h.sendLine(ctx, line, startTurn)
}

func (h *Handle) sendLine(ctx context.Context, line []byte, startTurn bool) error {
	select {
	case h.writeSlot <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-h.streamFailed:
		return h.streamErr
	case <-h.stopping:
		return h.checkLive(ctx)
	}
	finished := make(chan error, 1)
	go func() {
		err := h.writeFrame(ctx, line, startTurn)
		<-h.writeSlot
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			if cause := h.checkLive(ctx); cause != nil {
				return cause
			}
		}
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-h.streamFailed:
		return h.streamErr
	case <-h.stopping:
		return h.checkLive(ctx)
	}
}

func (h *Handle) writeFrame(ctx context.Context, line []byte, startTurn bool) error {
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	if !startTurn {
		return h.writeStdin(append(line, '\n'))
	}
	h.userStarted.Store(true)
	if err := h.writeStdin(line); err != nil {
		return err
	}
	if err := h.checkLive(ctx); err != nil {
		return err
	}
	// Mark the body delivered before the peer can receive the newline.
	h.userComplete.Store(true)
	return h.writeStdin([]byte{'\n'})
}

func (h *Handle) writeStdin(line []byte) error {
	if n, err := h.process.Stdin.Write(line); err != nil || n != len(line) {
		return errors.New("could not write Claude Code stdin")
	}
	return nil
}

func (h *Handle) next(ctx context.Context, frames <-chan streamFrame) (streamFrame, error) {
	if err := h.checkLive(ctx); err != nil {
		return streamFrame{}, err
	}
	select {
	case frame := <-frames:
		return frame, nil
	case <-ctx.Done():
		return streamFrame{}, context.Cause(ctx)
	case <-h.streamFailed:
		return streamFrame{}, h.streamErr
	case <-h.process.Done():
		return streamFrame{}, h.streamFailureOr(errProcessExit)
	}
}

func (h *Handle) enqueueTurnFrame(frame streamFrame, size int) error {
	select {
	case <-h.turnDone:
		return nil
	case <-h.stopping:
		return nil
	default:
	}
	if size <= 0 {
		size = 1
	}
	h.turnMu.Lock()
	if h.turnQueueBytes+size > maxBufferedOutput {
		h.turnMu.Unlock()
		return errors.New("Claude Code output exceeded the interaction buffer limit")
	}
	if frame.Type == "control_request" {
		if h.turnQueueRequests == maxPendingRequests {
			h.turnMu.Unlock()
			return errPendingRequestLimit
		}
		h.turnQueueRequests++
	}
	h.turnQueue = append(h.turnQueue, queuedTurnFrame{frame: frame, bytes: size})
	h.turnQueueBytes += size
	h.turnMu.Unlock()
	select {
	case h.turnReady <- struct{}{}:
	default:
	}
	return nil
}

func (h *Handle) dequeueTurnFrame() (streamFrame, bool) {
	h.turnMu.Lock()
	if len(h.turnQueue) == 0 {
		h.turnMu.Unlock()
		return streamFrame{}, false
	}
	item := h.turnQueue[0]
	h.turnQueue[0] = queuedTurnFrame{}
	h.turnQueue = h.turnQueue[1:]
	h.turnQueueBytes -= item.bytes
	if item.frame.Type == "control_request" {
		h.turnQueueRequests--
	}
	more := len(h.turnQueue) != 0
	if !more {
		h.turnQueue = nil
	}
	h.turnMu.Unlock()
	if more {
		select {
		case h.turnReady <- struct{}{}:
		default:
		}
	}
	return item.frame, true
}

func (h *Handle) nextTurn(ctx context.Context) (streamFrame, error) {
	for {
		if err := workError(ctx); err != nil {
			return streamFrame{}, err
		}
		// The reader publishes EOF after delivering the last frame. Root exit can
		// race with the last result still being read from the managed pipe.
		if frame, ok := h.dequeueTurnFrame(); ok {
			return frame, nil
		}
		select {
		case <-h.turnReady:
		case <-ctx.Done():
			return streamFrame{}, context.Cause(ctx)
		case <-h.streamFailed:
			return streamFrame{}, h.streamErr
		case <-h.stopping:
			return streamFrame{}, h.checkLive(ctx)
		case <-h.process.Done():
			wait, cancel := context.WithTimeout(ctx, pipeSettleWait)
			defer cancel()
			for {
				if frame, ok := h.dequeueTurnFrame(); ok {
					return frame, workError(ctx)
				}
				select {
				case <-h.turnReady:
				case <-h.streamFailed:
					return streamFrame{}, h.streamErr
				case <-wait.Done():
					if err := workError(ctx); err != nil {
						return streamFrame{}, err
					}
					return streamFrame{}, errProcessExit
				}
			}
		}
	}
}

func (h *Handle) checkLive(ctx context.Context) error {
	if err := workError(ctx); err != nil {
		return err
	}
	select {
	case <-h.stopping:
		return h.streamFailureOr(errClosing)
	case <-h.process.Done():
		return h.streamFailureOr(errProcessExit)
	default:
		return h.streamFailureOr(nil)
	}
}

// The reader publishes its cause and timestamp before initiating shutdown.
// Recheck after observing a close or exit so it cannot hide that failure.
func (h *Handle) streamFailureOr(fallback error) error {
	select {
	case <-h.streamFailed:
		return h.streamErr
	default:
		return fallback
	}
}

func (h *Handle) isStopping() bool {
	select {
	case <-h.stopping:
		return true
	default:
		return false
	}
}

func workError(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func failureCleanup(ctx context.Context) (context.Context, context.CancelFunc) {
	return failureCleanupAt(ctx, time.Now())
}

func failureCleanupAt(ctx context.Context, trigger time.Time) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(trigger) {
		trigger = deadline
	}
	var signal driver.Cancellation
	if errors.As(context.Cause(ctx), &signal) && !signal.At.IsZero() && signal.At.Before(trigger) {
		trigger = signal.At
	}
	return proctree.TeardownContext(ctx, trigger.Add(teardownWait))
}

func reclaimError(process string, result proctree.Termination) error {
	if result.Err == nil {
		return nil
	}
	return &proctree.CleanupError{Process: process, Result: result}
}
