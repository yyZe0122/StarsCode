package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func workflowTreeFixture(t *testing.T, id string) (startRecord, taskAdmissionRecord, *rulesRecord) {
	t.Helper()
	root, child := treeInputFixture(t, id, 1)
	star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
	root.Profile, root.Rules = treeProfileRecords(t, star, root.Selection, "", "")
	var rules *rulesRecord
	child.Profile, rules = treeProfileRecords(t, planet, child.Selection, "", "")
	child.Input = &inputRecord{Kind: inputDelegation, State: inputUnrecorded}
	port := []workflow.Port{{PortID: "doc", Modality: "text", TypeID: "draft"}}
	w := workflow.WorkflowV1{
		SchemaVersion: 1, WorkflowID: "article", DisplayName: "PRIVATE", State: workflow.Active,
		Nodes: []workflow.Node{
			{NodeID: "star", Kind: workflow.Star, ProfileRef: &root.Profile.Ref, Outputs: port},
			{NodeID: "write", Kind: workflow.Planet, ProfileRef: &child.Profile.Ref, Inputs: port, Outputs: port},
			{NodeID: "gate", Kind: workflow.HumanGate, Inputs: port},
		},
		Edges: []workflow.Edge{
			{EdgeID: "step", Kind: workflow.Delegate, From: "star", To: "write"},
			{EdgeID: "seed", Kind: workflow.Artifact, From: "star", To: "write", OutputPort: "doc", InputPort: "doc"},
			{EdgeID: "read", Kind: workflow.Artifact, From: "write", To: "gate", OutputPort: "doc", InputPort: "doc"},
			{EdgeID: "redo", Kind: workflow.Rework, From: "gate", To: "write", On: workflow.ChangesRequested, MaxReworks: 1},
		},
		TerminalIDs: []string{"gate"}, Limits: workflow.Limits{MaxTotalAttempts: 4, MaxReworksPerEdge: 1},
	}
	graph, err := workflow.NewExecutionGraph(w, map[driver.ProfileRef]agentprofile.ProfileV1{root.Profile.Ref: star, child.Profile.Ref: planet})
	if err != nil {
		t.Fatal(err)
	}
	root.WorkflowVersion, root.WorkflowGraph, root.WorkflowDigest = workflowVersion, &graph, strings.Repeat("d", 64)
	root.WorkflowRef, err = w.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	root.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: id, Seq: 1}, workflow.Attempt{NodeID: "star", AttemptNo: 1})
	return root, child, rules
}

