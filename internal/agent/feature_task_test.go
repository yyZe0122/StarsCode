package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRunEphemeralDirectTasksKeepTwoWorkersAndLeafPermission(t *testing.T) {
	dir := t.TempDir()
	const cfg = `{"model":"test/model","provider":{"test":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"},"models":{"model":{}}}},
		"chat":{"task":{"max_concurrency":1},"skills":{"enabled":false},"web":{"enabled":false},"compaction":{"enabled":false}},"mcp":{"enabled":false}}`
	if err := os.WriteFile(filepath.Join(dir, providerconfig.Filename), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, err := Open(t.Context(), dir, dir, OpenOptions{Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	var parentRequests atomic.Int32
	engine.providers["test/model"] = runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if parentRequests.Add(1) == 1 {
			return respond(h, "",
				providerapi.ToolCall{ID: "left", Name: "task", Arguments: `{"prompt":"left","independent":true}`},
				providerapi.ToolCall{ID: "right", Name: "task", Arguments: `{"prompt":"right","independent":true}`})
		}
		for i, side := range []string{"left", "right"} {
			m := req.Messages[len(req.Messages)-2+i]
			if m.ToolCallID != side || !strings.Contains(m.Content, side+" complete") {
				t.Errorf("ordered direct result for %s = %+v", side, m)
			}
		}
		return respond(h, "root complete")
	}})
	entered := make(chan string, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	taskConfig := engine.Config.Task
	enableChildModel(engine, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		first := ""
		for _, msg := range req.Messages {
			if msg.Role == providerapi.RoleUser {
				first = msg.Content
				break
			}
		}
		last := req.Messages[len(req.Messages)-1]
		for _, def := range req.Tools {
			if def.Name == "task" || def.Name == "list_models" {
				t.Errorf("direct leaf was offered %s", def.Name)
			}
		}
		if last.Role == providerapi.RoleUser {
			entered <- first
			<-release
			return respond(h, "", providerapi.ToolCall{ID: "forged", Name: "task", Arguments: `{"prompt":"never run"}`})
		}
		if last.Content != `{"error":"tool_failed"}` {
			t.Errorf("forged leaf delegation = %+v", last)
		}
		return respond(h, first+" complete")
	}})
	engine.Config.Task = taskConfig
	root, err := engine.NewSession(t.Context(), session.Agent, "")
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	done := make(chan error, 1)
	go func() {
		text, err := engine.Run(t.Context(), root.ID, "root", RunOptions{Emit: func(event Event) { events = append(events, event) }})
		if err == nil && text != "root complete" {
			err = fmt.Errorf("root response was %q", text)
		}
		done <- err
	}()
	seen := make(map[string]bool)
	for range 2 {
		select {
		case name := <-entered:
			seen[name] = true
		case <-time.After(5 * time.Second):
			t.Fatal("both direct workers did not enter")
		}
	}
	unblock()
	if err := <-done; err != nil || !seen["left"] || !seen["right"] {
		t.Fatalf("direct run: workers %v, error %v", seen, err)
	}
	var starts, ends int
	for _, event := range events {
		if event.Type == "task_start" || event.Type == "task_end" {
			if event.TaskID == "" || event.TaskID == root.ID {
				t.Fatalf("direct child event lacks its child ID: %+v", event)
			}
			if event.Type == "task_start" {
				starts++
			} else if event.Text == "completed" {
				ends++
			}
		}
	}
	if starts != 2 || ends != 2 {
		t.Fatalf("direct task events: starts %d, ends %d", starts, ends)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != providerconfig.Filename {
		t.Fatalf("ephemeral session wrote runtime data: %v, %v", entries, err)
	}
}

