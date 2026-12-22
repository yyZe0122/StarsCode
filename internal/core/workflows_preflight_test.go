package core

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPreflightDelegation(t *testing.T) {
	explore := treeProfileTemplate(workflow.Star, "")
	explore.Role, explore.Mode, explore.PermissionCeiling = driver.RoleExplore, driver.Plan, []string{}
	coordinator := explore
	coordinator.Role, coordinator.PermissionCeiling = driver.RoleGeneral, []string{"task"}
	withTask := coordinator
	withTask.Role = driver.RoleExplore
	writer := coordinator
	writer.Mode, writer.PermissionCeiling = driver.Agent, []string{"file_write", "task"}
	supervisor := writer
	supervisor.PermissionCeiling = []string{"shell", "task"}
	acp := treeProfileTemplate(workflow.Star, "")
	acp.Binding = agentprofile.Binding{Driver: "acp", Model: acpTestModel}
	verify := treeProfileTemplate(workflow.Planet, "")
	verify.PermissionCeiling = []string{"shell"}
	verify.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
	read := verify
	read.Mode, read.PermissionCeiling = driver.Plan, []string{}
	for _, tc := range []struct {
		name                     string
		star, planet             agentprofile.ProfileV1
		chat                     string
		summary                  bool
		starReason, planetReason string
		startError               localipc.CommandError
	}{
		{"missing", explore, verify, "", false, "star_task_missing", "parent_delegation_blocked", "permission_escalation"},
		{"summary grants nothing", explore, verify, "", true, "star_task_missing", "parent_delegation_blocked", "permission_escalation"},
		{"Task alone", withTask, verify, "", false, "supported", "parent_permission_narrowed", ""},
		{"different effect", writer, verify, "", true, "supported", "parent_permission_narrowed", ""},
		{"shared Shell", supervisor, verify, "", false, "supported", "parent_call_required", ""},
		{"read only", coordinator, read, "", false, "supported", "parent_call_required", ""},
		{"disabled", supervisor, verify, `{"task":{"enabled":false}}`, false, "task_disabled", "parent_delegation_blocked", "permission_escalation"},
		{"depth", supervisor, verify, taskTreeChat(0, 4, 0), false, "tree_depth_limit", "parent_delegation_blocked", "tree_depth_limit"},
		{"nodes", supervisor, verify, taskTreeChat(1, 1, 0), false, "tree_node_limit", "parent_delegation_blocked", "tree_node_limit"},
		{"unsupported host", acp, read, "", false, "host_tasks_unsupported", "parent_delegation_blocked", "permission_escalation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			if tc.star.Binding.Driver == "acp" {
				writeACPCoreConfig(t, config, 0, true, true)
			} else {
				writeTaskTreeConfig(t, config, "https://example.invalid", tc.chat)
			}
			c := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
			save := workflowForCore(t, config, tc.star, tc.planet)
			g := &save.Workflow
			g.Nodes, g.Edges, g.TerminalIDs = g.Nodes[1:], g.Edges[:1], []string{"planet"}
			if tc.summary {
				port := []workflow.Port{{PortID: "task_summary", TypeID: "task_summary", Modality: "text"}}
				g.Nodes[0].Outputs, g.Nodes[1].Inputs = port, port
				g.Edges = append(g.Edges, workflow.Edge{EdgeID: "summary", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "task_summary", InputPort: "task_summary"})
			}
			got, err := c.WorkflowSave(t.Context(), save)
			if err != nil {
				t.Fatal(err)
			}
			ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}
			report, err := c.WorkflowPreflight(t.Context(), localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref})
			if err != nil || c.snapshot != nil || len(report.Nodes) != 2 || report.Nodes[0].Reason != tc.planetReason || report.Nodes[1].Reason != tc.starReason {
				t.Fatalf("preflight %+v, %v", report, err)
			}
			if tc.startError != "" {
				if report.Nodes[0].State != "blocked" || report.Nodes[1].State != "blocked" {
					t.Fatal(report.Nodes)
				}
				_, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start"})
				requireCode(t, err, tc.startError)
				return
			}
			if report.Nodes[0].State != "conditional" || report.Nodes[1].State != "allowed" {
				t.Fatal(report.Nodes)
			}
			w, err := c.resolveWorkflow(t.Context(), dir, ref, "")
			if err != nil {
				t.Fatal(err)
			}
			snapshot, _ := c.preflightSnapshot()
			roots, _, err := c.workflowRoots(t.Context(), snapshot, w)
			if err != nil || len(roots) != 1 {
				t.Fatalf("admission %v", err)
			}
			root := roots[0]
			choice, _, err := c.preflightPlanet(snapshot, root, dir, w.graph.Nodes[0], tc.planet, root.planets[0].Binding.Candidate, "")
			if err != nil || choice.binding.selection.Permission != tc.planet.Permissions()&root.spec.Selection.Permission {
				t.Fatalf("effective permissions %+v, %v", choice.binding.selection, err)
			}
		})
	}
}

