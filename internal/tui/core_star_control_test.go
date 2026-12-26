package tui

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func controlFixture(t *testing.T) (*coreModel, net.Conn, *starsWatch) {
	t.Helper()
	m, peer := starsTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m.root = tuiRoot(tuiTreeA, tuiRun2, "completed", "agent", 1, 6)
	m.input.SetValue("Agent draft")
	page := starsTestGraph()
	ctx, stop := context.WithCancel(m.ctx)
	t.Cleanup(stop)
	w := &starsWatch{ctx: ctx, stop: stop, client: m.client, row: starsTestRow(tuiTreeB, "/乙", "running"),
		snapshot: coreclient.WorkflowSnapshot{InstanceID: tuiInstance, TreeID: tuiTreeB, HeadSeq: 8, StateSeq: 6, Items: map[string]localipc.WorkflowItem{}}}
	for _, item := range page.Items {
		w.snapshot.Items[item.Key] = item
	}
	n, s := w.snapshot.Items["node/n"].Node, w.snapshot.Items["node/s"].Node
	s.TaskID, s.RunID, s.AdmissionSeq, s.Valid = tuiTreeB, tuiRun1, 1, true
	n.TaskID, n.RunID, n.AdmissionSeq = tuiChild, tuiRun1, 3
	st := w.snapshot.Items["state"].State
	st.CanSupplement, st.InFlight = true, "n"
	m.stars = coreStars{open: true, client: m.client, watch: w}
	return m, peer, w
}

func controlTestDecision(w *starsWatch, actions ...string) *localipc.WorkflowPending {
	d := &localipc.WorkflowPending{Kind: "needs_decision", RunID: tuiRun1, PendingID: tuiRun2, Actions: actions, Reason: workflow.NoProgress}
	w.snapshot.Items["pending"] = localipc.WorkflowItem{Key: "pending", Pending: d}
	st := w.snapshot.Items["state"].State
	st.RunID, st.InFlight = "", ""
	w.snapshot.Items["node/s"].Node.Status = workflow.NodeFailed
	return d
}

func controlConfirm(t *testing.T, m *coreModel) tea.Cmd {
	t.Helper()
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil {
		t.Fatal("unarmed Enter submitted")
	}
	tuiPress(m, tea.KeyRight)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); cmd != nil {
		t.Fatal("repeat submitted")
	}
	return tuiPress(m, tea.KeyEnter)
}

