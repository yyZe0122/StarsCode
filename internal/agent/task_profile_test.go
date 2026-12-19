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
	ref := driver.ProfileRef{Scope: driver.WorkspaceScope, ProfileID: "review", Revision: strings.Repeat("a", 64)}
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
					(schema.Properties["effort"] != nil) != (want != "") || (schema.Properties["model"] != nil) != (want != "") ||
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
				providerapi.ToolCall{ID: "rebind", Name: "task", Arguments: args + `,"task_id":"old"}`},
				providerapi.ToolCall{ID: "project", Name: "task", Arguments: strings.Replace(args, "workspace", "project", 1) + `}`},
				providerapi.ToolCall{ID: "resume", Name: "task", Arguments: `{"prompt":"inspect","task_id":"old","independent":true}`})
		}
		tail := req.Messages[len(req.Messages)-4:]
		for i, want := range []driver.SelectionError{driver.ProfileConflict, driver.BindingMismatch, driver.ProfileConflict, driver.ProfileConflict} {
			body := toolResultBody(t, tail[i])
			if body["error"] != string(want) || body["task_id"] != "" {
				t.Errorf("wrong rejection or unexpected local fallback for %s: %v", tail[i].ToolCallID, body)
			}
		}
		return respond(h, "done")
	}}))
	enableChildModel(e, runTestProvider{})
	direct := e.registry(parent, RunOptions{}, nil, nil)
	checkSchema(direct.Definitions(tools.Env{}), "")
	if _, err := direct.Execute(t.Context(), tools.Env{}, "list_models", json.RawMessage(`{}`)); err == nil {
		t.Fatal("unhosted task exposed a model directory")
	}
	for _, field := range []string{`"model":"test/child"`, `"effort":"high"`, `"driver":"native"`, `"worktree":true`} {
		if _, err := direct.Execute(t.Context(), tools.Env{}, "task", json.RawMessage(`{"prompt":"inspect",`+field+`}`)); err == nil {
			t.Errorf("unhosted task accepted %s", field)
		}
	}
	if _, err := direct.Execute(t.Context(), tools.Env{}, "task", json.RawMessage(args+`}`)); err == nil || !strings.Contains(err.Error(), `unknown argument "profile_ref"`) {
		t.Fatalf("unhosted task did not reject profile_ref: %v", err)
	}
	for _, hooks := range []driver.TaskHooks{{Parent: driver.ParentRef{TaskID: parent.ID}}, {WorkflowStar: true}} {
		reg := e.registry(parent, RunOptions{Tasks: hooks}, nil, nil)
		for _, def := range reg.Definitions(tools.Env{}) {
			if def.Name == "task" || def.Name == "list_models" {
				t.Errorf("missing host dispatcher enabled %s", def.Name)
			}
		}
	}

	// The default child would fail early rule validation. Only the host knows the binding.
	writePromptFixture(t, filepath.Join(e.ConfigDir, "AGENTS.md"), "<!-- starscode:end -->")
	var batch []driver.TaskWork
	var lookups []string
	opts := RunOptions{Rules: &driver.RuleBundle{}, Tasks: driver.TaskHooks{
		Lookup: func(id string) (driver.Selection, bool) {
			lookups = append(lookups, id)
			return driver.Selection{Driver: driver.NativeID}, true
		},
		Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
			if len(work) != 3 {
				t.Fatalf("unexpected independent batch size %d", len(work))
			}
			batch = work
			return []driver.TaskResult{{Err: driver.ProfileConflict}, {Err: driver.ProfileConflict}, {Err: driver.ProfileConflict}}, nil
		},
	}}
	if _, err := e.Run(t.Context(), parent.ID, "start", opts); err != nil || len(batch) != 3 {
		t.Fatalf("expected one independent batch, got %d tasks, %v", len(batch), err)
	}
	if !slices.Equal(lookups, []string{"old"}) {
		t.Fatalf("unexpected lookup before admission: %v", lookups)
	}
	project := ref
	project.Scope = driver.ProjectScope
	for i, id := range []string{"", "", "old"} {
		w := batch[i]
		if w.Prompt != "inspect" || w.Spec.TaskID != id || w.Spec.Selection != (driver.Selection{}) ||
			i == 0 && (w.Spec.ProfileRef == nil || *w.Spec.ProfileRef != ref) ||
			i == 1 && (w.Spec.ProfileRef == nil || *w.Spec.ProfileRef != project) || i == 2 && w.Spec.ProfileRef != nil || w.Run == nil {
			t.Errorf("incorrect Native dispatch: %+v", w)
		}
	}
}
