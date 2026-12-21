package antigravity

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	testConversation = "34c10678-1010-4c3d-8bb8-f85c44704811"
	firstUsage       = `{"input_tokens":14243,"output_tokens":35,"thinking_tokens":33,"cache_read_tokens":0,"total_tokens":14278}`
	nextUsage        = `{"input_tokens":2785,"output_tokens":72,"thinking_tokens":67,"cache_read_tokens":11878,"total_tokens":2857}`
	sessionUsage     = `{"input_tokens":17028,"output_tokens":107,"thinking_tokens":100,"cache_read_tokens":11878,"total_tokens":17135}`
)

func testStep(index int, kind, state, text, usage string) string {
	extra := ""
	if text != "" {
		encoded, _ := json.Marshal(text)
		extra += `,"text_delta":` + string(encoded)
	}
	if usage != "" {
		extra += `,"usage":` + usage
	}
	return fmt.Sprintf(`{"event":"step_update","step_update":{"conversation_id":%q,"step_index":%d,"step_type":%q,"state":%q%s}}`+"\n",
		testConversation, index, kind, state, extra)
}

func testStream(workspace, steps, response, usage string, turns int) string {
	text, _ := json.Marshal(response)
	return fmt.Sprintf(`{"event":"init","conversation_id":%q,"init":{"cwd":%q,"model":"chat","permission_mode":"request-review"}}
%s{"event":"result","result":{"conversation_id":%q,"status":"SUCCESS","response":%s,"num_turns":%d,"usage":%s}}
`, testConversation, workspace, steps, testConversation, text, turns, usage)
}

func projected(t *testing.T, steps, text string, emit func(driver.Event)) (reply, error) {
	t.Helper()
	h := Handle{model: "chat", workspace: t.TempDir(), permissionMode: "request-review"}
	p := streamProjection{steps: make(map[int64]stepState), emit: emit, withhold: func(string) bool { return false }}
	raw := testStream(h.workspace, steps, text, firstUsage, 1)
	answer := h.readStream(strings.NewReader(raw), func(step stepUpdate) bool { return p.update(step) == nil })
	if answer.err != nil {
		return reply{}, answer.err
	}
	return p.finish(answer, "input")
}

func TestAntigravityHeadlessExtensionsKeepTurnBoundaries(t *testing.T) {
	h := Handle{model: "chat", workspace: t.TempDir(), permissionMode: "request-review"}
	steps := testStep(0, "user_input", "DONE", "private input", "") +
		testStep(1, "context_refresh", "DONE", "private step", sessionUsage) +
		testStep(2, "agent_response", "ACTIVE", "answer ", "") +
		testStep(2, "agent_response", "DONE", "done", firstUsage)
	raw := testStream(h.workspace, steps, "answer done", sessionUsage, 2)
	raw = strings.ReplaceAll(raw, `{"event":`, `{"trace":{"id":"private trace"},"event":`)
	raw = strings.ReplaceAll(raw, `"conversation_id":`, `"new_field":true,"conversation_id":`)
	raw = strings.Replace(raw, `"model":"chat"`, `"model":"chat","version":"next"`, 1)
	var emitted strings.Builder
	p := streamProjection{steps: make(map[int64]stepState), withhold: func(string) bool { return false }, emit: func(e driver.Event) {
		if e.Type != "delta" {
			t.Errorf("unexpected projected event %s", e.Type)
		}
		emitted.WriteString(e.Text)
	}}
	r := h.readStream(strings.NewReader(raw), func(step stepUpdate) bool { return p.update(step) == nil })
	if r.err != nil {
		t.Fatal(r.err)
	}
	r, err := p.finish(r, "input")
	if err != nil || emitted.String() != "answer done" || r.usage == nil || r.usage.TotalTokens != 14278 || r.point != (driver.ResumePoint{}) {
		t.Fatalf("projection=%q, usage=%+v, point=%+v, err=%v", emitted.String(), r.usage, r.point, err)
	}
	for _, tc := range []struct{ name, from, to, code string }{
		{"model", `"step_type":"context_refresh"`, `"step_type":"context_refresh","model":"other"`, "protocol_invalid"},
		{"permissions", `"step_type":"context_refresh"`, `"step_type":"context_refresh","permission_mode":"always-proceed"`, "permission_denied"},
		{"session", `"conversation_id":"` + testConversation + `"`, `"conversation_id":"other"`, "protocol_invalid"},
		{"error", `"status":"SUCCESS"`, `"status":"SUCCESS","error":"private failure"`, "turn_failed"},
		{"failed", `"status":"SUCCESS"`, `"status":"FAILED"`, "turn_failed"},
		{"trailing", `"status":"SUCCESS"`, `"status":"SUCCESS"`, "protocol_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(raw, tc.from, tc.to, 1)
			if tc.name == "trailing" {
				bad += steps
			}
			got := h.readStream(strings.NewReader(bad), func(stepUpdate) bool { return true })
			if f := providerapi.FailureOf(got.err); f == nil || f.Code != tc.code || strings.Contains(got.err.Error(), "private") {
				t.Fatalf("unexpected refusal: %+v, %v", f, got.err)
			}
		})
	}
}

