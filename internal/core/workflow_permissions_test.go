package core

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func savePermissionGraph(t *testing.T, c *Core, save localipc.WorkflowSaveParams) workflow.Ref {
	t.Helper()
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	return workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}
}

func permissionReport(t *testing.T, c *Core, q localipc.WorkflowPreflightParams) *localipc.WorkflowPermissionPlan {
	t.Helper()
	report, err := c.WorkflowPreflight(t.Context(), q)
	if err != nil || report.PermissionPlan == nil {
		t.Fatalf("preflight %v, %+v", err, report.Nodes)
	}
	if _, err := localipc.EncodeFrame(localipc.Result{RequestID: "report", Value: report}); err != nil {
		t.Fatalf("invalid preflight result %+v: %v", report.PermissionPlan, err)
	}
	return report.PermissionPlan
}

func TestWorkflowPermissionPlanFiveNodes(t *testing.T) {
	const native = "test/vendor/native"
	const codex = "work/vendor/model"
	for _, main := range []string{codex, native} {
		t.Run(main, func(t *testing.T) {
			// A Codex parent forces approval even on a full-access Claude
			// child. With a Native parent the child's own instance forces it.
			f := newClaudePolicyCase(t, main == native, nil)
			f.setup.Approval = main == codex
			f.configure(t, schedulerChat(1, 2, 12, 0), true)
			c := f.open(t, f.log)
			star := treeProfileTemplate(workflow.Star, "coordinate")
			star.PermissionCeiling = []string{"task", "file_write", "shell"}
			read := treeProfileTemplate(workflow.Planet, "explore only")
			read.Role, read.Mode, read.PermissionCeiling = driver.RoleExplore, driver.Plan, []string{}
			build := treeProfileTemplate(workflow.Planet, "build")
			build.ProfileID, build.PermissionCeiling = "build", []string{"file_write", "shell"}
			verify := build
			verify.ProfileID, verify.PermissionCeiling = "verify", []string{"shell"}
			save := workflowForCore(t, f.config, star, read, build, verify)
			g := &save.Workflow
			g.Nodes[2].Model, g.Nodes[3].Model, g.Nodes[4].Model = claudeModel, codex, claudeModel
			other := g.Nodes[2]
			other.NodeID = "review"
			if main == native {
				other.Model = native
			}
			g.Nodes = append(g.Nodes, other)
			g.Edges = append(g.Edges, workflow.Edge{EdgeID: "review", Kind: workflow.Delegate, From: "star", To: "review"},
				workflow.Edge{EdgeID: "finish", Kind: workflow.Precedes, From: "review", To: "gate"})
			ref := savePermissionGraph(t, c, save)
			intents := []localipc.WorkflowPermissionIntent{
				{NodeID: "star", Intent: localipc.WorkflowExecute}, {NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly},
				{NodeID: "build", Intent: localipc.WorkflowExecute}, {NodeID: "verify", Intent: localipc.WorkflowExecute},
				{NodeID: "review", Intent: localipc.WorkflowPreferReadOnly},
			}
			q := localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, MainModel: main, PermissionIntents: intents, ShareTaskReports: true}
			plan := permissionReport(t, c, q)
			if !plan.RequiresConfirmation || !plan.ShareTaskReports || len(plan.Nodes) != 5 || !ruleHashPattern.MatchString(plan.Digest) {
				t.Fatalf("%+v", plan)
			}
			for _, n := range plan.Nodes {
				delta := []string{"file_write", "mcp", "shell"}
				readOnly := "none"
				switch n.NodeID {
				case "planet", "review":
					readOnly = "instruction"
					if n.Model == native {
						delta = []string{}
						readOnly = "enforced"
					}
				case "build", "star":
					delta = []string{"mcp"}
				case "verify":
					delta = []string{"file_write", "mcp"}
				}
				if n.ReadOnly != readOnly || !slices.Equal(n.AddedPermissions, delta) || slices.Contains(n.Permissions, "task") != (n.NodeID == "star") {
					t.Fatalf("node %+v", n)
				}
			}
			// The public result and request must also round-trip as a pair.
			peer, _ := dialClaudePeer(t, c, localipc.GroupWorkflows)
			reply := resultWire[localipc.WorkflowPreflightResult](t, callWire(t, peer, "policy", localipc.WorkflowPreflight, q), "policy")
			if reply.PermissionPlan.Digest != plan.Digest || reply.PermissionPlan.ShareScope != plan.ShareScope {
				t.Fatal("different wire plan")
			}
			start := localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, MainModel: main, PermissionIntents: intents, ShareTaskReports: true, Input: "task"}
			for _, digest := range []string{"", strings.Repeat("f", 64)} {
				start.AcceptedPermissionDigest = digest
				_, err := c.WorkflowStart(start)
				requireCode(t, err, "permission_escalation")
			}
			start.AcceptedPermissionDigest = plan.Digest
			start.Workspace = t.TempDir()
			_, err := c.WorkflowStart(start)
			requireCode(t, err, "permission_escalation")
			start.Workspace, start.ShareTaskReports = f.work, false
			_, err = c.WorkflowStart(start)
			requireCode(t, err, "permission_escalation")
			start.ShareTaskReports = true
			start.MainModel = claudeModel
			_, err = c.WorkflowStart(start)
			requireCode(t, err, "permission_escalation")
			start.MainModel = main
			if main == native {
				endpoint := f.url
				f.url += "/different"
				f.configure(t, schedulerChat(1, 2, 12, 0), true)
				if permissionReport(t, c, q).ShareScope == plan.ShareScope {
					t.Fatal("changed recipient endpoint kept the sharing preference")
				}
				_, err = c.WorkflowStart(start)
				requireCode(t, err, "permission_escalation")
				f.url = endpoint
			}
			f.approval, f.setup.Approval = false, false
			f.configure(t, schedulerChat(1, 2, 12, 0), true)
			if permissionReport(t, c, q).ShareScope == plan.ShareScope {
				t.Fatal("changed approval policy kept the sharing preference")
			}
			_, err = c.WorkflowStart(start)
			requireCode(t, err, "permission_escalation")
			f.approval, f.setup.Approval = main == native, main == codex
			f.configure(t, schedulerChat(1, 2, 12, 0), true)
			if len(f.methods(t)) != 0 || f.engines.Load() != 0 || len(f.requestsSeen()) != 0 || len(c.trees) != 0 {
				t.Fatal("rejected launch reached execution")
			}
			wf := &workflowTurn{ref: ref, mainModel: main, intents: intents, share: true, accepted: plan.Digest}
			roots, err := c.chooseWorkflowRoot(f.work, wf, "")
			if err != nil {
				t.Fatal(err)
			}
			defer c.releaseSnapshot(roots[0].snapshot)
			if len(roots) != 1 || roots[0].spec.Selection.Model != main || wf.permissions.grant("planet").PermissionMode != "approval" ||
				wf.permissions.grant("planet").Selection.Role != driver.RoleGeneral || wf.graph.Profile("planet").Role != driver.RoleExplore ||
				wf.graph.Profile("planet") != wf.graph.Profile("review") || wf.graph.Profile("star").PermissionCeiling&driver.MCP != 0 {
				t.Fatal("wrong frozen or executable policy")
			}
			q.PermissionIntents = slices.Clone(intents)
			q.PermissionIntents[0].Intent = localipc.WorkflowStrictReadOnly
			if got, err := c.WorkflowPreflight(t.Context(), q); err != nil || got.PermissionPlan != nil || !slices.ContainsFunc(got.Nodes, func(n localipc.WorkflowNodePreflight) bool { return n.State == "blocked" }) {
				t.Fatalf("strict parent %+v %v", got, err)
			}
			q.PermissionIntents = nil
			if got, err := c.WorkflowPreflight(t.Context(), q); err != nil || got.PermissionPlan != nil {
				t.Fatalf("report switch granted tools %+v %v", got, err)
			}
			for _, id := range []string{"gate", "missing", "star"} {
				q.PermissionIntents = append(slices.Clone(intents), localipc.WorkflowPermissionIntent{NodeID: id, Intent: localipc.WorkflowExecute})
				_, err := c.WorkflowPreflight(t.Context(), q)
				requireCode(t, err, "invalid_selection")
				if id == "gate" {
					sessionWireError(t, peer, "bad-gate", localipc.WorkflowPreflight, q, "invalid_selection")
				}
			}
		})
	}
}

