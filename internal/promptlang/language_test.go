package promptlang

import (
	"encoding/json"
	"testing"
)

func TestPromptLanguage(t *testing.T) {
	type request struct {
		Language Language `json:"prompt_language,omitempty"`
	}
	for raw, want := range map[string]string{
		`{}`:                       "English",
		`{"prompt_language":"en"}`: "English",
		`{"prompt_language":"zh"}`: "中文",
	} {
		var req request
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatal(err)
		}
		if got := req.Language.Text("中文", "English"); got != want {
			t.Errorf("%s selected %q, want %q", raw, got, want)
		}
		if encoded, err := json.Marshal(req); err != nil || string(encoded) != raw {
			t.Errorf("round trip for %s returned %s, %v", raw, encoded, err)
		}
	}
	for _, raw := range []string{`null`, `""`, `"system"`, `"zh-CN"`, `"EN"`, `" zh"`, `false`, `1`, `[]`, `{}`} {
		req := request{Language: ZH}
		if err := json.Unmarshal([]byte(`{"prompt_language":`+raw+`}`), &req); err == nil || req.Language != ZH {
			t.Errorf("unexpected language change for %s: %q, %v", raw, req.Language, err)
		}
	}
}