func TestHostedTaskPersistsReadyResultBeforeCancelledBatchReturns(t *testing.T) {
	parent := runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		return respond(h, "",
			providerapi.ToolCall{ID: "finished", Name: "task", Arguments: `{"prompt":"first","independent":true}`},
			providerapi.ToolCall{ID: "queued", Name: "task", Arguments: `{"prompt":"second","independent":true}`})
	}}
	engine, item := newMemoryTestEngine(t, runBinding(parent))
	enableChildModel(engine, runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		return respond(h, "first actual result")
	}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	saved := make(chan struct{})
	finished := make(chan error, 1)
	var tools []Event
	go func() {
		_, err := engine.Run(ctx, item.ID, "start", RunOptions{Emit: func(e Event) {
			if e.Tool == "task" {
				tools = append(tools, e)
			}
		}, Tasks: driver.TaskHooks{
			Dispatch: func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
				id := session.NewID()
				selection := selectHostedNativeFixture(t, engine, item, work[0])
				selection.BackendRef = id
				node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: id, Seq: 2}, ParentTaskID: item.ID,
					Selection: selection, Budget: driver.TaskBudget{Duration: time.Minute}}
				text, err := work[0].Run(ctx, node, driver.TurnOptions{
					TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
				})
				first := driver.TaskResult{Node: node, Text: text, Err: err, Executed: true}
				work[0].Settled(first)
				close(saved)
				<-ctx.Done()
				work[1].Settled(driver.TaskResult{})
				return []driver.TaskResult{first, {}}, nil
			},
		}})
		finished <- err
	}()
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("first result was not recorded before batch cancellation")
	}
	records := sessionRecords(t, engine, item.ID)
	if len(records) != 3 || records[2].Message.ToolCallID != "finished" ||
		toolResultBody(t, records[2].Message)["result"] != "first actual result" {
		t.Errorf("ready result missing before batch returned: %+v", records)
	}
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(tools) != 3 || tools[0].ToolCall == nil || tools[1].ToolCall == nil || tools[0].ToolCall == tools[1].ToolCall ||
		tools[0].Type != "tool_start" || tools[1].Type != "tool_start" || tools[2].Type != "tool_end" || tools[2].ToolCall != tools[0].ToolCall {
		t.Fatal("cancelled batch did not retain only the completed task's own terminal")
	}
	records = sessionRecords(t, engine, item.ID)
	if len(records) != 4 || records[3].Message.ToolCallID != "queued" ||
		toolResultBody(t, records[3].Message)["status"] != "not_executed" {
		t.Fatalf("unexecuted item result = %+v", records)
	}
}

func TestHostedTaskPersistsLaterResultWhileEarlierTaskExceedsCutoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent := runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
			return respond(h, "",
				providerapi.ToolCall{ID: "slow", Name: "task", Arguments: `{"prompt":"first","independent":true}`},
				providerapi.ToolCall{ID: "fast", Name: "task", Arguments: `{"prompt":"second","independent":true}`})
		}}
		engine, item := newMemoryTestEngine(t, runBinding(parent))
		started := make(chan struct{})
		enableChildModel(engine, runTestProvider{stream: func(ctx context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
			if req.Messages[len(req.Messages)-1].Content == "first" {
				close(started)
				<-ctx.Done()
				time.Sleep(teardownGrace + 100*time.Millisecond)
				return context.Cause(ctx)
			}
			return respond(h, "second actual result")
		}})
		engine.Config.MaxIterations = 3
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		buffered := make(chan struct{})
		done := make(chan error, 1)
		ids := []string{session.NewID(), session.NewID()}
		go func() {
			_, err := engine.Run(ctx, item.ID, "start", RunOptions{Tasks: driver.TaskHooks{
				Dispatch: func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
					run := func(i int) driver.TaskResult {
						selection := selectHostedNativeFixture(t, engine, item, work[i])
						selection.BackendRef = ids[i]
						node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: ids[i], Seq: int64(i + 2)}, ParentTaskID: item.ID,
							Selection: selection, Budget: driver.TaskBudget{Duration: time.Minute}}
						text, err := work[i].Run(ctx, node, driver.TurnOptions{
							TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
						})
						return driver.TaskResult{Node: node, Text: text, Err: err, Executed: true}
					}
					first := make(chan driver.TaskResult, 1)
					go func() { first <- run(0) }()
					<-started
					fast := run(1)
					work[1].Settled(fast)
					close(buffered)
					slow := <-first
					work[0].Settled(slow)
					return []driver.TaskResult{slow, fast}, nil
				},
			}})
			done <- err
		}()
		<-buffered
		if records := sessionRecords(t, engine, item.ID); len(records) != 2 {
			t.Fatalf("live batch wrote out of declaration order: %+v", records)
		}
		cancel()
		synctest.Wait()
		records := sessionRecords(t, engine, item.ID)
		if len(done) != 0 || len(records) != 3 || records[2].Message.ToolCallID != "fast" {
			t.Fatalf("later tool result missing during cancellation: %+v", records)
		}
		if body := toolResultBody(t, records[2].Message); body["result"] != "second actual result" || body["task_id"] != ids[1] {
			t.Fatalf("saved result = %+v, want second task %s", body, ids[1])
		}
		time.Sleep(teardownGrace)
		if len(done) != 0 {
			t.Fatal("earlier task already returned at the cleanup cutoff")
		}
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch returned %v", err)
		}
		if records := sessionRecords(t, engine, item.ID); len(records) != 3 || records[2].Message.ToolCallID != "fast" {
			t.Fatalf("late closeout changed the saved result: %+v", records)
		}
	})
}

