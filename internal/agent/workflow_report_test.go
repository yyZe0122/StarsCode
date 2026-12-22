package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowTaskNativeReportOverflowAndRework(t *testing.T) {
	const step = `{"action":"step","node_id":"draft","state_seq":"1"}`
	const rework = `{"action":"rework","edge_id":"redo","review_seq":"3","state_seq":"3"}`
	const after = `{"state_seq":"4"}`
	const artifact = `{"text":"PRIVATE inline text"}`
	query := `{"action":"read_artifact","node_id":"draft","attempt_no":1,"port_id":"doc","sha256":"` + strings.Repeat("a", 64) + `"}`
	raw, _ := json.Marshal(map[string]any{"state_seq": "3", "report": map[string]any{"node_id": "draft", "attempt_no": 1, "text": "PRIVATE 中文" + strings.Repeat("<", 1450)}})
	var streams, compacts, inlineReceipts, pageReceipts int
	check := func(v any) {
		t.Helper()
		encoded, _ := json.Marshal(v)
		if strings.Contains(string(encoded), "PRIVATE") {
			t.Fatal("stale or archived private payload")
		}
	}
	provider := nativeCompactionProvider{Provider: runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		streams++
		tail := req.Messages[len(req.Messages)-1]
		switch streams {
		case 1:
			return respond(h, "", providerapi.ToolCall{ID: "one", Name: "task", Arguments: step})
		case 2, 3:
			if inlineReceipts != 0 {
				t.Fatal("packed or rejected request credited a receipt")
			}
			if tail.Role != providerapi.RoleTool || tail.ToolCallID != "one" || len(tail.Content) > driver.MaxTaskResultBytes || toolResultBody(t, tail)["result"] != string(raw) {
				t.Fatal("incomplete report in packed request")
			}
			if streams == 2 {
				return errors.New("context_length_exceeded")
			}
			return respond(h, "", providerapi.ToolCall{ID: "two", Name: "task_notebook", Arguments: query})
		case 4:
			if inlineReceipts != 1 || pageReceipts != 0 || tail.ToolCallID != "two" || tail.Content != artifact {
				t.Fatal("missing requested artifact")
			}
			return respond(h, "", providerapi.ToolCall{ID: "three", Name: "task", Arguments: rework})
		case 5:
			if inlineReceipts != 1 || pageReceipts != 1 || tail.ToolCallID != "three" || toolResultBody(t, tail)["result"] != after {
				t.Fatal("missing rework state")
			}
			check(req.Messages)
		default:
			check(req.Messages)
		}
		return respond(h, "done")
	}}, compact: func(_ context.Context, req providerapi.CompletionRequest, _ string) (*providerapi.Replay, error) {
		compacts++
		check(req.Messages)
		return oldCompactionReplay(), nil
	}}
	e, s := newMemoryTestEngine(t, nativeCompactionBinding(provider))
	e.Config.Compaction, e.Config.Task, e.Config.MaxIterations = nil, nil, 10
	opts := RunOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: s.ID, TaskID: s.ID, RunID: session.NewID(), Seq: 1}, WorkflowStar: true,
		Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
			if len(work) != 1 || work[0].Workflow == nil {
				t.Fatal("invalid workflow dispatch")
			}
			switch work[0].Workflow.Action {
			case "step":
				result := driver.TaskResult{Text: string(raw)}
				result.TrackWorkflowDelivery(func() error { inlineReceipts++; return nil })
				return []driver.TaskResult{result}, nil
			case "rework":
				return []driver.TaskResult{{Text: after}}, nil
			default:
				t.Fatal("unexpected action")
			}
			return nil, nil
		}},
		Notebook: func(_ context.Context, a driver.NotebookArgs) (driver.NotebookResult, error) {
			if a.Action != "read_artifact" || a.AttemptNo != 1 || a.PortID != "doc" {
				t.Fatal("wrong query")
			}
			return driver.NotebookResult{JSON: artifact, Received: func() error { pageReceipts++; return nil }}, nil
		},
		Emit: func(ev Event) {
			if strings.Contains(ev.Text, "PRIVATE") || ev.ToolEvidence != nil {
				t.Fatal("private event")
			}
		},
	}
	if answer, err := e.Run(t.Context(), s.ID, "start", opts); err != nil || answer != "done" || streams != 5 || compacts != 1 {
		t.Fatal(answer, err, streams, compacts)
	}
	check(sessionRecords(t, e, s.ID))
	if _, err := e.Run(t.Context(), s.ID, "continue", opts); err != nil || streams != 6 {
		t.Fatal(err)
	}
}

func TestWorkflowPlanetNativePrivateAttempt(t *testing.T) {
	const first = `{"review_feedback":"PRIVATE once"}`
	const final = `{"outputs":[],"report":"PRIVATE report"}`
	const query = `{"path":"PRIVATE once"}`
	var prompts []string
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		last := len(req.Messages) - 1
		if req.Messages[last].Role == providerapi.RoleTool {
			assistant := req.Messages[last-1]
			if assistant.Content != "PRIVATE finding" || assistant.ToolCalls[0].Arguments != query || req.Messages[last-2].Content != first {
				t.Fatal("in-flight tool pairing lost the current feedback")
			}
			return respond(h, final)
		}
		if raw, _ := json.Marshal(req.Messages[:last]); strings.Contains(string(raw), "PRIVATE") {
			t.Fatal("old attempt was replayed")
		}
		prompts = append(prompts, req.Messages[last].Text())
		if len(prompts) == 1 {
			return respond(h, "PRIVATE finding", providerapi.ToolCall{ID: "look", Name: "read", Arguments: query})
		}
		return respond(h, final)
	}}))
	node := driver.AdmittedNode{ParentRef: driver.ParentRef{TreeID: s.ID, TaskID: session.NewID(), RunID: session.NewID()}, ParentTaskID: s.ID, Workspace: s.Workspace,
		Selection: driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, Model: e.Main, Mode: driver.Agent},
		Budget:    driver.TaskBudget{Steps: 2, LimitedSteps: true, Duration: time.Minute}}
	for i, prompt := range []string{first, "retry"} {
		node.Seq++
		turn := driver.TurnOptions{WorkflowPlanet: true, Tasks: driver.TaskHooks{Parent: node.ParentRef}, TaskRules: &driver.RuleBundle{}, TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil }}
		if got, err := e.RunHostedTask(t.Context(), node, prompt, i == 0, turn); err != nil || got != final || len(prompts) != i+1 || prompts[i] != prompt {
			t.Fatal("wrong private prompt or result", err)
		}
		if data, _ := json.Marshal(sessionRecords(t, e, node.TaskID)); strings.Contains(string(data), "PRIVATE") {
			t.Fatal("archived packet")
		}
	}
}
