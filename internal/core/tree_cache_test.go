package core

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestIdleTreeBudgetBoundaries(t *testing.T) {
	q := &idleTreeCache{}
	add := func(base, frames int64) *turnTree {
		tr := &turnTree{state: emptyTree(session.NewID()), seeded: true}
		tr.state.view.Seq = 1
		tr.idle.entry = q.pending.PushBack(tr)
		q.trim(tr, base-tr.state.history.bytes, frames)
		return tr
	}
	a := add(1<<20, 1)
	b := add(maxIdleBytes-maxIdleReplay-1<<20, maxIdleReplay-1)
	if q.next() != nil || q.bytes != maxIdleBytes || q.replay != maxIdleReplay {
		t.Fatal("trimmed at equality")
	}
	q.remove(b)
	b = add(maxIdleBytes-maxIdleReplay-1<<20, maxIdleReplay)
	if q.next() != a.idle.entry {
		t.Fatal("did not pick oldest window")
	}
	if clear, drop := q.trim(a, 0, 0); !clear || drop || q.next() != nil || q.replay != maxIdleReplay || q.bytes != maxIdleBytes {
		t.Fatal("did not stop at equality")
	}
	q.remove(b)
	b = add(maxIdleBytes-1<<20+1, 1)
	if q.next() != b.idle.entry {
		t.Fatal("dropped a projection before clearing all windows")
	}
	q.trim(b, 0, 0)
	if q.bytes != maxIdleBytes+1 || q.next() != a.idle.entry {
		t.Fatal("untrimmed projection pressure")
	}
	if clear, drop := q.trim(a, 0, 0); !clear || !drop || a.state != nil || a.cold.head != 1 || q.next() != nil {
		t.Fatal("oldest projection was not unloaded")
	}
	q.remove(b)
	a = add(maxIdleBytes, 0)
	b = add(maxIdleBytes+1, 0)
	if a.state == nil || b.state != nil || q.next() != nil || q.bytes != maxIdleBytes {
		t.Fatal("oversize tree displaced a fitting tree")
	}
}

// Call in a synctest bubble after all public operations have returned.
func checkIdleCache(t *testing.T, c *Core) {
	t.Helper()
	synctest.Wait()
	q := c.treeCache
	if q.running || q.pending.Len() != 0 || q.ready.Len() > maxIdleTrees || q.bytes > maxIdleBytes || q.replay > maxIdleReplay {
		t.Fatalf("cache not converged: %d pending, %d ready, %d bytes, %d replay", q.pending.Len(), q.ready.Len(), q.bytes, q.replay)
	}
	var total, replay int64
	for e := q.ready.Front(); e != nil; e = e.Next() {
		tr := e.Value.(*turnTree)
		if tr.refs != 0 || tr.idle.entry != e || !tr.recoverable() || c.trees[tr.id] != tr {
			t.Fatal("invalid cache member")
		}
		if !c.server.TrimIdleTree(tr.id, tr.state.view.Seq, func(snapshot, frames int64) (bool, bool) {
			h := tr.state.history.bytes
			if tr.graph != nil {
				frames += int64(len(tr.graph.versions)-1) * h
			}
			if tr.idle.base != h+snapshot || tr.idle.replay != frames {
				t.Fatal("resident references disagree with accounting")
			}
			replay += frames
			total += h + snapshot + frames
			return false, false
		}) {
			t.Fatal("missing IPC projection")
		}
	}
	if q.bytes != total || q.replay != replay {
		t.Fatalf("totals %d / %d, want %d / %d", q.bytes, q.replay, total, replay)
	}
}

func requireCold(t *testing.T, c *Core, id string, head int64) *turnTree {
	t.Helper()
	checkIdleCache(t, c)
	tr := c.trees[id]
	if tr == nil || tr.cold == nil || tr.cold.head != head || !tr.seeded || tr.state != nil || tr.graph != nil ||
		tr.idle.entry != nil || tr.rewind != nil || tr.unverified != nil || tr.refs != 0 || tr.problem != nil {
		t.Fatal("missing cold boundary or retained projection")
	}
	return tr
}

func readIdleRoot(t *testing.T, c *Core, dir, id string, head int64) {
	t.Helper()
	got, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
	if err != nil || got.RootView.HeadSeq != head {
		t.Fatalf("root view at %d: %+v, %v", head, got, err)
	}
}

