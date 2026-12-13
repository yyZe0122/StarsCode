package agentprofile

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const frozenJSON = `{"schema_version":1,"profile_id":"review","display_name":"Review","state":"active","kind":"planet","role":"reviewer","initial_prompt":"审查\n🌟","binding":{"slot":"default"},"mode":"agent","permission_ceiling":["file_write","task"],"worktree":"inherit","input_modalities":["text"],"output_modalities":["text"]}`

func frozenFixture() (ProfileV1, driver.ProfileRef) {
	p := ProfileV1{
		SchemaVersion: 1, ProfileID: "review", DisplayName: "Review", State: Active,
		Kind: Planet, Role: "reviewer", InitialPrompt: "审查\r\n🌟", Binding: Binding{Slot: DefaultSlot},
		Mode: driver.Agent, PermissionCeiling: []string{"task", "file_write"}, Worktree: Inherit,
	}
	return p, driver.ProfileRef{
		Scope: driver.GlobalScope, ProfileID: "review", Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(frozenJSON))),
	}
}

func TestFrozenProfileReopenAndReuse(t *testing.T) {
	root := t.TempDir()
	p, ref := frozenFixture()
	store := NewPersistentFrozenStore(root)
	if err := store.Freeze(ref, p); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "platform", "v2", "profile-snapshots")
	path := filepath.Join(dir, ref.Revision+".json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	other := ref
	other.Scope = driver.ProjectScope
	if err := store.Freeze(other, p); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("expected a single revision: %v, %v", entries, err)
	}
	p.InitialPrompt = "replacement"
	next, err := p.Ref(ref.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Freeze(next, p); err != nil {
		t.Fatal(err)
	}
	reopened := NewPersistentFrozenStore(root)
	if got, err := reopened.Read(other); err != nil || got.InitialPrompt != "审查\n🌟" {
		t.Fatalf("original template unavailable: %v", err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("replaced original file: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != frozenJSON {
		t.Fatalf("unexpected canonical bytes: %v", err)
	}
	other.ProfileID = "other"
	if _, err := reopened.Read(other); err != errFrozenProfile {
		t.Fatalf("crossed an ID binding: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Read(ref); err != errFrozenProfile {
		t.Fatalf("read missing revision: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("recreated missing revision: %v", err)
	}
}

func TestFrozenProfileRejectBeforeCreation(t *testing.T) {
	root := t.TempDir()
	store := NewPersistentFrozenStore(root)
	p, ref := frozenFixture()
	if _, err := store.Read(ref); err != errFrozenProfile {
		t.Fatalf("missing directory: %v", err)
	}
	for _, change := range []func(*driver.ProfileRef){
		func(r *driver.ProfileRef) { r.Scope = "unknown" },
		func(r *driver.ProfileRef) { r.ProfileID = "other" },
		func(r *driver.ProfileRef) { r.Revision = "../outside" },
		func(r *driver.ProfileRef) { r.Revision = strings.ToUpper(r.Revision) },
		func(r *driver.ProfileRef) { r.Revision = strings.Repeat("0", 64) },
	} {
		bad := ref
		change(&bad)
		if err := store.Freeze(bad, p); err != driver.InvalidSelection {
			t.Fatalf("bad reference: %v", err)
		}
		if _, err := store.Read(bad); err == nil {
			t.Fatal("read an invalid or missing revision")
		}
	}
	p.State = Archived
	archived, err := p.Ref(ref.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Freeze(archived, p); err != driver.InvalidSelection {
		t.Fatalf("archived profile: %v", err)
	}
	p.State, p.SchemaVersion = Active, 2
	if err := store.Freeze(ref, p); err != driver.InvalidSelection {
		t.Fatalf("invalid template: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("created storage before a valid freeze: %v, %v", entries, err)
	}
}

func TestFrozenProfileDamaged(t *testing.T) {
	for name, bad := range map[string]string{
		"extra newline": frozenJSON + "\n",
		"truncated":     frozenJSON[:len(frozenJSON)-1],
		"archived":      strings.Replace(frozenJSON, "active", "archived", 1),
		"oversized":     frozenJSON + strings.Repeat(" ", MaxProfileBytes),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p, ref := frozenFixture()
			store := NewPersistentFrozenStore(root)
			if err := store.Freeze(ref, p); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "platform", "v2", "profile-snapshots")
			path := filepath.Join(dir, ref.Revision+".json")
			if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Read(ref); err != errFrozenProfile {
				t.Fatalf("accepted modified bytes: %v", err)
			}
			if err := store.Freeze(ref, p); err == nil || strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "审查") {
				t.Fatalf("unsafe reuse result: %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != bad {
				t.Fatalf("rewrote damaged snapshot: %v", err)
			}
			// Even a matching digest must not authorize a noncanonical or inactive profile.
			ref.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(bad)))
			if err := os.Rename(path, filepath.Join(dir, ref.Revision+".json")); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Read(ref); err != errFrozenProfile {
				t.Fatalf("accepted invalid snapshot under its own digest: %v", err)
			}
		})
	}
}

func TestFrozenProfileMemoryIsolation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("STARSCODE_HOME", root)
	t.Chdir(root)
	store := NewMemoryFrozenStore()
	p, ref := frozenFixture()
	p.InputModalities, p.OutputModalities = []string{Text}, []string{Text}
	if err := store.Freeze(ref, p); err != nil {
		t.Fatal(err)
	}
	p.PermissionCeiling[0], p.InputModalities[0], p.OutputModalities[0] = "mcp", Image, Video
	ref.Scope = driver.WorkspaceScope
	for range 2 {
		got, err := store.Read(ref)
		if err != nil || got.Permissions() != driver.Task|driver.FileWrite || got.CheckModalities() != nil {
			t.Fatalf("mutable snapshot: %v", err)
		}
		got.PermissionCeiling[0], got.InputModalities[0], got.OutputModalities[0] = "shell", Video, Image
	}
	if _, err := NewMemoryFrozenStore().Read(ref); err != errFrozenProfile {
		t.Fatalf("another Core reached the snapshot: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("memory mode touched disk: %v, %v", entries, err)
	}
}
