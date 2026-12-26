package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestStarGraphProfileOverlayReturnsToOriginalNode(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	m := w.m
	m.Init()
	m.input.SetValue("agent draft")
	g := newStarGraph(m, t.TempDir(), driver.WorkspaceScope, nil, true)
	w.p = g
	g.roleAction(m, "create")
	if g.role == nil {
		t.Fatalf("role action refused: %s", g.notice)
	}
	m.openGraphProfile(g)
	tuiPress(m, tea.KeyEsc)
	if g.role != nil || m.starProfiles.panel != nil {
		t.Fatal("cancel left the graph blocked")
	}
	_, source := graphTestRole(t, "original", driver.GlobalScope, workflow.Star)
	g.role = &starGraphRoleRequest{Action: "copy", Workspace: g.workspace, Scope: g.scope, Source: &source,
		NodeID: g.graph.Nodes[0].NodeID, Kind: workflow.Star}
	m.openGraphProfile(g)
	p := m.starProfiles.panel
	tuiPress(m, tea.KeyRight)
	tuiPress(m, 's')
	if p.page != "review" || p.form.scope != g.scope || p.form.base != localipc.ProfileAbsent {
		t.Fatal("copy must create a role in the graph's selected layer")
	}
	tuiPress(m, tea.KeyRight)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	req := tuiRequest(t, w.peer, localipc.ProfileSave)
	save := req.Params.(localipc.ProfileSaveParams)
	if save.Workspace != g.workspace || save.ProfileID == source.Profile.ProfileID || save.Scope != g.scope {
		t.Fatal("copy overwrote its source or used the Agent workspace")
	}
	ref, err := save.Profile.Ref(g.scope)
	if err != nil {
		t.Fatal(err)
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ProfileWriteResult{
		ProfileWrite: localipc.ProfileWriteReceipt{Scope: g.scope, ProfileID: ref.ProfileID, Revision: ref.Revision, State: agentprofile.Active}}})
	_, next := m.Update(<-done)
	done = runConnectCmd(t, next)
	w.result(localipc.ProfileGet, localipc.ProfileGetResult{Scope: g.scope, Revision: ref.Revision, Profile: save.Profile})
	w.finish(done)
	if m.starProfiles.panel != nil || g.role != nil || g.graph.Nodes[0].ProfileRef == nil || *g.graph.Nodes[0].ProfileRef != ref ||
		g.graph.Nodes[1].ProfileRef != nil || m.input.Value() != "agent draft" {
		t.Fatal("lost the original draft or rebound the wrong node")
	}
}

func graphTestRole(t *testing.T, id string, scope driver.Scope, kind workflow.Kind) (localipc.ProfileSummary, localipc.ProfileGetResult) {
	t.Helper()
	p := agentprofile.ProfileV1{SchemaVersion: 1, State: agentprofile.Active, ProfileID: id, Kind: kind, DisplayName: id,
		Role: "general", InitialPrompt: "private prompt", Worktree: agentprofile.Inherit, Mode: driver.Agent,
		Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot}, PermissionCeiling: []string{"task"},
		InputModalities: []string{"text"}, OutputModalities: []string{"text"}}
	ref, err := p.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	return localipc.ProfileSummary{Scope: scope, ProfileID: id, DisplayName: id, Revision: ref.Revision, Kind: kind, State: p.State},
		localipc.ProfileGetResult{Scope: scope, Profile: p, Revision: ref.Revision}
}

