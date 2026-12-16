package claude

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestClaudeRecallNoDispatchAndPrivateReceipt(t *testing.T) {
	const page = `{"items":[{"excerpt":"private reply"}]}`
	for _, mode := range []string{"allow", "missing echo", "partial", "failure", "no status", "deny", "unapproved", "wrong ID", "changed arguments", "duplicate", "callback failed", "missing policy", "missing hook"} {
		t.Run(mode, func(t *testing.T) {
			args := wireObject{"keyword": wireSentinel, "offset": json.Number("9007199254740993")}
			request := approveTask("permission", "tool", args)
			request.Frame["request"].(wireObject)["tool_name"] = hostRecallTool
			actions := []fixtureAction{initPolicy(), toolUse("tool", hostRecallTool, args)}
			if mode == "missing policy" {
				actions[0] = fixtureAction{Init: "missing-recall"}
			}
			if mode != "unapproved" {
				actions = append(actions, request, fixtureAction{Reply: "permission"})
			}
			call := callTask("query", 7, "tool", args)
			params := mcpMessage(call)["params"].(wireObject)
			params["name"] = "recall_context"
			if mode == "wrong ID" {
				params["_meta"] = wireObject{"claudecode/toolUseId": "other"}
			}
			if mode == "changed arguments" {
				params["arguments"] = wireObject{"keyword": wireSentinel, "offset": json.Number("9007199254740992")}
			}
			actions = append(actions, call, fixtureAction{Reply: "query"})
			if mode == "duplicate" {
				repeated := callTask("again", 8, "tool", args)
				mcpMessage(repeated)["params"].(wireObject)["name"] = "recall_context"
				actions = append(actions, repeated)
			}
			result := wireObject{"type": "tool_result", "tool_use_id": "tool", "content": []wireObject{{"type": "text", "text": page}}, "is_error": false}
			switch mode {
			case "partial":
				result["content"] = page[:len(page)-1]
			case "failure":
				result["is_error"] = true
			case "no status":
				delete(result, "is_error")
			case "missing echo":
				delete(result, "content")
			}
			actions = append(actions, rootFrame("user", wireObject{"message": wireObject{"role": "user", "content": []wireObject{result}}}), finishTurn("completed"))
			f := scriptedFixture(t, actions...)
			withTaskRule(t, f, "turn-script", "ask", hostRecallTool, false)
			spec := f.spec("")
			spec.RecallRegistered = true
			h := openHostFixture(t, f, spec)
			if !h.hostTools.RecallRegistered || h.hostTools.TaskRegistered || len(h.mcpTools()) != 1 || string(h.mcpTools()[0]["inputSchema"].(json.RawMessage)) != driver.RecallSchema {
				t.Fatal("unexpected SDK registration")
			}
			var approvals, reads, received int
			var events []driver.Event
			opts := driver.TurnOptions{
				Emit: func(e driver.Event) { events = append(events, e) },
				Approve: func(_ context.Context, r driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					approvals++
					if r.Effects != 0 || r.Summary == "" || strings.Contains(r.Summary, wireSentinel) {
						t.Error("approval leaked query or granted effects")
					}
					if mode == "deny" {
						return driver.Deny, nil
					}
					return driver.Allow, nil
				},
				RecallContext: func(_ context.Context, a driver.RecallArgs) (driver.RecallResult, error) {
					reads++
					if a.Keyword != wireSentinel || a.Offset != 9007199254740993 {
						t.Error("query changed")
					}
					if mode == "callback failed" {
						return driver.RecallResult{}, errors.New(wireSentinel)
					}
					return driver.RecallResult{JSON: page, Received: func() error { received++; return nil }}, nil
				},
			}
			if mode == "missing hook" {
				opts.RecallContext = nil
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			if err != nil && strings.Contains(err.Error(), wireSentinel) {
				t.Error("raw failure reached host")
			}
			if received > 1 || (received == 1) != (mode == "allow") {
				t.Fatal("unexpected receipt count", received)
			}
			switch mode {
			case "missing hook":
				checkTurnError(t, err, driver.PermissionUnsupported)
				if len(f.eventsOf(t, "input:user")) != 0 {
					t.Error("unready invocation sent")
				}
				return
			case "missing policy":
				checkTurnError(t, err, errPermissionPolicy)
				return
			case "wrong ID", "changed arguments", "duplicate":
				checkTurnError(t, err, errToolOwnership)
				if (reads == 1) != (mode == "duplicate") || reads > 1 {
					t.Error("invalid ownership accepted", reads)
				}
				return
			}
			if err != nil || approvals > 1 || (approvals == 1) != (mode != "unapproved") {
				t.Fatal(approvals, err)
			}
			checkRedacted(t, events, wireSentinel, "private reply")
			if slices.ContainsFunc(events, func(e driver.Event) bool { return e.ToolEvidence != nil }) {
				t.Error("recursive evidence")
			}
			if mode == "deny" || mode == "unapproved" {
				if reads != 0 {
					t.Fatal("approval bypass")
				}
				f.taskReply(t, "query", "7", "permission_unsupported")
				return
			}
			if reads != 1 {
				t.Fatal("unexpected read count", reads)
			}
			if mode == "callback failed" {
				f.taskReply(t, "query", "7", string(driver.RecallFailed))
				return
			}
			var reply struct {
				Content []struct{ Type, Text string }
				IsError *bool
			}
			if json.Unmarshal(f.mcpReply(t, "query", "7").Result, &reply) != nil || len(reply.Content) != 1 || reply.Content[0].Type != "text" || reply.Content[0].Text != page || reply.IsError == nil || *reply.IsError {
				t.Fatal("wrong SDK result")
			}
		})
	}
}

func TestClaudeRecallEchoCannotCrossCalls(t *testing.T) {
	turn := turnProjection{tools: map[string]*toolCall{}}
	var received []string
	for _, id := range []string{"a", "b"} {
		page := driver.RecallResult{JSON: id, Received: func() error { received = append(received, id); return nil }}
		turn.tools[id] = &toolCall{name: hostRecallTool, complete: true, recall: page.Receipt(t.Context(), time.Now().Add(time.Minute), func() error { return nil })}
	}
	raw := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","is_error":false,"content":"b"},{"type":"tool_result","tool_use_id":"a","is_error":false,"content":"b"}]}`)
	for range 2 {
		if err := turn.toolResults(raw); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(received, []string{"b"}) {
		t.Fatal(received)
	}
}
