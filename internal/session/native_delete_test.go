package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func nativeDeleteFixture(t *testing.T) (*SQLiteStore, *Store, NativeDeleteRef, NativeWorkspaceCheck) {
	t.Helper()
	config := filepath.Join(t.TempDir(), "config")
	log := openObjectStore(t, config)
	if err := log.ensureCopies(testTreeID); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, filepath.Join(config, "platform", "v2", "native-sessions"))
	workspace := t.TempDir()
	info, err := os.Stat(workspace)
	if err != nil {
		t.Fatal(err)
	}
	check := func(created, expected, id string) bool {
		a, err1 := os.Stat(created)
		b, err2 := os.Stat(expected)
		return err1 == nil && err2 == nil && id == "committed" && os.SameFile(a, b) && os.SameFile(info, b)
	}
	root := createTestSession(t, s, Session{Workspace: workspace, Model: "test/model", Kind: "reviewer"})
	ref := NativeDeleteRef{ID: root.ID, Kind: root.Kind, Workspace: workspace, WorkspaceID: "committed"}
	return log, s, ref, check
}

func nativePending(t *testing.T, log *SQLiteStore) string {
	t.Helper()
	pending := filepath.Join(log.dir, ".native-"+testTreeID)
	if err := mkdirTreeInputs(pending); err != nil {
		t.Fatal(err)
	}
	return pending
}

func moveTestTreeForNativeDelete(t *testing.T, log *SQLiteStore, pending string) {
	t.Helper()
	if err := renameDirExclusive(filepath.Join(log.dir, testTreeID), filepath.Join(pending, "tree")); err != nil {
		t.Fatal(err)
	}
}

func TestNativeDeletePreflightAndCleanup(t *testing.T) {
	ctx := t.Context()
	log, s, ref, check := nativeDeleteFixture(t)
	root := s.sessionDir(ref.ID)
	other := createTestSession(t, s, Session{Workspace: ref.Workspace})
	unrelated := readTreeTestFiles(t, s.sessionDir(other.ID))
	export := filepath.Join(ref.Workspace, "export.txt")
	if err := os.WriteFile(export, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := acquireTestTurn(t, s, ref.ID)
	appendTestRecord(t, s, ref.ID, token, providerapi.Message{Role: providerapi.RoleUser, Content: "normal title"}, providerapi.Usage{})
	if err := s.Release(ctx, ref.ID, token); err != nil {
		t.Fatal(err)
	}
	appendTestBytes(t, filepath.Join(root, logName), []byte("torn"))
	before := readTreeTestFiles(t, root)
	targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{ref}, check)
	if err != nil || len(targets) != 1 || targets[0].Ref != ref {
		t.Fatalf("preflight: %+v, %v", targets, err)
	}
	assertTreeFilesUnchanged(t, root, before)
	pending := nativePending(t, log)
	if err := log.cleanupNativeDelete(ctx, otherTestTreeID, pending, targets, check); err == nil {
		t.Fatal("accepted a different tree's pending directory")
	}
	if err := log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check); err == nil {
		t.Fatal("cleaned a live tree")
	}
	assertTreeFilesUnchanged(t, root, before)
	moveTestTreeForNativeDelete(t, log, pending)
	for range 2 {
		if err := log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Native directory still present: %v", err)
	}
	if entries, err := os.ReadDir(pending); err != nil || len(entries) != 1 || entries[0].Name() != "tree" {
		t.Fatalf("pending: %v, %v", entries, err)
	}
	assertTreeFilesUnchanged(t, s.sessionDir(other.ID), unrelated)
	if got := string(readTestFile(t, export)); got != "keep" {
		t.Fatal("workspace changed")
	}
}

