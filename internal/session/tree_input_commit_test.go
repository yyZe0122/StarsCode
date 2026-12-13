package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func appendTestInput(t *testing.T, log *TreeLog, ctx context.Context, in TreeInput) (TreeEvent, error) {
	t.Helper()
	typ := "run.started"
	if in.ref.TaskID != testTreeID {
		typ = "task.admitted"
	}
	return log.AppendEvent(WithTreeInput(ctx, in), testTreeID, in.ref.AdmissionSeq-1, typ, testInputPayload(t, in))
}

func checkCommittedInput(t *testing.T, log *TreeLog, row TreeEvent, want TreeInput) {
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
	log := openTestTreeLog(t, config)
	root := testTreeInput(t, strings.Repeat("中\n<>&\"", MaxTreeInputBytes/8))
	inputs := []TreeInput{root, testChildInput(t, 2, "第一次"), testChildInput(t, 3, "第二次")}
	for _, in := range inputs {
		row, err := appendTestInput(t, log, t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		checkCommittedInput(t, log, row, in)
	}
	reopened := openTestTreeLog(t, config)
	page := nextTestTreePage(t, openTestTreeReplay(t, reopened, testTreeID, 0), 64)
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
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		ctx := t.Context()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		root := testTreeInput(t, "private body")
		bad := root
		bad.text = "changed body"
		child := testChildInput(t, 2, "child")
		oversize := json.RawMessage(`"` + strings.Repeat("&", treeMaxLineBytes/6) + `"`)
		reject := func(ctx context.Context, in TreeInput, expected int64, typ string, data json.RawMessage, want error) {
			t.Helper()
			row, err := log.AppendEvent(WithTreeInput(ctx, in), testTreeID, expected, typ, data)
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
		if _, err := log.AppendEvent(ctx, testTreeID, 0, "run.started", []byte("null")); err != nil {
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
		assertTreePayloads(t, log, testTreeID, 0, "null")
		if log.Persistent() {
			if _, err := os.Stat(filepath.Join(log.dir, testTreeID, "inputs")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected admission touched the input directory: %v", err)
			}
		}
		if got, err := log.ReadTreeInput(ctx, child.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("rejected body returned %d bytes, %v", len(got), err)
		}
		if got, err := log.ReadTreeInput(canceled, root.Ref()); got != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled read returned %d bytes, %v", len(got), err)
		}
	})
}

func TestTreeInputCommitInterruptFirstPublication(t *testing.T) {
	log := openTestTreeLog(t, t.TempDir())
	in := testTreeInput(t, "staged")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log.syncDirectory = func(path string) error {
		if err := syncDir(path); err != nil {
			return err
		}
		if strings.HasPrefix(filepath.Base(path), ".create-") {
			if _, err := os.Stat(filepath.Join(path, treeCommitName)); err == nil {
				if got, err := log.readTreeInput(path, in.Ref()); err != nil || got != in.text {
					t.Fatalf("body absent from staged tree: %v", err)
				}
				if got, err := log.ReadTreeInput(ctx, in.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
					t.Fatalf("staged body visible before publication: %v", err)
				}
				cancel()
			}
		}
		return nil
	}
	if row, err := appendTestInput(t, log, ctx, in); row.Seq != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted first publication = %d, %v", row.Seq, err)
	}
	if entries, err := os.ReadDir(log.dir); err != nil || len(entries) != 0 {
		t.Fatalf("interrupted creation left %v, %v", entries, err)
	}
}

