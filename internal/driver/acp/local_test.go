package acp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func localFixture(t *testing.T, s scenario, mode string) fixture {
	t.Helper()
	f := newFixture(t, s)
	work := wireObject{"driver": ID, "executable": fixtureBinary, "acp_profile": "local-command", "auth_mode": "local"}
	if mode != "" {
		work["acp_mode"] = mode
	}
	writeJSON(t, filepath.Join(f.configDir, providerconfig.Filename), wireObject{
		"model": "work/" + testModel, "provider": wireObject{"work": work},
	})
	snapshot, err := providerconfig.LoadSnapshot(f.configDir)
	if err != nil {
		t.Fatal(err)
	}
	f.instance, err = snapshot.OfficialInstance(ID, "work")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestLocalModelSwitchRebindsThoughtLevel(t *testing.T) {
	level := func(id, current string, values ...string) wireObject {
		var choices []wireObject
		for _, v := range values {
			choices = append(choices, wireObject{"value": v, "name": v})
		}
		return wireObject{"id": id, "category": "thought_level", "name": "Reasoning", "type": "select", "currentValue": current, "options": choices}
	}
	options := func(model, mode string, others ...wireObject) json.RawMessage {
		items := []wireObject{selector(model, []any{option(otherModel, "Other"), option(testModel, "Target")})}
		if mode != "" {
			items = append(items, wireObject{"id": "mode", "category": "mode", "type": "select", "name": "Mode", "currentValue": mode,
				"options": []any{option("ask", "Ask"), option("edit", "Edit")}})
		}
		return asJSON(append(items, others...))
	}
	old := level("previous", "high", "high", "auto")
	low := level("reasoning", "low", "low", "high")
	high := level("reasoning", "high", "low", "high")
	start := options(otherModel, "ask", old)
	switched := options(testModel, "ask", low)
	atHigh := options(testModel, "ask", high)
	confirmed := bindingResult("", atHigh)
	switchedMode := bindingResult("", options(testModel, "edit", low))
	notice := func(snapshot json.RawMessage) json.RawMessage {
		return wireUpdate(opaqueRef, wireObject{"sessionUpdate": "config_option_update", "configOptions": snapshot})
	}
	empty := asJSON(wireObject{})
	for _, tc := range []struct {
		name, mode, effort          string
		first, reply, before, after json.RawMessage
		afterAck, rest              []json.RawMessage
		eof, ok                     bool
	}{
		{name: "added before reply", first: options(otherModel, "ask"), before: switched, reply: switched, effort: "high", rest: []json.RawMessage{confirmed}, ok: true},
		{name: "early snapshot and empty acknowledgement", first: start, before: switched, effort: "high", rest: []json.RawMessage{confirmed}, ok: true},
		{name: "empty acknowledgement then new model snapshot", first: start, effort: "high", afterAck: []json.RawMessage{
			assistantOutput(wireSecret), wireUpdate(opaqueRef, wireObject{"sessionUpdate": "current_mode_update", "currentModeId": "ask"}),
			asJSON(wireObject{"jsonrpc": rpcVersion, "id": 0, "result": wireObject{"configOptions": atHigh}}), notice(switched),
		}, rest: []json.RawMessage{confirmed}, ok: true},
		{name: "empty acknowledgement then snapshot before mode", first: start, mode: "edit", effort: "high", afterAck: []json.RawMessage{notice(switched)},
			rest: []json.RawMessage{switchedMode, bindingResult("", options(testModel, "edit", high))}, ok: true},
		{name: "new default already matches after acknowledgement", first: start, effort: "high", afterAck: []json.RawMessage{notice(atHigh)}, ok: true},
		{name: "empty effort acknowledgement then confirmation", first: start, reply: switched, effort: "high", rest: []json.RawMessage{empty}, afterAck: []json.RawMessage{notice(atHigh)}, ok: true},
		{name: "effort confirmation then empty acknowledgement", first: start, reply: switched, effort: "high", rest: []json.RawMessage{empty}, after: atHigh, ok: true},
		{name: "effort value echo needs no snapshot", first: start, reply: switched, effort: "high", rest: []json.RawMessage{asJSON(wireObject{"configId": "reasoning", "value": "high"})}, ok: true},
		{name: "no explicit effort needs no snapshot", first: start, ok: true},
		{name: "default refreshed after empty acknowledgement", first: start, afterAck: []json.RawMessage{notice(switched)}, ok: true},
		{name: "default refreshed while setting mode", first: start, mode: "edit", after: switched, rest: []json.RawMessage{switchedMode}, ok: true},
		{name: "conflicting defaults in snapshot and reply", first: start, before: switched, reply: atHigh, effort: "high"},
		{name: "reset in full reply", first: start, reply: switched, effort: "high", rest: []json.RawMessage{confirmed}, ok: true},
		{name: "same selector reset", first: options(otherModel, "ask", high), reply: switched, effort: "high", rest: []json.RawMessage{confirmed}, ok: true},
		{name: "delayed notification before effort reply", first: start, reply: switched, after: switched, effort: "high", rest: []json.RawMessage{confirmed}, ok: true},
		{name: "delayed notification before mode reply", first: start, reply: switched, after: switched, mode: "edit", effort: "high",
			rest: []json.RawMessage{switchedMode, bindingResult("", options(testModel, "edit", high))}, ok: true},
		{name: "removed with default effort", first: options(otherModel, "", old), reply: options(testModel, ""), ok: true},
		{name: "new default retained", first: start, reply: switched, after: switched, ok: true},
		{name: "removed explicit level", first: options(otherModel, "", old), reply: options(testModel, ""), effort: "high"},
		{name: "invalid explicit level", first: start, reply: options(testModel, "ask", level("previous", "auto", "auto")), effort: "high"},
		{name: "stale choices after empty acknowledgement", first: start, effort: "high", eof: true},
		{name: "late model mismatch", first: start, effort: "high", afterAck: []json.RawMessage{notice(start)}},
		{name: "late mode drift", first: start, effort: "high", afterAck: []json.RawMessage{notice(options(testModel, "edit", low))}},
		{name: "late snapshot removed effort", first: start, effort: "high", afterAck: []json.RawMessage{notice(options(testModel, "ask"))}},
		{name: "ambiguous new level", first: start, reply: options(testModel, "ask", low, old)},
		{name: "mode removed", first: start, reply: options(testModel, "")},
		{name: "mode drift", first: start, reply: options(testModel, "edit", low)},
		{name: "early mode drift", first: start, before: options(testModel, "edit", low), reply: switched},
		{name: "model drift", first: start, reply: options(otherModel, "ask", low)},
		{name: "unrelated added option", first: start, reply: options(testModel, "ask", low, wireObject{"id": "auto", "type": "boolean", "currentValue": true})},
		{name: "mode setter changed effort", first: start, reply: switched, mode: "edit", rest: []json.RawMessage{bindingResult("", options(testModel, "edit", high))}},
		{name: "mode setter removed effort", first: start, reply: switched, mode: "edit", effort: "high", rest: []json.RawMessage{bindingResult("", options(testModel, "edit"))}},
		{name: "effort not confirmed", first: start, reply: switched, effort: "high", rest: []json.RawMessage{bindingResult("", switched)}},
		{name: "empty effort acknowledgement", first: start, reply: switched, effort: "high", rest: []json.RawMessage{empty}, eof: true},
		{name: "late effort mismatch", first: start, reply: switched, effort: "high", rest: []json.RawMessage{empty}, afterAck: []json.RawMessage{notice(switched)}},
		{name: "delayed mode drift", first: start, reply: switched, after: options(testModel, "edit", low), effort: "high", rest: []json.RawMessage{confirmed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := turnScenario("script")
			s.SessionResult, s.SetResult = bindingResult(opaqueRef, tc.first), bindingResult("", tc.reply)
			s.SetNotice, s.SetAfter, s.AfterAck, s.SetRest = tc.before, tc.after, tc.afterAck, tc.rest
			if tc.eof {
				s.Setter = "eof-after-ack"
			}
			s.Updates = []json.RawMessage{messageChunk("agent_message_chunk", "done")}
			f := localFixture(t, s, tc.mode)
			spec := f.spec("")
			spec.Effort = &tc.effort
			h := bindTestTurn(t, f.backend(), spec)
			methods := []string{"initialize", "session/new", "session/set_config_option"}
			for range tc.rest {
				methods = append(methods, "session/set_config_option")
			}
			if tc.ok {
				got, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Approve: unexpectedFixtureApproval})
				if err != nil || got != "done" {
					t.Fatalf("turn = %q, %v", got, err)
				}
				methods = append(methods, "session/prompt")
			} else if tc.eof {
				got, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Approve: unexpectedFixtureApproval})
				assertTurnError(t, got, err, driver.ModelUnavailable)
				requireACPFailure(t, err, "process_exit")
			} else {
				requireTurnRejected(t, h, driver.ModelUnavailable)
			}
			if _, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{}); !errors.Is(err, errTurnUsed) {
				t.Fatalf("repeated attempt: %v", err)
			}
			requireTreeClose(t, h)
			requests := f.requests(t, methods...)
			requireParams(t, requests[2].Params, wireObject{"sessionId": opaqueRef, "configId": modelConfigID, "value": testModel})
			for i := range tc.rest {
				id, value := "reasoning", tc.effort
				if i == 0 && tc.mode != "" {
					id, value = "mode", tc.mode
				}
				requireParams(t, requests[i+3].Params, wireObject{"sessionId": opaqueRef, "configId": id, "value": value})
			}
		})
	}
}

