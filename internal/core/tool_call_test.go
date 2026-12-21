package core

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func negotiateToolCalls(t *testing.T, peer *localipc.Client) {
	t.Helper()
	probe := callWire(t, peer, "probe", localipc.ToolCallCapabilities, localipc.ToolCallCapabilitiesParams{Version: 1})
	if resultWire[localipc.ToolCallCapabilitiesResult](t, probe, "probe").Version != 1 {
		t.Fatal("missing tool call capability")
	}
}

func TestToolCallHistoryAcrossPagesAdmissionsAndColdReplay(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(4, 16, 0))
	db := historyDiskLog(t, config)
	synctest.Test(t, func(t *testing.T) {
		c, listener, d := startInteractionFixture(t, config, db)
		run, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		emit := func(opts driver.TurnOptions, marker *driver.ToolCallMarker, kind, text string) {
			opts.Emit(driver.Event{Type: kind, Tool: "read", Text: text, ToolCall: marker})
		}
		a, b := new(driver.ToolCallMarker), new(driver.ToolCallMarker)
		emit(root.opts, a, "tool_progress", "early")
		root.opts.Emit(driver.Event{Type: "tool_start", Tool: "read", Purpose: "invalid", ToolCall: a})
		if a.StartSeq.Load() != 0 {
			t.Fatal("an invalid start reserved a public sequence")
		}
		emit(root.opts, a, "tool_start", "")
		first := taskTreeView(t, c, run.TreeID).Seq
		emit(root.opts, b, "tool_start", "")
		second := first + 1
		emit(root.opts, a, "tool_start", "duplicate")
		root.opts.Emit(driver.Event{Type: "tool_end", Tool: "read", ToolCallSeq: first})
		root.opts.Emit(driver.Event{Type: "tool_end", Tool: "write", ToolCall: a})
		if a.StartSeq.Load() != first || b.StartSeq.Load() != second || taskTreeView(t, c, run.TreeID).Seq != second {
			t.Fatal("a premature, duplicate or forged callback changed the committed prefix")
		}
		spec := taskSpec("ledger", driver.Agent)
		child, stop := startHostedCall(t, root.ctx, root.opts.Tasks, spec)
		childMarker := new(driver.ToolCallMarker)
		emit(child.opts, childMarker, "tool_start", "")
		childSeq := taskTreeView(t, c, run.TreeID).Seq
		emit(child.opts, a, "tool_end", "wrong task")
		if taskTreeView(t, c, run.TreeID).Seq != childSeq {
			t.Fatal("a child settled the root's tool")
		}
		stop()
		spec.TaskID = child.node.TaskID
		next, stopNext := startHostedCall(t, root.ctx, root.opts.Tasks, spec)
		before := taskTreeView(t, c, run.TreeID).Seq
		emit(next.opts, childMarker, "tool_end", "old admission")
		emit(child.opts, childMarker, "tool_end", "late")
		if taskTreeView(t, c, run.TreeID).Seq != before {
			t.Fatal("a resumed child reused the previous admission")
		}
		reused := new(driver.ToolCallMarker)
		emit(next.opts, reused, "tool_start", "")
		emit(next.opts, reused, "tool_end", "completed")
		stopNext()
		for range localipc.RootHistoryPageEvents {
			root.opts.Emit(driver.Event{Type: "delta", Text: "x"})
		}
		emit(root.opts, a, "tool_progress", "progress")
		emit(root.opts, b, "tool_end", "failed")
		emit(root.opts, b, "tool_end", "duplicate")
		emit(root.opts, b, "tool_progress", "late")
		emit(root.opts, a, "tool_end", "completed")
		emit(root.opts, nil, "tool_end", "unlinked")
		private := new(driver.ToolCallMarker)
		root.opts.Emit(driver.Event{Type: "tool_start", Tool: "recall_context", Text: "private-query", ToolCall: private})
		root.opts.Emit(driver.Event{Type: "tool_end", Tool: "recall_context", Text: "private-result", ToolCall: private,
			ToolEvidence: &driver.ToolEvidence{Kind: "read", Path: "private-evidence"}})
		root.finish <- struct{}{}
		synctest.Wait()
		head := taskTreeView(t, c, run.TreeID).Seq
		want := []int64{first, second, first, second, first, 0, private.StartSeq.Load(), private.StartSeq.Load()}
		replay := emptyTree(run.TreeID)
		for _, row := range readTree(t, db, run.TreeID) {
			if bytes.Contains(row.Payload, []byte("private-")) || bytes.Contains(row.Payload, []byte("StartSeq")) {
				t.Fatal("private tool data reached durable history")
			}
			record, err := decodeVersionedTreeRecord(row, replay.interactionVersion)
			if err != nil {
				t.Fatal(err)
			}
			valid, err := replay.project(row.Seq, record, c.history)
			if err != nil {
				t.Fatalf("replay at %d: %v", row.Seq, err)
			}
			out, linked := record.(outputRecord)
			linked = linked && out.Event.ToolCallSeq != 0
			if linked {
				forged := out
				switch {
				case out.Event.Type == "tool_start":
					forged.Event.ToolCallSeq--
				case out.Event.TaskID != "":
					// The root and the previous child admission both have
					// unfinished tools with the same display name.
					forged.Event.ToolCallSeq = childSeq
					if _, err := replay.project(row.Seq, forged, c.history); err == nil {
						t.Fatal("replay linked a prior admission")
					}
					forged.Event.ToolCallSeq = first
				default:
					call := replay.calls[run.TreeID]
					retried := call
					retried.rejectedTargets = append(slices.Clip(call.rejectedTargets), candidateTarget{})
					replay.calls[run.TreeID] = retried
					if replay.validToolCall(out.Event) {
						t.Fatal("a replacement attempt settled a prior attempt's tool")
					}
					replay.calls[run.TreeID] = call
					forged.Event.Tool = "different"
				}
				if _, err := replay.project(row.Seq, forged, c.history); err == nil {
					t.Fatalf("replay accepted forged binding at %d", row.Seq)
				}
			}
			replay.applyCommitted(valid, record, c.history, row.At)
			if linked && out.Event.Type == "tool_end" {
				if _, err := replay.project(row.Seq+1, record, c.history); err == nil {
					t.Fatalf("replay accepted duplicate end after %d", row.Seq)
				}
			}
		}
		for i, seq := range want {
			r, err := db.GetTurnItem(t.Context(), run.TreeID, run.RunID, "process", int64(i))
			var fields map[string]json.RawMessage
			if err != nil || json.Unmarshal(r.Meta, &fields) != nil || seq == 0 && fields["tool_call_seq"] != nil ||
				seq != 0 && string(fields["tool_call_seq"]) != `"`+strconv.FormatInt(seq, 10)+`"` {
				t.Fatalf("turn item %d lost its sequence in SQLite: %s, %v", i, r.Meta, err)
			}
		}
		check := func(l *testListener, enabled bool) {
			t.Helper()
			peer := versionedPeer(t, l, localipc.GroupCore)
			if enabled {
				negotiateToolCalls(t, peer)
			} else {
				negotiateHandoff(t, peer)
			}
			var history, tasks, items []int64
			p := localipc.RootHistoryParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: head, AfterSeq: new(int64), ToolCalls: !enabled}
			for {
				page := historyPage(t, peer, p)
				for _, v := range page.Records {
					if v.Tool != "" {
						history = append(history, v.ToolCallSeq)
					}
				}
				if !page.HasMore {
					break
				}
				p.AfterSeq = &page.NextAfterSeq
			}
			tp := localipc.TaskHistoryParams{Workspace: dir, TreeID: run.TreeID, TaskID: child.node.TaskID, HeadSeq: head, AfterSeq: new(int64), ToolCalls: !enabled}
			frame := callWire(t, peer, "child", localipc.TaskHistory, tp)
			for _, v := range resultWire[localipc.TaskHistoryResult](t, frame, "child").TaskHistory.Records {
				if v.Tool != "" {
					tasks = append(tasks, v.ToolCallSeq)
				}
			}
			ip := localipc.RootTurnItemsParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: head, Section: "process", ToolCalls: !enabled}
			frame = callWire(t, peer, "items", localipc.RootTurnItems, ip)
			for _, v := range resultWire[localipc.RootTurnItemsResult](t, frame, "items").RootTurnItems.Items {
				items = append(items, v.ToolCallSeq)
			}
			wantRoot, wantChild := slices.Clone(want), []int64{childSeq, before + 1, before + 1}
			if !enabled {
				clear(wantRoot)
				clear(wantChild)
			}
			if !slices.Equal(history, wantRoot) || !slices.Equal(items, wantRoot) || !slices.Equal(tasks, wantChild) {
				t.Fatalf("negotiated=%v history=%v process=%v tasks=%v, want %v / %v", enabled, history, items, tasks, wantRoot, wantChild)
			}
		}
		check(listener, true)
		check(listener, false)
		_, cold, backend := startInteractionFixture(t, config, db)
		check(cold, true)
		check(cold, false)
		if backend.opened.Load()+backend.resumed.Load() != 0 {
			t.Fatal("cold history invoked a backend")
		}
	})
}

