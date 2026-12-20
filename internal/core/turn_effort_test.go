package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestTurnEffortSnapshotAndColdResume(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	arrived := make(chan string, 4)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			selectionWireRequest
			Effort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Error("missing Native request", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		prompt := req.Messages[len(req.Messages)-1].Content
		if req.Model != "wire" || req.Effort != prompt {
			t.Errorf("model %q effort %q, want wire / %q", req.Model, req.Effort, prompt)
		}
		arrived <- prompt
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		writeSelectionReply(w, "ok")
	}))
	defer server.Close()
	defer unblock()
	// A local endpoint's placeholder key can also occur in the model name.
	// Neither inheriting nor overriding the effort publishes a new model name.
	configure := func(preference string) {
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/vendor/key","provider":{
            "test":{"protocol":"openai-chat","options":{"baseURL":%q,"apiKey":"vendor"},
                "models":{"vendor/key":{"id":"wire","reasoningEffort":%q},"other":{"id":"wire","reasoningEffort":"high"}},
                "supported_efforts":{"vendor/key":["low","high"]}}},
            "chat":{"task":{"max_concurrency":2},"compaction":{"enabled":false},"web":{"enabled":false},"skills":{"enabled":false}},
            "mcp":{"enabled":false}}`, server.URL, preference))
	}
	open := func() (*Core, *testListener, *localipc.Client) {
		l := newTestListener()
		c := startTestCore(t, config, l, historyDiskLog(t, config), openNative)
		return c, l, versionedPeer(t, l, localipc.GroupCore)
	}
	configure("medium")
	c, l, peer := open()
	if !slices.Contains(peer.Negotiated().Capabilities, localipc.GroupCore) {
		t.Fatal("Core did not offer turn_effort")
	}
	for i, p := range []localipc.StartTurnParams{
		{Effort: new("")}, {Effort: new("medium")}, {Effort: new("high"), Model: new("test/other")},
	} {
		p.Workspace, p.Input = dir, "rejected"
		id := fmt.Sprintf("reject-%d", i)
		handoffWireError(t, callWire(t, peer, id, "start_turn", p), id, "invalid_selection")
	}
	start := func(key string) localipc.StartTurnResult {
		return handoffStart(t, peer, key, localipc.StartTurnParams{Workspace: dir, Input: key, Effort: &key})
	}
	low, high := start("low"), start("high")
	for range 2 {
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("same-model turns did not overlap")
		}
	}
	unblock()
	for _, run := range []localipc.StartTurnResult{low, high} {
		handoffFinish(t, c, l, run, completed)
	}
	p := localipc.RootViewParams{TreeID: high.TreeID, Workspace: dir}
	view := rootViewWire(t, peer, p)
	if view.Effort != "high" || view.EffortLocked == nil || *view.EffortLocked {
		t.Fatal("wrong ordinary effort or lock")
	}
	reconnected := versionedPeer(t, l, localipc.GroupCore)
	if v := rootViewWire(t, reconnected, p); v.Effort != view.Effort || v.EffortLocked == nil || *v.EffortLocked {
		t.Fatal("reconnected core lost effort or lock")
	}
	resume := handoffStart(t, reconnected, "resume-default", localipc.StartTurnParams{Workspace: dir, SessionID: &low.TreeID, Input: "medium"})
	handoffFinish(t, c, l, resume, completed)
	if got := rootViewWire(t, peer, localipc.RootViewParams{Workspace: dir, TreeID: low.TreeID}); got.Effort != "medium" {
		t.Fatal("explicit value leaked to the next turn")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	configure("low")
	c, l, peer = open()
	if v := rootViewWire(t, peer, p); v.Effort != "high" {
		t.Fatal("cold view guessed effort from current preferences")
	}
	resume = handoffStart(t, peer, "resume-cold", localipc.StartTurnParams{Workspace: dir, SessionID: &high.TreeID, Input: "low"})
	handoffFinish(t, c, l, resume, completed)
	if v := rootViewWire(t, peer, p); v.Effort != "low" {
		t.Fatal("cold continuation retained a one-turn override")
	}
}

func TestTurnEffortCatalogGatesAndRemoval(t *testing.T) {
	dir, l := configHome(t), newTestListener()
	c := startTestCore(t, dir, l, nil, memoryFactory)
	plain := versionedPeer(t, l, localipc.GroupCore)
	peer := versionedPeer(t, l, localipc.GroupProfiles)
	fields := providerconfig.Fields{"driver": "codex", "executable": "codex", "model_ids": []string{"vendor/m", "other"},
		"supported_efforts": map[string][]string{"vendor/m": {"high", "low"}, "other": {"minimal"}}}
	init := localipc.ConfigInitParams{ExpectedRevision: currentView(t, c).SavedRevision, Main: "work/vendor/m",
		Provider: providerconfig.NewProvider{ID: "work", Fields: fields}}
	if err := plain.Send("init", localipc.ConfigInit, init); err != (localipc.Error{RequestID: "init", Code: "unsupported_command"}) {
		t.Fatal("unnegotiated configuration write", err)
	}
	resultWire[localipc.ConfigWriteResult](t, callWire(t, peer, "init", localipc.ConfigInit, init), "init")
	check := func(client *localipc.Client, want []string) {
		t.Helper()
		view := resultWire[localipc.ConfigGetResult](t, callWire(t, client, "get", localipc.ConfigGet, localipc.ConfigGetParams{ProviderID: "work"}), "get")
		if !slices.Equal(view.Config.Provider.SupportedEfforts["vendor/m"], want) {
			t.Fatal("incorrect config_get projection")
		}
		for _, source := range []string{"saved", "running"} {
			page := resultWire[localipc.ConfigCatalogResult](t, callWire(t, client, "catalog", localipc.ConfigCatalog, localipc.ConfigCatalogParams{View: source}), "catalog")
			found := false
			for _, item := range page.Catalog.Items {
				if item.Model == "work/vendor/m" {
					found = true
					if !slices.Equal(item.Efforts, want) {
						t.Fatalf("wrong %s catalog efforts: %v", source, item.Efforts)
					}
				}
			}
			if !found {
				t.Fatal("missing bound model")
			}
		}
	}
	check(peer, []string{"high", "low"})
	check(versionedPeer(t, l, localipc.GroupProfiles), []string{"high", "low"})
	apply := func(id string, fields providerconfig.Fields) {
		p := localipc.ConfigApplyParams{ExpectedRevision: currentView(t, c).SavedRevision, Ops: []providerconfig.Operation{{Op: "put_provider", ProviderID: "work", Fields: fields}}}
		resultWire[localipc.ConfigWriteResult](t, callWire(t, peer, id, localipc.ConfigApply, p), id)
	}
	apply("refresh", providerconfig.Fields{"supported_efforts": map[string][]string{"vendor/m": {"medium"}}})
	check(peer, []string{"medium"})
	apply("same-scope", providerconfig.Fields{"auth_mode": "isolated"})
	check(peer, []string{"medium"})
	apply("change-scope", providerconfig.Fields{"auth_mode": "local"})
	check(peer, nil)
	apply("replace", providerconfig.Fields{"auth_mode": "isolated", "supported_efforts": map[string][]string{"vendor/m": {"low"}}})
	check(peer, []string{"low"})
	apply("remove", providerconfig.Fields{"model_ids": []string{"other"}})
	check(peer, nil)
}

func TestTurnEffortHandoffDigestAndDelivery(t *testing.T) {
	f := newHandoffCase(t, nil)
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"test/start","provider":{
        "test":{"options":{"baseURL":%q},"models":{"start":{"reasoningEffort":"medium"}}},
        "work":{"driver":"codex","executable":%q,"model_ids":["vendor/m"],
            "model_efforts":{"vendor/m":"low"},"supported_efforts":{"vendor/m":["low","high"]}}},
        "mcp":{"enabled":true},"chat":%s}`, f.url, f.program, schedulerChat(1, 2, 12, 0)))
	c, l, _ := f.open(t, f.log)
	open := func() *localipc.Client {
		return versionedPeer(t, l, localipc.GroupCore)
	}
	peer := open()
	source := handoffStart(t, peer, "source", f.nativeParams("source", nil))
	handoffFinish(t, c, l, source, completed)
	p := localipc.RootViewParams{Workspace: f.work, TreeID: source.TreeID}
	to := f.switchParams(source.TreeID, "codex", "work/vendor/m", nil)
	to.Effort = new("medium")
	handoffWireError(t, callWire(t, peer, "invalid", localipc.PrepareHandoff, to), "invalid", "invalid_selection")
	to.Effort = new("low")
	explicit := handoffPrepare(t, peer, to)
	to.Effort = nil
	if inherited := handoffPrepare(t, peer, to); inherited.ConfirmationSHA256 == explicit.ConfirmationSHA256 {
		t.Fatal("explicit effort and inheritance shared a confirmation")
	}
	for i, behavior := range []string{"handoff-lost-ack", "failed"} {
		f.setBehavior(t, behavior)
		to.Effort = new("high")
		preview := handoffPrepare(t, peer, to)
		params := confirmedHandoff(to, preview, "next")
		for j, value := range []*string{nil, new("low")} {
			params.Effort = value
			id := fmt.Sprintf("tamper-%d-%d", i, j)
			handoffWireError(t, callWire(t, peer, id, "start_turn", params), id, "invalid_handoff")
		}
		if countMethod(f.methods(t), "thread/start") != i {
			t.Fatal("modified effort opened a target")
		}
		params.Effort = to.Effort
		id := fmt.Sprintf("target-%d", i)
		run := handoffStart(t, peer, id, params)
		handoffFinish(t, c, l, run, failed)
		assertHandoffBinding(t, handoffQueryRun(t, peer, run), preview.Source.Selection, i == 1)
		view := rootViewWire(t, peer, p)
		if i == 0 && view.Effort != "medium" || i == 1 && view.Effort != "high" {
			t.Fatal("wrong effort across delivery boundary")
		}
		query := localipc.TurnUsageParams{Workspace: f.work, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: view.HeadSeq}
		usage, err := c.TurnUsage(t.Context(), query)
		page := usage.TurnUsage
		if err != nil || page.State != failed || page.HandoffState != view.HandoffState || page.Selection.ModelRef != view.Selection.Model ||
			page.Selection.Effort != view.Effort || len(page.Rows) == 0 || page.Rows[0].Selection.ModelRef != "work/vendor/m" || page.Rows[0].Selection.Effort != "high" {
			t.Fatalf("handoff target and effective binding: %+v %v", page, err)
		}
		checkSessionModel(t, c, query, view.Selection.Model)
		// Neither completion nor a later receipt may change the admission snapshot.
		query.HeadSeq = view.StartSeq
		usage, err = c.TurnUsage(t.Context(), query)
		page = usage.TurnUsage
		if err != nil || page.State != running || page.HandoffState != localipc.HandoffPending || page.Selection.ModelRef != "test/start" ||
			page.Selection.Effort != "medium" || len(page.Rows) != 1 || page.Rows[0].Call != nil || page.Rows[0].Selection.ModelRef != "work/vendor/m" {
			t.Fatalf("handoff prefix changed after settlement: %+v %v", page, err)
		}
		if i == 0 {
			handoffWireError(t, callWire(t, peer, "uncertain", localipc.PrepareHandoff, to), "uncertain", string(driver.HandoffUnconfirmed))
			source = handoffStart(t, peer, "other-source", f.nativeParams("second source", nil))
			handoffFinish(t, c, l, source, completed)
			p.TreeID, to.TreeID = source.TreeID, source.TreeID
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = open()
	if v := rootViewWire(t, peer, p); v.Effort != "high" {
		t.Fatal("applied effort lost on replay")
	}
	f.setBehavior(t, "")
	resume := handoffStart(t, peer, "resume", f.nativeParams("continue", &source.TreeID))
	handoffFinish(t, c, l, resume, completed)
	var efforts []string
	for _, event := range f.trace(t) {
		if event.Method == "turn/start" {
			efforts = append(efforts, event.Effort)
		}
	}
	if !slices.Equal(efforts, []string{"high", "high", "low"}) {
		t.Fatalf("Codex effort drift or duplicate delivery: %v", efforts)
	}
}
