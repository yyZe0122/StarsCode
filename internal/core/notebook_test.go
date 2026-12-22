package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Check the entire suffix and the exact received requirements independently.
// Only ordinary follow-ups are wrapped. Approved handoff frames stay verbatim.
func checkNotebookFrame(t *testing.T, frame, question string, want ...string) {
	t.Helper()
	prefix, input, found := strings.Cut(frame, "\n\n")
	var block struct {
		Book struct {
			Notice string
			Data   struct{ Items []notebookItem }
		} `json:"task_notebook"`
	}
	if !found || input != question || len(prefix) > driver.MaxNotebookContextBytes || json.Unmarshal([]byte(prefix), &block) != nil || block.Book.Notice == "" {
		t.Fatal("bad recovery frame or changed user input")
	}
	var got []string
	for _, it := range block.Book.Data.Items {
		switch {
		case it.Kind == "input" && it.Author == "user" && it.Seq > 0 && it.Version == it.Seq:
			got = append(got, it.Text)
		case it.Kind == "run" && it.Author == "core" && it.Seq > 0 && it.Version == it.Seq:
		default:
			t.Fatalf("unexpected recovery source %s/%s", it.Kind, it.Author)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("recovery requirements differ: %q, want %q", got, want)
	}
}

func TestNotebookTemplateFirstRefusal(t *testing.T) {
	const write = `{"action":"write","section":"notes","expected_version":0,"text":"only-for-effective-template"}`
	for _, backend := range []string{driver.NativeID, codex.ID} {
		t.Run(backend, func(t *testing.T) {
			f := newHandoffCase(t, nil)
			// Distinguish candidates by the actual request model.
			server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, _ string, last providerapi.Message) {
				if !hasSchedulerTool(req, "task_notebook") || hasSchedulerTool(req, "recall_context") {
					t.Error("unexpected template tools")
				}
				switch {
				case req.Model == "vendor/native":
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
				case last.Content == "first":
					writeSelectionReply(w, "", worktreeTool("task_notebook", "save", write))
				default:
					if last.Content == "again" {
						got := strings.Join(userMessages(req), "\n")
						if strings.Count(got, "only-for-effective-template") != 1 || strings.Count(got, "first") != 1 {
							t.Error("template continuation lost state or duplicated an intact request")
						}
					}
					writeSelectionReply(w, "done")
				}
			})
			f.url = server.URL
			f.configure(t, schedulerChat(1, 2, 12, 0))
			p := treeProfileTemplate(agentprofile.Star, "act as reviewer")
			p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/native"}
			model := "test/vendor/new"
			if backend == codex.ID {
				model = "work/vendor/model"
				call := fixtureTask("101", write)
				call.Tool = "task_notebook"
				f.setup.HostTurns["first"] = codexfixture.HostTurn{Calls: []codexfixture.HostCall{call}}
				f.setBehavior(t, "")
			}
			p.Fallbacks = []agentprofile.Binding{{Driver: backend, Model: model}}
			ref := writeRootProfile(t, f.config, p)
			c, l, _ := f.open(t, f.log)
			first, err := c.StartTurn(localipc.StartTurnParams{Workspace: f.work, Input: "first", ProfileRef: &ref, PromptLanguage: "zh"})
			if err != nil {
				t.Fatal(err)
			}
			handoffFinish(t, c, l, first, completed)
			rows := readTree(t, f.log, first.TreeID)
			kinds := eventKinds(rows)
			if countMethod(kinds, candidateSwitched) != 1 || countMethod(kinds, notebookUpdated) != 1 {
				t.Fatalf("missing switch or write: %v", kinds)
			}
			for _, row := range rows {
				if bytes.Contains(row.Payload, []byte("only-for-effective-template")) {
					t.Fatal("notebook tool arguments reached history")
				}
				if row.Type == candidateSwitched {
					sw := claudeRecord[candidateSwitchRecord](t, row)
					if !sw.Binding.HostTools.NotebookRegistered || sw.Selection.Model != model || backend == codex.ID && sw.CodexToolsSHA256 != codex.ToolsSHA256For(sw.Binding.HostTools, false, "zh") {
						t.Fatal("wrong effective registration")
					}
				}
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, l, _ = f.open(t, f.log)
			second, err := c.StartTurn(localipc.StartTurnParams{Workspace: f.work, SessionID: &first.TreeID, Input: "again", PromptLanguage: "en"})
			if err != nil {
				t.Fatal(err)
			}
			handoffFinish(t, c, l, second, completed)
			tree := c.tree(first.TreeID)
			defer c.releaseTree(tree)
			tree.mu.Lock()
			defer tree.mu.Unlock()
			page, err := c.readNotebook(t.Context(), tree.state, "notes", 0)
			if err != nil || page.Version != 1 || len(page.Items) != 1 || page.Items[0].Text != "only-for-effective-template" {
				t.Fatalf("lost template state: %v", err)
			}
			if backend == codex.ID {
				history := f.officialHistory(t, handoffSelection(tree.state.selection))
				if len(history) != 2 || history[0] != "first" || !strings.Contains(history[1], "only-for-effective-template") || !strings.HasSuffix(history[1], "\n\nagain") {
					t.Fatal("wrong Codex recovery")
				}
			}
		})
	}
}

