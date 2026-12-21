package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/core"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func fixtureRules(t *testing.T, start int64) func(localipc.TurnRulesParams) (localipc.TurnRulesResult, error) {
	t.Helper()
	return func(p localipc.TurnRulesParams) (localipc.TurnRulesResult, error) {
		if p != (localipc.TurnRulesParams{TreeID: fixtureTree, RunID: fixtureRun, AfterSeq: 0}) {
			t.Errorf("turn_rules parameters = %+v", p)
		}
		return localipc.TurnRulesResult{{TaskID: fixtureTree, StartSeq: start, State: localipc.RulesUnrecorded}}, nil
	}
}

func fixtureRunResult(localipc.StartTurnParams) (localipc.StartTurnResult, error) {
	return localipc.StartTurnResult{TreeID: fixtureTree, RunID: fixtureRun}, nil
}

func seedFixtureTree(t *testing.T, server *localipc.Server, head int64) {
	t.Helper()
	if err := server.Seed(fixtureTree, head, localipc.TreeView{TreeID: fixtureTree, Seq: head}); err != nil {
		t.Fatal(err)
	}
}

func publishTurnFixture(t *testing.T, server *localipc.Server, seq int64, kind string, body any, view localipc.TreeView) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Error(err)
		return
	}
	view.Seq, view.TreeID = seq, fixtureTree
	event := localipc.TreeEvent{TreeID: fixtureTree, Seq: seq, At: "2026-12-09T00:00:00Z", Type: kind, Payload: payload}
	if err := server.Publish(fixtureTree, event, view); err != nil {
		t.Error(err)
	}
}

func publishFixtureDriver(t *testing.T, server *localipc.Server, seq int64, run string, event driver.Event) {
	t.Helper()
	publishTurnFixture(t, server, seq, "driver.event", map[string]any{"run_id": run, "event": event}, localipc.TreeView{})
}

func publishFixtureFinish(t *testing.T, server *localipc.Server, seq int64, run, state string) {
	t.Helper()
	publishTurnFixture(t, server, seq, "run.finished", map[string]string{"run_id": run, "state": state}, localipc.TreeView{})
}

func seedFinishedTurn(t *testing.T, server *localipc.Server) {
	t.Helper()
	seedFixtureTree(t, server, 1)
	publishFixtureDriver(t, server, 2, fixtureRun, driver.Event{Type: "delta", Text: "root text"})
	publishFixtureFinish(t, server, 3, fixtureRun, "completed")
}

func fixtureTurnContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCLIStreamTaskBatch(t *testing.T) {
	for _, tool := range []string{"task_batch", "mcp__starscode__task_batch"} {
		var output, diagnostics, raw bytes.Buffer
		s := turnStream{target: localipc.RunParams{TreeID: fixtureTree}, out: &output, diagnostics: newTurnOutput(t.Context(), &diagnostics)}
		event := driver.Event{Type: "tool_start", TaskID: strings.Repeat("b", 32), Tool: tool, ToolCallSeq: 23, Text: "private arguments"}
		if err := s.driverEvent(event, 18); err != nil {
			t.Fatal(err)
		}
		want := "Subtask bbbbbbbb… · Execution #18 · task_id=" + event.TaskID + " · Tool call #23 · [task_batch] Delegate subtasks in a batch\n"
		if output.Len() != 0 || diagnostics.String() != want {
			t.Fatalf("stdout = %q, stderr = %q", output.String(), diagnostics.String())
		}
		s.json = json.NewEncoder(&raw)
		if err := s.driverEvent(event, 18); err != nil {
			t.Fatal(err)
		}
		var got driver.Event
		if err := json.Unmarshal(raw.Bytes(), &got); err != nil || got != event {
			t.Fatalf("structured stream changed the tool event: %+v, %v", got, err)
		}
	}
}

