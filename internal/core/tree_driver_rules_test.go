package core

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestDriverRuleDrawingSurvivesRuntimeChange(t *testing.T) {
	config := t.TempDir()
	writeSelectionConfig(t, config, `{"model":"p/art","provider":{"p":{"protocol":"openai-responses",
		"options":{"baseURL":"https://example.invalid"},"models":{"art":{"imageOutput":true}}}}}`)
	log := historyDiskLog(t, config)
	p := localipc.StartTurnParams{Workspace: t.TempDir(), Input: "hello", MediaOutput: true}
	hot := startTestCore(t, config, newTestListener(), log, memoryFactory)
	run := drawingTurn(t, hot, p, completed)
	want := drawingBinding{Allowed: true, Self: true, Active: true}
	if got := hot.trees[run.TreeID].state.rootEvidence().Drawing; got != want {
		t.Fatalf("initial drawing binding = %+v", got)
	}
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	cold := startTestCore(t, config, newTestListener(), log, memoryFactory)
	a := cold.drivers[driver.NativeID]
	a.drawing = false
	cold.drivers[a.id] = a
	requireStatus(t, cold, localipc.RunParams(run), completed)
	if got := cold.trees[run.TreeID].state.rootEvidence().Drawing; got != want {
		t.Fatalf("runtime change rewrote the committed binding: %+v", got)
	}
	fresh := drawingTurn(t, cold, p, completed)
	if got := cold.trees[fresh.TreeID].state.rootEvidence().Drawing; got != (drawingBinding{}) {
		t.Fatalf("disabled adapter granted drawing on a fresh turn: %+v", got)
	}
}

func TestDriverRuleOfficialDrawingRegistration(t *testing.T) {
	c, _ := mediaSelectionCore(t)
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Roles[providerconfig.RoleImage] = "r/vendor/draw"
	for _, id := range []string{codex.ID, claude.ID, v2ACPDriver} {
		selected := driver.Selection{Driver: id, Model: "work/chat", Permission: driver.MutatingEffects}
		binding := sessionBinding{Identity: strings.Repeat("a", 64), ConfigEffects: driver.AllEffects}
		root := rootChoice{snapshot: snapshot, adapter: c.drivers[id], binding: driverBinding{selection: selected}, evidence: binding}
		// Even a newly enabled live adapter cannot extend the published v2 set.
		root.adapter.drawing = true
		if err := c.bindDrawing(&root, rootCandidate{}, true, false); err != nil || !root.evidence.HostTools.GenerateImageRegistered {
			t.Fatalf("%s: missing live registration: %v", id, err)
		}
		root.adapter.drawing = false
		if err := root.evidence.validateAdmission(selected, true); (err == nil) != (id != v2ACPDriver) {
			t.Fatalf("%s: frozen drawing verdict = %v", id, err)
		}
		root.binding.selection.BackendRef = "01d68446-757b-454f-a46c-f820adc86493"
		if err := c.bindDrawing(&root, rootCandidate{prior: root.evidence}, true, false); err != driver.PermissionUnsupported {
			t.Fatalf("%s: resumed a registered tool after losing live support: %v", id, err)
		}
	}
}

func TestDriverRuleLiveSteering(t *testing.T) {
	for _, a := range builtinDriverAdapters() {
		if a.liveSteering != (a.id == driver.NativeID || a.id == codex.ID) {
			t.Fatalf("%s: unexpected live steering declaration", a.id)
		}
		start := startRecord{Selection: selectionRecord{Driver: a.id}, SteeredFrom: &steerSource{}}
		a.liveSteering = !a.liveSteering
		var r turn
		r.configureSteering(start, a)
		if (r.steerReady != nil) != a.liveSteering || !r.steered {
			t.Fatalf("%s: ignored the adapter or lost the queued continuation", a.id)
		}
	}
	for _, start := range []startRecord{
		{WorkflowAttempt: &workflowAttemptRecord{}}, {Media: &providerapi.MediaRef{}},
		{Attachments: make([]providerapi.MediaRef, 2)}, {CandidateCount: 2},
	} {
		var r turn
		r.configureSteering(start, driverAdapter{liveSteering: true})
		if r.steerReady != nil {
			t.Fatal("live steering bypassed a workflow, media or candidate restriction")
		}
	}
}