func TestStarControlSupplementIsolationAndStateChange(t *testing.T) {
	m, peer, w := controlFixture(t)
	m.Update(tea.WindowSizeMsg{Width: 26, Height: 8})
	tuiPress(m, 'a')
	text := strings.Repeat("界", workflow.MaxPublicationBytes/3) + "ab"
	m.Update(tea.PasteMsg{Content: text})
	m.Update(tea.PasteMsg{Content: "X"})
	if e := m.stars.controls.panel.editor; e.text != text {
		t.Fatal("lost UTF-8 draft at 128 KiB")
	}
	tuiPress(m, tea.KeyEscape)
	w.row.Workspace = "/甲"
	tuiPress(m, 'a')
	if m.stars.controls.panel.editor.text != "" {
		t.Fatal("cross-project draft")
	}
	tuiPress(m, tea.KeyEscape)
	w.row.Workspace = "/乙"
	tuiPress(m, 'a')
	if m.stars.controls.panel.editor.text != text {
		t.Fatal("draft not restored")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "注意验收\n不得打断"})
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyRight)
	w.snapshot.StateSeq++
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil || len(m.stars.controls.pending) != 0 {
		t.Fatal("stale supplement sent")
	}
	tuiViewContains(t, m, "操作已失效")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'a')
	tuiPress(m, tea.KeyEnter)
	for _, line := range strings.Split(m.View().Content, "\n") {
		if ansi.StringWidth(line) > 26 {
			t.Fatalf("wide line %q", line)
		}
	}
	done := runConnectCmd(t, controlConfirm(t, m))
	req := tuiRequest(t, peer, localipc.WorkflowSupplement)
	if req.Params != (localipc.WorkflowSupplementParams{TreeID: tuiTreeB, Workspace: "/乙", Input: "注意验收\n不得打断", ExpectedStateSeq: 7}) {
		t.Fatal("wrong target", req.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	m.Update(<-done)
	if !strings.Contains(m.stars.note, "收下") || w.snapshot.Items["state"].State.PendingRequirements != 0 || m.input.Value() != "Agent draft" {
		t.Fatal("acceptance conflated with processing or chat changed")
	}
	w.snapshot.Items["state"].State.PendingRequirements = 1
	tuiViewContains(t, m, "补充待处理 1")
	w.snapshot.Items["state"].State.CanSupplement = false
	tuiPress(m, 'a')
	if p := m.stars.controls.panel; p != nil && p.editor != nil {
		t.Fatal("ignored can_supplement")
	}
}

func TestStarControlUnknownOnlyOriginalQuery(t *testing.T) {
	m, peer, w := controlFixture(t)
	tuiPress(m, 'a')
	m.Update(tea.PasteMsg{Content: "原补充"})
	tuiPress(m, tea.KeyEnter)
	done := runConnectCmd(t, controlConfirm(t, m))
	req := tuiRequest(t, peer, localipc.WorkflowSupplement)
	tuiPress(m, tea.KeyF4)
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	late := <-done
	m.Update(late)
	key := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, Method: req.Method, RequestID: req.RequestID}
	lock := m.stars.controls.find(w.row.TreeID)
	if lock == nil || lock.attempt.Key() != key || m.stars.open {
		t.Fatal("late reply unlocked or moved focus")
	}
	other, next := starsTestClient(t, m.ctx, tuiRestarted)
	m.client = other
	starsTestList(t, m, next, tuiPress(m, tea.KeyF4), "active", w.row)
	starsTestList(t, m, next, tuiPress(m, 'r'), "active", w.row)
	tuiPress(m, 'v')
	tuiViewContains(t, m, key.OriginInstance, key.RequestID, key.Method, "/乙")
	done = runConnectCmd(t, tuiPress(m, 'r'))
	lookup := tuiRequest(t, next, localipc.GetCommandReceipt)
	if lookup.Params != key {
		t.Fatal("retargeted receipt", lookup)
	}
	tuiSend(t, next, localipc.Result{RequestID: lookup.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "unknown"}}})
	m.Update(<-done)
	m.Update(late)
	if m.stars.controls.find(w.row.TreeID) != lock {
		t.Fatal("unknown record unlocked")
	}
	tuiPress(m, 'v')
	tuiPress(m, tea.KeyEnter)
	if m.stars.controls.find(w.row.TreeID) != lock {
		t.Fatal("one key unlocked")
	}
	tuiPress(m, tea.KeyRight)
	tuiPress(m, tea.KeyEnter)
	if m.stars.controls.find(w.row.TreeID) != nil {
		t.Fatal("manual verification failed")
	}
	if draft := m.stars.controls.drafts[lock.draft]; draft == nil || draft.text != "原补充" {
		t.Fatal("manual unlock discarded unconfirmed text")
	}
}

