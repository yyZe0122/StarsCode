package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestStarChainGlobalDirectory(t *testing.T) {
	root := t.TempDir()
	config, base, install := filepath.Join(root, "config"), filepath.Join(root, "data"), filepath.Join(root, "bin")
	for _, d := range []string{config, base, install} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ep, err := endpoint.Resolve(config)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "StarsCode", "Workspaces", ep.Key())
	d, err := chainGlobalAt(config, base, install, "")
	if err != nil || d.path != want || d.info != nil {
		t.Fatalf("preview %+v %v", d, err)
	}
	if _, err := chainGlobalAt(config, base, install, want+"x"); err == nil {
		t.Fatal("changed target")
	}
	if _, err := os.Stat(filepath.Join(base, "StarsCode")); !os.IsNotExist(err) {
		t.Fatal("preview wrote directories")
	}
	for _, bad := range []string{config, install} {
		if _, err := chainGlobalAt(config, bad, install, ""); err == nil {
			t.Fatal("protected path allowed")
		}
		if _, err := os.Stat(filepath.Join(bad, "StarsCode")); !os.IsNotExist(err) {
			t.Fatal("touched protected directory")
		}
	}
	d, err = chainGlobalAt(config, base, install, want)
	if err != nil || d.check() != nil || !sameStarsPath(d.path, want) {
		t.Fatalf("global target %+v %v", d, err)
	}
	if _, err := chainGlobalAt(config, base, d.path, ""); err == nil {
		t.Fatal("install in target")
	}
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	if d.check() == nil {
		t.Fatal("missing directory reused")
	}
	if err := os.WriteFile(want, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chainGlobalAt(config, base, install, want); err == nil {
		t.Fatal("file replaced")
	}
}

func chainSummary(v localipc.WorkflowGetResult) localipc.WorkflowSummary {
	return localipc.WorkflowSummary{WorkflowID: v.Workflow.WorkflowID, DisplayName: v.Workflow.DisplayName, Scope: v.Scope, Revision: v.Revision, State: v.Workflow.State}
}

func (r chainRoleStep) detail() localipc.ProfileGetResult {
	return localipc.ProfileGetResult{Scope: r.ref.Scope, Revision: r.ref.Revision, Profile: r.profile}
}

func (r chainRoleStep) summary() localipc.ProfileSummary {
	return localipc.ProfileSummary{ProfileID: r.ref.ProfileID, DisplayName: r.profile.DisplayName, Scope: r.ref.Scope,
		Revision: r.ref.Revision, State: r.profile.State, Kind: r.profile.Kind, WorkflowPreset: r.profile.WorkflowPreset}
}

func (r chainRoleStep) receipt() localipc.ProfileWriteResult {
	return localipc.ProfileWriteResult{ProfileWrite: localipc.ProfileWriteReceipt{ProfileID: r.ref.ProfileID,
		Scope: r.ref.Scope, Revision: r.ref.Revision, State: r.profile.State}}
}

type chainWire struct {
	graphWire
	panel *starChain
}

func openChainWire(t *testing.T, mode localipc.Mode) chainWire {
	t.Helper()
	w := openGraphWire(t, false, mode)
	m := w.m
	m.cfg.Workspace = t.TempDir()
	m.input.SetValue("普通 Agent 草稿")
	m.stars.open, m.stars.client = true, m.client
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 10})
	done := runConnectCmd(t, m.starsKey(tea.KeyPressMsg{Code: '2'}))
	w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{})
	if m.receiveChain((<-done).(chainMsg)) != nil {
		t.Fatal("opening library wrote a command")
	}
	return chainWire{w, m.stars.chains.panel}
}

func (w chainWire) key(key rune) tea.Cmd {
	return w.m.starsKey(tea.KeyPressMsg{Code: key})
}

func (w chainWire) receive(done <-chan tea.Msg) tea.Cmd {
	w.t.Helper()
	select {
	case v := <-done:
		return w.m.receiveChain(v.(chainMsg))
	case <-w.m.ctx.Done():
		w.t.Fatal("chain command timed out")
	}
	return nil
}