func TestToolCallStrictDriverRecord(t *testing.T) {
	for _, value := range []string{`0`, `3`, `null`, `"0"`, `"03"`, `"-3"`, `"+3"`, `"9223372036854775808"`, `"3","tool_call_seq":"3"`, `"3","tool_call_id":"private"`} {
		var event strictDriverEvent
		if err := json.Unmarshal([]byte(`{"type":"tool_start","tool":"read","tool_call_seq":`+value+`}`), &event); err == nil {
			t.Fatalf("replayed malformed tool field %s", value)
		}
	}
}

func TestToolCallConcurrentTreeOwnership(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(4, 16, 0))
	synctest.Test(t, func(t *testing.T) {
		c, _, d := startInteractionFixture(t, config, memorySQLite(t))
		a, left := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		b, right := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		seq := taskTreeView(t, c, a.TreeID).Seq + 1
		start := driver.Event{Type: "tool_start", Tool: "read", ToolCall: new(driver.ToolCallMarker)}
		go left.opts.Emit(start)
		go right.opts.Emit(start)
		synctest.Wait()
		if taskTreeView(t, c, b.TreeID).Seq == seq {
			left, right, a, b = right, left, b, a
		}
		if taskTreeView(t, c, a.TreeID).Seq != seq || taskTreeView(t, c, b.TreeID).Seq != seq-1 {
			t.Fatal("a marker must belong to exactly one tree")
		}
		right.opts.Emit(driver.Event{Type: "tool_start", Tool: "read", ToolCall: new(driver.ToolCallMarker)})
		end := driver.Event{Type: "tool_end", Tool: "read", ToolCall: start.ToolCall}
		right.opts.Emit(end)
		left.opts.Emit(end)
		if taskTreeView(t, c, a.TreeID).Seq != seq+1 || taskTreeView(t, c, b.TreeID).Seq != seq {
			t.Fatal("equal sequence numbers in independent trees shared a terminal")
		}
		left.finish <- struct{}{}
		right.finish <- struct{}{}
		synctest.Wait()
	})
}

func TestToolCallCancellationNeverSettlesInNextTurn(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(4, 16, 0))
	synctest.Test(t, func(t *testing.T) {
		db := memorySQLite(t)
		c, _, d := startInteractionFixture(t, config, db)
		run, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		marker := new(driver.ToolCallMarker)
		root.opts.Emit(driver.Event{Type: "tool_start", Tool: "read", ToolCall: marker})
		if err := c.CancelRun(localipc.RunParams(run)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		_, next := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir, SessionID: &run.TreeID})
		head := taskTreeView(t, c, run.TreeID).Seq
		for _, opts := range []driver.TurnOptions{root.opts, next.opts} {
			opts.Emit(driver.Event{Type: "tool_end", Tool: "read", ToolCall: marker})
		}
		if marker.StartSeq.Load() <= 0 || taskTreeView(t, c, run.TreeID).Seq != head {
			t.Fatal("cancelled tool acquired a late result")
		}
		next.finish <- struct{}{}
		synctest.Wait()
		cold, _, _ := startInteractionFixture(t, config, db)
		if taskTreeView(t, cold, run.TreeID).Seq != taskTreeView(t, c, run.TreeID).Seq {
			t.Fatal("missing terminal did not survive cold replay")
		}
	})
}
