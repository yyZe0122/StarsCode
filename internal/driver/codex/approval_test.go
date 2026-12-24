package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexApprovalRequestFields(t *testing.T) {
	workspace := t.TempDir()
	cwd, _ := json.Marshal(workspace)
	const owner = `"threadId":"thread","turnId":"turn",`
	const file = `"itemId":"file","grantRoot":""`
	command := `"itemId":"cmd","kind":"command","command":"PRIVATE","cwd":` + string(cwd) +
		`,"availableDecisions":["accept","decline"],"additionalPermissions":{"network":null,"fileSystem":null}`
	const mcp = `"serverName":"local","mode":"form","requestedSchema":{"type":"object","properties":{}},` +
		`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read","codex_requires_user_input":false}`
	const permissions = `"itemId":"perms","permissions":{"network":{"enabled":true}}`
	const ask = `"itemId":"q","questions":[{"id":"one","question":"choose","isOther":false,"options":[{"label":"A"}]}]`
	const extra = `,"agentId":null,"newData":{"agentId":"PRIVATE","ItemID":"PRIVATE","tool_name":"PRIVATE"}`
	turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}, emit: func(driver.Event) {}}
	for _, item := range []string{
		`"id":"cmd","type":"commandExecution","summary":{"new":true},"cwd":` + string(cwd),
		`"id":"file","type":"fileChange","changes":[{"path":"a","kind":{"type":"update","move_path":"b","extra":1},"display":true}]`,
		`"id":"mcp","type":"mcpToolCall","server":"local","tool":"read"`,
	} {
		if _, err := turn.project(rpcMessage{Method: "item/started", Params: json.RawMessage(`{` + owner + `"item":{` + item + extra + `}}`)}); err != nil {
			t.Fatal(err)
		}
	}
	const decline = `{"decision":"decline"}`
	for _, tc := range []struct {
		name, method, params, reply string
	}{
		{"valid command", commandApproval, command + extra, ""},
		{"valid file", fileApproval, file + extra, ""},
		{"valid MCP", mcpApproval, mcp + extra, ""},
		{"valid MCP item", mcpApproval, mcp + `,"itemId":"mcp"`, ""},
		{"valid permissions", permissionApproval, permissions + extra, ""},
		{"valid question", userInput, ask + extra, ""},
		{"duplicate item", fileApproval, `"itemId":"PRIVATE",` + file, decline},
		{"duplicate grant", fileApproval, `"grantRoot":"PRIVATE",` + file, decline},
		{"escaped grant", fileApproval, `"grant\u0052oot":"PRIVATE",` + file, decline},
		{"aliased grant", fileApproval, file + `,"GrantRoot":""`, decline},
		{"aliased turn", fileApproval, file + `,"TurnID":"turn"`, decline},
		{"duplicate thread", commandApproval, `"threadId":"thread",` + command, string(invalidServerRequest)},
		{"aliased decision", commandApproval, command + `,"AvailableDecisions":["accept","decline"]`, string(invalidServerRequest)},
		{"duplicate decision", commandApproval, `"availableDecisions":["cancel"],` + command, string(invalidServerRequest)},
		{"aliased command", commandApproval, command + `,"Command":"PRIVATE"`, decline},
		{"aliased approval", commandApproval, command + `,"approvalID":"other"`, decline},
		{"aliased network", commandApproval, command + `,"NetworkApprovalContext":null`, decline},
		{"nested permission", commandApproval, strings.Replace(command, `"network":null`, `"network":{"enabled":true},"network":null`, 1), decline},
		{"agent owner", commandApproval, command + `,"agentId":"PRIVATE"`, decline},
		{"MCP cross item", mcpApproval, mcp + `,"itemId":"file"`, string(declineMCPElicitation)},
		{"MCP tool", mcpApproval, strings.Replace(mcp, `"tool_name"`, `"tool_name":"PRIVATE","tool_name"`, 1), string(declineMCPElicitation)},
		{"MCP meta", mcpApproval, strings.Replace(mcp, `"tool_name"`, `"TOOL_NAME"`, 1), string(declineMCPElicitation)},
		{"MCP input", mcpApproval, strings.Replace(mcp, `"codex_requires_user_input"`, `"Codex_requires_user_input"`, 1), string(declineMCPElicitation)},
		{"MCP schema", mcpApproval, strings.Replace(mcp, `"properties"`, `"Properties"`, 1), string(declineMCPElicitation)},
		{"MCP agent", mcpApproval, mcp + `,"AgentId":null`, string(declineMCPElicitation)},
		{"permissions owner", permissionApproval, permissions + `,"itemID":"perms"`, string(emptyPermissionGrant)},
		{"permissions duplicate", permissionApproval, permissions + `,"permissions":{}`, string(emptyPermissionGrant)},
		{"permissions alias", permissionApproval, permissions + `,"Permissions":{}`, string(emptyPermissionGrant)},
		{"permissions network", permissionApproval, strings.Replace(permissions, `"network"`, `"Network"`, 1), string(emptyPermissionGrant)},
		{"permissions nested", permissionApproval, strings.Replace(permissions, `"enabled"`, `"enabled":false,"enabled"`, 1), string(emptyPermissionGrant)},
		{"question owner", userInput, ask + `,"ITEMID":"q"`, string(invalidServerRequest)},
		{"question agent", userInput, ask + `,"agentId":"PRIVATE"`, string(invalidServerRequest)},
		{"question choice", userInput, strings.Replace(ask, `"isOther"`, `"IsOther":true,"isOther"`, 1), string(invalidServerRequest)},
		{"question option", userInput, strings.Replace(ask, `"label"`, `"Label":"PRIVATE","label"`, 1), string(invalidServerRequest)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var message rpcMessage
			if !message.decode([]byte(`{"id":7,"method":"`+tc.method+`","params":{`+owner+tc.params+`}}`), false) {
				t.Fatal("the transport rejected the frame before request handling")
			}
			wire := new(handoffWriter)
			rpc := &transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: wire}, writeSlot: make(chan struct{}, 1)}
			h := Handle{ref: turn.threadID, workspace: workspace, permission: driver.Shell | driver.FileWrite | driver.MCP, rpc: rpc}
			state := turnInteractions{seen: map[rpcID]json.RawMessage{}, callbacks: map[requestIdentity]bool{}}
			err := h.handleTurnMessage(t.Context(), &turn, &state, message)
			if tc.reply == "" {
				if err != nil || len(state.pending) != 1 || wire.Len() != 0 || strings.Contains(state.pending[0].approval.Summary, "PRIVATE") {
					t.Fatalf("unrelated metadata changed the interaction: %v", err)
				}
				return
			}
			if err == nil || len(state.pending) != 0 || len(state.callbacks) != 0 || state.active != nil {
				t.Fatal("ambiguous request reached the host queue")
			}
			switch tc.name {
			case "agent owner", "MCP cross item", "question agent":
				if providerapi.FailureOf(err) != nil {
					t.Fatal("ownership rejection lost its interaction classification")
				}
			default:
				if f := providerapi.FailureOf(err); f == nil || f.Source != ID || f.Code != "protocol_invalid" || f.RuntimeReason != "" {
					t.Fatalf("wrong protocol failure: %v", err)
				}
			}
			if tc.method != userInput {
				if issue, ok := errors.AsType[driver.RuntimeIssue](err); !ok || issue.Reason != "approval" {
					t.Fatalf("wrong rejection category: %v", err)
				}
			}
			var reply rpcMessage
			if !reply.decode(wire.Bytes(), false) || string(reply.ID) != "7" || string(reply.Result)+string(reply.Error) != tc.reply ||
				strings.Contains(err.Error(), "PRIVATE") || strings.Contains(wire.String(), "PRIVATE") {
				t.Fatalf("invalid rejection or exposed private data: %v", err)
			}
		})
	}
}

