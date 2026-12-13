package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func deleteTestMedia(t *testing.T, log *TreeLog, workspaceID, treeID string) string {
	t.Helper()
	dir := filepath.Dir(log.dir)
	for _, part := range []string{"media", fmt.Sprintf("%x", sha256.Sum256([]byte(workspaceID))), treeID} {
		dir = filepath.Join(dir, part)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			if err := mkdirTreeInputs(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := filepath.Join(dir, NewID())
	if err := publishTreeInputFile(path, []byte("private copy")); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireDeleteAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected object %s: %v", path, err)
		}
	}
}

func deleteTestStagedTree(t *testing.T, pending string) string {
	t.Helper()
	receipt := readTestFile(t, pending+".json")
	return filepath.Join(pending, fmt.Sprintf("tree-%x", sha256.Sum256(receipt)))
}

func TestTreeDeleteRestartAndVisibility(t *testing.T) {
	ctx := t.Context()
	log, store, ref, check := nativeDeleteFixture(t)
	dir := filepath.Join(log.dir, testTreeID)
	config := filepath.Dir(filepath.Dir(filepath.Dir(log.dir)))
	pending := filepath.Join(log.dir, ".delete-"+testTreeID)
	input := testChildInput(t, 2, "private instruction")
	if _, err := appendTestInput(t, log, ctx, input); err != nil {
		t.Fatal(err)
	}
	appendTestBytes(t, filepath.Join(dir, logName), []byte("uncommitted tail"))
	media := deleteTestMedia(t, log, ref.WorkspaceID, testTreeID)
	unrelatedMedia := []string{
		deleteTestMedia(t, log, "other workspace", testTreeID),
		deleteTestMedia(t, log, ref.WorkspaceID, otherTestTreeID),
	}
	appendTestTree(t, log, otherTestTreeID, 0, "true")
	peerDir := filepath.Join(log.dir, otherTestTreeID)
	peerBefore := readTreeTestFiles(t, peerDir)
	peer := createTestSession(t, store, Session{Workspace: ref.Workspace})
	nativeBefore := readTreeTestFiles(t, store.sessionDir(peer.ID))
	nativeDir := store.sessionDir(ref.ID)
	creation := readTestFile(t, filepath.Join(nativeDir, logName))
	v2 := filepath.Dir(log.dir)
	keep := []string{
		filepath.Join(ref.Workspace, "export.png"),
		filepath.Join(ref.Workspace, ".git", "worktrees", "registration"),
		filepath.Join(v2, "worktrees", testTreeID+"-"+otherTestTreeID, "dirty"),
		filepath.Join(v2, "auth", "official", "session"),
		filepath.Join(v2, "logs", "diagnostic"),
	}
	for _, path := range keep {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeTreeTestPath(t, path, []byte("keep"))
	}
	optional := ref
	optional.ID, optional.ParentID, optional.AllowMissing = NewID(), testTreeID, true
	failure := errors.New("parent sync after move")
	log.syncDirectory = func(path string) error {
		if path == log.dir {
			if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
				if _, ok := log.fileIndexes.Load(testTreeID); ok {
					t.Fatal("moved tree remains indexed")
				}
				return failure
			}
		}
		return syncDir(path)
	}
	moved, err := log.StageTreeDelete(ctx, ref.WorkspaceID, testTreeID, 2, []NativeDeleteRef{ref, optional}, check)
	if !moved || !errors.Is(err, failure) {
		t.Fatalf("stage = %t, %v", moved, err)
	}
	requireDeleteAbsent(t, dir)
	checkPrivateTreeInput(t, pending, true)
	checkPrivateTreeInput(t, pending+".json", false)
	m, err := readDeleteManifest(pending, testTreeID)
	if err != nil || m.Head.Seq != 2 || m.WorkspaceID != ref.WorkspaceID ||
		!slices.Equal(m.Media, []string{filepath.Base(media)}) || !slices.Equal(m.Inputs, []string{input.ref.fileName()}) ||
		len(m.Native) != 1 || m.Native[0].Ref != ref || m.Native[0].CreateSHA256 != fmt.Sprintf("%x", sha256.Sum256(creation)) {
		t.Fatalf("unexpected deletion manifest: %+v, %v", m, err)
	}
	if _, err := log.OpenReplay(ctx, testTreeID, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replay of moved tree: %v", err)
	}
	if _, err := log.Append(ctx, testTreeID, 2, "example", []byte("true")); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("append to moved tree: %v", err)
	}
	if got, err := log.ReadTreeInput(ctx, input.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("read private body of moved tree: %v", err)
	}
	var visits []string
	partial, err := log.ScanTreeHeads(ctx, func(string, TreeEvent) (bool, error) { return true, nil },
		func(row TreeSummary, _ int64) { visits = append(visits, row.TreeID) })
	if err != nil || partial || !slices.Equal(visits, []string{otherTestTreeID}) {
		t.Fatalf("scan after move: %v, %t, %v", visits, partial, err)
	}

	log = openTestTreeLog(t, config)
	if found, err := log.FinishTreeDelete(ctx, "wrong", testTreeID, 1, check); found || err != nil {
		t.Fatalf("wrong workspace disclosed the head: %t, %v", found, err)
	}
	if found, err := log.FinishTreeDelete(ctx, ref.WorkspaceID, NewID(), 2, check); found || err != nil {
		t.Fatalf("wrong tree: %t, %v", found, err)
	}
	if found, err := log.FinishTreeDelete(ctx, ref.WorkspaceID, testTreeID, 1, check); found || !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("wrong head: %t, %v", found, err)
	}
	if _, err := store.CreateChild(ctx, optional.ID, Session{Workspace: ref.Workspace, ParentID: testTreeID, Kind: ref.Kind}); err != nil {
		t.Fatal(err)
	}
	getTestSession(t, store, ref.ID)
	receipt := readTestFile(t, pending+".json")
	if string(readTestFile(t, media)) != "private copy" {
		t.Fatal("wrong requests affected private data")
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	log.syncDirectory = func(path string) error {
		if path == filepath.Dir(filepath.Dir(media)) {
			cancel()
		}
		return syncDir(path)
	}
	if found, err := log.FinishTreeDelete(interrupted, ref.WorkspaceID, testTreeID, 2, check); !found || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted cleanup = %t, %v", found, err)
	}
	requireDeleteAbsent(t, nativeDir, filepath.Dir(media), dir)
	if !bytes.Equal(receipt, readTestFile(t, pending+".json")) ||
		string(readTestFile(t, filepath.Join(deleteTestStagedTree(t, pending), "inputs", input.ref.fileName()))) != input.text {
		t.Fatal("lost retry evidence or removed a body after cancellation")
	}
	log = openTestTreeLog(t, config)
	for _, want := range []bool{true, false} {
		if found, err := log.FinishTreeDelete(ctx, ref.WorkspaceID, testTreeID, 2, check); found != want || err != nil {
			t.Fatalf("restart cleanup = %t, %v, want %t", found, err, want)
		}
	}
	requireDeleteAbsent(t, pending, pending+".json", dir, nativeDir, media)
	assertTreeFilesUnchanged(t, peerDir, peerBefore)
	assertTreeFilesUnchanged(t, store.sessionDir(peer.ID), nativeBefore)
	getTestSession(t, store, optional.ID)
	for _, path := range unrelatedMedia {
		if string(readTestFile(t, path)) != "private copy" {
			t.Fatalf("changed another private copy: %s", path)
		}
	}
	for _, path := range keep {
		if string(readTestFile(t, path)) != "keep" {
			t.Fatalf("changed unrelated file: %s", path)
		}
	}
}

