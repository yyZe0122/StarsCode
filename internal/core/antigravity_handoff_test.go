package core

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Preserve the production selection, lease, receipts, SQLite journal and
// IPC checks. Replace the launch so no installed CLI or login is consulted.
type agyFixture struct {
	antigravity.Driver
	driverOpen
	ref, conversation string
	step              int64
}

func (d *agyFixture) Open(context.Context, driver.TurnSpec) (driver.Handle, error) {
	d.ref, d.step = session.NewID(), 1
	d.conversation = "01234567-89ab-4def-9abc-" + d.ref[:12]
	return d, nil
}

func (d *agyFixture) Resume(_ context.Context, ref string, _ driver.TurnSpec) (driver.Handle, error) {
	d.ref, d.conversation, d.step = ref, d.saved.agyConversationID, d.saved.point.AgyStep+3
	return d, nil
}

func (d *agyFixture) Ref() string               { return d.ref }
func (d *agyFixture) ConversationID() string    { return d.conversation }
func (*agyFixture) ReclaimScope() string        { return proctree.Tree }
func (*agyFixture) Close(context.Context) error { return nil }

func (d *agyFixture) RunTurn(_ context.Context, question string, opts driver.TurnOptions) (string, error) {
	if (d.saved != nil && opts.Handoff != nil) != (d.point != nil) || d.point != nil && (*d.point != d.saved.point || !d.point.AntigravityEvidence()) {
		return "", driver.BindingMismatch
	}
	if question == "mismatch" && d.point != nil {
		return "", driver.HandoffResumeUnverified
	}
	if d.spec.Rules.Text != "" {
		if err := opts.RulesApplied(d.spec.Rules.SHA256()); err != nil {
			return "", err
		}
	}
	if err := opts.ModelCall.Start("", "", "", false); err != nil {
		return "", err
	}
	if question == "lost" {
		return "", driver.HandoffUnconfirmed
	}
	if opts.Handoff != nil {
		if err := opts.HandoffApplied(opts.Handoff.SHA256()); err != nil {
			return "", err
		}
	}
	opts.Emit(driver.Event{Type: "delta", Text: "answer"})
	if opts.CommitProgress == nil {
		return "answer", nil
	}
	usage := providerapi.Usage{Reported: providerapi.UsageInput | providerapi.UsageOutput | providerapi.UsageTotal | providerapi.UsageCacheRead | providerapi.UsageReasoning,
		InputTokens: 14243, OutputTokens: 35, ReasoningTokens: 33, TotalTokens: 14278}
	if d.saved != nil {
		usage.InputTokens, usage.OutputTokens, usage.ReasoningTokens, usage.CacheReadTokens, usage.TotalTokens = 2785, 72, 67, 11878, 14735
	}
	opts.Emit(driver.Event{Type: "usage", Usage: &usage})
	return "answer", opts.CommitProgress(driver.ResumePoint{AgyStep: d.step, AgySHA256: bindingHash(d.ref, question)})
}

func agyCore(t *testing.T, config string, log *session.SQLiteStore) (*Core, *testListener, *localipc.Client) {
	t.Helper()
	l := newTestListener()
	c := startTestCore(t, config, l, log, noACPBackend(t))
	a := c.drivers[v2Antigravity]
	a.prepare = func(_ *Core, _ *providerconfig.Snapshot, s driver.Selection) (driverBinding, error) {
		provider, model, _ := driver.SplitModelRef(s.Model)
		s.Provider = provider
		return driverBinding{selection: s, modelID: model, address: "local", scope: officialScope(strings.Repeat("a", 64)),
			bind: func(in driverOpen) (driver.Driver, error) { return &agyFixture{driverOpen: in}, nil }}, nil
	}
	c.drivers[a.id] = a
	peer := handoffPeer(t, l)
	negotiateHandoff(t, peer)
	return c, l, peer
}