func fillIdleCache(t *testing.T, c *Core, log *session.SQLiteStore, dir string) []string {
	t.Helper()
	ids := make([]string, maxIdleTrees)
	for i := range ids {
		id := session.NewID()
		ids[i] = id
		appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "other")
		readIdleRoot(t, c, dir, id, 3)
	}
	checkIdleCache(t, c)
	if c.treeCache.ready.Len() != maxIdleTrees {
		t.Fatal("wrong settled tree count")
	}
	return ids
}

func TestIdleTreeColdReadSubscribeAndWrite(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		db := historyDiskLog(t, config)
		id := session.NewID()
		start := rootViewRecordedStart(t, dir, id)
		appendRootViewRun(t, db, id, 0, start, "private reply")
		listener := newTestListener()
		c := startTestCore(t, config, listener, db, noACPBackend(t))
		a := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupWorkflows)
		b := connectTest(t, listener)
		params := localipc.SubscribeParams{TreeID: id, AfterSeq: 3}
		sessionWireError(t, a, "missing", "subscribe", params, "tree_not_found")
		list, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir})
		if err != nil || len(list.Sessions) != 1 || list.Sessions[0].TreeID != id {
			t.Fatal(list, err)
		}
		sessionWireError(t, a, "listed", "subscribe", params, "tree_not_found")
		gate := localipc.CheckpointParams{Workspace: other, TreeID: id, RunID: session.NewID(), GateID: "gate", ApprovalID: "1", Decision: driver.Allow}
		rejectGate := func(method string) {
			t.Helper()
			if got := callWire(t, a, method, method, gate); got != (localipc.Error{RequestID: method, Code: "interaction_not_pending"}) {
				t.Fatalf("unexpected gate response: %#v", got)
			}
			sessionWireError(t, a, "after-"+method, "subscribe", params, "tree_not_found")
		}
		rejectGate(localipc.WorkflowGateAnswer)
		gate.Decision, gate.Input = "", &workflow.Input{NodeID: "producer", AttemptNo: 1, OutputPort: "doc", InputPort: "doc",
			TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 3}
		rejectGate(localipc.WorkflowGatePreview)
		_, err = c.RootView(localipc.RootViewParams{Workspace: other, TreeID: id})
		requireCode(t, err, errNotFound)
		_, err = c.PrepareHandoff(localipc.PrepareHandoffParams{Workspace: other, TreeID: id})
		requireCode(t, err, errWorkspaceMismatch)
		_, err = c.StartTurn(localipc.StartTurnParams{Workspace: other, SessionID: &id, Input: "foreign"})
		requireCode(t, err, errWorkspaceMismatch)
		sessionWireError(t, a, "foreign", "subscribe", params, "tree_not_found")
		readIdleRoot(t, c, dir, id, 3)
		ack := subscribeWire(t, a, "old", id, 3)
		if ack.Mode != "replay" || ack.HeadSeq != 3 {
			t.Fatal(ack)
		}
		unsubscribe := func(key, sub string) {
			resultWire[localipc.Empty](t, callWire(t, a, key, "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: sub}), key)
		}
		unsubscribe("old-stop", "old")
		for range 10 {
			readIdleRoot(t, c, dir, id, 3)
		}
		checkIdleCache(t, c)
		if c.treeCache.ready.Len() != 1 {
			t.Fatal("pure reads counted more than once")
		}
		ids := fillIdleCache(t, c, db, other)
		tr := requireCold(t, c, id, 3)
		if got := resultWire[localipc.SubscribeResult](t, callWire(t, a, "old", "subscribe", params), "old"); got != ack {
			t.Fatal("changed receipt", got)
		}
		sessionWireError(t, a, "old", "subscribe", localipc.SubscribeParams{TreeID: id}, "request_id_conflict")
		requireCold(t, c, id, 3)

		// All three paths must join the original tree, with exactly one
		// committed rename on either side of subscription registration.
		tr.mu.Lock()
		if err := a.Send("fresh", "subscribe", params); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 2)
		go func() {
			got, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
			if err == nil && got.RootView.HeadSeq != 3 && got.RootView.HeadSeq != 4 {
				err = errors.New("mixed read boundary")
			}
			done <- err
		}()
		go func() {
			done <- c.RenameRoot(t.Context(), localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "new"})
		}()
		synctest.Wait()
		if tr.refs != 3 || c.trees[id] != tr {
			t.Fatalf("cold contenders did not share the slot: %d", tr.refs)
		}
		tr.mu.Unlock()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		got := resultWire[localipc.SubscribeResult](t, readWire(t, a), "fresh")
		if got.Mode != "replay" || got.HeadSeq != 3 && got.HeadSeq != 4 || readWire(t, a).(localipc.Event).Event.Seq != 4 {
			t.Fatal("missed or reordered commit", got)
		}
		if got := subscribeWire(t, b, "second", id, 0); got.Mode != "snapshot" || got.HeadSeq != 4 || readWire(t, b).(localipc.Snapshot).View.Seq != 4 {
			t.Fatal("wrong fallback boundary", got)
		}
		sessionWireError(t, a, "ahead", "subscribe", localipc.SubscribeParams{TreeID: id, AfterSeq: 5}, "cursor_ahead")
		unsubscribe("stop", "fresh")
		checkIdleCache(t, c)
		if tr.refs != 1 || tr.idle.entry != nil || tr.state == nil {
			t.Fatal("unsubscribing one peer dropped both pins")
		}
		page, err := c.RootTurns(t.Context(), localipc.RootTurnsParams{Workspace: dir, TreeID: id, HeadSeq: 2})
		if err != nil || len(page.RootTurns.Turns) != 1 || page.RootTurns.Turns[0].State != running || page.RootTurns.Turns[0].Reply[0].Text != "private reply" {
			t.Fatal("fixed head mixed in later rows", page, err)
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		requireCold(t, c, ids[0], 3)
		rows := readTree(t, db, id)
		want := int64(8192)
		for _, row := range rows {
			want += 128 + int64(len(row.Payload))
		}
		if len(rows) != 4 || tr.state.history.bytes != want || tr.refs != 0 || tr.idle.entry == nil {
			t.Fatal("wrong durable count, raw size or disconnect accounting")
		}
	})
}

