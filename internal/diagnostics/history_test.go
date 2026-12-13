package diagnostics

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

func TestLogHistoryMemoryCopy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewMemoryLog()
		defer l.Close(t.Context())
		f := Fields{DurationMS: new(int64(5)), Attrs: Attrs{Count: new(int64(2)), HTTPStatus: new(200)}}
		if !l.TryRecord(Info, ProviderProbe, OK, f) {
			t.Fatal("record refused")
		}
		synctest.Wait()
		floor, rows, err := l.ReadHistory(nil, 1)
		if err != nil || floor != 0 || len(rows) != 1 || rows[0].Seq != 1 {
			t.Fatalf("memory history: floor=%d rows=%v err=%v", floor, rows, err)
		}
		*rows[0].DurationMS, *rows[0].Attrs.Count, *rows[0].Attrs.HTTPStatus = -1, -1, -1
		if e := readLive(t, l, 1).Entry; *e.DurationMS != 5 || *e.Attrs.Count != 2 || *e.Attrs.HTTPStatus != 200 {
			t.Fatal("history reader mutated the live ring")
		}
	})
}

func TestLogHistoryRotation(t *testing.T) {
	root := t.TempDir()
	var oldest, active strings.Builder
	for seq := Sequence(1); seq <= 300; seq++ {
		oldest.WriteString(diskLine(seq))
	}
	// Fill the active segment with valid lines so the next append rotates.
	for seq := Sequence(303); seq <= 1326; seq++ {
		fmt.Fprintf(&active, "%-4095s\n", strings.TrimSuffix(diskLine(seq), "\n"))
	}
	seedDiskLog(t, root, map[int64]string{1: oldest.String(), 301: diskLine(301), 302: diskLine(302), 303: active.String()})
	l := mustDiskLog(t, root)
	head := readLive(t, l, 0).Head
	floor, rows, err := l.ReadHistory(new(Sequence(0)), head)
	if err != nil || floor != 0 || len(rows) != 256 || rows[0].Seq != 1 || rows[255].Seq != 256 {
		t.Fatalf("first page: floor=%d count=%d err=%v", floor, len(rows), err)
	}
	after := rows[255].Seq
	recordOnDisk(t, l, CoreStart)
	floor, rows, err = l.ReadHistory(&after, head)
	if err != nil || floor != 300 || len(rows) != 256 || rows[0].Seq != 301 || rows[255].Seq != 556 {
		t.Fatalf("after rotation: floor=%d count=%d err=%v", floor, len(rows), err)
	}
	floor, rows, err = l.ReadHistory(nil, head)
	if err != nil || floor != 300 || len(rows) != 256 || rows[0].Seq != head-255 || rows[255].Seq != head {
		t.Fatalf("fixed head: floor=%d count=%d err=%v", floor, len(rows), err)
	}
}
