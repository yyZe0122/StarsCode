package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowStatePageVersions(t *testing.T) {
	id := session.NewID()
	first, _, _ := workflowTreeFixture(t, id)
	g := first.WorkflowGraph
	i := slices.IndexFunc(g.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.Star })
	for n := range 100 {
		g.Nodes[i].Outputs = append(g.Nodes[i].Outputs, workflow.Port{PortID: fmt.Sprintf("port%03d", n), TypeID: "draft", Modality: "text"})
	}
	r, err := workflow.NewRuntime(id, *g)
	if err != nil {
		t.Fatal(err)
	}
	r, err = r.Start(1, first.RunID, first.WorkflowAttempt.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	var outputs []workflow.Output
	for _, port := range g.Nodes[i].Outputs {
		outputs = append(outputs, workflow.Output{PortID: port.PortID, TypeID: port.TypeID, Modality: port.Modality, SHA256: strings.Repeat("a", 64)})
	}
	r, err = r.Seed(2, r.Root, outputs)
	if err != nil {
		t.Fatal(err)
	}
	const seq = 9007199254740993
	r.StateSeq = seq
	r.Nodes["gate"] = workflow.NodeState{Status: workflow.ChangesRequested, ReviewSeq: seq}
	cursor, seen := "", 0
	for {
		text, err := workflowStatePage(r, cursor)
		var p workflowPage
		if err != nil || len(text) > 24<<10 || json.Unmarshal([]byte(text), &p) != nil || p.StateSeq != seq {
			t.Fatalf("invalid page at %q: %d bytes, %v", cursor, len(text), err)
		}
		if cursor == "" && (len(p.Reworks) != 1 || p.Reworks[0].ReviewSeq != seq || !slices.Equal(p.Ready, []string{"write"})) {
			t.Fatal("missing review sequence or available actions")
		}
		for _, item := range p.Artifacts {
			if seen >= len(outputs) || item.NodeID != "star" || item.AttemptNo != 1 || !item.Valid || workflow.Output(item.workflowPublishedOutput) != outputs[seen] {
				t.Fatalf("missing or repeated artifact at position %d", seen)
			}
			seen++
		}
		if p.NextAfterID == "" {
			break
		}
		if p.NextAfterID <= cursor {
			t.Fatal("cursor did not advance")
		}
		cursor = p.NextAfterID
	}
	if cursor == "" || seen != len(outputs) {
		t.Fatalf("incomplete pagination: %d of %d", seen, len(outputs))
	}
	if _, err := workflowStatePage(r, "missing"); err == nil {
		t.Fatal("unknown cursor accepted")
	}
}

