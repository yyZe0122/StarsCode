package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func contextQuestion(input string) *localipc.HandoffContext {
	return &localipc.HandoffContext{InputBytes: len(input), InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(input)))}
}

func sharedHandoffPeer(t *testing.T, l *testListener, more ...string) *localipc.Client {
	t.Helper()
	return versionedPeer(t, l, append([]string{localipc.GroupCore}, more...)...)
}

func sharedConfirmation(p localipc.PrepareHandoffParams, v localipc.PrepareHandoffResult, input string) localipc.StartTurnParams {
	params := confirmedHandoff(p, v, input)
	params.Handoff.Context = p.Context
	params.Handoff.Action = v.Plan.Action
	params.Handoff.ConfirmNew = v.Plan.Action == "replace"
	return params
}

func sharedPreview(t *testing.T, peer *localipc.Client, p localipc.PrepareHandoffParams, action, reason string) localipc.PrepareHandoffResult {
	t.Helper()
	v := handoffPrepare(t, peer, p)
	if v.Plan == nil || v.Plan.Action != action || v.Plan.Reason != reason || (v.Target.BackendRef != "") != (action == "resume") {
		t.Fatalf("preview target %+v, plan %+v, want %s (%s)", v.Target, v.Plan, action, reason)
	}
	return v
}

func newSharedHandoff(t *testing.T) (*handoffCase, *Core, *testListener, *localipc.Client) {
	t.Helper()
	f := newHandoffCase(t, nil)
	f.setup.UniqueThreads = true
	f.setBehavior(t, "")
	c, l, _ := f.open(t, f.log)
	return f, c, l, sharedHandoffPeer(t, l)
}

func sharedPreviewQuery(p localipc.PrepareHandoffParams, v localipc.PrepareHandoffResult) localipc.ReadSharedContextParams {
	return localipc.ReadSharedContextParams{Workspace: p.Workspace, TreeID: p.TreeID, HeadSeq: v.BaseSeq,
		Target: &localipc.SharedContextTarget{Driver: v.Target.Driver, Model: v.Target.Model, Action: v.Plan.Action, Mode: v.Target.RequestedMode}}
}

func TestSharedContextPreviewsPlanToCodexAgent(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	seed := f.nativeParams("plan first", nil)
	seed.PermissionTier = new("plan")
	first := handoffStart(t, peer, "native", seed)
	handoffFinish(t, c, l, first, completed)
	to := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
	to.Mode, to.Context = new("agent"), contextQuestion("implement")
	preview := handoffPrepare(t, peer, to)
	if preview.Source.Selection.PermissionTier != driver.TierPlan || preview.Target.PermissionTier != driver.TierFull {
		t.Fatalf("handoff tiers: %+v", preview)
	}
	if len(f.trace(t)) != 0 {
		t.Fatal("preview reached Codex before confirmation")
	}
}

func TestSharedContextWorkToCodexAgent(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	seed := f.nativeParams("plan first", nil)
	seed.PermissionTier = new("work")
	first := handoffStart(t, peer, "native", seed)
	handoffFinish(t, c, l, first, completed)
	to := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
	to.Mode, to.Context = new("agent"), contextQuestion("implement")
	v := sharedPreview(t, peer, to, "open", "")
	q := sharedPreviewQuery(to, v)
	page := resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, q), "read").SharedContext
	if v.Source.Selection.PermissionTier != driver.TierWork || q.Target.Mode != "agent" || len(page.Items) != 2 ||
		!slices.Contains(v.Plan.Sent, page.Items[0].Ref) || page.Items[0].State != "eligible" || len(f.trace(t)) != 0 {
		t.Fatalf("query did not follow the preview: %+v, %+v", v, page)
	}
	q.Target.Mode = "plan"
	handoffWireError(t, callWire(t, peer, "denied", localipc.ReadSharedContext, q), "denied", string(driver.StrictPlanUnsupported))
	for _, q.Target.Mode = range []string{"", "unknown"} {
		_, err := c.ReadSharedContext(t.Context(), q)
		requireCode(t, err, errInvalidShared)
	}
}

func TestSharedContextNativePlanAcrossHandoffActions(t *testing.T) {
	f := newHandoffCase(t, nil)
	// Record tool settlements without executing any tools, then reopen on the fixture driver.
	seed, _, calls := startTaskTreeCore(t, f.config, f.log, session.NewMemory())
	first := sharedTestRun(t, seed, calls, f.work, "", "goal", func(call driverCall) {
		emit := func(kind string) {
			call.emit(driver.Event{Type: "tool_end", Tool: kind, ToolEvidence: &driver.ToolEvidence{Kind: kind, State: completed}})
		}
		for _, kind := range []string{"write", "shell", "mcp"} {
			emit(kind)
		}
		for range 33 {
			emit("read")
		}
		if err := call.progress(driver.ResumePoint{LastMessageID: 3, NativeSHA256: strings.Repeat("a", 64)}); err != nil {
			t.Fatal(err)
		}
	})
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ := f.open(t, f.log)
	peer := sharedHandoffPeer(t, l)
	to := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
	to.Context = contextQuestion("review")
	v := sharedPreview(t, peer, to, "open", "")
	handoffFinish(t, c, l, handoffStart(t, peer, "review", sharedConfirmation(to, v, "review")), completed)
	read := func(q localipc.ReadSharedContextParams) localipc.SharedContextPage {
		t.Helper()
		return resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, q), "read").SharedContext
	}
	back := f.switchParams(first.TreeID, driver.NativeID, "test/vendor/new", nil)
	back.Mode, back.Context = new("plan"), contextQuestion("revise")
	for _, action := range []string{"open", "resume", "replace"} {
		reason := ""
		if action == "replace" {
			reason = string(errContextWithdrawn)
			change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: first.TreeID, BaseHeadSeq: v.BaseSeq, Ref: "1:1:1", Op: "withdraw"}
			resultWire[localipc.Empty](t, callWire(t, peer, "withdraw", localipc.UpdateSharedContext, change), "withdraw")
		}
		v = sharedPreview(t, peer, back, action, reason)
		q := sharedPreviewQuery(back, v)
		q.RunID, q.Keyword = first.RunID, "completed"
		page := read(q)
		if v.Target.RequestedMode != "plan" || v.Target.Permission&uint8(driver.MutatingEffects) != 0 ||
			len(page.Items) != 32 || page.NextCursor == "" {
			t.Fatalf("%s: unexpected plan page or permission: %+v, %d", action, v.Target, len(page.Items))
		}
		q.Cursor = page.NextCursor
		last := read(q)
		if len(last.Items) != 1 || last.NextCursor != "" {
			t.Fatalf("%s: incorrect continuation: %+v", action, last)
		}
		for _, item := range append(page.Items, last.Items...) {
			if item.Excerpt != "read completed" {
				t.Fatalf("%s: unpermitted tool evidence: %+v", action, item)
			}
		}
		q.Target.Mode = "agent"
		handoffWireError(t, callWire(t, peer, "cursor", localipc.ReadSharedContext, q), "cursor", "invalid_cursor")
		q.Cursor = ""
		agent := read(q)
		q.Target = nil
		current := read(q)
		for i, kind := range []string{"write", "shell", "mcp"} {
			if len(agent.Items) <= i || len(current.Items) <= i || agent.Items[i].Excerpt != kind+" completed" ||
				current.Items[i].Ref != agent.Items[i].Ref || strings.Contains(v.Body, kind+" completed") {
				t.Fatalf("%s: incorrect filtering of %s evidence", action, kind)
			}
		}
		back.Model = "test/vendor/native"
	}
}