func TestTreeDeleteBeforeMove(t *testing.T) {
	for _, test := range []string{"head", "busy", "Native busy", "ownership", "workspace", "sync", "cancel", "occupied"} {
		t.Run(test, func(t *testing.T) {
			log, store, ref, check := nativeDeleteFixture(t)
			dir := filepath.Join(log.dir, testTreeID)
			pending := filepath.Join(log.dir, ".delete-"+testTreeID)
			before, native := readTreeTestFiles(t, dir), readTreeTestFiles(t, store.sessionDir(ref.ID))
			media := deleteTestMedia(t, log, ref.WorkspaceID, testTreeID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			head, bad, id := int64(1), ref, ref.WorkspaceID
			var lock *os.File
			var want, err error
			switch test {
			case "head":
				head, want = 2, ErrTreeSeqConflict
			case "busy":
				log.lockTimeout = 20 * time.Millisecond
				lock, err = lockFile(filepath.Join(dir, ioLockName))
				want = context.DeadlineExceeded
			case "Native busy":
				lock, err = lockFile(filepath.Join(store.sessionDir(ref.ID), lockName))
				want = ErrBusy
			case "ownership":
				bad.Kind, want = "wrong", ErrTreeCorrupt
			case "workspace":
				id, want = "wrong", ErrTreeCorrupt
			case "sync":
				want = errors.New("before move")
				log.syncDirectory = func(string) error { return want }
			case "cancel":
				want = context.Canceled
				log.syncDirectory = func(string) error { cancel(); return nil }
			case "occupied":
				err = mkdirTreeInputs(pending)
				writeTreeTestPath(t, filepath.Join(pending, "keep"), []byte("keep"))
			}
			if err != nil {
				t.Fatal(err)
			}
			moved, err := log.StageTreeDelete(ctx, id, testTreeID, head, []NativeDeleteRef{bad}, check)
			if lock != nil {
				if releaseErr := unlockFile(lock); releaseErr != nil {
					t.Fatal(releaseErr)
				}
			}
			if moved || err == nil || want != nil && !errors.Is(err, want) {
				t.Fatalf("stage = %t, %v, want %v", moved, err, want)
			}
			assertTreeFilesUnchanged(t, dir, before)
			assertTreeFilesUnchanged(t, store.sessionDir(ref.ID), native)
			if string(readTestFile(t, media)) != "private copy" {
				t.Fatal("lost media before move")
			}
			requireDeleteAbsent(t, pending+".json")
			if test == "occupied" {
				assertTreeFilesUnchanged(t, pending, map[string][]byte{"keep": []byte("keep")})
				return
			}
			requireDeleteAbsent(t, pending)
			log.syncDirectory = syncDir
			if moved, err := log.StageTreeDelete(t.Context(), ref.WorkspaceID, testTreeID, 1, []NativeDeleteRef{ref}, check); !moved || err != nil {
				t.Fatalf("retry = %t, %v", moved, err)
			}
			if found, err := log.FinishTreeDelete(t.Context(), ref.WorkspaceID, testTreeID, 1, check); !found || err != nil {
				t.Fatalf("finish retry = %t, %v", found, err)
			}
		})
	}
}

func TestTreeDeleteResumeAfterPartialRemoval(t *testing.T) {
	for _, step := range []string{"move", "log", "tree", "receipt"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			config := t.TempDir()
			log := openTestTreeLog(t, config)
			finish := func() (bool, error) { return log.FinishTreeDelete(ctx, "w", testTreeID, 1, nil) }
			if found, err := finish(); found || err != nil {
				t.Fatalf("empty root = %t, %v", found, err)
			}
			requireDeleteAbsent(t, filepath.Join(config, "platform"))
			if _, err := appendTestInput(t, log, ctx, testTreeInput(t, "private")); err != nil {
				t.Fatal(err)
			}
			pending := filepath.Join(log.dir, ".delete-"+testTreeID)
			live := filepath.Join(log.dir, testTreeID)
			fault := errors.New("directory sync failed")
			log.syncDirectory = func(path string) error {
				staged := deleteTestStagedTree(t, pending)
				_, liveErr := os.Lstat(live)
				_, treeErr := os.Lstat(staged)
				_, pendingErr := os.Lstat(pending)
				if step == "move" && path == pending && errors.Is(liveErr, os.ErrNotExist) ||
					step == "log" && path == staged ||
					step == "tree" && path == pending && errors.Is(liveErr, os.ErrNotExist) && errors.Is(treeErr, os.ErrNotExist) ||
					step == "receipt" && path == log.dir && errors.Is(pendingErr, os.ErrNotExist) {
					return fault
				}
				return syncDir(path)
			}
			moved, err := log.StageTreeDelete(ctx, "w", testTreeID, 1, nil, nil)
			if !moved || step != "move" && err != nil {
				t.Fatalf("stage = %t, %v", moved, err)
			}
			if err == nil {
				var found bool
				found, err = finish()
				if !found {
					t.Fatal("missing pending deletion")
				}
			}
			if !errors.Is(err, fault) {
				t.Fatalf("expected interrupted deletion, got %v", err)
			}
			requireDeleteAbsent(t, live)
			checkPrivateTreeInput(t, pending+".json", false)
			log = openTestTreeLog(t, config)
			if found, err := finish(); !found || err != nil {
				t.Fatalf("resume = %t, %v", found, err)
			}
			requireDeleteAbsent(t, live, pending, pending+".json", filepath.Join(filepath.Dir(log.dir), "media"))
		})
	}
}

