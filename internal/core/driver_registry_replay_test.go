package core

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestInjectedOfficialChildAdmissionReplaysWithoutExecutor(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(3, 16, 0))
	const ref = " fixture/会話 "
	validRef := func(value string) bool { return value == ref }
	backend := &countingDriver{caps: driver.Capabilities{Modes: []driver.Mode{driver.Agent}, Effects: driver.MutatingEffects, CanBeChild: true}}
	h := &reportingStartHandle{countingHandle: countingHandle{backend: backend, ref: ref}}
	child := testAdapter("fixture-official", reportingStartDriver{backend, h})
	child.kind, child.validRef = officialDriver, validRef
	history := v2DriverRules{child.id: {official: true, canBeChild: true, validRef: validRef}}
	calls := make(chan driverCall, 1)
	log := historyDiskLog(t, config)
	hot := startRegistryCore(t, config, startOptions{
		log: log, history: history, drivers: []driverAdapter{child}, factory: registryTestEngine(calls),
	})
	run, root, finish := startTaskTreeRun(t, hot, calls, localipc.StartTurnParams{Workspace: dir})
	results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: taskSpec(child.id, driver.Agent), Prompt: "child"}})
	finish()
	if err != nil || len(results) != 1 || results[0].Err != nil || results[0].Node.Selection.BackendRef != ref {
		t.Fatalf("official dispatch = %+v, %v", results, err)
	}
	waitTaskLease(t, hot, run)
	rows := readTree(t, log, run.TreeID)
	admitted, err := decodeTreeRecord(rows[2])
	if err != nil || rows[2].Type != taskAdmitted || admitted.(taskAdmissionRecord).Selection.BackendRef != "" {
		t.Fatalf("expected an unbound admission: %+v, %v", admitted, err)
	}
	capture := func(c *Core) (localipc.RootViewResult, localipc.RootHistoryResult) {
		t.Helper()
		requireStatus(t, c, localipc.RunParams(run), completed)
		view, err := c.RootView(localipc.RootViewParams{TreeID: run.TreeID, Workspace: dir})
		if err != nil || view.RootView.HeadSeq != int64(len(rows)) || len(view.RootView.TreeState) != 2 ||
			view.RootView.TreeState[1].State != completed {
			t.Fatalf("root view = %+v, %v", view, err)
		}
		page, err := c.RootHistory(t.Context(), localipc.RootHistoryParams{
			TreeID: run.TreeID, Workspace: dir, HeadSeq: view.RootView.HeadSeq, RunID: run.RunID,
		})
		if err != nil || len(page.RootHistory.Records) != 2 {
			t.Fatalf("root history = %+v, %v", page, err)
		}
		return view, page
	}
	wantView, wantPage := capture(hot)
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	cold := startRegistryCore(t, config, startOptions{log: historyDiskLog(t, config), history: history, factory: noACPBackend(t)})
	view, page := capture(cold)
	if !reflect.DeepEqual(view, wantView) || !reflect.DeepEqual(page, wantPage) {
		t.Fatalf("cold projection changed: %+v, %+v", view, page)
	}
	unknown := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	_, err = unknown.Status(localipc.RunParams(run))
	requireCode(t, err, errStorage)
}

func TestRootScansValidateHistoricalReferencesWithoutProjection(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	history := v2DriverRules{"fixture": {official: true, validRef: func(ref string) bool { return ref == " valid " }}}
	for _, ref := range []string{"", "wrong", " valid "} {
		log := session.NewMemoryTreeLog()
		tree := session.NewID()
		start := rootViewRecordedStart(t, dir, tree)
		start.Selection.Driver, start.Selection.BackendRef = "fixture", ref
		appendSelectionTestRow(t, log, tree, 0, runStarted, start)
		c := startRegistryCore(t, config, startOptions{log: log, history: history})
		list, listErr := c.ListRoots(t.Context(), localipc.ListRootsParams{Workspace: dir})
		latest, latestErr := c.LatestRootID(t.Context(), localipc.LatestRootParams{Workspace: dir})
		if ref == " valid " {
			if listErr != nil || latestErr != nil || len(list.Roots) != 1 || list.Roots[0].RootID != tree || latest.RootID != tree {
				t.Fatalf("valid reference rejected: %+v, %v, %+v, %v", list, listErr, latest, latestErr)
			}
		} else {
			requireCode(t, listErr, errStorage)
			requireCode(t, latestErr, errStorage)
		}
	}
}