func TestCodexApprovalItemFields(t *testing.T) {
	const change = `"type":"fileChange","changes":[{"path":"a","kind":{"type":"update","move_path":"b"}}]`
	for _, fields := range []string{
		`"type":"commandExecution","Cwd":"PRIVATE"`,
		`"type":"commandExecution","Source":"unifiedExecStartup","processId":"7"`,
		`"type":"commandExecution","source":"unifiedExecStartup","ProcessID":"7"`,
		`"type":"mcpToolCall","Server":"local","tool":"read"`,
		`"type":"mcpToolCall","server":"local","tool":"read","EnvironmentID":"local"`,
		`"type":"mcpToolCall","server":"local","tool":"read","agentId":"PRIVATE"`,
		strings.Replace(change, `"changes"`, `"Changes"`, 1),
		strings.Replace(change, `"path"`, `"path":"PRIVATE","path"`, 1),
		strings.Replace(change, `"path"`, `"Path"`, 1),
		strings.Replace(change, `"kind"`, `"Kind"`, 1),
		strings.Replace(change, `"type":"update"`, `"Type":"update"`, 1),
		strings.Replace(change, `"move_path"`, `"move_path":"PRIVATE","move_path"`, 1),
		strings.Replace(change, `"move_path"`, `"Move_Path"`, 1),
		change + `,"agentId":"PRIVATE"`,
		change + `},"agentId":"PRIVATE","future":{"flag":true`,
	} {
		for _, method := range []string{"item/started", "item/completed"} {
			var emitted int
			turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}, emit: func(driver.Event) { emitted++ }}
			raw := `{"threadId":"thread","turnId":"turn","item":{"id":"one",` + fields + `}}`
			if !json.Valid([]byte(raw)) {
				t.Fatal("invalid test frame")
			}
			_, err := turn.project(rpcMessage{Method: method, Params: json.RawMessage(raw)})
			if f := providerapi.FailureOf(err); f == nil || f.Code != "protocol_invalid" || f.Source != ID ||
				len(turn.items) != 0 || emitted != 0 || strings.Contains(err.Error(), "PRIVATE") {
				t.Errorf("invalid approval target affected %s: %s", method, fields)
			}
		}
	}
}

