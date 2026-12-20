package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestTaskModelsDirectoryMatchesAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	models := map[string]any{
		"main":               map[string]string{"id": "private-wire", "name": "private-name", "reasoningEffort": "medium"},
		"hidden-fixture-key": struct{}{}, "private?query": struct{}{},
	}
	want := []string{"test/main"}
	for i := range 67 {
		key := fmt.Sprintf("vendor/%02d", i)
		models[key] = struct{}{}
		want = append(want, "test/"+key)
	}
	// The final three entries cannot fit in a single page even though
	// the count limit would allow them.
	for i := range 3 {
		key := fmt.Sprint("z", i, strings.Repeat("a", 8500))
		models[key] = struct{}{}
		want = append(want, "test/"+key)
	}
	raw, _ := json.Marshal(models)
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/main","provider":{
		"test":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1","apiKey":"fixture-key"},
			"models":%s,"supported_efforts":{"vendor/66":["low","fixture-key","high"]}},
		"pass":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"}},
		"missing":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1","apiKey":"{env:STARSCODE_TEST_MISSING_DIRECTORY_KEY}"},"models":{"private-unavailable":{}}},
		"work":{"driver":"codex","executable":"codex","model_ids":["chat"],"supported_efforts":{"chat":["high"]}},
		"writer":{"driver":"claude","executable":"claude","model_ids":["vendor/chat"]}},
		"chat":%s}`, raw, schedulerChat(1, 1, 8, 0)))
	c, listener, calls := startTaskTreeCore(t, config, worktreeFixtureLog(t, config), session.NewMemory())
	start, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SubagentModel: new("test/vendor/01")})
	defer finish()
	before := taskTreeView(t, c, start.TreeID).Seq
	if root.tasks.ListModels == nil {
		t.Fatal("missing list_models callback on eligible root")
	}
	read := func(args driver.ListModelsArguments) []string {
		t.Helper()
		var refs []string
		for {
			data, err := root.tasks.ListModels(root.ctx, args)
			var page taskModelPage
			if err != nil || len(data) > 24<<10 || json.Unmarshal([]byte(data), &page) != nil || page.Models == nil || len(page.Models) > 64 {
				t.Fatalf("invalid model page at %d: length=%d err=%v", args.Offset, len(data), err)
			}
			for _, hidden := range []string{"fixture-key", "private", "127.0.0.1", "baseURL", "apiKey", "executable", "STARSCODE_TEST"} {
				if strings.Contains(data, hidden) {
					t.Fatal("model page leaked private configuration")
				}
			}
			for _, item := range page.Models {
				backend, efforts := driver.NativeID, []string{}
				switch item.Model {
				case "test/vendor/66":
					efforts = []string{"low", "high"}
				case "work/chat":
					backend, efforts = "codex", []string{"high"}
				case "writer/vendor/chat":
					backend = "claude"
				}
				if item.Driver != backend || item.Efforts == nil || !slices.Equal(item.Efforts, efforts) {
					t.Fatalf("unexpected driver or efforts at index %d", len(refs))
				}
				refs = append(refs, item.Model)
			}
			if page.NextOffset == 0 {
				return refs
			}
			if page.NextOffset != len(refs) || page.NextOffset <= args.Offset || len(refs) > len(want)+2 ||
				args.Offset == 0 && page.NextOffset != 64 {
				t.Fatalf("invalid cursor %d after %d", page.NextOffset, args.Offset)
			}
			args.Offset = page.NextOffset
		}
	}
	for _, args := range []driver.ListModelsArguments{{}, {Kind: driver.RoleExplore}, {Worktree: true}} {
		expected := want
		if args == (driver.ListModelsArguments{}) {
			expected = append(slices.Clone(want), "work/chat", "writer/vendor/chat")
		}
		if refs := read(args); !slices.Equal(refs, expected) {
			t.Fatalf("wrong eligible or sorted references for %+v: got %d, want %d", args, len(refs), len(expected))
		}
	}
	for _, args := range []driver.ListModelsArguments{{Kind: driver.RoleWeb}, {Kind: driver.RoleExplore, Worktree: true}} {
		if len(read(args)) != 0 {
			t.Fatalf("disallowed request had eligible targets: %+v", args)
		}
	}
	for _, tc := range []struct {
		fields string
		code   driver.SelectionError
	}{
		{`"model":"pass/forged?key"`, driver.InvalidSelection},
		{`"model":"work/forged"`, driver.UnknownModel},
		{`"model":"writer/forged"`, driver.UnknownModel},
		{`"model":"test/hidden-fixture-key"`, driver.UnknownModel},
		{`"model":"test/vendor/66","effort":"fixture-key"`, driver.InvalidSelection},
		{`"model":"test/main","effort":"medium"`, driver.InvalidSelection},
		{`"effort":"high"`, driver.InvalidSelection},
		{`"model":"work/chat","kind":"explore"`, driver.StrictPlanUnsupported},
		{`"model":"work/chat","worktree":true`, driver.PermissionUnsupported},
	} {
		work, err := driver.ParseHostedTask([]byte(`{"prompt":"check",`+tc.fields+`}`), false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = root.tasks.Admit(root.ctx, work.Spec)
		if !errors.Is(err, localipc.CommandError(tc.code)) {
			t.Fatalf("choice %s: %v, want %s", tc.fields, err, tc.code)
		}
	}
	if taskTreeView(t, c, start.TreeID).Seq != before {
		t.Fatal("a directory read or refused choice created a child event")
	}
	if node, err := root.tasks.Admit(root.ctx, NodeSpec{}); err != nil || node.Selection.Model != "test/vendor/01" {
		t.Fatalf("turn child model: %+v, %v", node, err)
	}
	for _, model := range []string{"pass/forged", "test/private-wire"} {
		if node, err := root.tasks.Admit(root.ctx, NodeSpec{Selection: driver.Selection{Model: model}}); err != nil || node.Selection.Model != model {
			t.Fatalf("manual Native model %q: %+v, %v", model, node, err)
		}
	}
	node, err := root.tasks.Admit(root.ctx, NodeSpec{Selection: driver.Selection{Model: "test/vendor/66"}, Effort: new("high")})
	if err != nil || node.Selection.Driver != driver.NativeID || node.Selection.Model != "test/vendor/66" ||
		node.Effort == nil || *node.Effort != "high" || node.Selection.Permission&driver.Task != 0 {
		t.Fatalf("later page selection failed: %v", err)
	}
	finish()
	awaitTurn(t, listener, start, completed)
	if data, err := root.tasks.ListModels(t.Context(), driver.ListModelsArguments{}); err != driver.TaskParentMismatch || data != "" {
		t.Fatal("stale invocation retained model discovery")
	}
}

func TestNativeTaskEffortParallelAndFrozenResume(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	const claim = `{"driver":"fake","model":"wrong/model","effort":"fake"}`
	var mu sync.Mutex
	seen := map[string]int{}
	both := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			selectionWireRequest
			Effort *string `json:"reasoning_effort"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 3 {
			t.Error("missing Native request or messages")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if req.Model == "root" {
			if req.Effort != nil || !hasSchedulerTool(req.selectionWireRequest, "task") || !hasSchedulerTool(req.selectionWireRequest, "list_models") {
				t.Error("root inherited child effort or lost discovery")
			}
			switch {
			case last.Role == providerapi.RoleTool:
				writeSelectionReply(w, "done")
			case last.Content == "start":
				writeSelectionReply(w, "",
					worktreeTool("list_models", "initial", `{}`),
					worktreeTask("default", `{"prompt":"inherit","independent":true}`),
					worktreeTask("explicit", `{"prompt":"high","model":"test/vendor/m","effort":"high","independent":true}`),
					worktreeTask("empty", `{"prompt":"omit","model":"test/empty","independent":true}`))
			default:
				ids := strings.Fields(last.Content)
				if len(ids) != 3 {
					t.Error("missing committed child IDs")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				writeSelectionReply(w, "",
					worktreeTool("list_models", "full", `{}`),
					worktreeTask("rebind", fmt.Sprintf(`{"prompt":"never","task_id":%q,"effort":"medium"}`, ids[0])),
					worktreeTask("again", fmt.Sprintf(`{"prompt":"again","task_id":%q}`, ids[0])),
					worktreeTask("high-again", fmt.Sprintf(`{"prompt":"high-again","task_id":%q}`, ids[1])),
					worktreeTask("empty-again", fmt.Sprintf(`{"prompt":"empty-again","task_id":%q}`, ids[2])))
			}
			return
		}
		if last.Role != providerapi.RoleUser || !hasSchedulerTool(req.selectionWireRequest, "task") || !hasSchedulerTool(req.selectionWireRequest, "list_models") {
			t.Error("unexpected child input or default-depth permissions")
		}
		model, want := "wire-child", "low"
		switch last.Content {
		case "high", "high-again":
			want = "high"
		case "omit", "empty-again":
			model, want = "empty", ""
		case "inherit", "again":
		default:
			t.Errorf("unexpected child %q", last.Content)
		}
		if req.Model != model || (req.Effort == nil) != (want == "") || req.Effort != nil && *req.Effort != want {
			t.Errorf("wrong model or transmitted effort for %s", last.Content)
		}
		mu.Lock()
		seen[last.Content]++
		if last.Content == "inherit" || last.Content == "high" {
			if seen["inherit"]+seen["high"] == 2 {
				close(both)
			}
			mu.Unlock()
			select {
			case <-both:
			case <-time.After(5 * time.Second):
				t.Error("same-model children did not run concurrently")
			}
		} else {
			mu.Unlock()
		}
		writeSelectionReply(w, claim)
	}))
	defer server.Close()
	var tree *string
	var ids []string
	input := "start"
	for generation, preference := range []string{"low", "medium"} {
		empty := `{}`
		if generation == 1 {
			empty = `{"reasoningEffort":"medium"}`
		}
		writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/root","models":{"subagent":"test/vendor/m"},
			"provider":{"test":{"protocol":"openai-chat","options":{"baseURL":%q},
				"models":{"root":{},"vendor/m":{"id":"wire-child","reasoningEffort":%q},"empty":%s},
				"supported_efforts":{"vendor/m":["low","medium","high"]}}},
			"chat":{"task":{"max_tree_nodes":4,"max_concurrency":2},"compaction":{"enabled":false},"web":{"enabled":false},"skills":{"enabled":false}},
			"mcp":{"enabled":false}}`, server.URL, preference, empty))
		log, listener := worktreeFixtureLog(t, config), newTestListener()
		c := startTestCore(t, config, listener, log, openNative)
		run := worktreeStart(t, c, dir, input, tree)
		awaitTurn(t, listener, run, completed)
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		rows, _ := worktreeRows(t, log, run.TreeID)
		if len(rows) != 3*(generation+1) {
			t.Fatalf("unexpected number of child admissions: %d", len(rows))
		}
		results := worktreeResults(t, nativeV2Store(t, config), run.TreeID)
		keys := []string{"default", "explicit", "empty"}
		if generation == 0 {
			var page taskModelPage
			if json.Unmarshal([]byte(results["initial"]), &page) != nil || len(page.Models) != 3 {
				t.Fatal("initial directory did not contain the three configured targets")
			}
		} else {
			keys = []string{"again", "high-again", "empty-again"}
			if results["full"] != `{"models":[]}` || worktreeResultBody(t, results["rebind"])["error"] != string(driver.BindingMismatch) {
				t.Fatal("full tree advertised new targets or allowed effort rebinding")
			}
		}
		for i, key := range keys {
			body := worktreeResultBody(t, results[key])
			row := rows[generation*3+i]
			if generation == 0 {
				ids = append(ids, row.TaskID)
			}
			model, effort := []string{"test/vendor/m", "test/vendor/m", "test/empty"}[i], []string{"low", "high", ""}[i]
			value, present := body["effort"]
			if row.Binding.Candidate != nil || row.Binding.Effort == nil || *row.Binding.Effort != effort ||
				row.TaskID != ids[i] || body["task_id"] != ids[i] || body["driver"] != driver.NativeID ||
				body["model"] != model || !present || value != effort || body["result"] != claim || body["error"] != "" {
				t.Fatalf("incorrect binding or receipt for %s", key)
			}
		}
		tree, input = &run.TreeID, strings.Join(ids, " ")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, prompt := range []string{"inherit", "high", "omit", "again", "high-again", "empty-again"} {
		if seen[prompt] != 1 {
			t.Errorf("child %s ran %d times", prompt, seen[prompt])
		}
	}
}

func TestNativeTaskCandidateReceipts(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	p := treeProfileTemplate(agentprofile.Planet, "Review only the delegated input.")
	p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/first", Effort: "low"}
	p.Fallbacks = []agentprofile.Binding{{Driver: driver.NativeID, Model: "test/second", Effort: "high"}}
	ref, _ := json.Marshal(writeChildProfile(t, config, driver.GlobalScope, p))
	task := func(key string) providerapi.ToolCall {
		return worktreeTask(key, fmt.Sprintf(`{"prompt":%q,"profile_ref":%s}`, key, ref))
	}
	var mu sync.Mutex
	var attempts []string
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		if req.Model == "root" {
			if last.Role == providerapi.RoleUser {
				writeSelectionReply(w, "", task("switch"), task("exhaust"), task("late"))
			} else {
				writeSelectionReply(w, "done")
			}
			return
		}
		mu.Lock()
		attempts = append(attempts, input+"/"+req.Model)
		mu.Unlock()
		if len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, "StarsCode subagent.") ||
			!strings.Contains(req.Messages[1].Content, `"model":"test/`+req.Model+`"`) {
			t.Error("child identity did not follow its selected candidate")
		}
		switch {
		case input == "switch" && req.Model == "second":
			writeSelectionReply(w, "success")
		case input == "late" && last.Role == providerapi.RoleUser:
			writeSelectionReply(w, "", worktreeTool("list_models", "lookup", `{}`))
		default:
			if input == "late" {
				var page taskModelPage
				if last.ToolCallID != "lookup" || json.Unmarshal([]byte(last.Content), &page) != nil || len(page.Models) != 3 {
					t.Error("late refusal did not follow a completed directory lookup")
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
		}
	})
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/root","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":%q},"models":{"root":{},"first":{},"second":{}}}},"chat":%s,"mcp":{"enabled":false}}`,
		server.URL, taskTreeChat(2, 8, 16)))
	log, listener := worktreeFixtureLog(t, config), newTestListener()
	c := startTestCore(t, config, listener, log, openNative)
	run := worktreeStart(t, c, dir, "root", nil)
	awaitTurn(t, listener, run, completed)
	results := worktreeResults(t, nativeV2Store(t, config), run.TreeID)
	query := localipc.TurnUsageParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	page, err := c.TurnUsage(t.Context(), query)
	if err != nil || page.TurnUsage.Summary.Calls != 8 {
		t.Fatalf("candidate calls: %+v %v", page, err)
	}
	checkSessionModel(t, c, query, "test/root")
	for _, key := range []string{"switch", "exhaust", "late"} {
		body := worktreeResultBody(t, results[key])
		model, effort := "test/second", "high"
		if key == "late" {
			model, effort = "test/first", "low"
		}
		if body["task_id"] == "" || body["driver"] != driver.NativeID || body["model"] != model || body["effort"] != effort ||
			key == "switch" && (body["result"] != "success" || body["error"] != "") ||
			key == "exhaust" && body["error"] != "http_rate_limit" ||
			key == "late" && body["error"] != "http_rate_limit" {
			t.Errorf("wrong candidate receipt for %s: %v", key, body)
		}
		var rows []localipc.TurnUsageRow
		for _, row := range page.TurnUsage.Rows {
			if row.TaskID == body["task_id"] {
				rows = append(rows, row)
			}
		}
		if key == "late" {
			if len(rows) != 1 || rows[0].Summary.Calls != 2 || rows[0].Selection.Effort != "low" {
				t.Fatalf("calls in same attempt: %+v", rows)
			}
		} else if len(rows) != 2 || rows[0].AdmissionSeq != rows[1].AdmissionSeq || rows[0].StartSeq >= rows[1].StartSeq ||
			rows[0].Selection.Effort != "low" || rows[1].Selection.Effort != "high" || rows[0].Call.ModelRef != "test/first" || rows[1].Call.ModelRef != model {
			t.Fatalf("calls across candidate switch: %+v", rows)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(attempts, []string{"switch/first", "switch/second", "exhaust/first", "exhaust/second", "late/first", "late/first"}) {
		t.Fatalf("unexpected candidate switch, retry or default fallback: %v", attempts)
	}
}