func TestStarChainMatchesAcrossPagesAndLayers(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	p := w.panel
	first := chainFixture(t, chainPresets[0], p.dir, "a")
	second := chainFixture(t, chainPresets[0], p.dir, "b")
	changed := cloneStarGraph(first.graph.Workflow)
	changed.Limits.MaxTotalAttempts--
	first.graph = graphPhysical(t, changed, driver.GlobalScope)
	w.key('p')
	done := runConnectCmd(t, w.key(tea.KeyEnter))
	w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{Workflows: []localipc.WorkflowSummary{chainSummary(first.graph)}, Truncated: true, NextAfterID: "a"})
	if req := w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{Workflows: []localipc.WorkflowSummary{chainSummary(second.graph)}}); req.Params.(localipc.WorkflowsListParams).AfterID != "a" {
		t.Fatal("ignored short page")
	}
	w.result(localipc.WorkflowGet, first.graph)
	w.result(localipc.WorkflowGet, second.graph)
	for _, role := range second.roles {
		if req := w.result(localipc.ProfileGet, role.detail()); req.Params.(localipc.ProfileGetParams).Scope != "" {
			t.Fatal("did not check effective profiles")
		}
	}
	if w.receive(done) != nil || p.page != "matches" || len(p.matches) != 1 || p.matches[0].Workflow.WorkflowID != "b" {
		t.Fatalf("matched wrong route: %s", p.note)
	}
	done = runConnectCmd(t, w.key('n'))
	w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{})
	archived := chainSummary(second.graph)
	archived.WorkflowID, archived.State = p.preset.name, workflow.Archived
	w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{Workflows: []localipc.WorkflowSummary{archived}})
	r0, r1 := second.roles[0], second.roles[1]
	// A higher layer shadows the otherwise reusable global planet.
	higher := r1.summary()
	higher.Scope = driver.ProjectScope
	for _, first := range []localipc.ProfileSummary{higher, r1.summary()} {
		w.result(localipc.ProfilesList, localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{first}, Truncated: true, NextAfterID: r1.ref.ProfileID})
		if req := w.result(localipc.ProfilesList, localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{r0.summary()}}); req.Params.(localipc.ProfilesListParams).AfterID != r1.ref.ProfileID {
			t.Fatal("profile cursor lost")
		}
	}
	w.result(localipc.ProfileGet, r0.detail())
	if w.receive(done) != nil || p.page != "propose" {
		t.Fatalf("proposal: %s", p.note)
	}
	b := p.proposal
	if !b.roles[0].reuse || b.roles[1].reuse || b.roles[1].ref.ProfileID != r1.ref.ProfileID+"-2" || b.graph.Workflow.WorkflowID != p.preset.name+"-2" {
		t.Fatal("shadowed profile or archived graph was overwritten")
	}
}

