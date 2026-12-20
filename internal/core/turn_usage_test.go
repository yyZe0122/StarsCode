package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func checkSessionModel(t *testing.T, c *Core, p localipc.TurnUsageParams, want string) {
	t.Helper()
	list, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: p.Workspace, IncludeModel: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list.Sessions {
		if r.TreeID == p.TreeID && r.HeadSeq == p.HeadSeq && r.ModelRef == want {
			return
		}
	}
	t.Fatalf("missing current binding %q at %d: %+v", want, p.HeadSeq, list)
}

func TestTurnUsageIPC(t *testing.T) {
	for _, ephemeral := range []bool{true, false} {
		t.Run(fmt.Sprintf("ephemeral=%t", ephemeral), func(t *testing.T) {
			ctx, config, dir := t.Context(), t.TempDir(), t.TempDir()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"PRIVATE reply"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens":1,"total_tokens":11}}`+"\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/vendor/main","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},"models":{"vendor/main":{"id":"wire-id"}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
			before := indexFiles(t, config)
			var c *Core
			var conn net.Conn
			if ephemeral {
				var err error
				c, conn, err = StartEphemeral(ctx, config)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close() })
			} else {
				l := newTestListener()
				c = startTestCore(t, config, l, nil, nil)
				s, peer := net.Pipe()
				l.incoming <- s
				conn = peer
			}
			client, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles, localipc.GroupWorkflows}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			run := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, Input: "PRIVATE question"}, completed)
			p := localipc.TurnUsageParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
			got, err := client.TurnUsage(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			page := got.TurnUsage
			if page.State != completed || page.StartSeq != 1 || page.Selection.ModelRef != "test/vendor/main" || len(page.Rows) != 1 ||
				page.Rows[0].Call == nil || page.Rows[0].Call.ModelID != "wire-id" || page.Rows[0].Call.ModelRef != page.Selection.ModelRef ||
				page.Summary.Calls != 1 || page.Summary.TotalTokensCalls != 1 || *page.Summary.TotalTokens != 11 || *page.Summary.UncachedInputTokens != 2 ||
				page.Summary.CacheSampleCalls != 1 || page.Summary.CacheSampleReadTokens != 8 || page.Summary.CacheSampleDenominatorTokens != 10 ||
				!reflect.DeepEqual(page.Summary, page.Rows[0].Summary) {
				t.Fatalf("turn usage = %+v", page)
			}
			frame, err := historyFrame(got)
			if err != nil || bytes.Contains(frame, []byte("PRIVATE")) || bytes.Contains(frame, []byte("backend_ref")) || bytes.Contains(frame, []byte("workspace")) {
				t.Fatalf("private data in turn usage or frame error: %v", err)
			}
			t.Logf("turn_usage sample %s", frame[4:])
			early := p
			early.HeadSeq = page.Rows[0].FirstCallSeq
			prefix, err := client.TurnUsage(ctx, early)
			if err != nil || prefix.TurnUsage.State != running || prefix.TurnUsage.Summary.Calls != 1 || prefix.TurnUsage.Summary.UsageReportedCalls != 0 || prefix.TurnUsage.Summary.TotalTokens != nil {
				t.Fatalf("later settlement leaked: %+v, %v", prefix, err)
			}
			id := session.NewID()
			workflow, _, _ := workflowTreeFixture(t, id)
			appendWorkflowIndexStart(t, c.log, id, t.TempDir(), "workflow", workflow)
			for _, include := range []bool{false, true} {
				list, err := client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir, IncludeModel: include})
				if err != nil || len(list.Sessions) != 1 || (list.Sessions[0].ModelRef == "test/vendor/main") != include {
					t.Fatalf("session model opt-in=%t: %+v, %v", include, list, err)
				}
				flows, err := client.ListWorkflowSessions(ctx, localipc.ListWorkflowSessionsParams{View: "active", IncludeModel: include})
				if err != nil || len(flows.WorkflowSessions) != 1 || (flows.WorkflowSessions[0].ModelRef == workflow.Selection.Model) != include {
					t.Fatalf("workflow model opt-in=%t: %+v, %v", include, flows, err)
				}
			}
			bad := p
			bad.Offset = 1
			_, err = client.TurnUsage(ctx, bad)
			requireIndexError(t, err, "invalid_cursor")
			bad.Workspace = t.TempDir()
			bad.HeadSeq++
			_, err = client.TurnUsage(ctx, bad)
			requireIndexError(t, err, "not_found")
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			if ephemeral {
				if !maps.Equal(before, indexFiles(t, config)) {
					t.Fatal("ephemeral turn usage wrote files")
				}
				return
			}
			writeSelectionConfig(t, config, `{"model":"different/model"}`)
			cold := startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
			again, err := cold.TurnUsage(ctx, p)
			if err != nil || !reflect.DeepEqual(got, again) || cold.snapshot != nil {
				t.Fatalf("historical usage changed after configuration change: %+v %v", again, err)
			}
		})
	}
}