func TestWorkflowPermissionStartOfficialAndReplay(t *testing.T) {
	f := newClaudeCase(t, func(w http.ResponseWriter, input string, _ providerapi.Message) {
		if !strings.Contains(input, "Execute this workflow step") {
			t.Errorf("wrong native request")
		}
		writeSelectionReply(w, `{"outputs":[]}`)
	})
	f.setBehavior(t, "workflow")
	c := f.open(t, f.log)
	star, planet := treeProfileTemplate(workflow.Star, "coordinate"), treeProfileTemplate(workflow.Planet, "frozen child")
	star.Role, star.Mode, star.PermissionCeiling = driver.RoleExplore, driver.Plan, []string{"task"}
	star.Binding = agentprofile.Binding{Driver: "codex", Model: "work/vendor/model"}
	planet.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
	save := workflowForCore(t, f.config, star, planet)
	g := &save.Workflow
	g.Nodes, g.TerminalIDs = g.Nodes[1:], []string{"planet"}
	g.Limits.MaxTotalAttempts = 2
	port := []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	g.Nodes[0].Outputs, g.Nodes[1].Inputs = port, port
	g.Edges[1] = workflow.Edge{EdgeID: "source", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "doc", InputPort: "doc"}
	ref := savePermissionGraph(t, c, save)
	intents := []localipc.WorkflowPermissionIntent{{NodeID: "star", Intent: localipc.WorkflowPreferReadOnly}, {NodeID: "planet", Intent: localipc.WorkflowStrictReadOnly}}
	q := localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, PermissionIntents: intents, ShareTaskReports: true}
	plan := permissionReport(t, c, q)
	if !plan.RequiresConfirmation {
		t.Fatal("missing approval")
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "start", PermissionIntents: intents, ShareTaskReports: true, AcceptedPermissionDigest: plan.Digest})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	rows := readTree(t, f.log, run.TreeID)
	first := claudeRecord[startRecord](t, rows[0])
	if first.Profile.Role != driver.RoleGeneral || first.Selection.Permission != driver.AllEffects ||
		first.WorkflowGraph.Profile("star").Role != driver.RoleExplore || first.WorkflowGrants.Digest != plan.Digest {
		t.Fatalf("wrong star %+v", first.Profile)
	}
	s := emptyTree(run.TreeID)
	projectProfileRow(t, s, runStarted, first, true)
	projection, _, err := checkedTreePayload(treeProjection{TreeView: s.view}, runStarted, first, rows[0].Payload)
	if err != nil || strings.Contains(string(projection), plan.Digest) || strings.Contains(string(projection), "workflow_permissions") {
		t.Fatalf("private grants in public view %v", err)
	}
	if !s.canShareTaskReport(s.workflow.Root, "planet", "") || s.canShareTaskReport(s.workflow.Root, "star", "doc") {
		t.Fatal("wrong sharing scope")
	}
	for _, mutate := range []func(*startRecord){
		func(r *startRecord) { r.WorkflowGrants = nil },
		func(r *startRecord) { r.WorkflowGrants.Share = false },
		func(r *startRecord) { r.WorkflowGrants.Nodes[0].Added = driver.Shell },
		func(r *startRecord) { r.WorkflowModels[0].Binding.Identity = strings.Repeat("a", 64) },
		func(r *startRecord) { r.WorkspaceID += "other" },
		func(r *startRecord) { r.WorkflowRef.Scope = driver.ProjectScope },
		func(r *startRecord) { r.WorkflowRef.Revision = strings.Repeat("b", 64) },
		func(r *startRecord) { r.WorkflowGrants.Version++ },
	} {
		bad := claudeRecord[startRecord](t, rows[0])
		mutate(&bad)
		projectProfileRow(t, emptyTree(run.TreeID), runStarted, bad, false)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cold := f.open(t, f.log)
	// Historical permission grants must be readable without any live driver.
	clear(cold.drivers)
	requireStatus(t, cold, localipc.RunParams(run), completed)
}

func TestWorkflowSharingPreviewAndAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":"https://example.invalid"},"models":{"model":{},"other":{}}}},"mcp":{"enabled":false}}`)
	c, _, _ := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "p"))
	ref := savePermissionGraph(t, c, save)
	q := localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref}
	if got, err := c.WorkflowPreflight(t.Context(), q); err != nil || got.PermissionPlan != nil {
		t.Fatalf("plain preflight acquired a grant: %+v, %v", got, err)
	}
	q.ReviewSharing = true
	off := permissionReport(t, c, q)
	q.ShareTaskReports, q.ReviewSharing = true, false
	on := permissionReport(t, c, q)
	if on.ShareScope != off.ShareScope || !ruleHashPattern.MatchString(off.ShareScope) ||
		on.Digest == off.Digest || on.ShareScope == on.Digest || off.ShareScope == off.Digest ||
		!on.ShareTaskReports || off.ShareTaskReports || off.RequiresConfirmation {
		t.Fatalf("sharing and launch authority were conflated: %+v, %+v", on, off)
	}
	q.Workspace = t.TempDir()
	if permissionReport(t, c, q).ShareScope == on.ShareScope {
		t.Fatal("sharing preference crossed workspaces")
	}
	q.Workspace = dir
	q.MainModel = "test/other"
	if permissionReport(t, c, q).ShareScope == on.ShareScope {
		t.Fatal("sharing preference crossed recipient models")
	}
	q.MainModel = ""
	q.PermissionIntents = []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowStrictReadOnly}}
	if permissionReport(t, c, q).ShareScope == on.ShareScope {
		t.Fatal("sharing preference crossed permission intents")
	}
	q.PermissionIntents = nil
	for _, accepted := range []string{"", off.ShareScope, on.Digest} {
		_, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "go", ReviewSharing: true, AcceptedPermissionDigest: accepted})
		requireCode(t, err, "permission_escalation")
	}
	wf := &workflowTurn{ref: ref, reviewSharing: true, accepted: off.Digest}
	roots, err := c.chooseWorkflowRoot(dir, wf, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.releaseSnapshot(roots[0].snapshot)
	if len(roots) != 2 || wf.permissions != nil || slices.ContainsFunc(roots, func(root rootChoice) bool { return root.grants != nil }) {
		t.Fatal("a preview changed automatic routing or resume grants")
	}
	shared := &workflowTurn{ref: ref, share: true, accepted: on.Digest}
	pinned, err := c.chooseWorkflowRoot(dir, shared, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.releaseSnapshot(pinned[0].snapshot)
	if len(pinned) != 1 || !shared.permissions.Share || pinned[0].spec.Selection.Model != roots[0].spec.Selection.Model {
		t.Fatal("sharing did not pin the reviewed candidate")
	}
	save.ExpectedRevision = ref.Revision
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	q.Ref = savePermissionGraph(t, c, save)
	if permissionReport(t, c, q).ShareScope == on.ShareScope {
		t.Fatal("changed graph revision and text ports retained the sharing preference")
	}
}

func TestWorkflowPermissionNativeAndReportScope(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 2, 3, 8))
	log := memorySQLite(t)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "p"))
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	ref := savePermissionGraph(t, c, save)
	intents := []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}}
	q := localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref, PermissionIntents: intents}
	plan := permissionReport(t, c, q)
	q.IncludeBudget = true
	if permissionReport(t, c, q).Digest != plan.Digest {
		t.Fatal("read-only model budgets changed the permission plan")
	}
	if plan.RequiresConfirmation || plan.ShareTaskReports || plan.Nodes[0].ReadOnly != "enforced" || plan.Nodes[0].Mode != "plan" {
		t.Fatal(plan)
	}
	start := localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "task", PermissionIntents: intents}
	_, err := c.WorkflowStart(start)
	requireCode(t, err, "permission_escalation")
	start.AcceptedPermissionDigest = plan.Digest
	run, err := c.WorkflowStart(start)
	if err != nil {
		t.Fatal(err)
	}
	call := <-calls
	defer close(call.finish)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	s := tree.state
	if s.canShareTaskReport(call.tasks.Parent, "planet", "doc") {
		t.Error("unapproved share")
	}
	if s.checkWorkflowControlModel(workflow.Control{NodeID: "planet", Model: "test/new"}) == nil {
		t.Error("amend bypass")
	}
	tree.mu.Unlock()
	work := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: call.tasks.Parent.Seq, NodeID: "planet", Model: "test/model"},
		RunWorkflow: func(_ context.Context, n AdmittedNode, _ string, _ bool, opts driver.TurnOptions) (string, error) {
			if n.Selection.Mode != driver.Plan || n.Selection.Permission != 0 {
				t.Error("native planet regained tools")
			}
			receipt, err := opts.TaskStarted(opts.TaskRules.Summary())
			if err != nil {
				return "", err
			}
			return "draft", receipt(opts.TaskRules.SHA256())
		}}
	out, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{work})
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("step %+v %v", out, err)
	}
	var decoded map[string]any
	first := readTree(t, log, run.TreeID)[0]
	if err := json.Unmarshal(first.Payload, &decoded); err != nil || decoded["workflow_permissions"] == nil {
		t.Fatal("missing launch evidence")
	}
}

