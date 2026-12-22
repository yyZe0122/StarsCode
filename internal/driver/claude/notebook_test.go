package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestClaudeNotebookFrame(t *testing.T) {
	opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
		Notebook:        func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) { panic("not a tool call") },
		NotebookContext: func(_ context.Context, limit int) (string, error) { return strings.Repeat("中<\n", limit/5), nil },
	}
	u := &userFrame{Type: "user", Message: userMessage{Role: "user", Content: ""}}
	raw, err := encodeFrame(u)
	if err != nil {
		t.Fatal(err)
	}
	input := strings.Repeat("x", maxProtocolLine-len(raw)-1)
	u.Message.Content = input
	if line, err := u.inputLine(t.Context(), opts); err != nil || len(line)+1 != maxProtocolLine || u.Message.Content != input {
		t.Fatal("full frame must preserve user input", err)
	}
	image := []byte("\x89PNG\r\n\x1a\n")
	opts.Media = &providerapi.MediaRef{WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "image/png", Bytes: len(image), SHA256: fmt.Sprintf("%x", sha256.Sum256(image))}
	opts.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) { return image, nil }
	for _, text := range []string{"", "question"} {
		u.Message.Content = text
		line, err := u.inputLine(t.Context(), opts)
		if err != nil || !strings.HasSuffix(u.Message.Content.(string), text) || !bytes.Contains(line, []byte("task_notebook")) ||
			!bytes.Contains(line, []byte(base64.StdEncoding.EncodeToString(image))) || len(u.images) != 1 {
			t.Fatal("lost text or image", err)
		}
	}
}

func TestClaudeNotebookApprovalAndPrivatePage(t *testing.T) {
	const page = `{"text":"private result"}`
	for _, mode := range []string{"allow", "denied", "changed arguments", "child", "partial", "missing tool"} {
		t.Run(mode, func(t *testing.T) {
			args := wireObject{"action": "write", "section": "notes", "text": wireSentinel, "expected_version": 0}
			request := approveTask("permission", "tool", args)
			request.Frame["request"].(wireObject)["tool_name"] = hostNotebookTool
			call := callTask("record", 7, "tool", args)
			params := mcpMessage(call)["params"].(wireObject)
			params["name"] = "task_notebook"
			if mode == "changed arguments" {
				params["arguments"] = wireObject{"action": "read", "section": "data"}
			}
			if mode == "child" {
				call.Frame["request"].(wireObject)["parent_tool_use_id"] = "child"
			}
			echo := page
			if mode == "partial" {
				echo = page[:len(page)-1]
			}
			result := wireObject{"type": "tool_result", "tool_use_id": "tool", "content": echo, "is_error": false}
			policy := initPolicy()
			if mode == "missing tool" {
				policy = fixtureAction{Init: "missing-notebook"}
			}
			f := scriptedFixture(t, policy, toolUse("tool", hostNotebookTool, args), request, fixtureAction{Reply: "permission"}, call, fixtureAction{Reply: "record"},
				rootFrame("user", wireObject{"message": wireObject{"role": "user", "content": []wireObject{result}}}), finishTurn("completed"))
			withTaskRule(t, f, "turn-script", "ask", hostNotebookTool, mode == "allow")
			spec := f.spec("")
			spec.NotebookRegistered = true
			h := openHostFixture(t, f, spec)
			var called, approved, received int
			var events []driver.Event
			opts := driver.TurnOptions{Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
				Emit: func(e driver.Event) { events = append(events, e) },
				Approve: func(_ context.Context, r driver.ApprovalRequest) (driver.ApprovalDecision, error) {
					approved++
					if r.Effects != 0 || !strings.Contains(r.Summary, "write") || strings.Contains(r.Summary, wireSentinel) {
						t.Error("approval leaked data or granted workspace access")
					}
					if mode == "denied" {
						return driver.Deny, nil
					}
					return driver.Allow, nil
				},
				Notebook: func(_ context.Context, a driver.NotebookArgs) (driver.NotebookResult, error) {
					called++
					if a.Text != wireSentinel || a.Section != "notes" {
						t.Error("wrong SDK arguments")
					}
					return driver.NotebookResult{JSON: page, Received: func() error { received++; return nil }}, nil
				},
				NotebookContext: func(context.Context, int) (string, error) { return "private context", nil },
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			checkRedacted(t, events, wireSentinel, "private result", "private context")
			for _, e := range events {
				if e.ToolEvidence != nil {
					t.Error("private evidence")
				}
			}
			if (received == 1) != (mode == "allow") || received > 1 || (called == 1) != (mode == "allow" || mode == "partial") || called > 1 {
				t.Fatal(called, received, err)
			}
			switch mode {
			case "missing tool":
				checkTurnError(t, err, errPermissionPolicy)
				return
			case "changed arguments":
				checkTurnError(t, err, errToolOwnership)
				return
			case "child":
				checkTurnError(t, err, errControlRequest)
				return
			}
			if err != nil || approved != 1 {
				t.Fatal(approved, err)
			}
			users := f.eventsOf(t, "input:user")
			if len(users) != 1 || !strings.HasSuffix(users[0].Content, turnInput) || strings.Contains(users[0].Content, "private context") != (mode == "allow") {
				t.Fatal("missing or altered user input")
			}
			if mode == "denied" {
				f.taskReply(t, "record", "7", "permission_unsupported")
			} else if f.taskReply(t, "record", "7", "")["text"] != "private result" {
				t.Fatal("wrong notebook page")
			}
		})
	}
}

func TestClaudeNotebookArgumentDenial(t *testing.T) {
	args := wireObject{"action": "write", "section": "notes", "text": wireSentinel, "expected_version": "0"}
	request := approveTask("permission", "tool", args)
	request.Frame["request"].(wireObject)["tool_name"] = hostNotebookTool
	f := scriptedFixture(t, initPolicy(), toolUse("tool", hostNotebookTool, args), request, fixtureAction{Reply: "permission"}, toolResult("tool"), finishTurn("completed"))
	withTaskRule(t, f, "turn-script", "ask", hostNotebookTool, false)
	spec := f.spec("")
	spec.NotebookRegistered = true
	h := openHostFixture(t, f, spec)
	opts := noInteractions(t)
	opts.Tasks.Parent = driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}
	opts.Notebook = func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) {
		t.Fatal("invalid notebook write")
		return driver.NotebookResult{}, nil
	}
	if _, err := runWithBridge(h, t.Context(), turnInput, opts); err != nil {
		t.Fatal(err)
	}
	reply := f.controlReplyPayload(t, "permission")
	if string(reply["behavior"]) != `"deny"` || !bytes.Contains(reply["message"], []byte("expected_version")) || bytes.Contains(reply["message"], []byte(wireSentinel)) || reply["updatedInput"] != nil {
		t.Fatal("unsafe or missing control denial")
	}
}
