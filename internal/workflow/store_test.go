package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

func workflowFixture(t *testing.T, config, workspace string) (Store, agentprofile.Store, WorkflowV1) {
	t.Helper()
	key := strings.Repeat("a", 64)
	checks := agentprofile.Checks{Withhold: func(text string) bool { return strings.Contains(text, "synthetic") }}
	s, err := NewStore(config, workspace, key, true, checks)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := agentprofile.NewStore(config, workspace, key, true, checks)
	if err != nil {
		t.Fatal(err)
	}
	w := WorkflowV1{
		SchemaVersion: 1, WorkflowID: "draft", DisplayName: "Draft", State: Active,
		Nodes:       []Node{{NodeID: "lead", Kind: Star}, {NodeID: "write", Kind: Planet}},
		Edges:       []Edge{{EdgeID: "assign", Kind: Delegate, From: "lead", To: "write"}},
		TerminalIDs: []string{"write"}, Limits: Limits{MaxTotalAttempts: 8},
	}
	for i, n := range w.Nodes {
		p := agentprofile.ProfileV1{
			SchemaVersion: 1, ProfileID: n.NodeID, DisplayName: n.NodeID, State: Active, Kind: n.Kind,
			Role: n.NodeID, Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot},
			Mode: driver.Plan, PermissionCeiling: []string{}, Worktree: agentprofile.Inherit,
		}
		r, err := profiles.Save(driver.GlobalScope, p.ProfileID, Absent, p)
		if err != nil {
			t.Fatal(err)
		}
		w.Nodes[i].ProfileRef = &driver.ProfileRef{Scope: r.Scope, ProfileID: r.ProfileID, Revision: r.Revision}
	}
	return s, profiles, w
}

