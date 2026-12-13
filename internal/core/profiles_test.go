package core

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openProfileClient(t *testing.T, config string) (*Core, *coreclient.Client) {
	t.Helper()
	l := newTestListener()
	c := startTestCore(t, config, l, nil, memoryFactory)
	server, peer := net.Pipe()
	l.incoming <- server
	client, err := coreclient.Open(t.Context(), peer, coreclient.Handshake{
		MinMinor: 7, MaxMinor: 7, Capabilities: []string{localipc.AgentProfilesRead, localipc.AgentProfilesManage},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return c, client
}

func profileCreate(dir string, scope driver.Scope, id string) localipc.ProfileSaveParams {
	return localipc.ProfileSaveParams{
		Workspace: dir, Scope: scope, ProfileID: id, ExpectedRevision: localipc.ProfileAbsent,
		Profile: agentprofile.ProfileV1{
			SchemaVersion: 1, ProfileID: id, DisplayName: id, State: agentprofile.Active,
			Kind: agentprofile.Planet, Role: "reviewer", InitialPrompt: string(scope) + "\r\n审查",
			Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot}, Mode: driver.Plan,
			PermissionCeiling: []string{}, Worktree: agentprofile.Inherit,
		},
	}
}

func saveProfile(t *testing.T, client *coreclient.Client, p localipc.ProfileSaveParams) localipc.ProfileWriteReceipt {
	t.Helper()
	ref, err := p.Profile.Ref(p.Scope)
	if err != nil {
		t.Fatal(err)
	}
	want := localipc.ProfileWriteReceipt{Scope: p.Scope, ProfileID: p.ProfileID, Revision: ref.Revision, State: p.Profile.State}
	result, next, err := client.ProfileSave(t.Context(), p)
	if err != nil || next != client || result.ProfileWrite != want {
		t.Fatalf("save %s/%s: %+v, %v", p.Scope, p.ProfileID, result, err)
	}
	return result.ProfileWrite
}

func TestProfileLayersAndPages(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	c, client := openProfileClient(t, config)
	ctx := t.Context()
	const id = "review"
	g := saveProfile(t, client, profileCreate("", driver.GlobalScope, id))
	w := saveProfile(t, client, profileCreate(dir+string(filepath.Separator)+".", driver.WorkspaceScope, id))
	p := saveProfile(t, client, profileCreate(dir, driver.ProjectScope, id))
	_, _, identity, err := resolveWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config, "workspaces", workspaceKey(identity), "profiles", "profile-review.json")); err != nil {
		t.Fatal(err)
	}
	get := func(workspace string, scope driver.Scope, want localipc.ProfileWriteReceipt) {
		t.Helper()
		got, err := client.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: workspace, Scope: scope, ProfileID: id})
		if err != nil || got.Scope != want.Scope || got.Revision != want.Revision || got.Profile.State != want.State ||
			got.Profile.InitialPrompt != string(want.Scope)+"\n审查" {
			t.Fatalf("get %q, want %s: %s/%s, %v", scope, want.Scope, got.Scope, got.Revision, err)
		}
	}
	get("", driver.GlobalScope, g)
	get(dir, driver.WorkspaceScope, w)
	get(dir, "", p)
	get(t.TempDir(), "", g)
	saveProfile(t, client, profileCreate(dir, driver.WorkspaceScope, "zulu"))
	saveProfile(t, client, profileCreate(dir, driver.ProjectScope, "alpha"))
	q := localipc.ProfilesListParams{Workspace: dir, Limit: 2}
	page, err := client.ProfilesList(ctx, q)
	if err != nil || len(page.Profiles) != 2 || page.Profiles[0].ProfileID != "alpha" || !page.Truncated || page.NextAfterID != id {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	if row := page.Profiles[1]; row.Scope != p.Scope || row.Revision != p.Revision ||
		!slices.Equal(row.Shadows, []driver.Scope{g.Scope, w.Scope}) {
		t.Fatalf("effective row: %+v", row)
	}
	q.AfterID = page.NextAfterID
	page, err = client.ProfilesList(ctx, q)
	if err != nil || len(page.Profiles) != 1 || page.Profiles[0].ProfileID != "zulu" || page.Truncated || page.NextAfterID != "" {
		t.Fatalf("last page: %+v, %v", page, err)
	}
	page, err = client.ProfilesList(ctx, localipc.ProfilesListParams{Workspace: dir, Scope: g.Scope})
	if err != nil || len(page.Profiles) != 1 || page.Profiles[0].ShadowedBy != p.Scope || page.Profiles[0].Revision != g.Revision {
		t.Fatalf("hidden row: %+v, %v", page, err)
	}
	archived, _, err := client.ProfileArchive(ctx, localipc.ProfileArchiveParams{
		Workspace: dir, Scope: p.Scope, ProfileID: id, ExpectedRevision: p.Revision,
	})
	if err != nil || archived.ProfileWrite.State != agentprofile.Archived || archived.ProfileWrite.Revision == p.Revision {
		t.Fatalf("archive: %+v, %v", archived, err)
	}
	get(dir, p.Scope, archived.ProfileWrite)
	get(dir, "", w)
	deleted, _, err := client.ProfileDelete(ctx, localipc.ProfileDeleteParams{
		Workspace: dir, Scope: w.Scope, ProfileID: id, ExpectedRevision: w.Revision,
	})
	if err != nil || deleted.ProfileWrite != (localipc.ProfileWriteReceipt{Scope: w.Scope, ProfileID: id, Revision: localipc.ProfileAbsent}) {
		t.Fatalf("delete: %+v, %v", deleted, err)
	}
	get(dir, "", g)
	_, err = client.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: dir, Scope: w.Scope, ProfileID: id})
	requireIndexError(t, err, "not_found")
	if c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatal("profile management opened the runtime")
	}
}