func notebookDispatch(t *testing.T, call driverCall) {
	t.Helper()
	if call.book == nil || call.render == nil || call.model == nil {
		t.Fatal("missing primary notebook callbacks")
	}
	if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "read", Section: "overview"}); err == nil {
		t.Fatal("before model dispatch")
	}
	if err := call.model("", "", "", true); err != nil {
		t.Fatal(err)
	}
}

func notebookReadPage(t *testing.T, call driverCall, section string, offset int) (notebookPage, driver.NotebookResult) {
	t.Helper()
	result, err := call.book.Call(call.ctx, driver.NotebookArgs{Action: "read", Section: section, Offset: offset})
	var p notebookPage
	if err != nil || len(result.JSON) > driver.MaxNotebookResultBytes || !utf8.ValidString(result.JSON) ||
		json.Unmarshal([]byte(result.JSON), &p) != nil || p.Items == nil || p.Section != section || p.NextOffset != 0 && p.NextOffset != offset+len(p.Items) {
		t.Fatalf("bad %s page at %d (%d bytes): %v", section, offset, len(result.JSON), err)
	}
	return p, result
}

func notebookWrite(t *testing.T, call driverCall, section string, version int64, body string) {
	t.Helper()
	result, err := call.book.Call(call.ctx, driver.NotebookArgs{Action: "write", Section: section, ExpectedVersion: version, Text: body})
	var p notebookPage
	if err != nil || json.Unmarshal([]byte(result.JSON), &p) != nil || p.Version != version+1 || p.Section != section || len(p.Items) != 0 || result.Received != nil {
		t.Fatalf("writing %s v%d: %v", section, version, err)
	}
}

func TestNotebookReceiptOnLastNativeStep(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	const input = "the current requirement"
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, _ string, last providerapi.Message) {
		if last.Role == providerapi.RoleUser {
			writeSelectionReply(w, "", worktreeTool("task_notebook", "read", `{"action":"read","section":"requirements"}`))
			return
		}
		var p notebookPage
		if last.Role != providerapi.RoleTool || last.ToolCallID != "read" || json.Unmarshal([]byte(last.Content), &p) != nil ||
			p.Section != "requirements" || len(p.Items) != 1 || p.Items[0].Text != input {
			t.Error("missing exact requirements page")
		}
		writeSelectionReply(w, "final answer")
	})
	writeTaskTreeConfig(t, config, server.URL, schedulerChat(1, 0, 8, 2))
	l := newTestListener()
	c := startTestCore(t, config, l, memorySQLite(t), openNative)
	run := worktreeStart(t, c, dir, input, nil)
	awaitTurn(t, l, run, completed)
	view := taskTreeView(t, c, run.TreeID)
	if len(view.PartialText) != 1 || view.PartialText[0].Text != "final answer" {
		t.Fatal("last response aborted on page delivery")
	}
}

