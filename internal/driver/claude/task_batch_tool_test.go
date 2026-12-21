package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func openBatchFixture(t *testing.T, f fixture) (*Handle, driver.TurnOptions) {
	t.Helper()
	spec := f.spec("")
	spec.Selection.Permission = driver.AllEffects
	spec.HostTools = driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, TaskBatchRegistered: true}
	opts := noTaskDispatch(t)
	opts.Tasks.Parent = driver.ParentRef{TreeID: "tree", TaskID: "tree", RunID: "run", Seq: 2}
	opts.Tasks.ListModels = func(context.Context, driver.ListModelsArguments) (string, error) {
		t.Error("unexpected model query")
		return "", nil
	}
	return openHostFixture(t, f, spec), opts
}

func TestClaudeTaskBatchApprovalAndOwnership(t *testing.T) {
	for _, mode := range []string{"partial", "direct full", "direct approval", "changed", "invalid", "no preflight", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			items := []wireObject{{"prompt": "one", "independent": true}, {"prompt": wireSentinel, "independent": true}, {"prompt": "three", "independent": true}}
			if mode == "invalid" {
				items[2]["task_id"] = "forbidden"
			}
			args := wireObject{"tasks": items}
			actions := []fixtureAction{initPolicy(), toolUse("batch", hostTaskBatchTool, args)}
			if mode != "no preflight" && !strings.HasPrefix(mode, "direct") {
				permission := approveTask("approve", "batch", args)
				permission.Frame["request"].(wireObject)["tool_name"] = hostTaskBatchTool
				actions = append(actions, permission, fixtureAction{Reply: "approve"})
			}
			if mode == "changed" {
				args = wireObject{"tasks": []wireObject{items[0], items[2], items[1]}}
			}
			call := func(id string, rpc int) fixtureAction {
				action := callTask(id, rpc, "batch", args)
				mcpMessage(action)["params"].(wireObject)["name"] = "task_batch"
				return action
			}
			actions = append(actions, call("call", 7), fixtureAction{Reply: "call"})
			if mode == "duplicate" {
				actions = append(actions, call("duplicate", 8))
			}
			actions = append(actions, toolResult("batch"), finishTurn("completed"))
			f := scriptedPolicyFixture(t, mode != "direct full", actions...)
			if mode == "no preflight" {
				withTaskRule(t, f, "turn-script", "ask", hostTaskBatchTool, false)
			}
			h, opts := openBatchFixture(t, f)
			approvals, dispatches := 0, 0
			var deadline time.Time
			opts.Approve = func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
				approvals++
				if req.Effects != driver.Task || req.TaskDeadline.IsZero() || (!deadline.IsZero() && !deadline.Equal(req.TaskDeadline)) {
					t.Error("batch lost task effect or preflight deadline")
				}
				deadline = req.TaskDeadline
				if approvals == 2 {
					return driver.Deny, nil
				}
				return driver.Allow, nil
			}
			var events []driver.Event
			opts.Emit = func(event driver.Event) { events = append(events, event) }
			opts.Tasks.Dispatch = func(_ context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
				dispatches++
				if mode == "direct full" {
					if len(items) != 3 {
						t.Error("full execution dropped tasks")
					}
					return []driver.TaskResult{taskOutput("a", "first"), taskOutput("b", "second"), taskOutput("c", "last")}, nil
				}
				if len(items) != 2 || items[0].Prompt != "one" || items[1].Prompt != "three" || !items[1].Deadline.Equal(deadline) {
					t.Error("task order, approval or deadline changed")
				}
				return []driver.TaskResult{taskOutput("a", "first"), {Err: errors.New(wireSentinel)}}, nil
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			if mode == "changed" || mode == "duplicate" {
				checkTurnError(t, err, errToolOwnership)
				if approvals != 3 || mode == "changed" && dispatches != 0 || mode == "duplicate" && dispatches != 1 {
					t.Fatal("approval reused", approvals, dispatches)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			closeTree(t, h)
			checkRedacted(t, events, wireSentinel, "first", "last")
			if mode == "invalid" || mode == "no preflight" {
				if approvals != 0 || dispatches != 0 {
					t.Fatal("invalid or unapproved task reached the bridge")
				}
				f.taskReply(t, "call", "7", "permission_unsupported")
				return
			}
			var result struct {
				Content []struct{ Text string }
				IsError bool
			}
			var page struct {
				Results []struct {
					Index                 int
					Status, Error, Result string
				}
			}
			reply := f.mcpReply(t, "call", "7")
			if json.Unmarshal(reply.Result, &result) != nil || result.IsError || len(result.Content) != 1 || strings.Contains(result.Content[0].Text, wireSentinel) ||
				json.Unmarshal([]byte(result.Content[0].Text), &page) != nil || len(page.Results) != 3 || page.Results[2].Index != 2 || dispatches != 1 {
				t.Fatal("invalid or unsafe batch reply")
			}
			if mode == "direct full" {
				if approvals != 0 || page.Results[1].Result != "second" {
					t.Fatal("full mode changed")
				}
			} else if approvals != 3 || page.Results[0].Result != "first" || page.Results[1].Status != "denied" || page.Results[2].Status != "failed" {
				t.Fatal("approval did not stay with its task", approvals, page)
			}
		})
	}
}

func TestClaudeTaskBatchRegistrationRequired(t *testing.T) {
	for _, mode := range []string{"missing-task-batch", "extra-task-batch"} {
		t.Run(mode, func(t *testing.T) {
			f := scriptedFixture(t, fixtureAction{Init: mode}, finishTurn("completed"))
			var h *Handle
			var opts driver.TurnOptions
			if mode == "missing-task-batch" {
				h, opts = openBatchFixture(t, f)
			} else {
				h, opts = openTaskFixture(t, f, "", driver.RuleBundle{}), noTaskDispatch(t)
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			checkTurnError(t, err, errPermissionPolicy)
		})
	}
}
