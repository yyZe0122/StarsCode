package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func writeChildProfile(t *testing.T, root string, scope driver.Scope, p agentprofile.ProfileV1) driver.ProfileRef {
	t.Helper()
	raw, err := p.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, root, "profiles/profile-"+p.ProfileID+".json", string(raw))
	ref, err := p.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// A non-Native parent supplies no Run callback. The real hosted Native
// session must get the same frozen prompt after the Core and default change.
func TestProfileChildHostedColdResume(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	requests := make(chan rulesProviderRequest, 2)
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, _ string, _ providerapi.Message) {
		requests <- rulesProviderRequest{selectionWireRequest: req}
		writeSelectionReply(w, "done")
	})
	writeConfig := func(subagent string) {
		writeSelectionConfig(t, config, fmt.Sprintf(`{
			"model":"test/root","roles":["reviewer"],"models":{"subagent":%q},
			"provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},
				"models":{"root":{},"vendor/child":{"id":"wire-child"}}}},
			"chat":%s,"mcp":{"enabled":false}}`, subagent, server.URL, taskTreeChat(3, 8, 0)))
	}
	p := treeProfileTemplate(agentprofile.Planet, "lower scope")
	p.Role, p.PermissionCeiling = "reviewer", []string{"file_write"}
	global := writeChildProfile(t, config, driver.GlobalScope, p)
	_, _, id, err := resolveWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	p.InitialPrompt = "workspace scope"
	workspaceDir := filepath.Join(config, "workspaces", workspaceKey(id))
	workspace := writeChildProfile(t, workspaceDir, driver.WorkspaceScope, p)
	p.InitialPrompt = "PRIVATE frozen instructions"
	project := filepath.Join(dir, ".starscode")
	ref := writeChildProfile(t, workspaceDir, driver.WorkspaceScope, p)
	var tree *string
	spec := NodeSpec{ProfileRef: &ref}
	for i, slot := range []string{"test/vendor/child", "test/root"} {
		writeConfig(slot)
		rule := fmt.Sprintf("rule generation %d", i)
		writeCoreRule(t, project, "AGENTS.md", rule)
		log := worktreeFixtureLog(t, config)
		c, l, backend := startInteractionFixture(t, config, log)
		run, root := openInteractionRoot(t, c, backend, localipc.StartTurnParams{Workspace: dir, SessionID: tree})
		if i == 0 {
			for _, stale := range []driver.ProfileRef{global, workspace} {
				_, err := c.AdmitChild(root.opts.Tasks.Parent, NodeSpec{ProfileRef: &stale})
				taskFailure(t, err, driver.ProfileConflict)
			}
		}
		prompt := fmt.Sprintf("delegation %d", i)
		results, err := root.opts.Tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: spec, Prompt: prompt}})
		root.finish <- struct{}{}
		if err != nil || len(results) != 1 || results[0].Err != nil || results[0].Text != "done" {
			t.Fatalf("dispatch %d: %+v, %v", i, results, err)
		}
		awaitTurn(t, l, run, completed)
		node := results[0].Node
		if node.Selection.Model != "test/vendor/child" || node.Selection.Provider != "test" ||
			node.Selection.Role != p.Role || node.Selection.Permission != driver.FileWrite ||
			i != 0 && node.TaskID != spec.TaskID {
			t.Fatalf("unexpected child binding: %+v", node)
		}
		requireAdmissionInput(t, log, node.ParentRef, inputRecorded, prompt)
		starts := queryRules(t, c, run, node.Seq)
		if len(starts) != 1 || starts[0].TaskID != node.TaskID {
			t.Fatalf("missing child start: %+v", starts)
		}
		checkDeliveredRules(t, nextRulesRequest(t, requests), starts[0], "wire-child", p.Role,
			providerconfig.ProfilePreambleSuffix+"\n\n### profile\n"+p.InitialPrompt+"\n\n### project\n"+rule)
		rows, _ := worktreeRows(t, log, run.TreeID)
		if len(rows) != i+1 || rows[i].Profile != recordProfile(ref, p) {
			t.Fatalf("admissions: %+v", rows)
		}
		for _, row := range readTree(t, log, run.TreeID) {
			if bytes.Contains(row.Payload, []byte("PRIVATE")) || bytes.Contains(row.Payload, []byte("initial_prompt")) {
				t.Fatalf("template leaked into row %d", row.Seq)
			}
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := os.Remove(filepath.Join(workspaceDir, "profiles", "profile-planet.json")); err != nil {
				t.Fatal(err)
			}
			tree, spec = &run.TreeID, NodeSpec{TaskID: node.TaskID}
		}
	}
}