func TestStarControlLostRunRequiresTwoConfirmations(t *testing.T) {
	m, peer, w := controlFixture(t)
	w.row.Status = "lost_run"
	tuiPress(m, 'm')
	p := m.stars.controls.panel
	if slices.ContainsFunc(p.options(m), func(o controlOption) bool { return o.op == "resolve_run" }) {
		t.Fatal("list row authorized resolution")
	}
	tuiPress(m, tea.KeyEscape)
	w.snapshot.Items["pending"] = localipc.WorkflowItem{Key: "pending", Pending: &localipc.WorkflowPending{Kind: "lost_run", RunID: tuiRun1, PendingID: tuiRun2, Actions: []string{"resolve_run"}}}
	w.snapshot.Items["state"].State.CanSupplement = false
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, 't')
	if controlConfirm(t, m) != nil || m.stars.controls.panel.review.second {
		t.Fatal("external effects unchecked")
	}
	tuiPress(m, tea.KeySpace)
	if controlConfirm(t, m) != nil || !m.stars.controls.panel.review.second {
		t.Fatal("permanent termination without second confirmation")
	}
	done := runConnectCmd(t, controlConfirm(t, m))
	req := tuiRequest(t, peer, localipc.WorkflowResolveRun)
	want := localipc.WorkflowResolveRunParams{Workspace: w.row.Workspace, TreeID: tuiTreeB, RunID: tuiRun1, PendingID: tuiRun2, ExpectedStateSeq: 6, State: "cancelled", Confirmed: true, Terminate: true}
	if req.Params != want {
		t.Fatal(req.Params)
	}
	tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeWorkflowDecisionConflict, Detail: "private"})
	m.Update(<-done)
	if !strings.Contains(m.stars.note, "变化") || strings.Contains(m.stars.note, "private") {
		t.Fatal(m.stars.note)
	}
}

func TestStarControlDecisionTargetsAndBudget(t *testing.T) {
	m, _, w := controlFixture(t)
	decision := controlTestDecision(w, "redirect", "amend")
	decision.Reason = workflow.WriteUnconfirmed
	n := w.snapshot.Items["node/n"].Node
	n.Ready = true
	g := w.snapshot.Items["graph"].Graph
	g.Edges = append(g.Edges, workflow.Edge{EdgeID: "again", Kind: workflow.Rework})
	g.Limits.MaxReworksPerEdge = 3
	w.snapshot.Items["edge/again"] = localipc.WorkflowItem{Key: "edge/again", Edge: &localipc.WorkflowEdge{EdgeID: "again", ReviewSeq: 4, RemainingReworks: 1}}
	tuiPress(m, tea.KeyEnter)
	p := m.stars.controls.panel
	if len(p.options(m)) != 2 {
		t.Fatal("unoffered action")
	}
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	v := p.review.params.(localipc.WorkflowDecideParams)
	if v.Args.EdgeID != "again" || v.Args.ReviewSeq != 4 || v.Args.NodeID != "" || !p.review.effects || controlConfirm(t, m) != nil {
		t.Fatal("rework or write check")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	for _, text := range []string{"12", "2", "3"} {
		tuiPress(m, tea.KeyDown)
		tuiPress(m, tea.KeyEnter)
		m.Update(tea.PasteMsg{Content: text})
		tuiPress(m, tea.KeyEnter)
	}
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "只给行星"})
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyUp)
	tuiPress(m, tea.KeyRight)
	if p.override != "s" || m.stars.controls.drafts[p.inputKey()] != nil {
		t.Fatal("input retargeted")
	}
	tuiPress(m, tea.KeyLeft)
	tuiPress(m, tea.KeyHome)
	tuiPress(m, tea.KeyEnter)
	v = p.review.params.(localipc.WorkflowDecideParams)
	if *v.Args.MaxTotalAttempts != 12 || v.Args.MaxRetries["n"] != 2 || v.Args.MaxReworks["again"] != 3 || v.Args.NodeID != "n" || v.Args.Input != "只给行星" {
		t.Fatal(v.Args)
	}
	tuiPress(m, tea.KeySpace)
	tuiPress(m, tea.KeyRight)
	w.snapshot.Items = map[string]localipc.WorkflowItem{"state": w.snapshot.Items["state"], "graph": w.snapshot.Items["graph"], "node/n": w.snapshot.Items["node/n"], "node/s": w.snapshot.Items["node/s"]}
	if tuiPress(m, tea.KeyEnter) != nil || len(m.stars.controls.pending) != 0 {
		t.Fatal("pending removed during confirmation")
	}
}

