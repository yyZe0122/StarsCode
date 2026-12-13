package diagnostics

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustDiskLog(t *testing.T, root string) *Log {
	t.Helper()
	l, err := OpenLog(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(context.Background()) })
	return l
}

func rejectDiskLog(t *testing.T, root string) {
	t.Helper()
	l, err := OpenLog(root)
	if l != nil {
		l.Close(t.Context())
	}
	if l != nil || err != ErrUnavailable {
		t.Fatalf("OpenLog = %p, %v", l, err)
	}
}

func diskLine(seq Sequence) string {
	return strings.Replace(sample, `"1"`, fmt.Sprintf(`"%d"`, seq), 1) + "\n"
}

func seedDiskLog(t *testing.T, root string, segments map[int64]string) {
	t.Helper()
	files := mustLogFiles(t, root)
	for first, data := range segments {
		file := mustSegment(t, files, first, segmentCreate)
		if _, err := file.WriteString(data); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
}

func recordOnDisk(t *testing.T, l *Log, op Operation) Entry {
	t.Helper()
	before := readLive(t, l, 0)
	if !l.TryRecord(Info, op, OK, Fields{}) {
		t.Fatal("record refused")
	}
	select {
	case <-before.Changed:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not publish")
	}
	e := readLive(t, l, before.Head+1).Entry
	if e.Seq != before.Head+1 || e.Operation != op {
		t.Fatalf("unexpected publication: %+v", e)
	}
	return e
}

func checkStored(t *testing.T, l *Log, first, last, wantFloor, wantFirst Sequence, count int) []Entry {
	t.Helper()
	floor, got, err := l.readStored(first, last)
	if err != nil || floor != wantFloor || len(got) != count {
		t.Fatalf("readStored(%d, %d): floor=%d count=%d err=%v", first, last, floor, len(got), err)
	}
	for i, e := range got {
		if e.Seq != wantFirst+Sequence(i) {
			t.Fatalf("entry %d: seq=%d, want %d", i, e.Seq, wantFirst+Sequence(i))
		}
	}
	return got
}

func guardUnrelatedLogs(t *testing.T, root string) {
	t.Helper()
	v2 := filepath.Join(root, "platform", "v2")
	unrelated := []string{
		filepath.Join(root, "starscode.log"),
		filepath.Join(v2, "trees", hostID, "events.jsonl"),
		filepath.Join(v2, "native-sessions", hostID, "events.jsonl"),
	}
	for _, name := range []string{"diag-0.jsonl", "diag-01.jsonl", "diag-+1.jsonl", "diag-9223372036854775808.jsonl", "diag-1.jsonl.bak"} {
		unrelated = append(unrelated, filepath.Join(v2, "logs", name))
	}
	for _, path := range unrelated {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, path := range unrelated {
			if data, err := os.ReadFile(path); err != nil || string(data) != "untouched" {
				t.Errorf("unrelated file changed: %s, %v", path, err)
			}
		}
	})
}

