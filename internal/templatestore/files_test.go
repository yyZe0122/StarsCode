package templatestore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestCompletedExternalEdits(t *testing.T) {
	for _, kind := range []string{"before", "create", "replace", "delete", "removed", "oversize"} {
		t.Run(kind, func(t *testing.T) {
			s := testStore(t, t.TempDir(), t.TempDir(), testKey, true)
			dir := filepath.Join(s.workspace, ".starscode", "profiles")
			path := filepath.Join(dir, "profile-a.json")
			if kind != "create" {
				if err := s.Mutate(driver.ProjectScope, "a", create("base")); err != nil {
					t.Fatal(err)
				}
			}
			external := []byte("edit")
			if kind == "before" {
				writeFixture(t, path, external)
			}
			if kind == "oversize" {
				external = bytes.Repeat([]byte("x"), maxBytes+1)
			}
			err := s.Mutate(driver.ProjectScope, "a", func(raw []byte, exists bool) (Change, error) {
				if kind == "before" {
					if !exists || !bytes.Equal(raw, external) {
						t.Fatal("edit completed before the lock was not reloaded")
					}
					return Change{}, driver.ProfileConflict
				}
				if exists != (kind != "create") || exists && string(raw) != "base" {
					t.Fatal("wrong original")
				}
				if kind == "removed" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else {
					writeFixture(t, path, external)
					copy(raw, external) // editing the callback buffer cannot alter the comparison
				}
				if kind == "delete" {
					return Change{Delete: true}, nil
				}
				return Change{Data: []byte("candidate")}, nil
			})
			if err != driver.ProfileConflict {
				t.Fatalf("lost external edit: %v", err)
			}
			if kind == "removed" {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("recreated removed target: %v", err)
				}
			} else {
				expectFile(t, path, external)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != "profile-a.json" && entry.Name() != ".profile-a.lock" {
					t.Fatalf("left staging file: %s", entry.Name())
				}
			}
		})
	}
}

func TestExclusivePublication(t *testing.T) {
	dir := t.TempDir()
	tmp, dst := filepath.Join(dir, "stage"), filepath.Join(dir, "profile-a.json")
	writeFixture(t, tmp, []byte("candidate"))
	writeFixture(t, dst, []byte("winner"))
	if err := renameExclusive(tmp, dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive publication: %v", err)
	}
	expectFile(t, dst, []byte("winner"))
}

func TestByteBoundaryAndRejectedChanges(t *testing.T) {
	s := testStore(t, t.TempDir(), t.TempDir(), testKey, true)
	scope := driver.GlobalScope
	path := filepath.Join(s.config, "profiles", "profile-a.json")
	want := strings.Repeat("x", 128<<10)
	if err := s.Mutate(scope, "a", create(want)); err != nil {
		t.Fatal(err)
	}
	if raw, ok, err := s.Read(scope, "a"); err != nil || !ok || string(raw) != want {
		t.Fatalf("byte boundary: %d %v %v", len(raw), ok, err)
	}
	for _, change := range []Change{{}, {Delete: true, Data: []byte("both")}, {Data: []byte(want + " ")}} {
		if err := s.Mutate(scope, "a", func([]byte, bool) (Change, error) { return change, nil }); err == nil {
			t.Fatal("invalid change accepted")
		}
		expectFile(t, path, []byte(want))
	}
	reason := errors.New("sensitive body at " + path)
	err := s.Mutate(scope, "a", func([]byte, bool) (Change, error) { return Change{}, reason })
	if !errors.Is(err, reason) || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), path) {
		t.Fatalf("unsafe or unidentifiable callback error: %v", err)
	}
	expectFile(t, path, []byte(want))
	writeFixture(t, path, nil)
	if raw, ok, err := s.Read(scope, "a"); err != nil || !ok || len(raw) != 0 {
		t.Fatalf("empty file treated as missing: %v, %v", ok, err)
	}
	if err := s.Mutate(scope, "a", create("replacement")); err != driver.ProfileConflict {
		t.Fatalf("created over an empty file: %v", err)
	}
	writeFixture(t, path, []byte(want+" "))
	if raw, _, err := s.Read(scope, "a"); err != ErrTooLarge || raw != nil {
		t.Fatalf("oversized read: %v", err)
	}
	if err := s.Mutate(scope, "a", nil); err != ErrTooLarge {
		t.Fatalf("oversized update: %v", err)
	}
}

func rejectTarget(t *testing.T, s Store, scope driver.Scope) {
	t.Helper()
	if raw, ok, err := s.Read(scope, "a"); err != ErrUnsafe || ok || raw != nil {
		t.Fatalf("unsafe read: %v, %v", ok, err)
	}
	if ids, err := s.List(scope); err != ErrUnsafe || ids != nil {
		t.Fatalf("unsafe enumeration: %v, %v", ids, err)
	}
	if err := s.Mutate(scope, "a", nil); err != ErrUnsafe {
		t.Fatalf("unsafe write: %v", err)
	}
}

func TestProjectPrivateOverlap(t *testing.T) {
	for _, kind := range []string{"global", "inside", "contains"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			config, workspace := filepath.Join(root, ".starscode"), root
			switch kind {
			case "inside":
				config, workspace = root, filepath.Join(root, "workspaces", testKey)
			case "contains":
				config = filepath.Join(config, "profiles", "private")
			}
			for _, dir := range []string{config, workspace} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			s := testStore(t, config, workspace, testKey, true)
			rejectTarget(t, s, driver.ProjectScope)
			if kind == "inside" {
				expectEmpty(t, workspace)
			} else {
				expectEmpty(t, config)
			}
		})
	}
}

func TestRedirectedDirectories(t *testing.T) {
	for _, tc := range []struct {
		scope driver.Scope
		parts []string
	}{
		{driver.GlobalScope, []string{"config", "profiles"}},
		{driver.WorkspaceScope, []string{"config", "workspaces", testKey, "profiles"}},
		{driver.ProjectScope, []string{"workspace", ".starscode", "profiles"}},
	} {
		for i, part := range tc.parts {
			t.Run(string(tc.scope)+"/"+part, func(t *testing.T) {
				root, outside := t.TempDir(), t.TempDir()
				s := testStore(t, filepath.Join(root, "config"), filepath.Join(root, "workspace"), testKey, true)
				link := filepath.Join(root, filepath.Join(tc.parts[:i+1]...))
				if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
					t.Fatal(err)
				}
				linkDir(t, outside, link)
				rejectTarget(t, s, tc.scope)
				expectEmpty(t, outside)
			})
		}
	}
}

func TestUnsafeFilesAndLocks(t *testing.T) {
	for _, kind := range []string{"hardlink", "symlink", "directory", "lock-hardlink", "lock-symlink", "lock-directory"} {
		t.Run(kind, func(t *testing.T) {
			s := testStore(t, t.TempDir(), t.TempDir(), testKey, true)
			dir := filepath.Join(s.workspace, ".starscode", "profiles")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(s.config, "other")
			writeFixture(t, other, []byte("private"))
			path := filepath.Join(dir, "profile-a.json")
			target, lock := strings.CutPrefix(kind, "lock-")
			if lock {
				path = filepath.Join(dir, ".profile-a.lock")
			}
			switch target {
			case "hardlink":
				if err := os.Link(other, path); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				linkFile(t, other, path)
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if lock {
				if err := s.Mutate(driver.ProjectScope, "a", nil); err != ErrUnsafe {
					t.Fatalf("unsafe lock: %v", err)
				}
			} else {
				rejectTarget(t, s, driver.ProjectScope)
			}
			expectFile(t, other, []byte("private"))
		})
	}
}
