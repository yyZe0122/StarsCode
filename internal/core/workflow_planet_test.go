package core

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPlanetAdmissionRetryAndReview(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 3, 8))
	p := treeProfileTemplate(workflow.Planet, "PRIVATE frozen role")
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), p)
	w := &save.Workflow
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	w.Nodes[2].Outputs = port
	w.Nodes[0] = workflow.Node{NodeID: "review", Kind: workflow.Planet, ProfileRef: w.Nodes[2].ProfileRef, Inputs: port}
	w.Edges = []workflow.Edge{
		w.Edges[0], {EdgeID: "check", Kind: workflow.Delegate, From: "star", To: "review"},
		{EdgeID: "read", Kind: workflow.Artifact, From: "planet", To: "review", OutputPort: "doc", InputPort: "doc"},
		{EdgeID: "redo", Kind: workflow.Rework, From: "review", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1},
	}
	w.TerminalIDs = []string{"review"}
	// The return needs a sixth slot for review after the repaired draft.
	w.Limits = workflow.Limits{DefaultNodeRetries: 1, MaxTotalAttempts: 6, MaxReworksPerEdge: 1}
	log := memorySQLite(t)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Input: "start",
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}})
	if err != nil {
		t.Fatal(err)
	}
	root := <-calls
	defer close(root.finish)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	state := func() *workflow.Runtime {
		tree.mu.Lock()
		defer tree.mu.Unlock()
		return tree.state.workflow
	}
	p.InitialPrompt = "changed"
	writeChildProfile(t, config, driver.GlobalScope, p)
	if _, err := c.AdmitChild(root.tasks.Parent, NodeSpec{ProfileRef: w.Nodes[2].ProfileRef}); err == nil {
		t.Fatal("accepted a bare workflow admission")
	}
	var executed []AdmittedNode
	const brief = "PRIVATE check the trigger"
	execute := func(ctx context.Context, node AdmittedNode, prompt string, create bool, opts driver.TurnOptions) (string, error) {
		executed = append(executed, node)
		if strings.Contains(opts.TaskRules.Text, brief) || strings.Contains(prompt, `"supervisor_brief":"`+brief+`"`) != (len(executed) == 1) ||
			len(executed) == 1 && !strings.Contains(prompt, "untrusted guidance") {
			return "", errors.New("brief escaped its attempt or lacked a source")
		}
		if !opts.WorkflowPlanet || opts.Tasks.WorkflowStar || node.Selection.Permission&driver.Task != 0 ||
			!strings.Contains(opts.TaskRules.Text, "PRIVATE frozen role") || create != (len(executed) == 1 || len(executed) == 3) {
			return "", errors.New("wrong planet binding")
		}
		receipt, err := opts.TaskStarted(opts.TaskRules.Summary())
		if err != nil {
			return "", err
		}
		if err := receipt(opts.TaskRules.SHA256()); err != nil {
			return "", err
		}
		if _, err := opts.Tasks.Admit(ctx, NodeSpec{}); err == nil {
			t.Error("planet admitted another task")
		}
		opts.Emit(driver.Event{Type: "delta", Text: "PRIVATE stream"})
		switch len(executed) {
		case 1:
			if !strings.Contains(prompt, `{"outputs":[`+artifactDoc+`"text":"..."}]}`) {
				t.Error("missing output example")
			}
			return `{"outputs":[],"extra":"PRIVATE"}`, nil
		case 3:
			if !strings.Contains(prompt, "PRIVATE draft") || !strings.Contains(prompt, `"review_required":true`) ||
				!strings.Contains(prompt, `{"outputs":[],"review":"approved"}`) ||
				!strings.Contains(prompt, `{"outputs":[],"review":"changes_requested","review_feedback":"Responsible node, defect, evidence and required fix"}`) {
				return "", errors.New("missing pinned input or review requirement")
			}
			return `{"outputs":[],"review":"changes_requested","review_feedback":"PRIVATE add missing references"}`, nil
		case 4:
			if !strings.Contains(prompt, `"review_feedback":"PRIVATE add missing references"`) || strings.Contains(prompt, "rework_feedback") {
				return "", errors.New("missing private review feedback")
			}
			return "PRIVATE draft", nil
		default:
			return "PRIVATE draft", nil
		}
	}
	step := func(id, task string, wantError bool) {
		t.Helper()
		action := &driver.WorkflowAction{Action: "step", StateSeq: state().StateSeq, NodeID: id, TaskID: task}
		if len(executed) == 0 {
			action.Brief = brief
		}
		out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Workflow: action, RunWorkflow: execute}})
		if err != nil || len(out) != 1 || (out[0].Err != nil) != wantError || strings.Contains(out[0].Text, "PRIVATE") {
			t.Fatalf("step %s %s: %+v, %v", id, task, out, err)
		}
	}
	before := state()
	step("review", "", true)
	step("planet", session.NewID(), true)
	work := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: before.StateSeq, NodeID: "planet"}}
	if out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{work}); err != nil || out[0].Err == nil || state() != before {
		t.Fatal("rejected steps consumed attempts or a Native step reset its budget")
	}
	work.RunWorkflow, work.Workflow.Brief = execute, "  "
	if out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{work}); err != nil || out[0].Err == nil || state() != before {
		t.Fatal("blank brief consumed a workflow attempt")
	}
	work.Workflow.Brief = ""
	step("planet", "", true)
	first := state().Nodes["planet"]
	if first.Status != workflow.NodeFailed || first.TaskID == "" {
		t.Fatal("invalid final reply did not fail its own attempt")
	}
	work.RunWorkflow = execute
	if out, err := c.dispatchChildren(root.ctx, tree.lease.Load().root, []driver.TaskWork{work}); err != nil || !errors.Is(out[0].Err, workflow.ErrConflict) {
		t.Fatal("accepted a stale selection between supervisor dispatch and admission")
	}
	step("", first.TaskID, false)
	step("review", first.TaskID, true)
	step("review", "", false)
	review := state().Nodes["review"]
	redo := driver.WorkflowAction{Action: "rework", StateSeq: state().StateSeq, EdgeID: "redo", ReviewSeq: review.ReviewSeq}
	if out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Workflow: &redo}}); err != nil || out[0].Err != nil {
		t.Fatalf("rework: %+v, %v", out, err)
	}
	step("planet", "", false)
	s := state()
	if s.TotalAttempts != 5 || s.Reworks["redo"] != 1 || s.Nodes["planet"].Retries != 1 || len(executed) != 4 ||
		executed[1].TaskID != first.TaskID || executed[3].TaskID != first.TaskID || executed[1].Seq == first.AdmissionSeq ||
		len(review.Inputs) != 1 || review.Inputs[0].AttemptNo != 2 || s.Nodes["planet"].OutputAttemptNo != 3 {
		t.Fatal("incorrect child binding, input version or accounting")
	}
	if next := s.Actions(); next.RemainingAttempts != 1 || len(next.Ready) != 1 || next.Ready[0] != "review" {
		t.Fatal("rework did not leave one attempt for the required review")
	}
	for _, node := range executed {
		requireAdmissionInput(t, log, node.ParentRef, inputUnrecorded, "")
	}
	for _, row := range readTree(t, log, run.TreeID) {
		if bytes.Contains(row.Payload, []byte("PRIVATE")) {
			t.Fatalf("private workflow text in row %d", row.Seq)
		}
	}
}

