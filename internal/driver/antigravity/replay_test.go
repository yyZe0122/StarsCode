package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Re-execute only this test binary with an explicit, isolated environment.
// A real launch is neither resolved nor queried by this fixture.
func TestMain(m *testing.M) {
	if mode := os.Getenv("STARSCODE_TEST_AGY_MODE"); mode != "" {
		if !simulateCLI(mode) {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func simulateCLI(mode string) bool {
	cwd, err := os.Getwd()
	if err != nil || cwd != os.Getenv("STARSCODE_TEST_AGY_DIR") {
		return false
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	if os.Args[1] != "acp" {
		if !slices.Equal(os.Args[1:], []string{"--conversation", testConversation}) {
			return false
		}
		var msg struct{ Message struct{ Content string } }
		if in.Decode(&msg) != nil || msg.Message.Content != os.Getenv("STARSCODE_TEST_AGY_INPUT") || in.Decode(&msg) != io.EOF {
			return false
		}
		if mode == "disconnect" {
			return false
		}
		start, turns, total := 2, 2, sessionUsage
		if mode == "two-pairs" {
			start, turns, total = 5, 3, `{"input_tokens":19813,"output_tokens":179,"thinking_tokens":167,"cache_read_tokens":23756,"total_tokens":19992}`
		}
		steps := testStep(start, "user_input", "DONE", "", "") + testStep(start+1, "system_message", "DONE", "", "") +
			testStep(start+2, "agent_response", "ACTIVE", "answer", "") + testStep(start+2, "agent_response", "DONE", "\n", nextUsage)
		fmt.Print(testStream(cwd, steps, "answer\n", total, turns))
		return true
	}
	if !slices.Equal(os.Args[1:], []string{"acp", "--stdio", "--disable-telemetry", "--include-default-customizations=false"}) {
		return false
	}
	if mode == "timeout" {
		time.Sleep(20 * time.Second)
		return false
	}
	if mode == "two-pairs" {
		// Reply on the closing brace even while the caller is writing LF.
		in = json.NewDecoder(oneByteInput{os.Stdin})
	}
	type fields = providerconfig.Fields
	update := func(kind, text, id string) {
		content := fields{"type": "text", "text": text}
		u := fields{"sessionUpdate": kind, "content": content}
		if id != "" {
			u["messageId"] = id
		}
		sid := testConversation
		if mode == "wrong-update" {
			sid = "another"
		}
		params := fields{"sessionId": sid, "update": u}
		frame := fields{"jsonrpc": "2.0", "method": "session/update", "params": params}
		switch mode {
		case "metadata":
			frame["_meta"] = fields{"traceId": "trace"}
			params["_meta"] = fields{"timestamp": 7}
			u["_meta"] = fields{}
			content["_meta"] = fields{"label": "display"}
			content["annotations"] = fields{"priority": 0.5, "lastModified": "2026-01-01T00:00:00Z", "_meta": nil}
			if kind == "user_message_chunk" {
				u["messageId"] = "user-1"
			}
		case "subsession":
			params["_meta"] = fields{"subSessionId": "other"}
		case "tool-owner":
			u["_meta"] = fields{"claudecode/toolUseId": "other"}
		case "role":
			content["_meta"] = fields{"role": "assistant"}
		case "audience":
			content["annotations"] = fields{"audience": []string{"assistant"}}
		case "bad-user-id":
			if kind == "user_message_chunk" {
				u["messageId"] = 2
			}
		case "update-request":
			frame["id"] = 25
		case "update-error":
			frame["error"] = nil
		case "non-text":
			content["type"] = "image"
		case "no-step":
			delete(u, "messageId")
		}
		_ = out.Encode(frame)
	}
	for _, method := range []string{"initialize", "session/load", "session/close"} {
		var req fields
		if in.Decode(&req) != nil || req["jsonrpc"] != "2.0" || req["method"] != method || len(req) != 4 {
			return false
		}
		params, _ := req["params"].(fields)
		result := fields{}
		switch method {
		case "initialize":
			caps, ok := params["clientCapabilities"].(fields)
			if !ok || len(caps) != 0 || params["protocolVersion"] != json.Number("1") || len(params) != 2 {
				return false
			}
			result = fields{"protocolVersion": 1, "agentCapabilities": fields{"loadSession": mode != "unsupported", "sessionCapabilities": fields{"close": fields{}}}}
		case "session/load":
			servers, ok := params["mcpServers"].([]any)
			if !ok || len(servers) != 0 || params["cwd"] != cwd || params["sessionId"] != testConversation || len(params) != 3 {
				return false
			}
			user, agent, step := "prior user ", "prior answer ", "step-1"
			switch mode {
			case "two-pairs":
				update("user_message_chunk", "first user", "")
				update("agent_message_chunk", "first answer", "step-1")
				step = "step-4"
			case "changed-user":
				user = "prior user"
			case "changed-reply":
				agent = "prior answer"
			case "changed-step":
				step = "step-4"
			case "noncanonical":
				step = "step-01"
			case "oversized":
				user = strings.Repeat("x", maxFrame)
			case "permission":
				_ = out.Encode(fields{"jsonrpc": "2.0", "id": 22, "method": "session/request_permission", "params": fields{}})
			case "tool":
				update("tool_call", "x", "")
			case "reordered":
				update("agent_message_chunk", agent, step)
			}
			update("user_message_chunk", user, "")
			if mode != "incomplete" {
				update("agent_message_chunk", agent, step)
			}
			switch mode {
			case "new-user":
				update("user_message_chunk", "more", "")
			case "repeat":
				update("agent_message_chunk", agent, step)
			case "external":
				update("user_message_chunk", "more", "")
				update("agent_message_chunk", "answer", "step-4")
			}
			result = fields{"sessionId": testConversation, "models": fields{"currentModelId": "another"}}
			if mode == "wrong-load" {
				result["sessionId"] = "another"
			}
			if mode == "missing-load-id" {
				delete(result, "sessionId")
			}
			if mode == "rpc-id" {
				req["id"] = 0
			}
		case "session/close":
			if params["sessionId"] != testConversation || len(params) != 1 {
				return false
			}
			if mode == "late" {
				update("user_message_chunk", "more", "")
			}
		}
		reply := fields{"jsonrpc": "2.0", "id": req["id"], "result": result}
		switch mode {
		case "metadata":
			reply["_meta"] = fields{}
			result["_meta"] = fields{"traceId": "trace"}
		case "mixed-error":
			reply["error"] = fields{"code": -1, "message": "private"}
		case "mixed-request":
			reply["method"], reply["params"] = "session/request_permission", fields{}
		case "bad-close":
			if method == "session/close" {
				result["_meta"] = []any{"unknown"}
			}
		}
		if out.Encode(reply) != nil {
			return false
		}
	}
	if mode == "trailing" {
		update("user_message_chunk", "late", "")
	}
	return mode != "abnormal-exit" && in.Decode(new(any)) == io.EOF
}

type oneByteInput struct{ io.Reader }

func (in oneByteInput) Read(p []byte) (int, error) { return in.Reader.Read(p[:min(1, len(p))]) }

func TestAntigravityHandoffReplayAndSingleDispatch(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	history, err := driver.NewHandoff("private history")
	if err != nil {
		t.Fatal(err)
	}
	rules := driver.NewRuleBundle("rule", driver.RuleSummary{SHA256: "rule-hash"})
	message := history.UserMessage(rules.WithInput("question"))
	for _, mode := range []string{"ok", "two-pairs", "metadata", "unsupported", "permission", "tool", "wrong-load", "wrong-update", "changed-user", "changed-reply",
		"subsession", "tool-owner", "role", "audience", "bad-user-id", "update-request", "update-error", "non-text", "no-step", "missing-load-id", "mixed-error", "mixed-request", "bad-close",
		"changed-step", "noncanonical", "oversized", "reordered", "incomplete", "repeat", "new-user", "external", "late", "trailing", "rpc-id",
		"abnormal-exit", "timeout", "not-admitted", "disconnect", "receipt-failed"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(exe, "--conversation", testConversation)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"STARSCODE_TEST_AGY_MODE=" + mode, "STARSCODE_TEST_AGY_DIR=" + cmd.Dir, "STARSCODE_TEST_AGY_INPUT=" + message}
			prior := int64(1)
			if mode == "two-pairs" {
				prior = 4
			}
			h := Handle{model: "chat", workspace: cmd.Dir, resume: testConversation, priorStep: prior, permissionMode: "request-review", rules: rules,
				point: progress(testConversation, prior, "prior user ", "prior answer "), pending: cmd, withhold: func(string) bool { return false }}
			ctx := t.Context()
			if mode == "timeout" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 100*time.Millisecond)
				defer stop()
			}
			var got []string
			var usage *providerapi.Usage
			var point driver.ResumePoint
			opts := driver.TurnOptions{
				Handoff: &history, RulesApplied: func(hash string) error { got = append(got, hash); return nil },
				ModelCall: func(_, model, _ string, inclusive bool) error {
					if mode == "not-admitted" {
						return context.Canceled
					}
					if model != "chat" || inclusive {
						t.Error("incorrect call attribution")
					}
					got = append(got, "dispatch")
					return nil
				},
				HandoffApplied: func(hash string) error {
					if h.ConversationID() != testConversation || hash != history.SHA256() {
						t.Error("wrong handoff identity")
					}
					got = append(got, "receipt")
					if mode == "receipt-failed" {
						return errors.New("receipt storage failed")
					}
					return nil
				},
				Emit: func(e driver.Event) {
					got = append(got, e.Type)
					if e.Type == "usage" {
						usage = e.Usage
					}
				},
				CommitProgress: func(p driver.ResumePoint) error { got = append(got, "progress"); point = p; return nil },
			}
			text, err := h.RunTurn(ctx, "question", opts)
			if closeErr := h.Close(t.Context()); closeErr != nil || h.ReclaimScope() != proctree.Tree {
				t.Fatalf("cleanup %s: %v", h.ReclaimScope(), closeErr)
			}
			switch mode {
			case "ok", "two-pairs", "metadata":
				if err != nil || text != "answer\n" || !slices.Equal(got, []string{"rule-hash", "dispatch", "receipt", "delta", "usage", "progress"}) ||
					usage == nil || usage.InputTokens != 2785 || usage.CacheReadTokens != 11878 || usage.OutputTokens != 72 ||
					usage.ReasoningTokens != 67 || usage.TotalTokens != 14735 || point != progress(testConversation, prior+3, message, "answer") {
					t.Fatalf("reply %q err=%v events=%v usage=%+v point=%+v", text, err, got, usage, point)
				}
			case "not-admitted":
				if !errors.Is(err, context.Canceled) || !slices.Equal(got, []string{"rule-hash"}) || h.confirmed != "" {
					t.Fatalf("sent after rejected admission: %v %v", got, err)
				}
			case "receipt-failed", "disconnect":
				if !errors.Is(err, driver.HandoffUnconfirmed) || errors.Is(err, driver.HandoffResumeUnverified) ||
					usage != nil || point != (driver.ResumePoint{}) || h.ConversationID() != "" || len(got) < 2 || len(got) > 3 {
					t.Fatalf("unconfirmed: %v %v", got, err)
				}
			default:
				if !errors.Is(err, driver.HandoffResumeUnverified) || len(got) != 0 || h.process != nil || h.ConversationID() != "" {
					t.Fatalf("verification did not stop before dispatch: %v %v", got, err)
				}
			}
			before := len(got)
			if _, err = h.RunTurn(ctx, "question", opts); err == nil || len(got) != before {
				t.Fatal("repeated the same attempt")
			}
		})
	}
}