func TestTreeDeletePreparedButLive(t *testing.T) {
	ctx := t.Context()
	config := t.TempDir()
	log := openTestTreeLog(t, config)
	appendTestTree(t, log, testTreeID, 0, "null")
	dir := filepath.Join(log.dir, testTreeID)
	pending := filepath.Join(log.dir, ".delete-"+testTreeID)
	var receipt []byte
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	log.syncDirectory = func(path string) error {
		if path == pending {
			receipt = readTestFile(t, pending+".json")
			cancel()
		}
		return syncDir(path)
	}
	if moved, err := log.StageTreeDelete(canceled, "w", testTreeID, 1, nil, nil); moved || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled stage = %t, %v", moved, err)
	}
	// Simulate process loss just before rename. The tree remains live and
	// may even advance. The stale receipt alone must not authorize anything.
	if err := publishTreeInputFile(pending+".json", receipt); err != nil {
		t.Fatal(err)
	}
	if err := mkdirTreeInputs(pending); err != nil {
		t.Fatal(err)
	}
	log = openTestTreeLog(t, config)
	if found, err := log.FinishTreeDelete(ctx, "w", testTreeID, 1, nil); found || err != nil {
		t.Fatalf("cleanup of live tree = %t, %v", found, err)
	}
	appendTestTree(t, log, testTreeID, 1, "true")
	if moved, err := log.StageTreeDelete(ctx, "w", testTreeID, 2, nil, nil); !moved || err != nil {
		t.Fatalf("new stage = %t, %v", moved, err)
	}
	requireDeleteAbsent(t, dir)
	if found, err := log.FinishTreeDelete(ctx, "w", testTreeID, 2, nil); !found || err != nil {
		t.Fatalf("cleanup after retry = %t, %v", found, err)
	}
}