func TestSharedContextCurrentTargetExclusions(t *testing.T) {
	f := newHandoffCase(t, nil)
	seed, _, calls := startTaskTreeCore(t, f.config, f.log, session.NewMemory())
	first := sharedTestRun(t, seed, calls, f.work, "", "visible"+strings.Repeat("a", 4096)+"omitted-part", func(call driverCall) {
		for _, path := range []string{"target/file.go", "global/file.go"} {
			call.emit(driver.Event{Type: "tool_end", Tool: "write", ToolEvidence: &driver.ToolEvidence{Kind: "write", State: completed, Path: path}})
		}
		if err := call.progress(driver.ResumePoint{LastMessageID: 3, NativeSHA256: strings.Repeat("a", 64)}); err != nil {
			t.Fatal(err)
		}
	})
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, peer := f.open(t, f.log)
	read := func(p localipc.ReadSharedContextParams) []localipc.SharedContextItem {
		t.Helper()
		return resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, p), "read").SharedContext.Items
	}
	q := localipc.ReadSharedContextParams{Workspace: f.work, TreeID: first.TreeID, RunID: first.RunID, HeadSeq: taskTreeView(t, c, first.TreeID).Seq}
	items := read(q)
	if len(items) != 4 || items[2].Path != "target/file.go" || items[3].Path != "global/file.go" {
		t.Fatal("missing source fragments")
	}
	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: q.TreeID, BaseHeadSeq: q.HeadSeq, Ref: items[3].Ref, Op: "exclude"}
	resultWire[localipc.Empty](t, callWire(t, peer, "exclude", localipc.UpdateSharedContext, change), "exclude")
	to := f.switchParams(q.TreeID, driver.NativeID, "test/vendor/new", nil)
	to.Context = contextQuestion("switch")
	to.Context.Exclude = []string{items[1].Ref, items[2].Ref}
	v := sharedPreview(t, peer, to, "open", "")
	run := handoffStart(t, peer, "switch", sharedConfirmation(to, v, "switch"))
	handoffFinish(t, c, l, run, completed)
	q.HeadSeq = taskTreeView(t, c, first.TreeID).Seq
	for _, phase := range []string{"hot", "cold"} {
		if phase == "cold" {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, l, peer = f.open(t, f.log)
		}
		got := read(q)
		if len(got) != 4 || got[0].State != "eligible" {
			t.Fatalf("%s: default read misclassified delivered material", phase)
		}
		for _, item := range got[1:] {
			if item.State != "excluded" || item.Excerpt != "" || item.Path != "" || item.Pinned || item.Confirmed {
				t.Errorf("%s: default read exposed excluded fragment %s", phase, item.Ref)
			}
		}
		search := q
		search.Keyword = "omitted-part"
		if len(read(search)) != 0 {
			t.Errorf("%s: keyword matched an excluded fragment", phase)
		}
		search.Keyword, search.Path = "", items[2].Path
		if len(read(search)) != 0 {
			t.Errorf("%s: path matched an excluded fragment", phase)
		}
		explicit := q
		explicit.Target = &localipc.SharedContextTarget{Driver: to.Driver, Model: to.Model, Mode: "agent", Action: "resume"}
		if page := read(explicit); len(page) != 4 || page[0].State != "known" || page[1].State != "excluded" {
			t.Fatalf("%s: lost explicit delivery evidence", phase)
		}
		explicit.Target.Model = "test/vendor/native"
		if page := read(explicit); len(page) != 4 || page[1].State != "known" || page[2].Path != items[2].Path || page[3].State != "excluded" {
			t.Fatalf("%s: target and global exclusions were conflated", phase)
		}
	}
	// The old Native thread could see the write. The current role cannot.
	explore := f.nativeParams("inspect", &q.TreeID)
	explore.Role = new(driver.RoleExplore)
	handoffFinish(t, c, l, handoffStart(t, peer, "explore", explore), completed)
	back := f.switchParams(q.TreeID, driver.NativeID, "test/vendor/native", nil)
	back.Context = contextQuestion("return")
	v = sharedPreview(t, peer, back, "resume", "")
	q = sharedPreviewQuery(back, v)
	q.Path = items[2].Path
	if v.Target.Role != driver.RoleExplore || v.Target.Mode != "plan" || v.Target.Permission&uint8(driver.MutatingEffects) != 0 ||
		len(read(q)) != 0 || strings.Contains(v.Body, q.Path) {
		t.Fatal("resume restored write access from the old role")
	}
}

