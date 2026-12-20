package acp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func testForm(t *testing.T, properties map[string]any, required ...string) *elicitationForm {
	t.Helper()
	turn := promptTurn{turnProjection: turnProjection{instance: "local"}, canAsk: true}
	m := rpcMessage{method: elicitationMethod, id: json.RawMessage("7"), params: asJSON(map[string]any{
		"sessionId": opaqueRef, "mode": "form", "message": "Please fill in the form.",
		"requestedSchema": map[string]any{"type": "object", "properties": properties, "required": required},
	})}
	if end := turn.enqueueForm(m, opaqueRef, true); end.err != nil {
		t.Fatal(end.err)
	}
	return turn.pending[0].form
}

func TestFormReviewCompleteResponse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		value string
	}{
		{"two long answers", 2, strings.Repeat("a", 2100)},
		{"escaped UTF-8", 3, strings.Repeat("文🚀\"\\\n<&\u2028", 500)},
		{"maximum escaped response", 8, strings.Repeat("\x01", driver.MaxQuestionAnswerBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			properties, want := map[string]any{}, map[string]any{}
			for _, name := range "abcdefgh"[:tc.count] {
				properties[string(name)] = map[string]string{"type": "string"}
				want[string(name)] = tc.value
			}
			form := testForm(t, properties)
			var reviewed strings.Builder
			fields, pages := 0, 0
			answer, err := form.ask(t.Context(), func(_ context.Context, q driver.Question) (string, error) {
				if !utf8.ValidString(q.Question) || len(q.Question) > maxApprovalSummary {
					t.Fatalf("invalid question of %d bytes", len(q.Question))
				}
				if fields < tc.count {
					fields++
					return tc.value, nil
				}
				pages++
				_, part, ok := strings.Cut(q.Question, "\n")
				if !ok || part == "" || pages > 200 || !slices.Contains(q.Options, "/edit") ||
					!slices.Contains(q.Options, "/decline") || !slices.Contains(q.Options, "/cancel") {
					t.Fatal("invalid review page", pages)
				}
				if tc.value[0] == '\x01' {
					if last := strings.LastIndexByte(part, '\\'); last >= 0 && len(part)-last < len(`\u0001`) {
						t.Fatal("split a JSON escape on page", pages)
					}
				}
				reviewed.WriteString(part)
				if slices.Contains(q.Options, "/submit") {
					return "/submit", nil
				}
				if !slices.Contains(q.Options, "/next") {
					t.Fatal("cannot continue review")
				}
				return "/next", nil
			})
			if err != nil || answer.Action != "accept" || pages < 2 || !reflect.DeepEqual(answer.Content, want) ||
				reviewed.String() != string(asJSON(want)) {
				t.Fatalf("action=%q pages=%d reviewed=%d bytes, err=%v", answer.Action, pages, reviewed.Len(), err)
			}
			wire, err := encodeFrame(formResult(json.RawMessage("7"), answer), maxProtocolLine)
			var reply struct{ Result formAnswer }
			if err != nil || json.Unmarshal(wire, &reply) != nil || !reflect.DeepEqual(reply.Result, answer) {
				t.Fatalf("incomplete ACP response (%d bytes): %v", len(wire), err)
			}
		})
	}
}

