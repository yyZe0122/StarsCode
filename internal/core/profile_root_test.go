package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func writeRootProfile(t *testing.T, config string, p agentprofile.ProfileV1) driver.ProfileRef {
	t.Helper()
	ref, err := p.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, config, "profiles/profile-"+p.ProfileID+".json", string(raw))
	return ref
}

type profileRootEngine struct {
	*testEngine
	calls chan<- agent.RunOptions
}

// Hold the Native turn until the test has made its edits, then acknowledge
// the exact bundle passed through Open or Resume.
func (e profileRootEngine) Run(ctx context.Context, _, _ string, opts agent.RunOptions) (string, error) {
	select {
	case e.calls <- opts:
		return "", opts.RulesApplied(opts.Rules.SHA256())
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

func TestProfileRootFrozenContinuation(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	configure := func(main string, enabled bool) {
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":%q,"roles":["reviewer"],
			"provider":{"test":{"options":{"baseURL":"https://example.invalid"},"models":{"vendor/first":{},"other":{}},"supported_efforts":{"other":["high"]}}},
			"chat":{"task":{"enabled":%t}},"mcp":{"enabled":%t}}`, main, enabled, enabled))
	}
	const model = "test/vendor/first"
	configure(model, false)
	calls := make(chan agent.RunOptions)
	open := func() *Core {
		return startTestCore(t, config, newTestListener(), historyDiskLog(t, config),
			func(_ context.Context, _, dir string, opts agent.OpenOptions) (workspaceEngine, error) {
				store, err := session.Open(opts.SessionDir)
				return profileRootEngine{&testEngine{dir: dir, store: store}, calls}, err
			})
	}
	c := open()
	p := treeProfileTemplate(agentprofile.Star, "PRIVATE frozen 🌟")
	p.Role = "reviewer"
	ref := writeRootProfile(t, config, p)
	writeCoreRule(t, config, "AGENTS.md", "global")
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "first")
	start := localipc.StartTurnParams{Workspace: dir, Input: "start", ProfileRef: &ref, Driver: new(driver.NativeID),
		Provider: new("test"), Model: new(model), Role: &p.Role, Mode: new("agent")}
	first, err := c.StartTurn(start)
	if err != nil {
		t.Fatal(err)
	}
	want := driver.Selection{Driver: driver.NativeID, Provider: "test", Model: model, BackendRef: first.TreeID, Role: p.Role,
		PermissionTier: driver.TierFull, PermissionRules: testPermissionRules, RequestedMode: driver.Agent, Mode: driver.Agent, Permission: driver.FileWrite | driver.Shell}
	check := func(run localipc.StartTurnResult, project string) {
		t.Helper()
		opts := <-calls
		text := providerconfig.AgentsPreamble + providerconfig.ProfilePreambleSuffix +
			"\n\n### global\nglobal\n\n### profile\n" + p.InitialPrompt + "\n\n### project\n" + project
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		if *opts.Selection != want || opts.Rules.Text != text || opts.Rules.SHA256() != digest {
			t.Fatalf("wrong Native binding or rules for %s: %+v", project, *opts.Selection)
		}
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), completed)
		rows := queryRules(t, c, run, 0)
		var summary rulesRecord
		if len(rows) != 1 || rows[0].State != driver.RulesApplied || json.Unmarshal(rows[0].Rules, &summary) != nil ||
			summary.SHA256 != digest || len(summary.Sources) != 3 || *summary.Sources[1].ProfileRef != ref {
			t.Fatal("wrong committed rule source, hash or receipt")
		}
	}
	edited := p
	edited.InitialPrompt = "PRIVATE changed"
	changed := writeRootProfile(t, config, edited)
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "second")
	check(first, "first")
	_, err = c.StartTurn(start)
	requireCode(t, err, "profile_conflict")
	archive, err := c.ProfileArchive(t.Context(), localipc.ProfileArchiveParams{
		Scope: changed.Scope, ProfileID: changed.ProfileID, ExpectedRevision: changed.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	next := localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue", ProfileRef: &ref}
	resumed, err := c.StartTurn(next)
	if err != nil {
		t.Fatal(err)
	}
	check(resumed, "second")
	if _, err := c.ProfileDelete(t.Context(), localipc.ProfileDeleteParams{
		Scope: changed.Scope, ProfileID: changed.ProfileID, ExpectedRevision: archive.ProfileWrite.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	configure("test/other", true)
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "third")
	c = open()
	next.ProfileRef = nil
	cold, err := c.StartTurn(next)
	if err != nil {
		t.Fatal(err)
	}
	check(cold, "third")
	temporary := next
	temporary.ProfileRef, temporary.Model, temporary.Effort = &ref, new("test/other"), new("high")
	temporary.SystemPrompt = new("PRIVATE temporary instructions")
	overridden, err := c.StartTurn(temporary)
	if err != nil {
		t.Fatal(err)
	}
	opts := <-calls
	if opts.Selection.Model != "test/other" || opts.Effort == nil || *opts.Effort != "high" || !bytes.Contains([]byte(opts.Rules.Text), []byte(*temporary.SystemPrompt)) || bytes.Contains([]byte(opts.Rules.Text), []byte(p.InitialPrompt)) {
		t.Fatal("turn override did not replace model, effort and prompt")
	}
	waitTaskLease(t, c, overridden)
	requireStatus(t, c, localipc.RunParams(overridden), completed)
	next.Model = new(model)
	restored, err := c.StartTurn(next)
	if err != nil {
		t.Fatal(err)
	}
	check(restored, "third")
	for _, override := range []localipc.StartTurnParams{
		{ProfileRef: &changed}, {Driver: new("codex")}, {Mode: new("plan")},
	} {
		override.Workspace, override.SessionID, override.Input = dir, &first.TreeID, "refuse"
		_, err := c.StartTurn(override)
		requireCode(t, err, "binding_mismatch")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	log := historyDiskLog(t, config)
	starts := 0
	for _, event := range readTree(t, log, first.TreeID) {
		if bytes.Contains(event.Payload, []byte("PRIVATE")) {
			t.Fatal("profile content reached a tree event")
		}
		if event.Type == runStarted {
			var row startRecord
			expected := want
			if starts == 3 {
				expected.Model = "test/other"
			}
			if err := json.Unmarshal(event.Payload, &row); err != nil || row.Profile != recordProfile(ref, p) || driver.Selection(row.Selection) != expected {
				t.Fatalf("wrong start binding: %v", err)
			}
			starts++
		}
	}
	if starts != 5 {
		t.Fatalf("got %d committed starts", starts)
	}
	path := filepath.Join(config, "platform", "v2", "profile-snapshots", ref.Revision+".json")
	if err := os.WriteFile(path, []byte("PRIVATE damage"), 0o600); err != nil {
		t.Fatal(err)
	}
	c = open()
	requireStatus(t, c, localipc.RunParams(first), completed)
	if c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatal("history lookup initialized execution")
	}
	for i := range 2 {
		if i == 1 {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.StartTurn(next); err != errStorage {
			t.Fatalf("damaged or missing snapshot returned %v", err)
		}
	}
}

func TestProfileRootZeroCeilingAndEphemeralFreeze(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeCoreConfigTask(t, config, "https://example.invalid", true)
	p := treeProfileTemplate(agentprofile.Star, "")
	p.PermissionCeiling = []string{}
	ref := writeRootProfile(t, config, p)
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer c.Close()
	c.factory = memoryFactory
	run := func(params localipc.StartTurnParams) string {
		t.Helper()
		r, err := c.StartTurn(params)
		if err != nil {
			t.Fatal(err)
		}
		waitTaskLease(t, c, r)
		requireStatus(t, c, localipc.RunParams(r), completed)
		return r.TreeID
	}
	params := localipc.StartTurnParams{Workspace: dir, Input: "start"}
	plain := run(params)
	params.ProfileRef, params.SessionID = &ref, &plain
	_, err = c.StartTurn(params)
	requireCode(t, err, "binding_mismatch")
	params.SessionID = nil
	root := run(params)
	if err := os.Remove(filepath.Join(config, "profiles", "profile-star.json")); err != nil {
		t.Fatal(err)
	}
	params.SessionID = &root
	run(params)
	for _, event := range readCodexTree(t, c.log, root) {
		if event.Type != runStarted {
			continue
		}
		var row startRecord
		if err := json.Unmarshal(event.Payload, &row); err != nil || row.Profile != recordProfile(ref, p) ||
			row.Selection.Mode != driver.Plan || row.Selection.RequestedMode != driver.Agent || row.Selection.Permission != 0 ||
			row.Rules.Delivery.State != driver.RulesEmpty {
			t.Fatalf("empty ceiling or rule state changed: %v", err)
		}
	}
	requireNoACPCoreDir(t, config, "profile-snapshots")
}

func TestProfileRootAdmissionBeforeFreezeAndOpen(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	c := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
	for _, tc := range []struct {
		name string
		code localipc.CommandError
		edit func(*agentprofile.ProfileV1)
	}{
		{"planet", "invalid_selection", func(p *agentprofile.ProfileV1) { p.Kind = agentprofile.Planet }},
		{"isolated", "invalid_selection", func(p *agentprofile.ProfileV1) { p.Worktree = agentprofile.Isolated }},
		{"non-text", "modality_unsupported", func(p *agentprofile.ProfileV1) { p.InputModalities = []string{"image"} }},
		{"missing role", "unknown_role", func(p *agentprofile.ProfileV1) { p.Role = "missing" }},
		{"web root", "invalid_selection", func(p *agentprofile.ProfileV1) { p.Role = driver.RoleWeb }},
		{"other driver", "binding_mismatch", func(p *agentprofile.ProfileV1) {
			p.Binding = agentprofile.Binding{Driver: "codex", Model: "test/model"}
		}},
		{"Codex plan", "strict_plan_unsupported", func(p *agentprofile.ProfileV1) {
			p.Binding, p.Mode = agentprofile.Binding{Driver: "codex", Model: "codex/chat"}, driver.Plan
		}},
		{"Claude partial", "permission_unsupported", func(p *agentprofile.ProfileV1) {
			p.Binding = agentprofile.Binding{Driver: "claude", Model: "claude/chat"}
			p.PermissionCeiling = []string{"file_write", "shell"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := treeProfileTemplate(agentprofile.Star, "PRIVATE profile rule")
			tc.edit(&p)
			ref := writeRootProfile(t, config, p)
			_, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "reject", ProfileRef: &ref})
			requireCode(t, err, tc.code)
		})
	}
	p := treeProfileTemplate(agentprofile.Star, "")
	p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
	ref := writeRootProfile(t, config, p)
	for _, params := range []localipc.StartTurnParams{
		{Driver: new("claude")}, {Mode: new("plan")},
	} {
		params.Workspace, params.Input, params.ProfileRef = dir, "reject", &ref
		_, err := c.StartTurn(params)
		requireCode(t, err, "binding_mismatch")
	}
	requireNoACPCoreDir(t, config, "auth")
	requireNoACPCoreDir(t, config, "profile-snapshots")
	requireNoACPCoreDir(t, config, "trees")
	writeCoreRule(t, dir, ".starscode/AGENTS.md", "nonempty project rule")
	_, err := c.StartTurn(acpStartParams(dir))
	requireCode(t, err, "config_error")
}

func TestProfileRootHandoffFollowsReceipt(t *testing.T) {
	f := newHandoffCase(t, nil)
	config, dir := f.config, f.work
	f.configFor(t, f.url, schedulerChat(1, 2, 12, 0), "test/vendor/native", true)
	p := treeProfileTemplate(agentprofile.Star, "PRIVATE handoff profile")
	p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native", Effort: "low"}
	// Codex requires all three mutating effects. The frozen ceiling still denies delegation.
	p.Role, p.PermissionCeiling = "reviewer", []string{"file_write", "shell", "mcp"}
	ref := writeRootProfile(t, config, p)
	c, _, _ := f.open(t, f.log)
	first, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "start", ProfileRef: &ref})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, first)
	requireStatus(t, c, localipc.RunParams(first), completed)
	view, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: first.TreeID})
	if err != nil || view.RootView.Effort != "low" || view.RootView.EffortLocked != nil && *view.RootView.EffortLocked {
		t.Fatalf("ordinary root effort should be editable: %+v, %v", view.RootView, err)
	}
	_, err = c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "reject", Effort: new("unsupported")})
	requireCode(t, err, "invalid_selection")
	confirmedSource, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "independent source", ProfileRef: &ref})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, confirmedSource)
	requireStatus(t, c, localipc.RunParams(confirmedSource), completed)
	if err := os.Remove(filepath.Join(config, "profiles", "profile-star.json")); err != nil {
		t.Fatal(err)
	}
	to := localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: "codex", Model: "work/vendor/model"}
	bad := to
	bad.Mode = new("plan")
	_, err = c.PrepareHandoff(bad)
	requireCode(t, err, "binding_mismatch")
	bad = to
	bad.Effort = new("unsupported")
	_, err = c.PrepareHandoff(bad)
	requireCode(t, err, "invalid_selection")
	probe := to
	probe.Context = contextQuestion("continue")
	preview, err := c.PrepareHandoff(probe)
	if err != nil || preview.Plan != nil || len(preview.Body) > 4096 || bytes.Contains([]byte(preview.Body), []byte("PRIVATE")) {
		t.Fatalf("frozen role probe escaped restricted preview: %+v, %v", preview, err)
	}
	probe.Context.Fresh = true
	_, err = c.PrepareHandoff(probe)
	requireCode(t, err, "invalid_shared_context")
	var effective localipc.HandoffSelection
	for i, behavior := range []string{"handoff-lost-ack", "failed", ""} {
		f.setBehavior(t, behavior)
		apply := behavior != "handoff-lost-ack"
		sourceDriver := driver.NativeID
		if i == 2 {
			// A failed turn after delivery still committed the new binding.
			sourceDriver, to.Model = "codex", "work/vendor/other"
		}
		prepared, err := c.PrepareHandoff(to)
		if err != nil || prepared.Source.Selection.Driver != sourceDriver || prepared.Target.Role != p.Role ||
			prepared.Target.Permission != uint8(driver.MutatingEffects) || bytes.Contains([]byte(prepared.Body), []byte("PRIVATE")) {
			t.Fatalf("wrong handoff preview: %v", err)
		}
		params := confirmedHandoff(to, prepared, "continue")
		params.ProfileRef = &ref
		params.Handoff.Body += "changed"
		_, err = c.StartTurn(params)
		requireCode(t, err, "invalid_handoff")
		params.Handoff.Body = prepared.Body
		if countMethod(f.methods(t), "thread/start") != i {
			t.Fatal("a preview or invalid confirmation opened the target")
		}
		run, err := c.StartTurn(params)
		if err != nil {
			t.Fatal(err)
		}
		want := failed
		if behavior == "" {
			want = completed
		}
		waitTaskLease(t, c, run)
		bundle := providerconfig.AgentsPreamble + providerconfig.ProfilePreambleSuffix + "\n\n### profile\n" + p.InitialPrompt
		rows := queryRules(t, c, run, 0)
		var summary rulesRecord
		if len(rows) != 1 || rows[0].State != driver.RulesApplied || json.Unmarshal(rows[0].Rules, &summary) != nil ||
			summary.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(bundle))) {
			t.Fatal("target did not acknowledge the frozen profile rules")
		}
		requireStatus(t, c, localipc.RunParams(run), want)
		result, err := c.GetTurnHandoff(localipc.RunParams(run))
		if err != nil || result.Handoff == nil {
			t.Fatal("missing handoff history")
		}
		h := result.Handoff
		if i == 2 && h.Source.Selection != effective {
			t.Fatal("post-delivery failure rolled back the target")
		}
		effective = h.Effective.Selection
		if !apply && h.Effective != prepared.Source || apply && effective != h.Target {
			t.Fatal("the wrong backend became effective")
		}
		if !apply {
			_, err = c.PrepareHandoff(to)
			requireCode(t, err, localipc.CommandError(driver.HandoffUnconfirmed))
			first = confirmedSource
			to.TreeID = first.TreeID
		}
	}
	run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "resume target"})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if countMethod(f.methods(t), "thread/resume") != 1 || handoffSelection(tree.state.selection) != effective ||
		tree.state.rootProfile != recordProfile(ref, p) || tree.state.firstRoot.Model != p.Binding.Model {
		t.Fatal("resuming the confirmed target changed the frozen policy or backend")
	}
}
