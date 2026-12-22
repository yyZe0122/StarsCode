package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowTaskNative(t *testing.T) {
	for _, lang := range []promptlang.Language{"", promptlang.ZH, promptlang.EN} {
		t.Run(string(lang), func(t *testing.T) { testWorkflowTaskNative(t, lang) })
	}
}

func TestWorkflowTaskNativeCorrections(t *testing.T) {
	calls := []providerapi.ToolCall{
		{ID: "query", Name: "task", Arguments: `{"action":"state","state_seq":"PRIVATE"}`},
		{ID: "unknown", Name: "task", Arguments: `{"action":"state","PRIVATE_key":"PRIVATE"}`},
		{ID: "notebook", Name: "task_notebook", Arguments: `{"action":"read","section":"plan","offset":null}`},
		{ID: "write", Name: "task_notebook", Arguments: `{"action":"write","section":"notes","expected_version":"0","text":"PRIVATE"}`},
	}
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Role == providerapi.RoleUser {
			return respond(h, "", calls...)
		}
		for i, msg := range req.Messages[len(req.Messages)-len(calls):] {
			data := toolResultBody(t, msg)
			want := []string{"state_seq", "after_id", "offset", "expected_version"}[i]
			if data["error"] == "" || !strings.Contains(data["result"], want) || strings.Contains(msg.Content, "PRIVATE") {
				t.Fatalf("unsafe or missing correction for %s: %s", calls[i].ID, msg.Content)
			}
		}
		return respond(h, "done")
	}}))
	opts := notebookRoot()
	opts.PromptLanguage = promptlang.ZH
	opts.Tasks.WorkflowStar = true
	opts.Tasks.Dispatch = func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
		t.Fatal("invalid action dispatched")
		return nil, nil
	}
	opts.Notebook = func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) {
		t.Fatal("invalid notebook call")
		return driver.NotebookResult{}, nil
	}
	e.Config.Task = nil
	if got, err := e.Run(t.Context(), s.ID, "start", opts); err != nil || got != "done" {
		t.Fatal(got, err)
	}
}

func testWorkflowTaskNative(t *testing.T, lang promptlang.Language) {
	description, schema := driver.WorkflowTaskDescription, driver.WorkflowTaskSchema
	if lang == promptlang.ZH {
		description, schema = driver.HostToolText(lang, "task", true)
	}
	const prefix = `{"state_seq":"1","page":"`
	page := prefix + strings.Repeat("x", (24<<10)-len(prefix)-2) + `"}`
	const seed = `{"action":"seed","state_seq":"1","outputs":[{"port_id":"src","type_id":"doc","modality":"text","text":"private data"}]}`
	e, parent := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Role == providerapi.RoleUser {
			if strings.Contains(req.Messages[1].Content, driver.TaskGuidance) || strings.Contains(req.Messages[1].Content, "StarsCode 主代理") || !slices.ContainsFunc(req.Tools, func(tool providerapi.ToolDefinition) bool {
				return tool.Name == "task" && tool.Description == description && string(tool.InputSchema) == schema
			}) {
				t.Fatal("missing workflow tool or conflicting delegation hint")
			}
			return respond(h, "",
				providerapi.ToolCall{ID: "raw", Name: "task", Arguments: `{"prompt":"private data","independent":true}`},
				providerapi.ToolCall{ID: "state", Name: "task", Arguments: `{"action":"state"}`},
				providerapi.ToolCall{ID: "seed", Name: "task", Arguments: seed})
		}
		tail := req.Messages[len(req.Messages)-3:]
		if toolResultBody(t, tail[0])["error"] == "" {
			t.Fatal("raw delegation was accepted")
		}
		for _, msg := range tail[1:] {
			data := toolResultBody(t, msg)
			if data["result"] != page || data["task_id"] != "" || !json.Valid([]byte(data["result"])) {
				t.Fatal("host reply lost, truncated or assigned a child")
			}
		}
		return respond(h, "done")
	}}))
	e.Config.Task = nil
	var actions []string
	opts := RunOptions{PromptLanguage: lang, Tasks: driver.TaskHooks{WorkflowStar: true, Dispatch: func(_ context.Context, batch []driver.TaskWork) ([]driver.TaskResult, error) {
		if len(batch) != 1 || batch[0].Workflow == nil || batch[0].Run != nil || batch[0].Deadline.IsZero() || batch[0].Prompt != "" {
			t.Fatalf("unexpected workflow batch: %+v", batch)
		}
		actions = append(actions, batch[0].Workflow.Action)
		result := driver.TaskResult{Text: page}
		if batch[0].Workflow.Action == "seed" {
			batch[0].Settled(result)
		}
		return []driver.TaskResult{result}, nil
	}}, Emit: func(event Event) {
		if event.Tool == "task" && event.Text != "" {
			t.Errorf("task payload in %s", event.Type)
		}
	}}
	registry := e.registry(parent, opts, nil, nil)
	for _, env := range []tools.Env{{Permission: new(driver.Permission)}, {Child: true}} {
		if _, err := registry.Execute(t.Context(), env, "task", json.RawMessage(seed)); err == nil || !strings.Contains(err.Error(), lang.Text("不可用", "unavailable")) {
			t.Errorf("workflow permission check: %v", err)
		}
	}
	got, err := e.Run(t.Context(), parent.ID, "start", opts)
	if err != nil || got != "done" || !slices.Equal(actions, []string{"state", "seed"}) {
		t.Fatalf("actions %v, reply %q, error %v", actions, got, err)
	}
}