func TestSharedHandoffDeltasAcrossRestart(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	writeCoreRule(t, f.config, "AGENTS.md", "Use the confirmed scope.")
	first := handoffStart(t, peer, "native", f.nativeParams("first native request", nil))
	handoffFinish(t, c, l, first, completed)
	tree := first.TreeID
	to := f.switchParams(tree, codex.ID, "work/vendor/model", nil)
	to.Context = contextQuestion("review now")
	v := sharedPreview(t, peer, to, "open", "")
	if len(v.Plan.Sent) != 2 || !strings.Contains(v.Body, "first native request") || len(f.trace(t)) != 0 {
		t.Fatalf("initial draft %+v", v)
	}
	// Remove a single, complete block. Later previews cannot silently add it
	// back, even when an otherwise identical answer is given on a new turn.
	removed := v.Plan.Sent[1]
	cut := strings.Index(v.Body, "["+removed+"]")
	if cut < 0 {
		t.Fatal("missing numbered block")
	}
	to.Body = new(v.Body[:cut])
	v = sharedPreview(t, peer, to, "open", "")
	if !slices.Equal(v.Plan.Skipped, []string{removed}) || len(v.Plan.Sent) != 1 {
		t.Fatalf("removed block not reflected: %+v", v.Plan)
	}
	start := sharedConfirmation(to, v, "review now")
	rejected := start
	rejected.Input = "other task"
	rejected.Handoff = new(*start.Handoff)
	rejected.Handoff.Context = contextQuestion(rejected.Input)
	handoffWireError(t, callWire(t, peer, "question", "start_turn", rejected), "question", "invalid_handoff")
	rejected = start
	rejected.Model = new("alt/vendor/model")
	handoffWireError(t, callWire(t, peer, "target", "start_turn", rejected), "target", "invalid_handoff")
	writeCoreRule(t, f.config, "AGENTS.md", "Rules changed after confirmation.")
	handoffWireError(t, callWire(t, peer, "rules", "start_turn", start), "rules", "invalid_handoff")
	if len(f.trace(t)) != 0 {
		t.Fatal("rejected confirmation started a backend")
	}
	v = sharedPreview(t, peer, to, "open", "")
	start = sharedConfirmation(to, v, "review now")
	second := handoffStart(t, peer, "review", start)
	handoffFinish(t, c, l, second, completed)
	if again := handoffStart(t, peer, "review", start); again != second {
		t.Fatal("duplicate submission did not return the original receipt")
	}
	b := handoffQueryRun(t, peer, second).Effective.Selection
	if got := f.officialHistory(t, b); !slices.Equal(got, []string{handoffMessage(v.Body, start.Input)}) {
		t.Fatalf("first delivery: %v", got)
	}
	// Ordinary continuation supplies the evidence for the next resume.
	ordinary := handoffStart(t, peer, "ordinary", f.nativeParams("follow-up review", &tree))
	handoffFinish(t, c, l, ordinary, completed)
	back := f.switchParams(tree, driver.NativeID, "test/vendor/native", nil)
	handoffWireError(t, callWire(t, peer, "downgrade", localipc.PrepareHandoff, back), "downgrade", "invalid_handoff")
	back.Context = contextQuestion("fix now")
	a := sharedPreview(t, peer, back, "resume", "")
	if a.Target.BackendRef != tree || strings.Contains(a.Body, "first native request") || strings.Contains(a.Body, "local fixture reply") ||
		!strings.Contains(a.Body, "review now") || !strings.Contains(a.Body, "follow-up review") {
		t.Fatalf("wrong Native delta: %+v", a)
	}
	third := handoffStart(t, peer, "fix", sharedConfirmation(back, a, "fix now"))
	handoffFinish(t, c, l, third, completed)
	want := []string{"first native request", handoffMessage(a.Body, "fix now")}
	if got := userMessages(f.requestsSeen()[1]); !slices.Equal(got, want) {
		t.Fatalf("wrong Native replay: %q", got)
	}
	rows := readTree(t, f.log, tree)
	subscriber := sharedHandoffPeer(t, l)
	if got := subscribeWire(t, subscriber, "events", tree, 0); got.Mode != "replay" || got.HeadSeq != int64(len(rows)) {
		t.Fatalf("replay: %+v", got)
	}
	var points int
	for _, row := range rows {
		event := readWire(t, subscriber).(localipc.Event).Event
		if event.Seq != row.Seq || bytes.Contains(event.Payload, []byte("tools_sha256")) || bytes.Contains(event.Payload, []byte("request_sha256")) ||
			bytes.Contains(event.Payload, []byte("delivery\":{\"sent")) || bytes.Contains(event.Payload, []byte("native_sha256")) ||
			bytes.Contains(event.Payload, []byte("review now")) || bytes.Contains(event.Payload, []byte("first native request")) {
			t.Fatalf("private subscription data at %d", row.Seq)
		}
		if row.Type == backendProgress {
			points++
			if string(event.Payload) != "{}" {
				t.Fatalf("progress payload: %s", event.Payload)
			}
		}
	}
	if points != 4 {
		t.Fatalf("got %d progress receipts", points)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	to.Context, to.Body = contextQuestion("review again"), nil
	resumed := sharedPreview(t, peer, to, "resume", "")
	if resumed.Target.BackendRef != b.BackendRef || strings.Contains(resumed.Body, "first native request") || strings.Contains(resumed.Body, "review now") ||
		!strings.Contains(resumed.Body, "fix now") || !strings.Contains(resumed.Body, "local fixture reply") || slices.Contains(resumed.Plan.Sent, removed) {
		t.Fatalf("wrong cold delta: %+v", resumed)
	}
	page := resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, sharedPreviewQuery(to, resumed)), "read").SharedContext
	if !slices.ContainsFunc(page.Items, func(i localipc.SharedContextItem) bool {
		return i.Ref == removed && i.State == "excluded" && i.Excerpt == ""
	}) {
		t.Fatal("lost target exclusion after restart")
	}
	fourth := handoffStart(t, peer, "again", sharedConfirmation(to, resumed, "review again"))
	handoffFinish(t, c, l, fourth, completed)
	got := f.officialHistory(t, b)
	if len(got) != 3 || got[0] != handoffMessage(v.Body, "review now") || got[2] != handoffMessage(resumed.Body, "review again") {
		t.Fatal("notebook context changed an approved handoff product")
	}
	block, question, ok := strings.Cut(got[1], "\n\n")
	if !ok || question != "follow-up review" || !json.Valid([]byte(block)) || !strings.HasPrefix(block, `{"task_notebook":`) ||
		!strings.Contains(block, "first native request") || !strings.Contains(block, "review now") || strings.Contains(block, "local fixture reply") {
		t.Fatal("ordinary continuation did not recover just the received requirements")
	}
	if got := f.methods(t); countMethod(got, "thread/start") != 1 || countMethod(got, "thread/resume") != 2 || countMethod(got, "thread/turns/list") != 4 {
		t.Fatalf("resume methods %v", got)
	}
	assertHandoffEvents(t, f, tree)
}

