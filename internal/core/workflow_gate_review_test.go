package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const privateGateFeedback = "PRIVATE feedback 修改导出结果"

func TestWorkflowGatePreviewAndFeedback(t *testing.T) {
	t.Run("restart", func(t *testing.T) { testWorkflowGateReview(t, false) })
	t.Run("ephemeral", func(t *testing.T) { testWorkflowGateReview(t, true) })
}

func TestWorkflowGateCheckpointWorkspaceAndExpiry(t *testing.T) {
	for _, mode := range []string{"isolated", "capture_failure"} {
		t.Run(mode, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
			planet := treeProfileTemplate(workflow.Planet, "")
			if mode == "isolated" {
				worktreeFixtureRepo(t, dir, map[string]string{"tracked": "original\n"})
				planet.Worktree = agentprofile.Isolated
			}
			save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), planet)
			w := &save.Workflow
			w.Limits.MaxTotalAttempts = 2
			port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
			w.Nodes[0].Inputs, w.Nodes[2].Outputs = port, port
			w.Edges[1] = workflow.Edge{EdgeID: "read", Kind: workflow.Artifact, From: "planet", To: "gate", OutputPort: "doc", InputPort: "doc"}
			c, _, calls := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
			c.worktreeTests.systemDirectories = worktreeTestDirectories
			saved, err := c.WorkflowSave(t.Context(), save)
			if err != nil {
				t.Fatal(err)
			}
			ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}
			if mode == "capture_failure" {
				writeWorktreeFixture(t, filepath.Join(config, "platform", "v2", "checkpoints"), "occupied")
			}
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start"})
			if err != nil {
				t.Fatal(err)
			}
			root := <-calls
			defer close(root.finish)
			var actual string
			step := driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: root.tasks.Parent.Seq}
			job := driver.TaskWork{Workflow: &step, RunWorkflow: func(_ context.Context, n AdmittedNode, _ string, _ bool, opts driver.TurnOptions) (string, error) {
				if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
					return "", err
				}
				actual = n.Workspace
				return `{"outputs":[` + artifactDoc + `"text":"PRIVATE draft"}]}`, os.WriteFile(filepath.Join(actual, "tracked"), []byte("isolated change\n"), 0600)
			}}
			out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{job})
			var page workflowPage
			if err != nil || len(out) != 1 || out[0].Err != nil || json.Unmarshal([]byte(out[0].Text), &page) != nil {
				t.Fatalf("planet dispatch failed: %+v, %v", out, err)
			}
			ctx, expire := context.WithCancelCause(root.ctx)
			defer expire(nil)
			gate := driver.WorkflowAction{Action: "step", StateSeq: page.StateSeq, NodeID: "gate"}
			done := make(chan error, 1)
			go func() {
				_, err := root.tasks.Dispatch(ctx, []driver.TaskWork{{Workflow: &gate}})
				done <- err
			}()
			p := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
			view, err := c.WorkflowView(t.Context(), localipc.WorkflowViewParams{Workspace: dir, TreeID: run.TreeID})
			if err != nil {
				t.Fatal(err)
			}
			q := WorkflowGatePreviewParams{WorkflowGateParams: WorkflowGateParams{
				Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, GateID: "gate", ApprovalID: p.ID,
			}}
			for _, item := range view.WorkflowView.Items {
				if item.Node != nil && item.Node.NodeID == "gate" {
					q.Input = item.Node.Inputs[0]
				}
			}
			got, err := c.ReadWorkflowGatePreview(t.Context(), q)
			if err != nil || got.Text == nil || *got.Text != "PRIVATE draft" {
				t.Fatalf("lost authorized text: %v", err)
			}
			if mode == "isolated" {
				if sameWorktreePath(actual, dir) || worktreeFile(t, filepath.Join(dir, "tracked")) != "original\n" ||
					got.Diff.Kind != session.CheckpointGit || len(got.Diff.Entries) != 1 || got.Diff.Entries[0].Path != "tracked" {
					t.Fatalf("wrong checkout or checkpoint: %+v", got.Diff)
				}
				wrong := q
				wrong.Workspace = actual
				if _, err := c.ReadWorkflowGatePreview(t.Context(), wrong); !errors.Is(err, errNotFound) {
					t.Fatal("an isolated checkout claimed its parent tree")
				}
			} else if got.Diff.Kind != session.CheckpointUnavailable {
				t.Fatal("failed capture reported a usable diff")
			}
			if mode == "capture_failure" {
				// The caller still has the correct reference. Change the
				// private copy in place without changing its byte count.
				dir := filepath.Join(config, "platform", "v2", "trees", run.TreeID, "inputs")
				files, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, file := range files {
					path := filepath.Join(dir, file.Name())
					if worktreeFile(t, path) == "PRIVATE draft" {
						writeWorktreeFixture(t, path, "PRIVATE other")
					}
				}
				if got, err := c.ReadWorkflowGatePreview(t.Context(), q); !errors.Is(err, errStorage) || got.Text != nil {
					t.Fatal("accepted a corrupted artifact")
				}
			}
			expire(context.DeadlineExceeded)
			if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("gate deadline: %v", err)
			}
			if got, err := c.ReadWorkflowGatePreview(t.Context(), q); err == nil || got.Text != nil || got.Diff.Kind != "" {
				t.Fatal("expired gate returned private data")
			}
			requireCode(t, c.AnswerWorkflowGate(WorkflowGateAnswerParams{WorkflowGateParams: q.WorkflowGateParams, Decision: driver.Deny,
				Feedback: privateGateFeedback}), errInteractionNotPending)
			root.finish <- nil
			waitTaskLease(t, c, run)
		})
	}
}

