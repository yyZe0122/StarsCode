package core

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func workflowForCore(t *testing.T, config string, profiles ...agentprofile.ProfileV1) localipc.WorkflowSaveParams {
	t.Helper()
	w := workflow.WorkflowV1{
		SchemaVersion: 1, WorkflowID: "draft", DisplayName: "Draft", State: workflow.Active,
		Nodes:       []workflow.Node{{NodeID: "gate", Kind: workflow.HumanGate}},
		TerminalIDs: []string{"gate"}, Limits: workflow.Limits{MaxTotalAttempts: 64},
	}
	for _, p := range profiles {
		id := p.ProfileID
		ref := writeChildProfile(t, config, driver.GlobalScope, p)
		n := workflow.Node{NodeID: id, Kind: p.Kind, ProfileRef: &ref}
		if p.Kind == workflow.Planet {
			w.Edges = append(w.Edges, workflow.Edge{EdgeID: id, Kind: workflow.Delegate, From: "star", To: id},
				workflow.Edge{EdgeID: id + "-review", Kind: workflow.Precedes, From: id, To: "gate"})
		}
		w.Nodes = append(w.Nodes, n)
	}
	return localipc.WorkflowSaveParams{Scope: driver.GlobalScope, WorkflowID: w.WorkflowID, ExpectedRevision: localipc.WorkflowAbsent, Workflow: w}
}

func TestWorkflowPreflightIPC(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	l := newTestListener()
	c := startTestCore(t, config, l, nil, noACPBackend(t))
	c.worktreeTests.command = func(*exec.Cmd) { t.Error("preflight invoked Git") }
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	star := treeProfileTemplate(workflow.Star, "lead")
	slot := treeProfileTemplate(workflow.Planet, "default")
	plain := slot
	plain.ProfileID, plain.Binding = "plain", agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
	isolated, image, codex, claude := plain, plain, plain, plain
	isolated.ProfileID, isolated.Worktree = "isolated", agentprofile.Isolated
	image.ProfileID, image.OutputModalities = "image", []string{agentprofile.Image}
	codex.ProfileID, codex.Mode, codex.Binding = "codex", driver.Plan, agentprofile.Binding{Driver: "codex", Model: "codex/chat"}
	claude.ProfileID, claude.Mode, claude.Binding = "claude", driver.Plan, agentprofile.Binding{Driver: "claude", Model: "claude/chat"}
	save := workflowForCore(t, config, star, slot, plain, isolated, image, codex, claude)
	peer := versionedPeer(t, l, localipc.GroupWorkflows)
	receipt := resultWire[localipc.WorkflowWriteResult](t, callWire(t, peer, "save", localipc.WorkflowSave, save), "save").WorkflowWrite
	q := localipc.WorkflowPreflightParams{Workspace: dir, Ref: workflow.Ref{Scope: receipt.Scope, WorkflowID: receipt.WorkflowID, Revision: receipt.Revision}}
	want := []localipc.WorkflowNodePreflight{
		{NodeID: "claude", Driver: "claude", State: "blocked", Reason: "strict_plan_unsupported"},
		{NodeID: "codex", Driver: "codex", State: "blocked", Reason: "strict_plan_unsupported"},
		{NodeID: "gate", State: "conditional", Reason: "human_approval_required"},
		{NodeID: "image", Driver: "native", State: "blocked", Reason: "modality_unsupported"},
		{NodeID: "isolated", Driver: "native", State: "conditional", Reason: "worktree_check_required"},
		{NodeID: "plain", Driver: "native", State: "conditional", Reason: "parent_call_required"},
		{NodeID: "planet", Driver: "native", State: "conditional", Reason: "parent_call_required"},
		{NodeID: "star", Driver: "native", State: "allowed", Reason: "supported"},
	}
	check := func(basis string) {
		t.Helper()
		got := resultWire[localipc.WorkflowPreflightResult](t, callWire(t, peer, basis, localipc.WorkflowPreflight, q), basis)
		if got.Ref != q.Ref || got.Basis != basis || !slices.Equal(got.Nodes, want) {
			t.Fatalf("preflight: %+v", got)
		}
	}
	check("prospective")
	q.IncludeBudget = true
	withBudgets := resultWire[localipc.WorkflowPreflightResult](t, callWire(t, peer, "limits", localipc.WorkflowPreflight, q), "limits")
	q.IncludeBudget = false
	for _, node := range withBudgets.Nodes {
		if (node.Budget != nil) != (node.Driver == driver.NativeID && node.State != "blocked") {
			t.Fatalf("unexpected node budget: %+v", node)
		}
	}
	if c.snapshot != nil || c.runtimeRevision != "" || c.slotLimit != 0 || len(c.workspaces) != 0 || len(c.trees) != 0 {
		t.Fatal("preflight initialized the runtime")
	}
	if _, err := c.loadSnapshot(); err != nil {
		t.Fatal(err)
	}
	check("running")
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	claude.InitialPrompt = "changed"
	writeChildProfile(t, config, driver.GlobalScope, claude)
	want[0].Driver, want[0].Reason = "", "profile_conflict"
	want[1].Reason = "unknown_provider"
	check("prospective")
	get := localipc.WorkflowGetParams{Scope: receipt.Scope, WorkflowID: receipt.WorkflowID}
	got := resultWire[localipc.WorkflowGetResult](t, callWire(t, peer, "get", localipc.WorkflowGet, get), "get")
	if got.Revision != receipt.Revision || got.Diagnostic == nil || got.Diagnostic.NodeID != "claude" {
		t.Fatal("lost invalid profile location")
	}
	save.ExpectedRevision = receipt.Revision
	if e, ok := callWire(t, peer, "invalid", localipc.WorkflowSave, save).(localipc.Error); !ok ||
		e.Code != "workflow_invalid" || e.Diagnostic == nil || *e.Diagnostic != *got.Diagnostic {
		t.Fatalf("save diagnostic: %+v", e)
	}
	a := localipc.WorkflowArchiveParams{Scope: receipt.Scope, WorkflowID: receipt.WorkflowID, ExpectedRevision: receipt.Revision}
	archived := resultWire[localipc.WorkflowWriteResult](t, callWire(t, peer, "archive", localipc.WorkflowArchive, a), "archive")
	sessionWireError(t, peer, "stale", localipc.WorkflowPreflight, q, "workflow_conflict")
	a.ExpectedRevision = archived.WorkflowWrite.Revision
	deleted := resultWire[localipc.WorkflowWriteResult](t, callWire(t, peer, "delete", localipc.WorkflowDelete, localipc.WorkflowDeleteParams(a)), "delete")
	if deleted.WorkflowWrite.Revision != localipc.WorkflowAbsent {
		t.Fatal(deleted)
	}
}

