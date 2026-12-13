package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func frozenGraph(t *testing.T) (Ref, WorkflowV1, map[driver.ProfileRef]agentprofile.ProfileV1) {
	t.Helper()
	w := exampleGraph(t)
	profiles := make(map[driver.ProfileRef]agentprofile.ProfileV1)
	for i, n := range w.Nodes {
		if n.Kind == HumanGate {
			continue
		}
		// Draft and publish share a profile but have different ports.
		p := agentprofile.ProfileV1{
			SchemaVersion: 1, ProfileID: string(n.Kind), DisplayName: "Agent", State: Active, Kind: n.Kind,
			Role: "writer", InitialPrompt: "original\r\n", Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot},
			Mode: driver.Agent, PermissionCeiling: []string{"task"}, Worktree: agentprofile.Inherit,
		}
		key, err := p.Ref(driver.GlobalScope)
		if err != nil {
			t.Fatal(err)
		}
		w.Nodes[i].ProfileRef, profiles[key] = &key, p
	}
	ref, err := w.Ref(driver.WorkspaceScope)
	if err != nil {
		t.Fatal(err)
	}
	return ref, w, profiles
}

func TestFrozenWorkflowReopen(t *testing.T) {
	ref, w, profiles := frozenGraph(t)
	root := t.TempDir()
	store := NewPersistentFrozenStore(root)
	slices.Reverse(w.Nodes)
	digest, err := store.Freeze(ref, w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "platform", "v2", "workflow-snapshots", digest+".json")
	raw, err := os.ReadFile(path)
	var snapshot frozenWorkflow
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest || json.Unmarshal(raw, &snapshot) != nil ||
		len(snapshot.Profiles) != 2 || snapshot.Profiles[0].Ref.ProfileID != "planet" {
		t.Fatalf("expected one canonical graph with two sorted profiles: %v", err)
	}
	reopened := NewPersistentFrozenStore(root)
	graph, copies, err := reopened.Read(ref, digest)
	if err != nil || copies[*graph.Nodes[2].ProfileRef].InitialPrompt != "original\n" {
		t.Fatalf("missing unexecuted planet: %v", err)
	}
	if next, err := reopened.Freeze(ref, graph, copies); err != nil || next != digest {
		t.Fatalf("changed canonical digest: %v", err)
	}
	other := ref
	other.Scope = driver.ProjectScope
	if _, _, err := reopened.Read(other, digest); err == nil {
		t.Fatal("accepted another scope")
	}
	bad := append(raw, '\n')
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.Read(ref, digest); err == nil {
		t.Fatal("accepted modified bytes")
	}
	if _, err := store.Freeze(ref, w, profiles); err == nil {
		t.Fatal("replaced a damaged snapshot")
	}
	changed := fmt.Sprintf("%x", sha256.Sum256(bad))
	if err := os.Rename(path, filepath.Join(filepath.Dir(path), changed+".json")); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{digest, changed} {
		if _, _, err := reopened.Read(ref, key); err == nil {
			t.Fatal("accepted a missing or noncanonical snapshot")
		}
	}
}

func TestFrozenWorkflowRejectBeforePublish(t *testing.T) {
	ref, w, profiles := frozenGraph(t)
	root := t.TempDir()
	store := NewPersistentFrozenStore(root)
	reject := func(r Ref, graph WorkflowV1, want error) {
		t.Helper()
		if digest, err := store.Freeze(r, graph, profiles); digest != "" || !errors.Is(err, want) {
			t.Fatalf("got %q, %v, want %v", digest, err, want)
		}
	}
	invalid := w
	invalid.Edges = w.Edges[1:]
	reject(ref, invalid, ErrInvalid)
	archived := w
	archived.State = Archived
	inactive, _ := archived.Ref(ref.Scope)
	reject(inactive, archived, ErrConflict)
	reject(inactive, w, ErrConflict)
	key := *w.Nodes[2].ProfileRef
	p := profiles[key]
	delete(profiles, key)
	reject(ref, w, driver.ProfileConflict)
	wrongScope := key
	wrongScope.Scope = driver.ProjectScope
	profiles[wrongScope] = p
	reject(ref, w, driver.ProfileConflict)
	profiles[key] = p
	reject(ref, w, driver.ProfileConflict)
	delete(profiles, wrongScope)
	p.InitialPrompt = "edited"
	profiles[key] = p
	reject(ref, w, driver.ProfileConflict)
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("invalid input created storage: %v, %v", entries, err)
	}
}

func TestFrozenWorkflowMemoryIsolation(t *testing.T) {
	ref, w, profiles := frozenGraph(t)
	root := t.TempDir()
	t.Setenv("STARSCODE_HOME", root)
	t.Chdir(root)
	store := NewMemoryFrozenStore()
	digest, err := store.Freeze(ref, w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	key := *w.Nodes[2].ProfileRef
	w.Nodes[2].ProfileRef.Scope = driver.ProjectScope
	profiles[key].PermissionCeiling[0] = "mcp"
	for range 2 {
		got, copies, err := store.Read(ref, digest)
		if err != nil || *got.Nodes[2].ProfileRef != key || copies[key].Permissions() != driver.Task {
			t.Fatalf("mutable snapshot: %v", err)
		}
		got.Nodes[2].ProfileRef.Scope = driver.WorkspaceScope
		copies[key].PermissionCeiling[0] = "shell"
	}
	if _, _, err := NewMemoryFrozenStore().Read(ref, digest); err == nil {
		t.Fatal("another Core reached the snapshot")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("memory mode touched disk: %v, %v", entries, err)
	}
}
