package session

import (
	"os"
	"path/filepath"
	"testing"
)

const snapshotBody = `{"initial_prompt":"private"}`

func snapshotFixture(t *testing.T) (root, path string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "config")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteProfileSnapshot(root, []byte(snapshotBody)); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "platform", "v2", "profile-snapshots", treeInputDigest([]byte(snapshotBody))+".json")
}

func rejectProfileSnapshot(t *testing.T, root string) {
	t.Helper()
	revision := treeInputDigest([]byte(snapshotBody))
	if data, err := ReadProfileSnapshot(root, revision, len(snapshotBody)); data != nil || err != errProfileSnapshotRead {
		t.Fatalf("unsafe read returned %d bytes, %v", len(data), err)
	}
	if err := WriteProfileSnapshot(root, []byte(snapshotBody)); err != errProfileSnapshotRead && err != errProfileSnapshotWrite {
		t.Fatalf("unsafe publication: %v", err)
	}
}

func TestProfileSnapshotConcurrentPublication(t *testing.T) {
	root := t.TempDir()
	const writers = 12
	start := make(chan struct{})
	results := make(chan error, writers)
	for range writers {
		go func() {
			<-start
			results <- WriteProfileSnapshot(root, []byte(snapshotBody))
		}()
	}
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Errorf("concurrent publication: %v", err)
		}
	}
	revision := treeInputDigest([]byte(snapshotBody))
	got, err := ReadProfileSnapshot(root, revision, len(snapshotBody))
	if err != nil || string(got) != snapshotBody {
		t.Fatalf("unreadable publication: %v", err)
	}
	if data, err := ReadProfileSnapshot(root, revision, len(snapshotBody)-1); err != errProfileSnapshotRead || data != nil {
		t.Fatalf("ignored size bound: %v", err)
	}
	dir := filepath.Join(root, "platform", "v2", "profile-snapshots")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != revision+".json" {
		t.Fatalf("publication residue: %v, %v", entries, err)
	}
}

func TestProfileSnapshotPrivatePermissions(t *testing.T) {
	for _, directory := range []bool{true, false} {
		root, path := snapshotFixture(t)
		if directory {
			path = filepath.Dir(path)
		}
		checkPrivateTreeInput(t, path, directory)
		widenTreeInputAccess(t, path, directory)
		before := treeInputPermissions(t, path)
		rejectProfileSnapshot(t, root)
		if treeInputPermissions(t, path) != before {
			t.Fatal("changed existing permissions")
		}
	}
}

func TestProfileSnapshotDirectoryLinks(t *testing.T) {
	parts := []string{"config", "platform", "v2", "profile-snapshots"}
	for i, name := range parts {
		t.Run(name, func(t *testing.T) {
			root, _ := snapshotFixture(t)
			base := filepath.Dir(root)
			path := filepath.Join(base, filepath.Join(parts[:i+1]...))
			target := filepath.Join(base, "outside")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			linkTreeInputDir(t, target, path)
			rejectProfileSnapshot(t, root)
			if err := WriteProfileSnapshot(root, []byte("other")); err != errProfileSnapshotWrite {
				t.Fatalf("new revision through a redirected directory: %v", err)
			}
		})
	}
}

func TestProfileSnapshotFileLinks(t *testing.T) {
	for _, kind := range []string{"hardlink", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			root, path := snapshotFixture(t)
			target := filepath.Join(root, "outside")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if kind == "symlink" {
				linkTreeInputFile(t, target, path)
			} else if err := os.Link(target, path); err != nil {
				t.Fatal(err)
			}
			rejectProfileSnapshot(t, root)
			if data, err := os.ReadFile(target); err != nil || string(data) != snapshotBody {
				t.Fatalf("modified link target: %v", err)
			}
		})
	}
}
