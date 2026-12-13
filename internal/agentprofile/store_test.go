package agentprofile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

func openProfiles(t *testing.T, config, workspace string, writable bool, checks Checks) Store {
	t.Helper()
	var key string
	if workspace != "" {
		key = strings.Repeat("a", 64)
	}
	s, err := NewStore(config, workspace, key, writable, checks)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testChecks() Checks {
	return Checks{Withhold: func(text string) bool { return strings.Contains(text, "synthetic") }}
}

func fixture(t *testing.T) ProfileV1 {
	t.Helper()
	p, err := Decode([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func createProfile(t *testing.T, s Store, scope driver.Scope, p ProfileV1) driver.ProfileRef {
	t.Helper()
	ref, err := p.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Save(scope, p.ProfileID, Absent, p)
	if err != nil || r != (Receipt{Scope: scope, ProfileID: p.ProfileID, Revision: ref.Revision, State: p.State}) {
		t.Fatalf("create %s: %+v, %v", scope, r, err)
	}
	return ref
}

func writeProject(t *testing.T, workspace, id string, raw []byte) {
	t.Helper()
	dir := filepath.Join(workspace, ".starscode", "profiles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile-"+id+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStoreLayersAndPinnedReferences(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	global := openProfiles(t, config, "", true, Checks{})
	s := openProfiles(t, config, work, true, testChecks())
	p := fixture(t)
	id := p.ProfileID
	p.InitialPrompt = "global"
	g := createProfile(t, global, driver.GlobalScope, p)
	p.InitialPrompt = "workspace"
	w := createProfile(t, s, driver.WorkspaceScope, p)
	p.InitialPrompt = ""
	project := createProfile(t, s, driver.ProjectScope, p)

	check := func(store Store, scope driver.Scope, want driver.ProfileRef, state State, by driver.Scope, shadows ...driver.Scope) {
		t.Helper()
		got, row, err := store.Get(scope, id)
		if err != nil || row.ProfileID != id || row.Scope != want.Scope || row.Revision != want.Revision ||
			got.State != state || row.State != state || row.DisplayName != got.DisplayName ||
			row.ShadowedBy != by || !slices.Equal(row.Shadows, shadows) {
			t.Fatalf("get %q: %+v, %v", scope, row, err)
		}
	}
	conflict := func(ref driver.ProfileRef) {
		t.Helper()
		if _, err := s.Resolve(ref); !errors.Is(err, driver.ProfileConflict) {
			t.Fatalf("stale reference %+v: %v", ref, err)
		}
	}
	check(s, "", project, Active, "", driver.GlobalScope, driver.WorkspaceScope)
	check(s, driver.ProjectScope, project, Active, "", driver.GlobalScope, driver.WorkspaceScope)
	check(s, driver.GlobalScope, g, Active, driver.ProjectScope)
	check(s, driver.WorkspaceScope, w, Active, driver.ProjectScope)
	check(global, driver.GlobalScope, g, Active, "")
	if _, _, err := global.Get("", id); err != driver.InvalidSelection {
		t.Fatalf("effective lookup without a workspace: %v", err)
	}
	if _, err := global.Resolve(g); err != driver.InvalidSelection {
		t.Fatalf("pinned lookup without a workspace: %v", err)
	}
	if got, err := s.Resolve(project); err != nil || got.InitialPrompt != "" {
		t.Fatalf("project inherited another prompt: %v", err)
	}
	conflict(g)
	conflict(w)
	receipt, err := s.Archive(driver.WorkspaceScope, id, w.Revision)
	if err != nil || receipt.State != Archived || receipt.Revision == w.Revision {
		t.Fatalf("archive: %+v, %v", receipt, err)
	}
	conflict(w)
	w.Revision = receipt.Revision
	check(s, driver.WorkspaceScope, w, Archived, "")
	check(s, "", project, Active, "", driver.GlobalScope)
	if r, err := s.Delete(driver.ProjectScope, id, project.Revision); err != nil ||
		r != (Receipt{Scope: driver.ProjectScope, ProfileID: id, Revision: Absent}) {
		t.Fatalf("delete: %+v, %v", r, err)
	}
	conflict(project)
	check(s, "", g, Active, "")
	if _, _, err := s.Get(driver.ProjectScope, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted layer: %v", err)
	}
	if _, err := global.Archive(driver.GlobalScope, id, g.Revision); err != nil {
		t.Fatal(err)
	}
	conflict(g)
	if _, _, err := s.Get("", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("archived-only ID: %v", err)
	}
	check(s, driver.WorkspaceScope, w, Archived, "")
}

func TestStoreListVisibleIDs(t *testing.T) {
	s := openProfiles(t, t.TempDir(), t.TempDir(), true, testChecks())
	p := fixture(t)
	for _, id := range []string{"z", "b", "a", "d"} {
		p.ProfileID = id
		p.State = Archived
		if id == "a" || id == "d" {
			p.State = Active
		}
		createProfile(t, s, driver.WorkspaceScope, p)
	}
	p.ProfileID, p.State = "a", Active
	createProfile(t, s, driver.ProjectScope, p)
	for _, tc := range []struct {
		scope       driver.Scope
		after, want string
		more        bool
	}{
		{"", "", "a", true}, {"", "a", "d", false}, {"", "d", "", false},
		{driver.WorkspaceScope, "a", "b", true}, {driver.WorkspaceScope, "d", "z", false},
	} {
		rows, more, err := s.List(t.Context(), tc.scope, tc.after, 1)
		if err != nil || more != tc.more || len(rows) > 1 || (len(rows) == 0) != (tc.want == "") {
			t.Fatalf("%+v: %+v, %v, %v", tc, rows, more, err)
		}
		for _, row := range rows {
			if row.ProfileID != tc.want || tc.scope != "" && row.State != Archived ||
				tc.want == "a" && !slices.Equal(row.Shadows, []driver.Scope{driver.WorkspaceScope}) {
				t.Fatalf("unexpected metadata: %+v", row)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.List(ctx, "", "", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list: %v", err)
	}
}

func TestStoreBadHitNeverFallsBack(t *testing.T) {
	work := t.TempDir()
	s := openProfiles(t, t.TempDir(), work, true, testChecks())
	g := createProfile(t, s, driver.GlobalScope, fixture(t))
	for _, raw := range []string{
		"", "{", strings.Replace(minimal, "review", "other", 1),
		`{"scope":"global",` + minimal[1:], `{"apiKey":"synthetic",` + minimal[1:],
		minimal + strings.Repeat(" ", MaxProfileBytes),
	} {
		writeProject(t, work, g.ProfileID, []byte(raw))
		want := ErrInvalid
		if len(raw) > MaxProfileBytes {
			want = templatestore.ErrTooLarge
		}
		_, _, get := s.Get("", g.ProfileID)
		_, _, direct := s.Get(driver.ProjectScope, g.ProfileID)
		_, _, list := s.List(t.Context(), "", "", 10)
		_, pin := s.Resolve(g)
		_, remove := s.Delete(driver.ProjectScope, g.ProfileID, g.Revision)
		for _, err := range []error{get, direct, list, pin, remove} {
			if !errors.Is(err, want) || strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), work) {
				t.Fatalf("bad file (%d bytes): %v", len(raw), err)
			}
		}
	}
}

func TestStoreReadOnly(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	s := openProfiles(t, config, work, false, testChecks())
	p := fixture(t)
	for _, scope := range []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope} {
		if rows, more, err := s.List(t.Context(), scope, "", 1); len(rows) != 0 || more || err != nil {
			t.Fatalf("empty layer: %+v, %v, %v", rows, more, err)
		}
		if _, _, err := s.Get(scope, p.ProfileID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing profile: %v", err)
		}
		rev := strings.Repeat("b", 64)
		_, save := s.Save(scope, p.ProfileID, Absent, p)
		_, archive := s.Archive(scope, p.ProfileID, rev)
		_, remove := s.Delete(scope, p.ProfileID, rev)
		for _, err := range []error{save, archive, remove} {
			if !errors.Is(err, templatestore.ErrReadOnly) {
				t.Fatalf("read-only mutation: %v", err)
			}
		}
	}
	for _, root := range []string{config, work} {
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("read-only side effects: %v, %v", entries, err)
		}
	}
}