func agySetup(t *testing.T) (string, string, *session.SQLiteStore) {
	t.Helper()
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"agy/chat","provider":{"agy":{"driver":"antigravity","auth_mode":"local","executable":%q}},"chat":{"max_iterations":0},"mcp":{"enabled":true}}`, filepath.Join(config, "never-launched.exe")))
	return config, dir, historyDiskLog(t, config)
}

func TestAntigravityColdProgressAndTurnUsage(t *testing.T) {
	config, dir, log := agySetup(t)
	c, l, peer := agyCore(t, config, log)
	catalog, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved", Continuity: true})
	if err != nil || len(catalog.Catalog.Items) != 1 {
		t.Fatalf("Antigravity catalog: %+v, %v", catalog, err)
	}
	v2 := catalog.Catalog.Items[0].Capabilities.Continuity
	if v2 == nil || v2.ProgressProof.State != "allowed" || v2.Resume.State != "allowed" || v2.ContextRecall.State != "blocked" {
		t.Fatalf("Antigravity capabilities: %+v", v2)
	}
	first := handoffStart(t, peer, "first", localipc.StartTurnParams{Workspace: dir, Driver: new(v2Antigravity), Model: new("agy/chat"), Input: "first"})
	handoffFinish(t, c, l, first, completed)
	next := handoffStart(t, peer, "next", localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "next"})
	handoffFinish(t, c, l, next, completed)
	away := localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: v2Antigravity, Model: "agy/other", Context: contextQuestion("away")}
	open := sharedPreview(t, peer, away, "open", "")
	other := handoffStart(t, peer, "away", sharedConfirmation(away, open, "away"))
	handoffFinish(t, c, l, other, completed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, peer = agyCore(t, config, log)
	back := away
	back.Model, back.Context = "agy/chat", contextQuestion("back")
	v := sharedPreview(t, peer, back, "resume", "")
	if v.Target.BackendRef != open.Source.Selection.BackendRef || v.Continuity.ProgressProof.Reason != "progress_verification_required" ||
		v.Continuity.ContextRecall.State != "blocked" || v.Continuity.Resume.State != "allowed" {
		t.Fatalf("bad resumed target: %+v", v)
	}
	resumed := handoffStart(t, peer, "back", sharedConfirmation(back, v, "back"))
	handoffFinish(t, c, l, resumed, completed)
	got := handoffQueryRun(t, peer, resumed)
	if got.State != localipc.HandoffApplied || got.Target != v.Target || got.Effective.Selection != v.Target {
		t.Fatalf("receipt: %+v", got)
	}
	rows := readTree(t, log, first.TreeID)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cold := startRegistryCore(t, config, startOptions{log: log})
	clear(cold.drivers)
	panel, err := cold.ModelUsage(t.Context(), localipc.ModelUsageParams{ProviderID: "agy", ModelID: "chat"})
	if err != nil || panel.Partial || len(panel.ModelUsage) != 1 {
		t.Fatalf("usage panel: %+v, %v", panel, err)
	}
	summary := panel.ModelUsage[0]
	if summary.Calls != 3 || summary.UsageReportedCalls != 3 || summary.CacheSampleCalls != 0 || summary.CacheWriteTokens != nil ||
		summary.UncachedInputTokens == nil || *summary.UncachedInputTokens != 14243+2*2785 ||
		summary.OutputTokens == nil || *summary.OutputTokens != 35+2*72 || summary.ReasoningTokens == nil || *summary.ReasoningTokens != 33+2*67 ||
		summary.CacheReadTokens == nil || *summary.CacheReadTokens != 2*11878 || summary.TotalTokens == nil || *summary.TotalTokens != 14278+2*14735 {
		t.Fatalf("incorrect model usage after cold replay: %+v", summary)
	}
	for i, run := range []localipc.StartTurnResult{first, next, other, resumed} {
		p := localipc.TurnUsageParams{TreeID: first.TreeID, RunID: run.RunID, HeadSeq: int64(len(rows)), Workspace: dir}
		reply, err := cold.TurnUsage(t.Context(), p)
		page, u := reply.TurnUsage, reply.TurnUsage.Summary
		total, read := int64(14278), int64(0)
		if i%2 == 1 {
			total, read = 14735, 11878
		}
		if err != nil || u.Calls != 1 || u.UsageReportedCalls != 1 || u.TotalTokens == nil || *u.TotalTokens != total ||
			u.CacheReadTokens == nil || *u.CacheReadTokens != read || u.CacheWriteTokens != nil || u.CacheSampleCalls != 0 ||
			i >= 2 && page.HandoffState != localipc.HandoffApplied || len(page.Rows) != 1 || page.Selection.Driver != v2Antigravity {
			t.Fatalf("turn %d: %+v: %v", i, page, err)
		}
	}
	state := cold.trees[first.TreeID].state
	bound := state.rootBackends[identityOf(state.selection)]
	if bound.point.AgyStep != 7 || bound.progressRun != resumed.RunID || bound.usage.TotalTokens != 14278+2*14735 ||
		bound.agyConversationID != claudeRecord[finishRecord](t, rows[open.BaseSeq-1]).AgyConversationID {
		t.Fatalf("wrong cold binding: %+v", bound)
	}
	// Replay each prefix once. Mutations go through the same checks as a
	// live append, without installing any runtime driver on the reader.
	s := emptyTree(first.TreeID)
	for _, row := range rows {
		record, err := decodeVersionedTreeRecord(row, s.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		reject := func(forged any) {
			t.Helper()
			if _, err := s.project(row.Seq, forged, cold.history); err == nil {
				t.Fatalf("accepted %T at %d", forged, row.Seq)
			}
		}
		view, err := s.project(row.Seq, record, cold.history)
		if err != nil {
			t.Fatal(err)
		}
		public, _, err := checkedTreePayload(view, row.Type, record, row.Payload)
		if err != nil || bytes.Contains(public, []byte("agy_")) || bytes.Contains(public, []byte(bound.agyConversationID)) {
			t.Fatalf("private data leaked at %d: %v", row.Seq, err)
		}
		switch r := record.(type) {
		case modelCallRecord:
			r.Inclusive = true
			reject(r)
			if r.RunID == resumed.RunID {
				reject(claudeRecord[handoffReceiptRecord](t, rows[row.Seq]))
			}
		case handoffReceiptRecord:
			// Once dispatched, neither an ordinary failure nor a forged
			// pre-send rejection can release the original attempt.
			stop := finishRecord{RunID: r.RunID, State: failed, ReclaimScope: proctree.Tree}
			reject(stop)
			stop.Error = string(driver.HandoffResumeUnverified)
			reject(stop)
			if r.RunID == other.RunID {
				r.AgyConversationID = bound.agyConversationID
			} else {
				r.AgyConversationID = claudeRecord[finishRecord](t, rows[v.BaseSeq-1]).AgyConversationID
			}
			reject(r)
		case progressRecord:
			if string(public) != "{}" {
				t.Fatal("progress payload exposed")
			}
			mixed := *s
			mixed.agyToolRun = r.RunID
			if _, err := mixed.project(row.Seq, r, cold.history); err == nil {
				t.Fatal("accepted progress for a turn with tools")
			}
			r.Point = driver.ResumePoint{TurnID: "wrong", ToolsSHA256: strings.Repeat("a", 64)}
			reject(r)
			if r.RunID == resumed.RunID {
				r.Point = driver.ResumePoint{AgyStep: 4, AgySHA256: strings.Repeat("b", 64)}
				reject(r)
			}
		case outputRecord:
			if r.Event.Type == "usage" {
				bad := *r.Event.Usage
				bad.TotalTokens++
				r.Event.Usage = &bad
				reject(r)
			}
		}
		s.applyCommitted(view, record, cold.history, row.At)
		if r, ok := record.(outputRecord); ok && r.Event.Type == "usage" {
			if _, err := s.project(row.Seq+1, r, cold.history); err == nil {
				t.Fatal("accepted duplicate usage")
			}
			r.Event = driver.Event{Type: "delta", Text: "late"}
			if _, err := s.project(row.Seq+1, r, cold.history); err == nil {
				t.Fatal("accepted output after the final usage receipt")
			}
		}
	}
}

func TestAntigravityLegacyReplacement(t *testing.T) {
	config, dir, log := agySetup(t)
	c, l, peer := agyCore(t, config, log)
	// Reproduce the previous writer: ordinary continuation, no progress
	// callback, and an explicitly confirmed replacement on switch-back.
	legacy := c.drivers[v2Antigravity]
	legacy.caps.ProgressProof = false
	c.drivers[v2Antigravity] = legacy
	first := handoffStart(t, peer, "first", localipc.StartTurnParams{Workspace: dir, Driver: new(v2Antigravity), Model: new("agy/chat"), Input: "first"})
	handoffFinish(t, c, l, first, completed)
	p := localipc.PrepareHandoffParams{Workspace: dir, TreeID: first.TreeID, Driver: v2Antigravity, Model: "agy/other", Context: contextQuestion("away")}
	open := sharedPreview(t, peer, p, "open", "")
	away := handoffStart(t, peer, "away", sharedConfirmation(p, open, "away"))
	handoffFinish(t, c, l, away, completed)
	p.Model, p.Context = "agy/chat", contextQuestion("back")
	v := sharedPreview(t, peer, p, "replace", localipc.CodeResumeUnsupported)
	back := handoffStart(t, peer, "back", sharedConfirmation(p, v, "back"))
	handoffFinish(t, c, l, back, completed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, peer = agyCore(t, config, log)
	got := handoffQueryRun(t, peer, back)
	if got.State != localipc.HandoffApplied || got.Target.BackendRef == open.Source.Selection.BackendRef {
		t.Fatalf("legacy replacement: %+v", got)
	}
	p.Model, p.Context = "agy/other", contextQuestion("again")
	sharedPreview(t, peer, p, "replace", "resume_point_missing")
	if countMethod(eventKinds(readTree(t, log, first.TreeID)), backendProgress) != 0 {
		t.Fatal("synthesized proof for a legacy conversation")
	}
}

func TestAntigravityUnverifiedAndUnknownDelivery(t *testing.T) {
	config, dir, log := agySetup(t)
	c, l, peer := agyCore(t, config, log)
	root := handoffStart(t, peer, "root", localipc.StartTurnParams{Workspace: dir, Driver: new(v2Antigravity), Model: new("agy/chat"), Input: "root"})
	handoffFinish(t, c, l, root, completed)
	p := localipc.PrepareHandoffParams{Workspace: dir, TreeID: root.TreeID, Driver: v2Antigravity, Model: "agy/other", Context: contextQuestion("away")}
	first := sharedPreview(t, peer, p, "open", "")
	away := handoffStart(t, peer, "away", sharedConfirmation(p, first, "away"))
	handoffFinish(t, c, l, away, completed)
	p.Model = "agy/chat"
	for _, input := range []string{"mismatch", "lost"} {
		p.Context = contextQuestion(input)
		v := sharedPreview(t, peer, p, "resume", "")
		run := handoffStart(t, peer, input, sharedConfirmation(p, v, input))
		handoffFinish(t, c, l, run, failed)
		want := driver.HandoffResumeUnverified
		wantCalls := 0
		if input == "lost" {
			want = driver.HandoffUnconfirmed
			wantCalls = 1
		}
		r := handoffQueryRun(t, peer, run)
		tail := readTree(t, log, root.TreeID)[v.BaseSeq:]
		if r.Reason != string(want) || r.State != localipc.HandoffUnconfirmed || r.Effective != v.Source ||
			countMethod(eventKinds(tail), modelCalled) != wantCalls || countMethod(eventKinds(tail), backendProgress) != 0 {
			t.Fatalf("%s: %+v %v", input, r, eventKinds(tail))
		}
		p.Context.Fresh = true
		if input == "lost" {
			handoffWireError(t, callWire(t, peer, "blocked", localipc.PrepareHandoff, p), "blocked", string(driver.HandoffUnconfirmed))
		} else {
			replacement := sharedPreview(t, peer, p, "replace", string(driver.HandoffResumeUnverified))
			if replacement.Target.BackendRef != "" || replacement.Continuity.ProgressProof.State != "blocked" {
				t.Fatal("replacement retained a live binding")
			}
			unconfirmed := sharedConfirmation(p, replacement, input)
			unconfirmed.Handoff.ConfirmNew = false
			if _, err := c.StartTurn(unconfirmed); err == nil {
				t.Fatal("replacement skipped confirmation")
			}
		}
	}
}

func TestAntigravityUsageIsNeitherBaselineNorInterruption(t *testing.T) {
	rule := publishedV2DriverRules[v2Antigravity]
	u := providerapi.Usage{Reported: providerapi.UsageInput | providerapi.UsageOutput | providerapi.UsageCacheRead | providerapi.UsageTotal, InputTokens: 1, TotalTokens: 1}
	e := driver.Event{Type: "usage", Usage: &u}
	zero := providerapi.Usage{}
	if rule.checkOutputUsage(e, zero, false) != nil || rule.checkOutputUsage(e, zero, true) == nil ||
		rule.checkOutputUsage(e, providerapi.Usage{TotalTokens: math.MaxInt64}, false) == nil || rule.checkFinishUsage(zero, false, true, &u) == nil {
		t.Fatal("accepted duplicated, overflowing or interrupted usage")
	}
	u.Reported = 0
	if rule.checkOutputUsage(e, zero, false) == nil || rule.validBaseline(zero, u) {
		t.Fatal("accepted missing counters or baseline")
	}
}