func TestWorkflowPermissionReadOnlyDriftWithinGrants(t *testing.T) {
	const native = "test/vendor/native"
	f := newClaudePolicyCase(t, true, nil)
	c := f.open(t, f.log)
	star := treeProfileTemplate(workflow.Star, "")
	star.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: native}
	planet := treeProfileTemplate(workflow.Planet, "review only")
	ref := savePermissionGraph(t, c, workflowForCore(t, f.config, star, planet))
	setSubagent := func(model string) {
		t.Helper()
		_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: currentView(t, c).SavedRevision,
			Ops: []providerconfig.Operation{{Op: "set_binding", Slot: providerconfig.RoleSubagent, Ref: &model}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	setSubagent(native)
	q := localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref,
		PermissionIntents: []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}}}
	before := permissionReport(t, c, q)
	setSubagent(claudeModel)
	after := permissionReport(t, c, q)
	if before.RequiresConfirmation || after.RequiresConfirmation || before.ShareTaskReports || after.ShareTaskReports ||
		before.Nodes[1].Model != native || after.Nodes[1].Model != native || before.Digest == after.Digest || before.ShareScope == after.ShareScope ||
		before.Nodes[0].Model != native || before.Nodes[0].ReadOnly != "enforced" ||
		after.Nodes[0].Model != claudeModel || after.Nodes[0].ReadOnly != "instruction" {
		t.Fatalf("expected only the planet's read-only guarantee to change: %+v -> %+v", before, after)
	}
	start := localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "review", PermissionIntents: q.PermissionIntents}
	for _, digest := range []string{"", before.Digest} {
		start.AcceptedPermissionDigest = digest
		_, err := c.WorkflowStart(start)
		requireCode(t, err, "permission_escalation")
	}
	if len(f.methods(t)) != 0 || f.engines.Load() != 0 || len(f.requestsSeen()) != 0 || len(c.trees) != 0 {
		t.Fatal("unreviewed read-only downgrade reached execution")
	}
}

