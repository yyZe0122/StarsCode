package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func configWire(t *testing.T) *tuiSelectionWire {
	t.Helper()
	w := tuiOpenSelectionWire(t, CoreTarget{}, t.TempDir(), true, localipc.GroupProfiles)
	w.cfg.Workspace = t.TempDir()
	w.Init()
	return w
}

func configModel(ref string) localipc.CatalogItem {
	id, _, _ := driver.SplitModelRef(ref)
	yes := localipc.Capability{State: "allowed", Reason: "supported"}
	return localipc.CatalogItem{ProviderID: id, Driver: driver.NativeID, Model: ref, Enabled: true, Efforts: []string{"high"},
		Capabilities: localipc.CatalogCapabilities{Root: yes, Plan: yes, Child: yes, HostTasks: yes, Handoff: yes}}
}

func configCatalog(t *testing.T, w *tuiSelectionWire, view string, items ...localipc.CatalogItem) {
	t.Helper()
	page := localipc.CatalogPage{View: view, Basis: view, Main: items[0].Model, Items: items}
	req := connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: page})
	if req.Params != (localipc.ConfigCatalogParams{View: view}) {
		t.Fatalf("wrong catalog request: %+v", req.Params)
	}
}

func configOption(t *testing.T, m *coreModel, prefix string) tea.Cmd {
	t.Helper()
	o := m.modelPicker.options
	i := slices.IndexFunc(o.rows, func(row coreModelOption) bool { return strings.HasPrefix(row.label, prefix) })
	if i < 0 {
		t.Fatalf("missing %q in %s", prefix, m.modelOptionText())
	}
	o.focus = i
	return tuiPress(m, tea.KeyEnter)
}

func TestWorkbenchConfigTurnOptionsAndHandoff(t *testing.T) {
	root := tuiHandoffRoot()
	root.EffortLocked = new(false)
	w := openTUIHandoffWire(t, root, localipc.GroupProfiles)
	m := w.coreModel
	main, child := configModel("alpha/shared"), configModel("beta/shared")
	const input, prompt = "continue", "本轮\nonly"
	tuiStageHandoff(t, m, main.Driver, main.Model, input)
	tuiSelectionCtrl(m, 'l')
	tuiPress(m, tea.KeyF10)
	configOption(t, m, "临时系统提示")
	m.Update(tea.PasteMsg{Content: prompt})
	tuiPress(m, tea.KeyEnter)
	for _, choice := range []struct{ menu, value string }{{"本轮强度", "high"}, {"本轮子任务模型", child.Model}} {
		m.openModelOptions()
		done := runConnectCmd(t, configOption(t, m, choice.menu))
		configCatalog(t, w.tuiSelectionWire, "running", main, child)
		m.Update(<-done)
		configOption(t, m, choice.value)
	}
	staged := m.selections[root.TreeID]
	if m.hasPanel() || m.input.Value() != input || w.starts.Load() != 0 || staged.systemPrompt == nil || *staged.systemPrompt != prompt ||
		staged.child == nil || *staged.child != modelRef(child) || staged.effort == nil || staged.effort.level != "high" {
		t.Fatal("staging turn choices lost a field, changed the message or submitted work")
	}
	review := func(cmd tea.Cmd, digit string) tea.Cmd {
		t.Helper()
		done := runConnectCmd(t, cmd)
		cfg := localipc.ConfigGetResult{Config: connectFixtureView("editable", digit)}
		connectReply(t, w.tuiSelectionWire, localipc.ConfigGet, cfg)
		configCatalog(t, w.tuiSelectionWire, "running", main, child)
		connectReply(t, w.tuiSelectionWire, localipc.ConfigGet, cfg)
		_, next := m.Update(<-done)
		return next
	}
	review(tuiPress(m, tea.KeyEnter), "a")
	t.Run("narrow", func(t *testing.T) { workbenchNarrow(t, m) })
	if review(workbenchConfirm(t, m), "b") != nil || m.handoff != nil || w.starts.Load() != 0 || m.modelPicker.options.note == "" {
		t.Fatal("changed revision reused the previous confirmation")
	}
	tuiPress(m, tea.KeyEscape)
	if m.input.Value() != input || m.selections[root.TreeID] != staged {
		t.Fatal("cancel lost the pending turn")
	}
	review(tuiPress(m, tea.KeyEnter), "b")
	prepare := review(workbenchConfirm(t, m), "b")
	want := localipc.PrepareHandoffParams{Workspace: m.cfg.Workspace, TreeID: root.TreeID, Driver: main.Driver, Model: main.Model,
		Effort: new("high"), SystemPrompt: new(prompt), SubagentModel: new(child.Model)}
	preview := tuiHandoffResult(root, main.Driver, main.Model, "handoff text")
	m.Update(w.handoffReply(t, prepare, localipc.PrepareHandoff, want, localipc.Result{Value: preview}))
	if w.starts.Load() != 0 || m.handoff == nil || m.handoff.prepared == nil {
		t.Fatal("turn review bypassed handoff confirmation")
	}
	write := tuiConfirmHandoff(m)
	req := w.startRequest(t, localipc.StartTurnParams{Input: input, SessionID: &root.TreeID, Driver: &want.Driver, Model: &want.Model,
		Effort: want.Effort, SystemPrompt: want.SystemPrompt, SubagentModel: want.SubagentModel,
		Handoff: &localipc.HandoffConfirmation{Confirmed: true, BaseSeq: preview.BaseSeq, Body: preview.Body, ConfirmationSHA256: preview.ConfirmationSHA256}})
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.StartTurnResult{TreeID: root.TreeID, RunID: tuiChild}})
	load := tuiStep(t, m, write)
	nextRoot := tuiBoundRoot(tuiRoot(root.TreeID, tuiChild, "completed", "", 4, 6), main.Driver, main.Model)
	tuiReplyRoot(t, m, w.peer, load, nextRoot)
	tuiSubscribe(t, w.peer, root.TreeID, 6, 6)
	m.input.SetValue("next")
	write = tuiPress(m, tea.KeyEnter)
	req = w.startRequest(t, localipc.StartTurnParams{Input: "next", SessionID: &root.TreeID})
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunBusy})
	tuiStep(t, m, write)
}

