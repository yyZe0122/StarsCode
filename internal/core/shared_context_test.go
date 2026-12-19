package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func sharedTestRun(t *testing.T, c *Core, calls <-chan driverCall, dir, id, input string, emit func(driverCall)) localipc.StartTurnResult {
	t.Helper()
	p := localipc.StartTurnParams{Workspace: dir, Input: input}
	if id != "" {
		p.SessionID = &id
	}
	run, err := c.StartTurn(p)
	if err != nil {
		t.Fatal(err)
	}
	call := <-calls
	func() {
		defer func() { call.finish <- nil }()
		if emit != nil {
			emit(call)
		}
	}()
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	return run
}

func readSharedTestPage(t *testing.T, c *Core, p localipc.ReadSharedContextParams) localipc.SharedContextPage {
	t.Helper()
	got, err := c.ReadSharedContext(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got.SharedContext)
	var page localipc.SharedContextPage
	if err != nil || json.Unmarshal(raw, &page) != nil || page.Items == nil || !reflect.DeepEqual(page, got.SharedContext) {
		t.Fatalf("shared page failed strict round trip: %v", err)
	}
	return page
}

func TestSharedContextSettlementsAndPrivacy(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 16, 0))
	log := historyDiskLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "root request", func(call driverCall) {
		for _, path := range []string{"one.go", "two.go"} {
			call.emit(driver.Event{Type: "tool_start", Tool: "read", Text: "never use this argument " + path})
		}
		for _, path := range []string{"two.go", "one.go", "../other.go", "Authorization: Bearer forbidden"} {
			call.emit(driver.Event{Type: "tool_end", Tool: "read", Text: "raw contents", ToolEvidence: &driver.ToolEvidence{
				Kind: "read", State: completed, Path: path, SHA256: strings.Repeat("b", 64),
			}})
		}
		call.emit(driver.Event{Type: "tool_end", Tool: "shell", Text: "private shell output", ToolEvidence: &driver.ToolEvidence{
			Kind: "shell", State: failed, Reason: "nonzero_exit", ExitCode: new(33),
		}})
		call.emit(driver.Event{Type: "tool_end", Tool: "task", ToolEvidence: &driver.ToolEvidence{Kind: "other", State: "completed"}})
		for _, answer := range []string{"settled answer", "", "unsafe failed answer", "secret prefix" + strings.Repeat("a", 4096) + "\nAuthorization: Bearer blocked"} {
			results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "task request", Spec: taskSpec(driver.NativeID, driver.Agent),
				Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
					if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
						return "", err
					}
					opts.Emit(driver.Event{Type: "delta", Text: "progress only"})
					if answer != "" {
						opts.ChildFinal(answer)
					}
					if answer == "unsafe failed answer" {
						return "", errors.New("private failure")
					}
					return "ordinary accumulated answer", nil
				},
			}})
			if err != nil || len(results) != 1 || (results[0].Err != nil) != (answer == "unsafe failed answer") {
				t.Fatalf("unexpected child settlement: %v, %+v", err, results)
			}
		}
		call.emit(driver.Event{Type: "delta", Text: "root answer"})
	})
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: tree.state.view.Seq}
	hot := readSharedTestPage(t, c, p)
	if len(hot.Items) != 11 || hot.Items[1].Path != "two.go" || hot.Items[2].Path != "one.go" ||
		hot.Items[3].Path != "" || hot.Items[4].Path != "" || !strings.Contains(hot.Items[5].Excerpt, "exit=33") ||
		!strings.Contains(hot.Items[6].Excerpt, "settled answer") || hot.Items[7].Excerpt != "Child completed" || hot.Items[8].Excerpt != "Child failed" {
		t.Fatalf("wrong settlement order or detail: %+v", hot)
	}
	all, _ := json.Marshal(hot)
	for _, private := range []string{"private", "raw contents", "ordinary accumulated", "progress only", "unsafe failed", "secret prefix", "never use", "other.go", "forbidden"} {
		if bytes.Contains(all, []byte(private)) {
			t.Fatalf("shared private content %q", private)
		}
	}
	filtered := p
	filtered.Path, filtered.Keyword, filtered.RunID = "one.go", "SHA256", run.RunID
	if got := readSharedTestPage(t, c, filtered); !reflect.DeepEqual(got.Items, hot.Items[2:3]) {
		t.Fatalf("wrong filtered result: %+v", got)
	}
	filtered.Path = "../other.go"
	_, err := c.ReadSharedContext(t.Context(), filtered)
	requireCode(t, err, "invalid_path")
	for _, row := range readTree(t, log, run.TreeID) {
		if row.Type != driverOutput {
			continue
		}
		record, err := decodeTreeRecord(row)
		if err != nil {
			t.Fatal(err)
		}
		out := record.(outputRecord)
		if out.Shared == nil {
			continue
		}
		if out.Event.ToolEvidence != nil || bytes.Contains(row.Payload, []byte("settled answer")) || bytes.Contains(row.Payload, []byte("sha256=")) {
			t.Fatal("private body in event")
		}
		public, _, err := checkedTreePayload(treeProjection{TreeView: tree.state.view}, row.Type, out, row.Payload)
		if err != nil || bytes.Contains(public, []byte("shared")) || bytes.Contains(public, []byte("sha256")) {
			t.Fatal("private evidence in subscription")
		}
		if out.Shared.Input != nil {
			ref := out.Shared.Input.Ref
			_, err := c.HistoryInputRead(t.Context(), historyInputParams(dir, ParentRef{TreeID: run.TreeID, RunID: run.RunID, TaskID: ref.TaskID, Seq: row.Seq}))
			if err == nil {
				t.Fatal("regular input read dereferenced private settlement")
			}
		}
	}
	target := tree.state.selection
	target.Permission = 0
	body, plan, _, err := c.sharedDraft(tree.state, target, "open", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || strings.Contains(body, "settled answer") || strings.Contains(body, "exit=33") || !strings.Contains(body, "one.go") || plan.OmittedCount != 0 {
		t.Fatalf("permission intersection failed: %s, %v", body, err)
	}
	_, _, _, err = c.sharedDraft(tree.state, target, "open", "", localipc.HandoffContext{Include: []string{hot.Items[5].Ref}}, nil, driver.MaxHandoffBytes)
	requireCode(t, err, errInvalidShared)
	cold, _, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	if got := readSharedTestPage(t, cold, p); !reflect.DeepEqual(got, hot) {
		t.Fatal("cold evidence differed")
	}
}

