package templatestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

var testKey = strings.Repeat("0a", 32)

func testStore(t *testing.T, config, workspace, key string, writable bool) Store {
	t.Helper()
	s, err := New(config, workspace, key, writable)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeFixture(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectFile(t *testing.T, path string, want []byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("unexpected contents at %q (%d bytes): %v", path, len(raw), err)
	}
}

func expectEmpty(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected entries at %q: %v, %v", dir, entries, err)
	}
}

func create(data string) func([]byte, bool) (Change, error) {
	return func(_ []byte, exists bool) (Change, error) {
		if exists {
			return Change{}, driver.ProfileConflict
		}
		return Change{Data: []byte(data)}, nil
	}
}

func TestLayersAndEnumeration(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	s := testStore(t, config, workspace, testKey, true)
	for scope, dir := range map[driver.Scope]string{
		driver.GlobalScope:    filepath.Join(config, "profiles"),
		driver.WorkspaceScope: filepath.Join(config, "workspaces", testKey, "profiles"),
		driver.ProjectScope:   filepath.Join(workspace, ".starscode", "profiles"),
	} {
		for _, id := range []string{"z", "a-", "a"} {
			if err := s.Mutate(scope, id, create(string(scope))); err != nil {
				t.Fatal(err)
			}
			expectFile(t, filepath.Join(dir, "profile-"+id+".json"), []byte(scope))
		}
		want := []string{"a", "a-", "z"}
		for _, id := range []string{"../other", "a/b", "a\\b", "a:stream", "A", "設計 / 🪐"} {
			body := fmt.Sprintf(`{"profile_id":%q}`, id)
			if err := s.Mutate(scope, id, create(body)); err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("profile-_%x.json", sha256.Sum256([]byte(id)))
			expectFile(t, filepath.Join(dir, name), []byte(body))
			if raw, ok, err := s.Read(scope, id); err != nil || !ok || string(raw) != body {
				t.Fatalf("read mapped %s %q: %q, %v", scope, id, raw, err)
			}
			want = append(want, id)
		}
		slices.Sort(want)
		for _, name := range []string{"profile-x.json.bak", "profile-9.json", "profile-B.json", "x.json", ".profile-1.tmp"} {
			writeFixture(t, filepath.Join(dir, name), nil)
		}
		if ids, err := s.List(scope); err != nil || !slices.Equal(ids, want) {
			t.Fatalf("list %s: %v, %v", scope, ids, err)
		}
	}
	alias := filepath.Join(t.TempDir(), "alias")
	linkDir(t, workspace, alias)
	resolved, err := pathsecurity.ResolveExisting(alias)
	if err != nil {
		t.Fatal(err)
	}
	same := testStore(t, config, resolved, testKey, false)
	other := testStore(t, config, t.TempDir(), strings.Repeat("b", 64), false)
	for _, scope := range []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope} {
		if raw, ok, err := same.Read(scope, "a"); err != nil || !ok || string(raw) != string(scope) {
			t.Fatalf("alias %s: %q, %v, %v", scope, raw, ok, err)
		}
		if _, ok, err := other.Read(scope, "a"); err != nil || ok != (scope == driver.GlobalScope) {
			t.Fatalf("other checkout %s: %v, %v", scope, ok, err)
		}
	}
	if err := s.Mutate(driver.ProjectScope, "a", func(raw []byte, ok bool) (Change, error) {
		if !ok || string(raw) != "project" {
			t.Fatal("wrong deletion target")
		}
		return Change{Delete: true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := same.Read(driver.ProjectScope, "a"); ok || err != nil {
		t.Fatalf("deleted file: %v, %v", ok, err)
	}
	if raw, _, err := same.Read(driver.WorkspaceScope, "a"); err != nil || string(raw) != "workspace" {
		t.Fatalf("other layer changed: %q, %v", raw, err)
	}
}

func TestGlobalOnly(t *testing.T) {
	config := t.TempDir()
	s := testStore(t, config, "", "", true)
	for _, args := range [][3]string{
		{"", "", ""}, {"relative", "", ""}, {config + string(os.PathSeparator) + ".", "", ""},
		{config, "", testKey}, {config, "", "bad"}, {config, "relative", testKey},
	} {
		if _, err := New(args[0], args[1], args[2], true); err != driver.InvalidSelection {
			t.Fatal("accepted invalid root or unpaired workspace key")
		}
	}
	for _, scope := range []driver.Scope{driver.ProjectScope, driver.WorkspaceScope} {
		if _, err := s.List(scope); err != driver.InvalidSelection {
			t.Fatalf("global store listed %s: %v", scope, err)
		}
		if _, _, err := s.Read(scope, "a"); err != driver.InvalidSelection {
			t.Fatalf("global store read %s: %v", scope, err)
		}
		if err := s.Mutate(scope, "a", create("wrong")); err != driver.InvalidSelection {
			t.Fatalf("global store wrote %s: %v", scope, err)
		}
	}
	expectEmpty(t, config)
	if err := s.Mutate(driver.GlobalScope, "a", create("global")); err != nil {
		t.Fatal(err)
	}
	ro := testStore(t, config, "", "", false)
	if ids, err := ro.List(driver.GlobalScope); err != nil || !slices.Equal(ids, []string{"a"}) {
		t.Fatalf("global list: %v, %v", ids, err)
	}
	if raw, ok, err := ro.Read(driver.GlobalScope, "a"); err != nil || !ok || string(raw) != "global" {
		t.Fatalf("global read: %q, %v, %v", raw, ok, err)
	}
}

func TestReadOnlyAndInvalidTargets(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	ro := testStore(t, config, workspace, testKey, false)
	rw := testStore(t, config, workspace, testKey, true)
	for _, scope := range []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope} {
		for _, s := range []Store{ro, rw} {
			if ids, err := s.List(scope); err != nil || len(ids) != 0 {
				t.Fatalf("list missing layer: %v, %v", ids, err)
			}
			if raw, ok, err := s.Read(scope, "a"); err != nil || ok || raw != nil {
				t.Fatalf("read missing layer: %v, %v, %v", raw, ok, err)
			}
		}
		if err := ro.Mutate(scope, "a", nil); err != ErrReadOnly {
			t.Fatalf("read-only write: %v", err)
		}
		for _, id := range []string{"", " \u3000", "a\x00b", "a\nb", "a\u0085b", "\xff", strings.Repeat("a", 65), strings.Repeat("星", 65)} {
			if _, _, err := rw.Read(scope, id); err != driver.InvalidSelection {
				t.Fatalf("read invalid ID %q: %v", id, err)
			}
			if err := rw.Mutate(scope, id, nil); err != driver.InvalidSelection {
				t.Fatalf("write invalid ID %q: %v", id, err)
			}
		}
	}
	for _, scope := range []driver.Scope{"", "effective", "../../other"} {
		if _, err := rw.List(scope); err != driver.InvalidSelection || rw.Mutate(scope, "a", nil) != driver.InvalidSelection {
			t.Fatalf("accepted invalid scope %q", scope)
		}
	}
	for _, key := range []string{"../other", "", strings.Repeat("a", 63), strings.ToUpper(testKey)} {
		if _, err := New(config, workspace, key, true); err != driver.InvalidSelection {
			t.Fatal("accepted invalid workspace key")
		}
	}
	expectEmpty(t, config)
	expectEmpty(t, workspace)
	dir := filepath.Join(workspace, ".starscode", "profiles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profile-a.json")
	writeFixture(t, path, []byte("saved"))
	if raw, ok, err := ro.Read(driver.ProjectScope, "a"); !ok || err != nil || string(raw) != "saved" {
		t.Fatalf("read existing: %v, %v", ok, err)
	}
	if err := ro.Mutate(driver.ProjectScope, "a", func([]byte, bool) (Change, error) {
		return Change{Delete: true}, nil
	}); err != ErrReadOnly {
		t.Fatalf("read-only deletion: %v", err)
	}
	expectFile(t, path, []byte("saved"))
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("read-only side effects: %v, %v", entries, err)
	}
}

