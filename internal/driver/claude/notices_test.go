package claude

import (
	"bufio"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func requireClaudeFailure(t *testing.T, err error, code string) {
	t.Helper()
	if f := providerapi.FailureOf(err); f == nil || f.Source != ID || f.Code != code ||
		strings.Contains(err.Error(), wireSentinel) || strings.Contains(err.Error(), unknownUUID) {
		t.Fatalf("expected a redacted Claude %s failure, got %v", code, err)
	}
}

func TestClaudeDiscoveryNotices(t *testing.T) {
	const auth = `{"type":"auth_status","isAuthenticating":false,"output":["` + wireSentinel + `"],"loggedIn":true,"extra":{}}` + "\n"
	const display = `{"type":"system","subtype":"informational","level":"info","content":"` + wireSentinel + `"}` + "\n"
	reply := fmt.Sprintf(`{"type":"control_response","response":{"request_id":"models-1","subtype":"success","response":{"claude_code_version":%q,"models":[{"value":"m"}]}}}`, PinnedVersion) + "\n"
	var account agentenv.Account
	models, err := readModelList(strings.NewReader(auth+display+reply), PinnedVersion, &account)
	if err != nil || len(models) != 1 || models[0].ID != "m" || account.State != "unknown" {
		t.Fatal("display notices changed discovery or proved a login", err)
	}
	_, err = readModelList(strings.NewReader(auth+display), PinnedVersion, nil)
	requireClaudeFailure(t, err, "process_exit")
	for _, tc := range []struct{ frame, code string }{
		{`{"type":"auth_status","isAuthenticating":true,"error":"` + wireSentinel + `"}`, "driver_unknown"},
		{`{"type":"auth_status","isAuthenticating":"false"}`, "protocol_invalid"},
		{`{"type":"auth_status","isAuthenticating":false,"error":{}}`, "protocol_invalid"},
		{`{"type":"result","subtype":"success","is_error":false}`, "protocol_invalid"},
		{`{"type":"control_request","request_id":"x","request":{"subtype":"can_use_tool"}}`, "protocol_invalid"},
		{`{"type":"system","subtype":"future","request_id":"x"}`, "protocol_invalid"},
		{`{"type":"future_banner","level":"info","message":"fine","result":"unexpected"}`, "protocol_invalid"},
	} {
		_, err := readModelList(strings.NewReader(auth+tc.frame+"\n"+reply), PinnedVersion, nil)
		requireClaudeFailure(t, err, tc.code)
	}
}

func TestClaudeNoticesAcrossBindingAndReplay(t *testing.T) {
	f := newFixture(t, "turn-notices")
	for _, step := range []string{"handoff", "resume"} {
		ref := ""
		confirmed := false
		var events []string
		opts := driver.TurnOptions{Emit: func(e driver.Event) { events = append(events, e.Type) }}
		if step == "handoff" {
			handoff := newHandoff(t)
			opts.Handoff = &handoff
			opts.HandoffApplied = func(string) error { confirmed = true; return nil }
		} else {
			ref = f.eventsOf(t, "input:user")[0].SessionID
		}
		h := f.bindTurn(t, t.Context(), ref, driver.RuleBundle{})
		text, err := runWithBridge(h, t.Context(), turnInput, opts)
		if err != nil || text != "收到" || strings.Join(events, ",") != "delta,usage" ||
			confirmed != (step == "handoff") || h.Account().State != "unknown" {
			t.Fatalf("%s: text %q, events %v, confirmed %v, err %v", step, text, events, confirmed, err)
		}
		closeTree(t, h)
	}
	if len(f.eventsOf(t, "input:user")) != 2 {
		t.Fatal("unexpected user delivery count")
	}
}

func TestClaudeBindingRejectsFailuresAndEarlyResults(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"auth-error", "driver_unknown"}, {"policy-reset", "session_reset"}, {"policy-result", "protocol_invalid"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newFixture(t, tc.mode)
			h, err := f.backend().Open(t.Context(), f.spec(""))
			requireFailure(t, h, err, nil, "session binding")
			requireClaudeFailure(t, err, tc.code)
			f.checkStopped(t, 1, 1)
		})
	}
}

func resetNotice() fixtureAction {
	return rootFrame("conversation_reset", wireObject{"new_conversation_id": unknownUUID, "trigger": wireSentinel})
}

func TestClaudeResetOwnershipAndHandoff(t *testing.T) {
	actions := []fixtureAction{initPolicy()}
	for key, value := range (wireObject{"session_id": unknownUUID, "isReplay": true, "agent_id": "child",
		"parent_tool_use_id": "tool", "user_message_uuid": unknownUUID}) {
		other := resetNotice()
		other.Frame[key] = value
		actions = append(actions, other)
	}
	h := scriptedFixture(t, append(actions, deltaFrame("ok"), finishTurn("completed"))...).open(t)
	if text, err := runWithBridge(h, t.Context(), turnInput, noInteractions(t)); err != nil || text != "ok" {
		t.Fatalf("unrelated reset stopped this turn: %q, %v", text, err)
	}
	closeTree(t, h)

	f := scriptedFixture(t, resetNotice(), finishTurn("completed"))
	f.setMode(t, "turn-script-before-replay")
	h = f.open(t)
	handoff := newHandoff(t)
	_, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{
		Handoff: &handoff, HandoffApplied: func(string) error { t.Error("reset acknowledged a handoff"); return nil },
	})
	checkTurnError(t, err, driver.HandoffUnconfirmed)
	requireClaudeFailure(t, err, "session_reset")
	if len(f.eventsOf(t, "input:user")) != 1 || strings.Contains(err.Error(), h.Ref()) {
		t.Fatal("reset caused a resend or exposed the session")
	}
}