func TestDriverRuleOfficialRoute(t *testing.T) {
	f := newCodexInstall(t).scenario(t, "", "")
	c, _ := f.core(t, f.log, allowFixturePolicy)
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	first := rootChoice{snapshot: snapshot, budget: budgetRecord{Duration: time.Minute},
		spec: driver.TurnSpec{Workspace: f.work, WorkflowStar: true, Selection: driver.Selection{Driver: driver.NativeID, Model: "p/one"}}}
	second := first
	second.spec.Selection.Model = "p/two"
	roots := []rootChoice{first, second}
	p := localipc.StartTurnParams{Input: "select a model"}
	a := c.drivers[codex.ID]
	if a.route == nil || !a.routeInclusive || c.drivers[claude.ID].route == nil || c.drivers[claude.ID].routeInclusive ||
		c.drivers[v2ACPDriver].route != nil || c.drivers[v2Antigravity].route != nil {
		t.Fatal("unexpected official route registrations or token accounting")
	}
	calls := 0
	a.route = func(_ context.Context, _ agentenv.Launch, model, _, _ string, _ promptlang.Language, meter ...*driver.RouteUsage) (string, error) {
		calls++
		meter[0].Started, meter[0].ModelID = time.Now(), model
		return `{"model":"p/two"}`, nil
	}
	for i, inclusive := range []bool{false, true} {
		a.routeInclusive = inclusive
		c.drivers[a.id] = a
		var usage session.RoutingUsage
		chosen, err := c.routeStar(roots, p, nil, &usage)
		if err != nil || calls != i+1 || chosen.spec.Selection != second.spec.Selection || usage.Failed ||
			usage.ModelRef != snapshot.Main || usage.ModelID != "vendor/model" || usage.Inclusive != inclusive {
			t.Fatalf("route calls=%d, usage=%+v, err=%v", calls, usage, err)
		}
	}
	a.route = nil
	c.drivers[a.id] = a
	var usage session.RoutingUsage
	if _, err := c.routeStar(roots, p, nil, &usage); !errors.Is(err, errStarRoute) || calls != 2 || usage.CallID != "" {
		t.Fatalf("unregistered route dispatched or billed: %+v, %v", usage, err)
	}
}

func TestDriverRuleWorkflowStartRejection(t *testing.T) {
	for _, a := range builtinDriverAdapters() {
		for _, err := range []error{providerconfig.ConfigError, agentenv.ErrRuntimeDirectory, driver.OfficialPermissionUnavailable} {
			if a.workflowLaunchRejected(err) != (a.id == codex.ID || a.id == claude.ID) {
				t.Fatalf("%s: wrong workflow launch verdict for %v", a.id, err)
			}
		}
		a.launchRejection = nil
		if a.workflowLaunchRejected(providerconfig.ConfigError) {
			t.Fatalf("%s: treated an unclassified failure as unsent", a.id)
		}
	}
	a := driverAdapter{id: "fixture", launchRejection: launchFailureCode}
	if !a.workflowLaunchRejected(providerconfig.ConfigError) || a.workflowLaunchRejected(errors.New("transport lost")) {
		t.Fatal("ignored registered launch rejection classifier")
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, driver.HandoffUnconfirmed, localipc.CommandError(driver.HandoffUnconfirmed)} {
		if a.workflowLaunchRejected(errors.Join(providerconfig.ConfigError, cause)) {
			t.Fatalf("inconclusive delivery classified as unsent: %v", cause)
		}
	}
}

