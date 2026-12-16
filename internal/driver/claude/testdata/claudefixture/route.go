package main

import (
	"bufio"
	"errors"
)

func runRoute(in *bufio.Reader, ref, cwd string, init inputFrame) error {
	type fields = map[string]any
	const model = "vendor/claude-sonnet"
	respond := func(req inputFrame, name string, data fields) error {
		if req.RequestID != name || req.Request.Subtype != name {
			return errors.New("unexpected control request")
		}
		return writeFrame(fields{"type": "control_response", "response": fields{"request_id": name, "subtype": "success", "response": data}})
	}
	if err := respond(init, "initialize", fields{"claude_code_version": version, "account": fields{"apiProvider": "firstParty"}, "models": []any{}}); err != nil {
		return err
	}
	listing, err := readInput(in)
	if err != nil {
		return err
	}
	if err := respond(listing, "get_hooks_listing", fields{"policy": fields{"allDisabled": true, "policyHookCount": 0}, "safeMode": fields{"managedHooksStillApply": false}, "hooks": []any{}}); err != nil {
		return err
	}
	user, err := readInput(in)
	if err != nil || user.Type != "user" || user.SessionID != ref {
		return errors.New("invalid routing input")
	}
	const answer = `{"model":"test/result"}`
	for _, frame := range []fields{
		{"type": "system", "subtype": "init", "cwd": cwd, "claude_code_version": version, "model": model, "permissionMode": "dontAsk", "tools": []any{}, "mcp_servers": []any{}, "plugins": []any{}},
		{"type": "assistant", "message": fields{"role": "assistant", "model": model, "content": []fields{{"type": "text", "text": answer}}}},
		{"type": "result", "subtype": "success", "result": answer, "is_error": false, "num_turns": 1, "stop_reason": "end_turn", "permission_denials": []any{}, "modelUsage": fields{model: fields{}}},
	} {
		frame["session_id"], frame["user_message_uuid"] = ref, user.UUID
		if err := writeFrame(frame); err != nil {
			return err
		}
	}
	return nil
}