func TestCLIStreamCodexMessagePreview(t *testing.T) {
	events := []driver.Event{
		{Type: driver.EventMessagePreview, Text: "I'll dispatch once..."},
		{Type: driver.EventMessagePreview},
		{Type: "thinking", Text: "I'll dispatch once..."},
		{Type: driver.EventMessagePreview, Text: "VIOLET-"},
		{Type: driver.EventMessagePreview},
		{Type: "delta", Text: "VIOLET-65"},
	}
	var output, diagnostics, stream bytes.Buffer
	ordinary := turnStream{out: &output, diagnostics: newTurnOutput(t.Context(), &diagnostics)}
	structured := turnStream{json: json.NewEncoder(&stream)}
	for _, e := range events {
		if err := ordinary.driverEvent(e, 0); err != nil {
			t.Fatal(err)
		}
		if err := structured.driverEvent(e, 0); err != nil {
			t.Fatal(err)
		}
	}
	if output.String() != "VIOLET-65" || diagnostics.String() != "[preview] \"I'll dispatch once...\"\n[preview] \"VIOLET-\"\n" {
		t.Fatalf("stdout = %q, stderr = %q", output.String(), diagnostics.String())
	}
	dec := json.NewDecoder(&stream)
	for _, want := range events {
		var got driver.Event
		if err := dec.Decode(&got); err != nil || got != want {
			t.Fatalf("JSON stream = %+v, %v, want %+v", got, err, want)
		}
	}
	if dec.More() {
		t.Fatal("unexpected trailing preview or reply")
	}
}

func TestCLIStreamFollowsOnlyTheReceivedTurn(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			const start = 300
			server := newFixtureTurnServer(t, fixtureInstance, fixtureTurnHost{start: fixtureRunResult, rules: fixtureRules(t, start)})
			seedFixtureTree(t, server, start)
			publishFixtureDriver(t, server, start+1, fixtureOtherRun, driver.Event{Type: "delta", Text: "old root"})
			publishFixtureFinish(t, server, start+2, fixtureOtherRun, "failed")
			publishFixtureDriver(t, server, start+3, fixtureRun, driver.Event{Type: "delta", Text: "root "})
			publishFixtureDriver(t, server, start+4, fixtureRun, driver.Event{Type: "assistant_end"})
			publishFixtureDriver(t, server, start+5, fixtureRun, driver.Event{TaskID: fixtureChild, Type: "delta", Text: "child"})
			publishFixtureDriver(t, server, start+6, fixtureRun, driver.Event{TaskID: fixtureChild, Type: "tool_start", Tool: "read"})
			publishFixtureDriver(t, server, start+7, fixtureRun, driver.Event{Type: "info", Text: "diagnostic"})
			publishFixtureDriver(t, server, start+8, fixtureRun, driver.Event{Type: "delta", Text: "answer"})
			publishFixtureDriver(t, server, start+9, fixtureRun, driver.Event{Type: "assistant_end"})
			publishFixtureFinish(t, server, start+10, fixtureRun, "completed")
			publishFixtureDriver(t, server, start+11, fixtureOtherRun, driver.Event{Type: "delta", Text: "new root"})
			var out, diagnostics bytes.Buffer
			args := []string{"--session", fixtureTree, "objective"}
			if jsonMode {
				args = append([]string{"--json"}, args...)
			}
			err := runTurnCommand(fixtureTurnContext(t), "run", args, &out, &diagnostics, fixtureTurnOpen(t, server))
			if err != nil {
				t.Fatalf("run = %v, stdout = %q, stderr = %q", err, out.String(), diagnostics.String())
			}
			got := runReceipt(t, diagnostics.String())
			if got.TreeID != fixtureTree || got.RunID != fixtureRun {
				t.Fatalf("receipt = %+v", got)
			}
			if !jsonMode {
				if out.String() != "root answer\n" || diagnostics.String() != "tree_id="+fixtureTree+" run_id="+fixtureRun+"\nSubtask dddddddd… · task_id="+fixtureChild+" · Tool call · Association uncertain · [read]\ndiagnostic\n" {
					t.Fatalf("stdout = %q, stderr = %q", out.String(), diagnostics.String())
				}
				return
			}
			want := []map[string]any{
				{"type": "session", "id": fixtureTree}, {"type": "delta", "text": "root "}, {"type": "assistant_end"},
				{"type": "delta", "task_id": fixtureChild, "text": "child"}, {"type": "tool_start", "tool": "read", "task_id": fixtureChild},
				{"type": "info", "text": "diagnostic"}, {"type": "delta", "text": "answer"}, {"type": "assistant_end"},
				{"type": "done", "session_id": fixtureTree},
			}
			if events := readRunJSONLines(t, out.String()); !reflect.DeepEqual(events, want) {
				t.Fatalf("unexpected JSON events: %s", out.String())
			}
		})
	}
}