func TestStarChainPendingRoleWrite(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	m := w.m
	b := chainFixture(t, chainPresets[0], w.panel.dir, "new")
	role := b.roles[0]
	w.panel.proposal = b
	done := runConnectCmd(t, w.panel.beginBatch(m, false))
	req := tuiRequest(t, w.peer, localipc.ProfileSave)
	lock := b.pending

	// Switch to the directory before the batch receives its request ID.
	list := runConnectCmd(t, w.key('3'))
	w.result(localipc.ProfilesList, localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{role.summary()}})
	m.receiveStarProfile((<-list).(starProfileMsg))
	p := m.starProfiles.panel
	if len(p.rows) != 1 || !lock.busy {
		t.Fatal("pending batch prevented browsing or lost its in-flight write")
	}
	blocked := func(method string) {
		t.Helper()
		p.reviewChange(method)
		tuiPress(m, tea.KeyRight)
		if tuiPress(m, tea.KeyEnter) != nil || m.starProfiles.pending != nil || b.pending != lock || p.armed ||
			!strings.Contains(m.starProfilesView().Content, "星链按 B") {
			t.Fatalf("second write to pending role: %s / %s", method, p.note)
		}
	}
	p.createProfile(role.profile)
	blocked(localipc.ProfileSave)
	m.closeStarProfiles()
	m.closeStars()
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: role.receipt()})
	if w.receive(done) != nil || b.pending != lock || lock.key().RequestID != req.RequestID {
		t.Fatal("late reply released or replaced the batch lock")
	}

	m.cfg.Workspace = t.TempDir()
	p = m.newProfilePanel(false)
	p.detail = role.detail()
	p.editExisting(false)
	blocked(localipc.ProfileSave)
	blocked(localipc.ProfileArchive)
	blocked(localipc.ProfileDelete)
	other := b.roles[1]
	p.createProfile(other.profile)
	save := runConnectCmd(t, m.submitStarProfile(p, localipc.ProfileSave))
	w.result(localipc.ProfileSave, other.receipt())
	m.receiveStarProfile((<-save).(starProfileMsg))
	if p.page != "saved" || b.pending != lock || lock.key().RequestID != req.RequestID {
		t.Fatal("unrelated role write disturbed the original receipt")
	}

	m.closeStarProfiles()
	m.cfg.Workspace, m.stars.open = b.dir.path, true
	if m.openChain(nil) != nil {
		t.Fatal("reopened batch submitted a request")
	}
	check := runConnectCmd(t, w.key('r'))
	query := w.result(localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "unknown"}})
	if w.receive(check) != nil || query.Params != lock.key() || b.pending != lock {
		t.Fatal("unknown receipt released or retargeted the lock")
	}
	p = m.newProfilePanel(false)
	p.createProfile(role.profile)
	blocked(localipc.ProfileSave)
	m.closeStarProfiles()
	w.key('v')
	if w.key(tea.KeyEnter) != nil || m.stars.chains.batch != nil {
		t.Fatal("manual verification continued the batch")
	}
	p = m.newProfilePanel(false)
	p.detail = role.detail()
	save = runConnectCmd(t, m.submitStarProfile(p, localipc.ProfileDelete))
	m.closeStarProfiles()
	chain := m.stars.chains.panel
	chain.proposal = chainFixture(t, chainPresets[0], chain.dir, "another")
	if chain.beginBatch(m, false) != nil || chain.batch != nil {
		t.Fatal("batch started over a pending directory write")
	}
	w.result(localipc.ProfileDelete, localipc.ProfileWriteResult{ProfileWrite: localipc.ProfileWriteReceipt{
		Scope: role.ref.Scope, ProfileID: role.ref.ProfileID, Revision: localipc.ProfileAbsent}})
	if m.receiveStarProfile((<-save).(starProfileMsg)) != nil || m.starProfiles.pending == nil {
		t.Fatal("late directory reply released the original request")
	}
}

func TestStarChainProfileLockScope(t *testing.T) {
	dir, err := (chainDirectory{path: t.TempDir()}).resolve()
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	b := chainFixture(t, chainPresets[0], dir, "new")
	b.index, b.pending = 1, &chainWrite{batch: b}
	s := starChains{batch: b}
	scopes := []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope}
	for _, scope := range scopes {
		b.roles[b.index].ref.Scope = scope
		for _, layer := range scopes {
			target := driver.ProfileRef{Scope: layer, ProfileID: b.roles[b.index].ref.ProfileID, Revision: localipc.ProfileAbsent}
			if s.locksProfile(dir.path, target) != (layer == scope) ||
				s.locksProfile(other, target) != (layer == scope && scope == driver.GlobalScope) {
				t.Fatalf("wrong lock scope for %s writing %s", scope, layer)
			}
		}
	}
}

