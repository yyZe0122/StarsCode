package core

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Fixed projections used by the existing draft and replay fixtures have no
// live scheduler. Exercise the same range, filtering and packing as live reads.
func (r sharedReader) recallPage(a driver.RecallArgs) (string, []string, error) {
	q := sharedScan{sharedReader: r, tree: &turnTree{state: r.s, mu: make(treeLock, 1)}, target: r.s.selection}
	read, err := q.readRecall(a, "")
	return read.body, read.refs, err
}

func (r sharedReader) page(p localipc.ReadSharedContextParams, target driver.Selection) (localipc.SharedContextPage, error) {
	q := sharedScan{sharedReader: r, tree: &turnTree{state: r.s, mu: make(treeLock, 1)}, target: target, head: p.HeadSeq}
	return q.page(p)
}

type sharedReadGate struct{ started, release chan struct{} }

type sharedReadProbe struct {
	*historyLogProbe
	watch         atomic.Pointer[turnTree]
	gate          atomic.Pointer[sharedReadGate]
	reads, locked atomic.Int32
}

func (l *sharedReadProbe) ReadTreeInput(ctx context.Context, ref session.TreeInputRef) (string, error) {
	if tree := l.watch.Load(); tree != nil {
		l.reads.Add(1)
		if len(tree.mu) != 0 {
			l.locked.Add(1)
		}
	}
	text, err := l.treeLog.ReadTreeInput(ctx, ref)
	if g := l.gate.Swap(nil); g != nil {
		close(g.started)
		<-g.release // Deliberately deliver a stale body even after cancellation.
	}
	return text, err
}

func (l *sharedReadProbe) blocked(t *testing.T, tree *turnTree, read func() error, during func()) error {
	t.Helper()
	gate := &sharedReadGate{make(chan struct{}), make(chan struct{})}
	l.gate.Store(gate)
	resume := sync.OnceFunc(func() { close(gate.release) })
	defer resume()
	done := make(chan error, 1)
	go func() { done <- read() }()
	select {
	case <-gate.started:
	case err := <-done:
		t.Fatalf("read missed input barrier: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("input barrier timed out")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !tree.mu.lockUntil(ctx) {
		t.Fatal("tree locked across private input read")
	}
	tree.mu.Unlock()
	during()
	resume()
	return <-done
}

func TestRecallSequentialOffsetCost(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(0, 8, 0))
	log := &sharedReadProbe{historyLogProbe: &historyLogProbe{treeLog: memorySQLite(t)}}
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	var treeID string
	var runs [96]string
	for i := range runs {
		run := recallRun(t, c, calls, dir, treeID, fmt.Sprintf("archive entry %02d", i), nil)
		treeID, runs[i] = run.TreeID, run.RunID
	}
	tree := c.tree(treeID)
	defer c.releaseTree(tree)
	log.watch.Store(tree)
	p := localipc.ReadSharedContextParams{TreeID: treeID, Workspace: dir, HeadSeq: taskTreeView(t, c, treeID).Seq}
	for n := range 3 {
		page := readSharedTestPage(t, c, p)
		if len(page.Items) != 32 || page.Items[0].RunID != runs[n*32] || (page.NextCursor == "") != (n == 2) {
			t.Fatalf("management page %d: %d items", n, len(page.Items))
		}
		p.Cursor = page.NextCursor
	}
	// One extra lookahead and one revalidated cursor per boundary.
	if got := log.reads.Swap(0); got != 100 || log.locked.Load() != 0 {
		t.Fatalf("management read %d inputs (%d locked)", got, log.locked.Load())
	}
	log.watch.Store(nil)
	recallRun(t, c, calls, dir, treeID, "active archive entry", func(call driverCall) {
		log.watch.Store(tree)
		defer log.watch.Store(nil)
		query := func(a driver.RecallArgs) recallPage {
			t.Helper()
			got, err := call.recall(call.ctx, a)
			var page recallPage
			if err != nil || json.Unmarshal([]byte(got.JSON), &page) != nil || len(got.JSON) > maxRecallBytes ||
				(len(page.Items) > 0) != (got.Received != nil) || got.Received != nil && got.Received() != nil {
				t.Fatalf("recall %v: %v", a, err)
			}
			return page
		}
		a := driver.RecallArgs{Keyword: "archive entry"}
		for n := range 12 {
			page := query(a)
			if len(page.Items) != 8 || page.NextOffset != ((n+1)*8)%96 {
				t.Fatalf("page %d: %d items, next %d", n, len(page.Items), page.NextOffset)
			}
			for i, item := range page.Items {
				if item.RunID != runs[n*8+i] {
					t.Fatalf("wrong page %d item %d", n, i)
				}
			}
			a.Offset = page.NextOffset
		}
		reads := log.reads.Swap(0)
		t.Logf("96 rounds, 12 pages, 12 receipts: ReadTreeInput=%d, tree locked=%d", reads, log.locked.Load())
		if reads > 107 || log.locked.Load() != 0 {
			t.Fatal("recall revisited a returned prefix or held the tree lock")
		}
		if got := query(driver.RecallArgs{Path: "src/main.go"}); len(got.Items) != 0 || log.reads.Load() != 0 {
			t.Fatal("path query read non-tool bodies")
		}
		if got := query(driver.RecallArgs{RunID: runs[71]}); len(got.Items) != 1 || got.Items[0].RunID != runs[71] || log.reads.Load() != 1 {
			t.Fatal("run filter escaped its committed bounds")
		}
		for _, i := range []int{53, 4, 77, 0} {
			a.Offset = i
			if got := query(a); len(got.Items) != 8 || got.Items[0].RunID != runs[i] {
				t.Fatalf("wrong random offset %d", i)
			}
		}
		if got := query(driver.RecallArgs{Keyword: "entry 1", Offset: 8}); len(got.Items) != 2 || got.Items[0].RunID != runs[18] {
			t.Fatal("seek hint crossed filters")
		}
		// Simulate a saved credential changing visibility before the hint.
		query(a)
		c.configMu.Lock()
		c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "FAKE", new("archive entry 00"))
		c.invalidateQuotasLocked()
		c.configMu.Unlock()
		a.Offset = 8
		if got := query(a); len(got.Items) != 8 || got.Items[0].RunID != runs[9] {
			t.Fatal("seek hint survived a change to the visible prefix")
		}
	})
}