func TestFormRetryOnlyInvalidField(t *testing.T) {
	form := testForm(t, map[string]any{
		"a": map[string]string{"type": "string"},
		"b": map[string]any{"type": "integer", "minimum": 2, "maximum": 5},
		"c": map[string]any{"type": "string", "enum": []string{"red", "blue"}},
		"d": map[string]string{"type": "boolean"},
		"e": map[string]any{"type": "number", "maximum": 1},
		"f": map[string]any{"type": "string", "minLength": 2, "maxLength": 3},
		"g": map[string]string{"type": "string"},
	}, "b")
	steps := []struct{ field, reason, value string }{
		{"a", "", "\xff"}, {"a", "UTF-8", strings.Repeat("a", driver.MaxQuestionAnswerBytes+1)}, {"a", "8192", "kept"},
		{"b", "", "/skip"}, {"b", "required", "1.5"}, {"b", "integer", "1"},
		{"b", "minimum", "6"}, {"b", "maximum", "5"}, {"c", "", "unlisted"}, {"c", "option", "red"},
		{"d", "", "yes"}, {"d", "true", "false"}, {"e", "", "null"}, {"e", "number", "NaN"},
		{"e", "number", `"3"`}, {"e", "number", "1e999"}, {"e", "number", "2"}, {"e", "maximum", "0.25"},
		{"f", "", "文"}, {"f", "minLength", "文文文文"},
		{"f", "maxLength", "文🚀"}, {"g", "", "/skip"}, {"", "", "/submit"},
	}
	at := 0
	answer, err := form.ask(t.Context(), func(_ context.Context, q driver.Question) (string, error) {
		if at >= len(steps) {
			t.Fatal("unexpected extra question")
		}
		step := steps[at]
		at++
		if step.field != "" {
			original := form.fields[step.field[0]-'a'].question
			if !strings.Contains(q.Question, `"`+step.field+`"`) || !slices.Equal(q.Options, original.Options) ||
				step.reason != "" && !strings.Contains(strings.TrimSuffix(q.Question, original.Question), step.reason) {
				t.Fatalf("wrong prompt at step %d: %s", at, q.Question)
			}
		}
		return step.value, nil
	})
	want := map[string]any{"a": "kept", "b": int64(5), "c": "red", "d": false, "e": json.Number("0.25"), "f": "文🚀"}
	if err != nil || answer.Action != "accept" || at != len(steps) || !reflect.DeepEqual(answer.Content, want) {
		t.Fatalf("action=%q after %d steps, err=%v", answer.Action, at, err)
	}
}