func TestWorkflowTaskNativeStepBudget(t *testing.T) {
	const step = `{"action":"step","node_id":"draft","state_seq":"1"}`
	rootRequests, childRequests := 0, 0
	e, parent := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, _ providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		rootRequests++
		return respond(h, "", providerapi.ToolCall{ID: "step", Name: "task", Arguments: step})
	}}))
	e.Config.MaxIterations = 2
	enableChildModel(e, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		childRequests++
		if req.Messages[len(req.Messages)-1].Content != "host prompt" {
			t.Fatal("lost the prompt selected by the host")
		}
		if !slices.ContainsFunc(req.Tools, func(d providerapi.ToolDefinition) bool { return d.Name == "write" }) {
			t.Fatal("supervisor restrictions leaked into an authorized planet")
		}
		return respond(h, `{"outputs":[]}`)
	}})
	root := driver.ParentRef{TreeID: parent.ID, RunID: session.NewID(), TaskID: parent.ID, Seq: 1}
	opts := RunOptions{Tasks: driver.TaskHooks{Parent: root, WorkflowStar: true, Dispatch: func(ctx context.Context, batch []driver.TaskWork) ([]driver.TaskResult, error) {
		if len(batch) != 1 || batch[0].RunWorkflow == nil || batch[0].Run != nil {
			t.Fatal("step did not supply the shared Native executor")
		}
		if left := time.Until(batch[0].Deadline); left < 29*time.Minute || left > 30*time.Minute {
			t.Fatalf("unexpected workflow step deadline: %v remaining", left)
		}
		node := driver.AdmittedNode{
			ParentRef:    driver.ParentRef{TreeID: root.TreeID, RunID: root.RunID, TaskID: session.NewID(), Seq: 2},
			ParentTaskID: root.TaskID, Selection: selectHostedNativeFixture(t, e, parent, batch[0]),
			Budget: driver.TaskBudget{Steps: 1, LimitedSteps: true, Duration: time.Minute},
		}
		node.Selection.BackendRef = node.TaskID
		_, err := batch[0].RunWorkflow(ctx, node, "host prompt", true, driver.TurnOptions{
			WorkflowPlanet: true,
			TaskStarted:    func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		return []driver.TaskResult{{Text: "{}"}}, nil
	}}}
	if _, err := e.Run(t.Context(), parent.ID, "start", opts); !errors.Is(err, errMaxIterations) || rootRequests != 1 || childRequests != 1 {
		t.Fatalf("root=%d child=%d err=%v", rootRequests, childRequests, err)
	}
}