// Leave a Codex root, then return with a distinct question.
func leaveSharedCodex(t *testing.T, f *handoffCase, c *Core, l *testListener, peer *localipc.Client) (localipc.PrepareHandoffParams, localipc.PrepareHandoffResult) {
	t.Helper()
	seed := f.nativeParams("codex context", nil)
	seed.Driver, seed.Model = new(codex.ID), new("work/vendor/model")
	first := handoffStart(t, peer, "original", seed)
	handoffFinish(t, c, l, first, completed)
	native := f.switchParams(first.TreeID, driver.NativeID, "test/vendor/native", nil)
	native.Context = contextQuestion("native context")
	v := sharedPreview(t, peer, native, "open", "")
	next := handoffStart(t, peer, "away", sharedConfirmation(native, v, "native context"))
	handoffFinish(t, c, l, next, completed)
	to := f.switchParams(first.TreeID, *seed.Driver, *seed.Model, nil)
	to.Context = contextQuestion("return")
	return to, sharedPreview(t, peer, to, "resume", "")
}

func TestSharedHandoffCurrentRoleAcrossRestart(t *testing.T) {
	f := newHandoffCase(t, nil)
	f.setup.HostTurns["codex context"] = codexfixture.HostTurn{Tokens: 37}
	f.configFor(t, f.url, schedulerChat(1, 2, 12, 0), "test/vendor/native", true)
	c, l, peer := f.open(t, f.log)
	to, old := leaveSharedCodex(t, f, c, l, peer)
	tree := c.tree(to.TreeID)
	defer c.releaseTree(tree)
	key := backendIdentity{codex.ID, old.Target.Provider, old.Target.BackendRef}
	bound := tree.state.rootBackends[key]
	if bound.usage.TotalTokens != 37 || bound.toolsSHA256 == "" || !bound.point.CodexEvidence() {
		t.Fatal("missing original Codex usage or registration")
	}
	change := func(id, role string) {
		t.Helper()
		p := f.nativeParams(id, &to.TreeID)
		p.Role = &role
		handoffFinish(t, c, l, handoffStart(t, peer, id, p), completed)
	}
	change("readonly", driver.RoleExplore)
	stale := sharedConfirmation(to, old, "return")
	handoffWireError(t, callWire(t, peer, "stale", "start_turn", stale), "stale", "invalid_handoff")
	q := sharedPreviewQuery(to, old)
	q.HeadSeq = taskTreeView(t, c, to.TreeID).Seq
	t.Run("explore-query", func(t *testing.T) {
		handoffWireError(t, callWire(t, peer, "readonly-query", localipc.ReadSharedContext, q), "readonly-query", string(driver.StrictPlanUnsupported))
	})
	t.Run("explore-preview", func(t *testing.T) {
		handoffWireError(t, callWire(t, peer, "readonly-preview", localipc.PrepareHandoff, to), "readonly-preview", string(driver.StrictPlanUnsupported))
	})
	change("review", "reviewer")
	v := sharedPreview(t, peer, to, "resume", "")
	if v.Source.Selection.Role != "reviewer" || v.Target.Role != "reviewer" || v.Target.BackendRef != old.Target.BackendRef {
		t.Fatalf("resume lost the current role or original reference: %+v", v.Target)
	}
	page := resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, sharedPreviewQuery(to, v)), "read").SharedContext
	if len(page.Items) == 0 || page.Items[0].State != "known" {
		t.Fatal("resume query lost original thread knowledge")
	}
	altered := sharedConfirmation(to, v, "return")
	altered.Role = new(driver.RoleGeneral)
	handoffWireError(t, callWire(t, peer, "changed-role", "start_turn", altered), "changed-role", "invalid_handoff")
	run := handoffStart(t, peer, "return", sharedConfirmation(to, v, "return"))
	handoffFinish(t, c, l, run, completed)
	rows := readTree(t, f.log, to.TreeID)
	start := claudeRecord[startRecord](t, rows[v.BaseSeq])
	if start.Selection.Role != "reviewer" || start.Handoff.Previous.Selection.Role != driver.RoleGeneral ||
		*start.Handoff.Point != bound.point || !bound.binding.same(start.Binding) || start.OfficialScope != bound.scope {
		t.Fatal("admission rewrote the old binding or resumed with the wrong role")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, peer = f.open(t, f.log)
	if receipt := handoffQueryRun(t, peer, run); receipt.State != localipc.HandoffApplied || receipt.Effective.Selection != v.Target {
		t.Fatalf("cold receipt differs from preview: %+v", receipt)
	}
	cold := c.tree(to.TreeID)
	defer c.releaseTree(cold)
	if b := cold.state.rootBackends[key]; b.toolsSHA256 != bound.toolsSHA256 || b.usage.TotalTokens != 37 || b.progressRun != run.RunID {
		t.Fatal("resume lost registration, cumulative usage or progress")
	}
	change("general", driver.RoleGeneral)
	back := f.switchParams(to.TreeID, driver.NativeID, old.Source.Selection.Model, nil)
	back.Context = contextQuestion("back")
	reverse := sharedPreview(t, peer, back, "resume", "")
	if reverse.Target.Role != driver.RoleGeneral || reverse.Target.BackendRef != old.Source.Selection.BackendRef {
		t.Fatalf("reverse handoff lost the new role or reference: %+v", reverse.Target)
	}
	last := handoffStart(t, peer, "back", sharedConfirmation(back, reverse, "back"))
	handoffFinish(t, c, l, last, completed)
	if got := handoffQueryRun(t, peer, last); got.Effective.Selection != reverse.Target {
		t.Fatal("reverse handoff did not apply the reviewed selection")
	}
}