func TestStarChainPartialSaveAndLateReceipt(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	p := w.panel
	b := chainFixture(t, chainPresets[0], p.dir, "new")
	p.proposal = b
	p.useDraft(b.graph, nil)
	p.draft.task = "仅用于这条星链"
	p.show("create")
	w.key(tea.KeyRight)
	done := runConnectCmd(t, w.key(tea.KeyEnter))
	if w.key(tea.KeyEnter) != nil {
		t.Fatal("double save")
	}
	req := w.result(localipc.ProfileSave, b.roles[0].receipt())
	if x := req.Params.(localipc.ProfileSaveParams); x.ExpectedRevision != localipc.ProfileAbsent || x.ProfileID != b.roles[0].ref.ProfileID {
		t.Fatal("overwrote role")
	}
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.ProfileGet, b.roles[0].detail())
	done = runConnectCmd(t, w.receive(done))
	req = tuiRequest(t, w.peer, localipc.ProfileSave)
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: "profile_conflict"})
	if w.receive(done) != nil || !b.roles[0].verified || b.roles[1].saved || b.rejected == "" {
		t.Fatal("failed to stop after partial success")
	}
	w.key(tea.KeyRight)
	done = runConnectCmd(t, w.key(tea.KeyEnter))
	w.result(localipc.ProfileGet, b.roles[0].detail())
	done = runConnectCmd(t, w.receive(done))
	req = w.result(localipc.ProfileSave, b.roles[1].receipt())
	if req.Params.(localipc.ProfileSaveParams).ProfileID != b.roles[1].ref.ProfileID {
		t.Fatal("replayed committed role")
	}
	w.m.closeStars()
	if w.receive(done) != nil || b.pending == nil || b.pending.key().RequestID != req.RequestID || b.roles[1].saved {
		t.Fatal("stale completion continued batch")
	}
	w.m.stars.open = true
	if w.m.openChain(nil) != nil {
		t.Fatal("reopened batch resubmitted")
	}
	done = runConnectCmd(t, w.key('r'))
	check := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
	if check.Params != b.pending.key() {
		t.Fatal("new lookup identity")
	}
	raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: b.roles[1].receipt()})
	if err != nil {
		t.Fatal(err)
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: check.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.ProfileGet, b.roles[1].detail())
	if w.receive(done) != nil || !b.roles[1].verified || b.pending != nil || b.graphSaved {
		t.Fatal("receipt lookup triggered another write")
	}
	w.key(tea.KeyRight)
	cmd := w.key(tea.KeyEnter)
	for _, r := range b.roles {
		done = runConnectCmd(t, cmd)
		w.result(localipc.ProfileGet, r.detail())
		cmd = w.receive(done)
	}
	done = runConnectCmd(t, cmd)
	ref := chainRef(b.graph)
	req = w.result(localipc.WorkflowSave, localipc.WorkflowWriteResult{WorkflowWrite: localipc.WorkflowWriteReceipt{WorkflowID: ref.WorkflowID, Scope: ref.Scope, Revision: ref.Revision, State: workflow.Active}})
	if p.locksProfile(b.dir.path, b.roles[1].ref) {
		t.Fatal("graph save retained the verified role lock")
	}
	if req.Params.(localipc.WorkflowSaveParams).ExpectedRevision != localipc.WorkflowAbsent {
		t.Fatal("not create-only")
	}
	done = runConnectCmd(t, w.receive(done))
	for _, scope := range []driver.Scope{ref.Scope, ""} {
		if read := w.result(localipc.WorkflowGet, b.graph); read.Params.(localipc.WorkflowGetParams).Scope != scope {
			t.Fatal("missing physical/effective readback")
		}
	}
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.WorkflowGet, b.graph)
	for _, r := range b.roles {
		w.result(localipc.ProfileGet, r.detail())
	}
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.WorkflowPreflight, chainReport(b, false))
	if w.receive(done) != nil || !b.complete || w.m.stars.chains.panel.page != "prepare" || w.m.stars.chains.panel.draft.task != "仅用于这条星链" {
		t.Fatal("save-only path lost task or launched")
	}
}

