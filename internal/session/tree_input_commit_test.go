package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func testChildInput(t *testing.T, seq int64, text string) TreeInput {
	t.Helper()
	in, err := NewTreeInput(testTreeID, otherTestTreeID, strings.Repeat("a", 32), seq, text)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

type testAdmissionPayload struct {
	Input struct {
		Ref TreeInputRef `json:"ref"`
	} `json:"input"`
}

func testInputPayload(t *testing.T, in TreeInput) json.RawMessage {
	t.Helper()
	var p testAdmissionPayload
	p.Input.Ref = in.Ref()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func appendTestInput(t *testing.T, log *SQLiteStore, ctx context.Context, in TreeInput) (TreeEvent, error) {
	t.Helper()
	typ := "run.started"
	if in.ref.TaskID != testTreeID {
		typ = "task.admitted"
	}
	return appendObjectEvent(log, WithTreeInput(ctx, in), testTreeID, in.ref.AdmissionSeq-1, typ, testInputPayload(t, in))
}

func checkCommittedInput(t *testing.T, log *SQLiteStore, row TreeEvent, want TreeInput) {
	t.Helper()
	var p testAdmissionPayload
	if row.Seq != want.ref.AdmissionSeq || !bytes.Equal(row.Payload, testInputPayload(t, want)) ||
		json.Unmarshal(row.Payload, &p) != nil || p.Input.Ref != want.Ref() {
		t.Fatalf("wrong admission at sequence %d", row.Seq)
	}
	if got, err := log.ReadTreeInput(t.Context(), p.Input.Ref); err != nil || got != want.text {
		t.Fatalf("read %d bytes for sequence %d, want %d: %v", len(got), row.Seq, len(want.text), err)
	}
}

func TestTreeInputCommitReplay(t *testing.T) {
	config := t.TempDir()
	log := openObjectStore(t, config)
	root := testTreeInput(t, strings.Repeat("中\n<>&\"", MaxTreeInputBytes/8))
	inputs := []TreeInput{root, testChildInput(t, 2, "第一次"), testChildInput(t, 3, "第二次")}
	for _, in := range inputs {
		row, err := appendTestInput(t, log, t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		checkCommittedInput(t, log, row, in)
	}
	reopened := openObjectStore(t, config)
	page, err := reopened.ReadEvents(t.Context(), testTreeID, 1, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != len(inputs) {
		t.Fatalf("replayed %d admissions", len(page))
	}
	for i, row := range page {
		checkCommittedInput(t, reopened, row, inputs[i])
	}
	path := filepath.Join(log.dir, testTreeID, "inputs", root.ref.fileName())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.ReadTreeInput(t.Context(), root.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("missing body returned %d bytes, %v", len(got), err)
	}
}

func TestTreeInputCommitChecksBeforePublication(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *SQLiteStore) {
		ctx := t.Context()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		root := testTreeInput(t, "private body")
		bad := root
		bad.text = "changed body"
		child := testChildInput(t, 2, "child")
		oversize := json.RawMessage(`"` + strings.Repeat("&", treeMaxLineBytes) + `"`)
		reject := func(ctx context.Context, in TreeInput, expected int64, typ string, data json.RawMessage, want error) {
			t.Helper()
			row, err := appendObjectEvent(log, WithTreeInput(ctx, in), testTreeID, expected, typ, data)
			if row.Seq != 0 || !errors.Is(err, want) || in.text != "" && strings.Contains(err.Error(), in.text) {
				t.Fatalf("%s after %d returned seq %d, %v, want %v", typ, expected, row.Seq, err, want)
			}
		}
		raw := testInputPayload(t, root)
		reject(canceled, root, 0, "run.started", raw, context.Canceled)
		reject(ctx, TreeInput{}, 0, "run.started", raw, ErrInvalidTreeInput)
		reject(ctx, bad, 0, "run.started", raw, ErrInvalidTreeInput)
		reject(ctx, root, 0, "run.started", oversize, ErrInvalidTreeInput)
		reject(ctx, testChildInput(t, 1, "first"), 0, "task.admitted", raw, ErrInvalidTreeInput)
		if _, err := log.FirstEvent(ctx, testTreeID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected first append published a tree: %v", err)
		}
		if _, err := appendObjectEvent(log, ctx, testTreeID, 0, "run.started", []byte("null")); err != nil {
			t.Fatal(err)
		}
		other := child
		other.ref.TreeID = otherTestTreeID
		root2 := root
		root2.ref.AdmissionSeq = 2
		raw = testInputPayload(t, child)
		reject(ctx, root, 0, "run.started", raw, ErrTreeSeqConflict)
		reject(ctx, other, 1, "task.admitted", raw, ErrInvalidTreeInput)
		reject(ctx, root, 1, "run.started", raw, ErrInvalidTreeInput)
		reject(ctx, root2, 1, "task.admitted", raw, ErrInvalidTreeInput)
		reject(ctx, child, 1, "run.started", raw, ErrInvalidTreeInput)
		reject(ctx, child, 1, "driver.event", raw, ErrInvalidTreeInput)
		reject(ctx, child, 1, "task.admitted", oversize, ErrInvalidTreeInput)
		reject(canceled, child, 1, "task.admitted", raw, context.Canceled)
		if row, err := log.GetTree(ctx, testTreeID); err != nil || row.HeadSeq != 1 {
			t.Fatal("failed admission changed head")
		}
		if got, err := log.ReadTreeInput(ctx, child.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("rejected body returned %d bytes, %v", len(got), err)
		}
		if got, err := log.ReadTreeInput(canceled, root.Ref()); got != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled read returned %d bytes, %v", len(got), err)
		}
	})
}

func TestTreeInputBeforeCommitInterrupted(t *testing.T) {
	log := openObjectStore(t, t.TempDir())
	in := testTreeInput(t, "private")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log.syncDirectory = func(path string) error {
		if filepath.Base(path) == "inputs" {
			if got, err := log.ReadTreeInput(t.Context(), in.Ref()); err != nil || got != in.text {
				t.Fatalf("input missing before commit: %v", err)
			}
			cancel()
		}
		return syncDir(path)
	}
	if _, err := appendTestInput(t, log, ctx, in); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := log.FirstEvent(t.Context(), testTreeID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published interrupted admission")
	}
	log.syncDirectory = syncDir
	retry := testTreeInput(t, "new attempt")
	row, err := appendTestInput(t, log, t.Context(), retry)
	if err != nil {
		t.Fatal(err)
	}
	checkCommittedInput(t, log, row, retry)
	wrong := row
	wrong.Payload = testInputPayload(t, in)
	if _, err := log.ConfirmEvent(t.Context(), testTreeID, wrong); !errors.Is(err, ErrTreeCommitUnknown) {
		t.Fatal("confirmed stale candidate")
	}
}

func TestTreeInputCommitMemoryIsolation(t *testing.T) {
	config := t.TempDir()
	t.Chdir(config)
	t.Setenv("STARSCODE_HOME", config)
	log, other := openTestSQLite(t, "", true), openTestSQLite(t, "", true)
	for _, pair := range [][2]TreeInput{
		{testTreeInput(t, "one"), testTreeInput(t, "two")},
		{testChildInput(t, 2, "three"), testChildInput(t, 2, "four")},
	} {
		start := make(chan struct{})
		done := make(chan testTreeAppendResult, 2)
		seq := pair[0].ref.AdmissionSeq
		typ := "run.started"
		if seq > 1 {
			typ = "task.admitted"
		}
		for _, in := range pair {
			ctx, payload := WithTreeInput(t.Context(), in), testInputPayload(t, in)
			go func() {
				<-start
				row, err := appendObjectEvent(log, ctx, testTreeID, seq-1, typ, payload)
				done <- testTreeAppendResult{row.Seq, err}
			}()
		}
		close(start)
		first, second := <-done, <-done
		if first.err != nil {
			first, second = second, first
		}
		if first.seq != seq || first.err != nil || second.seq != 0 || !errors.Is(second.err, ErrTreeSeqConflict) {
			t.Fatalf("competing inputs = %+v, %+v", first, second)
		}
		page, err := log.ReadPage(t.Context(), testTreeID, seq, seq, 1)
		if err != nil || len(page) != 1 {
			t.Fatalf("committed page = %d rows, %v", len(page), err)
		}
		winner, loser := pair[0], pair[1]
		if bytes.Equal(page[0].Payload, testInputPayload(t, loser)) {
			winner, loser = loser, winner
		}
		checkCommittedInput(t, log, page[0], winner)
		wrongRun := winner.Ref()
		wrongRun.RunID = testTreeID
		if got, err := log.ReadTreeInput(t.Context(), wrongRun); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("body escaped to another run: %v", err)
		}
		// The loser may leave immutable bytes but never a committed reference.
		if got, err := other.ReadTreeInput(t.Context(), winner.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("body escaped to another memory log: %v", err)
		}
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("memory log created %v, %v", entries, err)
	}
}

