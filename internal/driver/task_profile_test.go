package driver

import (
	"context"
	"encoding/json"
	"errors"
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
	args, err := ParseTaskArguments([]byte(`{"prompt":" inspect ","independent":true,"profile_ref":` + ref + `,"model":"work/vendor/model"}`))
	if err != nil || args.Prompt != " inspect " || !args.Independent || args.ProfileRef == nil ||
		*args.ProfileRef != want || args.Spec() != (NodeSpec{ProfileRef: args.ProfileRef, Selection: Selection{Model: "work/vendor/model"}}) {
		t.Fatalf("changed profile arguments: %+v, %v", args, err)
	}
	project := strings.Replace(ref, "workspace", "project", 1)
	if got, err := ParseTaskArguments([]byte(`{"prompt":"inspect","profile_ref":` + project + `}`)); err != nil || got.ProfileRef == nil || got.ProfileRef.Scope != ProjectScope {
		t.Fatalf("project profile: %+v, %v", got, err)
	}
	for _, extra := range []string{`"task_id":"old"`, `"kind":"explore"`, `"model":"alias"`, `"effort":"high"`, `"worktree":false`} {
		if _, err := ParseTaskArguments([]byte(`{"prompt":"inspect","profile_ref":` + ref + `,` + extra + `}`)); err == nil {
			t.Errorf("profile with %s accepted", extra)
		}
	}
	for _, value := range []string{
		`null`, `[]`, `{}`, ref + `,"\u0070rofile_ref":` + ref,
		strings.Replace(ref, "workspace", "other", 1),
		strings.Replace(ref, "review_v2", `../review\u0000`, 1),
		strings.Replace(ref, want.Revision, "absent", 1),
		strings.Replace(ref, `"scope":`, `"scope":"global","\u0073cope":`, 1),
		strings.Replace(ref, `"scope":`, `"initial_prompt":"secret","scope":`, 1),
	} {
		got, err := ParseTaskArguments([]byte(`{"prompt":"inspect","profile_ref":` + value + `}`))
		if err != InvalidSelection || got != (TaskArguments{}) {
			t.Errorf("invalid profile_ref %s returned %+v, %v", value, got, err)
		}
	}
	for _, id := range []string{"../review", " 設計 / 🪐 ", strings.Repeat("星", 64)} {
		value := strings.Replace(ref, "review_v2", id, 1)
		got, err := ParseTaskArguments([]byte(`{"prompt":"inspect","profile_ref":` + value + `}`))
		want.ProfileID = id
		if err != nil || got.ProfileRef == nil || *got.ProfileRef != want {
			t.Errorf("profile_ref %s returned %+v, %v", value, got, err)
		}
	}
}

func TestTaskModelChoiceAndResume(t *testing.T) {
	raw := []byte(`{"prompt":" inspect ","kind":"explore","model":"work/vendor/model","effort":"high","independent":true,"worktree":false}`)
	args, err := ParseTaskArguments(raw)
	spec := args.Spec()
	if err != nil || args.Prompt != " inspect " || !args.Independent || spec.TaskID != "" || spec.ProfileRef != nil ||
		spec.Worktree == nil || *spec.Worktree || spec.Effort == nil || *spec.Effort != "high" ||
		spec.Selection != (Selection{Role: "explore", Model: "work/vendor/model"}) {
		t.Fatalf("changed task arguments: %+v, %v", spec, err)
	}
	hosted, err := ParseHostedTask(raw, false)
	if err != nil || !hosted.IndependentNew() || hosted.Spec.Selection != spec.Selection || hosted.Spec.Effort == nil || *hosted.Spec.Effort != "high" {
		t.Fatalf("hosted task changed the choice: %+v, %v", hosted, err)
	}
	resume, err := ParseTaskArguments([]byte(`{"prompt":"inspect","task_id":"old","independent":true}`))
	if err != nil || !resume.Independent || resume.Spec() != (NodeSpec{TaskID: "old"}) {
		t.Fatalf("changed resume arguments: %+v, %v", resume, err)
	}
	for _, fields := range []string{
		`"model":""`, `"model":"alias"`, `"model":"test/"`, `"effort":""`, `"effort":" low"`, `"effort":null`,
		`"effort":"high","\u0065ffort":"low"`, `"model":"test/x","model":"test/y"`, `"driver":"native"`, `"provider":"test"`,
		`"task_id":""`, `"task_id":"old","model":"test/x"`, `"task_id":"old","kind":"general"`,
		`"task_id":"old","effort":"low"`,
	} {
		raw := []byte(`{"prompt":"inspect",` + fields + `}`)
		if got, err := ParseTaskArguments(raw); err == nil || got != (TaskArguments{}) {
			t.Errorf("accepted invalid arguments %s", fields)
		}
		if _, err := ParseHostedTask(raw, false); err == nil {
			t.Errorf("accepted invalid hosted arguments %s", fields)
		}
	}
	for _, value := range []string{"false", "true"} {
		raw := []byte(`{"prompt":"inspect","task_id":"old","worktree":` + value + `}`)
		if got, err := ParseTaskArguments(raw); err != WorktreeBindingMismatch || got != (TaskArguments{}) {
			t.Errorf("resume accepted a worktree choice or lost its binding error: %v", err)
		}
		if _, err := ParseHostedTask(raw, false); err != WorktreeBindingMismatch {
			t.Errorf("hosted resume lost its worktree binding error: %v", err)
		}
	}
}

