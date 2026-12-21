package driver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivateResumePointAndToolEvidence(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for id, p := range map[string]ResumePoint{
		NativeID:      {LastMessageID: 1, NativeSHA256: digest},
		"codex":       {TurnID: "turn", ToolsSHA256: digest},
		"antigravity": {AgyStep: 1, AgySHA256: digest},
	} {
		raw, err := json.Marshal(p)
		var got ResumePoint
		if err != nil || json.Unmarshal(raw, &got) != nil || got != p {
			t.Fatalf("point: %s", raw)
		}
		for _, owner := range []string{NativeID, "codex", "antigravity", "claude", "acp"} {
			if p.ValidFor(owner) != (id == owner) {
				t.Fatalf("%s point, owner %s", id, owner)
			}
		}
		for _, invalid := range []string{
			strings.Replace(string(raw), digest, strings.ToUpper(digest), 1),
			strings.Replace(string(raw), digest, digest[:63], 1),
			`{"last_message_id":0,` + string(raw[1:]), `{"turn_id":null,` + string(raw[1:]),
			`{"tools_sha256":"` + digest + `",` + string(raw[1:]),
			`{"agy_step":0,` + string(raw[1:]), `{"agy_sha256":"",` + string(raw[1:]),
			`{"agy_step":0,"agy_sha256":"` + digest + `"}`, `{"agy_step":1,"tools_sha256":"` + digest + `"}`,
		} {
			if json.Unmarshal([]byte(invalid), &got) == nil {
				t.Fatal("accepted", invalid)
			}
		}
	}
	e := Event{Type: "tool_end", Tool: "shell", ToolEvidence: &ToolEvidence{Kind: "shell", State: "failed", ExitCode: new(1)}}
	raw, err := json.Marshal(e)
	var replay Event
	if err != nil || string(raw) != `{"type":"tool_end","tool":"shell"}` || json.Unmarshal(raw, &replay) != nil || replay.ToolEvidence != nil {
		t.Fatal(string(raw), err)
	}
}