func TestProfileChildFrozenReferenceAndEmptyBundle(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1:1", taskTreeChat(3, 10, 8))
	p := treeProfileTemplate(agentprofile.Planet, "old revision")
	stale := writeChildProfile(t, config, driver.GlobalScope, p)
	p.InitialPrompt, p.PermissionCeiling = "", []string{}
	ref := writeChildProfile(t, config, driver.GlobalScope, p)
	log := worktreeFixtureLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	reject := func(spec NodeSpec, want localipc.CommandError) {
		t.Helper()
		head := taskTreeView(t, c, run.TreeID).Seq
		_, err := c.AdmitChild(root.tasks.Parent, spec)
		requireCode(t, err, want)
		if taskTreeView(t, c, run.TreeID).Seq != head {
			t.Fatal("rejected request changed the tree")
		}
	}
	reject(NodeSpec{ProfileRef: &stale}, "profile_conflict")
	for _, conflict := range []driver.Selection{
		{Role: driver.RoleExplore}, {Provider: "different"},
		{Driver: "codex"}, {RequestedMode: driver.Plan}, {Mode: driver.Agent}, {BackendRef: session.NewID()},
	} {
		reject(NodeSpec{ProfileRef: &ref, Selection: conflict}, "binding_mismatch")
	}
	reject(NodeSpec{ProfileRef: &ref, Selection: driver.Selection{Model: "missing/other"}}, "unknown_provider")
	reject(NodeSpec{ProfileRef: &ref, Permission: new(driver.FileWrite)}, "permission_escalation")
	reject(NodeSpec{ProfileRef: &ref, Selection: driver.Selection{Permission: driver.Task}}, "permission_escalation")
	reject(NodeSpec{ProfileRef: &ref, Worktree: new(true)}, "worktree_binding_mismatch")
	reject(NodeSpec{ProfileRef: &ref, Budget: driver.BudgetRequest{Steps: new(9)}}, "task_budget_exceeded")

	deadline := time.Now().Add(time.Minute).UTC()
	work := driver.TaskWork{
		Spec: NodeSpec{ProfileRef: &ref, Budget: driver.BudgetRequest{Deadline: &deadline}}, Prompt: "delegate",
		Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
			if opts.TaskRules == nil || !opts.TaskRules.HasProfile() || opts.TaskRules.Text != "" ||
				node.Selection.Permission != 0 || node.Selection.Mode != driver.Plan || node.Selection.RequestedMode != driver.Agent {
				return "", errors.New("missing explicit empty rules or zero permission ceiling")
			}
			if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
				return "", err
			}
			if _, err := opts.Tasks.Admit(ctx, NodeSpec{ProfileRef: &ref}); !errors.Is(err, driver.PermissionEscalation) {
				return "", fmt.Errorf("taskless parent: %v", err)
			}
			return "empty", nil
		},
	}
	var id string
	for _, selected := range []*driver.ProfileRef{&ref, nil, &ref} {
		work.Spec.TaskID, work.Spec.ProfileRef = id, selected
		results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{work})
		if err != nil || len(results) != 1 || results[0].Err != nil || results[0].Text != "empty" ||
			!results[0].Node.Budget.Deadline.Equal(deadline) || id != "" && results[0].Node.TaskID != id {
			t.Fatalf("empty profile child: %+v, %v", results, err)
		}
		id = results[0].Node.TaskID
		work.Spec.Budget = driver.BudgetRequest{}
	}
	reject(NodeSpec{TaskID: id, ProfileRef: &stale}, "binding_mismatch")
	reject(NodeSpec{TaskID: id, Selection: driver.Selection{Model: "test/other"}}, "binding_mismatch")
	reject(NodeSpec{TaskID: id, Worktree: new(true)}, "worktree_binding_mismatch")
	plain, stop := startHostedCall(t, root.ctx, root.tasks, taskSpec(driver.NativeID, driver.Agent))
	_, err := c.AdmitChild(plain.node.ParentRef, NodeSpec{TaskID: id})
	taskFailure(t, err, driver.TaskParentMismatch)
	stop()
	reject(NodeSpec{TaskID: plain.node.TaskID, ProfileRef: &ref}, "binding_mismatch")
	path := filepath.Join(config, "platform", "v2", "profile-snapshots", ref.Revision+".json")
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(NodeSpec{TaskID: id}, errStorage)
	reject(NodeSpec{ProfileRef: &ref}, errStorage)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reject(NodeSpec{TaskID: id, ProfileRef: &ref}, errStorage)
}