func TestSharedScanSealedReplyAndRecovery(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(0, 8, 0))
	log := &sharedReadProbe{historyLogProbe: &historyLogProbe{treeLog: historyDiskLog(t, config)}}
	store := session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	const prefix = "visible prefix"
	first := recallRun(t, c, calls, dir, "", "first", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: prefix + strings.Repeat("x", partialTextLimit)})
		call.emit(driver.Event{Type: "assistant_end"})
		call.emit(driver.Event{Type: "delta", Text: "safe tail"})
	})
	recallRun(t, c, calls, dir, first.TreeID, "second", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: prefix + strings.Repeat("x", partialTextLimit) + "\nAutho"})
		call.emit(driver.Event{Type: "assistant_end"})
		call.emit(driver.Event{Type: "delta", Text: "rization: Bearer hidden"})
	})
	p := localipc.ReadSharedContextParams{TreeID: first.TreeID, Workspace: dir, HeadSeq: taskTreeView(t, c, first.TreeID).Seq, Keyword: prefix}
	log.pages.Store(0)
	hot := readSharedTestPage(t, c, p)
	if len(hot.Items) != 1 || hot.Items[0].RunID != first.RunID || log.pages.Load() != 0 {
		t.Fatalf("truncated replies: %d items, %d event pages", len(hot.Items), log.pages.Load())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	coldLog := &sharedReadProbe{historyLogProbe: &historyLogProbe{treeLog: historyDiskLog(t, config)}}
	cold, _, coldCalls := startTaskTreeCore(t, config, coldLog, store)
	if got := readSharedTestPage(t, cold, p); !reflect.DeepEqual(got, hot) || coldLog.pages.Load() != 0 {
		t.Fatalf("cold scan differed or reread %d pages", coldLog.pages.Load())
	}
	recallRun(t, cold, coldCalls, dir, first.TreeID, "active", func(call driverCall) {
		coldLog.pages.Store(0)
		for _, a := range []driver.RecallArgs{{Keyword: prefix}, {Ref: hot.Items[0].Ref}} {
			got, err := call.recall(call.ctx, a)
			var page recallPage
			if err != nil || json.Unmarshal([]byte(got.JSON), &page) != nil || len(page.Items) != 1 || page.Items[0].Ref != hot.Items[0].Ref || got.Received == nil || got.Received() != nil || coldLog.pages.Load() != 0 {
				t.Fatalf("recall reread %d event pages or returned unsafe content: %v", coldLog.pages.Load(), err)
			}
		}
	})
}