func TestSharedContextExcludedPathsAndTargetFragments(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "visible"+strings.Repeat("a", 4096)+"secret-part", func(call driverCall) {
		call.emit(driver.Event{Type: "tool_end", Tool: "read", ToolEvidence: &driver.ToolEvidence{Kind: "read", State: completed, Path: "private/file.go"}})
	})
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: s.view.Seq}
	initial := readSharedTestPage(t, c, p)
	if len(initial.Items) != 3 || initial.Items[2].Path != "private/file.go" {
		t.Fatal("missing source data")
	}
	ref := initial.Items[2].Ref
	change := localipc.UpdateSharedContextParams{Workspace: dir, TreeID: run.TreeID, Ref: ref, BaseHeadSeq: p.HeadSeq, Op: "exclude"}
	if err := c.UpdateSharedContext(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	p.HeadSeq++
	if page := readSharedTestPage(t, c, p); page.Items[2].State != "excluded" || page.Items[2].Path != "" || page.Items[2].Excerpt != "" {
		t.Fatal("excluded file details were exposed")
	}
	p.Path = "private/file.go"
	if page := readSharedTestPage(t, c, p); len(page.Items) != 0 {
		t.Fatal("excluded file matched a path query")
	}
	change.BaseHeadSeq, change.Op = p.HeadSeq, "restore"
	if err := c.UpdateSharedContext(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	p.HeadSeq++
	if page := readSharedTestPage(t, c, p); len(page.Items) != 1 || page.Items[0].Ref != ref {
		t.Fatal("restored path unavailable")
	}
	target := s.selection
	s.applySharedDelivery(target, &sharedDelivery{Sent: []string{}, Skipped: []string{ref, initial.Items[1].Ref}})
	p.Target = &localipc.SharedContextTarget{Driver: target.Driver, Model: target.Model, Action: "resume", Mode: string(target.RequestedMode)}
	if page := readSharedTestPage(t, c, p); len(page.Items) != 0 {
		t.Fatal("target-excluded file matched a path query")
	}
	p.Path = ""
	page := readSharedTestPage(t, c, p)
	if len(page.Items) != 3 || !strings.Contains(page.Items[0].Excerpt, "visible") || page.Items[0].State != "known" ||
		page.Items[1].State != "excluded" || page.Items[1].Excerpt != "" || page.Items[2].Path != "" || page.Items[2].Excerpt != "" {
		t.Fatalf("partial exclusion failed: %+v", page)
	}
	for _, p.Keyword = range []string{"secret-part", "private/file.go"} {
		if got := readSharedTestPage(t, c, p); len(got.Items) != 0 {
			t.Fatal("target-excluded text matched a keyword")
		}
	}
}

func TestSharedContextSensitiveSourcesAndTruncatedReply(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 16, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "sensitive prefix"+strings.Repeat("b", 4096)+"\nAuthorization: Bearer example", func(call driverCall) {
		call.emit(driver.Event{Type: "tool_end", Tool: "read", ToolEvidence: &driver.ToolEvidence{Kind: "read", State: completed, Path: "derived.go"}})
		call.emit(driver.Event{Type: "delta", Text: "derived reply"})
	})
	run = sharedTestRun(t, c, calls, dir, run.TreeID, "safe request", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "reply prefix" + strings.Repeat("a", partialTextLimit) + "\nAutho"})
		call.emit(driver.Event{Type: "delta", Text: "rization: Bearer blocked"})
	})
	run = sharedTestRun(t, c, calls, dir, run.TreeID, "another request", func(call driverCall) {
		results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "Authorization: Bearer private", Spec: taskSpec(driver.NativeID, driver.Agent),
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
				opts.ChildFinal("derived conclusion")
				return "progress", nil
			},
		}})
		if err != nil || results[0].Err != nil {
			t.Fatalf("dispatch: %v, %+v", err, results)
		}
		call.emit(driver.Event{Type: "delta", Text: "derived from child"})
	})
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	if got := readSharedTestPage(t, c, p); len(got.Items) != 2 || got.Items[0].Kind != "input" || got.Items[1].Kind != "input" {
		t.Fatalf("shared derived source: %+v", got)
	}
	for _, p.Keyword = range []string{"derived", "prefix", "missing"} {
		if got := readSharedTestPage(t, c, p); len(got.Items) != 0 || got.NextCursor != "" {
			t.Fatal("hidden source could be probed")
		}
	}
}

