package core

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowViewIPC(t *testing.T) {
	config, id, log, l := t.TempDir(), session.NewID(), memorySQLite(t), newTestListener()
	root, child, rules := workflowControlFixture(t, config, id)
	c := startTestCore(t, config, l, log, noACPBackend(t))
	root.InstanceID = c.instance
	g := root.WorkflowGraph
	for i := range 28 { // Put the state item on a second page.
		key := fmt.Sprintf("z%02d", i)
		g.Nodes = append(g.Nodes, workflow.Node{NodeID: key, Kind: workflow.HumanGate, Required: new(false)})
		g.Edges = append(g.Edges, workflow.Edge{EdgeID: key, Kind: workflow.Precedes, From: "star", To: key})
	}
	slot := taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	appendSelectionTestRow(t, log, id, 1, taskState, slot)
	appendSelectionTestRow(t, log, id, 2, driverOutput, outputRecord{RunID: root.RunID, Event: driver.Event{Type: "delta", Text: "PRIVATE"}})
	peer := versionedPeer(t, l, localipc.GroupWorkflows)
	p := localipc.WorkflowViewParams{Workspace: root.Workspace, TreeID: id}
	read := func(peer *localipc.Client, p localipc.WorkflowViewParams) localipc.WorkflowPage {
		t.Helper()
		return resultWire[localipc.WorkflowViewResult](t, callWire(t, peer, "v", localipc.WorkflowView, p), "v").WorkflowView
	}
	first := read(peer, p)
	if first.NextAfterKey == "" || first.HeadSeq != 3 || first.StateSeq != 1 {
		t.Fatal("missing fixed page boundary")
	}
	out := []workflow.Output{{PortID: "doc", TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 7}}
	appendSelectionTestRow(t, log, id, 3, workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: out})
	p.HeadSeq, p.AfterKey = first.HeadSeq, first.NextAfterKey
	last := read(peer, p)
	items := make(map[string]localipc.WorkflowItem)
	apply := func(rows []localipc.WorkflowItem) {
		for _, item := range rows {
			if item.Deleted {
				delete(items, item.Key)
			} else {
				items[item.Key] = item
			}
		}
	}
	apply(first.Items)
	apply(last.Items)
	if last.HeadSeq != 3 || last.StateSeq != 1 || !items["state"].State.CanSeed || items["pending"].Pending != nil {
		t.Fatal("a later commit changed the fixed snapshot")
	}
	sub := localipc.WorkflowSubscribeParams{Workspace: root.Workspace, TreeID: id, AfterStateSeq: 2}
	sessionWireError(t, peer, "gap", localipc.WorkflowSubscribe, sub, "cursor_expired")
	sub.AfterStateSeq = 5
	sessionWireError(t, peer, "ahead", localipc.WorkflowSubscribe, sub, "cursor_ahead")
	sub.AfterStateSeq = first.StateSeq
	resultWire[localipc.WorkflowSubscribeResult](t, callWire(t, peer, "s", localipc.WorkflowSubscribe, sub), "s")
	advance := func(seqs ...int64) {
		t.Helper()
		for _, seq := range seqs {
			d := readWire(t, peer).(localipc.WorkflowDeltaFrame)
			if d.PrevStateSeq != sub.AfterStateSeq || d.StateSeq != seq || d.SubscriptionID != "s" {
				t.Fatalf("broken delta at %d: %+v", seq, d)
			}
			apply(d.Changes)
			sub.AfterStateSeq = seq
		}
	}
	advance(4) // Already confirmed between page one and subscription.
	tree := c.tree(id)
	defer c.releaseTree(tree)
	write := func(typ string, row any) {
		t.Helper()
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if err := c.commit(t.Context(), tree, typ, row); err != nil {
			t.Fatal(err)
		}
	}
	a, err := tree.state.workflow.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	seq := int64(5)
	child.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: seq}, a)
	write(taskAdmitted, child)
	write(taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: waiting, Children: []int64{seq}})
	write(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Selection: child.Selection, Rules: rules,
		Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}})
	write(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Outputs: out,
		Event: driver.Event{Type: "task_end", TaskID: child.TaskID, State: driver.TaskCompleted}})
	write(taskState, slot)
	gate, err := tree.state.workflow.NextGate("gate")
	if err != nil {
		t.Fatal(err)
	}
	req := interactionRecord{RunID: root.RunID, TaskID: id, ID: "10", Kind: localipc.ApprovalKind,
		Lineage: []localipc.LineageEntry{{TaskID: id, AdmissionSeq: 1}}}
	write(interactionRequested, interactionRequestRecord{interactionRecord: req, Effects: new(driver.Permission), Gate: &gate})
	write(interactionAnswered, interactionAnswerRecord{interactionRecord: req, Decision: new(driver.Deny)})
	write(taskState, slot)
	write(workflowReworked, workflowReworkRecord{Root: root.WorkflowAttempt.Call, EdgeID: "redo", ReviewSeq: 11})
	advance(5, 8, 10, 11, 13)
	if n := items["node/write"].Node; n.Valid || n.Status != workflow.NodeInvalidated || n.OutputAttemptNo != 1 ||
		!items["edge/read"].Edge.Traversed || items["edge/redo"].Edge.Reworks != 1 || items["node/gate"].Node.ReviewSeq != 0 {
		t.Fatal("lost traversal, invalidation or review consumption")
	}
	write(taskCancel, taskCancelRecord{RunID: root.RunID, TaskID: id, Seq: 1, Reason: cancelRun})
	write(runFinished, finishRecord{RunID: root.RunID, State: cancelled})
	write(rootRenamed, renameRecord{Title: "renamed"})
	advance(14, 15)
	pending := items["pending"].Pending
	if pending.Reason != workflow.RunCancelled || !slices.Contains(pending.Actions, "redirect") || items["state"].State.RemainingAttempts != 2 {
		t.Fatal("wrong decision or reserved budget reported as spent")
	}
	if err := c.WorkflowDecide(localipc.WorkflowDecideParams{Workspace: root.Workspace, TreeID: id, PendingID: pending.PendingID,
		ExpectedStateSeq: 15, Action: "terminate"}); err != nil {
		t.Fatal(err)
	}
	advance(17)
	coldListener := newTestListener()
	cold := startTestCore(t, t.TempDir(), coldListener, log, noACPBackend(t))
	clear(cold.drivers)
	other := versionedPeer(t, coldListener, localipc.GroupWorkflows)
	sessionWireError(t, other, "old", localipc.WorkflowSubscribe, localipc.WorkflowSubscribeParams{
		Workspace: root.Workspace, TreeID: id, AfterStateSeq: 15}, "cursor_expired")
	p.HeadSeq = 16
	if old := read(other, p); old.StateSeq != 15 || old.Items[0].Pending.PendingID != pending.PendingID {
		t.Fatal("old page did not replay the pre-termination decision")
	}
	var rebuilt []localipc.WorkflowItem
	for _, key := range slices.Sorted(maps.Keys(items)) {
		rebuilt = append(rebuilt, items[key])
	}
	p.HeadSeq, p.AfterKey = 0, ""
	fresh := read(other, p)
	p.HeadSeq, p.AfterKey = fresh.HeadSeq, fresh.NextAfterKey
	if fresh.StateSeq != 17 || !items["state"].State.Terminated || items["pending"].Pending != nil || cold.snapshot != nil ||
		!reflect.DeepEqual(rebuilt, append(fresh.Items, read(other, p).Items...)) {
		t.Fatal("snapshot plus deltas disagrees with cold re-fetch")
	}
}

