package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowStarCall struct {
	input string
	opts  agent.RunOptions
	done  chan struct{}
}

type workflowStarEngine struct {
	*testEngine
	calls chan<- workflowStarCall
}

type workflowSuccessorLog struct {
	*session.SQLiteStore
	check chan func()
}

func (log workflowSuccessorLog) WalkCommitted(ctx context.Context, id string, after int64, visit func(session.TreeEvent) error) error {
	select {
	case check := <-log.check:
		check()
	default:
	}
	return log.SQLiteStore.WalkCommitted(ctx, id, after, visit)
}

func (e workflowStarEngine) Run(ctx context.Context, _, input string, opts agent.RunOptions) (string, error) {
	if err := opts.RulesApplied(opts.Rules.SHA256()); err != nil {
		return "", err
	}
	call := workflowStarCall{input, opts, make(chan struct{})}
	select {
	case e.calls <- call:
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
	select {
	case <-call.done:
		return "", nil
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

func TestWorkflowStartFrozenSuccessor(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	star, planet := treeProfileTemplate(workflow.Star, "first star"), treeProfileTemplate(workflow.Planet, "first planet")
	save := workflowForCore(t, config, star, planet)
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	save.Workflow.Nodes[1].Outputs, save.Workflow.Nodes[2].Inputs = port, port
	save.Workflow.Edges = append(save.Workflow.Edges, workflow.Edge{
		EdgeID: "source", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "doc", InputPort: "doc",
	})
	log, listener, calls := historyDiskLog(t, config), newTestListener(), make(chan workflowStarCall)
	probe := workflowSuccessorLog{log, make(chan func(), 1)}
	c := startTestCore(t, config, listener, probe, func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
		return workflowStarEngine{&testEngine{dir: path, store: session.NewMemory()}, calls}, nil
	})
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	q := localipc.WorkflowStartParams{Workspace: dir, Input: "first instruction", PromptLanguage: "zh",
		Ref: workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}}
	peer := versionedPeer(t, listener, localipc.GroupWorkflows)
	start := func() localipc.StartTurnResult {
		return resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", localipc.WorkflowStart, q), "start")
	}
	next := func() (workflowStarCall, workflowPage) {
		t.Helper()
		select {
		case call := <-calls:
			var page workflowPage
			if call.opts.PromptLanguage != q.PromptLanguage || !call.opts.Tasks.WorkflowStar || !strings.Contains(call.opts.Rules.Text, star.InitialPrompt) ||
				json.Unmarshal([]byte(call.input), &page) != nil || page.StateSeq != call.opts.Tasks.Parent.Seq {
				t.Fatalf("wrong supervisor context: %s", call.input)
			}
			return call, page
		case <-time.After(5 * time.Second):
			t.Fatal("missing supervisor invocation")
			return workflowStarCall{}, workflowPage{}
		}
	}
	first := start()
	one, page := next()
	if one.opts.Notebook == nil || one.opts.NotebookContext == nil || one.opts.ModelCall("", "", "", true) != nil {
		t.Fatal("supervisor did not receive a registered notebook")
	}
	notebookWrite(t, driverCall{ctx: t.Context(), book: one.opts.Notebook}, "plan", 0, "private-supervisor-plan")
	if !page.CanSeed || page.Input != q.Input || len(page.Ready) != 0 || !slices.Equal(page.SeedOutputs, port) {
		t.Fatalf("wrong initial state: %s", one.input)
	}
	changed := planet
	changed.InitialPrompt = "new planet"
	writeRootProfile(t, config, changed)
	sessionWireError(t, peer, "stale-profile", localipc.WorkflowStart, q, "profile_conflict")
	for _, file := range []string{"profiles/profile-planet.json", "profiles/profile-star.json", "workflows/workflow-draft.json"} {
		if err := os.Remove(filepath.Join(config, file)); err != nil {
			t.Fatal(err)
		}
	}
	sessionWireError(t, peer, "stale-graph", localipc.WorkflowStart, q, "workflow_conflict")
	index := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupWorkflows)
	list := func() localipc.WorkflowSessionSummary {
		t.Helper()
		p := localipc.ListWorkflowSessionsParams{View: "active"}
		page := resultWire[localipc.WorkflowSessionsPage](t, callWire(t, index, "index", localipc.ListWorkflowSessions, p), "index")
		if page.Partial || len(page.WorkflowSessions) != 1 || page.NextAfterID != "" {
			t.Fatalf("unexpected workflow sessions: %+v", page)
		}
		return page.WorkflowSessions[0]
	}
	if row := list(); row.Status != running || row.Title != q.Input || row.WorkflowName != save.Workflow.DisplayName ||
		row.WorkflowRef == nil || *row.WorkflowRef != q.Ref || row.TreeID != first.TreeID || row.ProjectID != row.WorkspaceKey {
		t.Fatalf("missing original workflow after definition removal: %+v", row)
	}
	if replay := start(); replay != first {
		t.Fatalf("lost receipt created a new instance: %+v", replay)
	}
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "second round")
	seed := driver.WorkflowAction{Action: "seed", StateSeq: page.StateSeq,
		Outputs: json.RawMessage(`[{"port_id":"doc","type_id":"draft","modality":"text","text":"seed text"}]`)}
	out, err := one.opts.Tasks.Dispatch(t.Context(), []driver.TaskWork{{Workflow: &seed}})
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("seed failed: %v, %+v", err, out)
	}
	// The successor reads the committed head before acquiring its lease.
	// In that gap both the previous scheduler and the new claim own a pin.
	probe.check <- func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		tr := c.trees[first.TreeID]
		if tr.lease.Load() != nil || tr.refs != 2 || tr.idle.entry != nil {
			t.Error("scheduler dropped the tree during automatic handoff")
		}
	}
	close(one.done)
	two, page := next()
	if two.opts.Notebook == nil || two.opts.NotebookContext == nil || two.opts.ModelCall("", "", "", true) != nil {
		t.Fatal("successor lost supervisor notebook")
	}
	if _, err := one.opts.Notebook(t.Context(), driver.NotebookArgs{Action: "read", Section: "plan"}); err == nil {
		t.Fatal("stale supervisor read the successor's notebook")
	}
	recovery, err := two.opts.NotebookContext(t.Context(), 4096)
	if err != nil || !strings.Contains(recovery, "private-supervisor-plan") || !strings.Contains(recovery, q.Input) || strings.Contains(two.input, "private-supervisor-plan") {
		t.Fatalf("bad supervisor recovery: %v", err)
	}
	if len(probe.check) != 0 {
		t.Fatal("successor did not verify its boundary")
	}
	if page.Input != "" || !strings.Contains(two.opts.Rules.Text, "second round") ||
		!slices.Equal(page.Ready, []string{"planet"}) || len(page.Artifacts) != 1 || page.Artifacts[0].AttemptNo != 1 ||
		two.opts.Tasks.Parent.TreeID != first.TreeID || two.opts.Tasks.Parent.RunID == first.RunID {
		t.Fatalf("wrong successor: %s", two.input)
	}
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	p, err := tree.lease.Load().workflowProfile(*save.Workflow.Nodes[2].ProfileRef)
	if err != nil || p.InitialPrompt != planet.InitialPrompt {
		t.Fatalf("unstarted planet lost its original binding: %v", err)
	}
	close(two.done)
	waitTaskLease(t, c, first)
	requireStatus(t, c, localipc.RunParams(first), completed)
	if row := list(); row.Status != "needs_decision" || row.Title != q.Input {
		t.Fatalf("successful turn mistaken for completed workflow: %+v", row)
	}
	if _, err := os.Stat(filepath.Join(config, "platform", "v2", "profile-snapshots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected separate profile snapshots: %v", err)
	}
	var starts []startRecord
	for _, e := range readTree(t, log, first.TreeID) {
		if e.Type == runStarted {
			row, err := decodeVersionedTreeRecord(e, interactionVersion)
			if err != nil {
				t.Fatal(err)
			}
			starts = append(starts, row.(startRecord))
		}
	}
	if len(starts) != 2 || starts[0].WorkflowRef != q.Ref || starts[0].WorkflowGraph == nil || starts[0].Input.Ref == nil ||
		starts[0].PromptLanguage != q.PromptLanguage || starts[1].PromptLanguage != q.PromptLanguage ||
		starts[1].hasWorkflowHeader() || starts[1].WorkflowAttempt.AttemptNo != 2 || starts[1].Input.State != inputUnrecorded ||
		tree.state.workflow.NeedsDecision == nil || tree.state.workflow.NeedsDecision.Reason != workflow.NoProgress {
		t.Fatal("wrong workflow bindings, input archive or stopping condition")
	}
	if raw, err := log.ReadTreeInput(t.Context(), *starts[0].Input.Ref); err != nil || raw != q.Input {
		t.Fatalf("archived supervisor state instead of the first instruction: %q, %v", raw, err)
	}
	resume := localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "bypass"}
	_, err = c.StartTurn(resume)
	requireCode(t, err, "binding_mismatch")
	_, err = c.PrepareHandoff(localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: "codex", Model: "codex/test"})
	requireCode(t, err, "invalid_handoff")
	_, err = c.startTurn(resume, &workflowTurn{previousRunID: first.RunID})
	requireCode(t, err, "workflow_conflict")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(config, "platform", "v2", "workflow-snapshots", starts[0].WorkflowDigest+".json")); err != nil {
		t.Fatal(err)
	}
	cold := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	sessions, err := cold.ListWorkflowSessions(t.Context(), localipc.ListWorkflowSessionsParams{View: "active"})
	if err != nil || !sessions.Partial || len(sessions.WorkflowSessions) != 1 || sessions.WorkflowSessions[0].WorkflowName != q.Ref.WorkflowID ||
		sessions.WorkflowSessions[0].Title != q.Input || len(cold.trees) != 0 {
		t.Fatalf("lost history without its template snapshot: %+v %v", sessions, err)
	}
	requireStatus(t, cold, localipc.RunParams(first), completed)
	if cold.snapshot != nil || len(cold.workspaces) != 0 {
		t.Fatal("cold lookup initialized execution")
	}
}

func TestWorkflowStartEphemeralAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	w := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")).Workflow
	write := func() localipc.WorkflowStartParams {
		raw, err := w.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		writeCoreRule(t, config, "workflows/workflow-draft.json", string(raw))
		ref, err := w.Ref(driver.GlobalScope)
		if err != nil {
			t.Fatal(err)
		}
		return localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "draft"}
	}
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer conn.Close()
	c.factory = memoryFactory
	_, err = c.WorkflowStart(write())
	requireCode(t, err, "approval_unavailable")
	if len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("gate without a bridge opened an engine or tree")
	}
	w.Nodes, w.Edges, w.TerminalIDs = w.Nodes[1:], w.Edges[:1], []string{"planet"}
	q := write()
	home, work := indexFiles(t, config), indexFiles(t, dir)
	run, err := c.WorkflowStart(q)
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	if !maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir)) {
		t.Fatal("ephemeral execution wrote files")
	}
}