func TestStarControlModelBindingAndChangedCandidate(t *testing.T) {
	m, _, w := controlFixture(t)
	conn := openGraphWire(t, true, localipc.ModePersistent)
	m.client, m.stars.client, w.client = conn.m.client, conn.m.client, conn.m.client
	controlTestDecision(w, "amend")
	g := w.snapshot.Items["graph"].Graph
	g.Profiles[0].DefaultSlot, g.Profiles[1].DefaultSlot = true, true
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnter)
	p := m.stars.controls.panel
	if p.modelAllowed() {
		t.Fatal("replaced a bound planet")
	}
	p.cycleTarget(1)
	if p.override != "s" || !p.modelAllowed() {
		t.Fatal("missing star default slot")
	}
	catalog := func(driver string) {
		t.Helper()
		root := tuiRoot(tuiTreeB, tuiRun1, "failed", "", 1, 10)
		root.TreeKind = localipc.TreeKindWorkflow
		if req := conn.result(localipc.RootView, localipc.RootViewResult{RootView: root}); req.Params != (localipc.RootViewParams{TreeID: tuiTreeB, Workspace: "/乙"}) {
			t.Fatal("wrong original host")
		}
		item := localipc.CatalogItem{Enabled: true, ProviderID: "router", Model: "router/vendor/model", Driver: driver}
		other := localipc.CatalogItem{Enabled: true, ProviderID: "remote", Model: "remote/model", Driver: "codex"}
		page := localipc.CatalogPage{View: "running", Basis: "running", Main: item.Model, Items: []localipc.CatalogItem{item, other}}
		if req := conn.result(localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: page}); req.Params.(localipc.ConfigCatalogParams).View != "running" {
			t.Fatal("used saved catalog")
		}
	}
	tuiPress(m, tea.KeyEnd)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	catalog("native")
	m.Update(<-done)
	if len(p.models) != 1 || p.models[0].Driver != "native" {
		t.Fatal("wrong catalog", p.models, p.note)
	}
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnter)
	if v := p.review.params.(localipc.WorkflowDecideParams); v.Args.NodeID != "s" || v.Args.Model != "router/vendor/model" {
		t.Fatal("wrong override", v.Args)
	}
	done = runConnectCmd(t, controlConfirm(t, m))
	catalog("codex")
	if _, cmd := m.Update(<-done); cmd != nil || len(m.stars.controls.pending) != 0 || p.page != "expired" {
		t.Fatal("sent with changed model")
	}
}

func TestStarControlManualModelWithoutCatalog(t *testing.T) {
	m, peer, w := controlFixture(t)
	controlTestDecision(w, "amend")
	g := w.snapshot.Items["graph"].Graph
	g.Profiles[0].DefaultSlot = true
	*w.snapshot.Items["node/n"].Node = localipc.WorkflowNode{NodeID: "n", Status: workflow.NodePending}
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnd)
	m.Update(<-runConnectCmd(t, tuiPress(m, tea.KeyEnter)))
	tuiViewContains(t, m, "无目录权限")
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "router/vendor/model"})
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnter)
	_, cmd := m.Update(<-runConnectCmd(t, controlConfirm(t, m)))
	done := runConnectCmd(t, cmd)
	req := tuiRequest(t, peer, localipc.WorkflowDecide)
	v := req.Params.(localipc.WorkflowDecideParams)
	if v.Action != "amend" || v.Workspace != "/乙" || v.TreeID != tuiTreeB || v.PendingID != tuiRun2 || v.ExpectedStateSeq != 6 || v.Args.Model != "router/vendor/model" || v.Args.NodeID != "n" {
		t.Fatal("lost amendment context", v)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	m.Update(<-done)
	if len(m.stars.controls.pending) != 0 || m.stars.watch != w {
		t.Fatal("decision did not settle in place")
	}
}