func TestTurnUsageAuthorizesBeforeReading(t *testing.T) {
	dir, id := t.TempDir(), session.NewID()
	log, l := &historyLogProbe{treeLog: memorySQLite(t)}, newTestListener()
	start := rootViewRecordedStart(t, dir, id)
	appendSelectionTestRow(t, log.Database(), id, 0, runStarted, start)
	startTestCore(t, t.TempDir(), l, log, noACPBackend(t))
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupProfiles)
	p := localipc.TurnUsageParams{Workspace: t.TempDir(), TreeID: id, RunID: start.RunID, HeadSeq: 99, Offset: math.MaxInt64}
	if got := callWire(t, peer, "foreign", localipc.TurnUsage, p); got != (localipc.Error{RequestID: "foreign", Code: "not_found"}) || log.replays.Load() != 0 {
		t.Fatalf("foreign workspace: %#v, %d replays", got, log.replays.Load())
	}
	p.Workspace, p.HeadSeq, p.Offset = dir, 1, 0
	if got := callWire(t, peer, "lost", localipc.TurnUsage, p); got != (localipc.Error{RequestID: "lost", Code: "run_unresolved"}) || log.pages.Load() != 0 {
		t.Fatalf("lost run: %#v, %d page reads", got, log.pages.Load())
	}
}