func chainReport(b *chainBatch, share bool) localipc.WorkflowPreflightResult {
	plan := &localipc.WorkflowPermissionPlan{Digest: strings.Repeat("b", 64), ShareScope: strings.Repeat("a", 64), ShareTaskReports: share}
	r := localipc.WorkflowPreflightResult{Ref: chainRef(b.graph), Basis: "running", PermissionPlan: plan}
	for _, id := range []string{"coordinator", "findings"} {
		n := localipc.WorkflowNodePreflight{NodeID: id, Driver: "native", State: "conditional", Reason: "parent_call_required"}
		grants := []string{}
		if id == "coordinator" {
			n.State, n.Reason = "allowed", "supported"
			grants = []string{"task"}
		}
		r.Nodes = append(r.Nodes, n)
		plan.Nodes = append(plan.Nodes, localipc.WorkflowNodePermission{NodeID: id, Intent: localipc.WorkflowPreferReadOnly,
			Driver: "native", Model: "fixture/one", Mode: "plan", ReadOnly: "enforced", Permissions: grants, AddedPermissions: []string{}})
	}
	return r
}

func (w chainWire) prepare(t *testing.T, b *chainBatch, share bool) tea.Cmd {
	t.Helper()
	p := w.panel
	p.show("prepare")
	p.useDraft(b.graph, map[string]string{"coordinator": localipc.WorkflowPreferReadOnly, "findings": localipc.WorkflowPreferReadOnly})
	w.key('t')
	w.m.starsPaste("独立任务")
	w.key(tea.KeyEnter)
	p.draft.model = "fixture/one"
	if share {
		w.key('s')
	}
	w.key('v')
	done := runConnectCmd(t, w.key('r'))
	req := w.result(localipc.WorkflowPreflight, chainReport(b, share))
	q := req.Params.(localipc.WorkflowPreflightParams)
	if !q.IncludeBudget || q.ShareTaskReports != share || q.MainModel != "fixture/one" || q.Ref != chainRef(b.graph) || len(q.PermissionIntents) != 2 {
		t.Fatal("incorrect preflight")
	}
	if w.receive(done) != nil || p.blocked() {
		t.Fatal("blocked: " + p.note)
	}
	if w.key(tea.KeyEnter) != nil || p.page != "confirm" {
		t.Fatal("no review")
	}
	w.key(tea.KeyRight)
	if p.key(w.m, tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}) != nil || len(p.launches) != 0 {
		t.Fatal("repeat submitted")
	}
	return w.key(tea.KeyEnter)
}

func TestStarChainFreezeStartAndFailedFollow(t *testing.T) {
	for _, late := range []bool{false, true} {
		w := openChainWire(t, localipc.ModePersistent)
		p := w.panel
		b := chainFixture(t, chainPresets[0], p.dir, "quick")
		done := runConnectCmd(t, w.prepare(t, b, true))
		req := tuiRequest(t, w.peer, localipc.WorkflowStart)
		params := req.Params.(localipc.WorkflowStartParams)
		if params.Input != "独立任务" || !params.StrictAcceptance || !params.ShareTaskReports || params.AcceptedPermissionDigest != p.report.PermissionPlan.Digest ||
			params.MainModel != "fixture/one" || !reflect.DeepEqual(params.PermissionIntents, p.reviewed.PermissionIntents) {
			t.Fatal("unreviewed launch")
		}
		if w.key(tea.KeyEnter) != nil || w.m.input.Value() != "普通 Agent 草稿" {
			t.Fatal("launch repeated or leaked to Agent")
		}
		result := localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}
		if late {
			w.m.closeStars()
		}
		tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: result})
		follow := w.receive(done)
		if late {
			if follow != nil || p.launches[0].started.TreeID != "" {
				t.Fatal("late success released lock")
			}
			w.m.stars.open = true
			if w.m.openChain(nil) != nil || w.m.stars.chains.panel.page != "receipt" {
				t.Fatal("switching panels bypassed the lock")
			}
			done = runConnectCmd(t, w.key('r'))
			query := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
			if query.Params != p.launches[0].attempt.Key() {
				t.Fatal("lookup lost workspace or request")
			}
			raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: result})
			if err != nil {
				t.Fatal(err)
			}
			tuiSend(t, w.peer, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
			if w.receive(done) != nil || p.launches[0].started != result {
				t.Fatal("receipt did not settle independently")
			}
		} else {
			if follow == nil || w.m.stars.watch.row.TreeID != result.TreeID || p.launches[0].started != result {
				t.Fatal("lost receipt before follow")
			}
			done = runConnectCmd(t, follow)
			read := tuiRequest(t, w.peer, localipc.WorkflowView)
			tuiSend(t, w.peer, localipc.Error{RequestID: read.RequestID, Code: "not_found"})
			w.m.Update(<-done)
		}
		row := localipc.WorkflowSessionSummary{Workspace: p.dir.path, WorkflowRef: &params.Ref}
		if w.m.openChain(&row) != nil || w.m.stars.chains.panel.page != "receipt" || len(p.launches) != 1 {
			t.Fatal("similar task reissued successful start")
		}
	}
}