func TestWorkflowPermissionCandidatesAndLimits(t *testing.T) {
	const native = "test/vendor/native"
	for _, test := range []string{"automatic", "ordered", "no-mcp", "no-task", "isolated", "strict", "undeclared"} {
		t.Run(test, func(t *testing.T) {
			f := newClaudePolicyCase(t, true, nil)
			if test == "no-mcp" {
				f.configure(t, schedulerChat(1, 2, 12, 0), false)
			}
			c := f.open(t, f.log)
			star := treeProfileTemplate(workflow.Star, "")
			planet := treeProfileTemplate(workflow.Planet, "explore only")
			planet.Role, planet.Mode, planet.PermissionCeiling = driver.RoleExplore, driver.Plan, []string{}
			intent := localipc.WorkflowPreferReadOnly
			switch test {
			case "ordered":
				planet.Binding = agentprofile.Binding{Driver: "codex", Model: "missing/model"}
				planet.Fallbacks = []agentprofile.Binding{{Driver: "claude", Model: claudeModel}}
			case "no-task":
				star.PermissionCeiling = []string{"file_write", "shell", "mcp"}
			case "isolated":
				planet.Worktree = agentprofile.Isolated
			case "strict":
				intent = localipc.WorkflowStrictReadOnly
			}
			save := workflowForCore(t, f.config, star, planet)
			if test != "automatic" && test != "ordered" {
				save.Workflow.Nodes[2].Model = claudeModel
			}
			ref := savePermissionGraph(t, c, save)
			q := localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, MainModel: native,
				PermissionIntents: []localipc.WorkflowPermissionIntent{{NodeID: "star", Intent: localipc.WorkflowExecute}}}
			if test != "undeclared" {
				q.PermissionIntents = append(q.PermissionIntents, localipc.WorkflowPermissionIntent{NodeID: "planet", Intent: intent})
			}
			switch test {
			case "automatic":
				plan := permissionReport(t, c, q)
				if plan.RequiresConfirmation || plan.Nodes[0].Model != native || plan.Nodes[0].ReadOnly != "enforced" {
					t.Fatalf("expanded instead of choosing available Plan %+v", plan)
				}
			case "ordered":
				plan := permissionReport(t, c, q)
				if !plan.RequiresConfirmation || plan.Nodes[0].Model != claudeModel || plan.Nodes[0].ReadOnly != "instruction" {
					t.Fatalf("wrong fallback %+v", plan)
				}
			default:
				got, err := c.WorkflowPreflight(t.Context(), q)
				if err != nil || got.PermissionPlan != nil || !slices.ContainsFunc(got.Nodes, func(n localipc.WorkflowNodePreflight) bool { return n.State == "blocked" }) {
					t.Fatalf("ignored hard limit %+v %v", got, err)
				}
			}
			if f.engines.Load() != 0 || len(f.methods(t)) != 0 || len(f.requestsSeen()) != 0 || f.gitCalls.Load() != 0 {
				t.Fatal("preflight reached execution")
			}
		})
	}
}

