package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func recallRun(t *testing.T, c *Core, calls <-chan driverCall, dir, tree, input string, fn func(driverCall)) localipc.StartTurnResult {
	t.Helper()
	p := localipc.StartTurnParams{Workspace: dir, Input: input, AllowRecall: true}
	if tree != "" {
		p.SessionID = &tree
	}
	run, err := c.StartTurn(p)
	if err != nil {
		t.Fatal(err)
	}
	call := <-calls
	func() {
		defer func() { call.finish <- nil }()
		if call.recall == nil {
			t.Fatal("missing recall callback")
		}
		if fn != nil {
			fn(call)
		}
	}()
	waitTaskLease(t, c, run)
	return run
}

func TestRecallPageFiltersAndBoundaries(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	log := session.NewMemoryTreeLog()
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	first := recallRun(t, c, calls, dir, "", "first input", func(call driverCall) {
		for range 10 {
			call.emit(driver.Event{Type: "tool_end", Tool: "read", ToolEvidence: &driver.ToolEvidence{Kind: "read", State: completed, Path: "src/a.go"}})
		}
		for _, tool := range []string{"recall_context", "mcp__starscode__recall_context"} {
			for _, kind := range []string{"tool_start", "tool_progress", "tool_end"} {
				call.emit(driver.Event{Type: kind, Tool: tool, Text: "recursive private result", ToolEvidence: &driver.ToolEvidence{Kind: "read", State: completed, Path: "never.go"}})
			}
		}
		results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "small task", Spec: taskSpec(driver.NativeID, driver.Agent),
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if opts.RecallContext != nil {
					t.Error("child inherited recall")
				}
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
				opts.ChildFinal("child only")
				return "done", nil
			},
		}})
		if err != nil || len(results) != 1 || results[0].Err != nil {
			t.Fatal("child settlement", results, err)
		}
	})
	for _, row := range readTree(t, log, first.TreeID) {
		if bytes.Contains(row.Payload, []byte("recursive private result")) {
			t.Fatal("recall text escaped")
		}
	}
	body := strings.Repeat("中文", 1800)
	long := recallRun(t, c, calls, dir, first.TreeID, body, nil)
	escaped := recallRun(t, c, calls, dir, first.TreeID, strings.Repeat("<", sharedPartBytes), nil)
	recallRun(t, c, calls, dir, first.TreeID, "private prefix"+strings.Repeat("x", sharedPartBytes)+"\nAuthorization: Bearer hidden", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "private derivative"})
	})
	change := func(ref, op, text string) {
		t.Helper()
		err := c.UpdateSharedContext(t.Context(), localipc.UpdateSharedContextParams{Workspace: dir, TreeID: first.TreeID,
			BaseHeadSeq: taskTreeView(t, c, first.TreeID).Seq, Ref: ref, Op: op, Text: text})
		if err != nil {
			t.Fatal(err)
		}
	}
	change("1:1:1", "correct", "amended")
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	var tools []string
	var child string
	for _, id := range s.shared.order {
		src := s.shared.sources[id]
		switch src.kind {
		case "tool":
			tools = append(tools, src.reference(1))
		case "child":
			child = src.reference(1)
		}
	}
	if len(tools) != 10 || child == "" {
		t.Fatal("recursive evidence or missing child", tools, child)
	}
	change(tools[0], "exclude", "")
	change(tools[1], "withdraw", "")
	// Withdrawing our own item disallows another turn. Exercise the same
	// fixed-head reader with a different target and without dispatch rights.
	s = tree.state
	selected := s.selection
	selected.BackendRef = session.NewID()
	selected.Permission &^= driver.Task
	trial := *s
	trial.shared = s.shared.clone()
	trial.selection = selected
	reader := sharedReader{c, t.Context(), &trial, selected.Permission, make(map[string]bool), ""}
	checkEmpty := func(a driver.RecallArgs) {
		t.Helper()
		data, refs, err := reader.recallPage(a)
		if err != nil || data != `{"items":[]}` || len(refs) > 0 {
			t.Fatal("hidden source probe", a, data, err)
		}
	}
	for _, ref := range []string{tools[0], tools[1], child, "1:1:1", "999:999:1"} {
		checkEmpty(driver.RecallArgs{Ref: ref})
	}
	for _, keyword := range []string{"private prefix", "private derivative", "child only", "first input", "never.go"} {
		checkEmpty(driver.RecallArgs{Keyword: keyword})
	}
	checkEmpty(driver.RecallArgs{RunID: session.NewID(), Keyword: "amended"})
	checkEmpty(driver.RecallArgs{Path: "src/a.go", Offset: 8})
	filter := driver.RecallArgs{RunID: first.RunID, Path: "src/a.go", Keyword: "ReAd"}
	data, refs, err := reader.recallPage(filter)
	if err != nil || !slices.Equal(refs, tools[2:]) || strings.Contains(data, "next_offset") {
		t.Fatal("wrong visible page", refs, err)
	}
	trial.applyContextChange(trial.view.Seq+1, contextChange{Ref: tools[0], Op: "restore"})
	var page recallPage
	data, refs, err = reader.recallPage(filter)
	if err != nil || json.Unmarshal([]byte(data), &page) != nil || len(refs) != 8 || page.NextOffset != 8 || refs[0] != tools[0] {
		t.Fatal("item limit or restore", refs, err)
	}
	filter.Offset = page.NextOffset
	data, refs, err = reader.recallPage(filter)
	if err != nil || !slices.Equal(refs, tools[9:]) || strings.Contains(data, "next_offset") {
		t.Fatal("bad continuation", refs, err)
	}
	for i, part := range sharedParts(body) {
		data, refs, err = reader.recallPage(driver.RecallArgs{RunID: long.RunID, Offset: i})
		page = recallPage{}
		if err != nil || len(data) > maxRecallBytes || json.Unmarshal([]byte(data), &page) != nil || len(refs) == 0 || page.Items[0].Excerpt != sharedHeader+handoffQuote(part) ||
			i == 0 && (len(refs) != 2 || page.NextOffset != 2) {
			t.Fatal("truncated UTF-8 excerpt or missing continuation", i, refs, err)
		}
	}
	if raw, refs, err := reader.recallPage(driver.RecallArgs{RunID: escaped.RunID}); err != driver.RecallFailed || raw != "" || refs != nil {
		t.Fatal("oversize escaped excerpt did not fail closed")
	}
	trial.applySharedDelivery(selected, &sharedDelivery{Skipped: []string{tools[2]}})
	trial.selection.BackendRef = session.NewID()
	checkEmpty(driver.RecallArgs{Ref: tools[2]})
	checkEmpty(driver.RecallArgs{Path: "src/a.go", Offset: 8})
	trial.selection.Provider = "other"
	if _, refs, err := reader.recallPage(driver.RecallArgs{Ref: tools[2]}); err != nil || !slices.Equal(refs, tools[2:3]) {
		t.Fatal("a different provider with the same model inherited an exclusion", refs, err)
	}
}

