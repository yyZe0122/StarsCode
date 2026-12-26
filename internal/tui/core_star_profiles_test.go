package tui

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestStarProfilePresets(t *testing.T) {
	raw, err := os.ReadFile("../../desktop/ui/src/profile-presets.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, source, ok := strings.Cut(string(raw), "export const presets = [")
	if !ok {
		t.Fatal("missing desktop preset declaration")
	}
	re := regexp.MustCompile(`(?s)\bpreset\(("[^)]*?)\),`)
	matches := re.FindAllStringSubmatch(source, -1)
	if len(starProfilePresets) != 12 || len(matches) != 12 {
		t.Fatalf("preset declarations: %d / %d", len(starProfilePresets), len(matches))
	}
	for i, match := range matches {
		want := starProfilePreset{permissions: []string{}, role: "general"}
		var args []json.RawMessage
		if err := json.Unmarshal([]byte("["+match[1]+"]"), &args); err != nil {
			t.Fatal(err)
		}
		dst := []any{&want.kind, &want.names[0], &want.names[1], &want.prompts, &want.permissions, &want.role}
		for j, arg := range args {
			if err := json.Unmarshal(arg, dst[j]); err != nil {
				t.Fatal(err)
			}
		}
		if !reflect.DeepEqual(want, starProfilePresets[i]) {
			t.Fatalf("preset %d differs from desktop", i)
		}
		draft := starProfilePresets[i].draft(want.names[0])
		if _, err := draft.Ref(driver.GlobalScope); err != nil || draft.Binding.Slot != agentprofile.DefaultSlot ||
			(draft.Mode == driver.Plan) != (len(want.permissions) == 0) || draft.Worktree != agentprofile.Inherit {
			t.Fatalf("preset %d not usable: %v", i, err)
		}
		if len(draft.PermissionCeiling) > 0 {
			draft.PermissionCeiling[0] = "mcp"
			if starProfilePresets[i].permissions[0] == "mcp" {
				t.Fatal("draft changed the library")
			}
		}
	}
}

func starFixture(t *testing.T, scope driver.Scope, id string) (localipc.ProfileSummary, localipc.ProfileGetResult, localipc.ProfilePreflightResult) {
	t.Helper()
	v := starProfilePresets[1].draft(id)
	ref, err := v.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	s := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3).Selection
	s.BackendRef = ""
	return localipc.ProfileSummary{Scope: scope, ProfileID: id, Kind: v.Kind, Revision: ref.Revision, State: v.State, DisplayName: v.DisplayName},
		localipc.ProfileGetResult{Scope: scope, Revision: ref.Revision, Profile: v},
		localipc.ProfilePreflightResult{Ref: ref, Selection: &s, State: "allowed", Reason: "supported", Basis: "running"}
}

func starList(t *testing.T, w *tuiSelectionWire, cmd tea.Cmd, rows ...localipc.ProfileSummary) {
	t.Helper()
	done := runConnectCmd(t, cmd)
	prev := ""
	for i, row := range rows {
		page := localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{row}}
		if i+1 < len(rows) {
			page.Truncated = true
			page.NextAfterID = row.ProfileID
		}
		req := connectReply(t, w, localipc.ProfilesList, page)
		p := req.Params.(localipc.ProfilesListParams)
		if p.Workspace != w.cfg.Workspace || p.Scope != w.starProfiles.panel.scope || p.AfterID != prev {
			t.Fatalf("wrong list target: %+v", p)
		}
		prev = page.NextAfterID
	}
	w.Update(<-done)
}

func starInspect(t *testing.T, w *tuiSelectionWire, cmd tea.Cmd, d localipc.ProfileGetResult, v localipc.ProfilePreflightResult) tea.Cmd {
	t.Helper()
	done := runConnectCmd(t, cmd)
	req := connectReply(t, w, localipc.ProfileGet, d)
	if req.Params != (localipc.ProfileGetParams{Workspace: w.cfg.Workspace, ProfileID: d.Profile.ProfileID}) {
		t.Fatal("not an effective lookup")
	}
	if v.State != "" {
		query := connectReply(t, w, localipc.ProfilePreflight, v)
		p := query.Params.(localipc.ProfilePreflightParams)
		if p.Ref != starDetailRef(d) || p.Workspace != w.cfg.Workspace || p.Parent != nil || !p.IncludeBudget {
			t.Fatal("preflight not pinned to exact effective reference")
		}
	}
	_, next := w.Update(<-done)
	return next
}