func TestWorkflowPermissionBoundModelsAndReports(t *testing.T) {
	f := newClaudePolicyCase(t, true, nil)
	c, _, calls := startTaskTreeCore(t, f.config, f.log, session.NewMemory())
	save := workflowForCore(t, f.config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "review only"))
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	ref := savePermissionGraph(t, c, save)
	intents := []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}}
	plan := permissionReport(t, c, localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, PermissionIntents: intents, ShareTaskReports: true})
	if plan.RequiresConfirmation || plan.Nodes[0].Model != claudeModel || plan.Nodes[0].ReadOnly != "instruction" {
		t.Fatalf("expected preferred recipient within existing ceiling %+v", plan)
	}
	start := localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "launch", PermissionIntents: intents, ShareTaskReports: true}
	_, err := c.WorkflowStart(start)
	requireCode(t, err, "permission_escalation")
	start.AcceptedPermissionDigest = plan.Digest
	run, err := c.WorkflowStart(start)
	if err != nil {
		t.Fatal(err)
	}
	call := <-calls
	defer close(call.finish)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	s, r := tree.state, tree.lease.Load()
	parent := call.tasks.Parent
	other := parent
	other.Seq++
	if !s.canShareTaskReport(parent, "planet", "") || !s.canShareTaskReport(parent, "planet", "doc") ||
		s.canShareTaskReport(parent, "planet", "other") || s.canShareTaskReport(parent, "gate", "") || s.canShareTaskReport(other, "planet", "") {
		t.Fatal("incorrect sender, recipient or port")
	}
	page, err := c.workflowModelPage(call.ctx, r.root, "planet", "")
	var models taskModelPage
	if err != nil || json.Unmarshal([]byte(page), &models) != nil || len(models.Models) != 1 || models.Models[0].Model != claudeModel ||
		!models.Models[0].Preselected || !models.Models[0].Approval || models.Models[0].Delegate {
		t.Fatalf("unexpected model choices %s %v", page, err)
	}
	req, step, err := c.planetStep(call.ctx, r, parent, driver.TaskWork{Workflow: &driver.WorkflowAction{
		Action: "step", NodeID: "planet", Model: claudeModel, StateSeq: s.workflow.StateSeq,
	}})
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := c.workflowPlanetPrompt(call.ctx, run.TreeID, step, r.promptLanguage)
	if err != nil || step.readOnlyNote == "" || !strings.Contains(prompt, step.readOnlyNote) {
		t.Fatalf("missing read-only instruction %v", err)
	}
	p, err := r.workflowProfile(*req.ProfileRef)
	if err != nil {
		t.Fatal(err)
	}
	owner := s.childParent(run.TreeID, r.root.adapter)
	choice, err := c.preparePlanetStep(call.ctx, r, owner, req, "", p, step.node, claudeModel)
	if err != nil || choice.evidence.PermissionMode != "approval" {
		t.Fatalf("lost approval %v", err)
	}
	choice.evidence.PermissionMode = "full"
	if s.workflowGrants.check("planet", choice.binding.selection, choice.evidence) == nil {
		t.Fatal("weaker approval accepted")
	}
	req.Selection.Model = "test/vendor/native"
	if _, err := c.preparePlanetStep(call.ctx, r, owner, req, "", p, step.node, req.Selection.Model); err != driver.BindingMismatch {
		t.Fatalf("uncovered first choice %v", err)
	}
}

