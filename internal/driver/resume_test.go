package driver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivateResumePointAndToolEvidence(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, p := range []ResumePoint{{LastMessageID: 1, NativeSHA256: digest}, {TurnID: "turn", ToolsSHA256: digest}} {
		raw, err := json.Marshal(p)
		var got ResumePoint
		if err != nil || json.Unmarshal(raw, &got) != nil || got != p || p.ValidFor("claude") || p.ValidFor(NativeID) == p.ValidFor("codex") {
			t.Fatalf("point: %s", raw)
		}
		for _, invalid := range []string{
			strings.Replace(string(raw), digest, strings.ToUpper(digest), 1),
			strings.Replace(string(raw), digest, digest[:63], 1),
			`{"last_message_id":0,` + string(raw[1:]), `{"turn_id":null,` + string(raw[1:]),
			`{"tools_sha256":"` + digest + `",` + string(raw[1:]),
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