func TestWorkflowViewLostAndDeleted(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	item, err := nativeV2Store(t, config).Create(t.Context(), session.Session{Workspace: dir, Mode: session.Agent, Model: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	log := historyDiskLog(t, config)
	root, _, _ := workflowControlFixture(t, config, item.ID)
	w := latestRootStart(t, dir)
	root.Workspace, root.WorkspaceID = w.Workspace, w.WorkspaceID
	appendSelectionTestRow(t, log, item.ID, 0, runStarted, root)
	c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := localipc.WorkflowViewParams{Workspace: t.TempDir(), TreeID: item.ID}
	_, err = c.WorkflowView(ctx, p)
	requireCode(t, err, errNotFound)
	p.Workspace = dir
	v, err := c.WorkflowView(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: item.ID})
	requireCode(t, err, errRunUnresolved)
	pending := v.WorkflowView.Items[len(v.WorkflowView.Items)-2].Pending
	if pending.Kind != "lost_run" || !slices.Equal(pending.Actions, []string{"resolve_run"}) {
		t.Fatal("missing lost run decision")
	}
	requireCode(t, c.ResolveRootRun(ctx, localipc.ResolveRootRunParams{
		Workspace: dir, TreeID: item.ID, BaseHeadSeq: 1, State: failed, Confirmed: true,
	}), errNotFound)
	sub := localipc.WorkflowSubscribeParams{Workspace: dir, TreeID: item.ID, AfterStateSeq: 1}
	stream, err := c.WorkflowSubscribe(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := stream.Next(stopped); err != context.Canceled {
		t.Fatal("cancelled read kept waiting", err)
	}
	if err := c.WorkflowResolveRun(localipc.WorkflowResolveRunParams{Workspace: dir, TreeID: item.ID, RunID: root.RunID,
		PendingID: pending.PendingID, ExpectedStateSeq: 1, State: failed, Confirmed: true, Terminate: true}); err != nil {
		t.Fatal(err)
	}
	d, err := stream.Next(ctx)
	if err != nil || d.StateSeq != 2 || !slices.Contains(d.Changes, localipc.WorkflowItem{Key: "pending", Deleted: true}) {
		t.Fatal("lost run did not settle", err)
	}
	deletion := archiveForDelete(t, c, localipc.DeleteRootParams{Workspace: dir, TreeID: item.ID, BaseHeadSeq: 2})
	done := make(chan error, 1)
	go func() { _, err := stream.Next(ctx); done <- err }()
	if err := c.DeleteRoot(ctx, deletion); err != nil {
		t.Fatal(err)
	}
	requireCode(t, <-done, errNotFound)
	_, err = c.WorkflowSubscribe(ctx, sub)
	requireCode(t, err, errNotFound)
}
