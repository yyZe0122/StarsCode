package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"io"
	"net"

	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func seedHistoryFrameFixture(t *testing.T, config, id string, start startRecord) []localipc.RootHistoryRecord {
	t.Helper()
	db := historyDiskLog(t, config)
	appendSelectionTestRow(t, db, id, 0, runStarted, start)
	const maxLine = 256 * 1024
	want := []localipc.RootHistoryRecord{{Seq: 1, Type: runStarted, RunID: start.RunID}}
	for seq := int64(2); seq <= 10; seq++ {
		e := driver.Event{Type: "delta", Text: fmt.Sprintf("记录 %d\n", seq) + strings.Repeat("中文<>&\"\\\x01\t", 5000)}
		if seq%2 == 0 {
			e.Type, e.Tool = "tool_end", "read"
		}
		row := outputRecord{RunID: start.RunID, Event: e}
		base, _ := json.Marshal(row)
		row.Event.Text += strings.Repeat("x", maxLine-len(base))
		line, _ := json.Marshal(row)
		if len(line) != maxLine {
			t.Fatalf("fixture row %d has %d bytes, want %d", seq, len(line), maxLine)
		}
		appendSelectionTestRow(t, db, id, seq-1, driverOutput, row)
		want = append(want, localipc.RootHistoryRecord{Seq: seq, RunID: start.RunID, Type: e.Type, Text: row.Event.Text, Tool: e.Tool})
	}
	appendSelectionTestRow(t, db, id, 10, runFinished, finishRecord{RunID: start.RunID, State: completed})
	want = append(want, localipc.RootHistoryRecord{Seq: 11, Type: runFinished, RunID: start.RunID, State: completed})
	for i, row := range readTree(t, db, id) {
		want[i].At = row.At
	}
	return want
}

func TestRootHistoryFitsRealFramesAndKeepsTheFirstExcludedRow(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	id := session.NewID()
	want := seedHistoryFrameFixture(t, config, id, rootViewRecordedStart(t, dir, id))
	listener := newTestListener()
	startTestCore(t, config, listener, historyDiskLog(t, config), nil)
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	listener.incoming <- conn
	if err := localipc.WriteFrame(peer, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore}}); err != nil {
		t.Fatal(err)
	}
	frame, err := localipc.ReadFrame(peer)
	if err != nil {
		t.Fatal(err)
	}
	ack := frame.(localipc.HelloAck)

	requestID := strings.Repeat("Q", 64)
	for _, backward := range []bool{true, false} {
		p := localipc.RootHistoryParams{Workspace: dir, TreeID: id, HeadSeq: 11, RunID: want[0].RunID}
		position := p.HeadSeq
		if !backward {
			position = 1
			p.AfterSeq = new(int64(0))
		}
		for pages := 1; ; pages++ {
			if err := peer.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := localipc.WriteFrame(peer, localipc.Request{InstanceID: ack.InstanceID, RequestID: requestID,
				Method: localipc.RootHistory, Params: p}); err != nil {
				t.Fatal(err)
			}
			var captured bytes.Buffer
			frame, err := localipc.ReadFrame(io.TeeReader(peer, &captured))
			if err != nil {
				t.Fatal(err)
			}
			page := resultWire[localipc.RootHistoryResult](t, frame, requestID).RootHistory
			low, high := page.NextBeforeSeq, page.NextAfterSeq
			if captured.Len() > 1<<20 || low < 1 || high > p.HeadSeq || low > high ||
				backward && high != position || !backward && low != position {
				t.Fatalf("wrong page boundary at %d, direction=%v, span=%d–%d, frame=%d", position, backward, low, high, captured.Len())
			}
			if !slices.Equal(page.Records, want[low-1:high]) {
				t.Fatalf("page %d–%d lost or changed a complete %d-byte row", low, high, 256*1024)
			}
			hasMore := backward && low > 1 || !backward && high < p.HeadSeq
			if page.HasMore != hasMore {
				t.Fatalf("page %d–%d has_more=%v, want %v", low, high, page.HasMore, hasMore)
			}
			if !page.HasMore {
				if pages < 2 {
					t.Fatal("fixture did not require frame-budget pagination")
				}
				break
			}

			tooBig := page
			if backward {
				tooBig.NextBeforeSeq--
				tooBig.HasMore = tooBig.NextBeforeSeq > 1
				tooBig.Records = want[low-2 : high]
				p.BeforeSeq, position = &low, low-1
			} else {
				tooBig.NextAfterSeq++
				tooBig.HasMore = tooBig.NextAfterSeq < p.HeadSeq
				tooBig.Records = want[low-1 : high+1]
				p.AfterSeq, position = &high, high+1
			}
			if _, err := localipc.EncodeFrame(localipc.Result{RequestID: requestID, Value: localipc.RootHistoryResult{RootHistory: tooBig}}); !errors.Is(err, localipc.ErrFrameSize) {
				t.Fatalf("one more physical row after page %d–%d should exceed the actual frame budget, got %v", low, high, err)
			}
		}
	}
}