func starChoose(t *testing.T, w *tuiSelectionWire) (localipc.ProfileGetResult, localipc.ProfilePreflightResult) {
	t.Helper()
	m := w.coreModel
	m.Init()
	m.input.SetValue("ordinary draft")
	tuiSelectionCtrl(m, 'l')
	row, detail, check := starFixture(t, driver.ProjectScope, "role")
	starList(t, w, tuiPress(m, tea.KeyF3), row)
	starInspect(t, w, tuiPress(m, tea.KeyEnter), detail, check)
	tuiPress(m, 's')
	if m.hasPanel() || m.input.Value() != "ordinary draft" || m.selections[""].profile == nil || w.starts.Load() != 0 {
		t.Fatal("choice lost draft or started a turn")
	}
	return detail, check
}

func TestStarProfilePagesShadowsAndReadOnly(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", false, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	m.input.SetValue("保留聊天草稿")
	m.motion.plain = true
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 10})
	row, _, _ := starFixture(t, driver.WorkspaceScope, "a")
	project, _, _ := starFixture(t, driver.ProjectScope, "z")
	project.Shadows = []driver.Scope{driver.GlobalScope, driver.WorkspaceScope}
	project.WorkflowPreset = "docs"
	tuiPress(m, tea.KeyF4)
	starList(t, w, tuiPress(m, '3'), row, project)
	tuiPress(m, '/')
	m.Update(tea.PasteMsg{Content: "docs"})
	tuiPress(m, tea.KeyEnter)
	p := m.starProfiles.panel
	if len(p.rows) != 1 || p.rows[0].ProfileID != "z" || !strings.Contains(starLayers(p.rows[0]), "全局、工作区") {
		t.Fatal("cross-page source search or shadows lost")
	}
	tuiPress(m, 'n')
	if p.page != "list" || p.note == "" {
		t.Fatal("ephemeral client can edit")
	}
	tuiPress(m, '/')
	tuiSelectionCtrl(m, 'u')
	tuiPress(m, tea.KeyEnter)
	global, d, _ := starFixture(t, driver.GlobalScope, "z")
	global.ShadowedBy = driver.ProjectScope
	starList(t, w, tuiPress(m, tea.KeyTab), global)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	if connectReply(t, w, localipc.ProfileGet, d).Params.(localipc.ProfileGetParams).Scope != driver.GlobalScope {
		t.Fatal("wrong physical layer")
	}
	w.Update(<-done)
	if p.check.State != "" || !strings.Contains(p.checkNote, "遮蔽") {
		t.Fatal("preflighted a hidden profile")
	}
	tuiPress(m, 'd')
	if p.page != "detail" || m.input.Value() != "保留聊天草稿" {
		t.Fatal("mutated read-only view")
	}
	for _, line := range strings.Split(m.View().Content, "\n") {
		if ansi.StringWidth(line) > m.width || strings.Contains(line, "\x1b") {
			t.Fatalf("narrow plain row %q", line)
		}
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	if m.starProfiles.panel != nil || !m.stars.open || m.input.Value() != "保留聊天草稿" {
		t.Fatal("did not restore stars workspace")
	}
	tuiPress(m, tea.KeyF4)
	if m.stars.open || m.input.Value() != "保留聊天草稿" {
		t.Fatal("did not restore chat")
	}
}

