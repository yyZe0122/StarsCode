package core

import (
	"bytes"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestTreeWorkflowControlReplay(t *testing.T) {
	id, log, listener := session.NewID(), session.NewMemoryTreeLog(), newTestListener()
	hot := startTestCore(t, t.TempDir(), listener, log, noACPBackend(t))
	tree := hot.tree(id)
	defer hot.releaseTree(tree)
	tree.state = emptyTree(id)
	s := tree.state
	commit := func(c *Core, typ string, row any) error {
		tree.mu.Lock()
		defer tree.mu.Unlock()
		return c.commit(t.Context(), tree, typ, row)
	}
	write := func(typ string, row any) {
		t.Helper()
		if err := commit(hot, typ, row); err != nil {
			t.Fatalf("%s at %d: %v", typ, s.view.Seq+1, err)
		}
	}
	root, child, rules := workflowTreeFixture(t, id)
	root.InstanceID = hot.instance
	write(runStarted, root)
	slot := taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}
	write(taskState, slot)
	out := []workflow.Output{{PortID: "doc", TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 7}}
	write(workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: out})
	root.WorkflowVersion, root.WorkflowRef, root.WorkflowDigest, root.WorkflowGraph = 0, workflow.Ref{}, "", nil
	root.Input = &inputRecord{Kind: inputUser, State: inputUnrecorded}
	for _, target := range []string{"star", "write"} {
		write(taskCancel, taskCancelRecord{RunID: root.RunID, TaskID: id, Seq: slot.Seq, Reason: cancelRun})
		write(runFinished, finishRecord{RunID: root.RunID, State: cancelled})
		control := workflow.Control{Action: "amend", PendingID: s.workflow.PendingID(), ExpectedStateSeq: s.workflow.StateSeq,
			NodeID: target, Model: "other/model", InputSHA256: strings.Repeat("b", 64), InputBytes: 10}
		a, err := s.workflow.ControlAttempt(control)
		if err != nil {
			t.Fatal(err)
		}
		root.RunID, root.WorkflowControl = session.NewID(), &control
		slot.Seq, slot.RunID = s.view.Seq+1, root.RunID
		root.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: id, Seq: slot.Seq}, a)
		// The previous selection is wrong both for the override and for
		// the next supervisor, which must return to the original model.
		projectProfileRow(t, s, runStarted, root, false)
		root.Selection = selectionRecord(s.firstRoot)
		if target == "star" {
			root.Selection.Provider, root.Selection.Model = "other", control.Model
		}
		write(runStarted, root)
		write(taskState, slot)
	}
	a, err := s.workflow.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	seq := s.view.Seq + 1
	child.RunID, child.ParentSeq = root.RunID, slot.Seq
	child.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: seq}, a)
	projectProfileRow(t, s, taskAdmitted, child, false)
	child.Selection.Provider, child.Selection.Model = "other", "other/model"
	write(taskAdmitted, child)
	write(taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: slot.Seq, State: waiting, Children: []int64{seq}})
	write(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Selection: child.Selection, Rules: rules,
		Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}})
	lost := finishRecord{RunID: root.RunID, State: failed, WorkflowResolution: &workflow.Resolution{
		PendingID: s.workflow.LostPendingID(s.instance), ExpectedStateSeq: s.workflow.StateSeq, Confirmed: true}}
	view, _, err := s.projectRow(s.view.Seq+1, lost, hot.history, true)
	if err != nil || view.TreeState[1].State != failed || view.workflow.Nodes["write"].Status != failed ||
		s.calls[child.TaskID].state != running || s.checkWorkflowControlModel(*root.WorkflowControl) == nil {
		t.Fatalf("lost child or first binding projected incorrectly: %v", err)
	}
	write(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Outputs: out,
		Event: driver.Event{Type: "task_end", TaskID: child.TaskID, State: driver.TaskCompleted}})
	write(taskState, slot)
	gate, err := s.workflow.NextGate("gate")
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRecord{RunID: root.RunID, TaskID: id, ID: strconv.FormatInt(s.view.Seq+1, 10),
		Kind: localipc.ApprovalKind, Lineage: []localipc.LineageEntry{{TaskID: id, AdmissionSeq: slot.Seq}}}
	write(interactionRequested, interactionRequestRecord{interactionRecord: request, Effects: new(driver.Permission), Gate: &gate})
	lost.WorkflowResolution.ExpectedStateSeq = s.workflow.StateSeq
	if err := commit(hot, runFinished, lost); !errors.Is(err, errWorkflowDecisionConflict) {
		t.Fatalf("resolved a same-generation run: %v", err)
	}
	restarted := startTestCore(t, t.TempDir(), newTestListener(), log, noACPBackend(t))
	clear(restarted.drivers)
	run := localipc.RunParams{TreeID: id, RunID: root.RunID}
	if _, err := restarted.Status(run); !errors.Is(err, errRunUnresolved) {
		t.Fatalf("wrong unresolved status: %v", err)
	}
	tree = restarted.tree(id)
	defer restarted.releaseTree(tree)
	s = tree.state
	forged := lost
	forged.WorkflowResolution = new(*lost.WorkflowResolution)
	forged.WorkflowResolution.Terminate = true
	forged.State = completed
	projectProfileRow(t, s, runFinished, forged, false)
	forged.State, forged.ReclaimScope = failed, "tree"
	projectProfileRow(t, s, runFinished, forged, false)
	if err := commit(restarted, runFinished, lost); err != nil {
		t.Fatal(err)
	}
	if len(s.view.Pending) != 0 || s.calls[id].interaction.ID != "" || s.workflow.Nodes["gate"].Status != cancelled ||
		!s.workflow.Nodes["write"].Valid || s.workflow.TotalAttempts != 4 || s.workflow.PendingID() == "" {
		t.Fatal("lost resolution failed to preserve the result or withdraw the gate")
	}
	projectProfileRow(t, s, interactionAnswered, interactionAnswerRecord{interactionRecord: request, Decision: new(driver.Allow)}, false)
	stop := workflowTerminatedRecord{Control: workflow.Control{Action: "terminate", PendingID: s.workflow.PendingID(), ExpectedStateSeq: s.workflow.StateSeq}}
	if err := commit(restarted, workflowTerminated, stop); err != nil {
		t.Fatal(err)
	}
	projectProfileRow(t, s, workflowTerminated, stop, false)
	if err := commit(restarted, rootRenamed, renameRecord{Title: "stopped"}); err != nil {
		t.Fatal(err)
	}
	index := indexedSession{TreeSummary: session.TreeSummary{TreeID: id}, headSeq: s.view.Seq}
	if title, err := restarted.renamedTitle(t.Context(), index); err != nil || title != "stopped" {
		t.Fatalf("rename after termination: %q, %v", title, err)
	}
	requireStatus(t, hot, run, failed)
	if !s.workflow.Terminated || !reflect.DeepEqual(hot.trees[id].state.workflow, s.workflow) || restarted.snapshot != nil {
		t.Fatal("incremental replay disagreed with cold settlement")
	}
	peer := versionedPeer(t, listener, 6, "tree")
	subscribeWire(t, peer, "events", id, 0)
	for _, row := range readTree(t, log, id) {
		got := readWire(t, peer).(localipc.Event).Event
		if got.Seq != row.Seq || bytes.Contains(got.Payload, []byte("workflow_")) || bytes.Contains(got.Payload, []byte("pending_id")) ||
			row.Type == workflowTerminated && string(got.Payload) != "{}" {
			t.Fatalf("private payload or missing event at %d", row.Seq)
		}
	}
}