func TestV2RegistrationEvidence(t *testing.T) {
	for mask := 0; mask < 64; mask++ {
		host := driver.HostTools{TaskRegistered: mask&1 != 0, ListModelsRegistered: mask&2 != 0, GenerateImageRegistered: mask&4 != 0, RecallRegistered: mask&8 != 0, TaskBatchRegistered: mask&16 != 0}
		host.NotebookRegistered = mask&32 != 0
		if host.ListModelsRegistered && !host.TaskRegistered || host.TaskBatchRegistered && !host.ListModelsRegistered {
			if v2CodexRegistration(host, promptlang.EN) != "" {
				t.Errorf("unexpected registration for %+v", host)
			}
			continue
		}
		for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
			digest := codex.ToolsSHA256(host, lang)
			if host == (driver.HostTools{TaskRegistered: true, NotebookRegistered: true}) {
				if got := v2CodexStarRegistration(host, lang); got == digest || got != codex.ToolsSHA256For(host, true, lang) {
					t.Errorf("supervisor registration drift for %q", lang)
				}
			}
			if v2CodexRegistration(host, lang) != digest {
				t.Errorf("registration drift for %+v, %q: %s", host, lang, digest)
			}
		}
	}
}

func TestTaskBatchRegistrationProof(t *testing.T) {
	rule := publishedV2DriverRules[codex.ID]
	sel := driver.Selection{Driver: codex.ID, Permission: driver.AllEffects}
	legacy := sessionBinding{Identity: strings.Repeat("a", 64), HostTools: driver.HostTools{TaskRegistered: true, ListModelsRegistered: true}}
	current := legacy
	current.HostTools.TaskBatchRegistered = true
	h := handoffRecord{ConfirmationSHA256: strings.Repeat("b", 64)}
	if legacy.same(current) || legacy.registeredTools(sel).TaskBatchRegistered ||
		h.forBinding("", legacy).ConfirmationSHA256 == h.forBinding("", current).ConfirmationSHA256 {
		t.Fatal("lost the distinction between old and new session tools")
	}
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		for _, b := range []sessionBinding{legacy, current} {
			row := startRecord{Selection: selectionRecord(sel), InputVersion: inputVersion, Binding: b, PromptLanguage: lang}
			if b.HostTools.TaskBatchRegistered && rule.checkRegistration(row, rootBackend{}, false) == nil {
				t.Fatal("accepted new batch registration without initial proof")
			}
			for _, proof := range []sessionBinding{legacy, current} {
				digest := codex.ToolsSHA256(proof.HostTools, lang)
				row.CodexToolsSHA256 = digest
				want := b.same(proof)
				if (rule.checkRegistration(row, rootBackend{}, false) == nil) != want {
					t.Fatalf("initial %q registration did not match tools", lang)
				}
				row.CodexToolsSHA256 = ""
				row.PromptLanguage = promptlang.ZH
				if lang == promptlang.ZH {
					row.PromptLanguage = promptlang.EN
				}
				saved := rootBackend{toolsSHA256: digest, registrationLanguage: lang}
				if (rule.checkRegistration(row, saved, true) == nil) != want {
					t.Fatalf("resumed %q registration did not use original language and tools", lang)
				}
				row.PromptLanguage = lang
			}
		}
	}
}

func TestNotebookCodexOpenEvidence(t *testing.T) {
	rule := publishedV2DriverRules[codex.ID]
	host := driver.HostTools{TaskRegistered: true, NotebookRegistered: true}
	for _, star := range []bool{false, true} {
		row := startRecord{InputVersion: inputVersion, Selection: selectionRecord{Driver: codex.ID, Permission: driver.Task},
			PromptLanguage: promptlang.ZH, Binding: sessionBinding{Identity: strings.Repeat("a", 64), HostTools: host}}
		if star {
			row.WorkflowAttempt = &workflowAttemptRecord{}
			row.StrictAcceptance = new(false)
		}
		digest := codex.ToolsSHA256For(host, star, promptlang.ZH)
		for _, bad := range []string{"", codex.ToolsSHA256For(host, !star, promptlang.ZH), codex.ToolsSHA256For(host, star, promptlang.EN)} {
			row.CodexToolsSHA256 = bad
			if rule.checkRegistration(row, rootBackend{}, false) == nil {
				t.Fatal("missing or foreign Open proof")
			}
		}
		row.CodexToolsSHA256 = digest
		if rule.checkRegistration(row, rootBackend{}, false) != nil || rule.checkRegistration(row, rootBackend{}, true) == nil {
			t.Fatal("registration must be proven exactly at Open")
		}
		row.CodexToolsSHA256, row.PromptLanguage = "", promptlang.EN
		prior := rootBackend{toolsSHA256: digest, registrationLanguage: promptlang.ZH}
		if rule.checkRegistration(row, prior, true) != nil || rule.checkRegistration(row, rootBackend{}, true) == nil {
			t.Fatal("resume lost the initial language or upgraded an unproven thread")
		}
		row.Binding.HostTools.NotebookRegistered = false
		if rule.checkRegistration(row, prior, true) == nil || rule.checkRegistration(row, rootBackend{}, true) != nil {
			t.Fatal("retroactively changed the committed registration")
		}
	}
}