func TestWorkflowEphemeralCeiling(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	star := treeProfileTemplate(workflow.Star, "lead")
	star.PermissionCeiling = []string{"file_write"}
	p := workflowForCore(t, config, star, treeProfileTemplate(workflow.Planet, "draft"))
	raw, err := p.Workflow.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, config, "workflows/workflow-draft.json", string(raw))
	home, work := indexFiles(t, config), indexFiles(t, dir)
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupWorkflows}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	page := resultWire[localipc.WorkflowsListResult](t, callWire(t, peer, "list", localipc.WorkflowsList, localipc.WorkflowsListParams{Workspace: dir}), "list")
	if len(page.Workflows) != 1 || peer.Negotiated().Mode != localipc.ModeEphemeral || peer.Negotiated().Allows(localipc.WorkflowSave) {
		t.Fatal("unexpected temporary workflow access")
	}
	q := localipc.WorkflowPreflightParams{Workspace: dir, Ref: workflow.Ref{Scope: p.Scope, WorkflowID: p.WorkflowID, Revision: page.Workflows[0].Revision}}
	got := resultWire[localipc.WorkflowPreflightResult](t, callWire(t, peer, "check", localipc.WorkflowPreflight, q), "check")
	if len(got.Nodes) != 3 || !reflect.DeepEqual(got.Nodes[1], localipc.WorkflowNodePreflight{NodeID: "planet", Driver: "native", State: "blocked", Reason: "parent_delegation_blocked", Failure: providerapi.NewFailure("admission_denied")}) ||
		!reflect.DeepEqual(got.Nodes[2], localipc.WorkflowNodePreflight{NodeID: "star", Driver: "native", State: "blocked", Reason: "star_task_missing", Failure: providerapi.NewFailure("admission_denied")}) {
		t.Fatalf("delegation exceeded root permission ceiling: %+v", got)
	}
	_, err = c.WorkflowSave(t.Context(), p)
	requireCode(t, err, "unsupported_command")
	if c.snapshot != nil || !maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir)) {
		t.Fatal("ephemeral workflow access changed storage or pinned a snapshot")
	}
}