func TestNativeDeleteOnlyUsesCreation(t *testing.T) {
	for _, test := range []string{"crc", "id", "not create", "missing LF", "occupied", "missing parent", "no meta", "bad meta"} {
		t.Run(test, func(t *testing.T) {
			log, s, ref, check := nativeDeleteFixture(t)
			dir := s.sessionDir(ref.ID)
			path := filepath.Join(dir, logName)
			item := getTestSession(t, s, ref.ID)
			line := readTestFile(t, path)
			switch test {
			case "crc":
				line = bytes.Replace(line, []byte("test/model"), []byte("test/other"), 1)
			case "id":
				item.ID = NewID()
				line = testEventLine(t, newCreateEvent(item))
			case "not create":
				line = testEventLine(t, logEvent{Configure: &configuration{Mode: Agent, UpdatedAt: now()}})
			case "missing LF":
				line = bytes.TrimSuffix(line, []byte("\n"))
			case "occupied":
				item.Title = "occupied"
				line = testEventLine(t, newCreateEvent(item))
			case "missing parent":
				raw, err := json.Marshal(newCreateEvent(item))
				if err != nil {
					t.Fatal(err)
				}
				raw = bytes.Replace(raw, []byte(`"parent_id":"",`), nil, 1)
				line = []byte(`{"v":1,"crc":"` + checksum(raw) + `","event":` + string(raw) + "}\n")
			case "no meta":
				if err := os.Remove(filepath.Join(dir, metaName)); err != nil {
					t.Fatal(err)
				}
			case "bad meta":
				if err := os.WriteFile(filepath.Join(dir, metaName), []byte("bad cache"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, line, 0o600); err != nil {
				t.Fatal(err)
			}
			before := readTreeTestFiles(t, dir)
			targets, err := log.preflightNativeDelete(t.Context(), []NativeDeleteRef{ref}, check)
			if test == "no meta" || test == "bad meta" {
				if err != nil || len(targets) != 1 {
					t.Fatalf("cache affected verification: %+v, %v", targets, err)
				}
			} else if err == nil || targets != nil {
				t.Fatalf("accepted invalid creation: %+v, %v", targets, err)
			}
			assertTreeFilesUnchanged(t, dir, before)
		})
	}
}

func TestNativeDeleteChildBindingAndAbsence(t *testing.T) {
	ctx := t.Context()
	log, s, root, check := nativeDeleteFixture(t)
	child := NativeDeleteRef{ID: NewID(), ParentID: testTreeID, Kind: "general", Workspace: root.Workspace, AllowMissing: true}
	reject := func(ref NativeDeleteRef) {
		t.Helper()
		if targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{root, ref}, check); err == nil || targets != nil {
			t.Fatalf("accepted %+v: %+v, %v", ref, targets, err)
		}
	}
	if targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{root, child}, check); err != nil || len(targets) != 1 || targets[0].Ref != root {
		t.Fatalf("unallocated task: %+v, %v", targets, err)
	}
	dir := s.sessionDir(child.ID)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight created a directory: %v", err)
	}
	bad := child
	bad.WorkspaceID, bad.AllowMissing = "committed", false
	reject(bad)
	bad = root
	bad.AllowMissing, bad.ID = true, NewID()
	reject(bad)
	item := Session{ParentID: child.ParentID, Workspace: child.Workspace, Mode: Agent, Model: "test/model"}
	if _, err := s.CreateChild(ctx, child.ID, item); err != nil {
		t.Fatal(err)
	}
	reject(child) // An object exists without a committed worktree identity.
	child.WorkspaceID = "committed"
	for _, change := range []func(*NativeDeleteRef){
		func(r *NativeDeleteRef) { r.ParentID = root.ID }, // backend_ref is not the host parent
		func(r *NativeDeleteRef) { r.Kind = "reviewer" },
		func(r *NativeDeleteRef) { r.Workspace = t.TempDir() },
		func(r *NativeDeleteRef) { r.WorkspaceID = "replaced" },
	} {
		bad = child
		change(&bad)
		reject(bad)
	}
	occupied := child
	occupied.ID, item.Title = NewID(), "occupied"
	if _, err := s.CreateChild(ctx, occupied.ID, item); err != nil {
		t.Fatal(err)
	}
	reject(occupied)
	alias := filepath.Join(t.TempDir(), "alias")
	linkTreeInputDir(t, child.Workspace, alias)
	child.Workspace = alias
	if targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{child}, check); err != nil || len(targets) != 1 {
		t.Fatalf("existing unstarted child: %+v, %v", targets, err)
	}
	for _, name := range []string{ioLockName, lockName, logName} {
		path := filepath.Join(dir, name)
		content := readTestFile(t, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		before := readTreeTestFiles(t, dir)
		reject(child)
		assertTreeFilesUnchanged(t, dir, before)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeDeleteIsolatedTasksAndPartialBatch(t *testing.T) {
	ctx := t.Context()
	log, s, root, rootCheck := nativeDeleteFixture(t)
	owner := NativeDeleteRef{ID: NewID(), ParentID: testTreeID, Kind: "general", WorkspaceID: "isolated"}
	owner.Workspace = filepath.Join(filepath.Dir(s.dir), "worktrees", testTreeID+"-"+owner.ID)
	if err := os.MkdirAll(owner.Workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(owner.Workspace, "draft")
	if err := os.WriteFile(dirty, []byte("uncommitted"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(created, expected, id string) bool {
		if id == owner.WorkspaceID {
			return created == owner.Workspace && expected == owner.Workspace
		}
		return rootCheck(created, expected, id)
	}
	leaf := owner
	leaf.ID, leaf.ParentID, leaf.Kind = NewID(), owner.ID, "reviewer"
	absent := leaf
	absent.ID, absent.AllowMissing = NewID(), true
	create := func(ref NativeDeleteRef) {
		t.Helper()
		if _, err := s.CreateChild(ctx, ref.ID, Session{ParentID: ref.ParentID, Kind: ref.Kind, Workspace: ref.Workspace}); err != nil {
			t.Fatal(err)
		}
	}
	create(owner)
	create(leaf)
	targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{root, owner, leaf, absent}, check)
	if err != nil || len(targets) != 3 {
		t.Fatalf("preflight: %+v, %v", targets, err)
	}
	pending := nativePending(t, log)
	moveTestTreeForNativeDelete(t, log, pending)
	create(absent) // Absence at preflight grants no authority over a later object.
	unrelated := readTreeTestFiles(t, s.sessionDir(absent.ID))
	blocked := filepath.Join(s.sessionDir(owner.ID), "extra")
	if err := os.WriteFile(blocked, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	retry := func() error { return log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check) }
	if retry() == nil || string(readTestFile(t, blocked)) != "keep" {
		t.Fatal("continued past an unexpected file")
	}
	if _, err := os.Stat(s.sessionDir(root.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first target was not cleaned: %v", err)
	}
	getTestSession(t, s, leaf.ID)
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := retry(); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if _, err := os.Stat(s.sessionDir(target.Ref.ID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target %s remained: %v", target.Ref.ID, err)
		}
	}
	assertTreeFilesUnchanged(t, s.sessionDir(absent.ID), unrelated)
	if string(readTestFile(t, dirty)) != "uncommitted" {
		t.Fatal("worktree changed")
	}
}

func TestNativeDeleteLocksAndUnexpectedObjects(t *testing.T) {
	log, s, ref, check := nativeDeleteFixture(t)
	dir := s.sessionDir(ref.ID)
	checkRef := func() error {
		_, err := log.preflightNativeDelete(t.Context(), []NativeDeleteRef{ref}, check)
		return err
	}
	before := readTreeTestFiles(t, dir)
	for _, name := range []string{lockName, ioLockName} {
		lock, err := lockIO(t.Context(), filepath.Join(dir, name), false)
		if err != nil {
			t.Fatal(err)
		}
		err = checkRef()
		if releaseErr := unlockFile(lock); !errors.Is(err, ErrBusy) || releaseErr != nil {
			t.Fatalf("%s: preflight %v, unlock %v", name, err, releaseErr)
		}
		assertTreeFilesUnchanged(t, dir, before)
		if err := checkRef(); err != nil {
			t.Fatal(err)
		}
	}
	extra := filepath.Join(dir, "export.txt")
	if err := os.WriteFile(extra, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if checkRef() == nil || string(readTestFile(t, extra)) != "keep" {
		t.Fatal("accepted or changed an unexpected file")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, metaName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if checkRef() == nil {
		t.Fatal("accepted a directory as meta.json")
	}
}

func TestNativeDeleteRejectsLinks(t *testing.T) {
	for i, name := range []string{"session", "native-sessions", "v2", "platform", "config"} {
		t.Run(name, func(t *testing.T) {
			log, s, ref, check := nativeDeleteFixture(t)
			path := s.sessionDir(ref.ID)
			for range i {
				path = filepath.Dir(path)
			}
			outside := filepath.Join(t.TempDir(), "outside")
			if err := log.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, outside); err != nil {
				t.Fatal(err)
			}
			linkTreeInputDir(t, outside, path)
			if _, err := log.preflightNativeDelete(t.Context(), []NativeDeleteRef{ref}, check); err == nil {
				t.Fatalf("accepted linked directory %s", name)
			}
		})
	}
	for _, name := range []string{lockName, ioLockName, logName, metaName} {
		for _, kind := range []string{"hardlink", "symlink"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				log, s, ref, check := nativeDeleteFixture(t)
				path, outside := filepath.Join(s.sessionDir(ref.ID), name), filepath.Join(t.TempDir(), name)
				before := readTestFile(t, path)
				if err := os.Rename(path, outside); err != nil {
					t.Fatal(err)
				}
				if kind == "symlink" {
					linkTreeInputFile(t, outside, path)
				} else if err := os.Link(outside, path); err != nil {
					t.Fatal(err)
				}
				if _, err := log.preflightNativeDelete(t.Context(), []NativeDeleteRef{ref}, check); err == nil {
					t.Fatal("accepted linked object")
				}
				if !bytes.Equal(before, readTestFile(t, outside)) {
					t.Fatal("external file changed")
				}
			})
		}
	}
}

func TestNativeDeleteRetryAfterMove(t *testing.T) {
	ctx := t.Context()
	log, s, ref, check := nativeDeleteFixture(t)
	src := s.sessionDir(ref.ID)
	before := readTreeTestFiles(t, src)
	targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{ref}, check)
	if err != nil {
		t.Fatal(err)
	}
	pending := nativePending(t, log)
	moveTestTreeForNativeDelete(t, log, pending)
	dst := filepath.Join(pending, "native-"+sessionKey(ref.ID))
	fault := errors.New("injected sync failure")
	log.syncDirectory = func(string) error { return fault }
	if err := log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check); !errors.Is(err, fault) {
		t.Fatalf("expected sync failure after move: %v", err)
	}
	assertTreeFilesUnchanged(t, dst, before)
	if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("still live: %v", err)
	}

	// Reopen with just the caller's confirmed list. A static hard link in
	// the pending object must block even after the original move succeeded.
	log = openObjectStore(t, filepath.Dir(filepath.Dir(filepath.Dir(s.dir))))
	retry := func() error { return log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check) }
	outside := filepath.Join(t.TempDir(), "linked")
	if err := os.Link(filepath.Join(dst, logName), outside); err != nil {
		t.Fatal(err)
	}
	if retry() == nil || !bytes.Equal(readTestFile(t, outside), before[logName]) {
		t.Fatal("did not protect a newly linked file")
	}
	assertTreeFilesUnchanged(t, dst, before)
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{metaName, ioLockName, lockName} {
		if err := os.Remove(filepath.Join(dst, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := retry(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial directory remains: %v", err)
	}
}

func TestNativeDeleteRechecksAuthorization(t *testing.T) {
	ctx := t.Context()
	log, s, ref, check := nativeDeleteFixture(t)
	targets, err := log.preflightNativeDelete(ctx, []NativeDeleteRef{ref}, check)
	if err != nil {
		t.Fatal(err)
	}
	pending := nativePending(t, log)
	moveTestTreeForNativeDelete(t, log, pending)
	src := s.sessionDir(ref.ID)
	dst := filepath.Join(pending, "native-"+sessionKey(ref.ID))
	cleanup := func() error { return log.cleanupNativeDelete(ctx, testTreeID, pending, targets, check) }
	before := readTreeTestFiles(t, src)
	if err := os.Mkdir(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if cleanup() == nil || renameDirExclusive(src, dst) == nil {
		t.Fatal("overwrote an existing destination")
	}
	assertTreeFilesUnchanged(t, src, before)
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	lock, err := lockFile(filepath.Join(src, lockName))
	if err != nil {
		t.Fatal(err)
	}
	err = cleanup()
	if releaseErr := unlockFile(lock); !errors.Is(err, ErrBusy) || releaseErr != nil {
		t.Fatalf("cleanup while busy: %v, %v", err, releaseErr)
	}
	assertTreeFilesUnchanged(t, src, before)
	if err := log.cleanupNativeDelete(ctx, testTreeID, pending, targets, func(string, string, string) bool {
		return false
	}); err == nil {
		t.Fatal("skipped directory identity check")
	}
	assertTreeFilesUnchanged(t, src, before)
	replacement := getTestSession(t, s, ref.ID)
	replacement.CreatedAt = "2001-01-01T00:00:00Z"
	if err := os.WriteFile(filepath.Join(src, logName), testEventLine(t, newCreateEvent(replacement)), 0o600); err != nil {
		t.Fatal(err)
	}
	before = readTreeTestFiles(t, src)
	if cleanup() == nil {
		t.Fatal("accepted a replacement with the same binding")
	}
	assertTreeFilesUnchanged(t, src, before)
}

func TestNativeDeleteMemoryBatch(t *testing.T) {
	ctx := t.Context()
	workspace := filepath.Join(t.TempDir(), "not-on-disk")
	s := NewMemory()
	defer s.Close()
	check := func(actual, expected, id string) bool {
		return actual == workspace && expected == workspace && id == "memory"
	}
	root := createTestSession(t, s, Session{Workspace: workspace})
	token := acquireTestTurn(t, s, root.ID)
	appendTestRecord(t, s, root.ID, token, providerapi.Message{Role: providerapi.RoleUser, Content: "normal title"}, providerapi.Usage{})
	if err := s.Release(ctx, root.ID, token); err != nil {
		t.Fatal(err)
	}
	rootRef := NativeDeleteRef{ID: root.ID, Kind: root.Kind, Workspace: workspace, WorkspaceID: "memory"}
	child := rootRef
	child.ID, child.ParentID = NewID(), testTreeID
	item := Session{ParentID: testTreeID, Workspace: workspace}
	if _, err := s.CreateChild(ctx, child.ID, item); err != nil {
		t.Fatal(err)
	}
	other := NewMemory()
	defer other.Close()
	if _, err := other.CreateChild(ctx, child.ID, item); err != nil {
		t.Fatal(err)
	}
	occupied := child
	occupied.ID, occupied.AllowMissing, item.Title = NewID(), true, "occupied"
	if _, err := s.CreateChild(ctx, occupied.ID, item); err != nil {
		t.Fatal(err)
	}
	called := 0
	remove := func() error { called++; return nil }
	refs := []NativeDeleteRef{rootRef, child}
	bad := child
	bad.ParentID = root.ID
	missing := child
	missing.ID = NewID()
	for _, ref := range []NativeDeleteRef{bad, missing, occupied} {
		if err := s.DeleteMemoryNative(ctx, []NativeDeleteRef{rootRef, ref}, check, remove); err == nil || called != 0 {
			t.Fatalf("accepted invalid batch: %v", err)
		}
		getTestSession(t, s, root.ID)
	}
	token = acquireTestTurn(t, s, child.ID)
	if err := s.DeleteMemoryNative(ctx, refs, check, remove); !errors.Is(err, ErrBusy) || called != 0 {
		t.Fatalf("accepted busy child: %v", err)
	}
	if err := s.Release(ctx, child.ID, token); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMemoryNative(ctx, refs, check, func() error { return ErrTreeSeqConflict }); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("lost tree conflict: %v", err)
	}
	getTestSession(t, s, root.ID)
	getTestSession(t, s, child.ID)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.DeleteMemoryNative(cancelled, refs, check, remove); !errors.Is(err, context.Canceled) || called != 0 {
		t.Fatalf("cancelled: %v", err)
	}
	missing.AllowMissing = true
	if err := s.DeleteMemoryNative(ctx, append(refs, missing), check, remove); err != nil || called != 1 {
		t.Fatalf("batch deletion: removed=%d, err=%v", called, err)
	}
	for _, ref := range refs {
		if _, err := s.Get(ctx, ref.ID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("remaining session %s: %v", ref.ID, err)
		}
	}
	getTestSession(t, s, occupied.ID)
	getTestSession(t, other, child.ID)
	disk := openTestStore(t, workspace)
	if err := disk.DeleteMemoryNative(ctx, refs, check, remove); !errors.Is(err, ErrInvalidTreeInput) || called != 1 {
		t.Fatalf("accepted a persistent store: %v", err)
	}
	if _, err := os.Lstat(workspace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory deletion created files: %v", err)
	}
}
