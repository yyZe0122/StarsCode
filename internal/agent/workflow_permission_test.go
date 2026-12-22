package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeSupervisorScope(t *testing.T) {
	for _, mode := range []string{"supervised", "retained", "ordinary"} {
		t.Run(mode, func(t *testing.T) {
			supervised := mode == "supervised"
			e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if m := req.Messages[len(req.Messages)-1]; m.Role == providerapi.RoleTool {
					if toolResultBody(t, m)["error"] == "" {
						t.Fatal("direct write was not rejected")
					}
					return respond(h, "done")
				}
				for _, name := range []string{"read", "task", "task_notebook", "write", "edit", "shell", "mcp_demo"} {
					listed := slices.ContainsFunc(req.Tools, func(d providerapi.ToolDefinition) bool { return d.Name == name })
					if listed != (!supervised || name == "read" || name == "task" || name == "task_notebook") {
						t.Fatalf("unexpected tool visibility for %q", name)
					}
				}
				if supervised {
					return respond(h, "", providerapi.ToolCall{ID: "w", Name: "write", Arguments: `{"path":"forbidden","content":"no"}`})
				}
				return respond(h, "done")
			}}))
			e.Config.Task = nil
			e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {}}
			opts := notebookRoot()
			opts.PermissionTier = driver.TierFull
			opts.Tasks.WorkflowStar, opts.Tasks.RetainedWorkflowTools = mode != "ordinary", mode == "retained"
			opts.Tasks.Dispatch = func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
				return nil, errors.New("unexpected task dispatch")
			}
			if got, err := e.Run(t.Context(), s.ID, "supervise", opts); err != nil || got != "done" {
				t.Fatal(got, err)
			}
			if _, err := os.Stat(filepath.Join(s.Workspace, "forbidden")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("supervisor wrote the file", err)
			}
		})
	}
}

func TestNativeWorkflowEffectBinding(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
			return respond(h, "done")
		}
		return respond(h, "",
			providerapi.ToolCall{ID: "a", Name: "read", Arguments: `{"path":"missing"}`},
			providerapi.ToolCall{ID: "b", Name: "write", Arguments: `{"path":"denied","content":"no"}`},
			providerapi.ToolCall{ID: "c", Name: "write", Arguments: `{"path":"approved","content":"ok"}`},
			providerapi.ToolCall{ID: "d", Name: "edit", Arguments: `{"path":"missing","old_text":"a","new_text":"b"}`},
			providerapi.ToolCall{ID: "e", Name: "mcp_demo", Arguments: `{}`},
			providerapi.ToolCall{ID: "f", Name: "mcp_demo", Arguments: `{"tool":"write"}`},
			providerapi.ToolCall{ID: "g", Name: "write", Arguments: `{"path":"blocked/child","content":"no"}`})
	}}))
	rules, err := tools.ParsePermissionRules(tools.PermissionRules{Ask: []string{"write(denied)"}, Allow: []string{"write"}})
	if err != nil {
		t.Fatal(err)
	}
	e.permissionRules = rules
	node := driver.AdmittedNode{
		ParentRef: driver.ParentRef{TreeID: s.ID, RunID: session.NewID(), TaskID: session.NewID(), Seq: 2}, ParentTaskID: s.ID, Workspace: s.Workspace,
		Selection: driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, Model: e.Main, Mode: driver.Agent, Permission: driver.FileWrite | driver.MCP, PermissionRules: rules.Summary()},
		Budget:    driver.TaskBudget{Steps: 2, LimitedSteps: true, Duration: time.Minute},
	}
	server := &filteredSession{}
	e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {}}
	e.mcpClients[node.TaskID+"/demo"] = &mcpConnection{session: server, cancel: func() {}}
	var starts int64
	var effects []int64
	turn := driver.TurnOptions{WorkflowPlanet: true, TaskRules: &driver.RuleBundle{},
		TaskStarted: func(driver.RuleSummary) (driver.RuleReceipt, error) { return nil, nil },
		Approve: func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error) {
			return driver.Deny, nil
		},
		Emit: func(e driver.Event) {
			if e.Type == "tool_start" {
				starts++
				e.ToolCall.StartSeq.Store(starts)
			}
		},
		Tasks: driver.TaskHooks{Parent: node.ParentRef, BeforeWorkflowEffect: func(seq int64) error {
			effects = append(effects, seq)
			if seq == 7 {
				return errors.New("receipt unavailable")
			}
			return nil
		}},
	}
	if _, err := e.RunHostedTask(t.Context(), node, "work", true, turn); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(s.Workspace, "approved")); err != nil || string(raw) != "ok" || !slices.Equal(effects, []int64{3, 6, 7}) {
		t.Fatal("unbound effect or lost planet permission", effects, err)
	}
	if server.list != 1 || server.call != 1 {
		t.Fatal("unexpected in-memory MCP operations", server.list, server.call)
	}
	for _, name := range []string{"denied", "blocked"} {
		if _, err := os.Stat(filepath.Join(s.Workspace, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("denied effect", name, err)
		}
	}
}