func TestCLIModelFallback(t *testing.T) {
	var out, diagnostics bytes.Buffer
	stream := turnStream{out: &out, diagnostics: newTurnOutput(t.Context(), &diagnostics)}
	events := []driver.Event{
		{Type: "delta", Text: "before"}, {Type: "model_fallback", Text: "session"},
		{Type: "model_fallback", Text: "private"}, {Type: "model_fallback", Text: "local", Purpose: "private"},
		{Type: "model_fallback", Text: "local", TaskID: fixtureChild}, {Type: "delta", Text: "after"},
	}
	for _, jsonMode := range []bool{false, true} {
		out.Reset()
		diagnostics.Reset()
		if jsonMode {
			stream.json = json.NewEncoder(&out)
		}
		for _, event := range events {
			if err := stream.driverEvent(event, 0); err != nil {
				t.Fatal(err)
			}
		}
		if !jsonMode {
			if out.String() != "beforeafter" || strings.Count(diagnostics.String(), "kept the original model selection") != 2 ||
				!strings.Contains(diagnostics.String(), "session") || !strings.Contains(diagnostics.String(), "local response") ||
				strings.Contains(diagnostics.String(), "private") {
				t.Fatalf("stdout=%q, stderr=%q", out.String(), diagnostics.String())
			}
			continue
		}
		want := []map[string]any{
			{"type": "delta", "text": "before"}, {"type": "model_fallback", "text": "session"},
			{"type": "model_fallback", "text": "local", "task_id": fixtureChild}, {"type": "delta", "text": "after"},
		}
		if diagnostics.Len() != 0 || !reflect.DeepEqual(readRunJSONLines(t, out.String()), want) {
			t.Fatalf("JSON=%q, stderr=%q", out.String(), diagnostics.String())
		}
	}
}