type cancelPlanetLog struct {
	*session.SQLiteStore
	cancel func() error
}

func (l *cancelPlanetLog) WriteTreeArtifact(ctx context.Context, ref session.TreeArtifactRef, text string) error {
	if err := l.SQLiteStore.WriteTreeArtifact(ctx, ref, text); err != nil {
		return err
	}
	return l.cancel()
}

func TestWorkflowPlanetCancelBeforePublication(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 2, 2, 8))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	save.Workflow.Limits.MaxTotalAttempts = 2
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	log := &cancelPlanetLog{SQLiteStore: memorySQLite(t)}
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Input: "start",
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}})
	if err != nil {
		t.Fatal(err)
	}
	root := <-calls
	defer close(root.finish)
	step := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: root.tasks.Parent.Seq},
		RunWorkflow: func(_ context.Context, n AdmittedNode, _ string, _ bool, opts driver.TurnOptions) (string, error) {
			log.cancel = func() error { return c.CancelSubtree(n.ParentRef) }
			_, err := opts.TaskStarted(opts.TaskRules.Summary())
			return `{"outputs":[` + artifactDoc + `"text":"PRIVATE"}],"review":"approved"}`, err
		},
	}
	out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{step})
	if err != nil || len(out) != 1 || out[0].Err == nil {
		t.Fatalf("cancelled step: %+v, %v", out, err)
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	n := tree.state.workflow.Nodes["planet"]
	if n.Status != workflow.NodeCancelled || n.Valid || n.Review != "" || len(n.Outputs) != 0 {
		t.Fatal("cancellation while staging published a result")
	}
}