func TestSharedContextVersionEditsAndColdHead(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	log := historyDiskLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "request", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "proposed decision"})
	})
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	old := p
	warm, _, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	page := readSharedTestPage(t, warm, p)
	initial := page.Items[1]
	other := p
	other.Workspace = t.TempDir()
	_, err := c.ReadSharedContext(t.Context(), other)
	requireCode(t, err, errNotFound)
	change := localipc.UpdateSharedContextParams{Workspace: dir, TreeID: run.TreeID, BaseHeadSeq: p.HeadSeq, Op: "correct", Ref: initial.Ref, Text: "Authorization: Bearer blocked"}
	requireCode(t, c.UpdateSharedContext(t.Context(), change), "invalid_input")
	update := func(op, text string) {
		t.Helper()
		change.Op, change.Text, change.BaseHeadSeq = op, text, p.HeadSeq
		if err := c.UpdateSharedContext(t.Context(), change); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		p.HeadSeq++
		page = readSharedTestPage(t, c, p)
	}
	update("pin", "")
	if !page.Items[1].Pinned || page.Items[1].Confirmed || page.Items[1].Ref != initial.Ref {
		t.Fatal("pin changed version or confirmed a proposal")
	}
	update("unpin", "")
	update("confirm", "")
	if page.Items[1].Pinned || !page.Items[1].Confirmed || page.Items[1].Ref == initial.Ref {
		t.Fatal("no new decision version")
	}
	change.BaseHeadSeq = p.HeadSeq
	requireCode(t, c.UpdateSharedContext(t.Context(), change), errInvalidShared)
	change.Ref = page.Items[1].Ref
	update("correct", "corrected decision")
	if page.Items[1].Ref == change.Ref || page.Items[1].Excerpt != "corrected decision" {
		t.Fatalf("correction did not supersede original: %+v", page)
	}
	change.Ref = page.Items[1].Ref
	correctionSeq := p.HeadSeq
	update("exclude", "")
	if page.Items[1].State != "excluded" || page.Items[1].Excerpt != "" || page.Items[1].Confirmed || page.Items[1].Ref != change.Ref {
		t.Fatal("global exclusion exposed its content or lost its reference")
	}
	query := p
	query.Keyword = "corrected"
	if got := readSharedTestPage(t, c, query); len(got.Items) != 0 {
		t.Fatal("global exclusion matched a search")
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	target := tree.state.selection
	_, _, _, err = c.sharedDraft(tree.state, target, "open", "", localipc.HandoffContext{Include: []string{change.Ref}}, nil, 4096)
	requireCode(t, err, errInvalidShared)
	update("restore", "")
	if err := c.RenameRoot(t.Context(), localipc.RenameRootParams{Workspace: dir, TreeID: run.TreeID, BaseHeadSeq: p.HeadSeq, Title: "First title"}); err != nil {
		t.Fatal(err)
	}
	p.HeadSeq++
	update("withdraw", "")
	if len(page.Items) != 1 || !tree.state.sharedWithdrawn(target) {
		t.Fatal("withdrawn source still visible or binding reusable")
	}
	requireCode(t, c.UpdateSharedContext(t.Context(), change), errHeadConflict)
	change.BaseHeadSeq = p.HeadSeq
	requireCode(t, c.UpdateSharedContext(t.Context(), change), errInvalidShared)
	_, err = warm.ReadSharedContext(t.Context(), old)
	requireCode(t, err, errHeadConflict)
	if got := readSharedTestPage(t, warm, p); !reflect.DeepEqual(got, page) {
		t.Fatalf("warm replay differs: %+v", got)
	}
	cold, _, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	if got := readSharedTestPage(t, cold, p); !reflect.DeepEqual(got, page) {
		t.Fatalf("cold replay differs: %+v", got)
	}
	coldTree := cold.tree(run.TreeID)
	defer cold.releaseTree(coldTree)
	if !coldTree.state.sharedWithdrawn(target) {
		t.Fatal("cold replay lost withdrawals")
	}
	requireSessionTitle(t, cold, dir, run.TreeID, p.HeadSeq, "First title")
	ref := ParentRef{TreeID: run.TreeID, TaskID: run.TreeID, RunID: run.RunID, Seq: correctionSeq}
	_, err = c.HistoryInputRead(t.Context(), historyInputParams(dir, ref))
	requireCode(t, err, errNotFound)
	for _, row := range readTree(t, log, run.TreeID) {
		if row.Type != contextChanged {
			continue
		}
		record, err := decodeTreeRecord(row)
		if err != nil || bytes.Contains(row.Payload, []byte("corrected decision")) {
			t.Fatal("exposed correction or invalid event")
		}
		public, _, err := checkedTreePayload(treeProjection{TreeView: tree.state.view}, row.Type, record, row.Payload)
		if err != nil || string(public) != "{}" {
			t.Fatalf("private change exposed: %v %s", err, public)
		}
	}
}

