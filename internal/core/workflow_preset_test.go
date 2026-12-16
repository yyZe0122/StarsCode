package core

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPresetProfileLifecycle(t *testing.T) {
	ctx, config, dir := t.Context(), t.TempDir(), t.TempDir()
	first, client := openProfileClient(t, config)
	p := profileCreate(dir, driver.GlobalScope, "review")
	p.Profile.WorkflowPreset = "quick"
	p.ExpectedRevision = saveProfile(t, client, p).Revision
	p.Profile.DisplayName = "Renamed"
	p.ExpectedRevision = saveProfile(t, client, p).Revision
	p.Profile.WorkflowPreset = ""
	_, _, err := client.ProfileSave(ctx, p)
	requireIndexError(t, err, "profile_invalid")
	archived, _, err := client.ProfileArchive(ctx, localipc.ProfileArchiveParams{
		Workspace: dir, Scope: p.Scope, ProfileID: p.ProfileID, ExpectedRevision: p.ExpectedRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	_, next := openProfileClient(t, config)
	got, err := next.ProfileGet(ctx, localipc.ProfileGetParams{Scope: p.Scope, ProfileID: p.ProfileID})
	if err != nil || got.Revision != archived.ProfileWrite.Revision || got.Profile.WorkflowPreset != "quick" ||
		got.Profile.DisplayName != "Renamed" || got.Profile.State != workflow.Archived {
		t.Fatal("archived role lost its origin after restart", err)
	}
	p.Profile, p.ExpectedRevision = got.Profile, got.Revision
	p.Profile.State = workflow.Active
	restored := saveProfile(t, next, p)
	// A project cannot use a declared origin to widen a host role.
	project := profileCreate(dir, driver.ProjectScope, p.ProfileID)
	project.Profile.WorkflowPreset = "delivery"
	project.Profile.Mode = driver.Agent
	_, _, err = next.ProfileSave(ctx, project)
	requireIndexError(t, err, "permission_escalation")
	project = profileCreate(dir, driver.ProjectScope, p.ProfileID)
	project.ExpectedRevision = saveProfile(t, next, project).Revision
	project.Profile.WorkflowPreset = "review"
	_, _, err = next.ProfileSave(ctx, project)
	requireIndexError(t, err, "profile_invalid")
	for scope, want := range map[driver.Scope]string{"": "", p.Scope: "quick"} {
		page, err := next.ProfilesList(ctx, localipc.ProfilesListParams{Workspace: dir, Scope: scope})
		if err != nil || len(page.Profiles) != 1 || page.Profiles[0].WorkflowPreset != want ||
			scope == p.Scope && page.Profiles[0].Revision != restored.Revision {
			t.Fatalf("wrong origin for %q: %+v %v", scope, page, err)
		}
	}
}

func TestWorkflowPresetGraphLifecycle(t *testing.T) {
	config := t.TempDir()
	l := newTestListener()
	startTestCore(t, config, l, nil, memoryFactory)
	peer := versionedPeer(t, l, 7, localipc.WorkflowsRead, localipc.WorkflowsManage)
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, "lead"), treeProfileTemplate(workflow.Planet, "work"))
	save.Workflow.WorkflowPreset = "docs"
	write := func(id string) string {
		t.Helper()
		got := resultWire[localipc.WorkflowWriteResult](t, callWire(t, peer, id, localipc.WorkflowSave, save), id)
		ref, err := save.Workflow.Ref(save.Scope)
		if err != nil || ref.Revision != got.WorkflowWrite.Revision {
			t.Fatal("wrong workflow revision", err)
		}
		return ref.Revision
	}
	save.ExpectedRevision = write("create")
	save.Workflow.DisplayName = "Renamed"
	save.ExpectedRevision = write("edit")
	save.Workflow.WorkflowPreset = "fix"
	sessionWireError(t, peer, "replace", localipc.WorkflowSave, save, "workflow_invalid")
	a := localipc.WorkflowArchiveParams{Scope: save.Scope, WorkflowID: save.WorkflowID, ExpectedRevision: save.ExpectedRevision}
	archived := resultWire[localipc.WorkflowWriteResult](t, callWire(t, peer, "archive", localipc.WorkflowArchive, a), "archive")
	q := localipc.WorkflowGetParams{Scope: save.Scope, WorkflowID: save.WorkflowID}
	got := resultWire[localipc.WorkflowGetResult](t, callWire(t, peer, "get", localipc.WorkflowGet, q), "get")
	if got.Revision != archived.WorkflowWrite.Revision || got.Workflow.WorkflowPreset != "docs" ||
		got.Workflow.State != workflow.Archived || got.Workflow.DisplayName != "Renamed" {
		t.Fatal("archived graph lost its origin")
	}
	save.ExpectedRevision, save.Workflow = got.Revision, got.Workflow
	save.Workflow.State = workflow.Active
	if write("restore") != a.ExpectedRevision {
		t.Fatal("restoring the same graph changed its revision")
	}
}