func TestProjectWriters(t *testing.T) {
	const scope = driver.ProjectScope
	update := func(raw []byte, exists bool) (Change, error) {
		if !exists || string(raw) != "base" {
			return Change{}, driver.ProfileConflict
		}
		return Change{Data: []byte("second")}, nil
	}
	if len(os.Args) == 5 && os.Args[2] == "--" {
		other := testStore(t, os.Args[3], os.Args[4], testKey, true)
		if err := other.Mutate(scope, "a", update); err != driver.ProfileConflict {
			t.Fatalf("contending writer: %v", err)
		}
		return
	}
	s := testStore(t, t.TempDir(), t.TempDir(), testKey, true)
	if err := s.Mutate(scope, "a", create("base")); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = s.Mutate(scope, "a", func(raw []byte, exists bool) (Change, error) {
		if !exists || string(raw) != "base" {
			t.Fatal("first writer missed the original")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestProjectWriters$", "--", t.TempDir(), s.workspace)
		cmd.Dir = s.workspace
		cmd.Env = []string{}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("second process: %v %s", err, out)
		}
		if err := s.Mutate(scope, "b", create("independent")); err != nil {
			t.Fatalf("unrelated ID blocked: %v", err)
		}
		return Change{Data: []byte("first")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	other := testStore(t, t.TempDir(), s.workspace, testKey, true)
	if err := other.Mutate(scope, "a", update); err != driver.ProfileConflict {
		t.Fatalf("stale writer: %v", err)
	}
	if raw, ok, err := other.Read(scope, "a"); !ok || err != nil || string(raw) != "first" {
		t.Fatalf("winner: %q, %v, %v", raw, ok, err)
	}
}