func TestCLISilentSubscriptionReportsTreeCommitFailure(t *testing.T) {
	release := make(chan struct{})
	home, workspace := configureRunTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		startGatedProviderTurn(w)
		select {
		case <-release:
			writeRunTestStream(w, `{"content":"uncommittable"}`, "stop")
		case <-r.Context().Done():
		}
	})
	ctx := fixtureTurnContext(t)
	server, err := core.Start(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	connection, err := openCoreConnection(ctx, home, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestCoreConnection(t, connection)
	client, err := openTurnIPC(ctx, connection, "run")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	target, client, err := startTurn(ctx, client, workspace, agentRunOptions{objective: "objective"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	first := &notifiedTurnOutput{first: make(chan struct{})}
	var diagnostics bytes.Buffer
	stream := turnStream{target: target, out: newTurnOutput(ctx, first), diagnostics: newTurnOutput(ctx, &diagnostics)}
	done := make(chan error, 1)
	go func() { done <- stream.follow(ctx, client, false, false, 20*time.Millisecond) }()
	waitTurnOutput(t, ctx, first)

	// Fail the next SQL write without tearing down the subscriber.
	db, err := sql.Open("sqlite", filepath.Join(home, "platform", "v2", "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER refuse_append BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT,'test commit failure'); END"); err != nil {
		t.Fatal(err)
	}
	close(release)
	assertTurnCode(t, waitForTurnExit(t, done), "storage_error")
	if first.String() != "first " {
		t.Fatalf("stream after failed commit = %q", first.String())
	}
}

func TestCLISilentSubscriptionKeepsFollowingAndPreservesFrameOrder(t *testing.T) {
	for _, tc := range []struct {
		name          string
		terminalFrame bool
		statusError   bool
	}{
		{name: "status only"},
		{name: "terminal frame before receipt", terminalFrame: true},
		{name: "error receipt after queued output", statusError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := localipc.RunParams{TreeID: fixtureTree, RunID: fixtureRun}
			var checks atomic.Int32
			var server *localipc.Server
			host := fixtureTurnHost{
				rules: fixtureRules(t, 1),
				status: func(p localipc.RunParams) (localipc.StatusResult, error) {
					if p != target {
						t.Errorf("status target = %+v", p)
					}
					if checks.Add(1) == 1 {
						return localipc.StatusResult{State: "running"}, nil
					}
					publishFixtureDriver(t, server, 2, fixtureRun, driver.Event{Type: "delta", Text: "late "})
					publishFixtureDriver(t, server, 3, fixtureRun, driver.Event{Type: "delta", Text: "output"})
					if tc.statusError {
						return localipc.StatusResult{}, localipc.CommandError("storage_error")
					}
					if tc.terminalFrame {
						publishTurnFixture(t, server, 4, "run.finished",
							map[string]string{"run_id": fixtureRun, "state": "failed", "error": "committed failure"}, localipc.TreeView{})
						return localipc.StatusResult{State: "failed"}, nil
					}
					return localipc.StatusResult{State: "completed"}, nil
				},
			}
			server = newFixtureTurnServer(t, fixtureInstance, host)
			seedFixtureTree(t, server, 1)
			ctx := fixtureTurnContext(t)
			client, err := openTurnIPC(ctx, &coreConnection{conn: connectFixtureTurnServer(t, server, false)}, "attach")
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			var out, diagnostics bytes.Buffer
			stream := turnStream{target: target, out: newTurnOutput(ctx, &out), diagnostics: newTurnOutput(ctx, &diagnostics)}
			err = stream.follow(ctx, client, false, false, 20*time.Millisecond)
			wantOut := "late output\n"
			if tc.statusError {
				wantOut = "late output"
			}
			if checks.Load() != 2 || out.String() != wantOut {
				t.Fatalf("status checks = %d, stdout = %q, want %q, error = %v", checks.Load(), out.String(), wantOut, err)
			}
			switch {
			case tc.statusError:
				var reply localipc.Error
				if !errors.As(err, &reply) || reply.Code != "storage_error" {
					t.Fatalf("status error receipt = %v, want storage_error", err)
				}
			case tc.terminalFrame:
				if err == nil || err.Error() != "committed failure" {
					t.Fatalf("terminal frame detail = %v", err)
				}
			default:
				if err != nil || !strings.Contains(diagnostics.String(), "state=completed") {
					t.Fatalf("status-only terminal = %v, stderr = %q", err, diagnostics.String())
				}
			}
		})
	}
}

func TestCLITerminalStatusDrainsPendingBatches(t *testing.T) {
	const count = localipc.MaxBatchFrames*localipc.MaxInflightBatches + 5
	for _, finish := range []bool{true, false} {
		name := "status without terminal event"
		if finish {
			name = "run.finished after delivery window"
		}
		t.Run(name, func(t *testing.T) {
			var server *localipc.Server
			var checks atomic.Int32
			server = newFixtureTurnServer(t, fixtureInstance, fixtureTurnHost{
				rules: fixtureRules(t, 1),
				status: func(localipc.RunParams) (localipc.StatusResult, error) {
					checks.Add(1)
					// The consumer is blocked in Status and cannot acknowledge
					// either of the first two batches until the reply arrives.
					for i := range count {
						publishFixtureDriver(t, server, int64(i+2), fixtureRun, driver.Event{Type: "delta", Text: strconv.Itoa(i)})
					}
					if finish {
						publishFixtureFinish(t, server, count+2, fixtureRun, "completed")
					}
					return localipc.StatusResult{State: "completed"}, nil
				},
			})
			seedFixtureTree(t, server, 1)
			ctx := fixtureTurnContext(t)
			client, err := openTurnIPC(ctx, &coreConnection{conn: connectFixtureTurnServer(t, server, false)}, "run")
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			var out bytes.Buffer
			stream := turnStream{
				target: localipc.RunParams{TreeID: fixtureTree, RunID: fixtureRun},
				json:   json.NewEncoder(&out), diagnostics: newTurnOutput(ctx, io.Discard),
			}
			err = stream.follow(ctx, client, false, false, 20*time.Millisecond)
			events := readRunJSONLines(t, out.String())
			if checks.Load() != 1 || len(events) != count+2 || events[0]["type"] != "session" {
				t.Fatalf("checks = %d, err = %v, events = %s", checks.Load(), err, out.String())
			}
			for i := range count {
				if e := events[i+1]; e["type"] != "delta" || e["text"] != strconv.Itoa(i) {
					t.Fatalf("delta %d = %v", i, e)
				}
			}
			last := events[len(events)-1]
			if last["type"] != "done" || finish && (err != nil || last["error"] != nil) ||
				!finish && (!errors.Is(err, errIncompleteTurnStream) || last["error"] != errIncompleteTurnStream.Error()) {
				t.Fatalf("done = %v, err = %v", last, err)
			}
		})
	}
}

func TestCLIStatusPrefixPreservesOutputAndFailureAfterPeerClose(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusErr  bool
		incomplete bool
	}{
		{name: "terminal status"},
		{name: "status error", statusErr: true},
		{name: "peer closed before terminal event", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := fixtureTurnContext(t)
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			deadline, _ := ctx.Deadline()
			if err := peer.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			read := func() localipc.Frame {
				t.Helper()
				frame, err := localipc.ReadFrame(peer)
				if err != nil {
					t.Fatal(err)
				}
				return frame
			}
			send := func(frame localipc.Frame) {
				t.Helper()
				if err := localipc.WriteFrame(peer, frame); err != nil {
					t.Fatal(err)
				}
			}
			request := func(method string) localipc.Request {
				t.Helper()
				frame := read()
				req, ok := frame.(localipc.Request)
				if !ok || req.Method != method {
					t.Fatalf("frame = %+v, want %s", frame, method)
				}
				return req
			}
			var out, diagnostics bytes.Buffer
			done := make(chan error, 1)
			go func() {
				client, err := openTurnIPC(ctx, &coreConnection{conn: conn}, "attach")
				if err != nil {
					done <- err
					return
				}
				defer client.Close()
				stream := turnStream{
					target: localipc.RunParams{TreeID: fixtureTree, RunID: fixtureRun},
					out:    newTurnOutput(ctx, &out), diagnostics: newTurnOutput(ctx, &diagnostics),
				}
				if tc.incomplete {
					stream.json = json.NewEncoder(&out)
				}
				done <- stream.follow(ctx, client, false, false, 20*time.Millisecond)
			}()
			frame := read()
			hello, ok := frame.(localipc.Hello)
			if !ok {
				t.Fatalf("first frame = %+v, want hello", frame)
			}
			send(localipc.HelloAck{Mode: localipc.ModePersistent, Major: hello.Major, Minor: hello.Minor, Capabilities: hello.Capabilities, InstanceID: fixtureInstance})
			probe := request(localipc.HandoffCapabilities)
			send(localipc.Error{RequestID: probe.RequestID, Code: localipc.CodeUnsupportedCommand})
			probe = request(localipc.ToolCallCapabilities)
			send(localipc.Error{RequestID: probe.RequestID, Code: localipc.CodeUnsupportedCommand})
			rules := request(localipc.TurnRules)
			send(localipc.Result{RequestID: rules.RequestID, Value: localipc.TurnRulesResult{
				{TaskID: fixtureTree, StartSeq: 1, State: localipc.RulesUnrecorded},
			}})
			sub := request("subscribe")
			if sub.Params != (localipc.SubscribeParams{TreeID: fixtureTree, AfterSeq: 0}) {
				t.Fatalf("subscription must include the root admission: %+v", sub.Params)
			}
			send(localipc.Result{RequestID: sub.RequestID, Value: localipc.SubscribeResult{Mode: "replay", HeadSeq: 1}})
			event := func(seq int64, kind string, body any) {
				t.Helper()
				payload, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				send(localipc.Event{SubscriptionID: sub.RequestID, Event: localipc.TreeEvent{
					TreeID: fixtureTree, Seq: seq, At: "2026-12-09T00:00:00Z", Type: kind, Payload: payload,
				}})
			}
			event(1, "run.started", map[string]string{"run_id": fixtureRun})
			status := request("status")
			if status.Params != (localipc.RunParams{TreeID: fixtureTree, RunID: fixtureRun}) {
				t.Fatalf("status target = %+v", status.Params)
			}
			const failure = "committed failure after the last delta"
			event(2, "interaction.requested", map[string]string{
				"run_id": fixtureRun, "task_id": fixtureTree, "kind": localipc.ApprovalKind, "id": "a-1",
			})
			event(3, "driver.event", map[string]any{"run_id": fixtureRun, "event": driver.Event{Type: "delta", Text: "last output"}})
			if tc.incomplete {
				send(localipc.Result{RequestID: status.RequestID, Value: localipc.StatusResult{State: "completed", HeadSeq: 4}})
				_ = peer.Close()
				err := waitForTurnExit(t, done)
				events := readRunJSONLines(t, out.String())
				if !errors.Is(err, errIncompleteTurnStream) || len(events) != 3 || events[1]["text"] != "last output" ||
					events[2]["type"] != "done" || events[2]["error"] != errIncompleteTurnStream.Error() {
					t.Fatalf("stdout = %q, error = %v", out.String(), err)
				}
				return
			}
			event(4, "run.finished", map[string]string{"run_id": fixtureRun, "state": "failed", "error": failure})
			if !tc.statusErr {
				send(localipc.Result{RequestID: status.RequestID, Value: localipc.StatusResult{State: "failed"}})
			} else {
				send(localipc.Error{RequestID: status.RequestID, Code: "storage_error", Detail: "status unavailable"})
			}
			_ = peer.Close()
			wantReceipt := "tree_id=" + fixtureTree + " run_id=" + fixtureRun + "\n"
			if err := waitForTurnExit(t, done); out.String() != "last output\n" || diagnostics.String() != wantReceipt || err == nil || err.Error() != failure {
				t.Fatalf("stdout = %q, stderr = %q, error = %v", out.String(), diagnostics.String(), err)
			}
		})
	}
}

func TestCLISnapshotChecksTheTargetAfterReceipt(t *testing.T) {
	for _, test := range []struct {
		name       string
		byteLimit  bool
		jsonMode   bool
		terminated bool
	}{
		{name: "frame eviction with live pending items"},
		{name: "byte eviction fails active JSON", byteLimit: true, jsonMode: true},
		{name: "newer turn snapshot is never shown", terminated: true},
		{name: "newer turn snapshot still fails JSON", byteLimit: true, jsonMode: true, terminated: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var queries, interactions atomic.Int32
			var server *localipc.Server
			head := int64(68)
			var filler any
			if test.byteLimit {
				head, filler = 8, strings.Repeat("x", 750<<10)
			}
			view := localipc.TreeView{
				PartialText: []localipc.PartialText{
					{TaskID: fixtureTree, Text: "snapshot root ", Truncated: true}, {TaskID: fixtureChild, Text: "snapshot child"},
				},
				Pending: []localipc.Pending{
					{TaskID: fixtureTree, Kind: localipc.ApprovalKind, ID: "keep"},
					{TaskID: fixtureTree, Kind: localipc.ApprovalKind, ID: "gone"},
					{TaskID: fixtureTree, Kind: localipc.ApprovalKind, ID: "other"},
				},
			}
			host := fixtureTurnHost{
				rules: fixtureRules(t, 1),
				status: func(p localipc.RunParams) (localipc.StatusResult, error) {
					if p.TreeID != fixtureTree || p.RunID != fixtureRun {
						t.Errorf("status target = %+v", p)
					}
					if queries.Add(1) == 1 {
						return localipc.StatusResult{State: "running"}, nil
					}
					if test.terminated {
						publishFixtureDriver(t, server, head+1, fixtureOtherRun, driver.Event{Type: "delta", Text: "newer live turn"})
						return localipc.StatusResult{State: "completed"}, nil
					}
					if !test.jsonMode {
						ids := []string{"keep", "question", "71", "gone-live"}
						for i, id := range ids {
							kind, task := localipc.ApprovalKind, fixtureTree
							if id == "question" || id == "71" {
								kind, task = localipc.QuestionKind, fixtureChild
							}
							publishTurnFixture(t, server, head+int64(i)+1, "interaction.requested",
								map[string]string{"run_id": fixtureRun, "task_id": task, "kind": kind, "id": id}, localipc.TreeView{})
						}
						publishFixtureDriver(t, server, head+int64(len(ids))+1, fixtureRun, driver.Event{Type: "delta", Text: "live tail"})
						publishFixtureFinish(t, server, head+int64(len(ids))+2, fixtureRun, "completed")
					}
					return localipc.StatusResult{State: "running"}, nil
				},
				interaction: func(p localipc.InteractionParams) (localipc.InteractionResult, error) {
					interactions.Add(1)
					if p.TreeID != fixtureTree || p.TaskID != fixtureTree && p.TaskID != fixtureChild {
						t.Errorf("interaction target = %+v", p)
					}
					detail := localipc.InteractionDetail{InteractionParams: p, RunID: fixtureRun, Lineage: []localipc.LineageEntry{{TaskID: fixtureTree, AdmissionSeq: 1}}}
					switch p.ID {
					case "gone", "gone-live":
						return localipc.InteractionResult{}, localipc.CommandError("interaction_not_pending")
					case "other":
						detail.RunID, detail.Summary = fixtureOtherRun, "private to another turn"
						detail.Effects = new(uint8(1))
					case "keep":
						detail.Summary, detail.Effects = "write requested", new(uint8(1))
					case "question":
						detail.Question, detail.Multiple = "Which option?", new(false)
						detail.Lineage = append(detail.Lineage, localipc.LineageEntry{TaskID: fixtureChild, AdmissionSeq: 2})
					case "71":
						detail.Questions = []localipc.InteractionQuestion{
							{Key: "71.1", Question: "Pick one", ChoiceOnly: true, Options: []string{"A", "B"}, Descriptions: []string{"note", ""}},
							{Key: "71.2", Question: "Then explain"},
						}
						detail.Lineage = append(detail.Lineage, localipc.LineageEntry{TaskID: fixtureChild, AdmissionSeq: 2})
					default:
						t.Errorf("unexpected pending ID %s", p.ID)
					}
					return localipc.InteractionResult{Interaction: detail}, nil
				},
			}
			server = newFixtureTurnServer(t, fixtureInstance, host)
			seedFixtureTree(t, server, 1)
			for seq := int64(2); seq <= head; seq++ {
				publishTurnFixture(t, server, seq, "fixture.event", filler, view)
			}
			var out, diagnostics bytes.Buffer
			args := []string{fixtureTree, fixtureRun}
			if test.jsonMode {
				args = append([]string{"--json"}, args...)
			}
			err := runTurnCommand(fixtureTurnContext(t), "attach", args, &out, &diagnostics, fixtureTurnOpen(t, server))
			if queries.Load() != 2 {
				t.Fatalf("status queries = %d, want one before and one after snapshot", queries.Load())
			}
			switch {
			case test.jsonMode:
				if !errors.Is(err, errIncompleteTurnStream) || strings.Contains(out.String(), "snapshot") {
					t.Fatalf("evicted JSON stream = %q, stderr = %q, error = %v", out.String(), diagnostics.String(), err)
				}
				events := readRunJSONLines(t, out.String())
				if test.terminated {
					if len(events) != 2 || events[1]["type"] != "done" || events[1]["error"] != errIncompleteTurnStream.Error() || interactions.Load() != 0 {
						t.Fatalf("terminal JSON snapshot events = %v", events)
					}
				} else if len(events) != 1 || events[0]["type"] != "session" || interactions.Load() != 3 ||
					!strings.Contains(diagnostics.String(), "Pending approval keep: write requested") {
					t.Fatalf("active JSON snapshot events = %v", events)
				}
			case test.terminated:
				if err != nil || out.Len() != 0 || !strings.Contains(diagnostics.String(), "state=completed") || interactions.Load() != 0 {
					t.Fatalf("newer snapshot = %q, stderr = %q, error = %v", out.String(), diagnostics.String(), err)
				}
			default:
				if err != nil || out.String() != "snapshot root live tail\n" || interactions.Load() != 6 {
					t.Fatalf("snapshot and live stream = %q, stderr = %q, error = %v, interactions = %d", out.String(), diagnostics.String(), err, interactions.Load())
				}
				stderr := diagnostics.String()
				if !strings.Contains(stderr, "Truncated") || strings.Count(stderr, "Pending approval #keep · Main task · Turn start #1 · task_id="+fixtureTree+": write requested") != 1 ||
					strings.Count(stderr, "Pending question #71 · Subtask dddddddd… · Execution #2 · task_id="+fixtureChild+": \n  1/2 Pick one (choice only)\n    1. A — note\n    2. B\n  2/2 Then explain") != 1 ||
					!strings.Contains(stderr, "Pending question #question · Subtask dddddddd… · Execution #2 · task_id="+fixtureChild+": Which option?") || strings.Contains(stderr, "private to another turn") || strings.Contains(stderr, "gone") {
					t.Fatalf("snapshot pending diagnostics = %q", stderr)
				}
			}
		})
	}
}

