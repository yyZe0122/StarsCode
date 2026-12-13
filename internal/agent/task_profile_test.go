package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeTaskProfileRef(t *testing.T) {
	ref := driver.ProfileRef{Scope: driver.ProjectScope, ProfileID: "review", Revision: strings.Repeat("a", 64)}
	raw, _ := json.Marshal(ref)
	args := `{"prompt":"inspect","independent":true,"profile_ref":` + string(raw)
	checkSchema := func(defs []providerapi.ToolDefinition, want string) {
		t.Helper()
		for _, def := range defs {
			if def.Name == "task" {
				var schema struct {
					Properties map[string]json.RawMessage
					Required   []string
				}
				if json.Unmarshal(def.InputSchema, &schema) != nil || string(schema.Properties["profile_ref"]) != want ||
					!slices.Equal(schema.Required, []string{"prompt"}) {
					t.Errorf("unexpected task definition: %s", def.InputSchema)
				}
				return
			}
		}
		t.Fatal("missing task tool")
	}
	e, parent := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Role == providerapi.RoleUser {
			checkSchema(req.Tools, driver.TaskProfileRefSchema)
			return respond(h, "",
				providerapi.ToolCall{ID: "new", Name: "task", Arguments: args + `}`},
				providerapi.ToolCall{ID: "resume", Name: "task", Arguments: args + `,"task_id":"old"}`})
		}
		return respond(h, "done")
	}}))
	enableChildModel(e, runTestProvider{})
	direct := e.registry(parent, RunOptions{}, nil, nil)
	checkSchema(direct.Definitions(tools.Env{}), "")
	if _, err := direct.Execute(t.Context(), tools.Env{}, "task", json.RawMessage(args+`}`)); err == nil || !strings.Contains(err.Error(), `unknown argument "profile_ref"`) {
		t.Fatalf("unhosted task did not reject profile_ref: %v", err)
	}

	// The default child would fail early rule validation. Only the host knows the binding.
	writePromptFixture(t, filepath.Join(e.ConfigDir, "AGENTS.md"), "<!-- starscode:end -->")
	var batch []driver.TaskWork
	opts := RunOptions{Rules: &driver.RuleBundle{}, Tasks: driver.TaskHooks{
		Lookup: func(string) (driver.Selection, bool) {
			t.Error("looked up an old task before profile admission")
			return driver.Selection{}, true
		},
		Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
			if len(work) != 2 {
				t.Fatalf("unexpected independent batch size %d", len(work))
			}
			batch = work
			return []driver.TaskResult{{Err: driver.ProfileConflict}, {Err: driver.ProfileConflict}}, nil
		},
	}}
	if _, err := e.Run(t.Context(), parent.ID, "start", opts); err != nil || len(batch) != 2 {
		t.Fatalf("expected one independent batch, got %d tasks, %v", len(batch), err)
	}
	for i, id := range []string{"", "old"} {
		w := batch[i]
		if w.Prompt != "inspect" || w.Spec.TaskID != id || w.Spec.Selection != (driver.Selection{}) ||
			w.Spec.ProfileRef == nil || *w.Spec.ProfileRef != ref || w.Run == nil {
			t.Errorf("incorrect Native dispatch: %+v", w)
		}
	}
}
