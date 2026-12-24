package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestCodexQuestionGroupBridgeAndEscapedLine(t *testing.T) {
	h := Handle{ref: "thread"}
	turn := turnProjection{threadID: h.ref, turnID: "turn"}
	prompt, description := strings.Repeat("<", 4096), strings.Repeat("&", 512)
	key := strings.Repeat(">", 4096)
	params := json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"call","questions":[{"id":"` + key + `","question":"` + prompt + `","isOther":false,"options":[{"label":" A; ","description":"` + description + `"}]},{"id":"two","question":"next"},{"id":"three","question":"last"}]}`)
	message := rpcMessage{ID: json.RawMessage(`"id"`), Method: userInput, Params: params}
	req, err := h.interaction(&turn, message, rpcID{}, driver.TaskHooks{})
	if err != nil {
		t.Fatal(err)
	}
	opts := driver.TurnOptions{Ask: func(context.Context, driver.Question) (string, error) {
		t.Fatal("group fell back to single calls")
		return "", nil
	}}
	if _, err := req.answer(t.Context(), opts); !errors.Is(err, driver.ApprovalUnavailable) {
		t.Fatalf("missing bridge: %v", err)
	}
	answer := strings.Repeat("<", 8192)
	answers := []string{" A; ", answer, answer}
	var calls int
	opts.AskGroup = func(_ context.Context, questions []driver.Question) ([]string, error) {
		calls++
		if len(questions) != 3 || !questions[0].ChoiceOnly || questions[0].Question != prompt || questions[0].Descriptions[0] != description || questions[0].Options[0] != " A; " {
			t.Fatal("group truncated or combined private question fields")
		}
		return answers, nil
	}
	result, err := req.answer(t.Context(), opts)
	if err != nil || calls != 1 {
		t.Fatalf("answer calls=%d err=%v", calls, err)
	}
	raw, err := json.Marshal(rpcResult{message.ID, result})
	if err != nil || len(raw)+1 > maxRPCLine || !strings.Contains(string(raw), strings.Repeat(`\u003e`, 4096)) {
		t.Fatal("lost the original ID or overflowed the RPC frame")
	}
	for _, invalid := range [][]string{{"A;", answer, answer}, {" A; ", answer}, {" A; ", answer, answer + "x"}, {" A; ", answer, "\xff"}} {
		answers = invalid
		if result, err := req.answer(t.Context(), opts); err == nil || result != nil {
			t.Fatal("invalid group produced a native result")
		}
	}
	message.ID = json.RawMessage(`"` + strings.Repeat("<", maxRPCLine/6) + `"`)
	if _, err := h.interaction(&turn, message, rpcID{}, driver.TaskHooks{}); !errors.Is(err, errUserInput) {
		t.Fatal("escaped response over the line limit reached the bridge")
	}
}

func TestCodexQuestionGroupRejectsInvalidLastItem(t *testing.T) {
	h := Handle{ref: "thread"}
	turn := turnProjection{threadID: h.ref, turnID: "turn"}
	for _, tail := range []string{
		`"id":"a"`, `"id":"mcp_tool_call_approval_2"`, `"id":"skill_mcp_dependency_install"`,
		`"id":"b","isSecret":true`, `"id":"b","IsSecret":true`, `"id":"b","isSecret":true,"isSecret":false`, `"id":"b","isOther":null`,
		`"id":"b","options":[{"label":"A"}]`, `"id":"b","options":[{"label":"\ud800"}],"isOther":true`,
		`"id":"b","options":[{"label":"A","description":"` + strings.Repeat("x", 513) + `"}],"isOther":false`,
		`"id":"` + strings.Repeat("x", 4097) + `"`,
	} {
		raw := json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"item","questions":[{"id":"a","question":"first"},{"question":"last",` + tail + `}]}`)
		message := rpcMessage{ID: json.RawMessage("1"), Method: userInput, Params: raw}
		if req, err := h.interaction(&turn, message, rpcID{}, driver.TaskHooks{}); !errors.Is(err, errUserInput) || req.questions != nil {
			t.Fatalf("invalid tail reached the bridge: %.80s", tail)
		}
	}
}