const testTreeID = "0123456789abcdef0123456789abcdef"
const otherTestTreeID = "abcdef0123456789abcdef0123456789"

type testTreeAppendResult struct {
	seq int64
	err error
}

func openObjectStore(t *testing.T, config string) *SQLiteStore {
	t.Helper()
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	return openTestSQLite(t, config, false)
}
func testTreeBackends(t *testing.T, test func(*testing.T, *SQLiteStore)) {
	t.Run("memory", func(t *testing.T) { test(t, openTestSQLite(t, "", true)) })
	t.Run("persistent", func(t *testing.T) { test(t, openObjectStore(t, t.TempDir())) })
}
func appendObjectEvent(db *SQLiteStore, ctx context.Context, id string, head int64, kind string, payload []byte) (TreeEvent, error) {
	d := testDelta(id, head, kind)
	if head == 0 && kind == "run.started" {
		d = testStart(id)
		d.Create.WorkspaceID = "workspace"
		d.Run.RunID = otherTestTreeID
	}
	d.Payload = payload
	return db.Append(ctx, d)
}
func appendTestTree(t *testing.T, s *SQLiteStore, id string, head int64, body string) {
	kind := "driver.event"
	if head == 0 {
		kind = "run.started"
	}
	if _, err := appendObjectEvent(s, t.Context(), id, head, kind, []byte(body)); err != nil {
		t.Fatal(err)
	}
}
func purgeObjectTree(t *testing.T, db *SQLiteStore, head int64) {
	t.Helper()
	ctx := t.Context()
	d := testEnd(testStart(testTreeID), head)
	d.Run.RunID = otherTestTreeID
	appendSQLite(t, db, d)
	appendSQLite(t, db, testDelta(testTreeID, head+1, RootArchived))
	target := PendingDelete{testTreeID, "workspace", head + 2}
	data, err := db.PrepareCleanup(ctx, target, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkTreeDeleting(ctx, target, time.Now(), data); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckpointFull(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := db.GetDeletingTree(ctx, testTreeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CleanupCopies(ctx, row, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeTree(ctx, testTreeID); err != nil {
		t.Fatal(err)
	}
}
func requireDeleteAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("path exists %s: %v", path, err)
		}
	}
}
func readTreeTestFiles(t *testing.T, dir string) map[string][]byte {
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	for _, entry := range entries {
		files[entry.Name()] = readTestFile(t, filepath.Join(dir, entry.Name()))
	}
	return files
}
func assertTreeFilesUnchanged(t *testing.T, dir string, before map[string][]byte) {
	if after := readTreeTestFiles(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatalf("files changed in %s", dir)
	}
}