func TestWorkflowStoreProfileScopes(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	s, profiles, w := workflowFixture(t, config, work)
	n := w.Nodes[1]
	p, err := s.ResolveNode(n)
	if err != nil {
		t.Fatal(err)
	}
	// Even identical content at a higher scope requires a different pin.
	r, err := profiles.Save(driver.WorkspaceScope, p.ProfileID, Absent, p)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Save(driver.GlobalScope, w.WorkflowID, Absent, w)
	if err != nil {
		t.Fatal(err)
	}
	var diagnostic *ValidationError
	if _, err := s.Save(driver.WorkspaceScope, w.WorkflowID, Absent, w); !errors.As(err, &diagnostic) ||
		diagnostic.NodeID != n.NodeID || diagnostic.Reason != "profile_conflict" {
		t.Fatalf("shadowed profile accepted: %v", err)
	}
	if _, err := s.Resolve(Ref{g.Scope, g.WorkflowID, g.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveNode(n); !errors.Is(err, driver.ProfileConflict) {
		t.Fatalf("execution used hidden profile: %v", err)
	}
	w.Nodes[1].ProfileRef = &driver.ProfileRef{Scope: r.Scope, ProfileID: p.ProfileID, Revision: r.Revision}
	if _, err := s.Save(g.Scope, g.WorkflowID, g.Revision, w); !errors.Is(err, ErrInvalid) {
		t.Fatalf("upward reference accepted: %v", err)
	}
	ws, err := s.Save(driver.WorkspaceScope, w.WorkflowID, Absent, w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Archive(r.Scope, r.ProfileID, r.Revision); err != nil {
		t.Fatal(err)
	}
	got, row, err := s.Get(ws.Scope, w.WorkflowID)
	if err != nil || row.Diagnostic == nil || row.Diagnostic.NodeID != n.NodeID || *got.Nodes[1].ProfileRef != *w.Nodes[1].ProfileRef {
		t.Fatalf("lost repair data: %+v, %v", row, err)
	}
	if _, err := s.ResolveNode(got.Nodes[1]); !errors.Is(err, driver.ProfileConflict) {
		t.Fatalf("silently rebound: %v", err)
	}
	a, err := s.Archive(ws.Scope, w.WorkflowID, ws.Revision)
	if err != nil || a.State != Archived || a.Revision == ws.Revision {
		t.Fatal(a, err)
	}
	if _, err := s.Resolve(Ref{ws.Scope, ws.WorkflowID, ws.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("silently reselected: %v", err)
	}
	rows, more, err := s.List(t.Context(), "", "", 1)
	if err != nil || more || len(rows) != 1 || rows[0].Scope != g.Scope || rows[0].Diagnostic != nil {
		t.Fatal(rows, more, err)
	}
	if removed, err := s.Delete(ws.Scope, w.WorkflowID, a.Revision); err != nil || removed.Revision != Absent || removed.State != "" {
		t.Fatal(removed, err)
	}
}

func TestWorkflowStoreProjectEdit(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	s, _, w := workflowFixture(t, config, work)
	const project = driver.ProjectScope
	id := w.WorkflowID
	for _, layer := range []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, project} {
		if _, err := s.Save(layer, id, Absent, w); err != nil {
			t.Fatal(err)
		}
		w.Limits.MaxTotalAttempts -= 2
	}
	_, row, err := s.Get("", id)
	if err != nil || row.Scope != project || !slices.Equal(row.Shadows, []driver.Scope{driver.GlobalScope, driver.WorkspaceScope}) {
		t.Fatal(row, err)
	}
	w.Limits.MaxTotalAttempts = 7 // Fits global, exceeds the nearer workspace host.
	if _, err := s.Save(project, id, row.Revision, w); !errors.Is(err, ErrInvalid) {
		t.Fatalf("raised budget: %v", err)
	}
	path := filepath.Join(work, ".starscode", "workflows", "workflow-draft.json")
	external, err := w.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, external, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(project, id, row.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("lost external edit: %v", err)
	}
	_, bad, err := s.Get(project, id)
	if err != nil || bad.Diagnostic == nil || bad.Diagnostic.Field != "limits" {
		t.Fatal(bad, err)
	}
	if _, err := s.Resolve(Ref{project, id, bad.Revision}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("used invalid project override: %v", err)
	}
	w.Limits.MaxTotalAttempts = 3
	fixed, err := s.Save(project, id, bad.Revision, w)
	if err != nil {
		t.Fatal(err)
	}
	edgeID := w.Edges[0].EdgeID
	w.Edges[0].EdgeID = "../path"
	if _, err := s.Save(project, id, fixed.Revision, w); err != ErrInvalid {
		t.Fatalf("unsafe project edge ID reached graph validation: %v", err)
	}
	w.Edges[0].EdgeID = edgeID
	for _, name := range []string{"synthetic", "{env:SECRET}", "/home/private", "tool --option"} {
		w.DisplayName = name
		if _, err := s.Save(project, id, fixed.Revision, w); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), name) {
			t.Fatalf("unsafe name accepted or disclosed: %v", err)
		}
	}
	if _, err := s.Resolve(Ref{project, id, fixed.Revision}); err != nil {
		t.Fatal(err)
	}
	w.DisplayName = "synthetic"
	raw, err := w.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("", id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe project data was exposed or ignored: %v", err)
	}
	if _, host, err := s.Get(driver.WorkspaceScope, id); err != nil || host.Diagnostic == nil || host.ShadowedBy != "" {
		t.Fatalf("inaccessible repair target: %+v, %v", host, err)
	}
}

func TestWorkflowStoreReadOnly(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	checks := agentprofile.Checks{Withhold: func(string) bool { return false }}
	s, err := NewStore(config, work, strings.Repeat("a", 64), false, checks)
	if err != nil {
		t.Fatal(err)
	}
	if rows, more, err := s.List(t.Context(), "", "", 1); len(rows) != 0 || more || err != nil {
		t.Fatal(rows, more, err)
	}
	if _, err := s.Save(driver.ProjectScope, "draft", Absent, WorkflowV1{WorkflowID: "draft"}); !errors.Is(err, templatestore.ErrReadOnly) {
		t.Fatal(err)
	}
	for _, dir := range []string{config, work} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatal(entries, err)
		}
	}
}