func TestWorkflowPermissionOfficialPlanetKeepsExploreRules(t *testing.T) {
	f := newClaudePolicyCase(t, true, nil)
	writeCoreRule(t, f.config, "agents/index.json", `{"role":{"explore":"rule-read"}}`)
	writeCoreRule(t, f.config, "agents/rule-read/AGENTS.md", "original explorer policy")
	star := treeProfileTemplate(workflow.Star, "")
	star.PermissionCeiling = []string{"task", "file_write", "shell"}
	planet := treeProfileTemplate(workflow.Planet, "original explorer prompt")
	planet.Role, planet.Mode, planet.PermissionCeiling = driver.RoleExplore, driver.Plan, []string{}
	planet.Binding = agentprofile.Binding{Driver: "claude", Model: claudeModel}
	save := workflowForCore(t, f.config, star, planet)
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "doc", TypeID: "draft", Modality: "text"}}
	c, _, calls := startTaskTreeCore(t, f.config, f.log, session.NewMemory())
	ref := savePermissionGraph(t, c, save)
	intents := []localipc.WorkflowPermissionIntent{
		{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}, {NodeID: "star", Intent: localipc.WorkflowExecute},
	}
	q := localipc.WorkflowPreflightParams{Workspace: f.work, Ref: ref, PermissionIntents: intents}
	plan := permissionReport(t, c, q)
	if !plan.RequiresConfirmation || len(plan.Nodes[0].AddedPermissions) != 3 || !slices.Equal(plan.Nodes[1].AddedPermissions, []string{"mcp"}) {
		t.Fatalf("missing parent or child grant %+v", plan)
	}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: f.work, Ref: ref, Input: "review",
		PermissionIntents: intents, AcceptedPermissionDigest: plan.Digest})
	if err != nil {
		t.Fatal(err)
	}
	call := <-calls
	defer close(call.finish)
	work := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: call.tasks.Parent.Seq, NodeID: "planet"}}
	out, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{work})
	if err != nil || len(out) != 1 || out[0].Err != nil {
		t.Fatalf("step %+v %v", out, err)
	}
	events := f.events(t, "")
	if !slices.ContainsFunc(events, func(e claudeTrace) bool {
		return strings.Contains(e.RuleText, "original explorer policy") && strings.Contains(e.RuleText, planet.InitialPrompt)
	}) || !slices.ContainsFunc(events, func(e claudeTrace) bool { return strings.Contains(e.Content, "This node is read-only") }) {
		t.Fatal("explore rule, prompt or constraint lost")
	}
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	s := tree.state
	child := s.nodes[s.workflow.Nodes["planet"].TaskID]
	if s.workflow.Graph.Profile("planet").Role != driver.RoleExplore || child.profile.Role != driver.RoleGeneral ||
		child.selection.Permission != driver.MutatingEffects || child.binding.PermissionMode != "approval" {
		t.Fatal("original or admitted planet policy changed")
	}
}