func TestClaudeNoticeFailureBeforeClose(t *testing.T) {
	for _, tc := range []struct {
		action fixtureAction
		code   string
	}{
		{rootFrame("auth_status", wireObject{"isAuthenticating": false, "error": wireSentinel}), "driver_unknown"},
		{rootFrame("conversation_reset", wireObject{"new_conversation_id": wireSentinel}), "protocol_invalid"},
		{rootFrame("system", wireObject{"subtype": "status", "permissionMode": "bypassPermissions"}), "permission_denied"},
		{rootFrame("future_action", wireObject{"request": wireObject{"input": wireSentinel}}), "protocol_invalid"},
		{resetNotice(), "session_reset"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			f := scriptedFixture(t, initPolicy(), tc.action, fixtureAction{Exit: true})
			h := f.open(t)
			_, err := runWithBridge(h, t.Context(), turnInput, noInteractions(t))
			requireClaudeFailure(t, err, tc.code)
			var signal driver.Cancellation
			if !errors.As(err, &signal) || signal.At.IsZero() || strings.Contains(err.Error(), h.Ref()) {
				t.Fatal("stream failure lost its original time or exposed session identity")
			}
			f.checkTurnReclaimed(t, h, 0, 0)
		})
	}
}

func TestClaudeDeferredToolIsNotACompletedAnswer(t *testing.T) {
	for _, tc := range []struct {
		key   string
		value any
		code  string
	}{
		{"stop_reason", "tool_deferred", "tool_deferred"},
		{"deferred_tool_use", wireObject{"id": "t", "name": "Bash", "input": wireObject{"command": wireSentinel}}, "tool_deferred"},
		{"deferred_tool_use", wireObject{"id": "t", "name": "Bash", "input": wireSentinel}, "protocol_invalid"},
	} {
		end := finishTurn("completed")
		end.Frame[tc.key] = tc.value
		f := scriptedFixture(t, initPolicy(), end)
		h := f.open(t)
		opts := noInteractions(t)
		opts.ChildFinal = func(string) { t.Error("deferred tool produced a child result") }
		var usage int
		opts.Emit = func(e driver.Event) {
			if e.Type == "usage" {
				usage++
			}
		}
		text, err := runWithBridge(h, t.Context(), turnInput, opts)
		requireClaudeFailure(t, err, tc.code)
		if text != "" || usage != 1 || len(f.decisions(t)) != 0 || len(f.eventsOf(t, "input:user")) != 1 {
			t.Fatal("unexpected projection, approval, or retry")
		}
		f.checkTurnReclaimed(t, h, 0, 0)
	}
}

func TestClaudeRouteNoticeBoundaries(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"route-notices", ""}, {"route-auth-error", "driver_unknown"}, {"route-late-error", "driver_unknown"},
		{"route-deferred", "tool_deferred"}, {"route-reset", "session_reset"}, {"route-web", "protocol_invalid"},
		{"route-web-assistant", "protocol_invalid"}, {"route-web-malformed", "protocol_invalid"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newFixture(t, tc.mode)
			launch, err := agentenv.PrepareContext(t.Context(), f.instance, f.configDir, f.workspace, false)
			if err != nil {
				t.Fatal(err)
			}
			defer launch.Use.Release()
			var meter driver.RouteUsage
			answer, err := Route(t.Context(), launch, testModel, "", "fixture", promptlang.EN, &meter)
			if tc.code == "" {
				if err != nil || answer != `{"model":"test/result"}` {
					t.Fatal("route failed after display notices", err)
				}
			} else {
				requireClaudeFailure(t, err, tc.code)
				if answer != "" {
					t.Error("failed selection returned an answer")
				}
			}
			if len(f.eventsOf(t, "input:user")) != 1 && tc.mode != "route-auth-error" ||
				tc.mode == "route-auth-error" && (!meter.Started.IsZero() || len(f.eventsOf(t, "input:user")) != 0) ||
				tc.mode == "route-deferred" && meter.Usage.InputTokens != 10 {
				t.Fatal("invalid route delivery or meter")
			}
		})
	}
	for _, frame := range []string{
		`{"type":"auth_status","isAuthenticating":true,"tool_name":"Bash"}`,
		`{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool"}}`,
		`{"type":"system","subtype":"status","permissionMode":"default"}`,
		`{"type":"system","subtype":"model_refusal_fallback","fallback_model":"other"}`,
		`{"type":"system","subtype":"hook_started"}`,
		`{"type":"auth_status","isAuthenticating":false,"session_id":"other"}`,
	} {
		q := routeQuery{ref: newSessionID(), output: bufio.NewReader(strings.NewReader(frame + "\n"))}
		if _, err := q.read(""); err == nil || providerapi.FailureOf(err) == nil {
			t.Fatal("unsafe selection stream did not return a classified failure", err)
		}
	}
}