func TestTreeDeleteRejectsBadManifest(t *testing.T) {
	ctx := t.Context()
	log, store, ref, check := nativeDeleteFixture(t)
	media := deleteTestMedia(t, log, ref.WorkspaceID, testTreeID)
	if moved, err := log.StageTreeDelete(ctx, ref.WorkspaceID, testTreeID, 1, []NativeDeleteRef{ref}, check); !moved || err != nil {
		t.Fatalf("stage = %t, %v", moved, err)
	}
	pending := filepath.Join(log.dir, ".delete-"+testTreeID)
	receipt := readTestFile(t, pending+".json")
	native := readTreeTestFiles(t, store.sessionDir(ref.ID))
	dir := deleteTestStagedTree(t, pending)
	staged := readTreeTestFiles(t, dir)
	other := createTestSession(t, store, Session{Workspace: ref.Workspace, Kind: ref.Kind})
	otherDir := store.sessionDir(other.ID)
	otherBefore := readTreeTestFiles(t, otherDir)
	finish := func() (bool, error) { return log.FinishTreeDelete(ctx, ref.WorkspaceID, testTreeID, 1, check) }
	for _, test := range []string{"checksum", "duplicate", "tree", "head", "target", "creation", "media", "input", "foreign native"} {
		t.Run(test, func(t *testing.T) {
			writeTreeTestPath(t, pending+".json", receipt)
			m, err := readDeleteManifest(pending, testTreeID)
			if err != nil {
				t.Fatal(err)
			}
			switch test {
			case "tree":
				m.TreeID = otherTestTreeID
			case "head":
				m.Head.End++
			case "target":
				m.Native[0].Ref.ID = "../outside"
			case "creation":
				m.Native[0].CreateSHA256 = treeInputDigest([]byte("different generation"))
			case "media":
				m.Media = []string{NewID()}
			case "input":
				m.Inputs = []string{"../outside"}
			case "foreign native":
				// A canonical envelope and a real creation digest do not
				// authorize an extra session in the same workspace.
				target := m.Native[0]
				target.Ref.ID = other.ID
				target.CreateSHA256 = treeInputDigest(otherBefore[logName])
				m.Native = append(m.Native, target)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if test == "duplicate" {
				raw = append([]byte(`{"Media":null,`), raw[1:]...)
			}
			data := encodeTreeEnvelope("delete", raw)
			if test == "checksum" {
				data = bytes.Replace(data, []byte(ref.ID), []byte(NewID()), 1)
			}
			writeTreeTestPath(t, pending+".json", data)
			if _, err := finish(); err == nil {
				t.Fatal("accepted damaged authorization")
			}
			assertTreeFilesUnchanged(t, store.sessionDir(ref.ID), native)
			assertTreeFilesUnchanged(t, dir, staged)
			assertTreeFilesUnchanged(t, otherDir, otherBefore)
			if string(readTestFile(t, media)) != "private copy" {
				t.Fatal("removed media on invalid authorization")
			}
		})
	}
	writeTreeTestPath(t, pending+".json", receipt)
	if found, err := finish(); !found || err != nil {
		t.Fatalf("valid authorization = %t, %v", found, err)
	}
}

func TestTreeDeleteRejectsUnsafeObjects(t *testing.T) {
	for _, staged := range []bool{false, true} {
		cases := []string{"tree", "inputs", "media", "workspace", "copies", "log link", "input link", "media link",
			"extra", "extra input", "extra media", "public input", "public media"}
		if staged {
			cases = append(cases, "pending", "manifest link", "public manifest", "new input", "new media", "different tree", "missing tree", "missing pending")
		} else {
			cases = append(cases, "trees", "platform", "config", "v2")
		}
		for _, test := range cases {
			t.Run(fmt.Sprintf("staged-%t/%s", staged, test), func(t *testing.T) {
				ctx := t.Context()
				log, store, ref, check := nativeDeleteFixture(t)
				in := testChildInput(t, 2, "body")
				if _, err := appendTestInput(t, log, ctx, in); err != nil {
					t.Fatal(err)
				}
				media := deleteTestMedia(t, log, ref.WorkspaceID, testTreeID)
				pending := filepath.Join(log.dir, ".delete-"+testTreeID)
				dir := filepath.Join(log.dir, testTreeID)
				stage := func() (bool, error) {
					return log.StageTreeDelete(ctx, ref.WorkspaceID, testTreeID, 2, []NativeDeleteRef{ref}, check)
				}
				native := readTreeTestFiles(t, store.sessionDir(ref.ID))
				if staged {
					if moved, err := stage(); !moved || err != nil {
						t.Fatalf("stage = %t, %v", moved, err)
					}
					dir = deleteTestStagedTree(t, pending)
				}
				inputs := filepath.Join(dir, "inputs")
				body := filepath.Join(inputs, in.ref.fileName())
				copies := filepath.Dir(media)
				key := filepath.Dir(copies)
				v2 := filepath.Dir(log.dir)
				outside := filepath.Join(t.TempDir(), "outside")
				linked := map[string]string{
					"config": filepath.Dir(filepath.Dir(v2)), "platform": filepath.Dir(v2), "v2": v2, "trees": log.dir,
					"pending": pending, "tree": dir, "inputs": inputs, "media": filepath.Dir(key), "workspace": key, "copies": copies,
				}
				var extra string
				switch test {
				case "log link", "input link", "media link", "manifest link":
					paths := map[string]string{"log link": filepath.Join(dir, logName), "input link": body,
						"media link": media, "manifest link": pending + ".json"}
					if err := os.Link(paths[test], outside); err != nil {
						t.Fatal(err)
					}
				case "public input", "public media", "public manifest":
					paths := map[string]string{"public input": body, "public media": media, "public manifest": pending + ".json"}
					widenTreeInputAccess(t, paths[test], false)
				case "extra", "extra input", "extra media", "new input", "new media":
					extra = map[string]string{"extra": filepath.Join(dir, "unknown"), "extra input": filepath.Join(inputs, "export"),
						"extra media": filepath.Join(copies, "other.png"), "new input": filepath.Join(inputs, sessionKey(NewID())),
						"new media": filepath.Join(copies, NewID())}[test]
					if err := publishTreeInputFile(extra, []byte("keep")); err != nil {
						t.Fatal(err)
					}
				case "different tree":
					appendTestTree(t, log, otherTestTreeID, 0, "true")
					appendTestTree(t, log, otherTestTreeID, 1, "null")
					if err := os.Rename(dir, outside); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(filepath.Join(log.dir, otherTestTreeID), dir); err != nil {
						t.Fatal(err)
					}
					body = filepath.Join(outside, "inputs", in.ref.fileName())
				case "missing tree", "missing pending":
					path := dir
					if test == "missing pending" {
						path = pending
					}
					if err := os.Rename(path, outside); err != nil {
						t.Fatal(err)
					}
					body = filepath.Join(outside, "inputs", in.ref.fileName())
					if test == "missing pending" {
						body = filepath.Join(outside, filepath.Base(dir), "inputs", in.ref.fileName())
					}
				default:
					path := linked[test]
					if err := os.Rename(path, outside); err != nil {
						t.Fatal(err)
					}
					linkTreeInputDir(t, outside, path)
				}
				if staged {
					if _, err := log.FinishTreeDelete(ctx, ref.WorkspaceID, testTreeID, 2, check); err == nil {
						t.Fatal("continued through an unsafe object")
					}
				} else if moved, err := stage(); moved || err == nil {
					t.Fatalf("unsafe stage = %t, %v", moved, err)
				}
				assertTreeFilesUnchanged(t, store.sessionDir(ref.ID), native)
				if string(readTestFile(t, media)) != "private copy" || string(readTestFile(t, body)) != in.text ||
					extra != "" && string(readTestFile(t, extra)) != "keep" {
					t.Fatal("changed private or unrelated files")
				}
			})
		}
	}
}

func TestTreeDeleteMemory(t *testing.T) {
	ctx := t.Context()
	config := t.TempDir()
	t.Chdir(config)
	t.Setenv("STARSCODE_HOME", config)
	log, store := NewMemoryTreeLog(), NewMemory()
	defer store.Close()
	in := testTreeInput(t, "private body")
	if _, err := appendTestInput(t, log, ctx, in); err != nil {
		t.Fatal(err)
	}
	appendTestTree(t, log, otherTestTreeID, 0, "true")
	item := createTestSession(t, store, Session{Workspace: filepath.Join(config, "not-created")})
	ref := NativeDeleteRef{ID: item.ID, Kind: item.Kind, Workspace: item.Workspace, WorkspaceID: "memory"}
	check := func(actual, expected, id string) bool {
		return actual == item.Workspace && expected == actual && id == ref.WorkspaceID
	}
	remove := func(ctx context.Context, head int64) error {
		return store.DeleteMemoryNative(ctx, []NativeDeleteRef{ref}, check, func() error {
			return log.DeleteMemoryTree(ctx, testTreeID, head)
		})
	}
	if err := remove(ctx, 2); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("wrong head: %v", err)
	}
	value, _ := log.memory.Load(testTreeID)
	tree := value.(*memoryTree)
	log.lockTimeout = 20 * time.Millisecond
	tree.sem <- struct{}{}
	err := remove(ctx, 1)
	<-tree.sem
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("busy tree: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := log.DeleteMemoryTree(canceled, testTreeID, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled removal: %v", err)
	}
	if got, err := log.ReadTreeInput(ctx, in.Ref()); got != in.text || err != nil {
		t.Fatalf("original body missing: %v", err)
	}
	getTestSession(t, store, ref.ID)
	if err := remove(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := log.FirstEvent(ctx, testTreeID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted tree visible: %v", err)
	}
	if _, err := store.Get(ctx, ref.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted Native visible: %v", err)
	}
	if got, err := log.ReadTreeInput(ctx, in.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("deleted input visible: %v", err)
	}
	if err := log.DeleteMemoryTree(ctx, testTreeID, 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second removal: %v", err)
	}
	assertTreePayloads(t, log, otherTestTreeID, 0, "true")
	if _, err := log.StageTreeDelete(ctx, "w", otherTestTreeID, 1, nil, nil); !errors.Is(err, ErrInvalidTreeInput) {
		t.Fatalf("staged a memory tree: %v", err)
	}
	if _, err := log.FinishTreeDelete(ctx, "w", otherTestTreeID, 1, nil); !errors.Is(err, ErrInvalidTreeInput) {
		t.Fatalf("used a disk manifest from a memory log: %v", err)
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected disk access: %v, %v", entries, err)
	}
}

func TestTreeDeleteQueuedMemoryAppend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := NewMemoryTreeLog()
		appendTestTree(t, log, testTreeID, 0, "true")
		value, _ := log.memory.Load(testTreeID)
		tree := value.(*memoryTree)
		tree.sem <- struct{}{}
		done := make(chan error, 1)
		go func() {
			_, err := log.Append(t.Context(), testTreeID, 1, "example", []byte("null"))
			done <- err
		}()
		synctest.Wait()
		// Reproduce the detach while the writer is queued for this exact
		// generation. A new tree with the same ID cannot accept that write.
		if !log.memory.CompareAndDelete(testTreeID, tree) {
			t.Fatal("failed to detach original")
		}
		appendTestTree(t, log, testTreeID, 0, "false")
		<-tree.sem
		if err := <-done; !errors.Is(err, ErrTreeSeqConflict) {
			t.Fatalf("queued writer acknowledged a detached commit: %v", err)
		}
		assertTreePayloads(t, log, testTreeID, 0, "false")
	})
}