func TestTaskDispatchFailureSavesUndispatchedTools(t *testing.T) {
	for _, mode := range []string{"cancelled", "slot recovery failed"} {
		t.Run(mode, func(t *testing.T) {
			const writeID, filename = "later-write", "skipped.txt"
			var resumed bool
			parent := runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if req.Messages[len(req.Messages)-1].Content == "resume" {
					for _, message := range req.Messages {
						if message.Role == providerapi.RoleTool && message.ToolCallID == writeID {
							resumed = true
							if body := toolResultBody(t, message); body["status"] != "not_executed" {
								t.Errorf("resumed write result = %+v", body)
							}
						}
					}
					return respond(h, "resumed")
				}
				return respond(h, "",
					providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"complete child"}`},
					providerapi.ToolCall{ID: writeID, Name: "write", Arguments: `{"path":"skipped.txt","content":"unexpected"}`})
			}}
			engine, item := newMemoryTestEngine(t, runBinding(parent))
			enableChildModel(engine, runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				return respond(h, "child result")
			}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dispatchErr := errors.New(mode)
			if mode == "cancelled" {
				dispatchErr = context.Canceled
			}
			var emitted []Event
			_, err := engine.Run(ctx, item.ID, "start", RunOptions{Emit: func(e Event) {
				if e.Tool != "" {
					emitted = append(emitted, e)
				}
			}, Tasks: driver.TaskHooks{
				Dispatch: func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
					id := session.NewID()
					selection := selectHostedNativeFixture(t, engine, item, work[0])
					selection.BackendRef = id
					node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: id, Seq: 2}, ParentTaskID: item.ID,
						Selection: selection, Budget: driver.TaskBudget{Duration: time.Minute}}
					text, err := work[0].Run(ctx, node, driver.TurnOptions{
						TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
					})
					out := driver.TaskResult{Node: node, Text: text, Err: err, Executed: true}
					work[0].Settled(out)
					if mode == "cancelled" {
						cancel()
					}
					return []driver.TaskResult{out}, dispatchErr
				},
			}})
			if !errors.Is(err, dispatchErr) {
				t.Fatalf("run did not propagate dispatch error %v: %v", dispatchErr, err)
			}
			if len(emitted) != 2 || emitted[0].Tool != "task" || emitted[0].ToolCall == nil ||
				emitted[1].Type != "tool_end" || emitted[1].ToolCall != emitted[0].ToolCall {
				t.Fatal("dispatch failure lost the task marker or invented a skipped tool")
			}
			records := sessionRecords(t, engine, item.ID)
			if len(records) != 4 || records[2].Message.ToolCallID != "child" ||
				toolResultBody(t, records[2].Message)["result"] != "child result" ||
				records[3].Message.ToolCallID != writeID || toolResultBody(t, records[3].Message)["status"] != "not_executed" {
				t.Fatalf("dispatch did not save the child and skipped write in order: %+v", records)
			}
			if _, err := os.Stat(filepath.Join(item.Workspace, filename)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("skipped write should have left no file: %v", err)
			}
			if _, err := engine.Run(t.Context(), item.ID, "resume", RunOptions{}); err != nil || !resumed {
				t.Fatalf("resumed run did not replay the skipped write: %v", err)
			}
		})
	}
}

func TestIndependentTaskDispatchAndOrderedSaves(t *testing.T) {
	for _, test := range []struct {
		name       string
		failSave   bool
		cancel     bool
		dispatched int32
	}{
		{name: "two workers and serial boundary", dispatched: 4},
		{name: "failed save retains completed siblings", failSave: true, dispatched: 3},
		{name: "cancel drains running calls and stops dispatch", cancel: true, dispatched: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, s := newMemoryTestEngine(t, testBinding(providerapi.CompletionResponse{}))
			taskCall := func(name string) providerapi.ToolCall {
				return providerapi.ToolCall{ID: name, Name: "task", Arguments: fmt.Sprintf(`{"name":%q,"independent":true}`, name)}
			}
			calls := []providerapi.ToolCall{
				taskCall("first"), taskCall("second"), taskCall("third"),
				{ID: "serial", Name: "serial", Arguments: `{}`}, taskCall("last"),
			}
			appendTestMessage(t, engine, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, ToolCalls: calls})
			token, release, err := engine.acquireSession(t.Context(), s.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ctx, finish, err := engine.beginRun(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			if test.failSave {
				defer failToolResultSave(engine, calls[0].ID)()
			}

			registry := tools.New()
			started := make(chan string, len(calls))
			resumeFirst, resumeSecond := make(chan struct{}), make(chan struct{})
			var active, tasks atomic.Int32
			registry.Register(tools.Tool{Name: "task", Schema: tools.Schema(`{"name":{"type":"string"},"independent":{"type":"boolean"}}`, "name"), Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				var args struct{ Name string }
				if err := json.Unmarshal(raw, &args); err != nil {
					return nil, err
				}
				tasks.Add(1)
				if active.Add(1) > 2 {
					t.Error("more than two independent tasks ran together")
				}
				defer active.Add(-1)
				started <- args.Name
				switch args.Name {
				case "first":
					select {
					case <-resumeFirst:
					case <-ctx.Done():
					}
				case "second":
					select {
					case <-resumeSecond:
					case <-ctx.Done():
					}
				}
				if args.Name == "last" {
					records, err := engine.store.Records(ctx, s.ID, 0)
					if err != nil || len(records) != 5 || records[4].Message.ToolCallID != "serial" {
						t.Errorf("last task started before serial tool was saved: %+v, %v", records, err)
					}
				}
				return map[string]string{"result": "ran " + args.Name}, nil
			}})
			registry.Register(tools.Tool{Name: "serial", Schema: tools.Schema(`{}`), Handler: func(ctx context.Context, _ tools.Env, _ json.RawMessage) (any, error) {
				records, err := engine.store.Records(ctx, s.ID, 0)
				if err != nil || active.Load() != 0 || len(records) != 4 {
					t.Errorf("serial tool started before independent group was saved: %+v, %v", records, err)
				}
				return map[string]string{"result": "ran serial"}, nil
			}})
			done := make(chan error, 1)
			go func() {
				_, err := engine.executeTools(ctx, s.ID, token, registry, tools.Env{PermissionTier: driver.TierFull}, calls, RunOptions{})
				done <- err
				close(done)
			}()
			defer func() {
				cancel()
				for range done {
				}
			}()
			seen := map[string]bool{}
			for range 2 {
				select {
				case name := <-started:
					seen[name] = true
				case <-ctx.Done():
					t.Fatal("two tasks did not start together")
				}
			}
			if !seen["first"] || !seen["second"] || active.Load() != 2 {
				t.Fatalf("first dispatched tasks = %v, active = %d", seen, active.Load())
			}
			if test.cancel {
				cancel()
			}
			close(resumeSecond)
			if test.failSave {
				// The second result can finish before the first but cannot
				// yet be saved. Dispatch the third before failing the first.
				select {
				case name := <-started:
					if name != "third" {
						t.Fatalf("third dispatch = %q", name)
					}
				case <-ctx.Done():
					t.Fatal("the free slot did not start the third task")
				}
			}
			close(resumeFirst)
			err = <-done
			if tasks.Load() != test.dispatched || (err != nil) != test.failSave || (test.failSave && !strings.Contains(err.Error(), "test result save failure")) {
				t.Fatalf("dispatched %d tasks, executeTools = %v", tasks.Load(), err)
			}
			var order []string
			for _, record := range sessionRecords(t, engine, s.ID)[1:] {
				msg := record.Message
				order = append(order, msg.ToolCallID)
				body := toolResultBody(t, msg)
				switch {
				case test.failSave && (msg.ToolCallID == "serial" || msg.ToolCallID == "last"),
					test.cancel && (msg.ToolCallID == "third" || msg.ToolCallID == "serial" || msg.ToolCallID == "last"):
					if body["status"] != "not_executed" {
						t.Errorf("undispatched tool %q = %+v", msg.ToolCallID, body)
					}
				default:
					if body["result"] != "ran "+msg.ToolCallID {
						t.Errorf("executed tool %q = %+v", msg.ToolCallID, body)
					}
				}
			}
			want := []string{"first", "second", "third", "serial", "last"}
			if test.failSave {
				want = want[1:]
			}
			if test.cancel && len(order) >= 2 && order[0] == "second" {
				want[0], want[1] = want[1], want[0]
			}
			if !reflect.DeepEqual(order, want) {
				t.Fatalf("saved results = %v, want %v", order, want)
			}
		})
	}
}

func selectHostedNativeFixture(t *testing.T, engine *Engine, parent session.Session, work driver.TaskWork) driver.Selection {
	t.Helper()
	req := taskRequest{}
	if work.Spec.Selection.Role != "" {
		req.Kind = &work.Spec.Selection.Role
	}
	if work.Spec.Selection.Model != "" {
		req.Model = &work.Spec.Selection.Model
	}
	selection, err := engine.selectTask(t.Context(), parent, tools.Env{}, driver.TaskHooks{}, req)
	if err != nil {
		t.Error(err)
	}
	return selection
}

func TestTaskPermissionRulesAndScopedApproval(t *testing.T) {
	for _, mode := range []string{"direct", "hosted", "missing bridge", "escalation"} {
		t.Run(mode, func(t *testing.T) {
			parent := runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
					return respond(h, "done")
				}
				return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"run"}`})
			}}
			engine, root := newMemoryTestEngine(t, runBinding(parent))
			engine.Config.MaxIterations = 8
			policy, err := tools.ParsePermissionRules(tools.PermissionRules{
				Deny: []string{"write(denied.txt)"}, Ask: []string{"write(guarded.txt)"}, Allow: []string{"write"},
			})
			if err != nil {
				t.Fatal(err)
			}
			engine.permissionRules = policy
			childCalls := 0
			enableChildModel(engine, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				childCalls++
				if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
					return respond(h, "child done")
				}
				return respond(h, "",
					providerapi.ToolCall{ID: "deny", Name: "write", Arguments: `{"path":"denied.txt","content":"forbidden"}`},
					providerapi.ToolCall{ID: "ask", Name: "write", Arguments: `{"path":"guarded.txt","content":"approved"}`})
			}})
			approvals := 0
			approve := func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
				approvals++
				if req.Effects != driver.FileWrite || !strings.Contains(req.Summary, "guarded.txt") || strings.Contains(req.Summary, "approved") {
					t.Errorf("unexpected approval %+v", req)
				}
				return driver.Allow, nil
			}
			opts := RunOptions{PermissionTier: driver.TierFull, Approve: approve}
			if mode != "direct" {
				if mode == "escalation" {
					opts.PermissionTier = driver.TierWork
				}
				opts.Approve = func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					t.Error("hosted child used parent approval")
					return driver.Deny, nil
				}
				opts.Tasks.Dispatch = func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
					selected := selectHostedNativeFixture(t, engine, root, work[0])
					selected.PermissionTier, selected.BackendRef = driver.TierFull, session.NewID()
					node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: selected.BackendRef, Seq: 2}, ParentTaskID: root.ID,
						Selection: selected, Budget: driver.TaskBudget{Duration: time.Minute}}
					turn := driver.TurnOptions{TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil }}
					if mode != "missing bridge" {
						turn.Approve = approve
					}
					text, err := work[0].Run(ctx, node, turn)
					if (mode == "escalation") != errors.Is(err, driver.PermissionEscalation) || mode != "escalation" && err != nil {
						t.Errorf("child run: %v", err)
					}
					return []driver.TaskResult{{Node: node, Text: text, Err: err, Executed: true}}, nil
				}
			}
			if _, err := engine.Run(t.Context(), root.ID, "start", opts); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root.Workspace, "denied.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("explicit denial bypassed", err)
			}
			data, err := os.ReadFile(filepath.Join(root.Workspace, "guarded.txt"))
			if mode == "missing bridge" || mode == "escalation" {
				if !errors.Is(err, os.ErrNotExist) || approvals != 0 || mode == "escalation" && childCalls != 0 {
					t.Fatal("unauthorized child execution", approvals, childCalls, err)
				}
			} else if err != nil || string(data) != "approved" || approvals != 1 {
				t.Fatal("approval lost", approvals, err)
			}
		})
	}
}