func TestWorkbenchConfigTemporaryPrompt(t *testing.T) {
	w := configWire(t)
	m := w.coreModel
	m.input.SetValue("keep me")
	m.openModelOptions()
	configOption(t, m, "临时系统提示")
	m.Update(tea.PasteMsg{Content: "token=synthetic"})
	o := m.modelPicker.options
	if o.note == "" || o.editor.text != "" || strings.Contains(m.View().Content, "synthetic") {
		t.Fatal("sensitive text was accepted or exposed")
	}
	tuiPress(m, tea.KeyEnter)
	if p := m.modelTurnParams("keep me", m.selections[""]); p.SystemPrompt == nil || *p.SystemPrompt != "" {
		t.Fatal("explicit empty override was treated as inheritance")
	}
	m.openModelOptions()
	configOption(t, m, "撤销临时提示")
	if m.selections[""].systemPrompt != nil || m.input.Value() != "keep me" || w.starts.Load() != 0 {
		t.Fatal("restoring inheritance changed the draft or submitted a turn")
	}
}

func TestWorkbenchConfigIndependentDefaults(t *testing.T) {
	for _, tc := range []struct{ label, slot string }{
		{"主模型", "main"}, {"子任务", "subagent"}, {"网页", "web"}, {"压缩", "compact"}, {"绘图", "image"},
	} {
		t.Run(tc.slot, func(t *testing.T) {
			w := configWire(t)
			m := w.coreModel
			v := connectFixtureView("editable", "a")
			v.Main = "old/main"
			v.Models = map[string]string{"subagent": "old/task", "web": "old/web", "compact": "old/compact", "image": "old/image"}
			m.openModelOptions()
			done := runConnectCmd(t, configOption(t, m, "全局默认分配"))
			connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
			configCatalog(t, w, "saved", configModel(v.Main), configModel("new/model"))
			connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
			m.Update(<-done)
			configOption(t, m, tc.label)
			clear := strings.Contains(m.modelOptionText(), "清空此用途")
			if clear != (tc.slot != "main") {
				t.Fatal("wrong availability of clearing a default")
			}
			if tc.slot == "image" {
				v.Provider = &providerconfig.ProviderView{ID: "new", Enabled: true, Protocol: providerconfig.ProtocolOpenAIResponses, Options: &providerconfig.OptionsView{}}
				for _, enabled := range []bool{false, true} {
					done = runConnectCmd(t, configOption(t, m, "new/model"))
					v.Model = &providerconfig.Model{ImageOutput: enabled}
					req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
					m.Update(<-done)
					if req.Params != (localipc.ConfigGetParams{ProviderID: "new", ModelKey: "model"}) || (m.connect.panel != nil) != enabled {
						t.Fatal("drawing did not verify image output on the selected model")
					}
				}
			} else {
				configOption(t, m, "new/model")
			}
			configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "set_binding", Slot: tc.slot, Ref: new("new/model")})
		})
	}
}