func TestSharedHandoffCodexVerification(t *testing.T) {
	for _, behavior := range []string{
		"resume-external", "resume-rollback", "resume-reverted", "resume-wrong-rpc", "resume-started",
		"resume-queued", "resume-injected", "resume-interleaved", "resume-tail-request", "delivered-reverted",
		"handoff-lost-ack", "handoff-reverted", "early-turn-id", "hold",
	} {
		t.Run(behavior, func(t *testing.T) {
			f, c, l, peer := newSharedHandoff(t)
			to, original := leaveSharedCodex(t, f, c, l, peer)
			if len(original.Plan.Sent) < 1 {
				t.Fatal("no delta")
			}
			skipped := original.Plan.Sent[0]
			to.Context.Exclude = []string{skipped}
			v := sharedPreview(t, peer, to, "resume", "")
			fresh := to
			fresh.Context = contextQuestion("return")
			fresh.Context.Fresh = true
			handoffWireError(t, callWire(t, peer, "premature", localipc.PrepareHandoff, fresh), "premature", "invalid_shared_context")
			f.setBehavior(t, behavior)
			start := sharedConfirmation(to, v, "return")
			frame := callWire(t, peer, "try", "start_turn", start)
			switch behavior {
			case "resume-external", "resume-rollback", "resume-reverted", "resume-wrong-rpc", "resume-started":
				handoffWireError(t, frame, "try", string(driver.HandoffResumeUnverified))
				if int64(len(readTree(t, f.log, to.TreeID))) != v.BaseSeq {
					t.Fatal("failed preflight advanced head")
				}
			default:
				run := resultWire[localipc.StartTurnResult](t, frame, "try")
				state := failed
				if behavior == "early-turn-id" || behavior == "hold" {
					waitCodexFixture(t, func() bool {
						if behavior == "hold" {
							return handoffQueryRun(t, peer, run).State == localipc.HandoffApplied
						}
						return slices.Contains(f.methods(t), "early-turn-id")
					})
					resultWire[localipc.Empty](t, callWire(t, peer, "cancel", "cancel_run", localipc.RunParams(run)), "cancel")
					state = cancelled
				}
				handoffFinish(t, c, l, run, state)
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				c, l, _ = f.open(t, f.log)
				peer = sharedHandoffPeer(t, l)
				receipt := handoffQueryRun(t, peer, run)
				if behavior == "resume-interleaved" || behavior == "resume-tail-request" || behavior == "delivered-reverted" || behavior == "hold" {
					reason, nextReason := "", "resume_point_missing"
					if behavior != "hold" {
						reason = string(driver.HandoffHistoryUnverified)
						nextReason = reason
					}
					if receipt.State != localipc.HandoffApplied || receipt.Reason != reason || receipt.Effective.Selection != v.Target {
						t.Fatalf("lost confirmed delivery: %+v", receipt)
					}
					f.setBehavior(t, "")
					other := f.switchParams(to.TreeID, driver.NativeID, "test/vendor/native", nil)
					other.Context = contextQuestion("away again")
					p := sharedPreview(t, peer, other, "resume", "")
					away := handoffStart(t, peer, "leave", sharedConfirmation(other, p, "away again"))
					handoffFinish(t, c, l, away, completed)
					sharedPreview(t, peer, to, "replace", nextReason)
					return
				}
				if receipt.State != localipc.HandoffUnconfirmed || receipt.Effective != v.Source {
					t.Fatalf("unconfirmed changed binding: %+v", receipt)
				}
				if behavior == "handoff-lost-ack" || behavior == "handoff-reverted" || behavior == "early-turn-id" {
					if receipt.Reason != string(driver.HandoffUnconfirmed) {
						t.Fatalf("unsafe delivery classification %+v", receipt)
					}
					for i, p := range []localipc.PrepareHandoffParams{to, fresh, {Workspace: f.work, TreeID: to.TreeID, Model: "alt/vendor/other", Driver: codex.ID, Context: contextQuestion("return")}} {
						id := fmt.Sprintf("deny-%d", i)
						handoffWireError(t, callWire(t, peer, id, localipc.PrepareHandoff, p), id, string(driver.HandoffUnconfirmed))
					}
					if countMethod(f.methods(t), "turn/start") != 2 {
						t.Fatal("uncertain delivery repeated")
					}
					return
				}
				if receipt.Reason != string(driver.HandoffResumeUnverified) {
					t.Fatalf("verification result: %+v", receipt)
				}
			}
			if countMethod(f.methods(t), "turn/start") != 1 {
				t.Fatal("unverified body was sent")
			}
			replacement := sharedPreview(t, peer, fresh, "replace", string(driver.HandoffResumeUnverified))
			if !slices.Contains(replacement.Plan.Skipped, skipped) || !strings.Contains(replacement.Body, "codex context") {
				t.Fatalf("missing full preview or lost exclusions %+v", replacement)
			}
			wrong := sharedConfirmation(fresh, replacement, "return")
			wrong.Handoff.ConfirmationSHA256 = v.ConfirmationSHA256
			handoffWireError(t, callWire(t, peer, "tamper", "start_turn", wrong), "tamper", "invalid_handoff")
			if countMethod(f.methods(t), "thread/start") != 1 {
				t.Fatal("replacement opened before confirmation")
			}
			f.setBehavior(t, "")
			run := handoffStart(t, peer, "new", sharedConfirmation(fresh, replacement, "return"))
			handoffFinish(t, c, l, run, completed)
			record := handoffQueryRun(t, peer, run)
			if record.State != localipc.HandoffApplied || record.Target.BackendRef == v.Target.BackendRef || countMethod(f.methods(t), "thread/start") != 2 {
				t.Fatalf("wrong replacement %+v", record)
			}
		})
	}
}