func TestStarProfileSelectionAndRevalidation(t *testing.T) {
	for _, name := range []string{"planet", "isolated", "blocked", "permission", "media", "revision", "archived", "model", "secret"} {
		_, d, v := starFixture(t, driver.GlobalScope, "same")
		switch name {
		case "planet":
			d.Profile.Kind = agentprofile.Planet
		case "isolated":
			d.Profile.Worktree = agentprofile.Isolated
		case "blocked":
			v.State = "blocked"
		case "permission":
			v.Selection.Permission = uint8(driver.Shell)
		case "media":
			d.Profile.InputModalities = []string{"image"}
		case "revision":
			v.Ref.Revision = strings.Repeat("f", 64)
		case "archived":
			d.Profile.State = agentprofile.Archived
		case "model":
			d.Profile.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "wrong/model"}
		case "secret":
			d.Profile.InitialPrompt = "Bearer private-marker"
		}
		if allowedStar(d, v) {
			t.Fatal("unsafe selection", name)
		}
	}
	for _, name := range []string{"scope", "permission", "generation", "late cancellation"} {
		t.Run(name, func(t *testing.T) {
			w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
			m := w.coreModel
			d, v := starChoose(t, w)
			switch name {
			case "scope":
				d.Scope = driver.GlobalScope // same content hash, different effective layer
				starInspect(t, w, tuiPress(m, tea.KeyEnter), d, localipc.ProfilePreflightResult{})
			case "permission":
				v.State, v.Reason, v.Selection = "blocked", "permission_unsupported", nil
				starInspect(t, w, tuiPress(m, tea.KeyEnter), d, v)
			case "generation":
				m.resetView(CoreTarget{})
				if cmd := tuiPress(m, tea.KeyEnter); cmd != nil {
					t.Fatal("started from stale choice")
				}
			case "late cancellation":
				done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
				connectReply(t, w, localipc.ProfileGet, d)
				connectReply(t, w, localipc.ProfilePreflight, v)
				late := <-done
				tuiPress(m, tea.KeyEscape)
				if _, cmd := w.Update(late); cmd != nil {
					t.Fatal("late preflight initiated submission")
				}
			}
			if m.starStartPending() || w.starts.Load() != 0 || m.input.Value() != "ordinary draft" {
				t.Fatal("stale choice sent or discarded draft")
			}
		})
	}
}

func TestStarProfileUnknownFirstTurnAndFrozenContinuation(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	d, v := starChoose(t, w)
	cmd := starInspect(t, w, tuiPress(m, tea.KeyEnter), d, v)
	done := runConnectCmd(t, cmd)
	write := w.startRequest(t, localipc.StartTurnParams{Input: "ordinary draft", ProfileRef: &v.Ref})
	tuiSend(t, w.peer, localipc.Error{RequestID: write.RequestID, Code: "run_unresolved"})
	m.Update(<-done)
	if !m.starStartPending() || m.input.Value() != "ordinary draft" {
		t.Fatal("unknown launch unlocked or lost draft")
	}
	tuiPress(m, tea.KeyEscape)
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil || m.starProfiles.panel.page != "receipt" {
		t.Fatal("Enter replayed launch")
	}
	key := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: write.RequestID, Method: "start_turn"}
	for _, state := range []string{"pending", "unknown", "not_found", "done"} {
		done = runConnectCmd(t, tuiPress(m, 'r'))
		query := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
		if query.Params != key || w.starts.Load() != 1 {
			t.Fatal("sent another launch or changed original request")
		}
		if state == "not_found" {
			tuiSend(t, w.peer, localipc.Error{RequestID: query.RequestID, Code: state})
		} else {
			receipt := localipc.CommandReceipt{State: state}
			if state == "done" {
				raw, err := localipc.EncodeFrame(localipc.Result{RequestID: write.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}})
				if err != nil {
					t.Fatal(err)
				}
				receipt.Reply = string(raw[4:])
			}
			tuiSend(t, w.peer, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
		}
		_, cmd = m.Update(<-done)
		if state != "done" && (cmd != nil || !m.starStartPending()) {
			t.Fatal("unsettled receipt unlocked the first turn")
		}
	}
	if m.starStartPending() || m.input.Value() != "" || m.selections[""].profile != nil {
		t.Fatal("did not consume exact draft after verification")
	}
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3)
	tuiReplyRoot(t, m, w.peer, cmd, root)
	tuiSubscribe(t, w.peer, tuiTreeA, 3, 3)
	m.input.SetValue("continue")
	cmd = tuiPress(m, tea.KeyEnter)
	next := w.startRequest(t, localipc.StartTurnParams{SessionID: new(tuiTreeA), Input: "continue"})
	tuiSend(t, w.peer, localipc.Error{RequestID: next.RequestID, Code: "run_busy"})
	tuiStep(t, m, cmd)
	if w.starts.Load() != 2 {
		t.Fatal("continuation must use the frozen session once")
	}
}