func TestWorkbenchConfigPresetsAndProjectDefaults(t *testing.T) {
	w := configWire(t)
	m := w.coreModel
	project := m.cfg.Workspace
	main, child := configModel("alpha/shared"), configModel("beta/shared")
	m.input.SetValue("unsent draft")
	m.saveSelection("", coreTurnSelection{model: modelRef(main).target(), effort: &coreTurnEffort{modelRef(main), "high"}, child: new(modelRef(child)),
		mode: new(driver.Plan), systemPrompt: new("temporary only")})
	resolve := func(cmd tea.Cmd, models ...localipc.CatalogItem) {
		t.Helper()
		done := runConnectCmd(t, cmd)
		connectReply(t, w, localipc.ListWorkspaces, localipc.ListWorkspacesResult{})
		if len(models) != 0 {
			configCatalog(t, w, "running", models...)
		}
		m.Update(<-done)
	}
	m.openModelOptions()
	resolve(configOption(t, m, "常用组合"))
	configOption(t, m, "用本轮选择新建")
	m.Update(tea.PasteMsg{Content: "review"})
	tuiPress(m, tea.KeyEnter)
	resolve(workbenchConfirm(t, m), main, child)
	resolve(configOption(t, m, "常用组合"))
	configOption(t, m, "review")
	configOption(t, m, "设为项目默认")
	resolve(workbenchConfirm(t, m), main, child)
	raw, err := os.ReadFile(m.modelPreferencePath())
	if err != nil || strings.Contains(string(raw), "temporary only") || strings.Contains(string(raw), "unsent draft") || strings.Contains(string(raw), "\"plan\"") {
		t.Fatal("draft text, prompt or mode persisted with the preset", err)
	}
	prefs, problem := m.modelPreferences()
	item := coreModelPreset{Name: "review", Main: new(modelRef(main)), Effort: "high", Child: new(modelRef(child))}
	if problem != "" || !reflect.DeepEqual(prefs.Presets, []coreModelPreset{item}) || prefs.Defaults[modelPathKey(project)] != item.Name {
		t.Fatal("stored preset or default lost an explicit choice", problem)
	}
	m.closePanel()
	// A child loses its eligibility between review and application.
	old := coreTurnSelection{model: modelRef(child).target(), systemPrompt: new("leave this alone")}
	m.saveSelection("", old)
	m.openModelOptions()
	resolve(configOption(t, m, "常用组合"))
	configOption(t, m, "[项目默认] review")
	configOption(t, m, "核对并套用")
	blocked := child
	blocked.Capabilities.Child.State = "blocked"
	resolve(workbenchConfirm(t, m), main, blocked)
	if m.modelPicker.options.note == "" || m.selections[""] != old || m.input.Value() != "unsent draft" {
		t.Fatal("invalid preset partially replaced the draft")
	}
	m.closePanel()
	m.switchWorkspace(t.TempDir(), CoreTarget{})
	resolve(m.prefillModelDefault())
	if m.selections[""] != (coreTurnSelection{}) {
		t.Fatal("another project inherited the default")
	}
	tree := localipc.WorkspaceSummary{Workspace: filepath.Join(t.TempDir(), "root-"+tuiChild), UpdatedAt: tuiTurnTime,
		WorkspaceKey: tuiTreeB + tuiTreeB, WorkspaceProject: localipc.WorkspaceProject{
			ProjectID: tuiTreeA + tuiTreeA, ProjectRoot: project, WorktreeID: tuiChild, WorktreeState: "active",
			Branch: "starscode/side", BaseRef: "refs/heads/main", BaseOID: strings.Repeat("a", 40),
		}}
	if err := os.Mkdir(tree.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	m.switchWorkspace(tree.Workspace, CoreTarget{})
	done := runConnectCmd(t, m.prefillModelDefault())
	connectReply(t, w, localipc.ListWorkspaces, localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{tree}})
	configCatalog(t, w, "running", main, child)
	m.Update(<-done)
	if s := m.selections[""]; s.model == nil || s.model.ref != main.Model || s.child == nil || *s.child != modelRef(child) ||
		s.effort == nil || s.effort.level != "high" || s.mode != nil || s.systemPrompt != nil {
		t.Fatal("new worktree did not inherit just the project selection")
	}
	m.switchWorkspace(project, CoreTarget{})
	if m.prefillModelDefault() != nil || m.selections[""] != old || m.input.Value() != "unsent draft" || w.starts.Load() != 0 {
		t.Fatal("project default replaced an existing draft or started a turn")
	}
}

func TestWorkbenchConfigFavoritesAndRecents(t *testing.T) {
	w := configWire(t)
	m := w.coreModel
	a, b, c := configModel("alpha/shared"), configModel("beta/shared"), configModel("restricted/shared")
	c.Capabilities.Root.State = "blocked"
	refs := []coreModelRef{modelRef(a), modelRef(b), modelRef(c), {Driver: "codex", Model: a.Model}}
	if problem := m.writeModelPreferences(coreModelPreferences{Favorites: refs, Recent: refs}); problem != "" {
		t.Fatal(problem)
	}
	m.rememberModel(modelRef(b))
	m.openModelOptions()
	for _, recent := range []bool{false, true} {
		done := runConnectCmd(t, m.openModelHistory(recent))
		configCatalog(t, w, "running", a, b, c)
		m.Update(<-done)
		rows := m.modelPicker.options.rows
		first, second, n := a.Model, b.Model, 2
		if recent {
			first, second = second, first
			n++ // The final action saves the current list.
		}
		if len(rows) != n || rows[0].label != first+" · native" || rows[1].label != second+" · native" {
			t.Fatalf("wrong full references or order: %s", m.modelOptionText())
		}
	}
	done := runConnectCmd(t, configOption(t, m, b.Model))
	b.Enabled = false
	configCatalog(t, w, "running", a, b, c)
	m.Update(<-done)
	if m.selections[""].model != nil || m.modelPicker.options.note == "" {
		t.Fatal("revoked model was staged from recent history")
	}
}
