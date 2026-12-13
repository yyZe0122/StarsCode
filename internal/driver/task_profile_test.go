package driver

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestTaskProfileRef(t *testing.T) {
	plain, err := ParseTaskArguments([]byte(`{"prompt":"inspect"}`))
	if err != nil || plain.ProfileRef != nil || plain.Spec() != (NodeSpec{}) {
		t.Fatalf("unexpected defaults: %+v, %v", plain, err)
	}
	want := ProfileRef{Scope: WorkspaceScope, ProfileID: "review_v2", Revision: strings.Repeat("0f", 32)}
	raw, _ := json.Marshal(want)
	ref := string(raw)
	args, err := ParseTaskArguments([]byte(`{"prompt":" inspect ","task_id":"old","kind":"explore","model":"work/vendor/model",
		"independent":true,"worktree":false,"profile_ref":` + ref + `}`))
	spec := args.Spec()
	if err != nil || args.Prompt != " inspect " || !args.Independent || spec.TaskID != "old" ||
		spec.ProfileRef == nil || *spec.ProfileRef != want || spec.Worktree == nil || *spec.Worktree ||
		spec.Selection != (Selection{Role: "explore", Model: "work/vendor/model"}) {
		t.Fatalf("changed task arguments: %+v, %v", spec, err)
	}
	for _, value := range []string{
		`null`, `[]`, `{}`, ref + `,"\u0070rofile_ref":` + ref,
		strings.Replace(ref, "workspace", "other", 1),
		strings.Replace(ref, "review_v2", "../review", 1),
		strings.Replace(ref, want.Revision, "absent", 1),
		strings.Replace(ref, `"scope":`, `"scope":"global","\u0073cope":`, 1),
		strings.Replace(ref, `"scope":`, `"initial_prompt":"secret","scope":`, 1),
	} {
		got, err := ParseTaskArguments([]byte(`{"prompt":"inspect","profile_ref":` + value + `}`))
		if err != InvalidSelection || got != (TaskArguments{}) {
			t.Errorf("invalid profile_ref %s returned %+v, %v", value, got, err)
		}
	}
}

func TestTaskProfileRefSchema(t *testing.T) {
	var schema struct {
		Type                 string
		Required             []string
		AdditionalProperties *bool
		Properties           map[string]struct {
			Type, Pattern string
			Enum          []Scope
		}
	}
	if err := json.Unmarshal([]byte(TaskProfileRefSchema), &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(p) != 3 ||
		!slices.Equal(schema.Required, []string{"scope", "profile_id", "revision"}) ||
		p["scope"].Type != "string" || !slices.Equal(p["scope"].Enum, []Scope{GlobalScope, WorkspaceScope, ProjectScope}) ||
		p["profile_id"].Type != "string" || p["profile_id"].Pattern != rolePattern.String() ||
		p["revision"].Type != "string" || p["revision"].Pattern != profileRevision.String() {
		t.Fatalf("task profile_ref schema disagrees with ProfileRef: %+v", schema)
	}
}