func TestIdleTreeProtectedStates(t *testing.T) {
	states := map[string]func(*turnTree){
		"lease":       func(tr *turnTree) { tr.lease.Store(&turn{}) },
		"lost run":    func(tr *turnTree) { tr.state.active = session.NewID() },
		"interaction": func(tr *turnTree) { tr.state.view.Pending = []localipc.Pending{{Kind: "approval"}} },
		"steer":       func(tr *turnTree) { tr.state.pendingSteers = []string{"queued"} },
		"workflow":    func(tr *turnTree) { tr.state.workflow = &workflow.Runtime{} },
		"decision": func(tr *turnTree) {
			tr.state.workflow = &workflow.Runtime{Completed: true, NeedsDecision: &workflow.Decision{}}
		},
		"sealed":      func(tr *turnTree) { tr.problem = errStorage },
		"unpublished": func(tr *turnTree) { tr.seeded = false },
		"rewind":      func(tr *turnTree) { tr.rewind = &rewindAuthorization{head: 3} },
		"handoff":     func(tr *turnTree) { tr.unverified = &handoffRecord{BaseSeq: 3} },
	}
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		db := historyDiskLog(t, config)
		c := startTestCore(t, config, newTestListener(), db, noACPBackend(t))
		held := make(map[string]*turnTree)
		for name, protect := range states {
			id := session.NewID()
			appendRootViewRun(t, db, id, 0, rootViewRecordedStart(t, dir, id), "keep")
			readIdleRoot(t, c, dir, id, 3)
			tr := c.tree(id)
			tr.mu.Lock()
			protect(tr)
			tr.mu.Unlock()
			held[name] = tr
			c.releaseTree(tr)
		}
		fillIdleCache(t, c, db, dir)
		for name, tr := range held {
			if tr.state == nil || tr.idle.entry != nil || tr.cold != nil || tr.recoverable() {
				t.Fatal(name, "protected state was eligible")
			}
			if tr.rewind != nil || tr.unverified != nil {
				if err := c.RenameRoot(t.Context(), localipc.RenameRootParams{Workspace: dir, TreeID: tr.id, BaseHeadSeq: 3, Title: "changed"}); err != nil {
					t.Fatal(err)
				}
				checkIdleCache(t, c)
				if tr.idle.entry == nil || tr.rewind != nil || tr.unverified != nil {
					t.Fatal(name, "expired credential retained tree")
				}
			}
		}
	})
	if c := startTestCore(t, t.TempDir(), newTestListener(), memorySQLite(t), noACPBackend(t)); c.treeCache != nil {
		t.Fatal("memory store enabled eviction")
	}
	c, pipe, err := StartEphemeral(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer pipe.Close()
	if c.treeCache != nil {
		t.Fatal("ephemeral Core enabled eviction")
	}
}

