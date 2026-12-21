package acp

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type mcpPeer struct {
	t *testing.T
	net.Conn
	reader *bufio.Reader
}

func (p mcpPeer) send(method string, id any, params wireObject) {
	p.t.Helper()
	frame := wireObject{"jsonrpc": rpcVersion, "method": method, "params": params}
	if id != nil {
		frame["id"] = id
	}
	if _, err := p.Write(append(asJSON(frame), '\n')); err != nil {
		p.t.Fatal(err)
	}
}

func (p mcpPeer) task(id any, args wireObject) {
	p.t.Helper()
	p.send("tools/call", id, wireObject{"name": "task", "arguments": args})
}

func (p mcpPeer) independent(id any, prompt string) {
	p.t.Helper()
	p.task(id, wireObject{"prompt": prompt, "independent": true})
}

func (p mcpPeer) withdraw(id any) {
	p.t.Helper()
	p.send("notifications/cancelled", nil, wireObject{"requestId": id})
}

func (p mcpPeer) receive(id any, rejected bool) json.RawMessage {
	p.t.Helper()
	line, err := p.reader.ReadBytes('\n')
	var msg wireMessage
	if err != nil || json.Unmarshal(line, &msg) != nil || msg.JSONRPC != rpcVersion || string(msg.ID) != string(asJSON(id)) ||
		(msg.Error != nil) != rejected || (msg.Result != nil) == rejected || strings.Contains(string(line), wireSecret) {
		p.t.Fatalf("reply for %v, rejected=%v: got ID %s, error %s, read error %v", id, rejected, msg.ID, msg.Error, err)
	}
	return msg.Result
}

func (p mcpPeer) result(id any, code string) map[string]string {
	p.t.Helper()
	var out struct {
		IsError bool
		Content []struct{ Type, Text string }
	}
	var data map[string]string
	if json.Unmarshal(p.receive(id, false), &out) != nil || out.IsError != (code != "") || len(out.Content) != 1 || out.Content[0].Type != "text" ||
		json.Unmarshal([]byte(out.Content[0].Text), &data) != nil || data["error"] != code {
		p.t.Fatalf("unexpected tool result for %v (want %q): %+v", id, code, out)
	}
	return data
}

func (p mcpPeer) ping(id any) {
	p.t.Helper()
	p.send("ping", id, wireObject{})
	p.receive(id, false)
}

func newMCPPeer(t *testing.T, conn net.Conn) mcpPeer {
	t.Helper()
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	p := mcpPeer{t, conn, bufio.NewReader(conn)}
	p.send("initialize", "init", wireObject{"protocolVersion": "2025-11-25"})
	p.receive("init", false)
	p.send("notifications/initialized", nil, wireObject{})
	return p
}

func mcpFixture(t *testing.T, steps ...permissionStep) (fixture, *Handle, mcpPeer) {
	t.Helper()
	return mcpFixtureWithBatch(t, false, steps...)
}