func TestFormReviewRequiresLiveSubmit(t *testing.T) {
	form := testForm(t, map[string]any{"a": map[string]string{"type": "string"}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	answer, err := form.ask(ctx, func(_ context.Context, q driver.Question) (string, error) {
		calls++
		if calls == 1 {
			return "a", nil
		}
		cancel()
		return "/submit", nil
	})
	if !errors.Is(err, context.Canceled) || answer.Action == "accept" || calls != 2 {
		t.Fatalf("action=%q after %d steps, err=%v", answer.Action, calls, err)
	}
}

func TestFormNumericBoundariesAndExactReview(t *testing.T) {
	form := testForm(t, map[string]any{
		"a": wireObject{"type": "integer", "maximum": int64(9007199254740992)},
		"b": wireObject{"type": "number", "minimum": json.Number("0.50000000000000001")},
	})
	const exact = `{"a":9007199254740992,"b":0.50000000000000001}`
	steps := []string{"9007199254740993", "9007199254740992", "0.5", "0.50000000000000001", "/submit"}
	at := 0
	answer, err := form.ask(t.Context(), func(_ context.Context, q driver.Question) (string, error) {
		if at >= len(steps) || at == 1 && !strings.Contains(q.Question, "maximum") || at == 3 && !strings.Contains(q.Question, "minimum") ||
			at == 4 && !strings.HasSuffix(q.Question, exact) {
			t.Fatalf("unexpected step %d: %s", at, q.Question)
		}
		at++
		return steps[at-1], nil
	})
	if err != nil || at != len(steps) || string(asJSON(answer.Content)) != exact {
		t.Fatalf("answer=%v, err=%v", answer, err)
	}
}

func TestFormReviewBoundaryAndActions(t *testing.T) {
	form := testForm(t, map[string]any{"a": map[string]string{"type": "string"}})
	full := strings.Repeat("a", maxApprovalSummary-len(form.review(map[string]any{"a": ""})[0]))
	long := full + "b"
	for _, tc := range []struct {
		name          string
		answers       []string
		action, value string
	}{
		{"exactly full", []string{full, "/submit"}, "accept", full},
		{"invalid action on full page", []string{full, "invalid", "/submit"}, "accept", full},
		{"no early submit", []string{long, "/submit", "/next", "/back", "/next", "/submit"}, "accept", long},
		{"edit and review again", []string{long, "/next", "/edit", "replacement", "invalid", "/submit"}, "accept", "replacement"},
		{"decline while filling", []string{"/decline"}, "decline", ""},
		{"cancel while retrying", []string{"", "/cancel"}, "cancel", ""},
		{"decline page one", []string{long, "/decline"}, "decline", ""},
		{"cancel last page", []string{long, "/next", "/cancel"}, "cancel", ""},
		{"keep skipped field absent", []string{"old", "/edit", "/skip", "/submit"}, "accept", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := 0
			answer, err := form.ask(t.Context(), func(_ context.Context, q driver.Question) (string, error) {
				if at >= len(tc.answers) || len(q.Question) > maxApprovalSummary || !utf8.ValidString(q.Question) {
					t.Fatalf("unexpected question at %d, %d bytes", at, len(q.Question))
				}
				if at == 1 && tc.answers[0] == full && len(q.Question) != maxApprovalSummary {
					t.Fatal("the full single page was split")
				}
				if at == 1 && tc.answers[0] == long && slices.Contains(q.Options, "/submit") {
					t.Fatal("an intermediate page offered submission")
				}
				if at > 0 && tc.answers[at-1] == "invalid" && !strings.Contains(q.Question, "Invalid action") {
					t.Fatal("invalid review action was not explained")
				}
				if tc.answers[at] == "/submit" && tc.value == "replacement" && !strings.HasSuffix(q.Question, `{"a":"replacement"}`) {
					t.Fatal("edit did not replace the review")
				}
				at++
				return tc.answers[at-1], nil
			})
			if err != nil || at != len(tc.answers) || answer.Action != tc.action || tc.value != "" && answer.Content["a"] != tc.value ||
				tc.value == "" && len(answer.Content) != 0 {
				t.Fatalf("action=%q after %d steps, err=%v", answer.Action, at, err)
			}
		})
	}
}

func TestFormRetryFullQuestionAndStop(t *testing.T) {
	form := testForm(t, map[string]any{"count": map[string]string{"type": "integer"}})
	field := &form.fields[0]
	field.question.Question += strings.Repeat("x", maxApprovalSummary-len(field.question.Question))
	for _, stop := range []string{"/cancel", "/decline"} {
		asked := 0
		answer, err := form.ask(t.Context(), func(_ context.Context, q driver.Question) (string, error) {
			asked++
			if asked == 1 {
				return "not-an-integer", nil
			}
			if asked != 2 || len(q.Question) > maxApprovalSummary || !strings.Contains(q.Question, "integer") || !strings.Contains(q.Question, `"count"`) ||
				strings.Contains(q.Question, "not-an-integer") || !slices.Equal(q.Options, field.question.Options) {
				t.Fatal("invalid retry of a full question")
			}
			return stop, nil
		})
		if err != nil || asked != 2 || answer.Action != stop[1:] || answer.Content != nil {
			t.Fatalf("action=%q after %d steps, err=%v", answer.Action, asked, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := form.ask(ctx, func(context.Context, driver.Question) (string, error) {
		t.Fatal("published a question after cancellation")
		return "", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFormOneReplyAfterReview(t *testing.T) {
	request := asJSON(wireObject{"jsonrpc": rpcVersion, "id": "form", "method": elicitationMethod, "params": wireObject{
		"sessionId": opaqueRef, "mode": "form", "message": "Fill in the form.",
		"requestedSchema": wireObject{"properties": wireObject{"a": wireObject{"type": "string"}, "b": wireObject{"type": "integer"}}},
	}})
	f := approvalScript(t, false, func(fixture) []permissionStep {
		return []permissionStep{{Frames: []json.RawMessage{request}, Read: 1, Action: "end_turn"}}
	})
	writeJSON(t, filepath.Join(f.configDir, providerconfig.Filename), wireObject{
		"model": "work/" + testModel, "provider": wireObject{"work": wireObject{
			"driver": ID, "executable": fixtureBinary, "acp_profile": "local-command", "auth_mode": "local",
		}},
	})
	snapshot, err := providerconfig.LoadSnapshot(f.configDir)
	if err != nil {
		t.Fatal(err)
	}
	f.instance, err = snapshot.OfficialInstance(ID, "work")
	if err != nil {
		t.Fatal(err)
	}
	h := f.open(t, t.Context())
	long := strings.Repeat("文", 1500)
	steps := []string{long, "invalid", "7", "/submit", "/next", "/submit"}
	var events eventLog
	_, err = h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Approve: unexpectedFixtureApproval, Emit: events.emit, Ask: func(context.Context, driver.Question) (string, error) {
		if len(steps) == 0 {
			return "", errors.New("unexpected additional question")
		}
		text := steps[0]
		steps = steps[1:]
		return text, nil
	}})
	if err != nil || len(steps) != 0 || len(events.snapshot()) != 0 {
		t.Fatalf("unconsumed answers=%d, err=%v", len(steps), err)
	}
	requireTreeClose(t, h)
	_, replies := f.transcript(t, "initialize", "session/new", "session/prompt")
	if len(replies) != 1 || string(replies[0].ID) != `"form"` || replies[0].Error != nil {
		t.Fatal("missing or repeated form reply")
	}
	requireParams(t, replies[0].Result, wireObject{"action": "accept", "content": wireObject{"a": long, "b": 7}})
}