func TestProfileSavedInstanceOnly(t *testing.T) {
	dir := t.TempDir()
	writeCoreConfig(t, dir, "https://example.invalid")
	c, client := openProfileClient(t, dir)
	p := profileCreate("", driver.GlobalScope, "manual")
	p.Profile.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/vendor/hand-entered"}
	p.ExpectedRevision = saveProfile(t, client, p).Revision
	if c.snapshot != nil || c.runtimeRevision != "" || len(c.workspaces) != 0 {
		t.Fatal("save pinned the configuration")
	}
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	revision := c.runtimeRevision
	writeSelectionConfig(t, dir, `{"model":"fresh/main","provider":{
		"fresh":{"options":{"baseURL":"https://example.invalid","apiKey":"{file:missing-key}"}},
		"test":{"driver":"codex","executable":"codex"}}}`)
	// The old snapshot still binds test to Native. Its saved driver has changed.
	for _, model := range []string{"test/vendor/hand-entered", "missing/vendor/model"} {
		p.Profile.Binding.Model = model
		_, _, err = client.ProfileSave(t.Context(), p)
		requireIndexError(t, err, "binding_mismatch")
	}
	for _, binding := range []agentprofile.Binding{
		{Driver: "codex", Model: "test/vendor/manual"},
		{Driver: driver.NativeID, Model: "fresh/vendor/manual"},
	} {
		p.Profile.Binding = binding
		p.ExpectedRevision = saveProfile(t, client, p).Revision
		got, err := client.ProfileGet(t.Context(), localipc.ProfileGetParams{Scope: p.Scope, ProfileID: p.ProfileID})
		if err != nil || got.Profile.Binding != binding {
			t.Fatalf("manual binding: %+v, %v", got.Profile.Binding, err)
		}
	}
	if c.snapshot != snapshot || c.runtimeRevision != revision || snapshot.Main != "test/model" || len(c.workspaces) != 0 {
		t.Fatal("editing templates changed the running configuration")
	}
}

func TestProfileProjectRejections(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	_, client := openProfileClient(t, config)
	ctx := t.Context()
	const path = ".starscode/profiles/profile-review.json"
	saveProfile(t, client, profileCreate("", driver.GlobalScope, "review"))
	p := profileCreate(dir, driver.ProjectScope, "review")
	for _, tc := range []struct {
		change func(*agentprofile.ProfileV1)
		code   string
	}{
		{func(v *agentprofile.ProfileV1) { v.Mode = driver.Agent }, "permission_escalation"},
		{func(v *agentprofile.ProfileV1) { v.Worktree = agentprofile.Isolated }, "binding_mismatch"},
		{func(v *agentprofile.ProfileV1) { v.InitialPrompt = "Authorization: Bearer SENSITIVE" }, "profile_invalid"},
	} {
		bad := p
		tc.change(&bad.Profile)
		_, _, err := client.ProfileSave(ctx, bad)
		requireIndexError(t, err, tc.code)
		if _, err := os.Stat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected save published a template: %v", err)
		}
	}
	p.Workspace = config
	_, _, err := client.ProfileSave(ctx, p)
	requireIndexError(t, err, "profile_unsafe")
	_, err = client.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: "relative", Scope: driver.GlobalScope, ProfileID: p.ProfileID})
	requireIndexError(t, err, "invalid_workspace")

	// A checked-in declaration can bypass save. Both views must fail closed.
	p.Profile.Mode = driver.Agent
	raw, err := p.Profile.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ body, code string }{
		{string(raw), "permission_escalation"},
		{`{"scope":"global",` + string(raw[1:]), "profile_invalid"},
		{`{"apiKey":"SENSITIVE"}`, "profile_invalid"},
	} {
		writeCoreRule(t, dir, path, tc.body)
		for _, scope := range []driver.Scope{"", driver.ProjectScope} {
			_, err := client.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: dir, Scope: scope, ProfileID: p.ProfileID})
			requireIndexError(t, err, tc.code)
		}
		_, err := client.ProfilesList(ctx, localipc.ProfilesListParams{Workspace: dir})
		requireIndexError(t, err, tc.code)
	}
}

func TestProfileCancellationAndClose(t *testing.T) {
	config := t.TempDir()
	c := startTestCore(t, config, newTestListener(), nil, memoryFactory)
	p := profileCreate("", driver.GlobalScope, "review")
	check := func(ctx context.Context, want error) {
		t.Helper()
		_, list := c.ProfilesList(ctx, localipc.ProfilesListParams{Scope: p.Scope})
		_, get := c.ProfileGet(ctx, localipc.ProfileGetParams{Scope: p.Scope, ProfileID: p.ProfileID})
		_, save := c.ProfileSave(ctx, p)
		if list != want || get != want || save != want {
			t.Fatalf("list/get/save: %v %v %v, want %v", list, get, save, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check(ctx, context.Canceled)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	check(t.Context(), errClosing)
	if _, err := os.Stat(filepath.Join(config, "profiles")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled or closed call created storage: %v", err)
	}
}