func TestRetainedSupervisorRegistration(t *testing.T) {
	host := driver.HostTools{TaskRegistered: true, NotebookRegistered: true}
	rule := publishedV2DriverRules[codex.ID]
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		row := startRecord{InputVersion: inputVersion, Selection: selectionRecord{Driver: codex.ID, Permission: driver.Task},
			PromptLanguage: lang, Binding: sessionBinding{Identity: strings.Repeat("a", 64), HostTools: host}, WorkflowAttempt: &workflowAttemptRecord{}}
		other := promptlang.ZH
		if lang == other {
			other = promptlang.EN
		}
		for _, retained := range []bool{true, false} {
			if !retained {
				row.StrictAcceptance = new(false)
			}
			want := v2CodexStarRegistrationFor(host, lang, retained)
			for _, proof := range []string{want, "", v2CodexStarRegistrationFor(host, lang, !retained),
				v2CodexStarRegistrationFor(host, other, retained), codex.ToolsSHA256(host, lang)} {
				row.CodexToolsSHA256, row.PromptLanguage = proof, lang
				if (rule.checkRegistration(row, rootBackend{}, false) == nil) != (proof == want) {
					t.Fatal("unexpected Open proof", lang, retained, proof)
				}
				row.CodexToolsSHA256, row.PromptLanguage = "", other
				if (rule.checkRegistration(row, rootBackend{registrationLanguage: lang, toolsSHA256: proof}, true) == nil) != (proof == want) {
					t.Fatal("unexpected continuation proof", lang, retained, proof)
				}
			}
		}
	}
}

func TestV2FrozenHostTools(t *testing.T) {
	for _, tc := range []struct {
		id         string
		task, root bool
		tools      driver.HostTools
		want       bool
	}{
		{driver.NativeID, true, true, driver.HostTools{RecallRegistered: true}, true},
		{driver.NativeID, false, true, driver.HostTools{NotebookRegistered: true}, true},
		{driver.NativeID, true, false, driver.HostTools{NotebookRegistered: true}, false},
		{codex.ID, false, true, driver.HostTools{NotebookRegistered: true}, true},
		{"claude", false, true, driver.HostTools{NotebookRegistered: true}, true},
		{v2ACPDriver, false, true, driver.HostTools{NotebookRegistered: true}, false},
		{v2Antigravity, false, true, driver.HostTools{NotebookRegistered: true}, false},
		{driver.NativeID, true, true, driver.HostTools{TaskRegistered: true}, false},
		{codex.ID, false, true, driver.HostTools{ListModelsRegistered: true}, false},
		{codex.ID, false, true, driver.HostTools{TaskRegistered: true}, false},
		{codex.ID, true, true, driver.HostTools{TaskRegistered: true, RecallRegistered: true}, true},
		{"claude", false, false, driver.HostTools{GenerateImageRegistered: true}, false},
		{v2ACPDriver, true, true, driver.HostTools{TaskRegistered: true, RecallRegistered: true}, false},
		{v2Antigravity, true, true, driver.HostTools{TaskRegistered: true}, false},
	} {
		selected := driver.Selection{Driver: tc.id}
		if tc.task {
			selected.Permission = driver.Task
		}
		binding := sessionBinding{Identity: strings.Repeat("a", 64), HostTools: tc.tools}
		if publishedV2DriverRules[tc.id].validHostTools(binding, selected, tc.root) != tc.want {
			t.Errorf("invalid registration verdict for %+v", tc)
		}
	}
}

