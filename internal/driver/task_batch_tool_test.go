package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTaskBatchStrictEnvelope(t *testing.T) {
	const item = `{"prompt":"one","independent":true}`
	group := func(n int) string { return `{"tasks":[` + strings.Repeat(item+",", n-1) + item + `]}` }
	deadline := time.Now().Add(time.Minute)
	for _, n := range []int{2, 8} {
		b, err := ParseTaskBatch([]byte(group(n)), deadline, nil)
		if err != nil || len(b.work) != n || !b.work[n-1].IndependentNew() {
			t.Fatalf("count %d: %v", n, err)
		}
	}
	reject := func(raw string) {
		t.Helper()
		if batch, err := ParseTaskBatch([]byte(raw), deadline, nil); !errors.Is(err, InvalidSelection) || batch != nil {
			t.Fatalf("accepted invalid batch %s", raw)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"Tasks":[]}`, `{"tasks":[]}`, group(1), group(9), group(2) + " {}", `{"tasks":null}`,
		`{"tasks":[],` + group(2)[1:], `{"mode":"full",` + group(2)[1:]} {
		reject(raw)
	}
	for _, bad := range []string{`null`, `{}`, `{"prompt":"foo"}`, `{"prompt":"","independent":true}`, `{"prompt":"  ","independent":true}`,
		`{"prompt":"foo","independent":false}`, `{"prompt":"foo","independent":"true"}`,
		`{"prompt":"foo","independent":null}`, `{"prompt":"foo","Independent":true}`,
		`{"prompt":"foo","independent":true,"task_id":"old"}`, `{"prompt":"foo","independent":true,"task_id":null}`,
		`{"prompt":"foo","independent":true,"task_id":""}`, `{"prompt":"foo","independent":true,"kind":null}`,
		`{"prompt":"foo","independent":true,"tasks":[]}`, `{"prompt":"foo","independent":true,"action":"step"}`,
		`{"prompt":"foo","independent":true,"driver":"codex"}`, `{"prompt":"foo","independent":true,"approval":"allow"}`,
		`{"prompt":"foo","independent":false,"indep\u0065ndent":true}`, `{"prompt":"\ud800","independent":true}`} {
		reject(`{"tasks":[` + item + "," + bad + `]}`)
	}
}

func TestTaskBatchRegistrationScope(t *testing.T) {
	const original = `{"task":true,"list_models":true}`
	var tools HostTools
	if err := json.Unmarshal([]byte(original), &tools); err != nil || tools.Allows("task_batch") {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(tools); string(raw) != original {
		t.Fatalf("legacy registration drift: %s", raw)
	}
	for _, raw := range []string{`{"task":false,"list_models":false,"task_batch":true}`, `{"task":true,"list_models":false,"task_batch":true}`,
		`{"task":true,"list_models":true,"task_batch":null}`, `{"task":true,"list_models":true,"task_batch":true,"task_batch":true}`} {
		if json.Unmarshal([]byte(raw), &tools) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	tools.TaskBatchRegistered = true
	if !slices.Equal(tools.Names(""), []string{"task", "list_models", "task_batch"}) {
		t.Fatal(tools)
	}
	for _, registration := range []ToolRegistration{RegisterTaskTools, RegisterTask | RegisterListModels, RegisterTask | RegisterTaskBatch, RegisterTaskBatch, 0} {
		spec := TurnSpec{Selection: Selection{Driver: "codex", Permission: AllEffects}, HostTools: tools}
		caps := Capabilities{Effects: AllEffects, CanBeChild: true, HostTasks: true, Workflow: WorkflowRequiresMutating, Registration: registration}
		allowed := registration == RegisterTaskTools
		if (spec.CheckHostTools(caps) == nil) != allowed {
			t.Fatalf("bad registration on %d", registration)
		}
		if !allowed {
			continue
		}
		if !strings.Contains(spec.InvocationPrompt("prefix_"), "prefix_task_batch") {
			t.Fatal("missing host batch guidance")
		}
		spec.Child = true
		if err := spec.CheckHostTools(caps); err != nil {
			t.Fatal(err)
		}
		spec.WorkflowPlanet = true
		if spec.CheckHostTools(caps) == nil {
			t.Fatal("workflow planet")
		}
		spec.Child, spec.WorkflowPlanet, spec.WorkflowStar = false, false, true
		if spec.CheckHostTools(caps) == nil {
			t.Fatal("workflow star")
		}
		spec.WorkflowStar = false
		spec.Selection.Permission = MutatingEffects
		if spec.CheckHostTools(caps) == nil {
			t.Fatal("lost task permission")
		}
	}
}

func TestTaskBatchNestedFrameAndOwnership(t *testing.T) {
	const item = `{"prompt":"private","independent":true}`
	raw := []byte(`{"tasks":[` + strings.Repeat(item+",", 7) + item + `]}`)
	batch, err := ParseTaskBatch(raw, time.Now().Add(time.Minute), nil)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	hooks := TaskHooks{Dispatch: func(_ context.Context, work []TaskWork) ([]TaskResult, error) {
		count++
		results := make([]TaskResult, len(work))
		for i := range results {
			node := AdmittedNode{ParentRef: ParentRef{TaskID: fmt.Sprint(i)}, Selection: Selection{Model: "test/model", Driver: "native", BackendRef: "private-ref"}, WorktreeKey: "retained", BaseCommit: "base", Effort: new("high")}
			results[i] = TaskResult{Node: node, Text: strings.Repeat("\x00<\x01界\"\\", 5000)}
		}
		return results, nil
	}}
	out, err := batch.Dispatch(t.Context(), hooks)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.Dispatch(t.Context(), hooks); err == nil || count != 1 {
		t.Fatal("consumed twice")
	}
	id, _ := json.Marshal(strings.Repeat("<", 2000))
	text := out.Batch.Text("en", id)
	wire, _ := json.Marshal(map[string]any{"id": json.RawMessage(id), "result": map[string]any{"contentItems": []map[string]string{{"type": "inputText", "text": text}}}})
	if len(wire)+1 > 1<<20 || strings.Contains(text, "private") || !utf8.ValidString(text) {
		t.Fatal("unsafe envelope", len(wire))
	}
	var page struct {
		Results []struct {
			Index                                 int
			ID                                    string `json:"task_id"`
			Status, Model, Driver, Effort, Result string
			Worktree                              string `json:"worktree_key"`
			Commit                                string `json:"base_commit"`
			Truncated                             bool
		}
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil || len(page.Results) != 8 {
		t.Fatal(err)
	}
	for i, row := range page.Results {
		if row.Index != i || row.ID != fmt.Sprint(i) || row.Status != "completed" || row.Model != "test/model" || row.Driver != "native" || row.Effort != "high" ||
			row.Worktree != "retained" || row.Commit != "base" || !row.Truncated || row.Result == "" || len(row.Result) > MaxTaskResultBytes || strings.ContainsRune(row.Result, utf8.RuneError) {
			t.Fatal("lost receipt", i)
		}
	}
}

func TestTaskBatchDeadlineAndParentFailure(t *testing.T) {
	for _, mode := range []string{"mixed", "partial", "startup", "count", "parent", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			batch, err := ParseTaskBatch([]byte(`{"tasks":[{"prompt":"one","independent":true},{"prompt":"two","independent":true}]}`), time.Now().Add(time.Minute), nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			hooks := TaskHooks{Dispatch: func(context.Context, []TaskWork) ([]TaskResult, error) {
				results := []TaskResult{{Node: AdmittedNode{ParentRef: ParentRef{TaskID: "short"}}, Text: "late"}, {Text: "ready"}}
				switch mode {
				case "count":
					return results[:1], nil
				case "parent":
					return results, errors.New("private")
				case "cancelled":
					cancel()
				case "partial":
					results[0].Err = errors.New("failed after partial output")
				case "startup":
					results[0].StartReason = string(TaskBudgetExceeded)
					results[0].Err = TaskBudgetExceeded
				}
				batch.work[0].Deadline = time.Now().Add(-time.Second)
				return results, nil
			}}
			out, err := batch.Dispatch(ctx, hooks)
			if mode == "count" || mode == "parent" || mode == "cancelled" {
				if err == nil || out.Batch != nil {
					t.Fatal("returned data after failed dispatch")
				}
				return
			}
			text := out.Batch.Text("", nil)
			var page struct {
				Results []struct {
					Index                 int
					ID                    string `json:"task_id"`
					Status, Error, Result string
				}
			}
			if err != nil || json.Unmarshal([]byte(text), &page) != nil || len(page.Results) != 2 {
				t.Fatal(text, err)
			}
			late, ready := page.Results[0], page.Results[1]
			if late.Index != 0 || late.ID != "short" || late.Status != "failed" || late.Error != "deadline_exceeded" || late.Result != "" ||
				ready.Index != 1 || ready.Status != "completed" || ready.Result != "ready" || out.Batch.results[0].Text != "late" {
				t.Fatal(text)
			}
		})
	}
}
