package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func negotiateHandoff(t *testing.T, peer *localipc.Client) {
	t.Helper()
	v := resultWire[localipc.HandoffCapabilitiesResult](t, callWire(t, peer, "negotiate", localipc.HandoffCapabilities,
		localipc.HandoffCapabilitiesParams{Version: 1}), "negotiate")
	if v.Version != 1 {
		t.Fatal("unexpected handoff version", v)
	}
}

func TestContinuityRequiresCurrentCompletedProgress(t *testing.T) {
	target := driver.Selection{Driver: driver.NativeID, Provider: "test", Model: "test/model", BackendRef: "prior"}
	key := identityOf(target)
	s := treeState{
		shared:       sharedContextState{targets: map[sharedTargetKey]driver.Selection{sharedKey(target): target}},
		runs:         map[string]string{"earlier": completed, "current": completed},
		rootBackends: make(map[backendIdentity]rootBackend),
	}
	bound := rootBackend{effectiveSeq: 5, effectiveRun: "current", progressRun: "earlier",
		point: driver.ResumePoint{LastMessageID: 3, NativeSHA256: strings.Repeat("a", 64)}}
	check := func(reason string) {
		t.Helper()
		s.rootBackends[key] = bound
		old, point := s.resumeTarget(target, publishedV2DriverRules[target.Driver])
		got := s.replacementReason(old, point, true, true)
		if old.Seq != 5 || got != reason || (point == bound.point) != (reason == "") {
			t.Fatalf("progress %+v, reason %q, want %q", point, got, reason)
		}
		p := handoffPreparation{record: handoffRecord{Action: "replace", Reason: got}}
		p.choice.adapter.caps = driver.Capabilities{NativeResume: true, ProgressProof: true, TextContext: true, DeliveryReceipt: true}
		want := localipc.Capability{State: "blocked", Reason: reason}
		if reason == "" {
			p.record.Action = "resume"
			want = conditional("progress_verification_required")
		}
		if proof := p.continuity().ProgressProof; proof.State != want.State || proof.Reason != want.Reason || !slices.Equal(proof.Conditions, want.Conditions) {
			t.Fatalf("misleading proof %+v", proof)
		}
	}
	check("resume_point_missing")
	bound.progressRun = "current"
	s.runs["current"] = cancelled
	check("resume_point_missing")
	s.runs["current"] = completed
	check("")
	s.shared.withdrawnBackends = map[backendIdentity]bool{key: true}
	check("context_withdrawn")
}

type localResumeFixture struct {
	*interactionDriver
	rejection error
}

type localResumeHandle struct{ driver.Handle }

func (localResumeHandle) ReclaimScope() string { return proctree.Tree }

func (d *localResumeFixture) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	h, err := d.interactionDriver.Open(ctx, spec)
	return localResumeHandle{h}, err
}

func (d *localResumeFixture) Resume(context.Context, string, driver.TurnSpec) (driver.Handle, error) {
	d.resumed.Add(1)
	return nil, d.rejection
}