func TestCLISnapshotStatusErrorPreservesCommittedTail(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			var statusCalls atomic.Int32
			var server *localipc.Server
			host := fixtureTurnHost{
				rules: fixtureRules(t, 1),
				status: func(localipc.RunParams) (localipc.StatusResult, error) {
					if statusCalls.Add(1) == 1 {
						return localipc.StatusResult{State: "running"}, nil
					}
					publishFixtureDriver(t, server, 4, fixtureRun, driver.Event{Type: "delta", Text: "last output"})
					publishTurnFixture(t, server, 5, "run.finished",
						map[string]string{"run_id": fixtureRun, "state": "failed", "error": "committed failure"}, localipc.TreeView{})
					return localipc.StatusResult{}, localipc.CommandError("storage_error")
				},
			}
			server = newFixtureTurnServer(t, fixtureInstance, host)
			if err := server.Seed(fixtureTree, 3, localipc.TreeView{TreeID: fixtureTree, Seq: 3,
				PartialText: []localipc.PartialText{{TaskID: fixtureTree, Text: "snapshot text"}}}); err != nil {
				t.Fatal(err)
			}
			var out, diagnostics bytes.Buffer
			args := []string{fixtureTree, fixtureRun}
			if jsonMode {
				args = append([]string{"--json"}, args...)
			}
			err := runTurnCommand(fixtureTurnContext(t), "attach", args, &out, &diagnostics, fixtureTurnOpen(t, server))
			if statusCalls.Load() != 2 || err == nil || strings.Contains(out.String(), "snapshot text") {
				t.Fatalf("attach stdout = %q, stderr = %q, status calls = %d, error = %v", out.String(), diagnostics.String(), statusCalls.Load(), err)
			}
			if !jsonMode {
				if out.String() != "last output\n" || err.Error() != "committed failure" || !strings.Contains(diagnostics.String(), "state=failed") {
					t.Fatalf("committed tail stdout = %q, stderr = %q, error = %v", out.String(), diagnostics.String(), err)
				}
				return
			}
			wantError := errIncompleteTurnStream.Error() + "\ncommitted failure"
			want := []map[string]any{
				{"type": "session", "id": fixtureTree}, {"type": "delta", "text": "last output"},
				{"type": "done", "session_id": fixtureTree, "error": wantError},
			}
			if !errors.Is(err, errIncompleteTurnStream) || err.Error() != wantError || !reflect.DeepEqual(readRunJSONLines(t, out.String()), want) {
				t.Fatalf("committed JSON tail = %q, error = %v", out.String(), err)
			}
		})
	}
}