func mcpFixtureWithBatch(t *testing.T, batch bool, steps ...permissionStep) (fixture, *Handle, mcpPeer) {
	t.Helper()
	steps = append(steps, permissionStep{Gate: "finish", Action: "end_turn"})
	f := approvalScript(t, false, func(fixture) []permissionStep { return steps })
	writeJSON(t, filepath.Join(f.configDir, providerconfig.Filename), wireObject{
		"model": "work/" + testModel, "provider": wireObject{"work": wireObject{
			"driver": ID, "executable": fixtureBinary, "acp_profile": "local-command", "auth_mode": "local",
		}},
	})
	snapshot, err := providerconfig.LoadSnapshot(f.configDir)
	if err != nil {
		t.Fatal(err)
	}
	f.instance, err = snapshot.OfficialInstance(ID, "work")
	if err != nil {
		t.Fatal(err)
	}
	spec := f.spec("")
	spec.Selection.Permission |= driver.Task
	spec.TaskRegistered, spec.ListModelsRegistered = true, true
	spec.TaskBatchRegistered = batch
	h := bindTestTurn(t, f.backend(), spec)
	var params sessionParams
	for _, event := range f.events(t) {
		if event.Kind == "recv" && event.Message.Method == "session/new" {
			if err := json.Unmarshal(event.Message.Params, &params); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(params.MCPServers) != 1 || params.MCPServers[0].Name != "starscode" {
		t.Fatal("expected one task relay")
	}
	server := params.MCPServers[0]
	conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+server.Args[1], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hex.DecodeString(server.Env[0].Value)
	if err != nil || !authenticateRelay(conn, key, "relay", "host") {
		conn.Close()
		t.Fatal("relay authentication failed")
	}
	return f, h, newMCPPeer(t, conn)
}

func runMCP(t *testing.T, ctx context.Context, h *Handle, opts driver.TurnOptions) <-chan turnResult {
	t.Helper()
	opts.Tasks.Parent = driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: "tree", Seq: 7}
	if opts.Tasks.ListModels == nil {
		opts.Tasks.ListModels = func(context.Context, driver.ListModelsArguments) (string, error) {
			return `{"models":"ok"}`, nil
		}
	}
	done := runAsync(h, ctx, turnInput, opts)
	if opts.Handoff == nil {
		waitMCPOpen(t, h)
	}
	return done
}

func waitMCPOpen(t *testing.T, h *Handle) {
	t.Helper()
	waitUntil(t, "authenticated prompt window", func() bool {
		h.bridge.mu.Lock()
		defer h.bridge.mu.Unlock()
		return !h.bridge.openAt.IsZero()
	})
}

func finishMCP(t *testing.T, f fixture, h *Handle, done <-chan turnResult) string {
	t.Helper()
	f.releasePermissionGate(t, "finish")
	result := waitForResult(t, done)
	if result.err != nil {
		t.Fatal(result.err)
	}
	requireTreeClose(t, h)
	return result.text
}

func mcpPrompts(items []driver.TaskWork) []string {
	var out []string
	for _, item := range items {
		out = append(out, item.Prompt)
	}
	return out
}

func TestMCPFIFOAndPerRequestWithdrawal(t *testing.T) {
	f, h, p := mcpFixture(t)
	dispatch := make(chan []driver.TaskWork, 8)
	release := make(chan struct{}, 8)
	var cancelled atomic.Int32
	done := runMCP(t, t.Context(), h, driver.TurnOptions{Tasks: driver.TaskHooks{
		Cancel: func(driver.Cancellation) { cancelled.Add(1) },
		Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
			dispatch <- items
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
			results := make([]driver.TaskResult, len(items))
			for i, item := range items {
				results[i].Text = item.Prompt
				if item.Prompt == "denied" {
					results[i] = driver.TaskResult{Err: driver.PermissionUnsupported}
				}
			}
			return results, nil
		},
	}})
	check := func(want ...string) []driver.TaskWork {
		t.Helper()
		items := waitForResult(t, dispatch)
		if got := mcpPrompts(items); !reflect.DeepEqual(got, want) {
			t.Fatalf("dispatched %q, want %q", got, want)
		}
		return items
	}
	sent := time.Now()
	p.independent(71, "first")
	first := check("first")
	if first[0].Deadline.Before(sent.Add(driver.TaskToolTimeout)) || first[0].Deadline.After(time.Now().Add(driver.TaskToolTimeout)) {
		t.Fatal("incorrect default task deadline")
	}
	p.independent("71", "sibling")
	p.independent(72, "denied")
	p.independent(73, "drop queued")
	p.withdraw(73)
	p.withdraw(71)
	p.ping("before-resume")
	waitForResult(t, first[0].Withdraw.Done())
	release <- struct{}{}
	second := check("sibling", "denied")
	if second[0].Withdraw.Err() != nil || !second[1].IndependentNew() {
		t.Fatal("numeric RPC cancellation also withdrew string ID")
	}
	p.independent(74, "late")
	p.task(75, wireObject{"prompt": "serial"})
	p.independent(76, "after serial")
	p.task(77, wireObject{"prompt": "resume", "task_id": "child", "independent": true})
	p.independent(78, "before invalid")
	p.task(79, wireObject{"prompt": "bad", "independent": "true"})
	p.independent(80, "after invalid")
	p.send("tools/call", 81, wireObject{"name": "list_models"})
	p.independent(82, "after models")
	p.send("tools/call", 83, wireObject{"name": "generate_image", "arguments": wireObject{"prompt": wireSecret}})
	p.independent(84, "after forbidden")
	p.ping("queued")
	release <- struct{}{}
	if p.result("71", "")["result"] != "sibling" {
		t.Fatal("missing sibling result")
	}
	p.result(72, string(driver.PermissionUnsupported))
	for i, prompt := range []string{"late", "serial", "after serial", "resume", "before invalid", "after invalid", "after models", "after forbidden"} {
		items := check(prompt)
		if prompt == "resume" && (items[0].IndependentNew() || items[0].Spec.TaskID != "child") {
			t.Fatal("resume became a new task")
		}
		release <- struct{}{}
		id := []int{74, 75, 76, 77, 78, 80, 82, 84}[i]
		if p.result(id, "")["result"] != prompt {
			t.Fatalf("wrong result for %d", id)
		}
		switch id {
		case 78, 82:
			p.receive(id+1, true)
		case 80:
			if p.result(81, "")["models"] != "ok" {
				t.Fatal("model page missing")
			}
		}
	}
	if finishMCP(t, f, h, done) != "" || len(dispatch) != 0 || cancelled.Load() != 0 {
		t.Fatal("unexpected parent cancellation, output, or repeated dispatch")
	}
}