func TestTreeWorkflowCommitReplay(t *testing.T) {
	id, log, listener := session.NewID(), memorySQLite(t), newTestListener()
	root, child, rules := workflowTreeFixture(t, id)
	var tree *turnTree
	confirmed := false
	hook := logHook{SQLiteStore: log, append: func(ctx context.Context, key string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
		row, err := appendFixtureEvent(log, ctx, key, seq, typ, raw)
		if err == nil && typ == workflowReworked {
			return row, session.ErrTreeCommitUnknown
		}
		return row, err
	}, confirm: func(ctx context.Context, key string, row session.TreeEvent) (session.TreeEvent, error) {
		if tree.state.workflow.Reworks["redo"] != 0 || tree.state.view.Seq != row.Seq-1 || confirmed {
			t.Fatal("rework published before or more than once during confirmation")
		}
		confirmed = true
		return log.ConfirmEvent(ctx, key, row)
	}}
	hot := startTestCore(t, t.TempDir(), listener, hook, noACPBackend(t))
	tree = hot.tree(id)
	defer hot.releaseTree(tree)
	s := emptyTree(id)
	tree.state = s
	commit := func(typ string, record any) {
		t.Helper()
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if err := hot.commit(t.Context(), tree, typ, record); err != nil {
			t.Fatalf("%s at %d: %v", typ, s.view.Seq+1, err)
		}
	}
	bad := root
	bad.WorkflowDigest = "bad"
	projectProfileRow(t, s, runStarted, bad, false)
	bad = root
	bad.WorkflowAttempt = new(*root.WorkflowAttempt)
	bad.WorkflowAttempt.Call.Seq++
	projectProfileRow(t, s, runStarted, bad, false)
	commit(runStarted, root)
	slot := taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}
	commit(taskState, slot)
	// SQLite limits the encoded event payload to 256 KiB.
	large := outputRecord{RunID: root.RunID, Event: driver.Event{Type: "delta", Text: strings.Repeat("x", 256<<10)}}
	tree.mu.Lock()
	err := hot.commit(t.Context(), tree, driverOutput, large)
	tree.mu.Unlock()
	if len(claudeRow(t, driverOutput, large).Payload) <= 256<<10 || !errors.Is(err, session.ErrInvalidTreeInput) || tree.problem != nil {
		t.Fatalf("bad payload rejection: %v", err)
	}
	for _, kind := range []string{"tool_start", "tool_progress", "tool_end"} {
		commit(driverOutput, outputRecord{RunID: root.RunID, Event: driver.Event{Type: kind, Tool: "task", Text: "PRIVATE"}})
	}
	if s.workflow.StateSeq != 1 || s.workflow.HeadSeq != 5 || s.workflow.TotalAttempts != 1 {
		t.Fatal("ordinary rows changed the workflow")
	}
	out := []workflow.Output{{PortID: "doc", TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 7}}
	commit(workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: out})
	commit(runFinished, finishRecord{RunID: root.RunID, State: completed})
	root.WorkflowVersion, root.WorkflowRef, root.WorkflowDigest, root.WorkflowGraph = 0, workflow.Ref{}, "", nil
	root.RunID, root.Input = session.NewID(), &inputRecord{Kind: inputUser, State: inputUnrecorded}
	projectProfileRow(t, s, runStarted, root, false)
	root.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: id, Seq: s.view.Seq + 1}, workflow.Attempt{NodeID: "star", AttemptNo: 2})
	bad = root
	bad.PromptLanguage = "zh"
	projectProfileRow(t, s, runStarted, bad, false)
	commit(runStarted, root)
	slot.RunID, slot.Seq = root.RunID, s.view.Seq
	commit(taskState, slot)
	child.RunID, child.ParentSeq = root.RunID, slot.Seq
	projectProfileRow(t, s, taskAdmitted, child, false)
	for _, decision := range []driver.ApprovalDecision{driver.Deny, driver.Allow} {
		seq := s.view.Seq + 1
		a, err := s.workflow.NextAttempt("write")
		if err != nil {
			t.Fatal(err)
		}
		child.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: seq}, a)
		child.WorkflowAttempt.Call.Seq--
		projectProfileRow(t, s, taskAdmitted, child, false)
		child.WorkflowAttempt.Call.Seq++
		a.Inputs[0].AttemptNo++
		projectProfileRow(t, s, taskAdmitted, child, false)
		a.Inputs[0].AttemptNo--
		commit(taskAdmitted, child)
		commit(taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: slot.Seq, State: waiting, Children: []int64{seq}})
		commit(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Selection: child.Selection, Rules: rules,
			Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}})
		commit(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Event: driver.Event{Type: "delta", TaskID: child.TaskID, Text: "PRIVATE"}})
		commit(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Outputs: out, Review: workflow.Approved,
			Event: driver.Event{Type: "task_end", TaskID: child.TaskID, State: driver.TaskCompleted, Text: completed}})
		commit(taskState, slot)
		gate, err := s.workflow.NextGate("gate")
		if err != nil {
			t.Fatal(err)
		}
		interaction := interactionRecord{RunID: root.RunID, TaskID: id, Kind: localipc.ApprovalKind, ID: strconv.FormatInt(s.view.Seq+1, 10),
			Lineage: []localipc.LineageEntry{{TaskID: id, AdmissionSeq: slot.Seq}}}
		if decision == driver.Deny {
			before := s.workflow.StateSeq
			commit(interactionRequested, interactionRequestRecord{interactionRecord: interaction, Effects: new(driver.Permission)})
			commit(interactionAnswered, interactionAnswerRecord{interactionRecord: interaction, Decision: new(driver.Allow)})
			commit(taskState, slot)
			if s.workflow.StateSeq != before || s.workflow.Nodes["gate"].Valid {
				t.Fatal("ordinary approval released the workflow gate")
			}
			interaction.ID = strconv.FormatInt(s.view.Seq+1, 10)
		}
		projectProfileRow(t, s, interactionRequested, interactionRequestRecord{interactionRecord: interaction, Effects: new(driver.FileWrite), Gate: &gate}, false)
		commit(interactionRequested, interactionRequestRecord{interactionRecord: interaction, Effects: new(driver.Permission), Gate: &gate})
		commit(interactionAnswered, interactionAnswerRecord{interactionRecord: interaction, Decision: &decision})
		reviewSeq := s.view.Seq
		commit(taskState, slot)
		if decision == driver.Deny {
			rework := workflowReworkRecord{Root: root.WorkflowAttempt.Call, EdgeID: "redo", ReviewSeq: reviewSeq - 1}
			projectProfileRow(t, s, workflowReworked, rework, false)
			rework.ReviewSeq = reviewSeq
			commit(workflowReworked, rework)
			projectProfileRow(t, s, workflowReworked, rework, false)
			child.Op = "resume"
		}
	}
	commit(workflowCompleteRequested, workflowCompleteRecord{Root: root.WorkflowAttempt.Call})
	commit(runFinished, finishRecord{RunID: root.RunID, State: completed})
	if !confirmed || !s.workflow.Completed || s.workflow.TotalAttempts != 4 || s.workflow.Reworks["redo"] != 1 {
		t.Fatal("incorrect settlement")
	}
	peer := versionedPeer(t, listener, localipc.GroupCore)
	if subscribeWire(t, peer, "workflow", id, 0).HeadSeq != s.view.Seq {
		t.Fatal("wrong subscription head")
	}
	for _, row := range readTree(t, log, id) {
		event := readWire(t, peer).(localipc.Event).Event
		if event.Seq != row.Seq || bytes.Contains(row.Payload, []byte("PRIVATE")) || bytes.Contains(event.Payload, []byte("workflow_")) ||
			bytes.Contains(event.Payload, []byte("outputs")) || bytes.Contains(event.Payload, []byte("review")) {
			t.Fatalf("private output or gap at %d", row.Seq)
		}
	}
	cold := startTestCore(t, t.TempDir(), newTestListener(), log, noACPBackend(t))
	clear(cold.drivers)
	requireStatus(t, cold, localipc.RunParams{TreeID: id, RunID: root.RunID}, completed)
	if !reflect.DeepEqual(s.workflow, cold.trees[id].state.workflow) || cold.snapshot != nil {
		t.Fatal("workflow changed during cold replay or loaded configuration")
	}
	usage, err := cold.TurnUsage(t.Context(), localipc.TurnUsageParams{Workspace: root.Workspace, TreeID: id, RunID: root.RunID, HeadSeq: s.view.Seq})
	rows := usage.TurnUsage.Rows
	if err != nil || len(rows) != 3 || rows[1].TaskID != child.TaskID || rows[2].TaskID != child.TaskID ||
		rows[1].AdmissionSeq >= rows[2].AdmissionSeq || rows[1].ParentAdmissionSeq != slot.Seq || rows[2].ParentAdmissionSeq != slot.Seq ||
		rows[1].StartSeq <= rows[1].AdmissionSeq || rows[2].StartSeq <= rows[2].AdmissionSeq || usage.TurnUsage.Summary.Calls != 0 {
		t.Fatalf("reworked attempts during replay: %+v %v", rows, err)
	}
}

func TestTreeWorkflowDecision(t *testing.T) {
	id := session.NewID()
	root, _, _ := workflowTreeFixture(t, id)
	s := emptyTree(id)
	projectProfileRow(t, s, runStarted, root, true)
	projectProfileRow(t, s, taskCancel, taskCancelRecord{RunID: root.RunID, TaskID: id, Seq: 1, Reason: cancelRun}, true)
	finish := finishRecord{RunID: root.RunID, State: cancelled}
	_, row, err := s.projectRow(3, finish, publishedV2DriverRules, true)
	if err != nil || !sameWorkflowDecision(row.(finishRecord).NeedsDecision, &workflow.Decision{Reason: workflow.RunCancelled, NodeID: "star", AttemptNo: 1}) || s.workflow.NeedsDecision != nil {
		t.Fatalf("invalid settlement candidate: %v, %v", row, err)
	}
	projectProfileRow(t, s, runFinished, finish, false)
	finish.NeedsDecision = &workflow.Decision{Reason: workflow.NoProgress, NodeID: "star", AttemptNo: 1}
	projectProfileRow(t, s, runFinished, finish, false)
	projectProfileRow(t, s, runFinished, row, true)
}