func testWorkflowGateReview(t *testing.T, ephemeral bool) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	side := treeProfileTemplate(workflow.Planet, "")
	side.ProfileID = "side"
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""), side)
	w := &save.Workflow
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	w.Nodes[0].Inputs, w.Nodes[2].Outputs, w.Nodes[3].Outputs = port, port, port
	w.Edges = append(w.Edges,
		workflow.Edge{EdgeID: "order", Kind: workflow.Precedes, From: "side", To: "planet"},
		workflow.Edge{EdgeID: "read", Kind: workflow.Artifact, From: "planet", To: "gate", OutputPort: "doc", InputPort: "doc"},
		workflow.Edge{EdgeID: "redo-planet", Kind: workflow.Rework, From: "gate", To: "planet", On: workflow.ChangesRequested, MaxReworks: 1},
		workflow.Edge{EdgeID: "redo-side", Kind: workflow.Rework, From: "gate", To: "side", On: workflow.ChangesRequested, MaxReworks: 1})
	// Reserve one more attempt than the first two supervisors and planets.
	// The next supervisor needs a budget amendment, allowing cold recovery.
	w.Limits = workflow.Limits{DefaultNodeRetries: 1, MaxReworksPerEdge: 1, MaxTotalAttempts: 5}
	var c *Core
	var listener *testListener
	var calls <-chan driverCall
	var home, work map[string]int64
	store := session.NewMemory()
	if ephemeral {
		w.Limits.MaxTotalAttempts = 10
		raw, err := w.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		writeCoreRule(t, config, "workflows/workflow-draft.json", string(raw))
		home, work = indexFiles(t, config), indexFiles(t, dir)
		host, conn, err := StartEphemeralWithOptions(t.Context(), config, EphemeralOptions{EnableNativeAskUser: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close(); host.Close() })
		ch := make(chan driverCall, 1)
		c, calls = host, ch
		c.factory = registryTestEngine(ch)
	} else {
		c, listener, calls = startTaskTreeCore(t, config, historyDiskLog(t, config), store)
		if _, err := c.WorkflowSave(t.Context(), save); err != nil {
			t.Fatal(err)
		}
	}
	ref, err := w.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	next := func() driverCall {
		t.Helper()
		select {
		case root := <-calls:
			t.Cleanup(func() { close(root.finish) })
			if strings.Contains(root.request.Input, "PRIVATE") {
				t.Fatal("private data reached the supervisor")
			}
			return root
		case <-time.After(5 * time.Second):
			t.Fatal("missing supervisor")
			return driverCall{}
		}
	}
	root := next()
	state := func() *workflow.Runtime {
		tree := c.tree(run.TreeID)
		defer c.releaseTree(tree)
		tree.mu.Lock()
		defer tree.mu.Unlock()
		return tree.state.workflow
	}
	check := func(out []driver.TaskResult, fail bool) {
		t.Helper()
		if len(out) != 1 || (out[0].Err != nil) != fail || strings.Contains(out[0].Text, "PRIVATE") {
			t.Fatalf("supervisor result: %+v", out)
		}
	}
	step := func(id string, feedback, fail bool) {
		t.Helper()
		called := false
		a := driver.WorkflowAction{Action: "step", NodeID: id, StateSeq: state().StateSeq}
		job := driver.TaskWork{Workflow: &a, RunWorkflow: func(ctx context.Context, n AdmittedNode, prompt string, _ bool, opts driver.TurnOptions) (string, error) {
			called = true
			var payload struct {
				Attempt int    `json:"attempt_no"`
				Text    string `json:"rework_feedback"`
			}
			var want string
			if feedback {
				want = privateGateFeedback
			}
			if err := json.Unmarshal([]byte(prompt[strings.LastIndexByte(prompt, '\n')+1:]), &payload); err != nil ||
				payload.Text != want || strings.Count(prompt, privateGateFeedback) > 1 || strings.Contains(prompt, "rework_feedback") != feedback {
				t.Error("feedback missing, repeated or routed to the wrong attempt")
			}
			if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
				return "", err
			}
			if fail {
				return "", errors.New("failed after feedback delivery")
			}
			if !ephemeral {
				args := fmt.Sprintf(`{"path":"%s-%d","content":"PRIVATE change"}`, id, payload.Attempt)
				result, err := tools.New().Execute(ctx, tools.Env{Workspace: n.Workspace, SessionID: n.TaskID}, "write", json.RawMessage(args))
				if err != nil || result.Failed {
					return "", errors.New("file write failed")
				}
			}
			// Both producers deliberately publish identical bytes and port IDs.
			return `{"outputs":[` + artifactDoc + `"text":"PRIVATE body"}]}`, nil
		}}
		check(dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{job}), fail)
		if !called {
			t.Fatal("attempt never ran")
		}
	}
	gate := func() (WorkflowGatePreviewParams, <-chan []driver.TaskResult) {
		t.Helper()
		a := driver.WorkflowAction{Action: "step", NodeID: "gate", StateSeq: state().StateSeq}
		done := make(chan []driver.TaskResult, 1)
		go func() { done <- dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{{Workflow: &a}}) }()
		pending := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
		detail, err := c.GetInteraction(pending)
		if err != nil || strings.Contains(detail.Interaction.Summary, "PRIVATE") {
			t.Fatal("private data in ordinary approval")
		}
		p := WorkflowGateParams{Workspace: dir, TreeID: run.TreeID, RunID: root.tasks.Parent.RunID, GateID: "gate", ApprovalID: pending.ID}
		return WorkflowGatePreviewParams{WorkflowGateParams: p, Input: state().Nodes["gate"].Inputs[0]}, done
	}
	reject := func(q WorkflowGatePreviewParams) {
		t.Helper()
		if got, err := c.ReadWorkflowGatePreview(t.Context(), q); err == nil || got.Text != nil || got.Diff.Kind != "" {
			t.Fatal("unauthorized preview returned data")
		}
	}
	preview := func(q WorkflowGatePreviewParams, path string) string {
		t.Helper()
		got, err := c.ReadWorkflowGatePreview(t.Context(), q)
		if err != nil || got.Text == nil || *got.Text != "PRIVATE body" {
			t.Fatalf("missing pinned body: %v", err)
		}
		if ephemeral {
			if got.Diff.Kind != session.CheckpointUnavailable || len(got.Diff.Entries) != 0 {
				t.Fatal("ephemeral attempt reported a successful checkpoint")
			}
			return ""
		}
		if got.Diff.Kind != session.CheckpointNative || len(got.Diff.Entries) != 1 || got.Diff.Entries[0].Path != path {
			t.Fatalf("wrong attempt diff: %+v", got.Diff)
		}
		q.Diff.EntryID = got.Diff.Entries[0].EntryID
		got, err = c.ReadWorkflowGatePreview(t.Context(), q)
		if err != nil || got.Diff.Preview == nil || !strings.Contains(got.Diff.Preview.Text, "+PRIVATE change") {
			t.Fatalf("missing attempt patch: %v", err)
		}
		return q.Diff.EntryID
	}
	restart := func(limit int) {
		t.Helper()
		if ephemeral {
			return
		}
		root.finish <- nil
		waitTaskLease(t, c, run)
		r := state()
		if r.NeedsDecision == nil || r.NeedsDecision.Reason != workflow.TotalAttemptsExhausted {
			t.Fatal("expected a budget decision before restart")
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		c, listener, calls = startTaskTreeCore(t, config, historyDiskLog(t, config), store)
		err := c.WorkflowDecide(localipc.WorkflowDecideParams{
			Workspace: dir, TreeID: run.TreeID, PendingID: r.PendingID(), ExpectedStateSeq: r.StateSeq, Action: "amend",
			Args: localipc.WorkflowDecisionArgs{MaxTotalAttempts: &limit},
		})
		if err != nil {
			t.Fatal(err)
		}
		root = next()
	}

	step("side", false, false)
	step("planet", false, false)
	root.finish <- nil
	root = next()
	if !ephemeral {
		changes, err := c.ComputeTurnDiff(t.Context(), dir, session.CheckpointKey{TreeID: run.TreeID, RunID: run.RunID, StartSeq: 1}, CheckpointDiffQuery{})
		if err != nil || len(changes.Entries) != 2 {
			t.Fatalf("same-workspace planet changes missing from root: %+v %v", changes, err)
		}
	}
	q, done := gate()
	entry := preview(q, "planet-1")
	for _, change := range []func(*WorkflowGatePreviewParams){
		func(p *WorkflowGatePreviewParams) { p.Workspace = t.TempDir() },
		func(p *WorkflowGatePreviewParams) { p.RunID = run.RunID },
		func(p *WorkflowGatePreviewParams) { p.GateID = "side" },
		func(p *WorkflowGatePreviewParams) { p.ApprovalID = "1" },
		func(p *WorkflowGatePreviewParams) { p.Input.NodeID = "side" },
		func(p *WorkflowGatePreviewParams) { p.Input.AttemptNo++ },
		func(p *WorkflowGatePreviewParams) { p.Input.OutputPort = "other" },
		func(p *WorkflowGatePreviewParams) { p.Input.InputPort = "other" },
		func(p *WorkflowGatePreviewParams) { p.Input.SHA256 = strings.Repeat("a", 64) },
		func(p *WorkflowGatePreviewParams) { p.Input.Bytes++ },
	} {
		bad := q
		change(&bad)
		reject(bad)
	}
	answer := WorkflowGateAnswerParams{WorkflowGateParams: q.WorkflowGateParams, Decision: driver.Allow, Feedback: privateGateFeedback}
	requireCode(t, c.AnswerWorkflowGate(answer), "invalid_answer")
	answer.Decision = driver.Deny
	bad := answer
	bad.Feedback = "Authorization: Bearer private-gate-secret"
	requireCode(t, c.AnswerWorkflowGate(bad), "invalid_answer")
	bad = answer
	bad.Workspace = t.TempDir()
	requireCode(t, c.AnswerWorkflowGate(bad), errNotFound)
	if _, err := c.CheckpointCommand(t.Context(), localipc.RewindPreview, localipc.CheckpointParams{Workspace: dir, TreeID: q.TreeID, RunID: q.RunID, HeadSeq: state().StateSeq}); err == nil {
		t.Fatal("rewind allowed at pending gate")
	}
	if ephemeral {
		if err := c.AnswerWorkflowGate(answer); err != nil {
			t.Fatal(err)
		}
	} else {
		peer := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupWorkflows)
		p := localipc.CheckpointParams{Workspace: dir, TreeID: q.TreeID, RunID: q.RunID, GateID: q.GateID, ApprovalID: q.ApprovalID, Input: new(q.Input)}
		p.Input.NodeID = "side"
		if rejected := callWire(t, peer, "foreign-artifact", localipc.WorkflowGatePreview, p); rejected != (localipc.Error{RequestID: "foreign-artifact", Code: "not_found"}) {
			t.Fatalf("private preview rejection: %#v", rejected)
		}
		p.Input = &q.Input
		got := resultWire[localipc.CheckpointResult](t, callWire(t, peer, "inspect", localipc.WorkflowGatePreview, p), "inspect").Checkpoint
		if got.Text == nil || *got.Text != "PRIVATE body" || got.Diff == nil || len(got.Diff.Entries) == 0 {
			t.Fatal("missing authorized gate preview")
		}
		p.Input, p.Decision, p.Feedback = nil, answer.Decision, answer.Feedback
		resultWire[localipc.CheckpointResult](t, callWire(t, peer, "revise", localipc.WorkflowGateAnswer, p), "revise")
	}
	check(<-done, false)
	reject(q)
	requireCode(t, c.AnswerWorkflowGate(answer), errInteractionNotPending)
	r := state()
	action := driver.WorkflowAction{Action: "rework", StateSeq: r.StateSeq, EdgeID: "redo-side", ReviewSeq: r.Nodes["gate"].ReviewSeq}
	if !ephemeral {
		// One attempt covers planet, but side invalidates both producers.
		a := r.Actions()
		if a.RemainingAttempts != 1 || len(a.Reworks) != 1 || a.Reworks[0].EdgeID != "redo-planet" {
			t.Fatal("wrong funded return routes", a)
		}
		check(dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{{Workflow: &action}}), true)
		if state().StateSeq != r.StateSeq {
			t.Fatal("unfunded return consumed the review")
		}
		restart(7)
		r = state()
		if r.Nodes["gate"].ReviewSeq != action.ReviewSeq {
			t.Fatal("original review lost on restart")
		}
		action.StateSeq, action.ReviewSeq = r.StateSeq, r.Nodes["gate"].ReviewSeq
	}
	check(dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{{Workflow: &action}}), false)
	step("side", true, true)
	restart(10)
	step("side", false, false)
	step("planet", false, false)
	fresh, done := gate()
	reject(q)
	stale := fresh
	stale.Input = q.Input
	reject(stale)
	if entry != "" {
		stale = fresh
		stale.Diff.EntryID = entry
		reject(stale)
	}
	preview(fresh, "planet-2")
	if err := c.AnswerWorkflowGate(WorkflowGateAnswerParams{WorkflowGateParams: fresh.WorkflowGateParams, Decision: driver.Allow}); err != nil {
		t.Fatal(err)
	}
	check(<-done, false)
	reject(fresh)
	action = driver.WorkflowAction{Action: "complete", StateSeq: state().StateSeq}
	check(dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{{Workflow: &action}}), false)
	root.finish <- nil
	waitTaskLease(t, c, run)
	for _, row := range readTree(t, c.log.(*session.SQLiteStore), run.TreeID) {
		if bytes.Contains(row.Payload, []byte("PRIVATE")) {
			t.Fatalf("private body in event %d", row.Seq)
		}
	}
	if ephemeral && (!maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir))) {
		t.Fatal("ephemeral workflow wrote files")
	}
}