func TestStarGraphRoleShadowCopyAndStaleBinding(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	p := w.p
	p.scope = driver.WorkspaceScope
	upper, _ := graphTestRole(t, "a", driver.WorkspaceScope, workflow.Planet)
	lower, _ := graphTestRole(t, "a", driver.GlobalScope, workflow.Star)
	selected, detail := graphTestRole(t, "b", driver.GlobalScope, workflow.Star)
	done := runConnectCmd(t, w.press("r"))
	page := func(scope driver.Scope, after, next string, row localipc.ProfileSummary) {
		t.Helper()
		req := w.result(localipc.ProfilesList, localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{row}, Truncated: next != "", NextAfterID: next})
		params := req.Params.(localipc.ProfilesListParams)
		if params.Workspace != p.workspace || params.Scope != scope || params.AfterID != after {
			t.Fatalf("wrong layer or cursor: %+v", params)
		}
	}
	page(driver.WorkspaceScope, "", "", upper)
	page(driver.GlobalScope, "", "a", lower)
	page(driver.GlobalScope, "a", "", selected)
	w.finish(done)
	if p.page != "roles" || len(p.roles) != 1 || p.roles[0].ProfileID != "b" {
		t.Fatal("wrong-kind override failed to shadow lower profile")
	}
	getLower := func(v localipc.ProfileGetResult) {
		t.Helper()
		req := tuiRequest(t, w.peer, localipc.ProfileGet)
		if req.Params.(localipc.ProfileGetParams).Scope != driver.WorkspaceScope {
			t.Fatal("missing higher-layer check")
		}
		tuiSend(t, w.peer, localipc.Error{Code: "not_found", RequestID: req.RequestID})
		w.result(localipc.ProfileGet, v)
	}
	changed := detail
	changed.Profile.DisplayName = "newer"
	revision, _ := changed.Profile.Ref(changed.Scope)
	changed.Revision = revision.Revision
	done = runConnectCmd(t, w.press("enter"))
	getLower(changed)
	w.finish(done)
	if p.graph.Nodes[0].ProfileRef != nil || !strings.Contains(p.notice, "失效") {
		t.Fatal("bound changed revision")
	}
	done = runConnectCmd(t, w.press("c"))
	getLower(detail)
	w.finish(done)
	req := p.role
	if req == nil || req.Action != "copy" || req.Scope != driver.WorkspaceScope || req.Source.Revision != detail.Revision || req.NodeID != "star" {
		t.Fatal("copy must name original and destination")
	}
	_, copyRole := graphTestRole(t, "copy", driver.WorkspaceScope, workflow.Star)
	ref, _ := copyRole.Profile.Ref(copyRole.Scope)
	if cmd := p.bind(w.m, new(*req), &ref); cmd != nil || p.role != req {
		t.Fatal("unrelated role result consumed")
	}
	done = runConnectCmd(t, p.bind(w.m, req, &ref))
	w.result(localipc.ProfileGet, copyRole)
	w.finish(done)
	if p.role != nil || p.graph.Nodes[0].ProfileRef == nil || *p.graph.Nodes[0].ProfileRef != ref || p.graph.Nodes[1].ProfileRef != nil {
		t.Fatal("copy did not rebind exactly the selected node")
	}
	if strings.Contains(p.view(w.m, 100, 20), "private prompt") {
		t.Fatal("private role content in graph panel")
	}
	done = runConnectCmd(t, w.press("m"))
	w.result(localipc.ProfileGet, copyRole)
	model := localipc.CatalogItem{Enabled: true, ProviderID: "router", Model: "router/vendor/model", Driver: "native"}
	catalog := localipc.CatalogPage{View: "saved", Basis: "saved", Main: model.Model, Items: []localipc.CatalogItem{model}}
	if req := w.result(localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: catalog}); req.Params.(localipc.ConfigCatalogParams).View != "saved" {
		t.Fatal("node model did not use saved catalog")
	}
	w.finish(done)
	w.press("down", "enter")
	if p.graph.Nodes[0].Model != model.Model {
		t.Fatalf("lost exact model: %s", p.notice)
	}
	w.press("ctrl+z", "ctrl+z")
	if p.graph.Nodes[0].ProfileRef != nil {
		t.Fatal("undo failed to restore unbound node")
	}
}

func TestStarGraphValidationChecksCurrentProfile(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	p := w.p
	_, star := graphTestRole(t, "s", driver.GlobalScope, workflow.Star)
	_, planet := graphTestRole(t, "p", driver.GlobalScope, workflow.Planet)
	s, _ := star.Profile.Ref(star.Scope)
	r, _ := planet.Profile.Ref(planet.Scope)
	p.graph.Nodes[0].ProfileRef, p.graph.Nodes[1].ProfileRef = &s, &r
	done := runConnectCmd(t, w.press("v"))
	w.result(localipc.ProfileGet, star)
	w.result(localipc.ProfileGet, planet)
	w.finish(done)
	if !strings.Contains(p.notice, "通过") {
		t.Fatal(p.notice)
	}
	done = runConnectCmd(t, w.press("v"))
	w.result(localipc.ProfileGet, star)
	planet.Profile.Role = "updated"
	newer, _ := planet.Profile.Ref(planet.Scope)
	planet.Revision = newer.Revision
	w.result(localipc.ProfileGet, planet)
	w.finish(done)
	if p.cursor != 1 || !strings.Contains(p.notice, "profile_conflict") || *p.graph.Nodes[1].ProfileRef != r {
		t.Fatal("stale profile not located or silently upgraded")
	}
}