func TestEnginePermissionRuleBindingRequiredForCandidate(t *testing.T) {
	engine, root := newMemoryTestEngine(t, testBinding(providerapi.CompletionResponse{}))
	selection := driver.Selection{Driver: driver.NativeID, Model: root.Model, Role: root.Kind, Mode: driver.Agent,
		PermissionTier: driver.TierFull, PermissionRules: driver.PermissionRuleSummary{SHA256: "different", Restricted: true}}
	if id, err := engine.NewSelectedSession(t.Context(), selection); id != "" || !errors.Is(err, driver.BindingMismatch) {
		t.Fatal("created a session before checking rules", id, err)
	}
	if _, err := engine.Run(t.Context(), root.ID, "start", RunOptions{Candidate: true, Selection: &selection}); !errors.Is(err, driver.BindingMismatch) {
		t.Fatal("candidate dropped expected rules", err)
	}
	if len(sessionRecords(t, engine, root.ID)) != 0 {
		t.Fatal("candidate persisted input before policy validation")
	}
}

func TestRunTaskRejectsForeignTaskID(t *testing.T) {
	call := providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"start child"}`}
	parent := runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
			return respond(h, "parent finished")
		}
		return respond(h, "", call)
	}}
	engine, owner := newMemoryTestEngine(t, runBinding(parent))
	engine.Config.MaxIterations = 8
	childRequests := 0
	enableChildModel(engine, runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		childRequests++
		return respond(h, "child finished")
	}})
	ctx := t.Context()
	if _, err := engine.Run(ctx, owner.ID, "start owned child", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	ownerRecords := sessionRecords(t, engine, owner.ID)
	if len(ownerRecords) != 4 || ownerRecords[2].Message.ToolCallID != call.ID {
		t.Fatalf("owning parent records = %+v", ownerRecords)
	}
	body := toolResultBody(t, ownerRecords[2].Message)
	childID := body["task_id"]
	if len(body) != 2 || childID == "" || body["result"] != "child finished" || childRequests != 1 {
		t.Fatalf("owning parent's task result = %+v, child requests = %d", body, childRequests)
	}
	before, err := engine.GetSession(ctx, childID)
	if err != nil || before.ParentID != owner.ID || before.Mode != session.Agent {
		t.Fatalf("original child = %+v, %v", before, err)
	}
	beforeRecords := sessionRecords(t, engine, childID)
	foreign, err := engine.NewSession(ctx, session.Plan, "")
	if err != nil {
		t.Fatal(err)
	}
	call.Arguments = fmt.Sprintf(`{"prompt":"resume child","task_id":%q}`, childID)
	taskStarts := 0
	if _, err := engine.Run(ctx, foreign.ID, "resume another parent's child", RunOptions{Emit: func(event Event) {
		if event.Type == "task_start" {
			taskStarts++
		}
	}}); err != nil {
		t.Fatal(err)
	}
	foreignRecords := sessionRecords(t, engine, foreign.ID)
	if len(foreignRecords) != 4 || foreignRecords[2].Message.ToolCallID != call.ID {
		t.Fatalf("foreign parent records = %+v", foreignRecords)
	}
	if body := toolResultBody(t, foreignRecords[2].Message); body["error"] != "tool_failed" || body["task_id"] != "" {
		t.Fatalf("foreign task result = %+v", body)
	}
	after, err := engine.GetSession(ctx, childID)
	if err != nil || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeRecords, sessionRecords(t, engine, childID)) || childRequests != 1 || taskStarts != 0 {
		t.Fatalf("child changed after foreign task call: before = %+v, after = %+v, err = %v, child requests = %d, foreign task starts = %d", before, after, err, childRequests, taskStarts)
	}
}

func TestRunTaskEnforcesLeafAndReadOnly(t *testing.T) {
	for _, test := range []struct {
		name       string
		parentMode session.Mode
		kind       string
		childMode  session.Mode
	}{
		{"agent general", session.Agent, "general", session.Agent},
		{"plan general", session.Plan, "general", session.Plan},
		{"agent explore", session.Agent, "explore", session.Plan},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent := runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
					return respond(h, "parent finished")
				}
				return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: fmt.Sprintf(`{"prompt":"try child tools","kind":%q}`, test.kind)})
			}}
			engine, s := newMemoryTestEngine(t, runBinding(parent))
			engine.Config.MaxIterations = 8
			ctx := t.Context()
			if err := engine.ConfigureSession(ctx, s.ID, test.parentMode, s.Model); err != nil {
				t.Fatal(err)
			}
			childRequests := 0
			enableChildModel(engine, runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				childRequests++
				if childRequests > 1 {
					return respond(h, "child finished")
				}
				return respond(h, "",
					providerapi.ToolCall{ID: "nested", Name: "task", Arguments: `{"prompt":"start a grandchild"}`},
					providerapi.ToolCall{ID: "file", Name: "write", Arguments: `{"path":"child.txt","content":"written by child"}`},
				)
			}})
			taskStarts := 0
			if _, err := engine.Run(ctx, s.ID, "start child", RunOptions{Emit: func(event Event) {
				if event.Type == "task_start" {
					taskStarts++
				}
			}}); err != nil {
				t.Fatal(err)
			}
			records := sessionRecords(t, engine, s.ID)
			if len(records) != 4 || records[2].Message.ToolCallID != "child" {
				t.Fatalf("parent records = %+v", records)
			}
			body := toolResultBody(t, records[2].Message)
			if body["task_id"] == "" || body["result"] != "child finished" || body["error"] != "" {
				t.Fatalf("parent task result = %+v", body)
			}
			child, err := engine.GetSession(ctx, body["task_id"])
			if err != nil || child.ParentID != s.ID || child.Kind != test.kind || child.Mode != test.childMode {
				t.Fatalf("child = %+v, %v; want mode %s", child, err, test.childMode)
			}
			childRecords := sessionRecords(t, engine, child.ID)
			if len(childRecords) != 5 || childRecords[2].Message.ToolCallID != "nested" || childRecords[3].Message.ToolCallID != "file" {
				t.Fatalf("child records = %+v", childRecords)
			}
			nested := toolResultBody(t, childRecords[2].Message)
			if nested["error"] != "tool_failed" || nested["task_id"] != "" || childRequests != 2 || taskStarts != 1 {
				t.Fatalf("nested task result = %+v, child requests = %d, task starts = %d", nested, childRequests, taskStarts)
			}
			content, err := os.ReadFile(filepath.Join(s.Workspace, "child.txt"))
			if test.childMode == session.Agent {
				if err != nil || string(content) != "written by child" {
					t.Fatalf("agent child file = %q, %v", content, err)
				}
			} else {
				if body := toolResultBody(t, childRecords[3].Message); body["error"] != "tool_failed" {
					t.Fatalf("read-only child write result = %+v", body)
				}
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("read-only child file = %q, %v", content, err)
				}
			}
		})
	}
}

type cancelOnSessionRead struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelOnSessionRead) Err() error {
	c.checks++
	// Memory Acquire checks the context twice. Cancel at the first Get check.
	if c.checks == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestAcquireAndRecoverReleasesLeaseWhenGetFails(t *testing.T) {
	engine, s := newMemoryTestEngine(t, testBinding(providerapi.CompletionResponse{Content: "done", Outcome: providerapi.CompletionComplete}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := &cancelOnSessionRead{Context: ctx, cancel: cancel}
	if _, _, _, err := engine.acquireAndRecover(interrupted, s.ID); !errors.Is(err, context.Canceled) || interrupted.checks != 3 {
		t.Fatalf("acquireAndRecover = %v after %d context checks", err, interrupted.checks)
	}
	if err := engine.Compact(t.Context(), s.ID, ""); err != nil {
		t.Fatalf("Compact could not reacquire after failed Get: %v", err)
	}
	if text, err := engine.Run(t.Context(), s.ID, "start", RunOptions{}); err != nil || text != "done" {
		t.Fatalf("Run could not reacquire after Compact: %q, %v", text, err)
	}
}

func TestCompactResumesPartialRecoveryFromRun(t *testing.T) {
	engine, s := newMemoryTestEngine(t, testBinding(providerapi.CompletionResponse{}))
	first, second := questionCall("first"), questionCall("second")
	appendTestMessage(t, engine, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, ToolCalls: []providerapi.ToolCall{first, second}})
	restore := failToolResultSave(engine, second.ID)
	_, err := engine.Run(t.Context(), s.ID, "blocked by recovery", RunOptions{})
	restore()
	if err == nil || !strings.Contains(err.Error(), `recover tool result "second"`) {
		t.Fatalf("Run = %v", err)
	}
	if err := engine.Compact(t.Context(), s.ID, ""); err != nil {
		t.Fatalf("Compact could not finish recovery: %v", err)
	}
	records := sessionRecords(t, engine, s.ID)
	if len(records) != 3 {
		t.Fatalf("recovery duplicated results or saved new input: %+v", records)
	}
	assertUnknownToolResult(t, records[1].Message, first)
	assertUnknownToolResult(t, records[2].Message, second)
}