func TestSharedHandoffNativeReplacementAfterSourceChange(t *testing.T) {
	f := newHandoffCase(t, nil)
	importConfig(t, f, f.url+"/second", "", "", "", 0, false)
	// This completed root has no progress proof. A handoff opens a distinct Native session.
	seed, _, calls := startTaskTreeCore(t, f.config, f.log, session.NewMemory())
	first := sharedTestRun(t, seed, calls, f.work, "", "original material", nil)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, peer := f.open(t, f.log)
	to := f.switchParams(first.TreeID, driver.NativeID, "sum/short", nil)
	to.Context = contextQuestion("switch")
	v := sharedPreview(t, peer, to, "open", "")
	switched := handoffStart(t, peer, "switch", sharedConfirmation(to, v, "switch"))
	handoffFinish(t, c, l, switched, completed)
	current := handoffQueryRun(t, peer, switched).Effective.Selection
	if current.BackendRef == first.TreeID {
		t.Fatal("explicit handoff reused the source Native session")
	}
	// Change only the current provider. A direct turn cannot use its connection.
	importConfig(t, f, f.url+"/changed", "", "", "", 0, false)
	direct := f.nativeParams("return", &first.TreeID)
	direct.Model = new("test/vendor/native")
	handoffWireError(t, callWire(t, peer, "direct", "start_turn", direct), "direct", string(errConnectionChanged))
	back := f.switchParams(first.TreeID, driver.NativeID, *direct.Model, nil)
	back.Context = contextQuestion("return")
	v = sharedPreview(t, peer, back, "replace", "resume_point_missing")
	if v.Source.Selection != current || !slices.Contains(v.Plan.Import.Refs, "1:1:1") {
		t.Fatal("replacement lost its source or approved material")
	}
	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: first.TreeID, BaseHeadSeq: v.BaseSeq, Ref: "1:1:1", Op: "withdraw"}
	resultWire[localipc.Empty](t, callWire(t, peer, "withdraw", localipc.UpdateSharedContext, change), "withdraw")
	v = sharedPreview(t, peer, back, "replace", string(errContextWithdrawn))
	if slices.Contains(v.Plan.Import.Refs, change.Ref) || strings.Contains(v.Body, "original material") {
		t.Fatal("replacement included withdrawn material")
	}
	changed := sharedConfirmation(back, v, "return")
	changed.Model = new("sum/other")
	handoffWireError(t, callWire(t, peer, "changed", "start_turn", changed), "changed", "invalid_handoff")
	if len(f.requestsSeen()) != 1 || len(f.trace(t)) != 0 {
		t.Fatal("preview or changed target reached a backend")
	}
	run := handoffStart(t, peer, "confirmed", sharedConfirmation(back, v, "return"))
	handoffFinish(t, c, l, run, completed)
	got := handoffQueryRun(t, peer, run)
	if got.State != localipc.HandoffApplied || got.Target.BackendRef == first.TreeID || got.Target.BackendRef == current.BackendRef {
		t.Fatal("replacement did not establish a fresh Native session")
	}
}

