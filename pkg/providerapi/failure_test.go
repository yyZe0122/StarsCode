package providerapi

import (
	"encoding/json"
	"errors"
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