func TestStarProfileDraftDetachedAndGuarded(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	p := m.newProfilePanel(false)
	p.createProfile(starProfilePresets[0].draft("new"))
	move := func(key string, index int) {
		p.focus = slices.IndexFunc(p.form.rows(), func(row starFormRow) bool { return row.key == key && row.index == index })
		if p.focus < 0 {
			t.Fatal("missing row", key, index)
		}
	}
	move("auto", -1)
	tuiPress(m, tea.KeyEnter)
	manual := func(key string, i int, text string) {
		move(key, i)
		tuiPress(m, tea.KeyEnter)
		m.Update(tea.PasteMsg{Content: text})
		tuiPress(m, tea.KeyEnter)
	}
	manual("model", 0, "one/a")
	manual("effort", 0, "high")
	tuiPress(m, '+')
	manual("model", 1, "two/b")
	manual("effort", 1, "low")
	tuiPress(m, '[')
	if p.form.profile.Binding.Model != "two/b" || p.form.profile.Fallbacks[0].Effort != "high" {
		t.Fatal("strength did not follow model")
	}
	move("model", 0)
	p.form.fromRow = p.focus
	p.form.models = []localipc.CatalogItem{{Driver: driver.NativeID, ProviderID: "manual", Manual: true}}
	p.page, p.focus = "models", 0
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEscape)
	if p.form.profile.Binding.Model != "two/b" || p.form.profile.Binding.Effort != "low" {
		t.Fatal("cancelled manual override changed the draft")
	}
	move("prompt", -1)
	tuiPress(m, tea.KeyEnter)
	before := p.editor.text
	m.Update(tea.PasteMsg{Content: "\x1b]52;c;unsafe\a"})
	m.Update(tea.PasteMsg{Content: "Bearer fake-secret"})
	if p.editor.text != before || strings.Contains(m.View().Content, "fake-secret") {
		t.Fatal("unsafe material reached template")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 's')
	if p.page != "review" || tuiPress(m, tea.KeyEnter) != nil || m.starProfiles.pending != nil {
		t.Fatal("unarmed save")
	}
	tuiPress(m, tea.KeyRight)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	req := tuiRequest(t, w.peer, localipc.ProfileSave)
	params := req.Params.(localipc.ProfileSaveParams)
	if params.ExpectedRevision != "absent" || params.Scope != driver.GlobalScope || params.Profile.Binding.Effort != "low" || len(params.Profile.Fallbacks) != 1 {
		t.Fatal("wrong profile publication")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: "profile_conflict", Detail: "private-marker"})
	w.Update(<-done)
	if p.page != "form" || !p.form.conflict || p.form.base != "absent" || p.form.profile.Binding.Model != "two/b" ||
		strings.Contains(m.View().Content, "private-marker") {
		t.Fatal("conflict dropped draft or exposed detail")
	}
}