func TestTurnUsageMeter(t *testing.T) {
	root, run, child, grand := session.NewID(), session.NewID(), session.NewID(), session.NewID()
	p := localipc.TurnUsageParams{TreeID: root, RunID: run, HeadSeq: 100}
	b := newTurnMeter(p, 1)
	var seq int64
	add := func(record any) int64 {
		t.Helper()
		seq++
		if err := b.observe(session.TreeEvent{Seq: seq}, record); err != nil {
			t.Fatalf("record %d: %v", seq, err)
		}
		return seq
	}
	sel := func(d, provider string) selectionRecord {
		return selectionRecord{Driver: d, Role: "review", Provider: provider, Model: provider + "/same"}
	}
	call := func(id string, admission int64, provider, purpose string, inclusive bool) int64 {
		return add(modelCallRecord{RunID: run, TaskID: id, AdmissionSeq: admission, Inclusive: inclusive,
			ModelUsageKey: localipc.ModelUsageKey{ProviderID: provider, ModelRef: provider + "/same", ModelID: "actual", Purpose: purpose}})
	}
	usage := func(id, purpose string, u providerapi.Usage) {
		add(outputRecord{RunID: run, Event: driver.Event{Type: "usage", TaskID: id, Purpose: purpose, Usage: &u}})
	}
	parent := add(startRecord{RunID: run, Selection: sel("codex", "account"), Binding: sessionBinding{TurnEffort: "high", ExplicitEffort: true,
		Candidate: &profileCandidate{Steps: []candidateStep{{Effort: "low"}}}}})
	main := call(root, parent, "account", "chat", true)
	usage("", "", providerapi.Usage{InputTokens: 2, CacheReadTokens: 8, TotalTokens: 10})
	add(usageBaselineRecord{Total: strictUsage{TotalTokens: 10000}})
	drawing := call(root, parent, "artist", "drawing", true)
	usage("", "image", providerapi.Usage{InputTokens: 90, Reported: providerapi.UsageCacheRead | providerapi.UsageOutput})
	usage(root, "", providerapi.Usage{OutputTokens: 4, ReasoningTokens: 3, TotalTokens: 4})
	admit := func(id, parentID string, parentSeq int64, s selectionRecord) int64 {
		return add(taskAdmissionRecord{RunID: run, TaskID: id, ParentID: parentID, ParentSeq: parentSeq, Selection: s, Binding: sessionBinding{Effort: new("low")}})
	}
	start := func(id string, admission int64) int64 {
		return add(outputRecord{RunID: run, AdmissionSeq: &admission, Event: driver.Event{Type: "task_start", TaskID: id}})
	}
	a := admit(child, root, parent, sel("native", "first"))
	first := start(child, a)
	call(child, a, "first", "subtask", false)
	switched := add(candidateSwitchRecord{RunID: run, TaskID: child, AdmissionSeq: a, Selection: sel("native", "second"),
		Binding: sessionBinding{Candidate: &profileCandidate{Steps: []candidateStep{{Effort: "medium"}}}}})
	call(child, a, "second", "subtask", false)
	usage(child, "", providerapi.Usage{Cost: providerapi.Cost{Currency: "USD", Micros: 1}})
	call(child, a, "writer", "compact", true)
	usage(child, "compact", providerapi.Usage{InputTokens: 2, CacheReadTokens: 6, CacheWriteTokens: 3})
	usage(child, "compact", providerapi.Usage{InputTokens: 7})
	unstarted := admit(grand, child, a, sel("native", "first"))
	again := admit(child, root, parent, sel("claude", "third"))
	resumed := start(child, again)
	call(child, again, "third", "subtask", false)
	add(outputRecord{RunID: run, BackendInterrupted: true, Event: driver.Event{TaskID: child, Type: "task_end", Usage: &providerapi.Usage{OutputTokens: 2, TotalTokens: 2}}})
	add(finishRecord{RunID: run, State: completed})
	if err := b.summarize(t.Context()); err != nil {
		t.Fatal(err)
	}
	page := b.page
	rows, s := page.Rows, page.Summary
	if len(rows) != 7 || s.Calls != 6 || s.UsageReportedCalls != 5 || s.TotalTokensCalls != 2 || *s.TotalTokens != 16 || *s.OutputTokens != 6 || *s.ReasoningTokens != 3 ||
		s.CacheSampleCalls != 2 || s.CacheSampleReadTokens != 8 || s.CacheSampleDenominatorTokens != 100 || s.UnsplitPromptCalls != 1 ||
		s.UncachedInputTokensCalls != 2 || *s.UncachedInputTokens != 92 || s.CacheReadTokensCalls != 2 || *s.CacheWriteTokens != 3 {
		t.Fatalf("wrong coverage or totals: %+v", page)
	}
	if rows[0].Scope != "official" || page.Selection.Effort != "high" || rows[0].FirstCallSeq != main || rows[0].Summary.Calls != 1 || *rows[0].Summary.TotalTokens != 14 ||
		rows[1].FirstCallSeq != drawing || rows[1].Selection != nil || rows[1].Call.ProviderID != "artist" || *rows[1].Summary.OutputTokens != 0 ||
		rows[2].AdmissionSeq != a || rows[2].StartSeq != first || rows[2].Selection.Effort != "low" || rows[2].Selection.ProviderID != "first" ||
		rows[3].AdmissionSeq != a || rows[3].StartSeq != switched || rows[3].Selection.Effort != "medium" || rows[3].Selection.ProviderID != "second" || rows[3].Summary.TotalTokens != nil ||
		rows[4].Selection != nil || rows[4].StartSeq != switched || rows[4].Call.ProviderID != "writer" || rows[4].Summary.CacheReadTokens != nil || rows[4].Summary.UncachedInputTokens != nil ||
		rows[5].AdmissionSeq != unstarted || rows[5].ParentAdmissionSeq != a || rows[5].StartSeq != 0 || rows[5].Call != nil ||
		rows[6].AdmissionSeq != again || rows[6].StartSeq != resumed || rows[6].Summary.Calls != 1 || *rows[6].Summary.TotalTokens != 2 {
		t.Fatalf("attempts merged or attributed to another call: %+v", rows)
	}
	if _, err := packTurnUsage(page); err != nil {
		t.Fatal(err)
	}
}

