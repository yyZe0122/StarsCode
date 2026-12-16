package localipc

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// These are also the desktop bridge's canonical fixtures. The empty graph is
// a physical read, not a runnable workflow.
func TestWorkflowPresetWire(t *testing.T) {
	for base, target := range map[string]any{
		`{"schema_version":1,"profile_id":"role","display_name":"Role","state":"active","kind":"planet","role":"general","initial_prompt":"","binding":{"slot":"default"},"mode":"plan","permission_ceiling":[],"worktree":"inherit","input_modalities":["text"],"output_modalities":["text"]}`: new(agentprofile.ProfileV1),
		`{"schema_version":1,"workflow_id":"flow","display_name":"Flow","state":"active","nodes":[],"edges":[],"terminal_ids":[],"limits":{"default_node_retries":0,"max_reworks_per_edge":0,"max_total_attempts":8}}`:                                                                          new(workflow.WorkflowV1),
		`{"profile_id":"role","display_name":"Role","kind":"planet","scope":"global","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","state":"active"}`:                                                                                                           new(ProfileSummary),
	} {
		for _, key := range []string{"", "quick", "review", "fix", "delivery", "fullstack", "docs"} {
			want := base
			if key != "" {
				want = base[:len(base)-1] + `,"workflow_preset":"` + key + `"}`
			}
			if err := json.Unmarshal([]byte(want), target); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(target)
			if err != nil || string(raw) != want {
				t.Fatalf("%T canonical = %s, %v", target, raw, err)
			}
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(want)))
			switch v := target.(type) {
			case *agentprofile.ProfileV1:
				if ref, err := v.Ref(driver.GlobalScope); err != nil || ref.Revision != hash || v.Permissions() != 0 {
					t.Fatal(ref, err)
				}
			case *workflow.WorkflowV1:
				if ref, err := v.Ref(driver.GlobalScope); err != nil || ref.Revision != hash || v.Validate() == nil {
					t.Fatal(ref, err)
				}
			}
		}
		for _, value := range []string{`""`, `null`, `false`, `42`, `[]`, `{}`, `"Review"`, `" docs"`, `"other"`, `"docs","workflow_\u0070reset":"review"`} {
			if json.Unmarshal([]byte(base[:len(base)-1]+`,"workflow_preset":`+value+`}`), target) == nil {
				t.Fatalf("%T accepted %s", target, value)
			}
		}
	}
}