func TestRecallMergedSteerGrants(t *testing.T) {
	entry := steerEntry{steerQueuedRecord: steerQueuedRecord{Input: &inputRecord{}, BindingSeq: 1}, state: queued}
	s := &treeState{runs: map[string]string{"run": completed}, selectionSeq: 1,
		pendingSteers: []string{"a", "b"}, steers: map[string]steerEntry{"a": entry, "b": entry}}
	r := &turn{id: "run", tree: &turnTree{state: s}}
	for _, a := range []bool{true, false} {
		for _, b := range []bool{true, false} {
			r.steerInputs = map[string]liveSteer{
				"a": {text: "one", grants: localipc.StartTurnParams{AllowRecall: a}},
				"b": {text: "two", grants: localipc.StartTurnParams{AllowRecall: b}},
			}
			if p, next := r.continuation(); next == nil || p.AllowRecall != (a && b) {
				t.Fatal("incorrect merged grant", a, b)
			}
		}
	}
}

func TestRecallLiveRootAndReplay(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(0, 8, 0))
	log := session.NewMemoryTreeLog()
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	first := recallRun(t, c, calls, dir, "", "lookup source", nil)
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	ref := driver.RecallArgs{Ref: "1:1:1"}
	var late driver.RecallResult
	second := recallRun(t, c, calls, dir, first.TreeID, "lookup target", func(call driverCall) {
		empty, err := call.recall(call.ctx, driver.RecallArgs{Keyword: "lookup target"})
		if err != nil || empty.JSON != `{"items":[]}` || empty.Received != nil {
			t.Fatal("active source exposed")
		}
		short, cancel := context.WithTimeout(call.ctx, time.Minute)
		page, err := call.recall(short, ref)
		cancel()
		if err != nil || page.Received == nil {
			t.Fatal("missing receipt", err)
		}
		s := tree.state
		seq := s.view.Seq
		original := s.shared.pendingRecalls[seq]
		clone := s.shared.clone()
		clone.pendingRecalls[seq].Refs[0] = "mutated"
		if original.Refs[0] != ref.Ref {
			t.Fatal("pending references alias a trial replay")
		}
		bad := []recallRecord{original, original, original, original, original, original, original, original}
		bad[0].TaskID = session.NewID()
		bad[1].RunID = session.NewID()
		bad[2].BackendRef = session.NewID()
		bad[3].StartSeq++
		bad[4].Refs = []string{ref.Ref, ref.Ref}
		bad[5].Refs = []string{"1:2:1"}
		bad[6].Refs = []string{fmt.Sprintf("%d:%d:1", original.StartSeq, original.StartSeq)}
		bad[7].Refs = nil
		for i, row := range bad {
			if _, err := s.project(seq+1, row, c.history); err == nil {
				t.Fatal("accepted forged exposure", i)
			}
		}
		if _, err := s.project(seq+1, receivedRecord{seq - 1}, c.history); err == nil {
			t.Fatal("accepted forged receipt")
		}
		if page.Received() != nil || page.Received() == nil {
			t.Fatal("short context outlived tool or duplicate received")
		}
		if _, err := s.project(s.view.Seq+1, receivedRecord{seq}, c.history); err == nil {
			t.Fatal("accepted duplicate receipt")
		}
		timed, cancel := context.WithTimeout(call.ctx, 250*time.Millisecond)
		defer cancel()
		expiring, err := call.recall(timed, ref)
		if err != nil || expiring.Received == nil {
			t.Fatal("missing timed result", err)
		}
		<-timed.Done()
		if expiring.Received() == nil {
			t.Fatal("accepted receipt beyond original tool deadline")
		}
		late, err = call.recall(call.ctx, ref)
		if err != nil || late.Received == nil {
			t.Fatal(err)
		}
		if err := call.progress(driver.ResumePoint{LastMessageID: 3, NativeSHA256: strings.Repeat("a", 64)}); err != nil {
			t.Fatal(err)
		}
		if late.Received() == nil {
			t.Fatal("late receipt accepted after progress")
		}
		if _, err := call.recall(call.ctx, ref); err == nil {
			t.Fatal("new query accepted after progress")
		}
	})
	requireStatus(t, c, localipc.RunParams(second), completed)
	if tree.state.shared.pendingRecalls != nil || late.Received() == nil {
		t.Fatal("pending receipt survived root retirement")
	}
	third := recallRun(t, c, calls, dir, first.TreeID, "empty pages", func(call driverCall) {
		for range maxRecallQueries {
			if p, err := call.recall(call.ctx, driver.RecallArgs{Keyword: "no matches"}); err != nil || p.Received != nil {
				t.Fatal(err)
			}
		}
		if p, err := call.recall(call.ctx, ref); err == nil || p.JSON != "" {
			t.Fatal("empty pages escaped the budget")
		}
	})
	requireStatus(t, c, localipc.RunParams(third), completed)
	cancelledRun := recallRun(t, c, calls, dir, first.TreeID, "cancel", func(call driverCall) {
		page, err := call.recall(call.ctx, ref)
		if err != nil || page.Received == nil {
			t.Fatal("did not reset query budget", err)
		}
		if err := c.CancelRun(localipc.RunParams{TreeID: first.TreeID, RunID: call.tasks.Parent.RunID}); err != nil {
			t.Fatal(err)
		}
		if page.Received() == nil {
			t.Fatal("receipt after cancel")
		}
	})
	requireStatus(t, c, localipc.RunParams(cancelledRun), cancelled)
	if countMethod(eventKinds(readTree(t, log, first.TreeID)), contextReceived) != 1 {
		t.Fatal("unexpected receipts")
	}
}