func TestMCPAdmissionAndHandoff(t *testing.T) {
	f, h, p := mcpFixture(t, permissionStep{Gate: "proof"}, permissionStep{Frames: []json.RawMessage{assistantOutput("seen")}})
	p.send("tools/list", 1, wireObject{})
	var list struct {
		Tools []struct {
			Name        string
			InputSchema json.RawMessage
		}
	}
	if json.Unmarshal(p.receive(1, false), &list) != nil || len(list.Tools) != 2 || list.Tools[0].Name != "task" || list.Tools[1].Name != "list_models" ||
		!strings.Contains(string(list.Tools[0].InputSchema), `"independent"`) {
		t.Fatal("unexpected MCP registration or task schema")
	}
	p.independent(2, "before prompt")
	p.receive(2, true)
	history, err := driver.NewHandoff("history")
	if err != nil {
		t.Fatal(err)
	}
	receipt := make(chan struct{})
	release := make(chan struct{}, 1)
	defer func() { close(release) }()
	var count atomic.Int32
	done := runMCP(t, t.Context(), h, driver.TurnOptions{
		Handoff: &history, HandoffApplied: func(digest string) error {
			if digest != history.SHA256() {
				return errors.New("wrong digest")
			}
			close(receipt)
			<-release
			return nil
		},
		Tasks: driver.TaskHooks{Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
			count.Add(1)
			return []driver.TaskResult{{Text: work[0].Prompt}}, nil
		}},
	})
	f.waitEvent(t, "recv", "session/prompt")
	p.independent(3, "no proof")
	p.receive(3, true)
	f.releasePermissionGate(t, "proof")
	waitForResult(t, receipt)
	p.independent(4, "uncommitted")
	p.receive(4, true)
	release <- struct{}{}
	waitMCPOpen(t, h)
	p.batchTasks(6)
	p.receive(6, true)
	p.independent(5, "confirmed")
	if p.result(5, "")["result"] != "confirmed" || count.Load() != 1 || finishMCP(t, f, h, done) != "seen" {
		t.Fatal("MCP crossed the handoff boundary")
	}
}