func TestWorkflowPreflightUsesReportedPlanetCandidate(t *testing.T) {
	c, config := mediaSelectionCore(t)
	dir := t.TempDir()
	star := treeProfileTemplate(workflow.Star, "")
	star.PermissionCeiling = []string{}
	planet := treeProfileTemplate(workflow.Planet, "")
	planet.ProfileID, planet.OutputModalities = "verify", []string{agentprofile.Image}
	save := workflowForCore(t, config, star, planet)
	save.Workflow.Nodes[2].Outputs = []workflow.Port{{PortID: "picture", TypeID: "drawing", Modality: agentprofile.Image}}
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}
	// The first automatic child (r/vendor/draw) supports images, but a
	// later text-only candidate does not. All lack a delegating parent.
	result, err := c.WorkflowPreflight(t.Context(), localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref})
	if err != nil || len(result.Nodes) != 3 || result.Nodes[1].Reason != "star_task_missing" || result.Nodes[2].Reason != "parent_delegation_blocked" {
		t.Fatalf("preflight %+v, %v", result, err)
	}
	// Here the star sorts before the planet. Its original admission error wins.
	_, err = c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start", MediaOutput: true})
	requireCode(t, err, "permission_unsupported")
}

func TestWorkflowPreflightIndependentBlocks(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	c := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
	star := treeProfileTemplate(workflow.Star, "")
	star.PermissionCeiling = []string{"file_write", "shell", "mcp"}
	child := treeProfileTemplate(workflow.Planet, "")
	child.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
	strict, approval, media, missing := child, child, child, child
	approval.ProfileID, approval.Binding = "approval", agentprofile.Binding{Driver: "codex", Model: "codex/chat"}
	strict.ProfileID, strict.Binding, strict.Mode = "readonly", approval.Binding, driver.Plan
	media.ProfileID, media.OutputModalities = "media", []string{agentprofile.Image}
	missing.ProfileID, missing.Binding.Model = "missing", "test/missing"
	save := workflowForCore(t, config, star, child, strict, approval, media, missing)
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}
	child.Binding = agentprofile.Binding{Slot: agentprofile.DefaultSlot}
	for _, scope := range []driver.Scope{driver.WorkspaceScope, driver.ProjectScope} {
		child.DisplayName = string(scope)
		_, err := c.ProfileSave(t.Context(), localipc.ProfileSaveParams{Workspace: dir, Scope: scope, ProfileID: child.ProfileID, ExpectedRevision: localipc.ProfileAbsent, Profile: child})
		if err != nil {
			t.Fatal(err)
		}
	}
	c.bindInteractions = nil
	report, err := c.WorkflowPreflight(t.Context(), localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"star": "star_task_missing", "planet": "profile_conflict", "missing": "unknown_model",
		"readonly": "strict_plan_unsupported", "approval": "approval_unavailable", "media": "modality_unsupported", "gate": "human_approval_required"}
	for _, node := range report.Nodes {
		if node.Reason != want[node.NodeID] {
			t.Errorf("node %+v want %s", node, want[node.NodeID])
		}
		delete(want, node.NodeID)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
