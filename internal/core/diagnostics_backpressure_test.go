package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestDiagnosticsIPCBackpressure(t *testing.T) {
	dir, workspace := configHome(t), t.TempDir()
	writeCoreConfig(t, dir, "http://127.0.0.1")
	synctest.Test(t, func(t *testing.T) {
		l, trees := newTestListener(), historyDiskLog(t, dir)
		c := startTestCore(t, dir, l, trees, memoryFactory)
		main := connectTest(t, l)
		server, peer := net.Pipe()
		l.incoming <- server
		logs, err := localipc.NewClient(peer, localipc.Hello{Major: 1, Minor: 7, Capabilities: []string{localipc.DiagnosticsLogs}})
		if err != nil {
			t.Fatal(err)
		}
		defer logs.Close()
		synctest.Wait() // Publish Core start before fixing the subscription boundary.
		p := localipc.LogsSubscribeParams{LogsFilter: localipc.LogsFilter{Level: diagnostics.Debug}}
		sub := resultWire[localipc.LogsSubscribeResult](t, callWire(t, logs, "sub", localipc.LogsSubscribe, p), "sub").LogsSubscription
		c.recordDiagnostic(diagnostics.Debug, diagnostics.Scan, diagnostics.OK, diagnostics.Fields{})

		// Taking just one header byte proves the push is in flight. The
		// synchronous pipe cannot finish the write until we read the rest.
		var first [1]byte
		if _, err := io.ReadFull(peer, first[:]); err != nil {
			t.Fatal(err)
		}
		published := sub.HeadSeq + 1
		const capacity = 256
		resume := make(chan struct{})
		defer close(resume)
		c.diag.BlockNextAppendForTest(resume)
		// The first record reaches the disk writer before filling the queue.
		appendQueryLogs(t, c, 1, diagnostics.Info, diagnostics.Scan, "")
		appendQueryLogs(t, c, capacity, diagnostics.Info, diagnostics.Scan, "")
		if c.diag.TryRecord(diagnostics.Info, diagnostics.Scan, diagnostics.OK, diagnostics.Fields{}) {
			t.Fatal("accepted a record beyond the full queue")
		}
		full, err := c.LogsLive(published)
		if err != nil || full.Head != published || full.Entry.Seq != published || full.IngressDropped != 1 {
			t.Fatalf("unexpected publication or drop while blocked: %+v, %v", full, err)
		}

		start := localipc.StartTurnParams{Workspace: workspace, Input: "hello"}
		run := resultWire[localipc.StartTurnResult](t, callWire(t, main, "run", "start_turn", start), "run")
		subscribeWire(t, main, "events", run.TreeID, 0)
		kinds := []string{runStarted, taskState, runFinished}
		for i, kind := range kinds {
			f, ok := readWire(t, main).(localipc.Event)
			if !ok || f.SubscriptionID != "events" || f.Event.TreeID != run.TreeID || f.Event.Seq != int64(i+1) || f.Event.Type != kind {
				t.Fatalf("expected tree event %d (%s), got %+v", i+1, kind, f)
			}
			if kind == runFinished {
				var finish finishRecord
				if err := json.Unmarshal(f.Event.Payload, &finish); err != nil || finish.RunID != run.RunID || finish.State != completed {
					t.Fatalf("unexpected terminal event: %+v, %v", finish, err)
				}
			}
		}
		synctest.Wait()
		blocked, err := c.LogsLive(published + 1)
		if err != nil || blocked.Head != published || blocked.Entry.Seq != 0 || blocked.IngressDropped <= full.IngressDropped {
			t.Fatalf("turn did not drop diagnostics at the same head: %+v, %v", blocked, err)
		}
		path := filepath.Join(dir, "platform", "v2", "trees", run.TreeID, "events.jsonl")
		before := worktreeFile(t, path)

		select {
		case resume <- struct{}{}:
		default:
			t.Fatal("disk writer was not waiting at the file write")
		}
		synctest.Wait()
		drained := published + 1 + capacity
		if v, err := c.LogsLive(0); err != nil || v.Head != drained || v.IngressDropped != blocked.IngressDropped {
			t.Fatalf("writer did not drain while the log pipe was blocked: %+v, %v", v, err)
		}
		c.recordDiagnostic(diagnostics.Debug, diagnostics.Scan, diagnostics.OK, diagnostics.Fields{})
		frame, err := localipc.ReadFrame(io.MultiReader(bytes.NewReader(first[:]), peer))
		if err != nil || frame != (localipc.LogEntry{SubscriptionID: "sub", Entry: full.Entry}) {
			t.Fatalf("interrupted log push: %+v, %v", frame, err)
		}
		next, ok := readWire(t, logs).(localipc.LogEntry)
		if !ok || next.SubscriptionID != "sub" || next.Entry.Seq != drained+1 || next.Entry.Operation != diagnostics.Scan ||
			next.Entry.Level != diagnostics.Debug || next.Entry.InstanceID != c.InstanceID() {
			t.Fatalf("subscription did not resume after draining: %+v", next)
		}
		q := localipc.LogsQueryParams{AfterSeq: &drained}
		page := resultWire[localipc.LogsQueryResult](t, callWire(t, logs, "history", localipc.LogsQuery, q), "history").LogsPage
		if page.HeadSeq != drained+1 || page.IngressDropped != blocked.IngressDropped || len(page.Entries) != 1 || page.Entries[0] != next.Entry {
			t.Fatalf("history after backpressure: %+v", page)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if worktreeFile(t, path) != before || !slices.Equal(eventKinds(readTree(t, trees, run.TreeID)), kinds) {
			t.Fatal("draining diagnostics changed the committed tree")
		}
	})
}
