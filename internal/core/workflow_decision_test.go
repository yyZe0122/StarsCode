package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func finishForDecision(t *testing.T, f *resultWorkflow, reason, node string, attempt int) localipc.WorkflowDecideParams {
	t.Helper()
	ref := f.root.tasks.Parent
	f.root.finish <- nil
	waitTaskLease(t, f.c, localipc.StartTurnResult{TreeID: ref.TreeID, RunID: ref.RunID})
	v, _, p := supplementView(t, f.c, localipc.WorkflowSupplementParams{Workspace: f.workspace, TreeID: ref.TreeID})
	if p == nil || p.Reason != reason || p.NodeID != node || p.AttemptNo != attempt || !slices.Contains(p.Actions, "terminate") {
		t.Fatalf("lost pending decision: %+v", p)
	}
	d := localipc.WorkflowDecideParams{Workspace: f.workspace, TreeID: ref.TreeID, ExpectedStateSeq: v.StateSeq, PendingID: p.PendingID, Action: "continue", PromptLanguage: "zh"}
	bad := d
	bad.ExpectedStateSeq--
	requireCode(t, f.c.WorkflowDecide(bad), errWorkflowDecisionConflict)
	bad = d
	bad.PendingID = strings.Repeat("a", len(d.PendingID))
	requireCode(t, f.c.WorkflowDecide(bad), errWorkflowDecisionConflict)
	return d
}

func TestSupervisorRequestPrivateReplay(t *testing.T) {
	f := startResultWorkflow(t, true, "")
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"},
		`{"outputs":[`+artifactDoc+`"text":"one"},{"port_id":"file","type_id":"draft","modality":"text","text":"two"}]}`, false)
	req := driver.WorkflowAction{Action: "request_decision", Issue: "PRIVATE issue", Basis: "PRIVATE evidence", Scope: "PRIVATE scope"}
	req.StateSeq = f.page.StateSeq - 1
	supplementAction(t, f.root, driver.TaskWork{Workflow: &req}, false)
	bad := req
	bad.Basis = "Authorization: Bearer secret-1234567890"
	f.act(t, bad, "", true)
	f.act(t, req, "", false)
	if f.page.Blocked == nil || f.page.Blocked.Reason != workflow.SupervisorRequest || f.page.CanComplete || strings.Contains(f.result.Text, "PRIVATE") {
		t.Fatal("request did not freeze the graph")
	}
	f.act(t, req, "", true)
	f.act(t, driver.WorkflowAction{Action: "complete"}, "", true)
	d := finishForDecision(t, f, workflow.SupervisorRequest, "star", 1)
	cold := f.checkPublicAndReplay(t)
	if cold.workflow.PendingID() != d.PendingID || cold.workflow.StateSeq != d.ExpectedStateSeq {
		t.Fatal("decision changed on replay")
	}
	progress, err := f.c.readNotebook(t.Context(), cold, "progress", 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(progress)
	for _, text := range []string{"decision_request", req.Issue, req.Basis, req.Scope, "费用", "不会批准额外写入"} {
		if !strings.Contains(string(raw), text) {
			t.Fatalf("missing %q in private progress", text)
		}
	}
	if err := f.c.WorkflowDecide(d); err != nil {
		t.Fatal(err)
	}
	f.next(t)
	if !f.page.CanComplete {
		t.Fatal("lost completed work")
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, "", true)
	f.act(t, driver.WorkflowAction{Action: "complete"}, "", false)
}