func TestTreeInputCommitFailureAndRetry(t *testing.T) {
	markerFailure := errors.New("commit replacement failed")
	for _, tc := range []struct {
		failure string
		want    error
	}{
		{"body", errTreeInputWrite},
		{"cancel", context.Canceled},
		{"line", io.ErrShortWrite},
		{"marker", markerFailure},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			config := t.TempDir()
			log := openTestTreeLog(t, config)
			appendTestTree(t, log, testTreeID, 0, "null")
			dir := filepath.Join(log.dir, testTreeID)
			in := testChildInput(t, 2, "uncommitted")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			log.syncDirectory = func(path string) error {
				if tc.failure == "body" && filepath.Base(path) == "inputs" {
					return errors.New(in.text)
				}
				if tc.failure == "cancel" && path == dir {
					cancel()
				}
				return syncDir(path)
			}
			write := log.writeLine
			log.writeLine = func(file *os.File, data []byte, offset int64) error {
				if tc.failure == "body" || tc.failure == "cancel" {
					t.Fatal("wrote a log line after input failure or cancellation")
				}
				if got, err := log.readTreeInput(dir, in.Ref()); err != nil || got != in.text {
					t.Fatalf("body not published before the log write: %v", err)
				}
				if tc.failure == "line" {
					return io.ErrShortWrite
				}
				return write(file, data, offset)
			}
			log.replaceCommit = func(_, _ string) error { return markerFailure }
			row, err := appendTestInput(t, log, ctx, in)
			if row.Seq != 0 || !errors.Is(err, tc.want) || errors.Is(err, ErrTreeCommitUnknown) || strings.Contains(err.Error(), in.text) {
				t.Fatalf("failed append = %d, %v", row.Seq, err)
			}
			reopened := openTestTreeLog(t, config)
			assertTreePayloads(t, reopened, testTreeID, 0, "null")
			retry := testChildInput(t, 2, "committed")
			if _, err := appendTestInput(t, reopened, t.Context(), retry); err != nil {
				t.Fatal(err)
			}
			page := nextTestTreePage(t, openTestTreeReplay(t, reopened, testTreeID, 1), 2)
			if len(page) != 1 {
				t.Fatalf("retry committed %d rows", len(page))
			}
			checkCommittedInput(t, reopened, page[0], retry)
		})
	}
}

func TestTreeInputCommitUnknownConfirmsOnlyOriginalRow(t *testing.T) {
	config := t.TempDir()
	for _, in := range []TreeInput{testTreeInput(t, "root"), testChildInput(t, 2, "child")} {
		log := openTestTreeLog(t, config)
		dir := filepath.Join(log.dir, testTreeID)
		target := dir
		if in.ref.AdmissionSeq == 1 {
			target = log.dir
		}
		failure := errors.New("post-publication sync failed")
		log.syncDirectory = func(path string) error {
			if path == target {
				if head, err := readTreeHead(dir, testTreeID); err == nil && head.Seq == in.ref.AdmissionSeq {
					return failure
				}
			}
			return syncDir(path)
		}
		row, err := appendTestInput(t, log, t.Context(), in)
		if row.Seq != in.ref.AdmissionSeq || !errors.Is(err, ErrTreeCommitUnknown) || !errors.Is(err, failure) {
			t.Fatalf("unknown append = %d, %v", row.Seq, err)
		}
		reopened := openTestTreeLog(t, config)
		wrong := row
		other := in
		other.ref.SHA256 = strings.Repeat("0", 64)
		wrong.Payload = testInputPayload(t, other)
		if got, err := reopened.ConfirmEvent(t.Context(), testTreeID, wrong); got.Seq != 0 || !errors.Is(err, ErrTreeCommitUnknown) {
			t.Fatalf("wrong reference confirmed = %d, %v", got.Seq, err)
		}
		confirmed, err := reopened.ConfirmEvent(t.Context(), testTreeID, row)
		if err != nil {
			t.Fatal(err)
		}
		checkCommittedInput(t, reopened, confirmed, in)
	}
}

func TestTreeInputCommitMemoryIsolation(t *testing.T) {
	config := t.TempDir()
	t.Chdir(config)
	t.Setenv("STARSCODE_HOME", config)
	log, other := NewMemoryTreeLog(), NewMemoryTreeLog()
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
				row, err := log.AppendEvent(ctx, testTreeID, seq-1, typ, payload)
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
		if got, err := log.ReadTreeInput(t.Context(), loser.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("losing body visible: %v", err)
		}
		if got, err := other.ReadTreeInput(t.Context(), winner.Ref()); got != "" || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("body escaped to another memory log: %v", err)
		}
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("memory log created %v, %v", entries, err)
	}
}
