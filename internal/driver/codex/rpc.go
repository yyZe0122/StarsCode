package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxRPCLine        = 1 << 20
	replyWait         = 75 * time.Millisecond
	turnTeardownGrace = 3 * time.Second
)

type rpcMessage struct {
	receivedAt time.Time
	ID         json.RawMessage `json:"id,omitempty"`
	Method     string          `json:"method,omitempty"`
	Params     json.RawMessage `json:"params,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      json.RawMessage `json:"error,omitempty"`
}

type rpcRequest struct {
	ID       int64  `json:"id,omitempty"`
	Method   string `json:"method"`
	Params   any    `json:"params,omitempty"`
	dispatch func() error
}

type rpcRead struct {
	message rpcMessage
	err     error
}

const (
	writeReady = iota
	writeSending
	writeWithdrawn
)

type pipeWrite struct {
	state     atomic.Uint32
	delimiter atomic.Bool
	done      atomic.Bool
	result    chan error
}

// Use a typed key to compare IDs but retain the original JSON in the reply.
type rpcID struct {
	integer int64
	text    string
	quoted  bool
}

func parseRPCID(raw json.RawMessage) (rpcID, bool) {
	var key rpcID
	if len(raw) == 0 || string(raw) == "null" {
		return key, false
	}
	if raw[0] == '"' {
		key.quoted = true
		err := json.Unmarshal(raw, &key.text)
		return key, err == nil && driver.ValidJSONUnicode(raw)
	}
	err := json.Unmarshal(raw, &key.integer)
	return key, err == nil
}

func (m rpcMessage) serverRequest() bool { return m.Method != "" && m.ID != nil }

var errAppServerExit = providerapi.WithFailure(errors.New("unexpected EOF or exit from Codex app-server"), providerapi.OfficialFailure(ID, "process_exit"))

type transport struct {
	policy          threadPolicy
	effortPermit    *agentenv.EffortPermit
	rateLimits      AccountRateLimits
	routing         bool
	discovery       bool
	process         *proctree.InteractiveProcess
	incoming        chan rpcRead
	writeSlot       chan struct{}
	nextID          atomic.Int64
	handoff         atomic.Pointer[turnStartParams]
	draining        chan struct{}
	drainOnce       sync.Once
	reapOnce        sync.Once
	reaped          proctree.Termination
	stdoutEnd       chan struct{}
	stderrEnd       chan struct{}
	configFallback  chan struct{}
	fallbackOnce    sync.Once
	stdoutErr       error                     // published by stdoutEnd
	stderrErr       error                     // published by stderrEnd
	failTurn        func(driver.Cancellation) // owned by the RPC reader during RunTurn
	exitAt          atomic.Pointer[time.Time]
	stopExitCleanup atomic.Pointer[context.CancelFunc]
}

func openTransport(cmd *exec.Cmd, launch agentenv.Launch) (*transport, error) {
	process, err := proctree.StartInteractive(cmd)
	if err != nil {
		return nil, providerapi.WithFailure(errors.New("could not start managed Codex app-server"), providerapi.OfficialFailure(ID, "process_start"))
	}
	t := &transport{
		routing: launch.CodexRoute, discovery: launch.CodexDiscovery && !launch.CodexRoute,
		process: process, incoming: make(chan rpcRead, 1), writeSlot: make(chan struct{}, 1),
		draining: make(chan struct{}), stdoutEnd: make(chan struct{}), stderrEnd: make(chan struct{}),
		configFallback: make(chan struct{}),
	}
	go t.readStdout()
	go func() {
		defer close(t.stderrEnd)
		if _, err := io.Copy(&fallbackDetector{signal: t.noteFallback}, process.Stderr); err != nil {
			t.stderrErr = errors.New("read Codex stderr: pipe error")
		}
	}()
	return t, nil
}

func (t *transport) exitTime() time.Time {
	now := time.Now()
	t.exitAt.CompareAndSwap(nil, &now)
	return *t.exitAt.Load()
}

func (t *transport) exitFailure() error {
	return driver.Cancellation{At: t.exitTime(), Cause: errAppServerExit}
}

func (t *transport) bindTurnCleanup(ctx context.Context) {
	// The process may begin reclaiming its descendants as soon as its root
	// exits. Use the same cutoff the turn reader will report to Core. Work
	// cancellation is handled by the turn reader so interrupt comes first.
	passive := context.WithoutCancel(ctx)
	t.process.ShutdownOnCancel(proctree.WithTeardownContextSource(passive, func() context.Context {
		cleanup, stop := proctree.TeardownContext(ctx, t.exitTime().Add(turnTeardownGrace))
		t.stopExitCleanup.Store(&stop)
		return cleanup
	}))
}

func (t *transport) readStdout() {
	defer close(t.stdoutEnd)
	defer close(t.incoming)
	r := bufio.NewReaderSize(t.process.Stdout, maxRPCLine)
	remaining := 4 * maxRPCLine
	drain := func() {
		if _, err := io.Copy(io.Discard, r); err != nil {
			t.stdoutErr = errors.New("drain Codex stdout: pipe error")
		}
	}
	for {
		select {
		case <-t.draining:
			drain()
			return
		default:
		}
		line, err := r.ReadSlice('\n')
		receivedAt := time.Now()
		start := t.handoff.Load()
		if err == bufio.ErrBufferFull && start != nil {
			line, err = driver.ReadHandoffLine(r, line)
		}
		var read rpcRead
		if t.routing {
			remaining -= len(line)
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			read.err = providerapi.WithFailure(errors.New("Codex protocol line exceeds 1 MiB"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		case err == io.EOF && len(line) == 0:
			t.exitTime()
			return
		case err == io.EOF:
			read.err = providerapi.WithFailure(errors.New("truncated Codex protocol line at EOF"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		case err != nil:
			t.stdoutErr = errors.New("read Codex stdout: pipe error")
			read.err = t.stdoutErr
		case t.routing && remaining < 0:
			read.err = errRoute
		case !read.message.decode(line, t.discovery || t.routing):
			read.err = providerapi.WithFailure(errors.New("invalid Codex RPC message"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		case start != nil && (len(line) > maxRPCLine || read.message.Method == "item/started" || read.message.Method == "item/completed"):
			// Only a verified echo can exceed the ordinary limit, even for
			// notifications we would otherwise discard. Compact small item
			// echoes too so two of them cannot crowd out early replies.
			if !start.compactEcho(&read.message, len(line)) && len(line) > maxRPCLine {
				read.err = providerapi.WithFailure(errors.New("Codex protocol line exceeds 1 MiB"), providerapi.OfficialFailure(ID, "protocol_invalid"))
			}
		case read.message.Method == "configWarning" && !read.message.serverRequest():
			read.err = configWarning(read.message.Params)
			if read.err == nil {
				continue
			}
			if read.err == errConfigFallback {
				t.noteFallback()
			}
		}
		if read.err != nil {
			read.message = rpcMessage{}
		} else if read.message.serverRequest() {
			read.message.receivedAt = receivedAt
		}
		select {
		case t.incoming <- read:
		case <-t.draining:
			drain()
			return
		}
		if read.err != nil {
			if err == nil || errors.Is(err, bufio.ErrBufferFull) {
				drain()
			}
			return
		}
	}
}

// Decode only this object. In particular, arguments belong to the tool's
// parser, where a duplicate field is a correctable tool error.
type rpcObject map[string]json.RawMessage

func readRPCObject(raw []byte, known ...string) rpcObject {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(rpcObject)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF || fields.hasAlias(known...) {
		return nil
	}
	return fields
}

func (o rpcObject) hasAlias(known ...string) bool {
	for key := range o {
		for _, name := range known {
			if key != name && strings.EqualFold(key, name) {
				return true
			}
		}
	}
	return false
}

func (o rpcObject) text(key string) string {
	var value string
	if json.Unmarshal(o[key], &value) != nil || !driver.ValidJSONUnicode(o[key]) {
		return ""
	}
	return value
}

func (o rpcObject) absentOrNull(key string) bool {
	return o[key] == nil || string(o[key]) == "null"
}

func (o rpcObject) optional(key string, dst any) bool {
	return o.absentOrNull(key) || driver.ValidJSONUnicode(o[key]) && json.Unmarshal(o[key], dst) == nil
}

func (m *rpcMessage) decode(line []byte, checkAll bool) bool {
	if !utf8.Valid(line) {
		return false
	}
	fields := readRPCObject(line, "id", "method", "params", "result", "error")
	*m = rpcMessage{ID: fields["id"], Method: fields.text("method"), Params: fields["params"], Result: fields["result"], Error: fields["error"]}
	if fields["method"] != nil && m.Method == "" || !m.valid() {
		return false
	}
	if checkAll || len(line) <= maxRPCLine && (m.Method == "configWarning" || m.Method == "") {
		// Configuration and binding responses also require unique nested keys.
		// Large handoff echoes follow their own size checks.
		var fields providerconfig.Fields
		if fields.UnmarshalJSON(line) != nil {
			return false
		}
	}
	return true
}

func (m rpcMessage) valid() bool {
	if m.ID != nil {
		if _, ok := parseRPCID(m.ID); !ok {
			return false
		}
	}
	if m.Method != "" {
		return m.Result == nil && m.Error == nil && (m.Method != taskCall || m.ID != nil)
	}
	return m.ID != nil && (m.Result == nil) != (m.Error == nil)
}

func (t *transport) send(ctx context.Context, message any, try bool) error {
	write, err := t.beginSend(ctx, message, try)
	if err != nil {
		return err
	}
	fallback := t.configFallback
	if req, ok := message.(rpcRequest); ok && req.Method == "turn/interrupt" {
		fallback = nil
	}
	select {
	case err := <-write.result:
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-fallback:
		return errConfigFallback
	case <-t.process.Done():
		return t.exitFailure()
	case <-t.draining:
		return errors.New("Codex transport is closing")
	}
}

func workError(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return driver.Cancellation{At: deadline, Cause: context.DeadlineExceeded}
	}
	return nil
}

func (t *transport) checkWrite(ctx context.Context, method string) error {
	if err := workError(ctx); err != nil {
		return err
	}
	if method != "turn/interrupt" {
		select {
		case <-t.configFallback:
			return errConfigFallback
		default:
		}
	}
	select {
	case <-t.process.Done():
		return t.exitFailure()
	case <-t.draining:
		return errors.New("Codex transport is closing")
	default:
		return nil
	}
}

func (t *transport) beginSend(ctx context.Context, message any, try bool) (*pipeWrite, error) {
	line, err := json.Marshal(message)
	if err != nil {
		return nil, errors.New("encode Codex RPC message")
	}
	limit := maxRPCLine
	req, request := message.(rpcRequest)
	if request && req.Method == "turn/start" {
		if start, ok := req.Params.(turnStartParams); ok && start.handoff {
			limit = driver.MaxHandoffLineBytes
			start.requestID = strconv.FormatInt(req.ID, 10)
			t.handoff.Store(&start)
		}
	}
	if len(line)+1 > limit {
		return nil, fmt.Errorf("Codex request exceeds the %d MiB protocol line limit", limit>>20)
	}
	if try {
		select {
		case t.writeSlot <- struct{}{}:
		default:
			return nil, errors.New("Codex stdin has a write in progress")
		}
	} else {
		select {
		case t.writeSlot <- struct{}{}:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-t.draining:
			return nil, errors.New("Codex transport is closing")
		}
	}
	// Commit a turn synchronously while owning the pipe. The caller can
	// stop waiting for the write, but must not race a late dispatch receipt.
	if req.dispatch != nil {
		if err = t.checkWrite(ctx, req.Method); err == nil {
			err = req.dispatch()
		}
		if err != nil {
			<-t.writeSlot
			return nil, err
		}
	}
	write := &pipeWrite{result: make(chan error, 1)}
	_, response := message.(rpcResult)
	go func() {
		// Recheck cancellation and fallback while the receipt committed.
		err := t.checkWrite(ctx, req.Method)
		if err == nil {
			if !write.state.CompareAndSwap(writeReady, writeSending) {
				err = errors.New("Codex server response was withdrawn before writing")
			} else {
				err = t.writeLine(write, line, response)
			}
		}
		write.done.Store(true)
		<-t.writeSlot
		write.result <- err
	}()
	return write, nil
}

func (t *transport) writeLine(write *pipeWrite, line []byte, response bool) error {
	if response {
		// The peer can only acknowledge the frame after reading its newline.
		// Mark that phase separately from a potentially blocked response body.
		if n, err := t.process.Stdin.Write(line); err != nil || n != len(line) {
			return errors.New("write Codex stdin: pipe error")
		}
		write.delimiter.Store(true)
		line = []byte{'\n'}
	} else {
		line = append(line, '\n')
	}
	if n, err := t.process.Stdin.Write(line); err != nil || n != len(line) {
		return errors.New("write Codex stdin: pipe error")
	}
	return nil
}

func (t *transport) next(ctx context.Context) (rpcMessage, error) {
	if err := workError(ctx); err != nil {
		return rpcMessage{}, err
	}
	select {
	case read, ok := <-t.incoming:
		return t.received(read, ok)
	default:
	}
	select {
	case <-ctx.Done():
		return rpcMessage{}, context.Cause(ctx)
	case <-t.configFallback:
		return rpcMessage{}, errConfigFallback
	case <-t.draining:
		return rpcMessage{}, errors.New("Codex transport is closing")
	case <-t.process.Done():
		return rpcMessage{}, t.exitFailure()
	case read, ok := <-t.incoming:
		return t.received(read, ok)
	}
}

func (t *transport) received(read rpcRead, ok bool) (rpcMessage, error) {
	select {
	case <-t.configFallback:
		return rpcMessage{}, errConfigFallback
	default:
	}
	if !ok {
		return rpcMessage{}, t.exitFailure()
	}
	if read.err == nil && !read.message.serverRequest() {
		switch read.message.Method {
		case "account/updated":
			if t.effortPermit != nil && !routeBackground(read.message, t.policy.id) {
				t.effortPermit.Current(agentenv.Account{State: "changed"})
			}
		case "thread/settings/updated":
			if t.policy.id != "" {
				read.err = t.policy.checkUpdate(read.message.Params)
			}
		case rateLimitsUpdated:
			t.observeRateLimits(read.message.Params)
		}
	}
	return read.message, read.err
}

func (t *transport) checkEffort() error {
	if !t.effortPermit.Current(agentenv.Account{}) {
		return driver.InvalidSelection
	}
	return nil
}

func (t *transport) call(ctx context.Context, method string, params any, onNotification func(rpcMessage) error, onRequest func(rpcMessage) error) (json.RawMessage, error) {
	return t.callRequest(ctx, rpcRequest{Method: method, Params: params}, onNotification, onRequest)
}

func (t *transport) callRequest(ctx context.Context, req rpcRequest, onNotification func(rpcMessage) error, onRequest func(rpcMessage) error) (json.RawMessage, error) {
	req.ID = t.nextID.Add(1)
	method := req.Method
	if err := t.send(ctx, req, false); err != nil {
		return nil, fmt.Errorf("Codex %s: %w", method, err)
	}
	want := strconv.FormatInt(req.ID, 10)
	for {
		message, err := t.next(ctx)
		if err != nil {
			return nil, fmt.Errorf("Codex %s: %w", method, err)
		}
		if message.serverRequest() {
			if t.routing {
				return nil, errRoute
			}
			if onRequest == nil {
				return nil, fmt.Errorf("Codex %s: %w", method, t.rejectRequest(ctx, message, nil))
			}
			if err := onRequest(message); err != nil {
				return nil, err
			}
			continue
		}
		if message.Method != "" {
			if t.routing && onNotification == nil && !routeBackground(message, t.policy.id) {
				return nil, errRoute
			}
			if onNotification != nil {
				if err := onNotification(message); err != nil {
					return nil, err
				}
			}
			continue
		}
		if string(message.ID) == want {
			if message.Error != nil {
				var fields providerconfig.Fields
				if fields.UnmarshalJSON(message.Error) != nil {
					return nil, providerapi.WithFailure(errors.New("invalid Codex RPC error"), providerapi.OfficialFailure(ID, "protocol_invalid"))
				}
				f := providerapi.OfficialFailure(ID, "rpc_rejected")
				cause := fmt.Errorf("Codex rejected %s", method)
				if (method == "thread/start" || method == "thread/resume" || method == "thread/turns/list" || method == "turn/start") && permissionRefusal(message.Error) {
					cause, f = driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "rpc_permission")
				}
				if number, ok := fields["code"].(json.Number); ok {
					if code, err := number.Int64(); err == nil && int64(int32(code)) == code {
						f.RPCCode = new(int32(code))
					}
				}
				return nil, providerapi.WithFailure(cause, f)
			}
			return message.Result, nil
		}
		if method == "thread/turns/list" {
			return nil, providerapi.WithFailure(errors.New("Codex returned an unrelated thread/turns/list response"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		}
		if t.routing {
			return nil, errRoute
		}
	}
}

// A managed-policy refusal can precede the binding response. Never
// propagate the server message, which can include local configuration.
func permissionRefusal(raw json.RawMessage) bool {
	var rejected struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &rejected) != nil {
		return false
	}
	for _, field := range []string{"approval_policy", "approvals_reviewer", "sandbox_mode", "permission_profile"} {
		if strings.Contains(rejected.Message, field) {
			return true
		}
	}
	return false
}

func (t *transport) sealTurn(ctx context.Context, reason error) error {
	var signal driver.Cancellation
	if !errors.As(reason, &signal) {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		signal = driver.Cancellation{At: time.Now(), Cause: reason}
		reason = signal
	}
	if t.failTurn != nil && context.Cause(ctx) == nil {
		t.failTurn(signal)
	}
	return reason
}

var invalidServerRequest = json.RawMessage(`{"code":-32602,"message":"Invalid server request"}`)

func protocolFailure(reason error) error {
	return runtimeProtocolFailure(reason, "")
}

func runtimeProtocolFailure(cause error, reason string) error {
	f := providerapi.OfficialFailure(ID, "protocol_invalid")
	f.RuntimeReason = reason
	return providerapi.WithFailure(cause, f)
}

func (t *transport) rejectRequest(ctx context.Context, message rpcMessage, reason error) error {
	reply := rpcMessage{ID: message.ID, Error: invalidServerRequest}
	var defaultReason error
	switch message.Method {
	case commandApproval:
		fields := readRPCObject(message.Params, "availableDecisions")
		var params commandRequest
		if json.Unmarshal(fields["availableDecisions"], &params.Decisions) == nil && params.allows("decline") {
			reply.Result = json.RawMessage(`{"decision":"decline"}`)
		}
		defaultReason = errors.New("Codex sent an invalid command approval request")
	case fileApproval:
		reply.Result = json.RawMessage(`{"decision":"decline"}`)
		defaultReason = errors.New("Codex sent an invalid file approval request")
	case mcpApproval:
		reply.Result = declineMCPElicitation
		defaultReason = errMCPApproval
	case userInput:
		defaultReason = errors.New("Codex sent an invalid user input request")
	case taskCall:
		if reason == nil || errors.Is(reason, errUnsupportedRequest) {
			reply.Error = json.RawMessage(`{"code":-32601,"message":"Unsupported server request"}`)
		}
		defaultReason = errUnsupportedRequest
	case permissionApproval:
		reply.Result = emptyPermissionGrant
		defaultReason = errors.New("Codex requested additional permissions outside a confirmed turn")
	default:
		reply.Error = json.RawMessage(`{"code":-32601,"message":"Unsupported server request"}`)
		defaultReason = errUnsupportedRequest
	}
	if reply.Result != nil {
		reply.Error = nil
	}
	if reason == nil {
		reason = defaultReason
	} else if _, annotated := errors.AsType[driver.RuntimeIssue](reason); !annotated {
		switch message.Method {
		case commandApproval, fileApproval, mcpApproval, permissionApproval:
			reason = driver.RuntimeIssue{Reason: "approval", Cause: reason}
		}
	}
	if message.Method == taskCall && providerapi.FailureOf(reason) == nil {
		reason = protocolFailure(reason)
	}
	return t.rejectReply(ctx, reply, reason)
}

func (t *transport) rejectReply(ctx context.Context, reply rpcMessage, reason error) error {
	at := time.Now()
	var write context.Context
	var cancel context.CancelFunc
	if t.failTurn != nil {
		// Fix the failure before the peer can observe the reply. The reply
		// uses the cleanup context because marking failure cancels work.
		reason = t.sealTurn(ctx, driver.Cancellation{At: at, Cause: reason})
		write, cancel = proctree.TeardownContext(ctx, at.Add(replyWait))
	} else {
		write, cancel = context.WithDeadline(ctx, at.Add(replyWait))
	}
	defer cancel()
	return errors.Join(reason, t.send(write, reply, false))
}

func (t *transport) shutdown(cleanup context.Context) proctree.Termination {
	t.drainOnce.Do(func() { close(t.draining) })
	result := t.process.ShutdownContext(cleanup)
	t.reapOnce.Do(func() {
		if stop := t.stopExitCleanup.Load(); stop != nil {
			defer (*stop)()
		}
		t.reaped = result
		if errors.Is(result.Err, context.DeadlineExceeded) {
			return
		}
		// The process reports pipe closure. Also collect any error noticed
		// by each reader as it completes that last read.
		for _, end := range []<-chan struct{}{t.stdoutEnd, t.stderrEnd} {
			select {
			case <-end:
			case <-cleanup.Done():
				t.reaped.Err = errors.Join(result.Err, fmt.Errorf("finish Codex output drainage: %w", context.Cause(cleanup)))
				return
			}
		}
		// A canceled sender can return while its system write is unwinding.
		select {
		case t.writeSlot <- struct{}{}:
			<-t.writeSlot
		case <-cleanup.Done():
			t.reaped.Err = errors.Join(result.Err, fmt.Errorf("finish Codex stdin write: %w", context.Cause(cleanup)))
			return
		}
		t.reaped.Err = errors.Join(result.Err, t.stdoutErr, t.stderrErr)
	})
	return t.reaped
}