func TestCodexApprovalScopeKeepsToolErrorsLocal(t *testing.T) {
	h := Handle{ref: "thread", taskRegistered: true, permission: driver.Task}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}}
	var notice rpcMessage
	if !notice.decode([]byte(`{"method":"future/notice","params":{"itemId":1,"itemId":2}}`), false) {
		t.Fatal("unrelated notification was decoded as an interaction")
	}
	if done, err := turn.project(notice); err != nil || done {
		t.Fatalf("unrelated notification interrupted the turn: %v", err)
	}
	calls := 0
	hooks := driver.TaskHooks{Dispatch: func(_ context.Context, batch []driver.TaskWork) ([]driver.TaskResult, error) {
		calls++
		if len(batch) != 1 || batch[0].Prompt != "corrected" {
			t.Fatal("invalid arguments reached dispatch")
		}
		return []driver.TaskResult{{Text: "done"}}, nil
	}}
	const owner = `"threadId":"thread","turnId":"turn"`
	for i, args := range []string{`{"prompt":"PRIVATE","prompt":"wrong"}`, `{"prompt":"corrected"}`} {
		id := []string{`"bad"`, `"good"`}[i]
		item := `{` + owner + `,"item":{"type":"dynamicToolCall","id":` + id + `,"tool":"task","arguments":` + args + `}}`
		if _, err := turn.project(rpcMessage{Method: "item/started", Params: json.RawMessage(item)}); err != nil {
			t.Fatal(err)
		}
		var call rpcMessage
		line := `{"id":` + id + `,"method":"item/tool/call","params":{` + owner + `,"callId":` + id + `,"tool":"task","arguments":` + args + `}}`
		if !call.decode([]byte(line), false) {
			t.Fatal("tool arguments were rejected by the transport")
		}
		req, err := h.interaction(&turn, call, rpcID{}, hooks)
		if err != nil {
			t.Fatal(err)
		}
		result, err := req.answerTask(t.Context(), hooks)
		reply := req.taskResponse(result, "en")
		if err != nil || calls != i || reply.Success != (i == 1) || len(reply.Content) != 1 ||
			i == 0 && (!strings.Contains(reply.Content[0].Text, "invalid_selection") || strings.Contains(reply.Content[0].Text, "PRIVATE")) {
			t.Fatalf("incorrect tool correction or dispatch: %v", err)
		}
	}
}