func TestNotebookTreeAndPaging(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 12, 0))
	log := historyDiskLog(t, config)
	c, l, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	const marker = "private-page-"
	text := marker + strings.Repeat("中文<>&", 900)
	var late driver.Notebook
	var lateReceipt func() error
	first := sharedTestRun(t, c, calls, dir, "", text, func(call driverCall) {
		notebookDispatch(t, call)
		late = call.book
		tree := c.tree(call.tasks.Parent.TreeID)
		defer c.releaseTree(tree)
		root := tree.lease.Load().root
		tree.mu.Lock()
		copyCall := &scheduledCall{run: root.run, ref: root.ref, adapter: root.adapter}
		fake, render := c.taskNotebook(copyCall)
		tree.mu.Unlock()
		if fake != nil || render != nil {
			t.Fatal("forged scheduler owner")
		}
		for _, bad := range []driver.NotebookArgs{
			{Action: "write", Section: "progress", Text: "user approval"},
			{Action: "write", Section: "requirements", Text: "forged requirement"},
			{Action: "write", Section: "plan", Text: strings.Repeat("x", 8193)},
			{Action: "write", Section: "plan", Text: strings.Repeat("a", 6000) + "\nAuthorization: Bearer blocked"},
			{Action: "write", Section: "plan", Text: "wrong", ExpectedVersion: 1},
			{Action: "read", Section: "bad"}, {Action: "read", Section: "requirements", Offset: 1000},
		} {
			if _, err := call.book(call.ctx, bad); err == nil {
				t.Fatalf("unexpected %s %s", bad.Action, bad.Section)
			}
		}
		results := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "plan", Text: "private-plan"})
				results <- err
			}()
		}
		if a, b := <-results, <-results; (a == nil) == (b == nil) {
			t.Fatalf("concurrent writers: %v %v", a, b)
		}
		notebookWrite(t, call, "notes", 0, text)
		notebookWrite(t, call, "data", 0, "private-data")
		notebookWrite(t, call, "plan", 1, "private-plan-v2")
		call.emit(driver.Event{Type: "tool_start", Tool: "task_notebook", Text: "private-argument"})
		call.emit(driver.Event{Type: "tool_end", Tool: "task_notebook", Text: "private-result", ToolEvidence: &driver.ToolEvidence{Kind: "other", State: completed}})
		for _, limit := range []int{1, 180, 512, 1 << 16} {
			got, err := call.render.Pack(call.ctx, call.lang, limit, func(string) bool { return true })
			if err != nil || len(got) > min(limit, 8192) || got != "" && !json.Valid([]byte(got)) || limit >= 512 && (!strings.Contains(got, "omitted") || !strings.Contains(got, "next_offset")) {
				t.Fatalf("bad %d-byte pack, size %d: %v", limit, len(got), err)
			}
		}
		if root.notebookRead != (notebookRead{}) {
			t.Fatal("render acknowledged input")
		}
		first, _ := notebookReadPage(t, call, "requirements", 0)
		_, skipped := notebookReadPage(t, call, "requirements", first.NextOffset)
		if skipped.Received == nil || skipped.Received() != nil || root.notebookRead != (notebookRead{}) {
			t.Fatal("out-of-order page acknowledged an unseen prefix")
		}
		for _, section := range []string{"notes", "requirements"} {
			var buf strings.Builder
			offset := 0
			for {
				p, out := notebookReadPage(t, call, section, offset)
				for _, item := range p.Items {
					if section == "notes" && (p.Version != 1 || item.Author != "model" || item.Kind != "notes") || section == "requirements" && (item.Author != "user" || item.Kind != "input") {
						t.Fatal("wrong provenance")
					}
					buf.WriteString(item.Text)
				}
				if section == "requirements" {
					if out.Received == nil || out.Received() != nil || out.Received() == nil || (root.notebookRead.through == 0) != (p.NextOffset != 0) {
						t.Fatalf("bad contiguous receipt at %d (next %d, through %d)", offset, p.NextOffset, root.notebookRead.through)
					}
				} else if out.Received != nil {
					t.Fatal("note acknowledged an input")
				}
				if p.NextOffset == 0 {
					break
				}
				offset = p.NextOffset
			}
			if offset == 0 || buf.String() != text {
				t.Fatalf("%s pagination, got %d bytes", section, buf.Len())
			}
		}
		_, pending := notebookReadPage(t, call, "requirements", 0)
		lateReceipt = pending.Received
		_, last := notebookReadPage(t, call, "requirements", 0)
		call.tasks.BindMeter(func(ref driver.ParentRef) (driver.BudgetSample, bool) {
			return driver.BudgetSample{At: time.Now(), Remaining: driver.TaskBudget{LimitedSteps: true, Duration: time.Minute}}, ref == call.tasks.Parent
		})
		if err := last.Received(); err != nil {
			t.Fatal("final step rejected an authorized receipt", err)
		}
		if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "read", Section: "requirements"}); err == nil {
			t.Fatal("final step admitted a new read")
		}
	})
	if _, err := late(t.Context(), driver.NotebookArgs{Action: "read", Section: "overview"}); err == nil || lateReceipt() == nil {
		t.Fatal("late tool call or receipt accepted")
	}
	rows := readTree(t, log, first.TreeID)
	sub := sharedHandoffPeer(t, l)
	subscribeWire(t, sub, "notebook", first.TreeID, 0)
	writes := 0
	cold := emptyTree(first.TreeID)
	for _, row := range rows {
		event := readWire(t, sub).(localipc.Event).Event
		if bytes.Contains(row.Payload, []byte("private-")) || bytes.Contains(event.Payload, []byte("private-")) {
			t.Fatalf("private payload at %d", row.Seq)
		}
		record, err := decodeVersionedTreeRecord(row, cold.interactionVersion)
		if err != nil {
			t.Fatal(row.Type, err)
		}
		if note, ok := record.(notebookRecord); ok {
			writes++
			if event.Type != contextChanged || string(event.Payload) != "{}" {
				t.Errorf("public write envelope at %d", row.Seq)
			}
			for _, change := range []func(*notebookRecord){
				func(r *notebookRecord) { r.RunID = session.NewID() }, func(r *notebookRecord) { r.TaskID = session.NewID() },
				func(r *notebookRecord) { r.Version++ }, func(r *notebookRecord) { r.CallSeq++ },
				func(r *notebookRecord) { r.BindingSeq++ }, func(r *notebookRecord) { r.StartSeq++ },
				func(r *notebookRecord) { r.Section = "requirements" }, func(r *notebookRecord) { r.Input.Ref.AdmissionSeq-- },
				func(r *notebookRecord) { r.Input.Ref.TreeID = session.NewID() },
			} {
				bad, input, ref := note, *note.Input, *note.Input.Ref
				bad.Input, input.Ref = &input, &ref
				change(&bad)
				if _, err := cold.project(row.Seq, bad, c.history); err == nil {
					t.Fatal("accepted forged notebook record")
				}
			}
		}
		view, err := cold.project(row.Seq, record, c.history)
		if err != nil {
			t.Fatal(row.Type, err)
		}
		cold.applyCommitted(view, record, c.history, row.At)
	}
	if writes != 4 {
		t.Fatal("write count", writes)
	}
	rewound := *cold
	rewound.conversation, rewound.shared = cold.conversation.clone(), cold.shared.clone()
	rewound.applyRewind(cold.view.Seq+1, contextChange{Op: turnRewound, Scope: "conversation", AdmissionSeq: 1, RunID: first.RunID})
	if page, err := c.readNotebook(t.Context(), &rewound, "overview", 0); err != nil || len(page.Items) != 0 {
		t.Fatal("rewound text or derivatives remained available", err)
	}
	sharedTestRun(t, c, calls, dir, "", "unrelated tree", func(call driverCall) {
		notebookDispatch(t, call)
		p, _ := notebookReadPage(t, call, "plan", 0)
		if p.Version != 0 || len(p.Items) != 0 {
			t.Fatal("cross-tree notebook")
		}
	})
	sharedTestRun(t, c, calls, dir, first.TreeID, "current input", func(call driverCall) {
		notebookDispatch(t, call)
		hot, _ := notebookReadPage(t, call, "plan", 0)
		replayed, err := c.readNotebook(t.Context(), cold, "plan", 0)
		replayed.through = 0
		if err != nil || len(hot.Items) != 1 || hot.Version != 2 || hot.Items[0].Text != "private-plan-v2" || !reflect.DeepEqual(hot, replayed) {
			t.Fatalf("replayed plan did not match: %v", err)
		}
	})
}