func TestSharedWithdrawalIndexCloneAndReplay(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	to, _ := leaveSharedCodex(t, f, c, l, peer)
	tree := c.tree(to.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	owner, recipient := s.firstRoot, s.selection
	other := owner
	other.Provider, other.Model = "alt", "alt/vendor/model"
	switched := recipient
	switched.Provider, switched.Model = "other", "other/new"

	for _, op := range []string{"correct", "exclude", "restore"} {
		change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: to.TreeID, BaseHeadSeq: s.view.Seq, Ref: s.shared.sources[1].reference(1), Op: op}
		if op == "correct" {
			change.Text = "updated context"
		}
		if err := c.UpdateSharedContext(t.Context(), change); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
	}
	src := s.shared.sources[1]
	if s.sharedState(src, 1, recipient) != "eligible" || !slices.Equal(s.shared.exposedBySource[1], []backendIdentity{identityOf(recipient)}) {
		t.Fatal("correction or restoration changed previous exposure or implied a new receipt")
	}
	trial := *s
	trial.shared = s.shared.clone()
	trial.applySharedDelivery(other, &sharedDelivery{Sent: []string{src.reference(1)}})
	trial.applyContextChange(s.view.Seq+1, contextChange{Ref: src.reference(1), Op: "withdraw"})
	if !trial.sharedWithdrawn(other) || !trial.sharedWithdrawn(recipient) || s.sharedWithdrawn(owner) ||
		len(s.shared.exposedBySource[1]) != 1 || s.shared.exposed[sharedExposure{identityOf(other), 1}] {
		t.Fatal("trial withdrawal or exposure leaked across projections")
	}

	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: to.TreeID, BaseHeadSeq: s.view.Seq, Ref: src.reference(1), Op: "withdraw"}
	if err := c.UpdateSharedContext(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cold, _, _ := f.open(t, f.log)
	taskTreeView(t, cold, to.TreeID)
	replayed := cold.tree(to.TreeID)
	defer cold.releaseTree(replayed)
	for _, state := range []*treeState{s, replayed.state} {
		if !state.sharedWithdrawn(owner) || !state.sharedWithdrawn(switched) || state.sharedWithdrawn(other) {
			t.Fatal("withdrawal lost the original thread or crossed official instances")
		}
	}
	if !reflect.DeepEqual(s.shared.exposedBySource, replayed.state.shared.exposedBySource) ||
		!reflect.DeepEqual(s.shared.withdrawnBackends, replayed.state.shared.withdrawnBackends) {
		t.Fatal("cold replay rebuilt different withdrawal indexes")
	}

	// Contradict the source evidence to catch scans on both hits and misses.
	probe := *s
	probe.shared.withdrawnBackends = map[backendIdentity]bool{identityOf(other): true}
	if !probe.sharedWithdrawn(other) || probe.sharedWithdrawn(owner) {
		t.Fatal("withdrawal lookup consulted history outside the backend index")
	}
}