func TestProfileChildReadOnlyParentAndFirstCeiling(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1:1", taskTreeChat(3, 8, 0))
	p := treeProfileTemplate(agentprofile.Planet, "")
	ref := writeChildProfile(t, config, driver.GlobalScope, p)
	c, l, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	params := localipc.StartTurnParams{Workspace: dir, Mode: new("plan")}
	spec := NodeSpec{ProfileRef: &ref}
	for _, mode := range []*string{new("plan"), nil} {
		params.Mode = mode
		run, root, finish := startTaskTreeRun(t, c, calls, params)
		spec.Permission = new(driver.FileWrite)
		_, err := c.AdmitChild(root.tasks.Parent, spec)
		taskFailure(t, err, driver.PermissionEscalation)
		spec.Permission = nil
		node, err := c.AdmitChild(root.tasks.Parent, spec)
		if err != nil || node.Selection.Mode != driver.Plan || node.Selection.RequestedMode != driver.Agent ||
			node.Selection.Permission != driver.Task || spec.TaskID != "" && node.TaskID != spec.TaskID {
			t.Fatalf("child with read-only parent: %+v, %v", node, err)
		}
		finish()
		awaitTurn(t, l, run, completed)
		params.SessionID, spec = &run.TreeID, NodeSpec{TaskID: node.TaskID}
	}
}

func TestProfileChildDriverGates(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	log := worktreeFixtureLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	before := taskTreeView(t, c, run.TreeID).Seq
	reject := func(p agentprofile.ProfileV1, want driver.SelectionError) {
		t.Helper()
		ref := writeChildProfile(t, config, driver.GlobalScope, p)
		_, err := root.tasks.Admit(root.ctx, NodeSpec{ProfileRef: &ref})
		taskFailure(t, err, want)
		if taskTreeView(t, c, run.TreeID).Seq != before {
			t.Fatal("denied admission advanced the head")
		}
	}
	p := treeProfileTemplate(agentprofile.Star, "")
	reject(p, driver.InvalidSelection)
	p.Kind = agentprofile.Planet
	automatic := p
	p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: acpTestModel}
	reject(p, driver.BindingMismatch)
	p.Binding.Model = "test/model"
	p.Role = "unregistered"
	reject(p, driver.UnknownRole)
	p.Role, p.OutputModalities = driver.RoleGeneral, []string{agentprofile.Image}
	reject(p, driver.ModalityUnsupported)
	p.OutputModalities, p.Worktree, p.Mode = nil, agentprofile.Isolated, driver.Plan
	reject(p, driver.PermissionUnsupported)
	for _, backend := range []string{"codex", "claude"} {
		p := treeProfileTemplate(agentprofile.Planet, "")
		p.Binding = agentprofile.Binding{Driver: backend, Model: backend + "/chat"}
		p.Mode = driver.Plan
		reject(p, driver.StrictPlanUnsupported)
		p.Mode, p.Role = driver.Agent, driver.RoleExplore
		reject(p, driver.StrictPlanUnsupported)
		p.Role, p.PermissionCeiling = driver.RoleGeneral, []string{}
		reject(p, driver.StrictPlanUnsupported)
		p.PermissionCeiling = []string{"file_write"}
		reject(p, driver.PermissionUnsupported)
		p.Worktree, p.PermissionCeiling = agentprofile.Isolated, []string{"file_write", "shell", "mcp"}
		reject(p, driver.PermissionUnsupported)
	}
	ref := writeChildProfile(t, config, driver.GlobalScope, automatic)
	if _, err := root.tasks.Admit(root.ctx, NodeSpec{ProfileRef: &ref}); err != nil {
		t.Fatalf("new automatic profile: %v", err)
	}
}