func writeIdleOutput(t *testing.T, c *Core, dir string, n int) (*turnTree, string) {
	t.Helper()
	id := session.NewID()
	start := rootViewRecordedStart(t, dir, id)
	tr := c.tree(id)
	defer c.releaseTree(tr)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.state = emptyTree(id)
	commit := func(kind string, record any) {
		if err := c.commit(t.Context(), tr, kind, record); err != nil {
			t.Fatalf("%s at %d: %v", kind, tr.state.view.Seq, err)
		}
	}
	commit(runStarted, start)
	text := strings.Repeat("x", 248<<10)
	for range n {
		commit(driverOutput, outputRecord{RunID: start.RunID, Event: driver.Event{Type: "delta", Text: text}})
	}
	commit(runFinished, finishRecord{RunID: start.RunID, State: completed})
	return tr, start.RunID
}

func TestIdleTreeOversizeAndWindowPressure(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		db := historyDiskLog(t, config)
		c := startTestCore(t, config, newTestListener(), db, noACPBackend(t))
		a, _ := writeIdleOutput(t, c, dir, 3)
		b, _ := writeIdleOutput(t, c, dir, 6)
		checkIdleCache(t, c)
		if a.idle.replay != 0 || b.idle.replay == 0 || a.state == nil {
			t.Fatal("windows were not cleared in last-release order")
		}
		bytes, replay := c.treeCache.bytes, c.treeCache.replay
		large, run := writeIdleOutput(t, c, dir, 42)
		requireCold(t, c, large.id, 44)
		if bytes != c.treeCache.bytes || replay != c.treeCache.replay {
			t.Fatal("oversized tree flushed other entries")
		}
		readIdleRoot(t, c, dir, large.id, 44)
		requireCold(t, c, large.id, 44)
		p := localipc.RootTurnItemsParams{Workspace: dir, TreeID: large.id, RunID: run, Section: "body", HeadSeq: 7}
		var text strings.Builder
		for i := 0; i < 3; i++ {
			page, err := c.RootTurnItems(t.Context(), p)
			if err != nil || page.RootTurnItems.HeadSeq != p.HeadSeq {
				t.Fatal("cold body page", err)
			}
			for _, item := range page.RootTurnItems.Items {
				text.WriteString(item.Text)
			}
			requireCold(t, c, large.id, 44)
			if page.RootTurnItems.EOF {
				if i == 0 || text.String() != strings.Repeat("x", 6*(248<<10)) {
					t.Fatal("wrong body prefix across cold pages", text.Len())
				}
				return
			}
			next := page.RootTurnItems.Next
			p.ItemIndex, p.Offset = next.ItemIndex, next.Offset
		}
		t.Fatal("cold body cursor did not finish")
	})
}