func TestNotebookUnknownCommit(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		t.Run(fmt.Sprint(confirm), func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
			log := memorySQLite(t)
			hook := logHook{SQLiteStore: log}
			hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
				row, err := appendFixtureEvent(log, ctx, id, seq, typ, raw)
				if err == nil && typ == notebookUpdated {
					err = session.ErrTreeCommitUnknown
				}
				return row, err
			}
			hook.confirm = func(ctx context.Context, id string, candidate session.TreeEvent) (session.TreeEvent, error) {
				if !confirm {
					return session.TreeEvent{}, session.ErrTreeCommitUnknown
				}
				return log.ConfirmEvent(ctx, id, candidate)
			}
			c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
			run, call, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
			defer finish()
			notebookDispatch(t, call)
			tree := c.tree(run.TreeID)
			defer c.releaseTree(tree)
			_, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "notes", Text: "never speculate"})
			tree.mu.Lock()
			defer tree.mu.Unlock()
			if (err == nil) != confirm || (tree.state != nil && len(tree.state.notebook.entries) != 0) != confirm || err != nil && !errors.Is(err, driver.NotebookFailed) {
				t.Fatalf("unknown publication: %v", err)
			}
		})
	}
}

func TestNotebookRecipientAndPrivacy(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/main","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"},"models":{"main":{},"second":{}}}},"chat":%s,"mcp":{"enabled":false}}`, taskTreeChat(2, 16, 0)))
	log := memorySQLite(t)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	const goal = "original-question"
	const note = "derived-conclusion"
	const steer = "effective-steer"
	first := sharedTestRun(t, c, calls, dir, "", goal, func(call driverCall) {
		notebookDispatch(t, call)
		ref := call.tasks.Parent
		tree := c.tree(ref.TreeID)
		defer c.releaseTree(tree)
		_, err := c.SteerTurn(session.NewID(), localipc.SteerTurnParams{Workspace: dir, TreeID: ref.TreeID, RunID: ref.RunID, StartSeq: ref.Seq, BindingSeq: ref.Seq, Input: steer})
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := notebookReadPage(t, call, "requirements", 0); len(p.Items) != 1 || p.Items[0].Text != goal {
			t.Fatal("unsettled steering entered notebook")
		}
		claim, err := c.claimSteer(tree.lease.Load())
		if err != nil || claim == nil || claim.Settle(driver.SteerApplied) != nil {
			t.Fatal("could not settle steering", err)
		}
		if p, _ := notebookReadPage(t, call, "requirements", 0); len(p.Items) != 2 || p.Items[1].Text != steer || p.Items[1].Kind != "steer" {
			t.Fatal("lost settled steering")
		}
		notebookWrite(t, call, "notes", 0, note)
		intact := driver.WithNotebookInputs(call.ctx, []providerapi.Message{{Role: providerapi.RoleUser, Content: goal}}, true)
		partial := driver.WithNotebookInputs(call.ctx, []providerapi.Message{{Role: providerapi.RoleUser, Content: steer}}, false)
		before, err := call.render(intact, 4096)
		if err != nil || !strings.Contains(before, note) || strings.Contains(before, goal) || strings.Contains(before, steer) {
			t.Fatal("intact pack duplicated input")
		}
		after, err := call.render(partial, 4096)
		if err != nil || !strings.Contains(after, note) || !strings.Contains(after, goal) || strings.Contains(after, steer) {
			t.Fatal("rebuild did not restore just the missing input")
		}
	})
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	body, _, _, err := c.sharedDraft(tree.state, tree.state.selection, "open", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || strings.Contains(body, note) {
		t.Fatal("private notebook entered handoff", err)
	}
	entry := tree.state.notebook.entries[notebookKey{tree.state.notebookTarget(), "notes"}]
	if _, err := c.HistoryInputRead(t.Context(), localipc.HistoryInputReadParams{Workspace: dir, TreeID: first.TreeID, RunID: first.RunID, TaskID: first.TreeID, AdmissionSeq: entry.ref.AdmissionSeq, HeadSeq: tree.state.view.Seq}); !errors.Is(err, errNotFound) {
		t.Fatal("private body accessible as ordinary history", err)
	}
	turn := func(model, mode, input string, expectGoal, expectNote bool) {
		t.Helper()
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: input, Model: &model, Mode: &mode})
		if err != nil {
			t.Fatal(err)
		}
		call := <-calls
		func() {
			defer func() { call.finish <- nil }()
			notebookDispatch(t, call)
			_, got := notebookReadPage(t, call, "overview", 0)
			if !strings.Contains(got.JSON, input) || strings.Contains(got.JSON, goal) != expectGoal || strings.Contains(got.JSON, note) != expectNote ||
				(model == "test/main" && strings.Contains(got.JSON, "other-model-only")) {
				t.Fatalf("unexpected receiver scope on %s %s", model, mode)
			}
			if !expectNote && model == "test/main" {
				if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "notes", ExpectedVersion: 1, Text: "overwrite"}); err == nil {
					t.Fatal("overwrote a protected version")
				}
			}
		}()
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), completed)
	}
	turn("test/second", "agent", "other-model-only", false, false)
	turn("test/main", "agent", "back-to-main", true, true)
	turn("test/main", "plan", "downgraded", true, false)
	turn("test/main", "agent", "same-owner", true, true)
	check := func(s *treeState, visible bool) {
		t.Helper()
		page, err := c.readNotebook(t.Context(), s, "notes", 0)
		if err != nil || (len(page.Items) == 1 && page.Items[0].Text == note) != visible {
			t.Fatalf("derivative visibility %t: %v", visible, err)
		}
	}
	for _, op := range []string{"exclude", "restore", "confirm", "withdraw"} {
		s := tree.state
		src := s.shared.sources[1]
		if err := c.UpdateSharedContext(t.Context(), localipc.UpdateSharedContextParams{Workspace: dir, TreeID: first.TreeID, Ref: src.reference(1), Op: op, BaseHeadSeq: s.view.Seq}); err != nil {
			t.Fatal(op, err)
		}
		check(tree.state, op == "restore")
	}
	if page, err := c.readNotebook(t.Context(), tree.state, "overview", 0); err != nil || len(page.Items) != 0 {
		t.Fatal("withdrawn recipient could still recover", err)
	}
	if got, err := c.notebookReader(t.Context(), tree.state).render(8192); err != nil || got != "" {
		t.Fatal("withdrawn data survived in recovery", err)
	}
}

