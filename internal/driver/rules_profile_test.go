package driver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRuleSummaryProfileRefIsolation(t *testing.T) {
	ref := ProfileRef{Scope: WorkspaceScope, ProfileID: "review", Revision: strings.Repeat("a", 64)}
	input := RuleSummary{Sources: []RuleSource{
		{Level: GlobalRules, File: "AGENTS.md"},
		{Level: ProfileRules, File: "profile-review.json", ProfileRef: &ref},
	}}
	bundle := NewRuleBundle("", input)
	ref.ProfileID = "changed"
	copy := bundle.Summary()
	if copy.Sources[0].ProfileRef != nil || copy.Sources[1].ProfileRef.ProfileID != "review" {
		t.Fatalf("bundle retained input references: %+v", copy.Sources)
	}
	copy.Sources[1].ProfileRef.Scope = ProjectScope
	got := bundle.Summary()
	raw, err := json.Marshal(got.Sources)
	want := `[{"level":"global","file":"AGENTS.md","merged_runes":0,"kept_runes":0},` +
		`{"level":"profile","file":"profile-review.json","profile_ref":{"scope":"workspace","profile_id":"review","revision":"` + ref.Revision +
		`"},"merged_runes":0,"kept_runes":0}]`
	if err != nil || string(raw) != want {
		t.Fatalf("sources after editing a copy = %s, %v", raw, err)
	}
}
