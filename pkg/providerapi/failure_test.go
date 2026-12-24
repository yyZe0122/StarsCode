package providerapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestOfficialDiagnosticScope(t *testing.T) {
	for _, test := range []struct{ source, code, category, stage string }{
		{"codex", "config_fallback", "config", "initialize"},
		{"codex", "config_policy_conflict", "config", "initialize"},
		{"codex", "config_unverified", "config", "initialize"},
		{"claude", "session_reset", "driver", "protocol"},
		{"claude", "tool_deferred", "driver", "turn"},
	} {
		err := WithFailure(errors.New("private agent output"), OfficialFailure(test.source, test.code))
		f := FailureOf(err)
		if f == nil || err.Error() != test.code || f.Category != test.category || f.Stage != test.stage || f.Retryable {
			t.Fatalf("unexpected failure for %s: %+v", test.code, f)
		}
		data, err := json.Marshal(f)
		var restored Failure
		if err != nil || json.Unmarshal(data, &restored) != nil || restored != *f {
			t.Fatalf("lost diagnostic %s in transit", test.code)
		}
		restored.Source = "acp"
		if restored.Valid() {
			t.Fatalf("accepted unrelated source for %s", test.code)
		}
	}
}

func TestRuntimeReasonScope(t *testing.T) {
	for _, tc := range []struct{ source, code, reason string }{
		{"codex", "protocol_invalid", "tool_interface"}, {"codex", "protocol_invalid", "tool_identity"},
		{"codex", "protocol_invalid", "tool_permission"}, {"codex", "protocol_invalid", "tool_input"},
		{"codex", "protocol_invalid", "tool_completion"}, {"codex", "protocol_invalid", "request_duplicate"},
		{"codex", "protocol_invalid", "receipt"}, {"codex", "driver_unknown", "approval"},
		{"codex", "driver_unknown", "request_duplicate"}, {"codex", "driver_unknown", "request_withdrawn"},
		{"claude", "driver_unknown", "receipt"}, {"claude", "driver_unknown", "request_withdrawn"},
		{"acp", "driver_unknown", "approval"}, {"acp", "driver_unknown", "receipt"},
		{"core", "turn_unknown", "workflow_supervision"},
	} {
		f := NewFailure(tc.code)
		f.Source, f.RuntimeReason = tc.source, tc.reason
		raw, err := json.Marshal(f)
		var got Failure
		if err != nil || json.Unmarshal(raw, &got) != nil || got != *f {
			t.Fatal("lost runtime reason", tc, err)
		}
		for _, change := range [][2]string{
			{tc.source, "antigravity"}, {f.Stage + `"`, `rpc"`}, {`"retryable":false`, `"retryable":true`},
			{`"runtime_reason":`, `"check":"model_list","runtime_reason":`},
			{`"runtime_reason":`, `"runtime_reason":"receipt","runtime_reason":`},
			{`"` + tc.reason + `"`, `null`}, {`"` + tc.reason + `"`, `""`}, {tc.reason, "PRIVATE"},
		} {
			if json.Unmarshal([]byte(strings.Replace(string(raw), change[0], change[1], 1)), &got) == nil {
				t.Fatal("invalid runtime reason accepted", tc, change)
			}
		}
	}
	for _, tc := range []struct{ source, code, reason string }{
		{"claude", "protocol_invalid", "tool_input"}, {"acp", "driver_unknown", "request_withdrawn"},
		{"codex", "driver_unknown", "tool_interface"}, {"codex", "protocol_invalid", "workflow_supervision"},
		{"codex", "turn_failed", "approval"}, {"core", "command_failed", "workflow_supervision"},
	} {
		f := NewFailure(tc.code)
		f.Source, f.RuntimeReason = tc.source, tc.reason
		if _, err := json.Marshal(f); err == nil {
			t.Fatal("accepted cross-source reason", tc)
		}
	}
}