func TestIdleTreeWorkflowLifetimeAndRecovery(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		id := session.NewID()
		root, _, _ := workflowControlFixture(t, config, id)
		log, l := historyDiskLog(t, config), newTestListener()
		appendSelectionTestRow(t, log, id, 0, runStarted, root)
		c := startTestCore(t, config, l, log, noACPBackend(t))
		p := localipc.WorkflowViewParams{Workspace: root.Workspace, TreeID: id}
		first, err := c.WorkflowView(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		tr := c.trees[id]
		checkIdleCache(t, c)
		if tr.idle.entry != nil || tr.refs != 0 {
			t.Fatal("lost supervisor was eligible")
		}
		sub := localipc.WorkflowSubscribeParams{Workspace: p.Workspace, TreeID: id, AfterStateSeq: 1}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream, err := c.WorkflowSubscribe(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		stopRead, stop := context.WithCancel(ctx)
		stop()
		if _, err := stream.Next(stopRead); err != context.Canceled {
			t.Fatal(err)
		}
		peer := versionedPeer(t, l, localipc.GroupWorkflows)
		if err := peer.Send("ack", localipc.WorkflowSubscribe, sub); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if tr.refs != 2 {
			t.Fatal("missing pin while blocked sending ACK or after cancelling only Next")
		}
		pending := first.WorkflowView.Items[len(first.WorkflowView.Items)-2].Pending
		err = c.WorkflowResolveRun(localipc.WorkflowResolveRunParams{Workspace: p.Workspace, TreeID: id, RunID: root.RunID,
			PendingID: pending.PendingID, ExpectedStateSeq: 1, State: failed, Confirmed: true, Terminate: true})
		if err != nil {
			t.Fatal(err)
		}
		if d, err := stream.Next(ctx); err != nil || d.PrevStateSeq != 1 || d.StateSeq != 2 {
			t.Fatal(d, err)
		}
		cancel()
		checkIdleCache(t, c)
		if tr.refs != 1 || tr.idle.entry != nil || len(tr.graph.versions) != 2 {
			t.Fatal("ACK waiter lost its history")
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		checkIdleCache(t, c)
		if tr.refs != 0 || tr.idle.replay <= tr.state.history.bytes {
			t.Fatal("failed ACK did not release pin and charge old graph")
		}
		peer = versionedPeer(t, l, localipc.GroupWorkflows)
		sub.AfterStateSeq = 2
		ack := resultWire[localipc.WorkflowSubscribeResult](t, callWire(t, peer, "quiet", localipc.WorkflowSubscribe, sub), "quiet")
		checkIdleCache(t, c)
		if tr.refs != 1 || tr.idle.entry != nil {
			t.Fatal("quiet stream did not pin the tree")
		}
		resultWire[localipc.Empty](t, callWire(t, peer, "stop", "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: "quiet"}), "stop")
		h := tr.graph
		checkIdleCache(t, c)
		writeIdleOutput(t, c, dir, 9)
		checkIdleCache(t, c)
		if tr.graph != h || len(h.versions) != 1 || cap(h.versions) != 1 || h.versions[0].StateSeq != 2 || tr.idle.replay != 0 {
			t.Fatal("window pressure did not drop the old graph and frames together")
		}
		fillIdleCache(t, c, log, dir)
		requireCold(t, c, id, 2)
		if h.versions != nil || resultWire[localipc.WorkflowSubscribeResult](t, callWire(t, peer, "quiet", localipc.WorkflowSubscribe, sub), "quiet") != ack {
			t.Fatal("retained old graphs or changed the original ACK")
		}
		requireCold(t, c, id, 2)
		sub.AfterStateSeq = 1
		sessionWireError(t, peer, "gap", localipc.WorkflowSubscribe, sub, "cursor_expired")
		last, err := c.WorkflowView(t.Context(), p)
		if err != nil || last.WorkflowView.StateSeq != 2 || tr.graph == h || len(tr.graph.versions) != 1 || !tr.state.workflow.Terminated {
			t.Fatal("cold graph did not match confirmed resolution", err)
		}
		checkIdleCache(t, c)
		if tr.refs != 0 || tr.idle.replay != 0 {
			t.Fatal("expired cursor leaked a pin or replay")
		}
		sub.AfterStateSeq = 2
		stream, err = c.WorkflowSubscribe(context.Background(), sub)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := stream.Next(t.Context()); !errors.Is(err, errClosing) || tr.refs != 0 {
			t.Fatal("shutdown did not retire a quiet subscription", err)
		}
	})
}

type coldHistoryProbe struct {
	*historyLogProbe
	mode string
}

func (l *coldHistoryProbe) WalkCommitted(ctx context.Context, id string, after int64, visit func(session.TreeEvent) error) error {
	return l.historyLogProbe.WalkCommitted(ctx, id, after, func(row session.TreeEvent) error {
		if l.mode == "short" && row.Seq > 2 {
			return nil
		}
		if l.mode == "changed" && row.Seq == 2 {
			row.Payload = bytes.ReplaceAll(row.Payload, []byte("original"), []byte("replaced"))
		}
		return visit(row)
	})
}

func TestIdleTreeColdConfirmationAndPrefix(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		id := session.NewID()
		db, l := historyDiskLog(t, config), newTestListener()
		appendRootViewRun(t, db, id, 0, rootViewRecordedStart(t, dir, id), "original")
		probe := &coldHistoryProbe{historyLogProbe: &historyLogProbe{treeLog: db}}
		c := startTestCore(t, config, l, probe, noACPBackend(t))
		peer := connectTest(t, l)
		p := localipc.SubscribeParams{TreeID: id, AfterSeq: 3}
		probe.confirmErr = session.ErrTreeCommitUnknown
		_, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
		requireCode(t, err, errStorage)
		sessionWireError(t, peer, "unseeded", "subscribe", p, "tree_not_found")
		probe.confirmErr = nil
		readIdleRoot(t, c, dir, id, 3)
		appendSelectionTestRow(t, db, id, 3, rootRenamed, renameRecord{Title: "incremental"})
		readIdleRoot(t, c, dir, id, 4)
		rows := readTree(t, db, id)
		want := int64(8192)
		for _, row := range rows {
			want += 128 + int64(len(row.Payload))
		}
		if c.trees[id].state.history.bytes != want {
			t.Fatal("incremental history counted public or duplicate bytes")
		}
		fillIdleCache(t, c, db, other)
		requireCold(t, c, id, 4)
		appendSelectionTestRow(t, db, id, 4, rootRenamed, renameRecord{Title: "while cold"})
		for _, mode := range []string{"changed", "short", "uncertain"} {
			probe.mode = mode
			if mode == "uncertain" {
				probe.confirmErr = session.ErrTreeCommitUnknown
			}
			sessionWireError(t, peer, mode, "subscribe", p, "tree_not_found")
			requireCold(t, c, id, 4)
		}
		probe.mode, probe.confirmErr = "", nil
		if got := subscribeWire(t, peer, "confirmed", id, 3); got.HeadSeq != 5 || got.Mode != "snapshot" || readWire(t, peer).(localipc.Snapshot).View.Seq != 5 {
			t.Fatal("failed to refresh the original generation", got)
		}
	})
}

func TestIdleTreeRunOwnershipAndLateCalls(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeCoreConfig(t, config, "http://127.0.0.1")
	synctest.Test(t, func(t *testing.T) {
		db, calls := historyDiskLog(t, config), make(chan driverCall, 2)
		c := startTestCore(t, config, newTestListener(), db, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
			return &testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}, nil
		})
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "first"})
		if err != nil {
			t.Fatal(err)
		}
		call := <-calls
		tr := c.trees[run.TreeID]
		checkIdleCache(t, c)
		if tr.refs != 1 || tr.lease.Load() == nil || tr.idle.entry != nil {
			t.Fatal("start returned without transferring its reference")
		}
		call.emit(driver.Event{Type: "delta", Text: "done"})
		call.finish <- nil
		checkIdleCache(t, c)
		if tr.refs != 0 || tr.lease.Load() != nil || tr.idle.entry == nil {
			t.Fatal("scheduler did not release the finished tree")
		}
		head := tr.state.view.Seq
		ids := fillIdleCache(t, c, db, dir)
		requireCold(t, c, run.TreeID, head)
		call.emit(driver.Event{Type: "delta", Text: "late"})
		if call.tasks.Lookup != nil {
			if _, ok := call.tasks.Lookup(run.TreeID); ok {
				t.Fatal("retired invocation could still look up a child")
			}
		}
		requireCold(t, c, run.TreeID, head)
		for range 2 {
			if err := c.CancelSubtree(driver.ParentRef{TreeID: run.TreeID, TaskID: run.TreeID, RunID: run.RunID, Seq: 1}); err != nil {
				t.Fatal(err)
			}
		}
		requireStatus(t, c, localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID}, completed)
		if len(calls) != 0 || len(readTree(t, db, run.TreeID)) != int(head) {
			t.Fatal("late callback or repeated cancel appended or dispatched")
		}
		for _, id := range ids {
			readIdleRoot(t, c, dir, id, 3)
		}
		requireCold(t, c, run.TreeID, head)
		next, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &run.TreeID, Input: "next"})
		if err != nil || next.TreeID != run.TreeID || next.RunID == run.RunID {
			t.Fatal(next, err)
		}
		second := <-calls
		second.finish <- nil
		checkIdleCache(t, c)
		if len(calls) != 0 || c.trees[run.TreeID] != tr || len(tr.state.runs) != 2 || tr.state.runs[next.RunID] != completed {
			t.Fatal("cold continuation replaced the tree or ran more than once")
		}
	})
}
