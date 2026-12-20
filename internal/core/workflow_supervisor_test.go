package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func startSupervisorFixture(t *testing.T, config, dir string, save localipc.WorkflowSaveParams) (*Core, <-chan driverCall, localipc.StartTurnResult, driverCall) {
	t.Helper()
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	saved, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	root := <-calls
	t.Cleanup(func() { close(root.finish) })
	return c, calls, run, root
}

func TestWorkflowSupervisorGate(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	w := &save.Workflow
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	w.Nodes[0].Inputs, w.Nodes[1].Outputs, w.Nodes[2].Inputs, w.Nodes[2].Outputs = port, port, port, port
	w.Edges = append(w.Edges,
		workflow.Edge{EdgeID: "seed", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "doc", InputPort: "doc"},
		workflow.Edge{EdgeID: "read", Kind: workflow.Artifact, From: "planet", To: "gate", OutputPort: "doc", InputPort: "doc"},
		workflow.Edge{EdgeID: "redo", Kind: workflow.Rework, From: "gate", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1})
	w.Limits = workflow.Limits{MaxTotalAttempts: 3, MaxReworksPerEdge: 1}
	synctest.Test(t, func(t *testing.T) {
		c, calls, run, root := startSupervisorFixture(t, config, dir, save)
		head := func() int64 { return taskTreeView(t, c, run.TreeID).Seq }
		var page workflowPage
		check := func(out []driver.TaskResult, reject bool) {
			t.Helper()
			if len(out) != 1 || (out[0].Err != nil) != reject || out[0].Node.TaskID != "" ||
				len(out[0].Text) > 24<<10 || strings.Contains(out[0].Text, "PRIVATE") || json.Unmarshal([]byte(out[0].Text), &page) != nil {
				t.Fatalf("unexpected supervisor reply: %+v", out)
			}
		}
		step := func(ctx context.Context, _ AdmittedNode, prompt string, _ bool, opts driver.TurnOptions) (string, error) {
			if !strings.Contains(prompt, "PRIVATE seed") || opts.Tasks.WorkflowStar {
				return "", errors.New("invalid workflow child input or authority")
			}
			if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
				return "", err
			}
			bad := dispatchTaskResults(opts.Tasks, ctx, []driver.TaskWork{{Workflow: &driver.WorkflowAction{Action: "state"}}})
			if len(bad) != 1 || bad[0].Err == nil || bad[0].Text != "" {
				return "", errors.New("planet received supervisor state")
			}
			return `{"outputs":[` + artifactDoc + `"text":"PRIVATE reply"}]}`, nil
		}
		dispatch := func(a driver.WorkflowAction) []driver.TaskResult {
			work := driver.TaskWork{Workflow: &a, Settled: func(driver.TaskResult) { t.Error("leaked child settlement") }}
			if a.Action == "step" {
				work.RunWorkflow, work.Deadline = step, time.Now().Add(time.Minute)
			}
			return dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{work})
		}
		check(dispatch(driver.WorkflowAction{Action: "state"}), false)
		before := head()
		check(dispatch(driver.WorkflowAction{Action: "state", AfterID: "missing"}), true)
		check(dispatch(driver.WorkflowAction{Action: "complete", StateSeq: page.StateSeq}), true)
		check(dispatch(driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: page.StateSeq}), true)
		mixed := []driver.TaskWork{{Prompt: "bare"}, {Workflow: &driver.WorkflowAction{Action: "state"}}}
		if got := dispatchTaskResults(root.tasks, root.ctx, mixed[:1]); len(got) != 1 || got[0].Err == nil {
			t.Fatal("bare workflow dispatch was accepted")
		}
		if got := dispatchTaskResults(root.tasks, root.ctx, mixed); len(got) != 2 || got[0].Err == nil || got[1].Err == nil ||
			len(page.Unmet) != 2 || head() != before {
			t.Fatal("premature choice or mixed batch changed the tree")
		}
		check(dispatch(driver.WorkflowAction{Action: "seed", StateSeq: page.StateSeq, Outputs: json.RawMessage("[" + artifactDoc + `"text":"PRIVATE seed"}]`)}), false)
		for i, decision := range []string{"deny", "allow"} {
			stale := page.StateSeq
			check(dispatch(driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: page.StateSeq}), false)
			before = head()
			check(dispatch(driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: stale}), true)
			check(dispatch(driver.WorkflowAction{Action: "step", NodeID: "gate", TaskID: run.TreeID, StateSeq: page.StateSeq}), true)
			if head() != before {
				t.Fatal("stale gate request was committed")
			}
			gate := driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: page.StateSeq}
			done := make(chan []driver.TaskResult, 1)
			go func() { done <- dispatch(gate) }()
			synctest.Wait()
			p := wantPending(t, c, root.tasks.Parent, localipc.ApprovalKind)
			if list, err := c.ListWorkflowSessions(t.Context(), localipc.ListWorkflowSessionsParams{View: "active"}); err != nil ||
				list.Partial || len(list.WorkflowSessions) != 1 || list.WorkflowSessions[0].Status != waiting {
				t.Fatalf("missing gate wait: %+v %v", list, err)
			}
			detail, err := c.GetInteraction(p)
			if err != nil || *detail.Interaction.Effects != 0 || !strings.Contains(detail.Interaction.Summary, `"planet"."doc"`) ||
				strings.Contains(detail.Interaction.Summary, "PRIVATE") || len(detail.Interaction.Lineage) != 1 {
				t.Fatalf("gate detail: %+v, %v", detail, err)
			}
			_, ordinary, release := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
			if got := dispatchTaskResults(ordinary.tasks, ordinary.ctx, mixed); len(got) != 2 || got[0].Err == nil || got[1].Err == nil {
				t.Fatal("ordinary batch accepted a workflow action")
			}
			answers := make(chan error, 2)
			for range 2 {
				go func() { answers <- answerFixture(c, p, decision) }()
			}
			first, second := <-answers, <-answers
			if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), errInteractionNotPending) || len(done) != 0 {
				t.Fatalf("answer race or delivery before slot recovery: %v, %v", first, second)
			}
			release()
			check(<-done, false)
			if page.RemainingAttempts != 1-i || page.CanComplete != (decision == "allow") {
				t.Fatal("gate changed attempts or granted the wrong decision")
			}
			if decision == "deny" {
				if len(page.Reworks) != 1 {
					t.Fatal("missing rework choice")
				}
				a := driver.WorkflowAction{Action: "rework", StateSeq: page.StateSeq, EdgeID: "redo", ReviewSeq: page.Reworks[0].ReviewSeq}
				check(dispatch(a), false)
				a.StateSeq = page.StateSeq
				check(dispatch(a), true)
			}
		}
		check(dispatch(driver.WorkflowAction{Action: "complete", StateSeq: page.StateSeq}), false)
		before = head()
		check(dispatch(driver.WorkflowAction{Action: "complete", StateSeq: page.StateSeq}), true)
		if head() != before {
			t.Fatal("duplicate completion changed the tree")
		}
		root.finish <- nil
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(run), completed)
		if list, err := c.ListWorkflowSessions(t.Context(), localipc.ListWorkflowSessionsParams{View: "ended"}); err != nil ||
			list.Partial || len(list.WorkflowSessions) != 1 || list.WorkflowSessions[0].Status != completed {
			t.Fatalf("missing workflow completion: %+v %v", list, err)
		}
	})
}