func TestV2BoundHistoryWithoutRuntimeRegistry(t *testing.T) {
	f, hot, l, peer := newSharedHandoff(t)
	to, v := leaveSharedCodex(t, f, hot, l, peer)
	run := handoffStart(t, peer, "back", sharedConfirmation(to, v, "return"))
	handoffFinish(t, hot, l, run, completed)
	capture := func(c *Core) (localipc.RootViewResult, localipc.RootHistoryResult) {
		t.Helper()
		requireStatus(t, c, localipc.RunParams(run), completed)
		view, err := c.RootView(localipc.RootViewParams{TreeID: run.TreeID, Workspace: f.work})
		if err != nil {
			t.Fatal(err)
		}
		page, err := c.RootHistory(t.Context(), localipc.RootHistoryParams{TreeID: run.TreeID, Workspace: f.work, HeadSeq: view.RootView.HeadSeq, RunID: run.RunID})
		if err != nil || len(page.RootHistory.Records) == 0 {
			t.Fatalf("history: %+v %v", page, err)
		}
		return view, page
	}
	wantView, wantPage := capture(hot)
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	before, engines := len(f.trace(t)), f.engines.Load()
	cold, _, _ := f.open(t, f.log)
	clear(cold.drivers)
	view, page := capture(cold)
	if !reflect.DeepEqual(view, wantView) || !reflect.DeepEqual(page, wantPage) {
		t.Fatal("runtime registry changed the committed projection")
	}
	_, err := cold.StartTurn(localipc.StartTurnParams{Workspace: f.work, SessionID: &run.TreeID, Input: "continue"})
	requireCode(t, err, "unknown_driver")
	if cold.snapshot != nil || len(cold.workspaces) != 0 || len(f.trace(t)) != before || f.engines.Load() != engines || int64(len(readTree(t, f.log, run.TreeID))) != view.RootView.HeadSeq {
		t.Fatal("offline projection or rejected resume reached configuration, a backend or the journal writer")
	}
}

func TestV2ProgressAndInterruptionEvidence(t *testing.T) {
	native := publishedV2DriverRules[driver.NativeID]
	thread := publishedV2DriverRules[codex.ID]
	msg := driver.ResumePoint{LastMessageID: 2, NativeSHA256: strings.Repeat("b", 64)}
	prior := rootBackend{point: msg, toolsSHA256: strings.Repeat("a", 64)}
	turn := driver.ResumePoint{TurnID: "turn", ToolsSHA256: prior.toolsSHA256}
	if native.checkProgress(msg, prior, false) == nil || native.checkProgress(turn, prior, false) == nil ||
		thread.checkProgress(turn, prior, true) == nil || thread.checkProgress(msg, prior, false) == nil {
		t.Fatal("accepted stale or mismatched progress")
	}
	msg.LastMessageID++
	if native.checkProgress(msg, prior, false) != nil || thread.checkProgress(turn, prior, false) != nil {
		t.Fatal("valid progress rejected")
	}
	cost := providerapi.Usage{Cost: providerapi.Cost{Currency: "USD", Micros: 150}}
	claude := publishedV2DriverRules["claude"]
	if claude.checkFinishUsage(providerapi.Usage{}, false, true, &cost) != nil ||
		claude.checkFinishUsage(cost, true, true, &cost) == nil || claude.checkFinishUsage(cost, true, true, nil) == nil ||
		claude.checkFinishUsage(cost, false, false, &cost) == nil {
		t.Fatal("interruption duplicated a charge or used the wrong terminal state")
	}
}

func TestUnsupportedProgressRejectedBeforeBinding(t *testing.T) {
	for _, a := range builtinDriverAdapters() {
		if a.id == driver.NativeID || a.id == codex.ID {
			continue
		}
		b := driverBinding{bind: func(driverOpen) (driver.Driver, error) { t.Fatalf("%s factory reached", a.id); return nil, nil }}
		if _, err := a.bind(b, driverOpen{saved: &rootBackend{}, point: &driver.ResumePoint{}}); err != driver.HandoffResumeUnverified {
			t.Fatalf("%s: %v", a.id, err)
		}
	}
}