func TestMCPBatchStopsAtApprovalOrForm(t *testing.T) {
	for _, form := range []bool{false, true} {
		name := "permission"
		tool := wireObject{"toolCallId": "tool", "title": "read project file", "kind": "read"}
		update := wireUpdate(opaqueRef, wireObject{"sessionUpdate": "tool_call", "toolCallId": "tool", "title": "read project file", "kind": "read", "status": "in_progress"})
		request := wirePermission(21, opaqueRef, tool, wireOptions())
		if form {
			name = "form"
			request = asJSON(wireObject{"jsonrpc": rpcVersion, "id": 21, "method": elicitationMethod, "params": wireObject{
				"sessionId": opaqueRef, "mode": "form", "message": "Fill in.", "requestedSchema": wireObject{"properties": wireObject{"size": wireObject{"type": "integer"}}},
			}})
		}
		t.Run(name, func(t *testing.T) {
			f, h, p := mcpFixture(t, permissionStep{Gate: "interaction"}, permissionStep{Frames: []json.RawMessage{update, request}, Read: 1, Signal: "answered"})
			entered, answer := make(chan struct{}), make(chan struct{}, 1)
			release := make(chan struct{}, 1)
			dispatch := make(chan []string, 4)
			stop := func(ctx context.Context) {
				close(entered)
				select {
				case <-ctx.Done():
				case <-answer:
				}
			}
			done := runMCP(t, t.Context(), h, driver.TurnOptions{
				Approve: func(ctx context.Context, _ driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					stop(ctx)
					return driver.Allow, nil
				},
				Ask: func(ctx context.Context, _ driver.Question) (string, error) {
					stop(ctx)
					return "/cancel", nil
				},
				Tasks: driver.TaskHooks{Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
					dispatch <- mcpPrompts(items)
					if items[0].Prompt == "block" {
						select {
						case <-ctx.Done():
						case <-release:
						}
					}
					return make([]driver.TaskResult, len(items)), nil
				}},
			})
			p.independent(20, "block")
			waitForResult(t, dispatch)
			p.independent(21, "before")
			p.ping("pending")
			f.releasePermissionGate(t, "interaction")
			waitUntil(t, "ACP interaction seen", func() bool {
				h.bridge.mu.Lock()
				defer h.bridge.mu.Unlock()
				return h.bridge.group > 0
			})
			release <- struct{}{}
			p.result(20, "")
			waitForResult(t, entered)
			p.independent(22, "after")
			p.independent(23, "remove")
			p.withdraw(23)
			p.ping("waiting")
			if len(dispatch) != 0 {
				t.Fatal("dispatched during a pending interaction")
			}
			answer <- struct{}{}
			f.waitEvent(t, "answered", "")
			for id, want := range []string{"before", "after"} {
				if got := waitForResult(t, dispatch); !reflect.DeepEqual(got, []string{want}) {
					t.Fatalf("crossed %s: %v", name, got)
				}
				p.result(id+21, "")
			}
			finishMCP(t, f, h, done)
		})
	}
}

func TestMCPQueueLimitsIncludeActive(t *testing.T) {
	f, h, p := mcpFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	done := runMCP(t, t.Context(), h, driver.TurnOptions{Tasks: driver.TaskHooks{Dispatch: func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
		close(started)
		select {
		case <-ctx.Done():
		case <-release:
		}
		return []driver.TaskResult{{Text: "ok"}}, nil
	}}})
	p.independent(1, "running")
	waitForResult(t, started)
	for i := 2; i <= maxMCPCalls; i++ {
		p.independent(i, "pending")
	}
	p.independent(300, "overflow")
	p.receive(300, true)
	p.ping("count full")
	for i := 2; i <= maxMCPCalls; i++ {
		p.withdraw(i)
	}
	large := strings.Repeat("x", maxProtocolLine-512)
	p.independent(301, large)
	p.independent(302, large)
	p.independent(303, strings.Repeat("y", 1024))
	p.receive(303, true)
	p.ping("size full")
	p.withdraw(301)
	p.withdraw(302)
	p.ping("empty")
	h.bridge.mu.Lock()
	calls, size, running := len(h.bridge.queue), h.bridge.bytes, h.bridge.running
	h.bridge.mu.Unlock()
	if calls != 1 || running != 1 || size <= 0 || size > 512 {
		t.Fatalf("running %d, queue %d, bytes %d", running, calls, size)
	}
	close(release)
	p.result(1, "")
	finishMCP(t, f, h, done)
}