func TestDiskLogRotationAndRestart(t *testing.T) {
	root := t.TempDir()
	files := mustLogFiles(t, root)
	s := &diskStore{files: files}
	defer s.Close()
	guardUnrelatedLogs(t, root)

	// Use legal JSON whitespace to exercise actual 4 MiB files and an
	// exact fit at every boundary, without changing the production limits.
	for seq := Sequence(1); seq <= 4096; seq++ {
		line := fmt.Sprintf("%-4095s\n", strings.TrimSuffix(diskLine(seq), "\n"))
		if err := s.appendLine(seq, []byte(line)); err != nil {
			t.Fatalf("append %d: %v", seq, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, first := range []int{1, 1025, 2049, 3073} {
		info, err := os.Stat(filepath.Join(files.dir, fmt.Sprintf("diag-%d.jsonl", first)))
		if err != nil || info.Size() != 4<<20 {
			t.Fatalf("segment %d: %v, %v", first, info, err)
		}
	}

	l := mustDiskLog(t, root)
	if v := readLive(t, l, 0); v.Head != 4096 || v.Floor != v.Head {
		t.Fatalf("recovered live view: %+v", v)
	}
	checkStored(t, l, 1, 4096, 0, 1, 256)
	checkStored(t, l, 1023, 1026, 0, 1023, 4)
	// A read crossing the evicted segment must see one coherent boundary.
	done := make(chan struct{})
	go func() {
		defer close(done)
		floor, got, err := l.readStored(1023, 1026)
		if err != nil || floor != 0 && floor != 1024 || len(got) != int(1026-max(1022, floor)) {
			t.Errorf("read during rotation: floor=%d count=%d err=%v", floor, len(got), err)
		}
		for i, e := range got {
			if e.Seq != max(1023, floor+1)+Sequence(i) {
				t.Errorf("mixed segments at %d: %+v", i, e)
			}
		}
	}()
	latest := recordOnDisk(t, l, CoreStop)
	<-done
	checkStored(t, l, 1, 1024, 1024, 0, 0)
	checkStored(t, l, 1, 4097, 1024, 1025, 256)
	if _, err := os.Stat(filepath.Join(files.dir, "diag-1.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("oldest segment still present: %v", err)
	}
	if names, err := os.ReadDir(files.dir); err != nil || len(names) != 4+1+5 {
		t.Fatalf("expected four segments, writer.lock and five unrelated files: %v, %v", names, err)
	}
	l.Close(t.Context())
	next := mustDiskLog(t, root)
	got := checkStored(t, next, 4095, math.MaxInt64, 1024, 4095, 3)
	if got[2] != latest || recordOnDisk(t, next, TurnStart).Seq != 4098 {
		t.Fatal("restart lost or reused the published sequence")
	}
	checkStored(t, next, 2047, 2050, 1024, 2047, 4)
	next.Close(t.Context())
}

func TestDiskLogRecoveryTruncatesOnlyIncompleteTail(t *testing.T) {
	for _, tc := range []struct {
		name     string
		segments map[int64]string
		head     Sequence
		floor    Sequence
	}{
		{"first write", map[int64]string{1: `{"seq":"1"`}, 0, 0},
		{"missing LF", map[int64]string{1: diskLine(1) + strings.TrimSuffix(diskLine(2), "\n")}, 1, 0},
		{"first write after rotation", map[int64]string{9: diskLine(9), 10: `{"seq":`}, 9, 8},
		{"numeric order", map[int64]string{9: diskLine(9), 10: diskLine(10) + `{"seq":`}, 10, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedDiskLog(t, root, tc.segments)
			l := mustDiskLog(t, root)
			if got := readLive(t, l, 0).Head; got != tc.head {
				t.Fatalf("head=%d, want %d", got, tc.head)
			}
			last := recordOnDisk(t, l, TurnFinish)
			l.Close(t.Context())
			reopened := mustDiskLog(t, root)
			got := checkStored(t, reopened, 1, math.MaxInt64, tc.floor, tc.floor+1, int(tc.head-tc.floor+1))
			if got[len(got)-1] != last {
				t.Fatalf("incorrect tail: %+v", got)
			}
		})
	}
}

func TestDiskLogRejectsCorruptionAndReleasesLock(t *testing.T) {
	for name, segments := range map[string]map[int64]string{
		"middle":          {1: diskLine(1) + "SECRET\n" + diskLine(3) + "partial"},
		"complete tail":   {1: diskLine(1) + "{}\n"},
		"wrong first":     {1: diskLine(2)},
		"duplicate":       {1: diskLine(1) + diskLine(1)},
		"skipped":         {1: diskLine(1) + diskLine(3)},
		"segment gap":     {1: diskLine(1), 3: diskLine(3)},
		"overlap":         {1: diskLine(1) + diskLine(2), 2: diskLine(2)},
		"sealed partial":  {1: diskLine(1) + "partial", 2: diskLine(2)},
		"empty sealed":    {1: "", 2: diskLine(2)},
		"orphan partial":  {9: "partial"},
		"oversized tail":  {1: diskLine(1) + strings.Repeat("x", MaxLineBytes)},
		"excess segments": {1: diskLine(1), 2: diskLine(2), 3: diskLine(3), 4: diskLine(4), 5: diskLine(5)},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			seedDiskLog(t, root, segments)
			rejectDiskLog(t, root)
			files := mustLogFiles(t, root)
			for first, original := range segments {
				got, err := os.ReadFile(filepath.Join(files.dir, fmt.Sprintf("diag-%d.jsonl", first)))
				if err != nil || string(got) != original {
					t.Fatalf("changed rejected segment %d: %v", first, err)
				}
			}
		})
	}
}

func TestDiskLogPublishedHeadAndReadValidation(t *testing.T) {
	root := t.TempDir()
	seedDiskLog(t, root, map[int64]string{1: diskLine(1) + diskLine(2)})
	l := mustDiskLog(t, root)
	s := l.store.(*diskStore)
	// Model the interval between appendLine and the ring publication.
	if err := s.appendLine(3, []byte(diskLine(3))); err != nil {
		t.Fatal(err)
	}
	checkStored(t, l, 1, 3, 0, 1, 2)
	if _, err := s.active.WriteAt([]byte(diskLine(1)), int64(len(diskLine(1)))); err != nil {
		t.Fatal(err)
	}
	if _, got, err := l.readStored(1, 3); err != ErrUnavailable || len(got) != 0 {
		t.Fatalf("corrupt read returned %v, %v", got, err)
	}
	l.Close(t.Context())
	if _, err := l.ReadLive(0); err != ErrUnavailable {
		t.Fatal("read failure did not terminate diagnostics")
	}
	mustLogFiles(t, root)
}

func TestDiskLogLockWriteFailureAndIsolation(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	l := mustDiskLog(t, root)
	guardUnrelatedLogs(t, root)
	rejectDiskLog(t, root)
	b := mustDiskLog(t, other)
	a1 := recordOnDisk(t, l, CoreStart)
	b1 := recordOnDisk(t, b, WorkspaceOpen)
	if checkStored(t, l, 1, 1, 0, 1, 1)[0] != a1 || checkStored(t, b, 1, 1, 0, 1, 1)[0] != b1 {
		t.Fatal("crossed config roots")
	}

	// A read-only handle makes the next real Write fail without consuming disk.
	s := l.store.(*diskStore)
	if err := s.active.Close(); err != nil {
		t.Fatal(err)
	}
	s.active = mustSegment(t, s.files, 1, segmentRead)
	if !l.TryRecord(Info, CoreStop, OK, Fields{}) {
		t.Fatal("record refused before write failure")
	}
	l.Close(t.Context())
	if _, err := l.ReadLive(0); err != ErrUnavailable || l.head != 1 || l.TryRecord(Info, CoreStart, OK, Fields{}) {
		t.Fatalf("failed writer: head=%d err=%v", l.head, err)
	}
	next := mustDiskLog(t, root)
	if checkStored(t, next, 1, 2, 0, 1, 1)[0] != a1 || recordOnDisk(t, next, TurnStart).Seq != 2 ||
		recordOnDisk(t, b, CoreStop).Seq != 2 {
		t.Fatal("write failure affected restart or another root")
	}
}