func TestLocalOptionWaitBeforePrompt(t *testing.T) {
	history, err := driver.NewHandoff("history")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		frame json.RawMessage
		want  error
	}{
		{"other session", wireUpdate("other", wireObject{"sessionUpdate": "config_option_update", "configOptions": flatOptions(testModel)}), errSessionUpdateID},
		{"reverse request", readPermissionFrame(17, "before-prompt"), errClientRequest},
		{"cancelled", nil, context.Canceled},
		{"missing snapshot", nil, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := turnScenario("script")
			s.SessionResult = bindingResult(opaqueRef, flatOptions(otherModel))
			s.Setter = "collect-after-ack"
			s.AfterAck = []json.RawMessage{assistantOutput(wireSecret)}
			if tc.frame != nil {
				s.AfterAck = append(s.AfterAck, tc.frame)
			}
			f := localFixture(t, s, "")
			spec := f.spec("")
			spec.Effort = new("high")
			h := bindTestTurn(t, f.backend(), spec)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := runAsync(h, ctx, turnInput, driver.TurnOptions{
				Handoff:        &history,
				HandoffApplied: func(string) error { t.Error("pre-prompt delivery receipt"); return nil },
				Emit:           func(driver.Event) { t.Error("pre-prompt output") },
			})
			if tc.want == context.Canceled {
				f.waitEvent(t, "ack-written", "")
				cancel()
			}
			got := waitForResult(t, done)
			assertTurnError(t, got.text, got.err, tc.want)
			requireTreeClose(t, h)
			_, replies := f.transcript(t, "initialize", "session/new", "session/set_config_option")
			if tc.want == errClientRequest {
				requireClientRejection(t, replies, "17")
			} else if len(replies) != 0 {
				t.Fatalf("unexpected replies: %v", replies)
			}
		})
	}
}