func TestV2DriverReplayAndIPCVersionsWithoutExecutors(t *testing.T) {
	config, dir, tree, child := t.TempDir(), t.TempDir(), session.NewID(), session.NewID()
	source := acpJournalStart(t, config, dir, tree, driver.NativeID)
	target := acpJournalStart(t, config, dir, tree, codex.ID)
	target.Selection.Permission = driver.AllEffects
	handoff, err := driver.NewHandoff("committed handoff fixture")
	if err != nil {
		t.Fatal(err)
	}
	confirmed := handoffRecord{
		BaseSeq: 3, Source: rootBinding{Seq: 1, Selection: source.Selection}, Bytes: handoff.Bytes(), SHA256: handoff.SHA256(),
	}
	confirmation := func(row startRecord) *handoffRecord {
		h := confirmed
		h.ConfirmationSHA256 = h.digest(row.InstanceID, tree, row.Workspace, row.WorkspaceID, driver.Selection(row.Selection), row.PromptLanguage)
		return &h
	}
	target.Handoff = confirmation(target)
	receipt := handoffReceiptRecord{RunID: target.RunID, TaskID: tree, StartSeq: 4, BackendRef: target.Selection.BackendRef, SHA256: handoff.SHA256()}
	leaf := acpJournalStart(t, config, dir, tree, claude.ID)
	leaf.Selection.Permission = driver.AllEffects
	admission := taskAdmissionRecord{
		RunID: target.RunID, TaskID: child, ParentID: tree, ParentSeq: 4, Depth: 1,
		Op: "create", Source: hostTask, Selection: leaf.Selection,
		SampledAt: utcTime(time.Now().UTC()), Remaining: *target.Budget, Budget: *target.Budget, WorktreeMode: inheritWorktree,
	}
	admission.Selection.BackendRef = ""
	childStart := outputRecord{RunID: target.RunID, AdmissionSeq: new(int64(7)), Selection: leaf.Selection, Rules: leaf.Rules,
		Event: driver.Event{Type: "task_start", TaskID: child, Text: driver.RoleGeneral}}
	childEnd := outputRecord{RunID: target.RunID, AdmissionSeq: childStart.AdmissionSeq, ReclaimScope: proctree.Tree,
		Event: driver.Event{Type: "task_end", TaskID: child, Text: completed, State: driver.TaskCompleted}}
	finish := finishRecord{RunID: target.RunID, State: completed, ReclaimScope: proctree.Tree}
	rows := []session.TreeEvent{
		claudeRow(t, runStarted, source),
		claudeRow(t, taskState, taskStateRecord{RunID: source.RunID, TaskID: tree, Seq: 1, State: running}),
		claudeRow(t, runFinished, finishRecord{RunID: source.RunID, State: completed}),
		claudeRow(t, runStarted, target),
		claudeRow(t, taskState, taskStateRecord{RunID: target.RunID, TaskID: tree, Seq: 4, State: running}),
		claudeRow(t, handoffApplied, receipt),
		claudeRow(t, taskAdmitted, admission),
		claudeRow(t, taskState, taskStateRecord{RunID: target.RunID, TaskID: tree, Seq: 4, State: waiting, Children: []int64{7}}),
		claudeRow(t, driverOutput, childStart),
		claudeRow(t, driverOutput, childEnd),
		claudeRow(t, taskState, taskStateRecord{RunID: target.RunID, TaskID: tree, Seq: 4, State: running}),
		claudeRow(t, driverOutput, outputRecord{RunID: target.RunID, Event: driver.Event{Type: "assistant_end", Text: "committed target reply"}}),
		claudeRow(t, runFinished, finish),
	}
	open := func(t *testing.T, log treeLog, offline bool) (*Core, *testListener) {
		t.Helper()
		listener := newTestListener()
		c := startTestCore(t, config, listener, log, func(context.Context, string, string, agent.OpenOptions) (workspaceEngine, error) {
			t.Error("read-only replay opened the Native Engine")
			return nil, errors.New("unexpected Engine")
		})
		if offline {
			delete(c.drivers, codex.ID)
			delete(c.drivers, claude.ID)
			delete(c.drivers, acp.ID)
		}
		return c, listener
	}
	run := localipc.RunParams{TreeID: tree, RunID: target.RunID}
	root := localipc.RootViewParams{TreeID: tree, Workspace: dir}
	type queries struct {
		status  localipc.StatusResult
		handoff localipc.TurnHandoffResult
		root    localipc.RootViewSnapshot
		history localipc.RootHistoryPage
	}
	capture := func(c *Core, listener *testListener) queries {
		unsupported := func(id string, err error) {
			t.Helper()
			if err != (localipc.Error{RequestID: id, Code: "unsupported_command"}) {
				t.Fatalf("version gate for %s = %v", id, err)
			}
		}
		latest := localipc.LatestRootParams{Workspace: dir}
		preCLI := versionedPeer(t, listener, 5, localipc.LatestRoot)
		unsupported("old-latest", preCLI.LatestRoot("old-latest", latest))
		cli := versionedPeer(t, listener, 6, "tree", localipc.TurnSelection, localipc.TurnRules, localipc.HumanInteractions, localipc.LatestRoot)
		if cli.Negotiated().Minor != 6 {
			t.Fatalf("CLI negotiated %+v", cli.Negotiated())
		}
		if got := resultWire[localipc.LatestRootResult](t, callWire(t, cli, "latest", localipc.LatestRoot, latest), "latest"); got.RootID != tree {
			t.Fatalf("CLI latest root = %+v", got)
		}
		status := resultWire[localipc.StatusResult](t, callWire(t, cli, "status", "status", run), "status")
		list := localipc.ListRootsParams{Workspace: dir}
		history := localipc.RootHistoryParams{TreeID: tree, Workspace: dir, HeadSeq: int64(len(rows)), RunID: target.RunID}
		preTUI := versionedPeer(t, listener, 6, localipc.RootView, localipc.ListRoots, localipc.RootHistory)
		unsupported("old-view", preTUI.RootView("old-view", root))
		unsupported("old-list", preTUI.ListRoots("old-list", list))
		unsupported("old-history", preTUI.RootHistory("old-history", history))
		tui := versionedPeer(t, listener, 7, "tree", localipc.RootView, localipc.LatestRoot, localipc.ListRoots,
			localipc.TurnSelection, localipc.HumanInteractions, localipc.TurnHandoff, localipc.RootHistory)
		if tui.Negotiated().Minor != 7 {
			t.Fatalf("TUI negotiated %+v", tui.Negotiated())
		}
		listed := resultWire[localipc.ListRootsResult](t, callWire(t, tui, "list", localipc.ListRoots, list), "list")
		if len(listed.Roots) != 1 || listed.Roots[0].RootID != tree {
			t.Fatalf("TUI root list = %+v", listed)
		}
		h := resultWire[localipc.TurnHandoffResult](t, callWire(t, tui, "handoff", localipc.GetTurnHandoff, run), "handoff")
		if h.Handoff == nil || h.Handoff.State != localipc.HandoffApplied || h.Handoff.Effective.Selection.Driver != codex.ID {
			t.Fatalf("handoff = %+v", h.Handoff)
		}
		view := rootViewWire(t, tui, root)
		page := historyPage(t, tui, history)
		if status.State != completed || view.HeadSeq != int64(len(rows)) || len(view.TreeState) != 2 || len(page.Records) == 0 ||
			c.snapshot != nil || len(c.workspaces) != 0 {
			t.Fatalf("view or runtime state was wrong: status=%+v view=%+v history=%+v", status, view, page)
		}
		return queries{status, h, view, page}
	}
	log := cloneClaudeTree(t, tree, rows)
	online, l := open(t, log, false)
	want := capture(online, l)
	if err := online.Close(); err != nil {
		t.Fatal(err)
	}
	cold, l := open(t, log, true)
	if got := capture(cold, l); !reflect.DeepEqual(got, want) {
		t.Fatalf("removing executors changed the replay: %+v, want %+v", got, want)
	}
	_, err = cold.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "no executor", SessionID: &tree})
	requireCode(t, err, errBindingMissing)
	if cold.snapshot != nil || len(readTree(t, log, tree)) != len(rows) {
		t.Fatal("continuation of downed binding reached configuration or touched the tree")
	}
	badReceipt := receipt
	badReceipt.SHA256 = emptyRuleHash
	badParent := target
	badParent.Selection.Permission &^= driver.Task
	badParent.Handoff = confirmation(badParent)
	badRef := childStart
	badRef.Selection.BackendRef = "not-a-thread-reference"
	badChild := admission
	badChild.Selection = acpJournalStart(t, config, dir, tree, acp.ID).Selection
	badChild.Selection.BackendRef = ""
	badHandoff := target
	acpStart := acpJournalStart(t, config, dir, tree, acp.ID)
	badHandoff.Selection = acpStart.Selection
	badHandoff.Handoff = confirmation(badHandoff)
	badUsage := finish
	badUsage.Usage = &providerapi.Usage{InputTokens: 1, TotalTokens: 1}
	for _, tc := range []struct {
		name  string
		at    int
		row   session.TreeEvent
		extra string
	}{
		{"receipt", 5, claudeRow(t, handoffApplied, badReceipt), "handoff receipt"},
		{"parent permission", 3, claudeRow(t, runStarted, badParent), "task permissions"},
		{"child reference", 8, claudeRow(t, driverOutput, badRef), "incompatible official binding"},
		{"ACP child", 6, claudeRow(t, taskAdmitted, badChild), "ACP cannot be admitted"},
		{"ACP handoff without profile", 3, claudeRow(t, runStarted, badHandoff), "ACP handoff requires a verified profile and empty rules"},
		{"terminal usage", 12, claudeRow(t, runFinished, badUsage), "finish usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			damaged := slices.Clone(rows)
			damaged[tc.at] = tc.row
			core, _ := open(t, cloneClaudeTree(t, tree, damaged), true)
			_, err := core.Status(run)
			requireCode(t, err, errStorage)
			if !strings.Contains(err.Error(), tc.extra) {
				t.Fatalf("corruption rejected at unexpected invariant: %v", err)
			}
		})
	}
	t.Run("ACP usage", func(t *testing.T) {
		usage := driver.Event{Type: "usage", Usage: &providerapi.Usage{InputTokens: 1, TotalTokens: 1}}
		acpRows := []session.TreeEvent{
			claudeRow(t, runStarted, acpStart),
			claudeRow(t, taskState, taskStateRecord{RunID: acpStart.RunID, TaskID: tree, Seq: 1, State: running}),
			claudeRow(t, driverOutput, outputRecord{RunID: acpStart.RunID, Event: usage}),
		}
		core, _ := open(t, cloneClaudeTree(t, tree, acpRows), true)
		_, err := core.Status(localipc.RunParams{TreeID: tree, RunID: acpStart.RunID})
		requireCode(t, err, errStorage)
	})
}