func TestMCPDeadlineIncludesQueueSlotAndOutput(t *testing.T) {
	for _, short := range []int{0, 1} {
		t.Run([]string{"short first", "short last"}[short], func(t *testing.T) {
			f, h, p := mcpFixture(t, permissionStep{Frames: []json.RawMessage{assistantOutput("before")}})
			entered := make(chan string, 2)
			release := make(chan struct{}, 2)
			defer close(release)
			dispatch := make(chan []driver.TaskWork, 2)
			resume := make(chan struct{}, 1)
			done := runMCP(t, t.Context(), h, driver.TurnOptions{
				Emit: func(event driver.Event) { entered <- event.Text; <-release },
				Tasks: driver.TaskHooks{ToolTimeout: 5 * time.Second, Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
					dispatch <- items
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-resume:
					}
					results := make([]driver.TaskResult, len(items))
					for i, item := range items {
						results[i].Node.TaskID = item.Prompt
						results[i].Text = "completed"
					}
					return results, nil
				}},
			})
			if waitForResult(t, entered) != "before" {
				t.Fatal("pre-dispatch event missing")
			}
			at := time.Now()
			p.independent(31, "A")
			p.independent(32, "B")
			p.independent(33, "expired")
			p.ping("queued")
			// A single turn has one override. Vary its absolute receipts here to
			// exercise both deadline orders without sleeping through a tool TTL.
			b := h.bridge
			b.mu.Lock()
			first := b.queue[0].task.Deadline
			cutoff := time.Now().Add(300 * time.Millisecond)
			b.queue[short].task.Deadline = cutoff
			b.queue[2].task.Deadline = at
			b.mu.Unlock()
			if len(dispatch) != 0 || first.Before(at.Add(5*time.Second)) || first.After(time.Now().Add(5*time.Second)) {
				t.Fatal("incorrect receipt deadline or dispatch before Emit drained")
			}
			release <- struct{}{}
			items := waitForResult(t, dispatch)
			if !reflect.DeepEqual(mcpPrompts(items), []string{"A", "B"}) || !items[short].Deadline.Equal(cutoff) {
				t.Fatal("expired request dispatched or receipt deadline restarted")
			}
			update, ok := decodeMessage(assistantOutput("after"))
			if !ok {
				t.Fatal("invalid update")
			}
			update.window = h.transport.promptWindow.Load()
			h.transport.incoming <- update
			if len(entered) != 0 {
				t.Fatal("published before parent resumed")
			}
			if short == 1 {
				<-time.After(time.Until(cutoff))
			}
			resume <- struct{}{}
			if waitForResult(t, entered) != "after" {
				t.Fatal("staged event missing")
			}
			p.ping("waiting for emit")
			<-time.After(max(0, time.Until(cutoff)))
			release <- struct{}{}
			for i, id := range []string{"A", "B"} {
				code, want := "", "completed"
				if i == short {
					code, want = "deadline_exceeded", ""
				}
				got := p.result(i+31, code)
				if got["task_id"] != id || got["result"] != want {
					t.Fatalf("receipt for %s: %v", id, got)
				}
			}
			p.result(33, "deadline_exceeded")
			if finishMCP(t, f, h, done) != "beforeafter" {
				t.Fatal("output repeated or lost")
			}
		})
	}
}

func TestMCPTaskFailureAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"reacquire", errMCPDispatch}, {"count", errMCPDispatch}, {"duplicate", errInvalidFrame},
		{"eof", ErrInterrupted}, {"cancel", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, h, p := mcpFixture(t, permissionStep{Read: 1, Action: "cancelled"})
			ctx, stop := context.WithCancelCause(t.Context())
			defer stop(nil)
			started, fail, settled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var cancels atomic.Int32
			done := runMCP(t, ctx, h, driver.TurnOptions{Tasks: driver.TaskHooks{
				Cancel: func(driver.Cancellation) { cancels.Add(1) },
				Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
					close(started)
					defer close(settled)
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-fail:
					}
					if tc.name == "reacquire" {
						return []driver.TaskResult{{Text: wireSecret}}, errors.New(wireSecret)
					}
					return nil, nil
				},
			}})
			p.independent(71, "started")
			waitForResult(t, started)
			p.independent("71", "queued")
			p.ping("ready")
			at := time.Now().Add(-time.Second)
			switch tc.name {
			case "duplicate":
				p.independent(71, "again")
			case "eof":
				p.Close()
			case "cancel":
				stop(driver.Cancellation{At: at, Cause: context.Canceled})
			default:
				close(fail)
			}
			result := waitForResult(t, done)
			if !errors.Is(result.err, tc.want) || strings.Contains(result.err.Error(), wireSecret) || result.text != "" {
				t.Fatalf("result: %+v, want %v", result, tc.want)
			}
			if (tc.name == "cancel" || tc.name == "eof") && errors.Is(result.err, errMCPDispatch) {
				t.Fatal("expected dispatch cancellation became a parent resume failure")
			}
			if tc.name == "cancel" {
				requireCancellation(t, result.err, at)
				if cancels.Load() != 0 || time.Since(at) > teardownWait+350*time.Millisecond {
					t.Fatal("duplicated or extended parent cancellation")
				}
			} else if cancels.Load() != 1 {
				t.Fatalf("parent cancellations: %d", cancels.Load())
			}
			select {
			case <-settled:
			default:
				t.Fatal("host worker outlived cancellation")
			}
			if line, _ := p.reader.ReadBytes('\n'); len(line) != 0 {
				t.Fatal("unexpected task reply after failure")
			}
			requireTreeClose(t, h)
			f.requests(t, "initialize", "session/new", "session/prompt", "session/cancel")
		})
	}
}

type heldMCPWrite struct {
	net.Conn
	write func([]byte) (int, error)
}

func (w heldMCPWrite) Write(data []byte) (int, error) { return w.write(data) }

func TestMCPFinalWriteReceipt(t *testing.T) {
	for _, mode := range []string{"acknowledged", "short", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			f, h, p := mcpFixture(t)
			started, release := make(chan struct{}), make(chan struct{}, 1)
			defer close(release)
			var writes atomic.Int32
			b := h.bridge
			b.writeMu.Lock()
			conn := b.conn
			b.conn = heldMCPWrite{conn, func(data []byte) (int, error) {
				writes.Add(1)
				if mode == "short" {
					data = data[:len(data)/2]
				}
				n, err := conn.Write(data)
				close(started)
				<-release
				if mode == "unknown" {
					err = errors.New(wireSecret)
				}
				return n, err
			}}
			b.writeMu.Unlock()
			done := runMCP(t, t.Context(), h, driver.TurnOptions{Tasks: driver.TaskHooks{
				Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
					return []driver.TaskResult{{Text: "done"}}, nil
				},
			}})
			p.independent(71, "task")
			waitForResult(t, started)
			if mode != "short" {
				p.result(71, "")
			}
			f.releasePermissionGate(t, "finish")
			waitUntil(t, "end_turn while final write is pending", func() bool {
				b.mu.Lock()
				defer b.mu.Unlock()
				return b.openAt.IsZero() && b.running == 1 && b.bytes > 0 && b.writing
			})
			select {
			case <-done:
				t.Fatal("returned before knowing write outcome")
			default:
			}
			release <- struct{}{}
			got := waitForResult(t, done)
			if mode == "acknowledged" {
				if got.err != nil {
					t.Fatal(got.err)
				}
			} else if !errors.Is(got.err, errMCPWrite) || strings.Contains(got.err.Error(), wireSecret) {
				t.Fatalf("indeterminate delivery reported as %+v", got)
			}
			if writes.Load() != 1 {
				t.Fatal("retried uncertain result")
			}
			requireTreeClose(t, h)
		})
	}
}