func TestSharedHandoffNativeSummaryChanged(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	first := handoffStart(t, peer, "native", f.nativeParams("original request", nil))
	handoffFinish(t, c, l, first, completed)
	to := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
	to.Context = contextQuestion("review")
	v := sharedPreview(t, peer, to, "open", "")
	handoffFinish(t, c, l, handoffStart(t, peer, "away", sharedConfirmation(to, v, "review")), completed)
	back := f.switchParams(first.TreeID, driver.NativeID, "test/vendor/native", nil)
	back.Context = contextQuestion("continue")
	old := sharedPreview(t, peer, back, "resume", "")
	// A local writer compacted the exact same two records after preview.
	store := nativeV2Store(t, f.config)
	ctx, id := t.Context(), old.Target.BackendRef
	token, err := store.Acquire(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSummaryWithLease(ctx, id, token, "external summary", 2, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(ctx, id, token); err != nil {
		t.Fatal(err)
	}
	rejected := handoffStart(t, peer, "resume", sharedConfirmation(back, old, "continue"))
	handoffFinish(t, c, l, rejected, failed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	got := handoffQueryRun(t, peer, rejected)
	if got.Reason != string(driver.HandoffResumeUnverified) || got.Effective != old.Source || got.State != localipc.HandoffUnconfirmed {
		t.Fatalf("wrong unsent receipt: %+v", got)
	}
	records, err := store.Records(ctx, id, 0)
	if err != nil || len(records) != 2 || len(f.requestsSeen()) != 1 {
		t.Fatal("stale resume wrote an input or contacted Native", err)
	}
	back.Context.Fresh = true
	next := sharedPreview(t, peer, back, "replace", string(driver.HandoffResumeUnverified))
	if !strings.Contains(next.Body, "original request") || strings.Contains(next.Body, "external summary") {
		t.Fatal("replacement did not use the full authorized projection")
	}
	start := sharedConfirmation(back, next, "continue")
	start.Handoff.ConfirmNew = false
	_, err = c.StartTurn(start)
	requireCode(t, err, "invalid_handoff")
	start.Handoff.ConfirmNew = true
	run := handoffStart(t, peer, "replace", start)
	handoffFinish(t, c, l, run, completed)
	if got := handoffQueryRun(t, peer, run); got.Effective.Selection.BackendRef == id || got.State != localipc.HandoffApplied {
		t.Fatalf("replacement used old reference: %+v", got)
	}
}

func TestSharedHandoffWithdrawal(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	to, v := leaveSharedCodex(t, f, c, l, peer)
	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: to.TreeID, BaseHeadSeq: v.BaseSeq, Ref: "1:1:1", Op: "withdraw"}
	resultWire[localipc.Empty](t, callWire(t, peer, "withdraw", localipc.UpdateSharedContext, change), "withdraw")
	handoffWireError(t, callWire(t, peer, "stale", "start_turn", sharedConfirmation(to, v, "return")), "stale", "invalid_handoff")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	handoffWireError(t, callWire(t, peer, "ordinary", "start_turn", f.nativeParams("forbidden", &to.TreeID)), "ordinary", string(errContextWithdrawn))
	other := sharedPreview(t, peer, to, "replace", string(errContextWithdrawn))
	current := f.switchParams(to.TreeID, driver.NativeID, "test/vendor/native", nil)
	current.Context = contextQuestion("clean context")
	same := sharedPreview(t, peer, current, "replace", string(errContextWithdrawn))
	if strings.Contains(other.Body, "codex context") || strings.Contains(same.Body, "codex context") || len(f.requestsSeen()) != 1 {
		t.Fatal("withdrawn context leaked or preview issued a request")
	}
	run := handoffStart(t, peer, "replace", sharedConfirmation(current, same, "clean context"))
	handoffFinish(t, c, l, run, completed)
	effective := handoffQueryRun(t, peer, run).Effective.Selection
	if effective.BackendRef == v.Source.Selection.BackendRef || len(f.requestsSeen()) != 2 || strings.Contains(userMessages(f.requestsSeen()[1])[0], "codex context") {
		t.Fatal("withdrawn binding reused")
	}
}

func TestSharedHandoffBodyLimitsAndPrivateInput(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	first := handoffStart(t, peer, "seed", f.nativeParams("first", nil))
	handoffFinish(t, c, l, first, completed)
	input := "Authorization: Bearer PRIVATE-12345678901234567890"
	input += strings.Repeat("&", session.MaxTreeInputBytes-len(input))
	body := maxHandoffBody()
	p := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", &body)
	p.Context = contextQuestion(input)
	v := sharedPreview(t, peer, p, "open", "")
	if v.Body != body || v.Bytes != driver.MaxHandoffBytes {
		t.Fatal("preview changed user body")
	}
	p.Body = new(body + "x")
	handoffWireError(t, callWire(t, peer, "too-long", localipc.PrepareHandoff, p), "too-long", "invalid_handoff")
	p.Body = &body
	run := handoffStart(t, peer, "full", sharedConfirmation(p, v, input))
	handoffFinish(t, c, l, run, completed)
	applied := handoffQueryRun(t, peer, run)
	if got := f.officialHistory(t, applied.Target); !slices.Equal(got, []string{handoffMessage(body, input)}) {
		t.Fatal("wire input was shortened")
	}
	for _, row := range readTree(t, f.log, run.TreeID) {
		if bytes.Contains(row.Payload, []byte(p.Context.InputSHA256)) || bytes.Contains(row.Payload, []byte("PRIVATE-")) {
			t.Fatal("withheld input or raw digest was archived")
		}
		if row.Type == runStarted && row.Seq > 1 {
			var start startRecord
			if json.Unmarshal(row.Payload, &start) != nil || start.Input.State != inputWithheld {
				t.Fatal("expected withheld input")
			}
		}
	}
	assertHandoffEvents(t, f, first.TreeID)
	narrow := f.switchParams(first.TreeID, driver.NativeID, "test/vendor/narrow", nil)
	narrow.Context = contextQuestion("request")
	handoffWireError(t, callWire(t, peer, "overflow", localipc.PrepareHandoff, narrow), "overflow", string(driver.HandoffContextOverflow))
}

func TestSharedHandoffDrawingPermission(t *testing.T) {
	f := newHandoffCase(t, nil)
	f.setup.UniqueThreads = true
	f.setBehavior(t, "")
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"test/vendor/native","models":{"image":"art/paint"},"provider":{
		"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"vendor/native":{}}},
		"art":{"protocol":"openai-responses","options":{"baseURL":%q},"models":{"paint":{"imageOutput":true}}},
		"work":{"driver":"codex","executable":%q}},"mcp":{"enabled":true},"chat":%s}`, f.url, f.url, f.program, schedulerChat(1, 2, 12, 0)))
	c, l, _ := f.open(t, f.log)
	granted, denied := sharedHandoffPeer(t, l, localipc.GroupMedia), sharedHandoffPeer(t, l)
	to, v := leaveSharedCodex(t, f, c, l, granted)
	query := sharedPreviewQuery(to, v)
	resultWire[localipc.ReadSharedContextResult](t, callWire(t, granted, "read", localipc.ReadSharedContext, query), "read")
	handoffWireError(t, callWire(t, denied, "read-denied", localipc.ReadSharedContext, query), "read-denied", "permission_unsupported")
	handoffWireError(t, callWire(t, denied, "preview", localipc.PrepareHandoff, to), "preview", "permission_unsupported")
	start := sharedConfirmation(to, v, "return")
	handoffWireError(t, callWire(t, denied, "submit", "start_turn", start), "submit", "permission_unsupported")
	if countMethod(f.methods(t), "thread/start") != 1 || countMethod(f.methods(t), "thread/resume") != 0 {
		t.Fatal("failure to retain drawing permission contacted the old thread or opened a replacement")
	}
	fresh := to
	fresh.Context = contextQuestion("return")
	fresh.Context.Fresh = true
	for _, tc := range []struct{ behavior, code string }{
		{"wrong-policy", "official_permission_unavailable"},
		{"wrong-id", "engine_error"},
	} {
		f.setBehavior(t, tc.behavior)
		handoffWireError(t, callWire(t, granted, tc.behavior, "start_turn", start), tc.behavior, tc.code)
		id := tc.behavior + "-fallback"
		handoffWireError(t, callWire(t, granted, id, localipc.PrepareHandoff, fresh), id, "invalid_shared_context")
	}
	if countMethod(f.methods(t), "thread/start") != 1 || countMethod(f.methods(t), "turn/start") != 1 {
		t.Fatal("a mismatched thread or approval policy allowed delivery")
	}
	f.setBehavior(t, "")
	run := handoffStart(t, granted, "allowed", start)
	handoffFinish(t, c, l, run, completed)

	// Withdrawal requires a new thread, but losing the old thread's drawing
	// grant still disallows both its replacement preview and the target page.
	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: to.TreeID,
		BaseHeadSeq: taskTreeView(t, c, to.TreeID).Seq, Ref: "1:1:1", Op: "withdraw"}
	resultWire[localipc.Empty](t, callWire(t, granted, "withdraw", localipc.UpdateSharedContext, change), "withdraw")
	v = sharedPreview(t, granted, to, "replace", string(errContextWithdrawn))
	query = sharedPreviewQuery(to, v)
	resultWire[localipc.ReadSharedContextResult](t, callWire(t, granted, "replace", localipc.ReadSharedContext, query), "replace")
	handoffWireError(t, callWire(t, denied, "replace-denied", localipc.ReadSharedContext, query), "replace-denied", "permission_unsupported")
	handoffWireError(t, callWire(t, denied, "replace-preview", localipc.PrepareHandoff, to), "replace-preview", "permission_unsupported")
}

func TestSharedHandoffVideoPermission(t *testing.T) {
	for _, withMedia := range []bool{false, true} {
		t.Run(fmt.Sprintf("media=%t", withMedia), func(t *testing.T) { testSharedHandoffVideoPermission(t, withMedia) })
	}
}

func testSharedHandoffVideoPermission(t *testing.T, withMedia bool) {
	f := newHandoffCase(t, nil)
	f.setup.UniqueThreads = true
	f.setBehavior(t, "")
	var calls atomic.Int32
	encoded := base64.StdEncoding.EncodeToString(coreVideoMP4())
	video := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		n := calls.Add(1)
		want := 1
		if !withMedia && n > 1 {
			want = 0
		}
		if err != nil || bytes.Count(raw, []byte(encoded)) != want {
			t.Errorf("video count on request %d, want %d, err %v", n, want, err)
		}
		fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer video.Close()
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"g/video","provider":{
		"g":{"protocol":"gemini-generate-content","options":{"baseURL":%q},"models":{"video":{"videoInput":true}}},
		"work":{"driver":"codex","executable":%q}},"mcp":{"enabled":true},"chat":%s}`, video.URL, f.program, schedulerChat(1, 2, 12, 0)))
	c, l, _ := f.open(t, f.log)
	granted := sharedHandoffPeer(t, l, localipc.GroupMedia)
	denied := sharedHandoffPeer(t, l)
	up := uploadCoreVideo(t, granted, f.work)
	seed := f.nativeParams("watch", nil)
	seed.Attachments = &[1]localipc.MediaAttachment{{MediaID: up.MediaID}}
	first := handoffStart(t, granted, "original", seed)
	handoffFinish(t, c, l, first, completed)
	to := f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
	to.PromptLanguage = "zh"
	to.Context = contextQuestion("review")
	v := sharedPreview(t, granted, to, "open", "")
	if !strings.HasPrefix(v.Body, "原视频未转交\n") || strings.Contains(v.Body, encoded) || strings.Contains(v.Body, up.MediaID) {
		t.Fatal("wrong media redaction on new target")
	}
	handoffFinish(t, c, l, handoffStart(t, granted, "away", sharedConfirmation(to, v, "review")), completed)
	back := f.switchParams(first.TreeID, driver.NativeID, "g/video", nil)
	back.Context = contextQuestion("watch again")
	old := sharedPreview(t, granted, back, "resume", "")
	if !strings.HasPrefix(old.Body, "Original video not transferred.\n") {
		t.Fatal("resume used the previous window's language", old.Body)
	}
	peer := granted
	if !withMedia {
		peer = denied
		old = sharedPreview(t, peer, back, "resume", "")
		if strings.Contains(old.Body, encoded) || strings.Contains(old.Body, up.MediaID) {
			t.Fatal("text preview exposed video")
		}
	}
	start := sharedConfirmation(back, old, "watch again")
	if calls.Load() != 1 {
		t.Fatal("preview invoked Gemini")
	}
	handoffFinish(t, c, l, handoffStart(t, peer, "resume", start), completed)
	if calls.Load() != 2 {
		t.Fatal("expected exactly one resume")
	}
}