func TestStarProfileCopyRolesAndConflictAfterClosing(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	row, d, _ := starFixture(t, driver.ProjectScope, "original")
	p := m.newProfilePanel(false)
	p.scope, p.page, p.rows, p.detail = row.Scope, "detail", []localipc.ProfileSummary{row}, d
	tuiPress(m, 'c')
	if p.form.base != localipc.ProfileAbsent || p.form.profile.ProfileID == row.ProfileID {
		t.Fatal("copy would overwrite original")
	}
	p.form.profile.ProfileID = row.ProfileID
	if p.form.problem() == "" {
		t.Fatal("copy reused original ID")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'e')
	p.focus = slices.IndexFunc(p.form.rows(), func(row starFormRow) bool { return row.key == "role" })
	done := runConnectCmd(t, tuiPress(m, tea.KeySpace))
	view := connectFixtureView("editable", "c")
	view.Roles = []string{"reviewer"}
	if req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: view}); req.Params != (localipc.ConfigGetParams{Roles: true}) {
		t.Fatal("read unrelated configuration")
	}
	m.Update(<-done)
	tuiPress(m, tea.KeyEnd)
	tuiPress(m, tea.KeyEnter)
	if p.form.profile.Role != "reviewer" || d.Profile.Role == "reviewer" {
		t.Fatal("role selection not isolated")
	}
	tuiPress(m, 's')
	tuiPress(m, tea.KeyRight)
	done = runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	save := tuiRequest(t, w.peer, localipc.ProfileSave)
	tuiSend(t, w.peer, localipc.Error{RequestID: save.RequestID, Code: "run_unresolved"})
	m.Update(<-done)
	tuiPress(m, tea.KeyEscape)
	m.openStarProfiles()
	p = m.starProfiles.panel
	done = runConnectCmd(t, tuiPress(m, 'r'))
	raw, err := localipc.EncodeFrame(localipc.Error{RequestID: save.RequestID, Code: "profile_conflict"})
	if err != nil {
		t.Fatal(err)
	}
	connectReply(t, w, localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}})
	m.Update(<-done)
	if p.page != "form" || !p.form.conflict || p.form.profile.Role != "reviewer" || p.form.base != d.Revision {
		t.Fatal("lost draft or revision")
	}
	d.Profile.DisplayName = "concurrent edit"
	latest, err := d.Profile.Ref(d.Scope)
	if err != nil {
		t.Fatal(err)
	}
	d.Revision = latest.Revision
	done = runConnectCmd(t, tuiPress(m, 'r'))
	req := connectReply(t, w, localipc.ProfileGet, d)
	m.Update(<-done)
	if req.Params != (localipc.ProfileGetParams{Workspace: m.cfg.Workspace, Scope: d.Scope, ProfileID: row.ProfileID}) ||
		p.page != "compare" || p.form.base != row.Revision || p.form.profile.DisplayName != row.DisplayName {
		t.Fatal("compare automatically switched the original revision or changed the draft")
	}
	if cmd := tuiPress(m, 'b'); cmd != nil || p.page != "form" || p.form.base != latest.Revision || p.form.profile.Role != "reviewer" || m.starProfiles.pending != nil {
		t.Fatal("manual rebase did not preserve the draft or wrote automatically")
	}
}