func TestMCPWithdrawActiveSibling(t *testing.T) {
	f, h, p := mcpFixture(t, permissionStep{Frames: []json.RawMessage{assistantOutput("hold")}})
	entered, release := make(chan struct{}), make(chan struct{}, 1)
	defer close(release)
	working := make(chan []driver.TaskWork, 1)
	var cancels atomic.Int32
	done := runMCP(t, t.Context(), h, driver.TurnOptions{
		Emit: func(driver.Event) { close(entered); <-release },
		Tasks: driver.TaskHooks{
			Cancel: func(driver.Cancellation) { cancels.Add(1) },
			Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
				working <- items
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-items[0].Withdraw.Done():
				}
				return []driver.TaskResult{{Text: wireSecret}, {Text: "kept"}}, nil
			},
		},
	})
	waitForResult(t, entered)
	p.independent(71, "active")
	p.independent("71", "sibling")
	p.ping("queued")
	release <- struct{}{}
	work := waitForResult(t, working)
	if len(work) != 2 {
		t.Fatal("expected one two-item dispatch")
	}
	p.withdraw(71)
	p.withdraw(71)
	if p.result("71", "")["result"] != "kept" || work[1].Withdraw.Err() != nil {
		t.Fatal("sibling lost")
	}
	p.ping("after")
	if finishMCP(t, f, h, done) != "hold" || cancels.Load() != 0 {
		t.Fatal("withdrawal cancelled the whole parent")
	}
}

func TestMCPRejectsAmbiguousFramesAndPrivateRegistration(t *testing.T) {
	for name, line := range map[string]string{
		"line limit":    strings.Repeat(" ", maxProtocolLine),
		"duplicate key": `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"task","arguments":{"prompt":"x","independent":true,"independent":false}}}` + "\n",
		"bad ID":        `{"jsonrpc":"2.0","id":"\ud800","method":"tools/call","params":{"name":"task","arguments":{"prompt":"x"}}}` + "\n",
		"private key":   `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"task","arguments":{"prompt":"private\u002dvalue"}}}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			server, client := net.Pipe()
			b := &taskBridge{ctx: t.Context(), tools: driver.HostTools{TaskRegistered: true}, key: new(atomic.Pointer[string]), wake: make(chan struct{}, 1)}
			b.key.Store(new("private-value"))
			b.open(0)
			go func() { defer server.Close(); b.serve(server) }()
			p := newMCPPeer(t, client)
			if _, err := p.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			waitForResult(t, b.wake)
			if !errors.Is(b.seal(), errInvalidFrame) || len(b.queue) != 0 {
				t.Fatal("unsafe request reached the host queue")
			}
		})
	}
}

func TestMCPHostScope(t *testing.T) {
	tools := driver.HostTools{TaskRegistered: true}
	hooks := HostHooks(driver.TaskHooks{
		Parent:   driver.ParentRef{TreeID: "t", TaskID: "t", RunID: "r", Seq: 1},
		Lookup:   func(string) (driver.Selection, bool) { return driver.Selection{}, true },
		Admit:    func(context.Context, driver.NodeSpec) (driver.AdmittedNode, error) { return driver.AdmittedNode{}, nil },
		Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) { return nil, nil },
	}, tools)
	b := &taskBridge{tools: tools}
	opts := driver.TurnOptions{Tasks: hooks}
	if !b.ready(opts) || len(b.definitions()) != 1 || hooks.Lookup != nil || hooks.Admit != nil {
		t.Fatal("unexpected task host exposure")
	}
	for _, edit := range []func(*driver.TurnOptions){
		func(o *driver.TurnOptions) { o.Tasks.Parent.Seq = 0 },
		func(o *driver.TurnOptions) { o.Tasks.Parent.RunID = "" },
		func(o *driver.TurnOptions) { o.Tasks.Dispatch = nil },
		func(o *driver.TurnOptions) { o.Tasks.WorkflowStar = true },
		func(o *driver.TurnOptions) { o.WorkflowPlanet = true },
	} {
		invalid := opts
		edit(&invalid)
		if b.ready(invalid) {
			t.Fatal("accepted missing or incompatible parent authority")
		}
	}
	f := namedKimi(t, newFixture(t, scenario{}), false)
	spec := f.spec("")
	spec.Selection.Permission |= driver.Task
	spec.TaskRegistered = true
	if err := f.backend().checkBinding(spec); !errors.Is(err, driver.PermissionUnsupported) {
		t.Fatal("named Kimi profile cannot register hosted tasks", err)
	}
	spec.ListModelsRegistered, spec.TaskBatchRegistered = true, true
	if err := f.backend().checkBinding(spec); !errors.Is(err, driver.PermissionUnsupported) {
		t.Fatal("named Kimi profile cannot register batch tasks", err)
	}
}
