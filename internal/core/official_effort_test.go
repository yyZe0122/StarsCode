package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const futureLevel = "Future.A_2-3"

func officialFixture(t *testing.T, product, exe string) (*Core, localipc.OfficialModelsDiscoverParams, localipc.OfficialModelsDiscoverReport, agentenv.Launch) {
	t.Helper()
	dir := configHome(t)
	if exe == "" {
		exe = filepath.Join(t.TempDir(), product+".exe")
	}
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"work/alpha","provider":{
		"work":{"driver":%q,"auth_mode":"local","executable":%q,"model_ids":["alpha","beta"],
			"model_efforts":{"alpha":%q},"supported_efforts":{"alpha":["low",%q]}},
		"other":{"driver":%q,"auth_mode":"local","executable":%q,"model_ids":["alpha"]},
		"test":{"options":{"baseURL":"https://fixture.invalid","apiKey":"hidden-fixture-value"}}},
		"mcp":{"enabled":true},"chat":{"task":{"max_depth":1,"max_tree_nodes":3},"compaction":{"enabled":false},"skills":{"enabled":false},"web":{"enabled":false}}}`,
		product, exe, futureLevel, futureLevel, product, exe))
	c := startTestCore(t, dir, newTestListener(), historyDiskLog(t, dir), memoryFactory)
	p := localipc.OfficialModelsDiscoverParams{Product: product, ProviderID: "work", ExpectedRevision: currentView(t, c).SavedRevision}
	const version = "1.2.3"
	id := agentenv.ProgramID(product, exe, version)
	report := localipc.OfficialModelsDiscoverReport{Product: product, ProviderID: "work", ExpectedRevision: p.ExpectedRevision,
		InstallationID: id, CheckedAt: providerCheckedAt(), State: "ok",
		Programs: []localipc.OfficialProgram{{Source: "configured", Executable: exe, State: "verified", ID: id, Version: version}},
		Models:   []localipc.OfficialModel{{ID: "alpha", Efforts: []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent", futureLevel}}}}
	launch := agentenv.Launch{Path: exe, LocalAuth: true, OfficialScope: strings.Repeat("a", 64), CodexVersion: version, ClaudeVersion: version}
	// Replace only the verified login lookup. Tests never consult the user's
	// login or run a real CLI, even for the prospective snapshot.
	adapter := c.drivers[product]
	adapter.prepare = func(_ *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
		provider, model, _ := driver.SplitModelRef(selected.Model)
		selected.Provider = provider
		inst, err := snapshot.OfficialInstance(selected.Driver, provider)
		return driverBinding{selection: selected, modelID: model, scope: officialScope(launch.OfficialScope),
			address: inst.AuthMode(), permissionMode: inst.PermissionMode(), effort: inst.ModelEffort(model)}, err
	}
	c.drivers[product] = adapter
	return c, p, report, launch
}

func TestOfficialEffortAdmissionAndFreeze(t *testing.T) {
	for _, product := range []string{"codex", "claude"} {
		t.Run(product, func(t *testing.T) {
			c, p, report, launch := officialFixture(t, product, "")
			work := t.TempDir()
			snapshot, err := c.loadSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			admit := func(model string, level *string, want bool) rootChoice {
				t.Helper()
				choice, err := c.admitRoot(snapshot, localipc.StartTurnParams{Model: &model, Driver: &product, Effort: level, Input: "fixture"}, work, rootCandidate{}, false)
				if (err == nil) != want {
					t.Fatalf("admit %s, %v: %v", model, level, err)
				}
				if !want {
					requireCode(t, err, "invalid_selection")
				}
				return choice
			}
			catalog := func(want []string) {
				t.Helper()
				page, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved"})
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range page.Catalog.Items {
					if row.Model == "work/alpha" {
						if !slices.Equal(row.Efforts, want) {
							t.Fatalf("catalog: %v", row.Efforts)
						}
						return
					}
				}
				t.Fatal("missing model")
			}
			const ref = "work/alpha"
			sel := driver.Selection{Driver: product, Model: ref, Provider: "work"}
			admit(ref, nil, false)
			admit(ref, new(futureLevel), false)
			admit(ref, new("medium"), false)
			admit(ref, new("low"), true)
			catalog([]string{"low"})
			if c.checkTaskTarget(snapshot, sel, new(futureLevel)) == nil {
				t.Fatal("saved declaration authorized itself")
			}
			i := mustBeginInspection(t, c, t.Context(), "work", 0)
			defer i.end()
			if _, err := i.discoveryInstance(p); err != nil {
				t.Fatal(err)
			}
			publish := func() {
				t.Helper()
				if err := i.finishOfficialModels(p, report, &officialModelReport{scope: launch.OfficialScope, account: agentenv.Account{Owner: [32]byte{1}}}); err != nil {
					t.Fatal(err)
				}
			}
			report.Models = append(report.Models, localipc.OfficialModel{ID: "live-only", Efforts: []string{"Fresh_v1"}})
			publish()
			catalog([]string{"low", futureLevel})
			admit(ref, nil, true)
			admit("work/live-only", new("Fresh_v1"), true)
			for _, level := range report.Models[0].Efforts {
				choice := admit(ref, &level, true)
				if choice.spec.Effort == nil || *choice.spec.Effort != level || choice.evidence.TurnEffort != level || !choice.evidence.ExplicitEffort ||
					!choice.binding.effortPermit.Allows(launch, product, "alpha", level) {
					t.Fatalf("lost exact override %q", level)
				}
			}
			admit("other/alpha", new(futureLevel), false)
			admit("work/beta", new(futureLevel), false)
			admit(ref, new(strings.ToLower(futureLevel)), false)
			if c.checkTaskTarget(snapshot, sel, new(futureLevel)) != nil || c.checkTaskTarget(snapshot, sel, new("medium")) == nil {
				t.Fatal("task catalog changed scope")
			}
			choice := admit(ref, new(futureLevel), true)
			buf, err := json.Marshal(choice.evidence)
			if err != nil {
				t.Fatal(err)
			}
			var frozen sessionBinding
			if json.Unmarshal(buf, &frozen) != nil || frozen.validateAdmission(choice.binding.selection, true) != nil || !frozen.same(choice.evidence) {
				t.Fatal("cold replay lost effort")
			}
			permit := choice.binding.effortPermit
			var plan handoffRecord
			confirmed := plan.forBinding(choice.binding.scope, frozen)
			for _, other := range []rootChoice{admit(ref, nil, true), admit(ref, new("low"), true), admit("work/beta", nil, true)} {
				if plan.forBinding(other.binding.scope, other.evidence).ConfirmationSHA256 == confirmed.ConfirmationSHA256 {
					t.Fatal("reused handoff confirmation")
				}
			}
			publish()
			if !permit.Allows(launch, product, "alpha", futureLevel) {
				t.Fatal("unchanged refresh invalidated queued selection")
			}
			for _, change := range []func(*agentenv.Launch){
				func(l *agentenv.Launch) { l.Path += ".changed" }, func(l *agentenv.Launch) { l.OfficialScope += "0" },
				func(l *agentenv.Launch) { l.LocalAuth = false }, func(l *agentenv.Launch) { l.CodexVersion = "2.0.0"; l.ClaudeVersion = "2.0.0" },
			} {
				other := launch
				change(&other)
				if permit.Allows(other, product, "alpha", futureLevel) {
					t.Fatal("accepted a different launch")
				}
				if other.LocalAuth {
					admit(ref, nil, false)
					publish()
					permit = admit(ref, nil, true).binding.effortPermit
				}
			}
			report.Models[0].Efforts = []string{"medium"}
			if !permit.Allows(launch, product, "alpha", futureLevel) {
				t.Fatal("receipt mutated authorization")
			}
			publish()
			if permit.Allows(launch, product, "alpha", futureLevel) {
				t.Fatal("queued turn reused withdrawn evidence")
			}
			admit(ref, nil, false)
			report.Models[0].Efforts = []string{futureLevel}
			publish()
			if permit.Allows(launch, product, "alpha", futureLevel) {
				t.Fatal("revived a stale permit")
			}
			permit = admit(ref, nil, true).binding.effortPermit
			if permit.Current(agentenv.Account{Owner: [32]byte{2}}) {
				t.Fatal("accepted account switch")
			}
			admit(ref, nil, false)
			publish()
			permit = admit(ref, nil, true).binding.effortPermit
			r := c.officialModels[p.ProviderID]
			if left := time.Until(r.expires); left > 5*time.Minute || left < 4*time.Minute {
				t.Fatalf("expiry %v", left)
			}
			r.expires = time.Now()
			if permit.Allows(launch, product, "alpha", futureLevel) {
				t.Fatal("accepted expired permit")
			}
			admit(ref, nil, false)
			admit(ref, new("low"), true)
			for _, state := range []string{"empty", "failed", "signed_out"} {
				publish()
				negative := report
				negative.State, negative.Models = state, []localipc.OfficialModel{}
				if err := i.finishOfficialModels(p, negative, &officialModelReport{}); err != nil {
					t.Fatal(err)
				}
				admit(ref, nil, false)
			}
		})
	}
}

func TestOfficialEffortLoginAliases(t *testing.T) {
	c, p, report, launch := officialFixture(t, "codex", "")
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	bind := func(t *testing.T, id, level string, want bool) *agentenv.EffortPermit {
		t.Helper()
		b := driverBinding{selection: driver.Selection{Provider: id, Driver: p.Product, Model: id + "/alpha"},
			modelID: "alpha", scope: officialScope(launch.OfficialScope), address: "local"}
		if err := c.bindOfficialEffort(snapshot, &b, &level, true); (err == nil) != want {
			t.Fatalf("%s/%s admission = %v, want allowed=%v", id, level, err, want)
		}
		return b.effortPermit
	}
	first := agentenv.Account{State: "ok", Owner: [32]byte{1}, AuthType: "chatgpt", Plan: "plus"}
	second := agentenv.Account{State: "ok", Owner: [32]byte{2}}
	publish := func(id, scope, state string, account agentenv.Account) {
		r := report
		r.ProviderID, r.State = id, state
		if state != "ok" {
			r.Models = []localipc.OfficialModel{}
		}
		c.configMu.Lock()
		defer c.configMu.Unlock()
		c.publishModelReportLocked(r, &officialModelReport{scope: scope, account: account})
	}
	for _, tc := range []struct {
		name, state string
		account     agentenv.Account
	}{
		{"first model list", "ok", second},
		{"expired alias", "ok", second},
		{"empty list", "empty", second},
		{"failed after account read", "failed", second},
		{"signed out", "signed_out", agentenv.Account{}},
		{"account changed during discovery", "failed", agentenv.Account{State: "changed"}},
		{"account sign out", "", agentenv.Account{State: "signed_out"}},
		{"account method", "", agentenv.Account{State: "ok", AuthType: "apiKey"}},
		{"account plan", "", agentenv.Account{State: "ok", Plan: "pro"}},
		{"quota owner", "", agentenv.Account{Owner: second.Owner}},
		{"quota interrupted by account change", "", agentenv.Account{State: "changed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clear(c.officialModels)
			publish("work", launch.OfficialScope, "ok", first)
			queued := bind(t, "work", futureLevel, true)
			bind(t, "other", futureLevel, false)
			if tc.name == "expired alias" {
				publish("other", launch.OfficialScope, "ok", first)
				c.officialModels["other"].expires = time.Now()
			}
			if tc.state == "" {
				// Account and quota inspections have only the verified login
				// and a partial observation. They cannot publish model levels.
				c.configMu.Lock()
				c.observeModelAccountLocked(p.Product, p.ExpectedRevision, launch.OfficialScope, tc.account)
				c.configMu.Unlock()
			} else {
				publish("other", launch.OfficialScope, tc.state, tc.account)
			}
			if queued.Allows(launch, p.Product, "alpha", futureLevel) {
				t.Error("queued selection retained a different login's evidence")
			}
			bind(t, "work", futureLevel, false)
			bind(t, "work", "low", true)
			bind(t, "other", futureLevel, tc.state == "ok")
			publish("work", launch.OfficialScope, "ok", first)
			if queued.Current(agentenv.Account{}) {
				t.Fatal("switching back revived a queued selection")
			}
		})
	}
	publish("work", launch.OfficialScope, "ok", first)
	queued := bind(t, "work", futureLevel, true)
	publish("other", launch.OfficialScope, "ok", first)
	c.configMu.Lock()
	c.observeModelAccountLocked(p.Product, "other-revision", launch.OfficialScope, second)
	c.observeModelAccountLocked("claude", p.ExpectedRevision, launch.OfficialScope, second)
	c.observeModelAccountLocked(p.Product, p.ExpectedRevision, "", second)
	c.configMu.Unlock()
	publish("other", strings.Repeat("b", 64), "signed_out", agentenv.Account{})
	if !queued.Allows(launch, p.Product, "alpha", futureLevel) {
		t.Fatal("same owner or unrelated login withdrew a queued selection")
	}
}

func TestOfficialEffortProfileAndWorkflow(t *testing.T) {
	work := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	exe, _ := newInspectionDecoy(t)
	c, p, report, launch := officialFixture(t, "claude", exe)
	profile := treeProfileTemplate(agentprofile.Planet, "fixture")
	profile.Binding = agentprofile.Binding{Driver: p.Product, Model: "work/alpha", Effort: "ultra"}
	ref := writeRootProfile(t, c.configDir, profile)
	parent := childParent{adapter: c.drivers[driver.NativeID], workspace: work, limits: treeLimits{MaxDepth: 1, MaxTreeNodes: 3},
		selection: driver.Selection{Driver: driver.NativeID, Model: "test/m", Role: driver.RoleGeneral, Mode: driver.Agent, Permission: driver.AllEffects}}
	check := func(allowed bool) {
		t.Helper()
		out, err := c.ProfilePreflight(t.Context(), localipc.ProfilePreflightParams{Workspace: work, Ref: ref})
		if err != nil || out.Basis != "prospective" || (out.State == "conditional" && out.Reason == "parent_required") != allowed ||
			!allowed && out.Reason != "invalid_selection" {
			t.Fatalf("preflight: %+v, %v", out, err)
		}
		snapshot, _, err := c.preflightInputs()
		if err != nil {
			t.Fatal(err)
		}
		parent.selection.PermissionRules = snapshot.PermissionRules.Summary()
		for _, workflow := range []bool{false, true} {
			parent.workflow = workflow
			child, err := c.prepareChild(snapshot, parent, NodeSpec{ProfileRef: &ref}, taskNode{}, "", &profile)
			if !allowed {
				if err != driver.InvalidSelection {
					t.Fatalf("unverified role, workflow %v: %v", workflow, err)
				}
				continue
			}
			if err != nil || child.evidence.Candidate == nil || child.evidence.Candidate.selected().Effort != "ultra" ||
				!child.binding.effortPermit.Allows(launch, p.Product, "alpha", "ultra") {
				t.Fatalf("child, workflow %v: %v", workflow, err)
			}
		}
	}
	check(false)
	i := mustBeginInspection(t, c, t.Context(), "work", 0)
	defer i.end()
	if _, err := i.discoveryInstance(p); err != nil {
		t.Fatal(err)
	}
	if err := i.finishOfficialModels(p, report, &officialModelReport{scope: launch.OfficialScope}); err != nil {
		t.Fatal(err)
	}
	check(true)
	c.officialModels["work"].expires = time.Now()
	check(false)
}

func TestOfficialEffortPublicationBoundary(t *testing.T) {
	c, p, report, launch := officialFixture(t, "codex", "")
	original, err := os.ReadFile(filepath.Join(c.configDir, providerconfig.Filename))
	if err != nil {
		t.Fatal(err)
	}
	i := mustBeginInspection(t, c, t.Context(), "work", 0)
	defer i.end()
	if _, err := i.discoveryInstance(p); err != nil {
		t.Fatal(err)
	}
	source := func() *officialModelReport { return &officialModelReport{scope: launch.OfficialScope} }
	for _, value := range []string{"hidden-fixture-value", "sk-abcdefghijk", "--flag"} {
		bad := report
		bad.Models = []localipc.OfficialModel{{ID: "alpha", Efforts: []string{value}}}
		requireCode(t, i.finishOfficialModels(p, bad, source()), "response_invalid")
	}
	big := report
	big.Models = nil
	var levels []string
	for n := range 32 {
		levels = append(levels, fmt.Sprintf("%064d", n))
	}
	for n := range 500 {
		big.Models = append(big.Models, localipc.OfficialModel{ID: fmt.Sprintf("m%d", n), Efforts: levels})
	}
	requireCode(t, i.finishOfficialModels(p, big, source()), "response_too_large")
	preview := report
	preview.ProviderID, preview.ExpectedRevision = "", ""
	if err := i.finishOfficialModels(localipc.OfficialModelsDiscoverParams{Product: p.Product}, preview, source()); err != nil {
		t.Fatal(err)
	}
	if len(c.officialModels) != 0 {
		t.Fatal("invalid or preview report published")
	}
	if err := i.finishOfficialModels(p, report, source()); err != nil {
		t.Fatal(err)
	}
	before := c.officialModels["work"]
	for _, level := range []string{"low", futureLevel} {
		_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: currentView(t, c).SavedRevision, Ops: []providerconfig.Operation{{
			Op: "put_provider", ProviderID: "work", Fields: providerconfig.Fields{"model_efforts": map[string]string{"alpha": level}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if before == nil || len(c.officialModels) != 0 {
		t.Fatal("configuration change retained evidence")
	}
	writeSelectionConfig(t, c.configDir, string(original))
	if currentView(t, c).SavedRevision != p.ExpectedRevision {
		t.Fatal("fixture did not restore the exact revision")
	}
	requireCode(t, i.finishOfficialModels(p, report, source()), "config_conflict")
	if _, err := i.discoveryInstance(p); err != nil {
		t.Fatal(err)
	}
	if err := i.finishOfficialModels(p, report, source()); err != nil {
		t.Fatal(err)
	}
	writeSelectionConfig(t, c.configDir, string(original)+"\n")
	if currentView(t, c).SavedRevision == p.ExpectedRevision {
		t.Fatal("missed external change")
	}
	writeSelectionConfig(t, c.configDir, string(original))
	requireCode(t, i.finishOfficialModels(p, report, source()), "config_conflict")
	if len(c.officialModels) != 0 {
		t.Fatal("A-B-A revived a late receipt")
	}
	writeSelectionConfig(t, c.configDir, strings.ReplaceAll(string(original), futureLevel, "hidden-fixture-value"))
	view, err := c.ConfigGet(localipc.ConfigGetParams{ProviderID: "work"})
	requireCode(t, err, "config_invalid")
	if view.Config.Provider != nil {
		t.Fatal("configuration returned a credential as an effort")
	}
}
