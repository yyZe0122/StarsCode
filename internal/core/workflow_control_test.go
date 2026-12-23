package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowControlRetry(t *testing.T) {
	t.Run("template", func(t *testing.T) { workflowControlRetry(t, false) })
	t.Run("frozen permissions", func(t *testing.T) { workflowControlRetry(t, true) })
}

func workflowControlRetry(t *testing.T, restricted bool) {
	config, dir := t.TempDir(), t.TempDir()
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	w := &save.Workflow
	w.Nodes, w.Edges, w.TerminalIDs = w.Nodes[1:], w.Edges[:1], []string{"planet"}
	w.Limits = workflow.Limits{MaxTotalAttempts: 2, DefaultNodeRetries: 1}
	log, store := historyDiskLog(t, config), session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	saved, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}
	start := localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start", PromptLanguage: "zh"}
	if restricted {
		start.PermissionIntents = []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}}
		start.ShareTaskReports = true
		start.AcceptedPermissionDigest = permissionReport(t, c, localipc.WorkflowPreflightParams{
			Workspace: dir, Ref: ref, PermissionIntents: start.PermissionIntents, ShareTaskReports: true, PromptLanguage: "zh",
		}).Digest
	}
	run, err := c.WorkflowStart(start)
	if err != nil {
		t.Fatal(err)
	}
	step := func(root driverCall, retry bool) {
		t.Helper()
		if !retry && root.lang != "zh" || retry && root.lang != "en" {
			t.Fatalf("supervisor language %q on retry=%t", root.lang, retry)
		}
		a := driver.WorkflowAction{Action: "step", StateSeq: root.tasks.Parent.Seq, NodeID: "planet"}
		out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Workflow: &a,
			RunWorkflow: func(_ context.Context, node AdmittedNode, prompt string, create bool, opts driver.TurnOptions) (string, error) {
				if restricted && (node.Selection.Mode != driver.Plan || node.Selection.Permission != 0) {
					t.Error("retry escaped frozen read-only grant")
				}
				if opts.PromptLanguage != root.lang {
					t.Error("planet did not inherit the current supervisor language")
				}
				if create == retry || strings.Contains(prompt, "SENSITIVE") != retry {
					t.Error("wrong child binding or control input")
				}
				if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
					return "", err
				}
				if !retry {
					return "", errors.New("failed first attempt")
				}
				return `{"outputs":[]}`, nil
			},
		}})
		if err != nil || len(out) != 1 || (out[0].Err == nil) != retry || strings.Contains(out[0].Text, "SENSITIVE") {
			t.Fatalf("step: %+v, %v", out, err)
		}
	}
	first := <-calls
	step(first, false)
	close(first.finish)
	waitTaskLease(t, c, run)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	r := c.trees[run.TreeID].state.workflow
	c, _, calls = startTaskTreeCore(t, config, log, store)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	p := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: r.PendingID(), ExpectedStateSeq: r.StateSeq, Action: "continue", PromptLanguage: "en"}
	requireCode(t, c.WorkflowDecide(p), errWorkflowDecisionConflict)
	p.Action = "amend"
	p.Args = localipc.WorkflowDecisionArgs{MaxTotalAttempts: new(4), NodeID: "planet", Model: "test/model", Input: "SENSITIVE"}
	requireCode(t, c.WorkflowDecide(p), "binding_mismatch")
	if got := tree.state.workflow; got.HeadSeq != r.HeadSeq || got.TotalAttempts != 2 || got.PendingID() != p.PendingID {
		t.Fatal("refusal changed the decision or spent attempts")
	}
	p.Args.Model = ""
	if err := c.WorkflowDecide(p); err != nil {
		t.Fatal(err)
	}
	second := <-calls
	defer close(second.finish)
	tree.mu.Lock()
	previous := tree.state.canShareTaskReport(first.tasks.Parent, "planet", "")
	current := tree.state.canShareTaskReport(second.tasks.Parent, "planet", "")
	tree.mu.Unlock()
	if previous || current != restricted {
		t.Fatal("cold retry changed sharing scope or retained a superseded recipient")
	}
	requireCode(t, c.WorkflowDecide(p), errWorkflowDecisionConflict)
	if strings.Contains(second.request.Input, "SENSITIVE") || second.tasks.Parent.Seq != r.HeadSeq+1 {
		t.Fatal("private child input or separate decision row reached the supervisor")
	}
	step(second, true)
	next := tree.state.workflow
	n := next.Nodes["planet"]
	if next.TotalAttempts != 4 || n.Retries != 1 || !n.Valid || next.NextOverride("planet") != (workflow.AttemptOverride{}) {
		t.Fatal("retry did not consume exactly one override and one child attempt")
	}
	requireAdmissionInput(t, log, second.tasks.Parent, inputUnrecorded, "")
	requireAdmissionInput(t, log, ParentRef{TreeID: run.TreeID, RunID: n.RunID, TaskID: n.TaskID, Seq: n.AdmissionSeq}, inputUnrecorded, "")
	complete := driver.WorkflowAction{Action: "complete", StateSeq: next.StateSeq}
	out := dispatchTaskResults(second.tasks, second.ctx, []driver.TaskWork{{Workflow: &complete}})
	second.finish <- nil
	waitTaskLease(t, c, run)
	if len(out) != 1 || out[0].Err != nil || !tree.state.workflow.Completed {
		t.Fatal("the final funded attempt failed to complete the workflow")
	}
}