func TestStarProfileArchiveRestoreDeleteAndLateReceipt(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	m.input.SetValue("keep draft")
	row, detail, _ := starFixture(t, driver.WorkspaceScope, "role")
	for _, method := range []string{localipc.ProfileArchive, localipc.ProfileSave, localipc.ProfileDelete} {
		p := m.newProfilePanel(false)
		p.scope, p.page, p.rows, p.detail = row.Scope, "detail", []localipc.ProfileSummary{row}, detail
		if method == localipc.ProfileDelete {
			tuiPress(m, 'd')
		} else {
			tuiPress(m, 'a')
		}
		if p.action != method || p.page != "review" || tuiPress(m, tea.KeyEnter) != nil {
			t.Fatalf("missing confirmation for %s", method)
		}
		tuiPress(m, tea.KeyRight)
		done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
		req := tuiRequest(t, w.peer, method)
		change := localipc.ProfileArchiveParams{Workspace: m.cfg.Workspace, Scope: row.Scope, ProfileID: row.ProfileID, ExpectedRevision: detail.Revision}
		receipt := localipc.ProfileWriteReceipt{Scope: row.Scope, ProfileID: row.ProfileID, Revision: localipc.ProfileAbsent}
		switch method {
		case localipc.ProfileArchive:
			if req.Params != change {
				t.Fatal("archive retargeted")
			}
			detail.Profile.State = agentprofile.Archived
		case localipc.ProfileSave:
			save := req.Params.(localipc.ProfileSaveParams)
			detail.Profile.State = agentprofile.Active
			if save.Scope != row.Scope || save.Workspace != m.cfg.Workspace || save.ExpectedRevision != change.ExpectedRevision || !reflect.DeepEqual(save.Profile, detail.Profile) {
				t.Fatal("restore did not retain original declaration")
			}
		case localipc.ProfileDelete:
			if req.Params != localipc.ProfileDeleteParams(change) {
				t.Fatal("delete retargeted")
			}
		}
		if method != localipc.ProfileDelete {
			ref, err := detail.Profile.Ref(row.Scope)
			if err != nil {
				t.Fatal(err)
			}
			row.Revision, row.State, detail.Revision = ref.Revision, detail.Profile.State, ref.Revision
			receipt.State, receipt.Revision = row.State, ref.Revision
		}
		result := localipc.Result{RequestID: req.RequestID, Value: localipc.ProfileWriteResult{ProfileWrite: receipt}}
		if method == localipc.ProfileArchive {
			tuiPress(m, tea.KeyEscape)
			if m.starProfiles.panel != nil || m.starProfiles.pending == nil {
				t.Fatal("closing released the write")
			}
			tuiSend(t, w.peer, result)
			m.Update(<-done)
			if m.starProfiles.panel != nil || m.starProfiles.pending == nil || m.openStarProfiles() != nil {
				t.Fatal("late result stole focus or released the write")
			}
			p = m.starProfiles.panel
			workspace := m.cfg.Workspace
			m.cfg.Workspace = workspace + "-other"
			if tuiPress(m, 'r') != nil || strings.Contains(m.View().Content, req.RequestID) {
				t.Fatal("new workspace exposed old receipt")
			}
			m.cfg.Workspace = workspace
			done = runConnectCmd(t, tuiPress(m, 'r'))
			query := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
			if query.Params != (localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: req.RequestID, Method: method}) {
				t.Fatal("verification changed the original query")
			}
			raw, err := localipc.EncodeFrame(result)
			if err != nil {
				t.Fatal(err)
			}
			tuiSend(t, w.peer, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{
				CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])},
			}})
		} else {
			tuiSend(t, w.peer, result)
		}
		m.Update(<-done)
		if p.page != "saved" || m.starProfiles.pending != nil || m.input.Value() != "keep draft" {
			t.Fatalf("bad outcome for %s: %s / %s", method, p.page, p.note)
		}
	}
}

func TestStarProfileUsageKeepsWorkspaceIdentity(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	w.Init()
	p := w.newProfilePanel(false)
	done := runConnectCmd(t, tuiPress(w.coreModel, 'u'))
	row := localipc.ProfileUsageSummary{ProfileUsageKey: localipc.ProfileUsageKey{Kind: agentprofile.Star, Scope: driver.GlobalScope, ProfileID: "same"}, Calls: 2, ReportedCalls: 1, TotalTokens: 8}
	connectReply(t, w, localipc.ProfileUsage, localipc.UsagePage{Usage: []localipc.ProfileUsageSummary{row}, Partial: true, NextAfterID: tuiTreeA})
	other := row
	other.Scope, other.WorkspaceKey = driver.ProjectScope, strings.Repeat("a", 64)
	req := connectReply(t, w, localipc.ProfileUsage, localipc.UsagePage{Usage: []localipc.ProfileUsageSummary{row, other}})
	w.Update(<-done)
	if req.Params.(localipc.ProfileUsageParams).AfterID != tuiTreeA || !p.usage.Partial || len(p.usage.Usage) != 2 ||
		p.usage.Usage[0].Calls != 4 || p.usage.Usage[0].TotalTokens != 16 {
		t.Fatalf("mixed scopes or missed partial page: %+v %s", p.usage, p.note)
	}
}