func TestStarChainChangedReviewAndPrivateNarrowScreen(t *testing.T) {
	w := openChainWire(t, localipc.ModeEphemeral)
	p := w.panel
	if p.editGraph(w.m, nil, true) != nil || p.graph != nil || p.propose(w.m, driver.GlobalScope) != nil {
		t.Fatal("ephemeral write permitted")
	}
	if p.selectDirectory(w.m, chainDirectory{path: filepath.Join(t.TempDir(), "missing"), global: true}) != nil || p.page == "createDir" {
		t.Fatal("ephemeral mkdir")
	}
	b := chainFixture(t, chainPresets[0], p.dir, "quick")
	p.show("prepare")
	p.useDraft(b.graph, map[string]string{"coordinator": localipc.WorkflowPreferReadOnly, "findings": localipc.WorkflowPreferReadOnly})
	p.draft.task = "当前任务"
	p.draft.share = true
	p.report = chainReport(b, true)
	p.reviewed = p.startParams()
	lines, _ := p.startLines()
	text := strings.Join(lines, "\n")
	for _, want := range []string{"接收恒星", "发送行星", "findings [findings]", "只读优先", "额外", "严格验收"} {
		if !strings.Contains(text, want) && !(want == "额外" && strings.Contains(text, "另计")) {
			t.Fatal("missing review field " + want)
		}
	}
	p.report.PermissionPlan.Nodes[0].Model = "fixture/sk-abcdefghijk"
	p.report.PermissionPlan.Nodes[1].Model = "fixture/\x1b[2J"
	for i := 0; i < 45; i++ {
		v := w.m.starsView().Content
		if strings.Contains(v, "sk-abcdefghijk") || strings.Contains(v, "\x1b") || len(strings.Split(v, "\n")) > w.m.height {
			t.Fatal("unsafe narrow rendering")
		}
		for _, line := range strings.Split(v, "\n") {
			if ansi.StringWidth(line) > w.m.width {
				t.Fatalf("line overflow %q", line)
			}
		}
		w.key(tea.KeyPgDown)
	}
	incomplete := chainReport(b, true)
	incomplete.Nodes = incomplete.Nodes[:1]
	if chainReportMatches(b.graph, incomplete, p.reviewed) {
		t.Fatal("partial report passed")
	}
	for _, change := range []func(){
		func() { p.draft.share = !p.draft.share },
		func() { p.draft.strict = !p.draft.strict },
		func() { p.draft.model = "other/one" },
		func() { p.draft.intents["coordinator"] = localipc.WorkflowExecute },
		func() { p.draft.task = "other task" },
		func() { p.detail.Revision = strings.Repeat("c", 64) },
	} {
		p.show("confirm")
		p.report = chainReport(b, p.draft.share)
		p.reviewed = p.startParams()
		change()
		w.key(tea.KeyRight)
		if w.key(tea.KeyEnter) != nil || p.report.PermissionPlan != nil || len(p.launches) > 0 {
			t.Fatal("stale review authorized launch")
		}
	}
	p.detail = b.graph
	p.detail.Workflow = cloneStarGraph(b.graph.Workflow)
	p.detail.Workflow.Nodes[0].Outputs = append(p.detail.Workflow.Nodes[0].Outputs, workflow.Port{PortID: "photo", Modality: agentprofile.Image})
	if p.mediaIssue(w.m) == "" {
		t.Fatal("silently dropped required media")
	}
}
func TestStarChainCreateRunReviewAndStaleDirectory(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	p := w.panel
	b := chainFixture(t, chainPresets[0], p.dir, "quick")
	for i := range b.roles {
		b.roles[i].reuse = true
	}
	p.proposal = b
	p.useDraft(b.graph, nil)
	p.show("propose")
	w.key('t')
	w.m.starsPaste("创建并运行")
	w.key(tea.KeyEnter)
	w.key(tea.KeyEnter)
	if p.page != "create" || !b.run {
		t.Fatal("missing creation confirmation")
	}
	w.key(tea.KeyRight)
	cmd := w.key(tea.KeyEnter)
	for _, r := range b.roles {
		d := runConnectCmd(t, cmd)
		w.result(localipc.ProfileGet, r.detail())
		cmd = w.receive(d)
	}
	done := runConnectCmd(t, cmd)
	ref := chainRef(b.graph)
	w.result(localipc.WorkflowSave, localipc.WorkflowWriteResult{WorkflowWrite: localipc.WorkflowWriteReceipt{
		WorkflowID: ref.WorkflowID, Scope: ref.Scope, Revision: ref.Revision, State: workflow.Active}})
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.WorkflowGet, b.graph)
	w.result(localipc.WorkflowGet, b.graph)
	done = runConnectCmd(t, w.receive(done))
	w.result(localipc.WorkflowGet, b.graph)
	for _, r := range b.roles {
		w.result(localipc.ProfileGet, r.detail())
	}
	done = runConnectCmd(t, w.receive(done))
	plan := chainReport(b, false)
	plan.PermissionPlan.RequiresConfirmation = true
	for i := range plan.Nodes {
		plan.Nodes[i].Driver = "codex"
		n := &plan.PermissionPlan.Nodes[i]
		n.Driver, n.Model, n.Mode, n.ReadOnly = "codex", "official/one", "agent", "instruction"
		n.AddedPermissions = []string{"file_write", "mcp", "shell"}
		n.Permissions = append([]string{"file_write", "mcp", "shell"}, n.Permissions...)
	}
	w.result(localipc.WorkflowPreflight, plan)
	if w.receive(done) != nil || p.page != "confirm" || p.armed || len(p.launches) != 0 {
		t.Fatalf("skipped review or started a model: %s %s", p.page, p.note)
	}
	title, rows, _, _ := p.lines()
	text := strings.Join(rows, "\n")
	if !strings.Contains(title, "新增权限") || strings.Count(text, "新增 写文件、调用 MCP、执行命令") != 2 || !strings.Contains(text, "仅靠指令只读") || !strings.Contains(text, "official/one") {
		t.Fatal("missing per-node risk")
	}
	w.key(tea.KeyRight)
	p.report.PermissionPlan.Digest = strings.Repeat("c", 64)
	if w.key(tea.KeyEnter) != nil || len(p.launches) > 0 || p.report.PermissionPlan != nil {
		t.Fatal("plan changed after confirmation")
	}
	p.show("prepare")
	done = runConnectCmd(t, w.key('r'))
	w.result(localipc.WorkflowPreflight, plan)
	if w.receive(done) != nil {
		t.Fatal("automatic submission after recheck")
	}
	w.key(tea.KeyEnter)
	w.key(tea.KeyRight)
	if err := os.Remove(p.dir.path); err != nil {
		t.Fatal(err)
	}
	if w.key(tea.KeyEnter) != nil || len(p.launches) > 0 || p.report.PermissionPlan != nil {
		t.Fatal("changed directory authorized launch")
	}
}