func TestAntigravityStepUsageAndProof(t *testing.T) {
	start := testStep(0, "user_input", "DONE", "", "")
	active := testStep(1, "agent_response", "ACTIVE", " reply \n", sessionUsage)
	done := testStep(1, "agent_response", "DONE", "\n", firstUsage)
	const text = " reply \n\n"
	for _, emit := range []func(driver.Event){nil, func(driver.Event) {}} {
		r, err := projected(t, start+active+done, text, emit)
		if err != nil || r.usage == nil || r.usage.TotalTokens != 14278 || r.usage.ReasoningTokens != 33 ||
			!r.usage.Has(providerapi.UsageCacheRead) || r.usage.CacheReadTokens != 0 || r.usage.Has(providerapi.UsageCacheWrite) ||
			r.point != progress(testConversation, 1, "input", " reply \n") {
			t.Fatalf("first turn: %+v, %v", r, err)
		}
	}
	for name, steps := range map[string]string{
		"no user": active + done, "incomplete": start + active, "new input": start + active + done + testStep(2, "user_input", "DONE", "", ""),
		"missing step": start + testStep(2, "agent_response", "DONE", text, firstUsage),
		"reordered":    start + testStep(2, "system_message", "DONE", "", "") + active + done,
	} {
		r, err := projected(t, steps, text, nil)
		if err != nil || r.usage != nil || r.point != (driver.ResumePoint{}) {
			t.Fatalf("%s: %+v, %v", name, r, err)
		}
	}
	if r, err := projected(t, start+active+done+done, text, nil); err == nil || r.usage != nil {
		t.Fatal("repeated terminal step")
	}
	if r, err := projected(t, start+active+done, "different\n", nil); err != nil || r.point != (driver.ResumePoint{}) {
		t.Fatal("inconsistent final response issued progress")
	}
}

func TestAntigravityRejectsIncompleteOrInvalidUsage(t *testing.T) {
	for _, raw := range []string{
		`{}`, strings.Replace(firstUsage, "14243", "-1", 1), strings.Replace(firstUsage, "14278", "14279", 1),
		strings.Replace(firstUsage, "33", "36", 1), strings.Replace(firstUsage, "33", "null", 1),
		strings.Replace(firstUsage, `"cache_read_tokens":0,`, "", 1), strings.Replace(firstUsage, "14243", "1.0", 1),
		strings.Replace(firstUsage, `"cache_read_tokens":0`, fmt.Sprintf(`"cache_read_tokens":%d`, int64(math.MaxInt64)), 1),
		strings.Replace(firstUsage, "14278", "9223372036854775808", 1),
	} {
		var f providerconfig.Fields
		if f.UnmarshalJSON([]byte(raw)) != nil || responseUsage(f) != nil {
			t.Errorf("invalid usage: %s", raw)
		}
	}
	start := testStep(0, "user_input", "DONE", "", "")
	raw := `{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"total_tokens":0}`
	r, err := projected(t, start+testStep(1, "agent_response", "DONE", "ok", raw), "ok", nil)
	if err != nil || r.usage == nil || !r.usage.Has(providerapi.UsageTotal) || r.usage.Has(providerapi.UsageReasoning) {
		t.Fatal("explicit zero or missing reasoning lost")
	}
	for _, extra := range []string{"", `{"input_tokens":9223372036854775807,"output_tokens":0,"cache_read_tokens":0,"total_tokens":9223372036854775807}`} {
		r, err := projected(t, start+testStep(1, "agent_response", "DONE", "a", firstUsage)+testStep(2, "agent_response", "DONE", "b", extra), "b", nil)
		if err != nil || r.usage != nil || r.point.AntigravityEvidence() {
			t.Fatal("partial or overflowing sum")
		}
	}
}

func TestAntigravityMultiResponseUsageAndToolIdentity(t *testing.T) {
	steps := testStep(0, "user_input", "DONE", "", "") + testStep(1, "agent_response", "DONE", "partial", firstUsage) +
		testStep(2, "tool", "ACTIVE", "", "") + testStep(2, "tool", "ACTIVE", "", "") + testStep(2, "tool", "DONE", "", "") +
		testStep(3, "tool", "DONE", "", "") + testStep(4, "agent_response", "DONE", "answer", nextUsage)
	var tools []driver.Event
	r, err := projected(t, steps, "answer", func(e driver.Event) {
		if e.Tool != "" {
			tools = append(tools, e)
		}
	})
	if err != nil || r.point.AntigravityEvidence() || r.usage == nil || r.usage.TotalTokens != 29013 ||
		r.usage.ReasoningTokens != 100 || r.usage.CacheReadTokens != 11878 || len(tools) != 5 {
		t.Fatalf("complex turn: %+v %v %+v", r, err, tools)
	}
	for i, kind := range []string{"tool_start", "tool_progress", "tool_end", "tool_start", "tool_end"} {
		e := tools[i]
		if e.Type != kind || e.ToolCall == nil || e.ToolCallSeq != 0 || e.ToolCall.StartSeq.Load() != 0 ||
			(e.ToolCall == tools[0].ToolCall) != (i < 3) || (e.ToolCall == tools[3].ToolCall) != (i >= 3) {
			t.Fatalf("tool event %d: %+v", i, e)
		}
	}
}