func TestNotebookToolReceiptRecovery(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	first := recallRun(t, c, calls, dir, "", "initial goal", func(call driverCall) {
		notebookDispatch(t, call)
		notebookWrite(t, call, "plan", 0, "original plan")
		call.emit(driver.Event{Type: "tool_end", Tool: "write", ToolEvidence: &driver.ToolEvidence{Kind: "write", State: "unknown", Path: "private.txt"}})
	})
	recallRun(t, c, calls, dir, first.TreeID, "new goal", func(call driverCall) {
		notebookDispatch(t, call)
		page, err := call.recall(call.ctx, driver.RecallArgs{Keyword: "write unknown"})
		if err != nil || page.Received == nil {
			t.Fatal("missing tool evidence", err)
		}
		if got, err := call.render(call.ctx, 8192); err != nil || strings.Contains(got, "write unknown") || strings.Contains(got, "verify_before_retry") {
			t.Fatal("unreceived tool result became known", err)
		}
		if err := page.Received(); err != nil {
			t.Fatal(err)
		}
		got, err := call.render(call.ctx, 8192)
		var data notebookSummary
		if err != nil || json.Unmarshal([]byte(got), &data) != nil || !data.PlanNeedsReview || data.VerifyBeforeRetry == "" ||
			!strings.Contains(got, "write unknown") || strings.Contains(got, "private.txt") || strings.Contains(got, "write completed") {
			t.Fatal("unverified write lost its scope or uncertainty", err)
		}
	})
}