func TestSharedContextRecentAndExplicitSelection(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	var run localipc.StartTurnResult
	for i := range 19 {
		run = sharedTestRun(t, c, calls, dir, run.TreeID, fmt.Sprintf("request %02d", i), func(call driverCall) {
			call.emit(driver.Event{Type: "delta", Text: "identical"})
		})
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: s.view.Seq}
	first := readSharedTestPage(t, c, p)
	if first.NextCursor == "" || len(first.Items) != 32 {
		t.Fatal("missing continuation")
	}
	p.Cursor = first.NextCursor
	last := readSharedTestPage(t, c, p)
	if len(last.Items) != 6 || last.NextCursor != "" {
		t.Fatal("wrong continuation page")
	}
	p.Keyword = "request 01"
	_, err := c.ReadSharedContext(t.Context(), p)
	requireCode(t, err, errInvalidHistoryCursor)
	p.Cursor = ""
	old := readSharedTestPage(t, c, p)
	if len(old.Items) != 1 || old.Items[0].Ref != first.Items[2].Ref {
		t.Fatal("old source not retrievable")
	}
	target := s.selection
	body, plan, delivery, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || !strings.Contains(body, "request 00") || strings.Contains(body, "request 01") || strings.Count(body, "identical") != 16 ||
		len(plan.Sent) != 33 || plan.OmittedCount != 5 || delivery.Edited || plan.Skipped == nil {
		t.Fatalf("wrong recent set: %+v %v", plan, err)
	}
	req := localipc.HandoffContext{Include: []string{old.Items[0].Ref}, Exclude: []string{first.Items[0].Ref}}
	body, plan, delivery, err = c.sharedDraft(s, target, "open", "", req, nil, driver.MaxHandoffBytes)
	if err != nil || !strings.Contains(body, "request 01") || strings.Contains(body, "request 00") || !slices.Equal(plan.Skipped, req.Exclude) {
		t.Fatalf("wrong explicit set: %+v %v", plan, err)
	}
	_, again, recomputed, err := c.sharedDraft(s, target, "open", "", req, &body, driver.MaxHandoffBytes)
	if err != nil || !reflect.DeepEqual(again, plan) || !reflect.DeepEqual(delivery, recomputed) {
		t.Fatal("round trip changed prepared manifest")
	}
	body, plan, _, err = c.sharedDraft(s, target, "resume", "", localipc.HandoffContext{}, nil, 1024)
	if err != nil || body != sharedEmpty || plan.Sent == nil || len(plan.Sent) != 0 || plan.OmittedCount != 0 {
		t.Fatalf("unnecessary self re-delivery: %q %+v %v", body, plan, err)
	}
}