func TestSharedHandoffCorruptReplay(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	to, v := leaveSharedCodex(t, f, c, l, peer)
	run := handoffStart(t, peer, "back", sharedConfirmation(to, v, "return"))
	handoffFinish(t, c, l, run, completed)
	rows := readTree(t, f.log, to.TreeID)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	start := int(v.BaseSeq)
	find := func(kind string) int {
		i := slices.IndexFunc(rows[start:], func(r session.TreeEvent) bool { return r.Type == kind })
		if i < 0 {
			t.Fatalf("missing %s", kind)
		}
		return start + i
	}
	applied, progress := find(handoffApplied), find(backendProgress)
	original := claudeRecord[startRecord](t, rows[start])
	before := len(f.trace(t))
	reject := func(name string, at int, replacement ...session.TreeEvent) {
		t.Run(name, func(t *testing.T) {
			bad := slices.Replace(slices.Clone(rows), at, at+1, replacement...)
			log := cloneClaudeTree(t, to.TreeID, bad)
			cold, _, p := f.open(t, log)
			handoffWireError(t, callWire(t, p, "receipt", localipc.GetTurnHandoff, localipc.RunParams(run)), "receipt", "storage_error")
			if err := cold.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*startRecord)
	}{
		{"old binding", func(r *startRecord) { r.Handoff.Previous.Seq++ }},
		{"different target role", func(r *startRecord) { r.Selection.Role = "reviewer" }},
		{"wrong thread", func(r *startRecord) { r.Selection.BackendRef = "bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb" }},
		{"wrong cursor", func(r *startRecord) { r.Handoff.Point.TurnID = "other" }},
		{"duplicate source", func(r *startRecord) { d := r.Handoff.Delivery; d.Skipped = append(d.Skipped, d.Sent[0]) }},
		{"wrong version", func(r *startRecord) { r.Handoff.Delivery.Sent[0] = "1:9:1" }},
		{"changed question", func(r *startRecord) { r.Handoff.RequestSHA256 = strings.Repeat("a", 64) }},
		{"new registration on resume", func(r *startRecord) { r.CodexToolsSHA256 = r.Handoff.Point.ToolsSHA256 }},
		{"changed task batch on resume", func(r *startRecord) {
			r.Binding.HostTools.TaskBatchRegistered = !r.Binding.HostTools.TaskBatchRegistered
		}},
	} {
		r := claudeRecord[startRecord](t, rows[start])
		tc.change(&r)
		// Recompute the digest to exercise the independent transition checks.
		h := r.Handoff
		h.ConfirmationSHA256 = h.digest(r.InstanceID, to.TreeID, r.Workspace, r.WorkspaceID, driver.Selection(r.Selection), r.PromptLanguage)
		*h = h.forBinding(r.OfficialScope, r.Binding)
		reject(tc.name, start, claudeRow(t, runStarted, r))
	}
	reject("duplicate receipt", applied, rows[applied], rows[applied])
	changed := claudeRecord[startRecord](t, rows[start])
	changed.PromptLanguage = "en"
	reject("explicit language added", start, claudeRow(t, runStarted, changed))
	reject("premature progress", applied, rows[progress], rows[applied])
	reject("duplicate progress", progress, rows[progress], rows[progress])
	end := find(runFinished)
	settled := claudeRecord[finishRecord](t, rows[end])
	settled.State, settled.Error = failed, string(driver.HandoffHistoryUnverified)
	reject("unverified history after verified progress", end, claudeRow(t, runFinished, settled))
	p := claudeRecord[progressRecord](t, rows[progress])
	p.Point.TurnID = original.Handoff.Point.TurnID
	reject("reused progress", progress, claudeRow(t, backendProgress, p))
	p = claudeRecord[progressRecord](t, rows[progress])
	p.Point.ToolsSHA256 = strings.Repeat("a", 64)
	reject("changed tools", progress, claudeRow(t, backendProgress, p))
	if len(f.trace(t)) != before {
		t.Fatal("cold replay contacted a backend")
	}
}
