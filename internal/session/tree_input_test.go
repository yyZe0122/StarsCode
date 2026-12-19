package session

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testTreeInput(t *testing.T, text string) TreeInput {
	t.Helper()
	in, err := NewTreeInput(testTreeID, otherTestTreeID, testTreeID, 1, text)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func testTreeInputDir(t *testing.T) (*SQLiteStore, string) {
	t.Helper()
	log := openObjectStore(t, filepath.Join(t.TempDir(), "config"))
	dir := filepath.Join(log.dir, testTreeID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return log, dir
}

func requireTreeInput(t *testing.T, log *SQLiteStore, dir string, in TreeInput) {
	t.Helper()
	if err := log.writeTreeInput(dir, in); err != nil {
		t.Fatal(err)
	}
	if got, err := log.readTreeInput(dir, in.Ref()); err != nil || got != in.text {
		t.Fatalf("read %d bytes, want %d: %v", len(got), len(in.text), err)
	}
}

func rejectTreeInput(t *testing.T, log *SQLiteStore, dir string, in TreeInput) {
	t.Helper()
	if text, err := log.readTreeInput(dir, in.Ref()); text != "" || err != errTreeInputRead {
		t.Fatalf("unsafe read returned %d bytes, %v", len(text), err)
	}
	if err := log.writeTreeInput(dir, in); err != errTreeInputRead && err != errTreeInputWrite {
		t.Fatalf("unsafe write returned %v", err)
	}
}

func TestTreeInputValue(t *testing.T) {
	const text = " 中文 🌟\t\r\n\"\\<>&\x00 "
	in := testTreeInput(t, text)
	ref := in.Ref()
	sum := sha256.Sum256([]byte(text))
	want := fmt.Sprintf(`{"tree_id":"%s","run_id":"%s","task_id":"%s","admission_seq":1,"bytes":%d,"sha256":"%x"}`,
		testTreeID, otherTestTreeID, testTreeID, len(text), sum)
	if got, err := json.Marshal(ref); err != nil || string(got) != want || !ref.Valid() {
		t.Fatalf("reference = %s, %v", got, err)
	}
	ref.TreeID = otherTestTreeID
	if in.Ref().TreeID != testTreeID {
		t.Fatal("changing a copy altered the stored binding")
	}
	if data, err := json.Marshal(in); err != nil || string(data) != "{}" {
		t.Fatal("private input fields reached JSON")
	}
	log, dir := testTreeInputDir(t)
	requireTreeInput(t, log, dir, in)
}

func TestTreeInputSize(t *testing.T) {
	log, dir := testTreeInputDir(t)
	below := strings.Repeat("文", (1<<20)/3)
	for _, text := range []string{"a", below, below + "\n"} {
		requireTreeInput(t, log, dir, testTreeInput(t, text))
	}
	for _, text := range []string{"", "\xff", below + "aa"} {
		in, err := NewTreeInput(testTreeID, otherTestTreeID, testTreeID, 1, text)
		if in != (TreeInput{}) || !errors.Is(err, ErrInvalidTreeInput) {
			t.Fatalf("invalid text (%d bytes) returned %v", len(text), err)
		}
	}
}

func TestTreeInputInvalidBinding(t *testing.T) {
	log, dir := testTreeInputDir(t)
	in := testTreeInput(t, "private")
	for _, change := range []func(*TreeInputRef){
		func(r *TreeInputRef) { r.TreeID = "../elsewhere" },
		func(r *TreeInputRef) { r.RunID = strings.ToUpper(r.RunID) },
		func(r *TreeInputRef) { r.TaskID = r.TaskID[:31] },
		func(r *TreeInputRef) { r.AdmissionSeq = 0 },
		func(r *TreeInputRef) { r.AdmissionSeq = -1 },
		func(r *TreeInputRef) { r.Bytes = 0 },
		func(r *TreeInputRef) { r.Bytes = 1<<20 + 1 },
		func(r *TreeInputRef) { r.SHA256 = strings.ToUpper(r.SHA256) },
		func(r *TreeInputRef) { r.SHA256 = r.SHA256[:63] },
		func(r *TreeInputRef) { r.SHA256 = strings.Repeat("g", 64) },
	} {
		bad := in
		change(&bad.ref)
		r := bad.Ref()
		if r.Valid() {
			t.Fatalf("accepted malformed reference %+v", r)
		}
		if r.Bytes == in.ref.Bytes && r.SHA256 == in.ref.SHA256 {
			if _, err := NewTreeInput(r.TreeID, r.RunID, r.TaskID, r.AdmissionSeq, in.text); !errors.Is(err, ErrInvalidTreeInput) {
				t.Fatalf("invalid binding returned %v", err)
			}
		}
		if text, err := log.readTreeInput(dir, r); text != "" || !errors.Is(err, ErrInvalidTreeInput) {
			t.Fatalf("invalid reference read returned %v", err)
		}
		if err := log.writeTreeInput(dir, bad); !errors.Is(err, ErrInvalidTreeInput) {
			t.Fatalf("invalid binding write returned %v", err)
		}
	}
	if _, err := log.readTreeInput(dir, in.Ref()); err != errTreeInputRead {
		t.Fatalf("missing directory returned %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("invalid writes or read created entries: %v, %v", entries, err)
	}
}

func TestTreeInputStagedPublication(t *testing.T) {
	log := openObjectStore(t, t.TempDir())
	if err := os.MkdirAll(log.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	staged, err := os.MkdirTemp(log.dir, ".create-*")
	if err != nil {
		t.Fatal(err)
	}
	in := testTreeInput(t, "先写入")
	requireTreeInput(t, log, staged, in)
	dir := filepath.Join(log.dir, testTreeID)
	if _, err := log.readTreeInput(dir, in.Ref()); err != errTreeInputRead {
		t.Fatalf("read before tree publication returned %v", err)
	}
	if err := publishDir(staged, dir); err != nil {
		t.Fatal(err)
	}
	if got, err := log.readTreeInput(dir, in.Ref()); err != nil || got != in.text {
		t.Fatalf("input did not move with the tree: %v", err)
	}
	for _, change := range []func(*TreeInputRef){
		func(r *TreeInputRef) { r.TreeID = otherTestTreeID },
		func(r *TreeInputRef) { r.RunID = testTreeID },
		func(r *TreeInputRef) { r.TaskID = otherTestTreeID },
		func(r *TreeInputRef) { r.AdmissionSeq++ },
		func(r *TreeInputRef) { r.Bytes-- },
		func(r *TreeInputRef) { r.SHA256 = strings.Repeat("0", 64) },
	} {
		ref := in.Ref()
		change(&ref)
		if got, err := log.readTreeInput(dir, ref); got != "" || err != errTreeInputRead {
			t.Fatalf("read crossed a binding: %+v, %v", ref, err)
		}
	}
	inputs := filepath.Join(dir, "inputs")
	path := filepath.Join(inputs, in.ref.fileName())
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	requireTreeInput(t, log, dir, in)
	if err := publishTreeInputFile(path, []byte("overwrite")); err == nil {
		t.Fatal("exclusive publication replaced an existing input")
	}
	requireTreeInput(t, log, dir, testTreeInput(t, "再写入"))
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("replaced original file: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != in.text {
		t.Fatalf("original bytes changed: %v", err)
	}
	if entries, err := os.ReadDir(inputs); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected publication residue: %v, %v", entries, err)
	}
}

func TestTreeInputDamagedFile(t *testing.T) {
	log, dir := testTreeInputDir(t)
	in := testTreeInput(t, "private")
	requireTreeInput(t, log, dir, in)
	path := filepath.Join(dir, "inputs", in.ref.fileName())
	for _, bad := range []string{"privat", "Private", "private!", strings.Repeat("x", 1<<20+1)} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		rejectTreeInput(t, log, dir, in)
		if got, err := os.ReadFile(path); err != nil || string(got) != bad {
			t.Fatalf("corrupt file was changed: %v", err)
		}
	}
	// Even a matching digest and length cannot authorize invalid UTF-8.
	data := []byte("privat\xff")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	ref := in.Ref()
	ref.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	if err := os.Rename(path, filepath.Join(filepath.Dir(path), ref.fileName())); err != nil {
		t.Fatal(err)
	}
	for _, r := range []TreeInputRef{ref, in.Ref()} {
		if got, err := log.readTreeInput(dir, r); got != "" || err != errTreeInputRead {
			t.Fatalf("invalid UTF-8 or missing file returned %d bytes, %v", len(got), err)
		}
	}
}

func TestTreeInputDirectorySyncFailure(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		log, dir := testTreeInputDir(t)
		in := testTreeInput(t, "private input")
		inputs := filepath.Join(dir, "inputs")
		var calls []string
		log.syncDirectory = func(path string) error {
			calls = append(calls, path)
			if len(calls) == failAt {
				return &os.PathError{Op: "sync", Path: path, Err: errors.New(in.text)}
			}
			return syncDir(path)
		}
		if err := log.writeTreeInput(dir, in); err != errTreeInputWrite || !slices.Equal(calls, []string{inputs, dir}[:failAt]) {
			t.Fatalf("unexpected sync sequence or error: %v, %v", calls, err)
		}
		if entries, err := os.ReadDir(inputs); err != nil || len(entries) != 0 {
			t.Fatalf("failed publication left files: %v, %v", entries, err)
		}
		requireTreeInput(t, log, dir, in)
		calls = nil
		if err := log.writeTreeInput(dir, in); err != errTreeInputWrite {
			t.Fatalf("failed sync on reuse returned %v", err)
		}
		if got, err := log.readTreeInput(dir, in.Ref()); err != nil || got != in.text {
			t.Fatalf("failed reuse lost the original: %v", err)
		}
	}
}

func TestTreeInputPrivatePermissions(t *testing.T) {
	for _, directory := range []bool{true, false} {
		log, dir := testTreeInputDir(t)
		before := treeInputPermissions(t, dir)
		in := testTreeInput(t, "private")
		requireTreeInput(t, log, dir, in)
		if treeInputPermissions(t, dir) != before {
			t.Fatal("changed permissions on the existing tree")
		}
		path := filepath.Join(dir, "inputs")
		if !directory {
			path = filepath.Join(path, in.ref.fileName())
		}
		checkPrivateTreeInput(t, path, directory)
		widenTreeInputAccess(t, path, directory)
		wide := treeInputPermissions(t, path)
		rejectTreeInput(t, log, dir, in)
		if treeInputPermissions(t, path) != wide {
			t.Fatal("rewrote existing permissions")
		}
	}
}

func TestTreeInputDirectoryLinks(t *testing.T) {
	parts := []string{"config", "platform", "v2", "trees", testTreeID, "inputs"}
	for i, name := range parts {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			log := openObjectStore(t, filepath.Join(base, "config"))
			dir := filepath.Join(log.dir, testTreeID)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			in := testTreeInput(t, "private")
			requireTreeInput(t, log, dir, in)
			path := filepath.Join(base, filepath.Join(parts[:i+1]...))
			target := filepath.Join(base, "outside")
			if err := log.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			linkTreeInputDir(t, target, path)
			rejectTreeInput(t, log, dir, in)
			if err := log.writeTreeInput(dir, testTreeInput(t, "other")); err != errTreeInputWrite {
				t.Fatalf("write through redirected directory: %v", err)
			}
		})
	}
}

func TestTreeInputFileTargets(t *testing.T) {
	for _, kind := range []string{"hardlink", "symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			log, dir := testTreeInputDir(t)
			in := testTreeInput(t, "private")
			requireTreeInput(t, log, dir, in)
			path := filepath.Join(dir, "inputs", in.ref.fileName())
			target := filepath.Join(dir, "other")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "hardlink":
				if err := os.Link(target, path); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				linkTreeInputFile(t, target, path)
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			rejectTreeInput(t, log, dir, in)
			if data, err := os.ReadFile(target); err != nil || string(data) != in.text {
				t.Fatalf("link target changed: %v", err)
			}
		})
	}
}