func TestSharedContextKeepsCodeAndCommands(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	log := historyDiskLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	code := "\n```go\n" + "private-code\n" + "```\ntrailing lines"
	run := sharedTestRun(t, c, calls, dir, "", "请修这个问题"+code, func(call driverCall) {
		results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "review", Spec: taskSpec(driver.NativeID, driver.Agent),
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
				opts.ChildFinal("验证已通过\r\n$ go test ./...\nprivate output")
				return "ordinary child output", nil
			},
		}})
		if err != nil || results[0].Err != nil {
			t.Fatalf("dispatch failed: %v %+v", err, results)
		}
		call.emit(driver.Event{Type: "delta", Text: "修复了空指针" + code})
	})
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: tree.state.view.Seq}
	hot := readSharedTestPage(t, c, p)
	if len(hot.Items) != 3 {
		t.Fatalf("ordinary prose disappeared: %+v", hot)
	}
	for i, prefix := range []string{"请修这个问题" + code, "验证已通过\r\n$ go test ./...\nprivate output", "修复了空指针" + code} {
		if !strings.Contains(hot.Items[i].Excerpt, prefix) {
			t.Fatalf("missing conversation text: %+v", hot.Items[i])
		}
	}
	body, plan, _, err := c.sharedDraft(tree.state, tree.state.selection, "open", "", localipc.HandoffContext{}, nil, 4096)
	if err != nil || len(plan.Sent) != 3 || !strings.Contains(body, "private-code") || !strings.Contains(body, "go test") || !strings.Contains(body, "trailing lines") {
		t.Fatalf("missing code or command: %v %s", err, body)
	}
	cold, _, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	if got := readSharedTestPage(t, cold, p); !reflect.DeepEqual(got, hot) {
		t.Fatal("cold filtered references differed")
	}
	run = sharedTestRun(t, c, calls, dir, run.TreeID, "do not share"+code+"\nAuthorization: Bearer blocked", nil)
	p.HeadSeq, p.RunID = taskTreeView(t, c, run.TreeID).Seq, run.RunID
	if got := readSharedTestPage(t, c, p); len(got.Items) != 0 {
		t.Fatal("prose retained before a sensitive suffix")
	}
}

func TestSharedContextUTF8PartsAndBudget(t *testing.T) {
	for _, size := range []int{4093, 4095, 4096, 4097, 8192, 12284, driver.MaxHandoffBytes} {
		text := strings.Repeat("x", size%4) + strings.Repeat("🌟", size/4)
		parts := sharedParts(text)
		if strings.Join(parts, "") != text || len(parts) != sharedPartCount(size) {
			t.Fatal("part count or content mismatch")
		}
		for _, part := range parts {
			if part == "" || len(part) > 4096 || !utf8.ValidString(part) {
				t.Fatal("invalid part")
			}
		}
	}
}