func TestNotebookNativeSwitchBasis(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/a","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"},"models":{"a":{},"b":{}}}},"chat":%s,"mcp":{"enabled":false}}`, taskTreeChat(1, 8, 0)))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	const source = "model-a-private-source"
	first := sharedTestRun(t, c, calls, dir, "", source, func(call driverCall) {
		call.emit(driver.Event{Type: "tool_end", Tool: "shell", ToolEvidence: &driver.ToolEvidence{Kind: "shell", State: completed}})
	})
	for _, mode := range []string{"plan", "agent"} {
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "model-b-request", Model: new("test/b"), Mode: &mode})
		if err != nil {
			t.Fatal(err)
		}
		call := <-calls
		func() {
			defer func() { call.finish <- nil }()
			notebookDispatch(t, call)
			if _, page := notebookReadPage(t, call, "requirements", 0); strings.Contains(page.JSON, source) {
				t.Fatal("shared transcript granted recovery of a different model's input")
			}
			_, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "notes", Text: "derived from a"})
			if (err == nil) != (mode == "agent") {
				t.Fatalf("source permission not applied in %s: %v", mode, err)
			}
		}()
		waitTaskLease(t, c, run)
	}
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	check := func(visible bool) {
		t.Helper()
		page, err := c.readNotebook(t.Context(), tree.state, "notes", 0)
		if err != nil || (len(page.Items) == 1 && page.Items[0].Text == "derived from a") != visible {
			t.Fatal("wrong derivative visibility", visible, err)
		}
	}
	check(true)
	for _, op := range []string{"exclude", "restore"} {
		if err := c.UpdateSharedContext(t.Context(), localipc.UpdateSharedContextParams{Workspace: dir, TreeID: first.TreeID,
			BaseHeadSeq: tree.state.view.Seq, Ref: "1:1:1", Op: op}); err != nil {
			t.Fatal(err)
		}
		check(op == "restore")
	}
	c.configMu.Lock()
	c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(source))
	c.invalidateQuotasLocked()
	c.configMu.Unlock()
	check(false)
}