func TestTurnUsageAuxiliaryAndMissingReports(t *testing.T) {
	for _, d := range []string{"acp", "antigravity"} {
		tree, run := session.NewID(), session.NewID()
		b := newTurnMeter(localipc.TurnUsageParams{TreeID: tree, RunID: run, HeadSeq: 6}, 1)
		s := selectionRecord{Driver: d, Model: "acme/@default", Provider: "acme", Role: "general"}
		key := localipc.ModelUsageKey{ProviderID: "acme", ModelRef: s.Model, ModelID: "live-id", Purpose: "chat"}
		records := []any{
			startRecord{RunID: run, Selection: s, Route: &session.RoutingUsage{ProviderID: "chooser", ModelRef: "chooser/key", ModelID: "key", Purpose: "routing"}},
			modelCallRecord{RunID: run, TaskID: tree, AdmissionSeq: 1, ModelUsageKey: localipc.ModelUsageKey{ProviderID: "summary", ModelRef: "summary/key", ModelID: "key", Purpose: "handoff"}},
			modelMeasureRecord{CallSeq: 2, Usage: strictUsage{TotalTokens: 10}},
			modelCallRecord{RunID: run, TaskID: tree, AdmissionSeq: 1, ModelUsageKey: key},
			finishRecord{RunID: run, State: failed},
		}
		for i, r := range records {
			if err := b.observe(session.TreeEvent{Seq: int64(i + 1)}, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.summarize(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows := b.page.Rows
		if len(rows) != 3 || rows[0].Call.Purpose != "routing" || rows[0].Selection != nil || rows[1].Call.Purpose != "handoff" || *rows[1].Summary.TotalTokens != 10 ||
			rows[2].Call.ModelID != "live-id" || rows[2].Selection.ModelRef != "acme/@default" || rows[2].Summary.TotalTokens != nil ||
			b.page.Summary.UsageReportedCalls != 1 || b.page.Summary.Calls != 3 {
			t.Fatalf("auxiliary attribution: %+v", b.page)
		}
		if _, err := packTurnUsage(b.page); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTurnUsagePagesKeepRunningPrefix(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 80, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	w := driver.TaskWork{Spec: taskSpec(driver.NativeID, driver.Agent), Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
		if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
			return "", err
		}
		return "done", opts.ModelCall("", "", "", false)
	}}
	work := slices.Repeat([]driver.TaskWork{w}, localipc.TurnUsageLimit)
	work[0].Run = func(context.Context, AdmittedNode, driver.TurnOptions) (string, error) {
		return "", errors.New("failed before task_start")
	}
	out, err := root.tasks.Dispatch(root.ctx, work)
	if err != nil || len(out) != len(work) || out[0].Err == nil {
		t.Fatalf("dispatch: %v, %d results", err, len(out))
	}
	p := localipc.TurnUsageParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	got, err := c.TurnUsage(t.Context(), p)
	first := got.TurnUsage
	if err != nil || first.NextOffset != 64 || first.Summary.Calls != 63 || len(first.Rows) != 64 || first.Rows[1].TaskID != out[0].Node.TaskID ||
		first.Rows[1].StartSeq != 0 || first.Rows[1].Selection == nil || first.Rows[1].Call != nil || first.Rows[1].Summary.Calls != 0 {
		t.Fatalf("initial prefix: offset=%d calls=%d rows=%d err=%v", first.NextOffset, first.Summary.Calls, len(first.Rows), err)
	}
	if added, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{w}); err != nil || added[0].Err != nil {
		t.Fatalf("append: %v %v", added, err)
	}
	finish()
	waitTaskLease(t, c, run)
	p.Offset = first.NextOffset
	got, err = c.TurnUsage(t.Context(), p)
	last := got.TurnUsage
	if err != nil || last.State != running || last.NextOffset != 0 || !reflect.DeepEqual(first.Summary, last.Summary) ||
		len(last.Rows) != 1 || last.Rows[0].TaskID != out[63].Node.TaskID {
		t.Fatalf("later appends moved the page: %+v %v", last, err)
	}
	p.HeadSeq = taskTreeView(t, c, run.TreeID).Seq
	got, err = c.TurnUsage(t.Context(), p)
	if err != nil || got.TurnUsage.State != completed || got.TurnUsage.Summary.Calls != 64 || len(got.TurnUsage.Rows) != 2 {
		t.Fatalf("fresh page: %+v %v", got, err)
	}
}

func TestTurnUsagePageBudget(t *testing.T) {
	root := session.NewID()
	s := localipc.TurnUsageSelection{Driver: "native", ProviderID: "p", ModelRef: "p/m", Role: "general"}
	page := localipc.TurnUsagePage{TreeID: root, RunID: session.NewID(), StartSeq: 1, HeadSeq: 1000, Selection: s, State: running}
	for i := range 65 {
		r := localipc.TurnUsageRow{TaskID: root, AdmissionSeq: 1, StartSeq: int64(i + 1), Selection: &s, Scope: "primary"}
		page.Rows = append(page.Rows, r)
	}
	got, err := packTurnUsage(page)
	if err != nil || len(got.TurnUsage.Rows) != 64 || got.TurnUsage.NextOffset != 64 {
		t.Fatalf("page one: %v, %v", got.TurnUsage.NextOffset, err)
	}
	page.Offset = 64
	got, err = packTurnUsage(page)
	if err != nil || len(got.TurnUsage.Rows) != 1 || got.TurnUsage.NextOffset != 0 {
		t.Fatal("missing last page", err)
	}
	page.Offset = math.MaxInt64
	if _, err := packTurnUsage(page); !errors.Is(err, errInvalidHistoryCursor) {
		t.Fatal("offset overflow", err)
	}
	page.Offset = 0
	s.ModelRef = "p/" + strings.Repeat("&", 4090)
	got, err = packTurnUsage(page)
	wire, e := historyFrame(got)
	if err != nil || e != nil || len(wire) > localipc.RootHistoryFrameBytes || len(got.TurnUsage.Rows) >= 64 || got.TurnUsage.NextOffset != int64(len(got.TurnUsage.Rows)) {
		t.Fatalf("escaped frame size %d, offset %d, errors %v %v", len(wire), got.TurnUsage.NextOffset, err, e)
	}
	s.ModelRef = "p/" + strings.Repeat("<", localipc.RootHistoryFrameBytes/6)
	if _, err := packTurnUsage(page); !errors.Is(err, errStorage) {
		t.Fatalf("oversized row: %v", err)
	}
	var totals turnUsageTotals
	if !totals.add(localipc.ModelUsageSummary{Calls: 1, TotalTokens: new(int64(math.MaxInt64))}, false) ||
		totals.add(localipc.ModelUsageSummary{Calls: 1, TotalTokens: new(int64(1))}, false) {
		t.Fatal("token sum overflow")
	}
}
