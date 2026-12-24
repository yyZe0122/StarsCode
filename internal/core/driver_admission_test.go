package core

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func admissionCore(t *testing.T, config string) (*Core, *providerconfig.Snapshot) {
	t.Helper()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{
		"test":{"options":{"baseURL":"https://example.invalid"},"models":{"model":{}}},
		"codex":{"driver":"codex","executable":%[1]q},
		"claude":{"driver":"claude","executable":%[1]q},
		"kimi":{"driver":"acp","acp_profile":"kimi-code","executable":%[1]q},
		"local":{"driver":"acp","acp_profile":"local-command","auth_mode":"local","executable":%[1]q},
		"agy":{"driver":"antigravity","auth_mode":"local","executable":%[1]q}},
		"mcp":{"enabled":true},"chat":%[2]s}`, filepath.Join(config, "never-launched.exe"), taskTreeChat(3, 8, 0)))
	c := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
	// Neither local instance should probe a real installation or user account.
	for _, id := range []string{"acp", "antigravity"} {
		a := c.drivers[id]
		prepare := a.prepare
		a.prepare = func(c *Core, snapshot *providerconfig.Snapshot, s driver.Selection) (driverBinding, error) {
			provider, model, _ := driver.SplitModelRef(s.Model)
			if provider == "kimi" {
				return prepare(c, snapshot, s)
			}
			s.Provider = provider
			b := driverBinding{selection: s, modelID: model, address: "local", scope: officialScope(strings.Repeat("a", 64))}
			if provider == "local" {
				b.protocol, b.profile, b.freezeEffort = v2LocalCommand, &v2LocalACP, true
			}
			return b, nil
		}
		c.drivers[id] = a
	}
	snapshot, _, err := c.preflightInputs()
	if err != nil {
		t.Fatal(err)
	}
	return c, snapshot
}

func TestDriverAdmissionMatrix(t *testing.T) {
	dir := t.TempDir()
	c, snapshot := admissionCore(t, t.TempDir())
	root, err := c.admitRoot(snapshot, localipc.StartTurnParams{}, dir, rootCandidate{}, false)
	if err != nil {
		t.Fatal(err)
	}
	parent := childParent{workspace: dir, adapter: root.adapter, selection: root.spec.Selection, limits: root.limits, nodes: 1, rulesReady: true}
	catalog := snapshot.Catalog()
	for _, tc := range []struct {
		model                                                        string
		child, workflow, inheritApproval, bridge, interactions, plan bool
	}{
		{model: "test/model", child: true, workflow: true, inheritApproval: true, interactions: true, plan: true},
		{model: "codex/chat", child: true, workflow: true, inheritApproval: true, bridge: true, interactions: true},
		{model: "claude/chat", child: true, workflow: true, inheritApproval: true, bridge: true, interactions: true},
		{model: "local/chat", child: true, bridge: true, interactions: true},
		{model: "kimi/chat", bridge: true, interactions: true},
		{model: "agy/chat"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			provider, model, _ := driver.SplitModelRef(tc.model)
			var inst providerconfig.CatalogInstance
			for _, entry := range catalog.Instances {
				if entry.ID == provider {
					inst = entry
				}
			}
			params := localipc.StartTurnParams{Model: &tc.model}
			hint := c.catalogCapabilities(catalog, inst, model, true)
			choice, err := c.admitRoot(snapshot, params, dir, rootCandidate{}, false)
			if err != nil || hint.Root.State != "allowed" || choice.spec.Selection.Driver != inst.Driver {
				t.Fatalf("root %v, catalog %+v", err, hint.Root)
			}
			caps := choice.adapter.caps
			if choice.adapter.usesInteractions() != tc.interactions || caps.CanRunPlanet() != tc.workflow || caps.CanSupervise() != tc.workflow {
				t.Fatalf("unexpected roles or interaction support %+v", caps)
			}
			if (hint.HostTasks.State == "allowed") != tc.child || (choice.spec.Selection.Permission&driver.Task != 0) != tc.child ||
				choice.spec.TaskBatchRegistered != (tc.child && inst.Driver != driver.NativeID) {
				t.Fatalf("host %v, tools %+v, catalog %+v", choice.spec.Selection, choice.spec.HostTools, hint.HostTasks)
			}
			if _, err := c.admitRoot(snapshot, localipc.StartTurnParams{Model: &tc.model, Mode: new("invalid")}, dir, rootCandidate{}, false); !errors.Is(err, localipc.CommandError(driver.InvalidSelection)) {
				t.Fatalf("invalid mode %v", err)
			}
			for _, p := range []localipc.StartTurnParams{{Model: &tc.model, Mode: new("plan")}, {Model: &tc.model, Role: new("explore")}} {
				readonly, err := c.admitRoot(snapshot, p, dir, rootCandidate{}, false)
				if (err == nil) != tc.plan || (hint.Plan.State == "allowed") != tc.plan || (hint.Explore.State == "allowed") != tc.plan ||
					err == nil && (readonly.spec.Selection.Mode != driver.Plan || readonly.spec.Selection.Permission&driver.MutatingEffects != 0) {
					t.Fatalf("read-only root %v, catalog %+v", err, hint)
				}
			}
			req := NodeSpec{Selection: driver.Selection{Driver: inst.Driver, Provider: provider, Model: tc.model, Role: driver.RoleGeneral, RequestedMode: driver.Agent}}
			child := func(p childParent) (childChoice, error) {
				return c.prepareChild(snapshot, p, req, taskNode{}, "child", nil)
			}
			if _, err := child(parent); (err == nil) != tc.child || (hint.Child.State == "allowed") != tc.child {
				t.Fatalf("child %v, catalog %+v", err, hint.Child)
			}
			p := parent
			p.workflow = true
			planet, err := child(p)
			if (err == nil) != tc.workflow || err == nil && planet.binding.selection.Permission&driver.Task != 0 {
				t.Fatalf("planet %v, selection %+v", err, planet.binding.selection)
			}
			p = parent
			p.requireApproval = true
			approved, err := child(p)
			if (err == nil) != tc.inheritApproval || err == nil && approved.binding.selection.EffectiveTier() != driver.TierWork && approved.evidence.PermissionMode != "approval" {
				t.Fatalf("inherited approval %v, selection %+v", err, approved.binding.selection)
			}
			for _, mask := range []driver.Permission{driver.Task, driver.Task | driver.FileWrite} {
				p = parent
				p.selection.Permission = mask
				if mask == driver.Task {
					p.selection.Mode = driver.Plan
				}
				narrow, err := child(p)
				if (err == nil) != tc.plan || err == nil && narrow.binding.selection.Permission != mask {
					t.Fatalf("parent mask %v, child %+v, err %v", mask, narrow.binding.selection, err)
				}
			}
			bridge := c.bindInteractions
			defer func() { c.bindInteractions = bridge }()
			c.bindInteractions = nil
			hint = c.catalogCapabilities(catalog, inst, model, true)
			if _, err := c.admitRoot(snapshot, params, dir, rootCandidate{}, false); (err != nil) != tc.bridge ||
				(hint.Root.State == "blocked") != tc.bridge || tc.bridge && hint.Root.Reason != string(driver.ApprovalUnavailable) {
				t.Fatalf("root without bridge %v, catalog %+v", err, hint.Root)
			}
			if _, err := child(parent); (err == nil) != (tc.child && !tc.bridge) {
				t.Fatalf("child without bridge %v", err)
			}
			p = parent
			p.requireApproval = true
			if _, err := child(p); err == nil {
				t.Fatal("enforced approval without a bridge")
			}
		})
	}
}

func TestDriverRegistrationCeiling(t *testing.T) {
	dir := t.TempDir()
	c, snapshot := admissionCore(t, t.TempDir())
	for _, id := range []string{"codex", "claude"} {
		t.Run(id, func(t *testing.T) {
			p := localipc.StartTurnParams{Model: new(id + "/chat"), AllowRecall: true}
			fresh, err := c.admitRoot(snapshot, p, dir, rootCandidate{}, false)
			if err != nil || !fresh.spec.TaskBatchRegistered || !fresh.spec.NotebookRegistered || !fresh.spec.RecallRegistered {
				t.Fatalf("fresh registrations %+v, err %v", fresh.spec.HostTools, err)
			}
			base := rootCandidate{selection: fresh.spec.Selection, prior: fresh.evidence, limits: fresh.limits}
			base.selection.BackendRef = "01234567-1234-4234-a234-0123456789ab"
			for _, old := range []driver.HostTools{{}, {TaskRegistered: true, ListModelsRegistered: true}} {
				base.prior.HostTools = old
				resumed, err := c.admitRoot(snapshot, p, dir, base, false)
				old.TaskRegistered = true // Only task is implied by a pre-host_tools UUID.
				if err != nil || resumed.spec.HostTools != old {
					t.Fatalf("old registration gained tools %+v, err %v", resumed.spec.HostTools, err)
				}
			}
			a := c.drivers[id]
			a.caps.Registration &^= driver.RegisterTaskBatch
			c.drivers[id] = a
			base.prior = fresh.evidence
			if _, err := c.admitRoot(snapshot, p, dir, base, false); !errors.Is(err, localipc.CommandError(driver.PermissionUnsupported)) {
				t.Fatalf("frozen batch survived capability loss %v", err)
			}
			current, err := c.admitRoot(snapshot, p, dir, rootCandidate{}, false)
			if err != nil || current.spec.TaskBatchRegistered || !current.spec.ListModelsRegistered {
				t.Fatalf("narrowed registration %+v, err %v", current.spec.HostTools, err)
			}
			if !publishedV2DriverRules[id].validHostTools(fresh.evidence, fresh.spec.Selection, true) {
				t.Fatal("runtime narrowing invalidated recorded registration")
			}
		})
	}
}

func TestDriverProfilePreflightMatchesAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	c, snapshot := admissionCore(t, config)
	root, err := c.admitRoot(snapshot, localipc.StartTurnParams{}, dir, rootCandidate{}, false)
	if err != nil {
		t.Fatal(err)
	}
	parent := childParent{workspace: dir, adapter: root.adapter, selection: root.spec.Selection, limits: root.limits, nodes: 1}
	for _, tc := range []struct {
		name, id, model, reason string
	}{
		{"allowed", "claude", "claude/chat", "parent_required"},
		{"partial", "claude", "claude/chat", "permission_unsupported"},
		{"plan", "claude", "claude/chat", "strict_plan_unsupported"},
		{"bridge", "claude", "claude/chat", "approval_unavailable"},
		{"fallback", "claude", "missing/chat", "parent_required"},
		{"missing-acp", "acp", "missing/chat", "permission_unsupported"},
		{"missing-plan", "claude", "missing/chat", "strict_plan_unsupported"},
		{"readonly-worktree", "native", "test/model", "permission_unsupported"},
		{"local", "acp", "local/chat", "permission_unsupported"},
		{"kimi", "acp", "kimi/chat", "permission_unsupported"},
		{"agy", "antigravity", "agy/chat", "permission_unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := treeProfileTemplate(agentprofile.Planet, "check")
			p.ProfileID, p.Binding = tc.name, agentprofile.Binding{Driver: tc.id, Model: tc.model}
			if tc.model == "missing/chat" {
				p.Fallbacks = []agentprofile.Binding{{Driver: driver.NativeID, Model: "test/model"}}
			}
			switch tc.name {
			case "partial":
				p.PermissionCeiling = []string{"file_write"}
			case "plan", "missing-plan":
				p.Mode = driver.Plan
			case "readonly-worktree":
				p.Mode, p.Worktree = driver.Plan, agentprofile.Isolated
			case "bridge":
				bridge := c.bindInteractions
				defer func() { c.bindInteractions = bridge }()
				c.bindInteractions = nil
			}
			ref := writeChildProfile(t, config, driver.GlobalScope, p)
			report, err := c.ProfilePreflight(t.Context(), localipc.ProfilePreflightParams{Workspace: dir, Ref: ref})
			if err != nil || report.Reason != tc.reason {
				t.Fatalf("preflight %+v, err %v", report, err)
			}
			_, err = c.prepareChild(snapshot, parent, NodeSpec{ProfileRef: &ref}, taskNode{}, "child", &p)
			if (err == nil) != (report.State == "conditional") || err != nil && !errors.Is(err, driver.SelectionError(tc.reason)) {
				t.Fatalf("preflight %+v, admission %v", report, err)
			}
		})
	}
}

func TestDriverWorkflowRoleAdmission(t *testing.T) {
	for _, tc := range []struct{ id, model, node string }{
		{"claude", "claude/chat", "star"}, {"claude", "claude/chat", "planet"},
		{"acp", "local/chat", "star"}, {"acp", "local/chat", "planet"},
	} {
		t.Run(tc.id+"/"+tc.node, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			c, _ := admissionCore(t, config)
			star, planet := treeProfileTemplate(agentprofile.Star, ""), treeProfileTemplate(agentprofile.Planet, "")
			star.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
			planet.Binding = star.Binding
			target := agentprofile.Binding{Driver: tc.id, Model: tc.model}
			if tc.node == "star" {
				star.Binding = target
			} else {
				planet.Binding = target
			}
			ref := savePermissionGraph(t, c, driverSeedGraph(t, config, star, planet, 2))
			q := localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref}
			check := func(blocked bool) {
				t.Helper()
				report, err := c.WorkflowPreflight(t.Context(), q)
				if err != nil {
					t.Fatal(err)
				}
				for _, n := range report.Nodes {
					if n.NodeID == tc.node && n.Driver == tc.id && (n.State == "blocked") == blocked &&
						(!blocked || n.Reason == string(driver.PermissionUnsupported)) {
						return
					}
				}
				t.Fatalf("unexpected preflight %+v", report.Nodes)
			}
			if tc.id == "claude" {
				// Keep the ordinary host, child and tool declarations intact.
				check(false)
				a := c.drivers[tc.id]
				a.caps.Workflow = driver.NoWorkflow
				c.drivers[tc.id] = a
			}
			check(true)
			_, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "blocked"})
			requireCode(t, err, localipc.CommandError(driver.PermissionUnsupported))
		})
	}
}