func TestNotebookRebuildAfterRevision(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	log := historyDiskLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	first := recallRun(t, c, calls, dir, "", "original goal", func(call driverCall) {
		notebookDispatch(t, call)
		notebookWrite(t, call, "plan", 0, "original plan")
	})
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	for i, op := range []string{"confirm", "correct"} {
		version := int64(i + 1)
		change := localipc.UpdateSharedContextParams{Workspace: dir, TreeID: first.TreeID, BaseHeadSeq: tree.state.view.Seq,
			Ref: tree.state.shared.sources[1].reference(1), Op: op}
		if op == "correct" {
			change.Text = "replacement goal"
		}
		if err := c.UpdateSharedContext(t.Context(), change); err != nil {
			t.Fatal(err)
		}
		recallRun(t, c, calls, dir, first.TreeID, "update the plan", func(call driverCall) {
			notebookDispatch(t, call)
			reject := func(v int64) {
				t.Helper()
				if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "plan", ExpectedVersion: v, Text: "guess"}); err == nil {
					t.Fatal("unproven or stale replacement", op, v)
				}
			}
			result, err := call.recall(call.ctx, driver.RecallArgs{Ref: tree.state.shared.sources[1].reference(1)})
			if err != nil || result.Received == nil {
				t.Fatal("no revision to receive", err)
			}
			if p, _ := notebookReadPage(t, call, "plan", 0); p.Version != 0 || len(p.Items) != 0 {
				t.Fatal("exposure alone unlocked the previous version")
			}
			reject(version)
			if err := result.Received(); err != nil {
				t.Fatal(err)
			}
			p, _ := notebookReadPage(t, call, "plan", 0)
			if p.Version != version || len(p.Items) != 0 {
				t.Fatal("expected the current CAS version without the retired text", op)
			}
			if got, err := call.render(driver.WithNotebookInputs(call.ctx, nil, true), 1024); err != nil ||
				!strings.Contains(got, `"kind":"decision"`) || op == "correct" && !strings.Contains(got, change.Text) || strings.Contains(got, `"kind":"plan"`) {
				t.Fatal("missing revision or retired plan in recovery", op, err)
			}
			reject(0)
			notebookWrite(t, call, "plan", p.Version, "new plan after "+op)
			reject(version)
		})
	}
	cold, _, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	for _, instance := range []*Core{c, cold} {
		result, err := instance.ReadTaskNotebook(t.Context(), localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: first.TreeID,
			HeadSeq: tree.state.view.Seq, Section: "plan"})
		if p := result.TaskNotebook; err != nil || p.Version != 3 || len(p.Items) != 1 || p.Items[0].Text != "new plan after correct" {
			t.Fatal("lost revision or revived old body", err)
		}
	}
}