func TestProfileChildWorktreeAndSharedDescendant(t *testing.T) {
	config, repo := t.TempDir(), t.TempDir()
	worktreeFixtureRepo(t, repo, map[string]string{
		".starscode/AGENTS.md":                    "checkout rules",
		".starscode/profiles/profile-shared.json": "invalid checkout template",
	})
	project := filepath.Join(repo, ".starscode")
	// Only the committed checkout should have a shadowing project profile.
	// The live source must resolve the global profile for the shared child.
	if err := os.Remove(filepath.Join(project, "profiles", "profile-shared.json")); err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, project, "AGENTS.md", "source rules")
	p := treeProfileTemplate(agentprofile.Planet, "owner from source")
	p.Worktree = agentprofile.Isolated
	owner := writeChildProfile(t, config, driver.GlobalScope, p)
	p.ProfileID, p.InitialPrompt, p.Worktree = "shared", "shared from source", agentprofile.Inherit
	p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
	shared := writeChildProfile(t, config, driver.GlobalScope, p)
	task := func(prompt string, ref driver.ProfileRef) providerapi.ToolCall {
		raw, _ := json.Marshal(ref)
		return worktreeTask(prompt, fmt.Sprintf(`{"prompt":%q,"profile_ref":%s}`, prompt, raw))
	}
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		if last.Role != providerapi.RoleUser {
			writeSelectionReply(w, "done")
			return
		}
		if input == "root" {
			// The source becomes unusable for rule resolution before dispatch.
			if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("rejected\u202e"), 0600); err != nil {
				t.Error(err)
			}
			writeSelectionReply(w, "", task("owner", owner))
			return
		}
		stable := req.Messages[0].Content
		if !strings.Contains(stable, "### profile\n"+input+" from source\n\n### project\ncheckout rules") ||
			strings.Contains(stable, "source rules") || hasSchedulerTool(req, "shell") {
			t.Errorf("wrong template, project rules or tools for %s", input)
		}
		switch input {
		case "owner":
			writeSelectionReply(w, "", task("nested", owner), task("shared", shared))
		case "shared":
			writeSelectionReply(w, "done")
		default:
			t.Errorf("unexpected execution: %s", input)
			writeSelectionReply(w, "unexpected")
		}
	})
	writeTaskTreeConfig(t, config, server.URL, schedulerChat(1, 4, 10, 32))
	log := worktreeFixtureLog(t, config)
	c, l := startWorktreeFixtureCore(t, config, log, worktreeTestHooks{systemDirectories: worktreeTestDirectories})
	run := worktreeStart(t, c, repo, "root", nil)
	awaitTurn(t, l, run, completed)
	rows, allocated := worktreeRows(t, log, run.TreeID)
	store := nativeV2Store(t, config)
	if len(rows) != 2 || len(allocated) != 1 || rows[0].Profile.Ref != owner || rows[1].Profile.Ref != shared ||
		rows[0].WorktreeMode != isolateWorktree || rows[1].WorktreeMode != inheritWorktree || rows[1].ParentID != rows[0].TaskID {
		t.Fatalf("admissions: %+v, allocations: %+v, root: %v", rows, allocated, worktreeResults(t, store, run.TreeID))
	}
	if result := worktreeResults(t, store, rows[0].TaskID); !strings.Contains(result["nested"], string(driver.WorktreeNested)) ||
		worktreeResultBody(t, result["shared"])["worktree_key"] != allocated[0].Key {
		t.Fatalf("descendant isolation: %v", result)
	}
	for _, row := range rows {
		starts := queryRules(t, c, run, row.Input.Ref.AdmissionSeq)
		if len(starts) != 1 || starts[0].TaskID != row.TaskID || starts[0].State != driver.RulesApplied ||
			row.Selection.Permission != driver.FileWrite|driver.Task {
			t.Fatalf("wrong worktree start: %+v, %+v", row, starts)
		}
	}
}