func TestLocalACPResumeRejectionIsBoundToAttempt(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	write := func(steps int) {
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"work/chat","provider":{"work":{"driver":"acp",
			"executable":%q,"acp_profile":"local-command","auth_mode":"local"}},"mcp":{"enabled":true},"chat":{"max_iterations":%d}}`,
			filepath.Join(config, "never-launched.exe"), steps))
	}
	write(1)
	log, err := diskSQLite(t, config)
	if err != nil {
		t.Fatal(err)
	}
	d := &localResumeFixture{interactionDriver: &interactionDriver{calls: make(chan interactionInvocation, 2)}, rejection: acp.ErrResumeUnavailable}
	l := newTestListener()
	c := startTestCore(t, config, l, log, noACPBackend(t))
	// Substitute the local launch only. Keep the real profile, permissions,
	// selection, receipt transport, state transitions and v2 record checks.
	adapter := c.drivers[acp.ID]
	scope := officialScope(strings.Repeat("a", 64))
	mode := ""
	adapter.prepare = func(_ *Core, _ *providerconfig.Snapshot, s driver.Selection) (driverBinding, error) {
		s.Provider = "work"
		return driverBinding{selection: s, modelID: "chat", protocol: v2LocalCommand, address: "local",
			profile: &v2LocalACP, ordinaryRootOnly: true, freezeEffort: true, scope: scope, modeDigest: mode,
			bind: func(driverOpen) (driver.Driver, error) { return d, nil }}, nil
	}
	c.drivers[acp.ID] = adapter
	old, peer := handoffPeer(t, l), handoffPeer(t, l)
	negotiateHandoff(t, peer)
	root := handoffStart(t, peer, "first", localipc.StartTurnParams{
		Workspace: dir, Driver: new(acp.ID), Model: new("work/chat"), Input: "first"})
	(<-d.calls).finish <- struct{}{}
	handoffFinish(t, c, l, root, completed)
	next := localipc.StartTurnParams{Workspace: dir, SessionID: &root.TreeID, Input: "continue"}
	p := localipc.PrepareHandoffParams{Workspace: dir, TreeID: root.TreeID, Driver: acp.ID, Model: "work/chat", Context: contextQuestion(next.Input)}
	denied := func(id string, p localipc.PrepareHandoffParams) {
		t.Helper()
		handoffWireError(t, callWire(t, peer, id, localipc.PrepareHandoff, p), id, "binding_mismatch")
	}
	denied("before", p)
	handoffWireError(t, callWire(t, old, "legacy", "start_turn", next), "legacy", localipc.CodeResumeUnsupported)
	denied("not-negotiated", p)
	d.rejection = driver.ResumeUnsupported
	handoffWireError(t, callWire(t, peer, "unrelated", "start_turn", next), "unrelated", localipc.CodeResumeUnsupported)
	denied("no-method-proof", p)
	d.rejection = errors.Join(acp.ErrResumeUnavailable, context.Canceled)
	if f, ok := callWire(t, peer, "mixed", "start_turn", next).(localipc.Error); !ok || f.Code == localipc.CodeResumeUnavailable {
		t.Fatal("mixed error accepted as proof")
	}
	denied("mixed-failure", p)
	d.rejection = acp.ErrResumeUnavailable
	reject := func(id string) {
		t.Helper()
		failure := handoffWireError(t, callWire(t, peer, id, "start_turn", next), id, localipc.CodeResumeUnavailable)
		if failure != (localipc.Error{RequestID: id, Code: localipc.CodeResumeUnavailable}) {
			t.Fatal("expected a bare, definitely unsent rejection")
		}
	}
	reject("attempt")
	changed := p
	changed.Context = contextQuestion("other")
	denied("different-question", changed)
	changed = p
	changed.SystemPrompt = new("different rules")
	denied("different-rules", changed)
	write(2)
	denied("different-config", p)
	reject("current")
	scope = officialScope(strings.Repeat("b", 64))
	handoffWireError(t, callWire(t, peer, "identity", localipc.PrepareHandoff, p), "identity", "session_connection_changed")
	scope = officialScope(strings.Repeat("a", 64))
	mode = bindingHash("different-mode")
	denied("different-mode", p)
	mode = ""
	v := sharedPreview(t, peer, p, "replace", localipc.CodeResumeUnavailable)
	if d.opened.Load() != 1 || v.Continuity.Resume.Reason != localipc.CodeResumeUnavailable {
		t.Fatal("rejection started a replacement or promised resume")
	}
	run := handoffStart(t, peer, "confirmed", sharedConfirmation(p, v, next.Input))
	call := <-d.calls
	if err := call.opts.HandoffApplied(call.opts.Handoff.SHA256()); err != nil {
		t.Fatal(err)
	}
	call.finish <- struct{}{}
	handoffFinish(t, c, l, run, completed)
	denied("stale-head", p)
	if d.opened.Load() != 2 || d.resumed.Load() != 5 {
		t.Fatal("unexpected implicit retry")
	}
	copy := cloneClaudeTree(t, root.TreeID, readTree(t, log, root.TreeID))
	cold := startRegistryCore(t, t.TempDir(), startOptions{log: copy})
	defer cold.Close()
	if result, err := cold.GetTurnHandoff(localipc.RunParams(run)); err != nil || result.Handoff.State != localipc.HandoffApplied {
		t.Fatalf("replay %+v: %v", result, err)
	}
}

func TestTextHandoffWithoutResume(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(4, 16, 0))
	source := &interactionDriver{calls: make(chan interactionInvocation, 1)}
	text := &interactionDriver{calls: make(chan interactionInvocation, 1)}
	ordinary := &interactionDriver{calls: make(chan interactionInvocation, 1)}
	target := testAdapter("text", rootViewHandoffDriver{text})
	target.caps.NativeResume, target.caps.SupportsHandoff = false, false
	history := v2DriverRules{
		"ledger":   {hostTasks: true},
		"text":     {hostTasks: true, handoff: true},
		"ordinary": {hostTasks: true, handoff: true, nativeResume: true},
	}
	l, log := newTestListener(), memorySQLite(t)
	c, err := start(t.Context(), config, startOptions{listen: l.listen, log: log, history: history,
		drivers: []driverAdapter{testAdapter("ledger", source), target, testAdapter("ordinary", rootViewHandoffDriver{ordinary})}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	root, first := openInteractionRoot(t, c, source, localipc.StartTurnParams{Workspace: dir})
	first.finish <- struct{}{}
	handoffFinish(t, c, l, root, completed)
	old, peer := handoffPeer(t, l), handoffPeer(t, l)
	negotiateHandoff(t, peer)
	p := localipc.PrepareHandoffParams{Workspace: dir, TreeID: root.TreeID, Driver: "text", Model: "test/model", Context: contextQuestion("first")}
	handoffWireError(t, callWire(t, old, "legacy", localipc.PrepareHandoff, p), "legacy", "handoff_unsupported")
	delete(c.drivers, "ledger") // Only the stored, authorized sources remain.
	target = c.drivers["text"]
	for _, tc := range []struct{ text, receipt, structured bool }{{true, false, false}, {false, true, false}, {false, false, true}} {
		bad := target
		bad.caps.SupportsHandoff = true
		bad.caps.TextContext, bad.caps.DeliveryReceipt, bad.caps.StructuredHistory = tc.text, tc.receipt, tc.structured
		c.drivers["text"] = bad
		handoffWireError(t, callWire(t, peer, "reject", localipc.PrepareHandoff, p), "reject", "handoff_unsupported")
	}
	c.drivers["text"] = target
	send := func(id string, d *interactionDriver, action, reason string) (localipc.StartTurnResult, localipc.PrepareHandoffResult) {
		t.Helper()
		p.Context = contextQuestion(id)
		v := sharedPreview(t, peer, p, action, reason)
		if v.Continuity == nil || v.Continuity.TextContext.State != "allowed" || v.Continuity.DeliveryReceipt.State != "allowed" ||
			v.Continuity.ContextRecall.State != "blocked" || v.Continuity.StructuredHistory.State != "blocked" ||
			(v.Continuity.Resume.State == "blocked") != (d == text) {
			t.Fatalf("bad preview %+v", v.Continuity)
		}
		q := sharedPreviewQuery(p, v)
		page := resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, q), "read")
		if len(page.SharedContext.Items) == 0 {
			t.Fatal("missing shared input")
		}
		start := sharedConfirmation(p, v, id)
		if action == "replace" {
			rejected := start
			rejected.Handoff = new(*start.Handoff)
			rejected.Handoff.ConfirmNew = false
			if _, err := c.StartTurn(rejected); err == nil {
				t.Fatal("accepted replacement without confirmation")
			}
			handoffWireError(t, callWire(t, old, "legacy-write-"+id, "start_turn", start), "legacy-write-"+id, "handoff_unsupported")
		}
		run := handoffStart(t, peer, id, start)
		call := <-d.calls
		if pending := handoffQueryRun(t, peer, run); pending.State != localipc.HandoffPending || pending.Effective != v.Source {
			t.Fatal("changed binding before a receipt")
		}
		if err := call.opts.HandoffApplied(call.opts.Handoff.SHA256()); err != nil {
			t.Fatal(err)
		}
		call.finish <- struct{}{}
		handoffFinish(t, c, l, run, completed)
		got := handoffQueryRun(t, peer, run)
		if got.State != localipc.HandoffApplied || got.Effective.Selection != got.Target || got.Target.BackendRef == v.Source.Selection.BackendRef ||
			action == "replace" && (got.Import == nil || got.Import.Result == nil) {
			t.Fatalf("unexpected delivery %+v", got)
		}
		return run, v
	}
	send("first", text, "open", "")
	_, same := send("second", text, "replace", localipc.CodeResumeUnavailable)
	p.Driver = "ordinary"
	send("away", ordinary, "open", "")
	ordinaryRun := handoffStart(t, peer, "continue", localipc.StartTurnParams{Workspace: dir, SessionID: &root.TreeID, Input: "continue"})
	(<-ordinary.calls).finish <- struct{}{}
	handoffFinish(t, c, l, ordinaryRun, completed)
	if ordinary.resumed.Load() != 1 {
		t.Fatal("ordinary continuation required progress proof")
	}
	p.Driver = "text"
	last, _ := send("back", text, "replace", localipc.CodeResumeUnavailable)
	if text.opened.Load() != 3 || text.resumed.Load() != 0 {
		t.Fatal("text-only driver was resumed or opened without confirmation")
	}
	p.Driver = "ordinary"
	sharedPreview(t, peer, p, "replace", localipc.CodeResumeUnsupported)
	rows := readTree(t, log, root.TreeID)
	// Rebuild without any of the runtime drivers, including the source.
	check := func(rows []session.TreeEvent, valid bool) {
		t.Helper()
		copy := cloneClaudeTree(t, root.TreeID, rows)
		cold := startRegistryCore(t, t.TempDir(), startOptions{history: history, log: copy})
		defer cold.Close()
		result, err := cold.GetTurnHandoff(localipc.RunParams(last))
		if valid && (err != nil || result.Handoff.State != localipc.HandoffApplied) || !valid && err == nil {
			t.Fatalf("cold replay valid=%t, result=%+v err=%v", valid, result, err)
		}
	}
	check(rows, true)
	for _, corrupt := range []func(*startRecord){
		func(row *startRecord) { row.Handoff.Previous.Seq++ },
		func(row *startRecord) { row.Handoff.Reason = localipc.CodeResumeUnsupported },
		func(row *startRecord) { row.Selection.BackendRef = row.Handoff.Source.Selection.BackendRef },
		func(row *startRecord) { row.Binding.Identity = strings.Repeat("0", 64) },
	} {
		bad := slices.Clone(rows)
		row := claudeRecord[startRecord](t, bad[same.BaseSeq])
		corrupt(&row)
		h := row.Handoff
		h.ConfirmationSHA256 = h.digest(row.InstanceID, root.TreeID, row.Workspace, row.WorkspaceID, driver.Selection(row.Selection), row.PromptLanguage)
		*h = h.forBinding(row.OfficialScope, row.Binding)
		bad[same.BaseSeq] = claudeRow(t, runStarted, row)
		check(bad, false)
	}
}