func TestWorkflowControlModelAndTerminate(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},"models":{"model":{},"next":{"id":"wire-next","contextWindow":8192}}}},"chat":{"skills":{"enabled":false},"web":{"enabled":false},"compaction":{"enabled":false}},"mcp":{"enabled":false}}`)
	w := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")).Workflow
	raw, err := w.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, config, "workflows/workflow-draft.json", string(raw))
	ref, err := w.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	home, work := indexFiles(t, config), indexFiles(t, dir)
	c, conn, err := StartEphemeralWithOptions(t.Context(), config, EphemeralOptions{EnableNativeAskUser: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer conn.Close()
	calls := make(chan driverCall, 1)
	c.factory = registryTestEngine(calls)
	preview, err := c.WorkflowPreflight(t.Context(), localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref, MainModel: "test/model", IncludeBudget: true})
	if err != nil || len(preview.Nodes) != 3 || preview.Nodes[2].Budget == nil || preview.Nodes[2].Budget.MaxTokens != 65536 {
		t.Fatalf("unexpected preselection: %+v, %v", preview, err)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start", MainModel: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	finish := func(private bool, model string) localipc.WorkflowDecideParams {
		t.Helper()
		call := <-calls
		wireID := map[string]string{"test/model": "model", "test/next": "wire-next"}[model]
		if err := call.model(model, wireID, "", true); err != nil {
			t.Fatal(err)
		}
		if err := call.model(model, wireID, "compact", true); err != nil {
			t.Fatal(err)
		}
		close(call.finish)
		waitTaskLease(t, c, run)
		r := tree.state.workflow
		if strings.Contains(call.request.Input, "SENSITIVE") != private || tree.state.selection.Model != model {
			t.Fatal("supervisor model or input applied to the wrong attempt")
		}
		requireAdmissionInput(t, c.log.(*session.SQLiteStore), call.tasks.Parent, inputUnrecorded, "")
		return localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: r.PendingID(), ExpectedStateSeq: r.StateSeq}
	}
	close((<-calls).finish)
	waitTaskLease(t, c, run)
	r := tree.state.workflow
	p := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, PendingID: r.PendingID(), ExpectedStateSeq: r.StateSeq, Action: "amend",
		Args: localipc.WorkflowDecisionArgs{NodeID: "star", Model: "missing/model", Input: "SENSITIVE"}}
	requireCode(t, c.WorkflowDecide(p), "unknown_provider")
	p.Args.Model = "test/next"
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupWorkflows}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	for range 2 {
		resultWire[localipc.Empty](t, callWire(t, peer, "same", localipc.WorkflowDecide, p), "same")
	}
	p = finish(true, p.Args.Model)
	p.Action, p.Args.NodeID = "redirect", "planet"
	if err := c.WorkflowDecide(p); err != nil {
		t.Fatal(err)
	}
	p = finish(false, "test/model")
	var outputs []int64
	head := executionHead{TreeSummary: session.TreeSummary{TreeID: run.TreeID}, seq: tree.state.view.Seq}
	_, err = c.replayExecution(t.Context(), head, func(s *treeState, event session.TreeEvent, record any) error {
		row, ok := record.(modelCallRecord)
		if !ok {
			return nil
		}
		if row.Purpose == "compact" {
			if row.Budget != nil {
				t.Fatal("compact inherited the chat allowance")
			}
			return nil
		}
		if row.Budget == nil {
			t.Fatal("missing actual workflow budget")
		}
		outputs = append(outputs, row.Budget.MaxTokens)
		row.Budget = nil
		legacy, err := json.Marshal(row)
		if err != nil {
			return err
		}
		event.Payload = legacy
		old, err := decodeTreeRecord(event)
		if err != nil || old.(modelCallRecord).Budget != nil || !s.validModelCall(old.(modelCallRecord)) {
			t.Fatal("old call must keep an unknown budget", err)
		}
		return nil
	})
	if err != nil || len(outputs) != 2 || outputs[0] != 4096 || outputs[1] != 65536 {
		t.Fatalf("wrong budgets after supervisor model switch: %v, %v", outputs, err)
	}
	p.Action = "terminate"
	if err := c.WorkflowDecide(p); err != nil {
		t.Fatal(err)
	}
	requireCode(t, c.WorkflowDecide(p), errWorkflowDecisionConflict)
	page, err := c.ListWorkflowSessions(t.Context(), localipc.ListWorkflowSessionsParams{View: "ended"})
	if err != nil || page.Partial || len(page.WorkflowSessions) != 1 || page.WorkflowSessions[0].Status != "terminated" ||
		page.WorkflowSessions[0].WorkspaceProject != (localipc.WorkspaceProject{}) || page.WorkflowSessions[0].Title != "start" {
		t.Fatalf("ephemeral workflow termination: %+v %v", page, err)
	}
	if !tree.state.workflow.Terminated || tree.state.workflow.TotalAttempts != 3 || len(calls) != 0 ||
		!maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir)) {
		t.Fatal("termination ran another turn or ephemeral control wrote files")
	}
}

// Only fixtures that issue control commands need a live matching connection.
func workflowControlFixture(t *testing.T, config, id string) (startRecord, taskAdmissionRecord, *rulesRecord) {
	t.Helper()
	root, child, rules := workflowTreeFixture(t, id)
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	snapshot, err := providerconfig.LoadSnapshot(config)
	if err != nil {
		t.Fatal(err)
	}
	root.Selection.Permission &= providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP)
	binding, err := prepareNative(nil, snapshot, driver.Selection(root.Selection))
	if err != nil {
		t.Fatal(err)
	}
	root.Binding, err = binding.rootEvidence(snapshot, sessionBinding{}, false)
	if err != nil {
		t.Fatal(err)
	}
	root.Binding.Candidate, err = binding.manualCandidate(snapshot, "default")
	if err != nil {
		t.Fatal(err)
	}
	child.Binding, err = binding.sessionEvidence(snapshot, compactBinding{})
	if err != nil {
		t.Fatal(err)
	}
	child.Binding.Candidate = root.Binding.Candidate
	root.WorkflowModels = []workflowPlanetModel{planetModel("write", childChoice{binding: binding, evidence: child.Binding})}
	return root, child, rules
}

func TestWorkflowControlResolveRun(t *testing.T) {
	config, id, log := t.TempDir(), session.NewID(), memorySQLite(t)
	root, _, _ := workflowControlFixture(t, config, id)
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	_, err := c.Status(localipc.RunParams{TreeID: id, RunID: root.RunID})
	requireCode(t, err, errRunUnresolved)
	tree := c.tree(id)
	defer c.releaseTree(tree)
	r := tree.state.workflow
	p := localipc.WorkflowResolveRunParams{Workspace: root.Workspace, TreeID: id, RunID: root.RunID,
		PendingID: r.LostPendingID(root.InstanceID), ExpectedStateSeq: r.StateSeq, State: failed}
	requireCode(t, c.WorkflowResolveRun(p), errWorkflowDecisionConflict)
	p.Confirmed = true
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- c.WorkflowResolveRun(p) }()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), errWorkflowDecisionConflict) ||
		tree.state.workflow.PendingID() == "" || tree.state.view.Seq != 2 || c.snapshot != nil {
		t.Fatalf("resolution race: %v, %v", a, b)
	}
	requireStatus(t, c, localipc.RunParams{TreeID: id, RunID: root.RunID}, failed)
}