func TestWorkflowWriteConfirmation(t *testing.T) {
	f := startResultWorkflow(t, false, workflow.Planet)
	for _, effect := range []bool{false, true} {
		work := supplementStep(f.page.StateSeq, nil)
		start := work.RunWorkflow
		work.RunWorkflow = func(ctx context.Context, n AdmittedNode, input string, create bool, opts driver.TurnOptions) (string, error) {
			if _, err := start(ctx, n, input, create, opts); err != nil {
				return "", err
			}
			if err := opts.ModelCall.Start("", "", "", false); err != nil {
				return "", err
			}
			read, write := new(driver.ToolCallMarker), new(driver.ToolCallMarker)
			opts.Emit(driver.Event{Type: "tool_start", Tool: "read", ToolCall: read})
			opts.Emit(driver.Event{Type: "tool_start", Tool: "write", ToolCall: write})
			if opts.Tasks.BeforeWorkflowEffect == nil || opts.Tasks.BeforeWorkflowEffect(read.StartSeq.Load()) == nil {
				t.Error("unmatched effect binding")
			}
			if effect {
				if err := opts.Tasks.BeforeWorkflowEffect(write.StartSeq.Load()); err != nil {
					t.Error(err)
				}
			}
			opts.Emit(driver.Event{Type: "tool_end", Tool: "write", ToolCall: write})
			opts.Emit(driver.Event{Type: "tool_end", Tool: "read", ToolCall: read})
			return "", errors.New("synthetic failure")
		}
		f.page = supplementAction(t, f.root, work, false)
		if !effect && f.page.Blocked != nil {
			t.Fatal("read and denied write blocked retry", f.page.Blocked)
		}
	}
	if f.page.Blocked == nil || f.page.Blocked.Reason != workflow.WriteUnconfirmed || f.page.Blocked.AttemptNo != 2 {
		t.Fatal("unconfirmed effect not blocked", f.page.Blocked)
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, "", true)
	d := finishForDecision(t, f, workflow.WriteUnconfirmed, "planet", 2)
	cold := f.checkPublicAndReplay(t)
	p := cold.workflow.NeedsDecision
	if p == nil || p.NodeID != "planet" || p.Reason != workflow.WriteUnconfirmed || p.AttemptNo != 2 {
		t.Fatal("unconfirmed write lost at task_end", p)
	}
	before := emptyTree(d.TreeID)
	for _, row := range readTree(t, f.log, d.TreeID) {
		record, err := decodeVersionedTreeRecord(row, before.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		view, err := before.project(row.Seq, record, f.c.history)
		if err != nil {
			t.Fatal(err)
		}
		before.applyCommitted(view, record, f.c.history, row.At)
		if row.Type == workflowEffectStarted {
			break
		}
	}
	w := before.workflow
	lost := workflow.Resolution{PendingID: w.LostPendingID(before.instance), ExpectedStateSeq: w.StateSeq, Confirmed: true}
	next, err := before.projectWorkflow(w.HeadSeq+1, finishRecord{RunID: w.Root.RunID, State: failed, WorkflowResolution: &lost})
	if err != nil || next.NeedsDecision == nil || *next.NeedsDecision != *p {
		t.Fatal("lost run discarded the open write", err)
	}
	requireCode(t, f.c.WorkflowDecide(d), errWorkflowDecisionConflict) // retry allowance is exhausted
	d.Action, d.Args.MaxRetries = "amend", map[string]int{"planet": 2}
	if err := f.c.WorkflowDecide(d); err != nil {
		t.Fatal(err)
	}
	f.next(t)
	if !slices.Contains(f.page.Ready, "planet") {
		t.Fatal("verified retry not admitted")
	}
	requireCode(t, f.c.WorkflowDecide(d), errWorkflowDecisionConflict)
}

func TestWorkflowOpaqueEffects(t *testing.T) {
	s := treeState{strictAcceptance: new(false), calls: map[string]taskCall{}}
	for _, id := range []string{"codex", "claude"} {
		call := taskCall{selection: driver.Selection{Driver: id, Permission: driver.FileWrite}}
		s.calls[id] = call
		if s.workflowWritePossible(id, nil) {
			t.Fatal("undispatched turn")
		}
		call.mainCall = 12
		s.calls[id] = call
		if !s.workflowWritePossible(id, nil) || id == "codex" && s.workflowWritePossible(id, &providerapi.Failure{Source: id, Code: "rpc_rejected"}) {
			t.Fatal("opaque turn or explicit rejection misclassified")
		}
		s.strictAcceptance = nil
		if s.workflowWritePossible(id, nil) {
			t.Fatal("retained tree changed")
		}
		s.strictAcceptance = new(false)
		call.selection.Permission = driver.Task
		s.calls[id] = call
		if s.workflowWritePossible(id, nil) {
			t.Fatal("read-only turn")
		}
	}
}