func TestNotebookPartialSourceGaps(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	const stride = sharedPartBytes - (utf8.UTFMax - 1)
	// Escaping forces a page break exactly before the last received part.
	a := strings.Repeat("<", 1000) + strings.Repeat("a", stride-1000)
	b := strings.Repeat("b", stride)
	d := strings.Repeat("末", 500)
	run := sharedTestRun(t, c, calls, dir, "", a+b+d, nil)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	for _, tc := range []struct {
		exclude []string
		want    string
	}{
		{[]string{"1:1:2"}, a + "\n[Content omitted]\n" + d},
		{[]string{"1:1:1", "1:1:3"}, "[已省略部分内容]\n" + b + "\n[已省略部分内容]"},
		{nil, a + b + d},
	} {
		s := *tree.state
		s.shared, s.notebook = s.shared.clone(), s.notebook.clone()
		target := s.selection
		target.Model = "test/recipient"
		_, _, sent, err := c.sharedDraft(&s, target, "open", "", localipc.HandoffContext{Exclude: tc.exclude}, nil, driver.MaxHandoffBytes)
		if err != nil {
			t.Fatal(err)
		}
		s.selection = target
		if len(tc.exclude) == 2 {
			s.promptLanguage = "zh"
		}
		s.applySharedDelivery(target, sent)
		s.notebookReceived(sent.Sent)
		var text strings.Builder
		for offset := 0; ; {
			p, err := c.readNotebook(t.Context(), &s, "requirements", offset)
			if err != nil {
				t.Fatal(err)
			}
			if len(tc.exclude) == 1 && offset == 0 && p.NextOffset == 0 {
				t.Fatal("expected multiple pages")
			}
			for _, item := range p.Items {
				text.WriteString(item.Text)
			}
			if p.NextOffset == 0 {
				break
			}
			offset = p.NextOffset
		}
		if text.String() != tc.want {
			t.Fatal("missing gap or changed visible text", tc.exclude)
		}
	}
}

func TestNotebookRefiltersOriginalAndReceipt(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	const tail = "newly-configured-test-value"
	const prefix = "visible-prefix"
	raw := prefix + strings.Repeat("中", 1500) + tail
	sharedTestRun(t, c, calls, dir, "", raw, func(call driverCall) {
		notebookDispatch(t, call)
		notebookWrite(t, call, "plan", 0, "model-derivative")
		_, page := notebookReadPage(t, call, "requirements", 0)
		c.configMu.Lock()
		c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new(tail))
		c.invalidateQuotasLocked()
		c.configMu.Unlock()
		if page.Received == nil || page.Received() == nil {
			t.Fatal("stale read receipt accepted")
		}
		if p, _ := notebookReadPage(t, call, "overview", 0); len(p.Items) != 0 {
			t.Fatal("excerpt or derivative survived reclassification")
		}
		if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "data", Text: "derived"}); err == nil {
			t.Fatal("wrote from a restricted basis")
		}
	})
	sharedTestRun(t, c, calls, dir, "", "safe", func(call driverCall) {
		notebookDispatch(t, call)
		results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "Authorization: Bearer blocked", Spec: taskSpec(driver.NativeID, driver.Agent),
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if opts.Notebook != nil || opts.NotebookContext != nil {
					t.Error("child inherited root notebook")
				}
				_, err := opts.TaskStarted(emptyTaskRules())
				return "derived", err
			}}})
		if err != nil || len(results) != 1 || results[0].Err != nil {
			t.Fatal("dispatch failed", err)
		}
		if _, err := call.book(call.ctx, driver.NotebookArgs{Action: "write", Section: "notes", Text: "child-derived"}); err == nil {
			t.Fatal("stored derivative of withheld child input")
		}
	})
}