func TestStarChainDirectUseSimilarDraftAndGraph(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	p := w.panel
	b := chainFixture(t, chainPresets[0], p.dir, "one")
	p.matches = []localipc.WorkflowGetResult{b.graph}
	p.preset = b.preset
	p.show("matches")
	inspect := func(cmd tea.Cmd) {
		t.Helper()
		done := runConnectCmd(t, cmd)
		if q := w.result(localipc.WorkflowGet, b.graph); q.Params.(localipc.WorkflowGetParams).Scope != "" {
			t.Fatal("used physical instead of effective graph")
		}
		for _, r := range b.roles {
			w.result(localipc.ProfileGet, r.detail())
		}
		done = runConnectCmd(t, w.receive(done))
		w.result(localipc.WorkflowPreflight, chainReport(b, false))
		if w.receive(done) != nil || w.m.stars.chains.panel.page != "prepare" {
			t.Fatal("did not reach shared prepare page")
		}
	}
	inspect(w.key(tea.KeyEnter))
	if p.draft.task != "" || p.draft.intents["coordinator"] != localipc.WorkflowPreferReadOnly {
		t.Fatal("Agent draft leaked into preset or missing suggestions")
	}
	w.key('t')
	w.m.starsPaste("单独草稿")
	w.m.starsKey(tea.KeyPressMsg{Code: '1', Text: "1"})
	w.m.starsKey(tea.KeyPressMsg{Code: '3', Text: "3"})
	if p.editor.text != "单独草稿13" {
		t.Fatal("editor shortcut intercepted literal text")
	}
	w.m.closeStars()
	w.m.stars.open = true
	row := localipc.WorkflowSessionSummary{Workspace: p.dir.path, WorkflowRef: new(chainRef(b.graph))}
	inspect(w.m.openChain(&row))
	p = w.m.stars.chains.panel
	if p.draft.task != "单独草稿13" || w.m.input.Value() != "普通 Agent 草稿" {
		t.Fatal("independent draft was lost")
	}
	previous := p.draft
	p.dir = chainDirectory{path: t.TempDir(), label: "另一个项目"}
	p.useDraft(b.graph, map[string]string{})
	if p.draft == previous || p.draft.task != "" {
		t.Fatal("cross-project draft")
	}
	p.show("list")
	w.key('g')
	if p.page != "graph" || len(p.graph.graph.Nodes) != 2 {
		t.Fatal("basic graph entry")
	}
	done := runConnectCmd(t, w.key(tea.KeyEsc))
	w.result(localipc.WorkflowsList, localipc.WorkflowsListResult{Workflows: []localipc.WorkflowSummary{chainSummary(b.graph)}})
	w.receive(done)
	done = runConnectCmd(t, w.key('e'))
	q := w.result(localipc.WorkflowGet, b.graph)
	if q.Params.(localipc.WorkflowGetParams).Scope != b.graph.Scope {
		t.Fatal("editing effective graph instead of physical layer")
	}
	if w.receive(done) != nil || p.page != "graph" || p.graph.base.Revision != b.graph.Revision {
		t.Fatal("lost original graph revision")
	}
	w.key('a')
	if p.graph.confirm != localipc.WorkflowArchive {
		t.Fatal("archive not routed to editor")
	}
	w.key(tea.KeyEsc)
	original := p.graph
	draft := cloneStarGraph(original.graph)
	draft.DisplayName = "未保存的修改"
	if issue := original.change(draft, original.scope, 0); issue != "" {
		t.Fatal(issue)
	}
	w.m.closeStars()
	w.m.stars.open = true
	inspect(w.m.openChain(&row))
	w.key('e')
	p = w.m.stars.chains.panel
	if p.page != "graph" || p.graph != original || p.graph.graph.DisplayName != draft.DisplayName || !strings.Contains(p.graph.notice, original.workspace) {
		t.Fatal("editing a similar task replaced a hidden graph draft")
	}
	w.key('3')
	if w.m.starProfiles.panel.workspace != original.workspace || original.workspace == p.dir.path {
		t.Fatal("resumed graph opened profiles from the other project")
	}
}