func TestHostedTaskDispatchOwnsOneParentHandoff(t *testing.T) {
	for _, raw := range []string{`{"prompt":"inspect"}`, `{"prompt":"inspect","independent":false}`,
		`{"prompt":"inspect","task_id":"existing","independent":true}`} {
		work, err := ParseHostedTask([]byte(raw), false)
		if err != nil || work.IndependentNew() {
			t.Fatalf("invalid independent dispatch for %s: %v", raw, err)
		}
	}
	if (TaskWork{Independent: true, Workflow: &WorkflowAction{Action: "state"}}).IndependentNew() {
		t.Fatal("workflow joined ordinary tasks")
	}
	restore := errors.New("failed to resume")
	batch := []TaskWork{{Prompt: "a", Independent: true}, {Prompt: "b", Independent: true}}
	for _, tc := range []struct {
		n         int
		err, want error
	}{{1, nil, InvalidSelection}, {3, nil, InvalidSelection}, {2, restore, restore}, {2, nil, nil}} {
		calls := 0
		var host MCPTaskHost = TaskHooks{Dispatch: func(_ context.Context, work []TaskWork) ([]TaskResult, error) {
			calls++
			if len(work) != 2 || work[0].Prompt != "a" || work[1].Prompt != "b" {
				t.Fatal("dispatch changed input positions")
			}
			return make([]TaskResult, tc.n), tc.err
		}}
		got, err := host.DispatchTasks(t.Context(), batch)
		if calls != 1 || err != tc.want || err != nil && got != nil || err == nil && len(got) != 2 {
			t.Fatal("unexpected handoff", calls, got, err)
		}
	}
}

func TestListModelsArguments(t *testing.T) {
	for raw, want := range map[string]ListModelsArguments{
		`{}`: {Kind: RoleGeneral},
		`{"kind":"explore","offset":32,"worktree":true}`: {Kind: RoleExplore, Offset: 32, Worktree: true},
	} {
		if got, err := ParseListModelsArguments([]byte(raw)); err != nil || got != want {
			t.Fatalf("list_models(%s) = %+v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{"kind":""}`, `{"worktree":null}`, `{"offset":-1}`, `{"offset":0.5}`,
		`{"offset":1,"\u006fffset":0}`, `{"model":"test/x"}`, `{"driver":"native"}`} {
		if _, err := ParseListModelsArguments([]byte(raw)); err != InvalidSelection {
			t.Errorf("list_models(%s) = %v", raw, err)
		}
	}
}

func TestTaskProfileRefSchema(t *testing.T) {
	var schema struct {
		Type                 string
		Required             []string
		AdditionalProperties *bool
		Properties           map[string]struct {
			Type, Pattern        string
			MinLength, MaxLength int
			Enum                 []Scope
		}
	}
	if err := json.Unmarshal([]byte(TaskProfileRefSchema), &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(p) != 3 ||
		!slices.Equal(schema.Required, []string{"scope", "profile_id", "revision"}) ||
		p["scope"].Type != "string" || !slices.Equal(p["scope"].Enum, []Scope{GlobalScope, WorkspaceScope, ProjectScope}) ||
		p["profile_id"].Type != "string" || p["profile_id"].Pattern != "" ||
		p["profile_id"].MinLength != 1 || p["profile_id"].MaxLength != 64 ||
		p["revision"].Type != "string" || p["revision"].Pattern != profileRevision.String() {
		t.Fatalf("task profile_ref schema disagrees with ProfileRef: %+v", schema)
	}
}