func TestACPOptionDisplayMetadataAndUnknownTypes(t *testing.T) {
	model := selector(testModel, []any{wireObject{"value": testModel, "name": 7, "description": wireObject{"text": "localized"}}})
	model["name"], model["description"] = nil, []string{"localized"}
	extension := wireObject{"type": "range", "id": "context", "currentValue": 4096}
	options, err := readOptions(asJSON([]any{extension, model}))
	if err != nil || len(options) != 1 || options[0].Name != modelConfigID || options[0].Values[0].Name != testModel {
		t.Fatalf("display fallback changed choices: %+v %v", options, err)
	}
	for _, axis := range []string{"mode", "model", "thought_level"} {
		extension["category"] = axis
		if _, err := readOptions(asJSON([]any{extension, model})); !errors.Is(err, errModelOptions) {
			t.Fatalf("unrecognized %s selector: %v", axis, err)
		}
	}
}

func TestLocalSetterNotificationsCannotRollBack(t *testing.T) {
	old := kimiModeOptions(testModel, "mode", "mode", "default")
	newMode := kimiModeOptions(testModel, "mode", "mode", "yolo")
	notice := func(options json.RawMessage) map[string]json.RawMessage {
		return map[string]json.RawMessage{"sessionUpdate": asJSON("config_option_update"), "configOptions": options}
	}
	for _, updated := range []map[string]json.RawMessage{
		notice(newMode),
		{"sessionUpdate": asJSON("current_mode_update"), "currentModeId": asJSON("yolo")},
	} {
		h := Handle{local: &localSelection{}}
		if err := h.local.bindOptions(notice(old)); err != nil {
			t.Fatal(err)
		}
		h.local.setting = h.local.selected["mode"]
		h.local.setting.CurrentValue = "yolo"
		prior := map[string]json.RawMessage{"sessionUpdate": asJSON("current_mode_update"), "currentModeId": asJSON("default")}
		for _, u := range []map[string]json.RawMessage{notice(old), prior, updated} {
			if err := h.checkSelectionUpdate(u); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.checkSelectionUpdate(notice(old)); !errors.Is(err, errModelDrift) {
			t.Fatalf("accepted stale mode after its successor: %v", err)
		}
	}
}
