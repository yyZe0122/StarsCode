package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func fallbackFrame(direction string) fixtureAction {
	return rootFrame("system", wireObject{
		"subtype": "model_refusal_fallback", "uuid": newSessionID(), "trigger": "refusal", "direction": direction,
		"original_model": "from-" + wireSentinel, "fallback_model": "to-" + wireSentinel,
		"message": wireSentinel, "classification": wireSentinel, "explanation": wireSentinel,
	})
}

func TestClaudeModelFallbackProjection(t *testing.T) {
	session := fallbackFrame("retry")
	sticky := fallbackFrame("sticky")
	sticky.Frame["scope"] = "session"
	local := fallbackFrame("revert")
	local.Frame["scope"] = "local"
	result := finishTurn("completed")
	result.Frame["result"] = "complete artifact"
	f := scriptedPolicyFixture(t, false, initPolicy(), session, session, deltaFrame("answer"), sticky, local, local, result)
	var ref string
	for _, planet := range []bool{false, true} {
		h := f.bindTurn(t, t.Context(), ref, driver.RuleBundle{})
		ref = h.Ref()
		var events []driver.Event
		got, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{WorkflowPlanet: planet, Emit: func(e driver.Event) {
			events = append(events, e)
		}})
		closeTree(t, h)
		want := "answer"
		if planet {
			want = "complete artifact"
		}
		if err != nil || got != want || !reflect.DeepEqual(events, []driver.Event{
			{Type: "model_fallback", Text: "session"}, {Type: "delta", Text: "answer"},
			{Type: "model_fallback", Text: "local"},
			{Type: "usage", Usage: &providerapi.Usage{Reported: providerapi.UsageInput | providerapi.UsageOutput, InputTokens: 1, OutputTokens: 2}},
		}) {
			t.Fatalf("reply %q, events %+v, error %v", got, events, err)
		}
	}
	sessions := f.eventsOf(t, "session")
	if len(f.eventsOf(t, "input:user")) != 2 || len(sessions) != 2 ||
		!slices.Equal(sessions[0].Args, wantSessionArgs("--session-id="+ref, "bypassPermissions")) ||
		!slices.Equal(sessions[1].Args, wantSessionArgs("--resume="+ref, "bypassPermissions")) {
		t.Fatal("fallback changed the model, session or number of user frames")
	}
}

func TestClaudeModelFallbackIgnoresUnverifiedFrames(t *testing.T) {
	script := []fixtureAction{initPolicy()}
	for _, change := range []wireObject{
		{"session_id": unknownUUID}, {"session_id": nil}, {"isReplay": true},
		{"parent_tool_use_id": "tool"}, {"agent_id": "agent"},
		{"user_message_uuid": unknownUUID}, {"user_message_uuids": []string{unknownUUID}},
		{"uuid": nil}, {"uuid": "wrong"}, {"uuid": 42},
		{"subtype": "model_change"}, {"trigger": "unknown"}, {"direction": "unknown"},
		{"original_model": " "}, {"fallback_model": nil}, {"fallback_model": "from-" + wireSentinel}, {"original_model": "\nmodel"},
		{"scope": "private"}, {"scope": nil}, {"scope": ""}, {"scope": true},
	} {
		f := fallbackFrame("retry")
		for k, v := range change {
			f.Frame[k] = v
		}
		script = append(script, f)
	}
	result := finishTurn("completed")
	result.Frame["modelUsage"] = wireObject{"other-model": wireObject{"inputTokens": 9000}}
	script = append(script, deltaFrame("ok"), result, fallbackFrame("sticky"))
	h := scriptedPolicyFixture(t, false, script...).open(t)
	var events []driver.Event
	got, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{Emit: func(e driver.Event) {
		events = append(events, e)
	}})
	closeTree(t, h)
	if err != nil || got != "ok" || len(events) != 2 || events[0].Type != "delta" || events[1].Type != "usage" ||
		events[1].Usage == nil || *events[1].Usage != (providerapi.Usage{Reported: providerapi.UsageInput | providerapi.UsageOutput, InputTokens: 1, OutputTokens: 2}) {
		t.Fatalf("unverified notices affected the turn: %q, %+v, %v", got, events, err)
	}
}

func TestClaudeModelFallbackDeliveryBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ref := newSessionID()
		var stdout bytes.Buffer
		enc := json.NewEncoder(&stdout)
		for _, frame := range []wireObject{
			fallbackFrame("retry").Frame, {"type": "assistant"},
			fallbackFrame("sticky").Frame, {"type": "result"},
		} {
			frame["session_id"] = ref
			if err := enc.Encode(frame); err != nil {
				t.Fatal(err)
			}
		}
		h := newHandle(t.Context(), &proctree.InteractiveProcess{Stdout: io.NopCloser(&stdout)}, ref)
		defer h.stopWork()
		h.turnUser.Store(&userFrame{UUID: newSessionID()})
		bound := make(chan struct{})
		go h.readStdout(nil, bound)
		// Hold the first notification between decoding and dispatch until
		// the input is delivered. Only the notification after the answer counts.
		synctest.Wait()
		h.userComplete.Store(true)
		close(bound)
		<-h.stdoutDone
		if q := h.turnQueue; len(q) != 3 || q[0].frame.Type != "assistant" ||
			q[1].frame.fallbackScope != "session" || q[2].frame.Type != "result" {
			t.Fatal("a pre-delivery notice displaced the current turn's fallback")
		}
	})
}

func TestClaudeModelFallbackReplayBoundary(t *testing.T) {
	f := newFixture(t, "turn-fallback-before-replay")
	var ref string
	for _, step := range []string{"open", "resume", "handoff"} {
		if step == "handoff" {
			ref = ""
		}
		h := f.bindTurn(t, t.Context(), ref, driver.RuleBundle{})
		ref = h.Ref()
		var notices []string
		opts := driver.TurnOptions{Emit: func(e driver.Event) {
			if e.Type == driver.ModelFallback {
				notices = append(notices, e.Text)
			}
		}}
		if step == "handoff" {
			handoff := newHandoff(t)
			opts.Handoff, opts.HandoffApplied = &handoff, func(string) error { return nil }
		}
		got, err := runWithBridge(h, t.Context(), turnInput, opts)
		closeTree(t, h)
		if err != nil || got != "收到" || step == "open" && !slices.Equal(notices, []string{"session"}) ||
			step != "open" && len(notices) != 0 {
			t.Fatalf("%s: %q, %v, notices %v", step, got, err, notices)
		}
	}
}
