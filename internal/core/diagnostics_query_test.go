package core

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func querySeq(n diagnostics.Sequence) *diagnostics.Sequence { return &n }

func appendQueryLogs(t *testing.T, c *Core, count int, level diagnostics.Level, op diagnostics.Operation, tree string) {
	t.Helper()
	for i := range count {
		if !c.diag.TryRecord(level, op, diagnostics.OK, diagnostics.Fields{TreeID: tree}) {
			t.Fatalf("refused record %d", i)
		}
		if i%128 == 127 {
			synctest.Wait()
		}
	}
	synctest.Wait()
}

func queryLogs(t *testing.T, c *Core, p localipc.LogsQueryParams) localipc.LogsPage {
	t.Helper()
	result, err := c.LogsQuery(t.Context(), "query", p)
	if err != nil {
		t.Fatal(err)
	}
	return result.LogsPage
}

func requireLogsPage(t *testing.T, got, want localipc.LogsPage, seqs ...diagnostics.Sequence) {
	t.Helper()
	var actual []diagnostics.Sequence
	for _, e := range got.Entries {
		actual = append(actual, e.Seq)
	}
	got.Entries = nil
	if !slices.Equal(actual, seqs) || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v seqs=%v, want %+v seqs=%v", got, actual, want, seqs)
	}
}

func TestLogsQueryFiltersAndLiveBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Core{diag: diagnostics.NewMemoryLog()}
		defer c.diag.Close(t.Context())
		tree := strings.Repeat("a", 32)
		filter := localipc.LogsFilter{Level: diagnostics.Warn, Component: "core", TreeID: tree}
		appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.WorktreeGit, tree)
		appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.TurnStart, strings.Repeat("b", 32))
		appendQueryLogs(t, c, 254, diagnostics.Info, diagnostics.TurnStart, tree)
		for range 2 {
			appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.TurnStart, tree)
			appendQueryLogs(t, c, 1, diagnostics.Info, diagnostics.TurnFinish, tree)
		}
		boundary, err := c.LogsLive(0)
		if err != nil || boundary.Head != 260 {
			t.Fatalf("boundary=%+v err=%v", boundary, err)
		}
		p := localipc.LogsQueryParams{LogsFilter: filter, HeadSeq: &boundary.Head, AfterSeq: querySeq(0), Limit: 3}
		first := queryLogs(t, c, p)
		requireLogsPage(t, first, localipc.LogsPage{HeadSeq: 260, HasMore: true, NextAfterSeq: querySeq(256)})
		if !c.diag.TryRecord(diagnostics.Warn, diagnostics.TurnFinish, diagnostics.OK, diagnostics.Fields{TreeID: tree}) {
			t.Fatal("live record refused")
		}
		p.AfterSeq = first.NextAfterSeq
		second := queryLogs(t, c, p)
		requireLogsPage(t, second, localipc.LogsPage{HeadSeq: 260, NextAfterSeq: querySeq(260)}, 257, 259)
		<-boundary.Changed
		live, err := c.LogsLive(boundary.Head + 1)
		if err != nil || live.Head != 261 || live.Entry.Seq != 261 || !filter.Matches(live.Entry) ||
			second.Entries[0].At != second.Entries[1].At || live.Entry.At != second.Entries[0].At {
			t.Fatalf("same-timestamp history/live boundary: %+v, %v", live, err)
		}
		p.AfterSeq, p.Limit = nil, 2
		latest := queryLogs(t, c, p)
		requireLogsPage(t, latest, localipc.LogsPage{HeadSeq: 260, NextBeforeSeq: querySeq(257), HasMore: true}, 257, 259)
		p.BeforeSeq = latest.NextBeforeSeq
		requireLogsPage(t, queryLogs(t, c, p), localipc.LogsPage{HeadSeq: 260, NextBeforeSeq: querySeq(1)})
		requireLogsPage(t, queryLogs(t, c, localipc.LogsQueryParams{HeadSeq: querySeq(0)}), localipc.LogsPage{})
		for _, p := range []localipc.LogsQueryParams{
			{HeadSeq: querySeq(262)}, {AfterSeq: querySeq(262)},
			{HeadSeq: querySeq(260), BeforeSeq: querySeq(261)}, {HeadSeq: querySeq(0), AfterSeq: querySeq(1)},
		} {
			_, err := c.LogsQuery(t.Context(), "query", p)
			requireCode(t, err, "cursor_ahead")
		}
	})
}

func TestLogsQueryRotationAndGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Core{diag: diagnostics.NewMemoryLog()}
		defer c.diag.Close(t.Context())
		appendQueryLogs(t, c, 1024, diagnostics.Info, diagnostics.TreeCommit, "")
		first := queryLogs(t, c, localipc.LogsQueryParams{AfterSeq: querySeq(0), Limit: 39})
		if first.HeadSeq != 1024 || first.FloorSeq != 0 || first.Gap != nil || len(first.Entries) != 39 ||
			first.NextAfterSeq == nil || *first.NextAfterSeq != 39 || !first.HasMore {
			t.Fatalf("before wrap: %+v", first)
		}
		appendQueryLogs(t, c, 40, diagnostics.Info, diagnostics.TreeCommit, "")
		gap := func(from, to diagnostics.Sequence) *localipc.LogGapRange {
			return &localipc.LogGapRange{Code: "cursor_expired", FromSeq: from, ToSeq: to}
		}
		p := localipc.LogsQueryParams{HeadSeq: &first.HeadSeq, AfterSeq: first.NextAfterSeq, Limit: 2}
		want := localipc.LogsPage{HeadSeq: 1024, FloorSeq: 40, NextAfterSeq: querySeq(42), HasMore: true, Gap: gap(40, 40)}
		requireLogsPage(t, queryLogs(t, c, p), want, 41, 42)
		p.AfterSeq, want.Gap = querySeq(40), nil
		requireLogsPage(t, queryLogs(t, c, p), want, 41, 42)

		latest := queryLogs(t, c, localipc.LogsQueryParams{})
		if latest.HeadSeq != 1064 || latest.FloorSeq != 40 || latest.Gap != nil || len(latest.Entries) != 64 ||
			latest.Entries[0].Seq != 1001 || latest.Entries[63].Seq != 1064 || !latest.HasMore {
			t.Fatalf("latest page: %+v", latest)
		}
		before := func(seq diagnostics.Sequence) localipc.LogsPage {
			return queryLogs(t, c, localipc.LogsQueryParams{BeforeSeq: &seq, Limit: 2})
		}
		requireLogsPage(t, before(44), localipc.LogsPage{HeadSeq: 1064, FloorSeq: 40, NextBeforeSeq: querySeq(42), HasMore: true}, 42, 43)
		requireLogsPage(t, before(42), localipc.LogsPage{HeadSeq: 1064, FloorSeq: 40, NextBeforeSeq: querySeq(41), Gap: gap(1, 40)}, 41)
		requireLogsPage(t, before(40), localipc.LogsPage{HeadSeq: 1064, FloorSeq: 40, Gap: gap(1, 39)})
		requireLogsPage(t, before(0), localipc.LogsPage{HeadSeq: 1064, FloorSeq: 40})

		p = localipc.LogsQueryParams{HeadSeq: querySeq(35)}
		requireLogsPage(t, queryLogs(t, c, p), localipc.LogsPage{HeadSeq: 35, FloorSeq: 35, Gap: gap(1, 35)})
		p.AfterSeq = querySeq(33)
		requireLogsPage(t, queryLogs(t, c, p), localipc.LogsPage{HeadSeq: 35, FloorSeq: 35, Gap: gap(34, 35)})
		p.AfterSeq = querySeq(35)
		requireLogsPage(t, queryLogs(t, c, p), localipc.LogsPage{HeadSeq: 35, FloorSeq: 35})
	})
}

func TestLogsQueryFrameAfterRestart(t *testing.T) {
	root := t.TempDir()
	l, err := diagnostics.OpenLog(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(t.Context())
	id := strings.Repeat("a", 32)
	fields := diagnostics.Fields{
		DurationMS: new(int64(math.MaxInt64)), TreeID: id, RunID: id, TaskID: id, InstanceID: id,
		ProviderID: diagnostics.NewProviderHasher()("SECRET_PROVIDER"),
		Attrs:      diagnostics.Attrs{Count: new(int64(math.MaxInt64)), Driver: "native", HTTPStatus: new(599), ReclaimScope: "unconfirmed"},
	}
	for i := range 256 {
		if !l.TryRecord(diagnostics.Error, diagnostics.ProviderModelsDiscover, "response_too_large", fields) {
			t.Fatalf("refused record %d", i)
		}
	}
	l.Close(t.Context())
	reopened, err := diagnostics.OpenLog(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(t.Context())
	c := &Core{diag: reopened}
	if v, err := c.LogsLive(1); err != nil || v.Head != 256 || v.Floor != 256 || v.Entry.Seq != 0 {
		t.Fatalf("recovered live view=%+v err=%v", v, err)
	}
	requestID := strings.Repeat("q", 64)
	result, err := c.LogsQuery(t.Context(), requestID, localipc.LogsQueryParams{Limit: 256})
	page := result.LogsPage
	if err != nil || page.FloorSeq != 0 || page.HeadSeq != 256 || page.Gap != nil || page.HasMore ||
		len(page.Entries) != 256 || page.Entries[0].Seq != 1 || page.Entries[255].Seq != 256 {
		t.Fatalf("history after restart: floor=%d count=%d err=%v", page.FloorSeq, len(page.Entries), err)
	}
	frame := localipc.Result{RequestID: requestID, Value: result}
	raw, err := localipc.EncodeFrame(frame)
	if err != nil || len(raw) > 1<<20 || bytes.Contains(raw, []byte("SECRET")) {
		t.Fatalf("invalid complete frame: length=%d err=%v", len(raw), err)
	}
	got, err := localipc.ReadFrame(bytes.NewReader(raw))
	if err != nil || !reflect.DeepEqual(got, frame) {
		t.Fatalf("frame did not round trip: %v", err)
	}
}

func TestLogsQueryUnavailable(t *testing.T) {
	c := &Core{}
	check := func() {
		t.Helper()
		_, err := c.LogsQuery(t.Context(), "query", localipc.LogsQueryParams{})
		requireCode(t, err, "diagnostics_unavailable")
		_, err = c.LogsLive(0)
		requireCode(t, err, "diagnostics_unavailable")
	}
	check()
	root := t.TempDir()
	l, err := diagnostics.OpenLog(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(t.Context())
	c.diag = l
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.LogsQuery(ctx, "query", localipc.LogsQueryParams{}); err != context.Canceled {
		t.Fatalf("cancelled query: %v", err)
	}
	v, err := c.LogsLive(0)
	if err != nil || !l.TryRecord(diagnostics.Info, diagnostics.CoreStart, diagnostics.OK, diagnostics.Fields{}) {
		t.Fatalf("could not publish: %v", err)
	}
	<-v.Changed
	if err := os.WriteFile(filepath.Join(root, "platform", "v2", "logs", "diag-1.jsonl"), []byte("SECRET\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = c.LogsQuery(t.Context(), "query", localipc.LogsQueryParams{})
	requireCode(t, err, "diagnostics_unavailable")
	l.Close(t.Context())
	check()
}