func TestWorkflowStatePageActions(t *testing.T) {
	f := startResultWorkflow(t, false, "")
	if !f.page.Access.Task || !f.page.Access.Notebook || f.page.Access.Sharing || f.page.Access.Reports || !strings.Contains(f.page.Supervision, "共享已关闭") ||
		f.page.Usage["write"] == "" || f.page.Usage["read_artifact"] != "" || f.page.NextAction != "step" {
		t.Fatal("wrong tool scope", f.page.workflowGuidance)
	}
	step := supplementStep(f.page.StateSeq, nil)
	start := step.RunWorkflow
	step.RunWorkflow = func(ctx context.Context, n AdmittedNode, in string, create bool, opts driver.TurnOptions) (string, error) {
		if _, err := start(ctx, n, in, create, opts); err != nil {
			return "", err
		}
		return "", driver.TaskBudgetExceeded
	}
	f.page = supplementAction(t, f.root, step, false)
	if !slices.ContainsFunc(f.page.Nodes, func(node workflowPageNode) bool {
		return node.NodeID == "planet" && node.PlanetFailure != nil && node.PlanetFailure.Reason == string(driver.TaskBudgetExceeded)
	}) {
		t.Fatal("missing committed failure on the matching page")
	}
	// Put the only ready node beyond page one in an isolated replay.
	s := f.checkPublicAndReplay(t)
	var prefix []workflow.Node
	for i := range 64 {
		id := fmt.Sprintf("gate%02d", i)
		prefix = append(prefix, workflow.Node{NodeID: id, Kind: workflow.HumanGate})
		s.workflow.Nodes[id] = workflow.NodeState{Valid: true, Status: workflow.NodeCompleted}
	}
	s.workflow.Graph.Nodes = append(prefix, s.workflow.Graph.Nodes...)
	first, err := s.encodeWorkflowPage("", workflowPage{}, nil, workflowApprovals{})
	var p workflowPage
	if err != nil || json.Unmarshal([]byte(first), &p) != nil || len(p.Ready) != 0 || p.NextAfterID == "" ||
		!slices.Contains(p.AvailableActions, "step") || p.NextAction != "step" || p.Example["after_id"] != p.NextAfterID || strings.Contains(first, `"planet"`) || strings.Contains(first, "planet_failure") {
		t.Fatal("partial frontier or off-page example", err, p.workflowGuidance)
	}
	if second, err := s.encodeWorkflowPage(p.NextAfterID, workflowPage{}, nil, workflowApprovals{}); err != nil || !strings.Contains(second, "planet_failure") {
		t.Fatal("failure lost on replay", err)
	}
	s.selection.Permission &^= driver.Task
	if second, err := s.encodeWorkflowPage(p.NextAfterID, workflowPage{}, nil, workflowApprovals{}); err != nil || strings.Contains(second, "planet_failure") {
		t.Fatal("failure exposed after downgrade", err)
	}
	if got := s.workflowOptions(s.workflow.Actions(), nil); got.Access.Reports || len(got.AvailableActions) > 0 || got.NextAction == "step" {
		t.Fatal("narrower permissions retained graph actions", got)
	}

	stale := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: f.page.StateSeq + 1, NodeID: "planet"}}
	refused := supplementAction(t, f.root, stale, false)
	if refused.StateSeq != f.page.StateSeq || !strings.Contains(refused.Supervision, "state_seq") ||
		refused.NextAction != "state" || refused.Example["action"] != "state" || len(refused.Example) != 1 {
		t.Fatal("stale write did not require a reread")
	}
	write := driver.NotebookArgs{Action: "write", Section: "notes", Text: "evidence"}
	if _, err := f.root.book.Call(f.root.ctx, write); err != nil {
		t.Fatal(err)
	}
	if _, err := f.root.book.Call(f.root.ctx, write); err != driver.NotebookVersionConflict {
		t.Fatal("missing private version diagnosis", err)
	}
	if err := f.c.WorkflowSupplement(localipc.WorkflowSupplementParams{Workspace: f.workspace, TreeID: f.root.tasks.Parent.TreeID, ExpectedStateSeq: f.page.StateSeq, Input: "new requirement"}); err != nil {
		t.Fatal(err)
	}
	f.act(t, driver.WorkflowAction{Action: "state"}, "", false)
	if f.page.NextAction != "read_requirements" || f.page.Example["section"] != "requirements" {
		t.Fatal("missing requirements hint")
	}
	if _, err := f.root.book.Call(f.root.ctx, driver.NotebookArgs{Action: "ack_requirements", ThroughSeq: f.page.RequirementsSeq}); err != driver.NotebookReadRequired {
		t.Fatal("premature acknowledgement", err)
	}
}

func TestWorkflowStatePageArtifactAccess(t *testing.T) {
	f := startResultWorkflow(t, true, "")
	ask := supplementAction(t, f.root, driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "state"}, TaskApprovalRequired: true, NotebookApprovalRequired: true}, true)
	if ask.Access.TaskApproval != "required" || ask.Access.NotebookApproval != "required" || !ask.Access.Reports || ask.Report != nil {
		t.Fatal("approval scope", ask.Access)
	}
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "planet"}, `{"outputs":[`+artifactDoc+`"text":"content"},{"port_id":"file","type_id":"draft","modality":"text","path":"source.txt"}]}`, false)
	file := f.artifact(t, "planet", "file")
	if _, err := f.root.book.Call(f.root.ctx, file); err != driver.NotebookNotInline {
		t.Fatal("unexplained path refusal", err)
	}
	file.PortID = "PRIVATE"
	if _, err := f.root.book.Call(f.root.ctx, file); err != driver.NotebookFailed {
		t.Fatal("unknown port disclosed")
	}
	if f.page.NextAction != "complete" || !slices.Contains(f.page.AvailableActions, "complete") {
		t.Fatal("completion unavailable")
	}
	f.act(t, driver.WorkflowAction{Action: "complete"}, "", false)
	if !f.page.CompleteRequested || f.page.NextAction != "final_answer" || len(f.page.AvailableActions) != 0 || f.page.Example != nil || f.page.Usage != nil {
		t.Fatal("tools advertised after completion request", f.page.workflowGuidance)
	}
}

func TestWorkflowStatePageReworkVersion(t *testing.T) {
	f := startResultWorkflow(t, true, workflow.Planet)
	step := driver.WorkflowAction{Action: "step", NodeID: "planet"}
	f.act(t, step, "same text", false)
	first := f.artifact(t, "planet", "doc")
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "side"}, "other", false)
	f.act(t, driver.WorkflowAction{Action: "step", NodeID: "review"}, `{"outputs":[],"review":"changes_requested","review_feedback":"fix"}`, false)
	if f.page.NextAction != "rework" || f.page.Example["review_seq"] == "" {
		t.Fatal("no review sequence")
	}
	f.act(t, driver.WorkflowAction{Action: "rework", EdgeID: "redo", ReviewSeq: f.page.Reworks[0].ReviewSeq}, "", false)
	f.act(t, step, "same text", false)
	if _, err := f.root.book.Call(f.root.ctx, first); err != driver.NotebookArtifactStale {
		t.Fatal("same digest revived a stale attempt", err)
	}
}