func TestWorkflowSupervisorRetainsFailureAndStopsAtBlock(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	_, _, _, root := startSupervisorFixture(t, config, dir, save)
	f := providerapi.NewFailure("http_rate_limit")
	f.HTTPStatus, f.RetryAfterSeconds = 429, 45
	action := &driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: root.tasks.Parent.Seq}
	work := driver.TaskWork{Workflow: action, RunWorkflow: func(ctx context.Context, node AdmittedNode, prompt string, create bool, opts driver.TurnOptions) (string, error) {
		if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
			return "", err
		}
		return "PRIVATE reply", &providerapi.ProviderError{Failure: f, Err: errors.New("PRIVATE credential")}
	}}
	out := dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{work})[0].ForTool()
	var page workflowPage
	body := map[string]string{}
	out.AddToolError(body, "turn_unknown")
	if providerapi.FailureOf(out.Err) != f || body["error"] != f.Code || strings.Contains(out.Text, "PRIVATE") ||
		json.Unmarshal([]byte(out.Text), &page) != nil || page.Blocked == nil || page.Blocked.Reason != workflow.NodeRetriesExhausted ||
		page.Blocked.NextAction != "end_turn_and_wait_for_user" || !slices.Equal(page.Blocked.HumanActions, []string{"amend", "terminate"}) {
		t.Fatalf("unexpected failed step: %s %+v", out.Text, body)
	}
	action.StateSeq = page.StateSeq
	repeat := dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{work})[0].ForTool()
	if repeat.Err != driver.SelectionError("workflow_retries_exhausted") {
		t.Fatalf("wrong blocked step diagnosis: %v", repeat.Err)
	}
}

func TestWorkflowSupervisorGateDeadline(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	save.Workflow.Edges[1] = workflow.Edge{EdgeID: "start", Kind: workflow.Precedes, From: "star", To: "gate"}
	save.Workflow.Edges = append(save.Workflow.Edges, workflow.Edge{EdgeID: "check", Kind: workflow.Precedes, From: "gate", To: "planet"})
	save.Workflow.TerminalIDs = []string{"planet"}
	synctest.Test(t, func(t *testing.T) {
		c, _, run, root := startSupervisorFixture(t, config, dir, save)
		gate := driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: root.tasks.Parent.Seq}
		done := make(chan error, 1)
		go func() {
			_, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Workflow: &gate, Deadline: time.Now().Add(time.Second)}})
			done <- err
		}()
		synctest.Wait()
		p := wantPending(t, c, root.tasks.Parent, localipc.ApprovalKind)
		time.Sleep(time.Second)
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("gate ignored the tool deadline: %v", err)
		}
		root.finish <- nil
		synctest.Wait()
		requireCode(t, answerFixture(c, p, "allow"), errInteractionNotPending)
		requireStatus(t, c, localipc.RunParams(run), cancelled)
	})
}