func TestSharedScanRechecksHeadDuringReadAndEdit(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(0, 8, 0))
	log := &sharedReadProbe{historyLogProbe: &historyLogProbe{treeLog: memorySQLite(t)}}
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	first := sharedTestRun(t, c, calls, dir, "", "original", nil)
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: first.TreeID, HeadSeq: taskTreeView(t, c, first.TreeID).Seq}
	change := localipc.UpdateSharedContextParams{Workspace: dir, TreeID: first.TreeID, BaseHeadSeq: p.HeadSeq, Ref: "1:1:1", Op: "correct", Text: "replacement"}
	update := func() {
		t.Helper()
		if err := c.UpdateSharedContext(t.Context(), change); err != nil {
			t.Fatal(err)
		}
	}
	err := log.blocked(t, tree, func() error {
		got, err := c.ReadSharedContext(t.Context(), p)
		if got.SharedContext.Items != nil {
			t.Error("returned old page after concurrent correction")
		}
		return err
	}, update)
	requireCode(t, err, errHeadConflict)
	p.HeadSeq++
	page := readSharedTestPage(t, c, p)
	if len(page.Items) != 1 || page.Items[0].Ref == change.Ref || page.Items[0].Excerpt != "replacement" {
		t.Fatalf("correction did not supersede old source: %+v", page)
	}
	change.Ref, change.BaseHeadSeq, change.Op, change.Text = page.Items[0].Ref, p.HeadSeq, "withdraw", ""
	stale := change
	stale.Op = "pin"
	err = log.blocked(t, tree, func() error { return c.UpdateSharedContext(t.Context(), stale) }, update)
	requireCode(t, err, errHeadConflict)
	p.HeadSeq++
	if got := readSharedTestPage(t, c, p); len(got.Items) != 0 {
		t.Fatal("late edit revived withdrawn source")
	}
}

func TestRecallRevalidatesAfterBlockedRead(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(0, 8, 0))
	db := memorySQLite(t)
	log := &sharedReadProbe{historyLogProbe: &historyLogProbe{treeLog: db}}
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	source := recallRun(t, c, calls, dir, "", "past", nil)
	tree := c.tree(source.TreeID)
	defer c.releaseTree(tree)
	recallRun(t, c, calls, dir, source.TreeID, "active", func(call driverCall) {
		var page driver.RecallResult
		query := func() error {
			var err error
			page, err = call.recall(call.ctx, driver.RecallArgs{Ref: "1:1:1"})
			return err
		}
		err := log.blocked(t, tree, query, func() {
			call.emit(driver.Event{Type: "delta", Text: "ordinary progress"})
		})
		if err != nil || page.Received == nil {
			t.Fatal("ordinary append invalidated active recall", err)
		}
		pending := page
		tree.mu.Lock()
		s := tree.state
		seq := s.view.Seq
		// Edits cannot normally commit on an active root. Exercise the
		// receipt validator against changed projection copies nevertheless.
		for _, op := range []string{"confirm", "exclude", "withdraw"} {
			trial := *s
			trial.shared = s.shared.clone()
			trial.applyContextChange(seq+1, contextChange{Ref: "1:1:1", Op: op})
			if trial.canReceive(seq) {
				t.Errorf("receipt accepted after %s", op)
			}
		}
		tree.mu.Unlock()
		err = log.blocked(t, tree, query, func() {
			tree.mu.Lock()
			defer tree.mu.Unlock()
			tree.lease.Load().root.meter = func(driver.ParentRef) (driver.BudgetSample, bool) {
				return driver.BudgetSample{At: time.Now(), Remaining: driver.TaskBudget{LimitedSteps: true, Duration: time.Minute}}, true
			}
		})
		if err != driver.RecallFailed || page.JSON != "" || page.Received != nil || pending.Received() == nil {
			t.Fatal("depleted step budget allowed a query or receipt", err)
		}
		tree.mu.Lock()
		tree.lease.Load().root.meter = nil
		tree.mu.Unlock()
		err = log.blocked(t, tree, query, func() {
			if err := c.CancelRun(localipc.RunParams{TreeID: source.TreeID, RunID: call.tasks.Parent.RunID}); err != nil {
				t.Fatal(err)
			}
		})
		if err != driver.RecallFailed || page.JSON != "" || page.Received != nil || pending.Received() == nil {
			t.Fatal("cancelled root returned a late page or accepted a receipt", err)
		}
	})
	kinds := eventKinds(readTree(t, db, source.TreeID))
	if countMethod(kinds, contextRecall) != 1 || countMethod(kinds, contextReceived) != 0 {
		t.Fatal("stale recall or receipt committed", kinds)
	}
}
