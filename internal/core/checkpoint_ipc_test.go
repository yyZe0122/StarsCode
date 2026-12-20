package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func TestRewindShutdownWaitsForReceiptBeforeRecovery(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
	synctest.Test(t, func(t *testing.T) {
		a, listener, calls := startTaskTreeCore(t, config, nil, session.NewMemory())
		run, root, finish := startTaskTreeRun(t, a, calls, localipc.StartTurnParams{Workspace: dir})
		checkpointNativeCall(t, root.ctx, tools.New(), dir, "write", `{"path":"draft","content":"value"}`)
		finish()
		waitTaskLease(t, a, run)
		before := readTree(t, a.ownedDB, run.TreeID)
		p := localipc.CheckpointParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: before[len(before)-1].Seq}
		sender := connectTest(t, listener)
		plan := resultWire[localipc.CheckpointResult](t, callWire(t, sender, "preview", localipc.RewindPreview, p), "preview")
		p.Token, p.Scope = plan.Checkpoint.Token, "both"

		// Pause after the file change, just before the real event + receipt transaction.
		synctest.Wait()
		entered, resume := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		a.log = logHook{SQLiteStore: a.ownedDB, append: func(ctx context.Context, id string, head int64, kind string, raw json.RawMessage) (session.TreeEvent, error) {
			if kind == contextChanged {
				close(entered)
				<-resume
			}
			return appendFixtureEvent(a.ownedDB, ctx, id, head, kind, raw)
		}}
		if err := sender.Send("apply", localipc.RewindApply, p); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-entered:
		default:
			t.Fatal("rewind did not reach the audit append")
		}
		if _, err := os.Stat(filepath.Join(dir, "draft")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("file change not published: %v", err)
		}
		go a.Close()
		<-listener.closed
		next := newTestListener()
		var b *Core
		var err error
		started := make(chan struct{})
		go func() {
			b, err = start(t.Context(), config, startOptions{listen: next.listen})
			close(started)
		}()
		synctest.Wait()
		select {
		case <-started:
			if b != nil {
				_ = b.Close()
			}
			t.Fatalf("successor returned before settlement: %v", err)
		default:
		}
		key := localipc.GetCommandReceiptParams{OriginInstance: a.InstanceID(), RequestID: "apply", Method: localipc.RewindApply}
		pending, readErr := a.ownedDB.GetCommandReceipt(t.Context(), key.OriginInstance, key.RequestID, key.Method)
		if readErr != nil || pending.State != "pending" {
			t.Fatalf("live receipt during shutdown: %+v, %v", pending, readErr)
		}
		release()
		<-started
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		if err := a.Wait(); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ownedDB.GetTree(t.Context(), p.TreeID); err == nil {
			t.Fatal("successor recovered with old database still open")
		}
		peer := connectTest(t, next)
		got := resultWire[localipc.GetCommandReceiptResult](t, callWire(t, peer, "lookup", localipc.GetCommandReceipt, key), "lookup").CommandReceipt
		var reply struct{ Value localipc.CheckpointResult }
		if got.State != "done" || json.Unmarshal([]byte(got.Reply), &reply) != nil || reply.Value.Checkpoint.Status != "applied" || reply.Value.Checkpoint.Applied != 1 {
			t.Fatalf("recovered rewind receipt: %+v", got)
		}
		after := readTree(t, b.ownedDB, p.TreeID)
		var change contextChange
		if len(after) != len(before)+1 || !reflect.DeepEqual(before, after[:len(before)]) ||
			after[len(before)].Seq != p.HeadSeq+1 || after[len(before)].Type != contextChanged ||
			json.Unmarshal(after[len(before)].Payload, &change) != nil || change.Op != turnRewound || change.RunID != p.RunID || change.Scope != p.Scope {
			t.Fatalf("rewind history after recovery: %+v", after)
		}
	})
}

func TestCheckpointRewindScopesAndReplay(t *testing.T) {
	for _, scope := range []string{"code", "conversation", "both"} {
		t.Run(scope, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
			log, store := historyDiskLog(t, config), session.NewMemory()
			c, l, calls := startTaskTreeCore(t, config, log, store)
			run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
			p := localipc.CheckpointParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: 1}
			if _, err := c.CheckpointCommand(t.Context(), localipc.RewindPreview, p); !errors.Is(err, errRunBusy) {
				t.Fatalf("running preview: %v", err)
			}
			checkpointNativeCall(t, root.ctx, tools.New(), dir, "write", `{"path":"created","content":"protected"}`)
			writeWorktreeFixture(t, filepath.Join(dir, "shell"), "outside")
			root.emit(driver.Event{Type: "delta", Text: "private reply"})
			finish()
			waitTaskLease(t, c, run)
			before := readTree(t, log, run.TreeID)
			p.HeadSeq = before[len(before)-1].Seq
			peer := versionedPeer(t, l, localipc.GroupCore)
			command := func(id, method string) localipc.CheckpointReply {
				t.Helper()
				return resultWire[localipc.CheckpointResult](t, callWire(t, peer, id, method, p), id).Checkpoint
			}
			d := command("diff", localipc.TurnDiff)
			if d.Diff == nil || d.Diff.Kind != session.CheckpointNative || len(d.Diff.Entries) != 1 || d.Diff.Entries[0].Path != "created" {
				t.Fatalf("turn diff: %+v", d.Diff)
			}
			plan := command("preview", localipc.RewindPreview)
			if plan.Status != "ready" || plan.TurnCount != 1 || !plan.NativeOnly || len(plan.Paths) != 1 {
				t.Fatalf("plan: %+v", plan)
			}
			p.Token, p.Scope = plan.Token, scope
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := c.CheckpointCommand(ctx, localipc.RewindApply, p); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled: %v", err)
			}
			got := command("apply", localipc.RewindApply)
			if got.Status != "applied" || got.Scope != scope {
				t.Fatalf("receipt: %+v", got)
			}
			if _, err := c.CheckpointCommand(t.Context(), localipc.RewindApply, p); err == nil {
				t.Fatal("duplicate rewind accepted")
			}
			if _, err := os.Stat(filepath.Join(dir, "created")); (scope == "conversation" && err != nil) || (scope != "conversation" && !errors.Is(err, os.ErrNotExist)) {
				t.Fatalf("file: %v", err)
			}
			if checkpointRead(t, filepath.Join(dir, "shell")) != "outside" {
				t.Fatal("shell write changed")
			}
			after := readTree(t, log, run.TreeID)
			if len(after) != len(before)+1 || !reflect.DeepEqual(before, after[:len(before)]) {
				t.Fatal("rewind rewrote audit history")
			}
			_ = peer.Close()
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, _, _ = startTaskTreeCore(t, config, historyDiskLog(t, config), store)
			for _, h := range []int64{p.HeadSeq, p.HeadSeq + 1} {
				page, err := c.RootTurns(t.Context(), localipc.RootTurnsParams{TreeID: p.TreeID, Workspace: dir, HeadSeq: h, IncludeInput: true})
				want := 1
				if h > p.HeadSeq && scope != "code" {
					want = 0
				}
				if err != nil || len(page.RootTurns.Turns) != want {
					t.Fatalf("head %d, want %d: %+v %v", h, want, page, err)
				}
			}
			v, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: p.TreeID})
			if err != nil {
				t.Fatal(err)
			}
			page, err := c.ReadSharedContext(t.Context(), localipc.ReadSharedContextParams{TreeID: p.TreeID, Workspace: dir, HeadSeq: p.HeadSeq + 1})
			if err != nil {
				t.Fatal(err)
			}
			if scope == "code" {
				if len(page.SharedContext.Items) == 0 || v.RootView.RootReply.Text != "private reply" {
					t.Fatal("code rewind withdrew conversation")
				}
			} else {
				if len(page.SharedContext.Items) != 0 || v.RootView.RootReply.Text != "" {
					t.Fatal("withdrawn text returned after replay")
				}
				_, err = c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &p.TreeID, Input: "next"})
				if !errors.Is(err, errContextWithdrawn) {
					t.Fatalf("old backend still eligible: %v", err)
				}
			}
		})
	}
}

func TestRewindBothConflictPreservesConversation(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
	c, _, calls := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	checkpointNativeCall(t, root.ctx, tools.New(), dir, "write", `{"path":"draft","content":"one"}`)
	finish()
	waitTaskLease(t, c, run)
	head := taskTreeView(t, c, run.TreeID).Seq
	p := localipc.CheckpointParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: head}
	plan, err := c.CheckpointCommand(t.Context(), localipc.RewindPreview, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Token, p.Scope = plan.Checkpoint.Token, "both"
	file := filepath.Join(dir, "draft")
	writeWorktreeFixture(t, file, "later")
	if _, err := c.CheckpointCommand(t.Context(), localipc.RewindApply, p); !errors.Is(err, errRewindConflict) {
		t.Fatalf("conflicting code: %v", err)
	}
	if checkpointRead(t, file) != "later" || taskTreeView(t, c, run.TreeID).Seq != head {
		t.Fatal("both partially applied without a valid preflight")
	}
	p.Scope = "conversation"
	if _, err := c.CheckpointCommand(t.Context(), localipc.RewindApply, p); err == nil {
		t.Fatal("consumed token reused after conflict")
	}
}

func TestRewindRejectsUnconfirmedDeliveryAndPendingInteraction(t *testing.T) {
	s := emptyTree(session.NewID())
	s.handoffs = map[string]handoffAttempt{session.NewID(): {reason: string(driver.HandoffUnconfirmed)}}
	if !errors.Is(s.rewindBoundary(), localipc.CommandError(driver.HandoffUnconfirmed)) {
		t.Fatal("unconfirmed handoff admitted")
	}
	s.handoffs = nil
	for _, kind := range []string{localipc.ApprovalKind, localipc.QuestionKind} {
		s.view.Pending = []localipc.Pending{{Kind: kind, ID: "2", TaskID: s.view.TreeID}}
		if !errors.Is(s.rewindBoundary(), errRunBusy) {
			t.Fatalf("admitted pending %s", kind)
		}
	}
}

func TestRewindLateAppendFailureReportsCodeOnly(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
	log := historyDiskLog(t, config)
	hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, h int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
		if typ == contextChanged {
			return session.TreeEvent{}, session.ErrTreeSeqConflict
		}
		return appendFixtureEvent(log, ctx, id, h, typ, p)
	}}
	c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	checkpointNativeCall(t, root.ctx, tools.New(), dir, "write", `{"path":"draft","content":"value"}`)
	finish()
	waitTaskLease(t, c, run)
	p := localipc.CheckpointParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	plan, err := c.CheckpointCommand(t.Context(), localipc.RewindPreview, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Token, p.Scope = plan.Checkpoint.Token, "both"
	receipt, err := c.CheckpointCommand(t.Context(), localipc.RewindApply, p)
	if err != nil || receipt.Checkpoint.Status != "code_applied_only" || receipt.Checkpoint.Applied != 1 {
		t.Fatalf("late failure: %+v %v", receipt, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "draft")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("code not restored: %v", err)
	}
	if taskTreeView(t, c, run.TreeID).Seq != p.HeadSeq {
		t.Fatal("conversation changed after append failure")
	}
}

func TestRewindKeepsEarlierTurnAndPinnedHistory(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
	log, store := historyDiskLog(t, config), session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	first, _, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	finish()
	waitTaskLease(t, c, first)
	second, _, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID})
	finish()
	waitTaskLease(t, c, second)
	p := localipc.CheckpointParams{Workspace: dir, TreeID: first.TreeID, RunID: second.RunID, HeadSeq: taskTreeView(t, c, first.TreeID).Seq}
	plan, err := c.CheckpointCommand(t.Context(), localipc.RewindPreview, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Token, p.Scope = plan.Checkpoint.Token, "conversation"
	if _, err := c.CheckpointCommand(t.Context(), localipc.RewindApply, p); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, _, _ = startTaskTreeCore(t, config, historyDiskLog(t, config), store)
	query := localipc.RootTurnsParams{Workspace: dir, TreeID: first.TreeID, HeadSeq: p.HeadSeq + 1}
	page, err := c.RootTurns(t.Context(), query)
	if err != nil || len(page.RootTurns.Turns) != 1 || page.RootTurns.Turns[0].RunID != first.RunID || page.RootTurns.HasMore {
		t.Fatalf("effective turns: %+v %v", page, err)
	}
	v, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: first.TreeID})
	if err != nil || v.RootView.RunID != first.RunID {
		t.Fatalf("latest visible root: %+v %v", v, err)
	}
	query.RunID = second.RunID
	if _, err := c.RootTurns(t.Context(), query); err == nil {
		t.Fatal("hidden turn fetched by id at current head")
	}
	usage := localipc.TurnUsageParams{Workspace: dir, TreeID: first.TreeID, RunID: second.RunID, HeadSeq: query.HeadSeq}
	if _, err := c.TurnUsage(t.Context(), usage); err != errInvalidHistoryCursor {
		t.Fatalf("hidden usage at current head: %v", err)
	}
	query.HeadSeq = p.HeadSeq
	page, err = c.RootTurns(t.Context(), query)
	if err != nil || len(page.RootTurns.Turns) != 1 || page.RootTurns.Turns[0].RunID != second.RunID {
		t.Fatalf("pinned turn: %+v %v", page, err)
	}
	usage.HeadSeq = p.HeadSeq
	if got, err := c.TurnUsage(t.Context(), usage); err != nil || got.TurnUsage.StartSeq != page.RootTurns.Turns[0].StartSeq || got.TurnUsage.State != completed {
		t.Fatalf("usage at pre-rewind head: %+v %v", got, err)
	}
}

func TestCheckpointRejectedStartDoesNotLeaveHiddenRef(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	worktreeFixtureRepo(t, dir, map[string]string{"before": "original"})
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
	log := historyDiskLog(t, config)
	var tree string
	hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, h int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
		if typ == runStarted {
			tree = id
			if worktreeFixtureGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/starscode/checkpoints/"+id+"/") == "" {
				t.Fatal("before ref missing at admission")
			}
			return session.TreeEvent{}, session.ErrInvalidTreeInput
		}
		return appendFixtureEvent(log, ctx, id, h, typ, p)
	}}
	c, _, _ := startTaskTreeCore(t, config, hook, session.NewMemory())
	if _, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "rejected"}); err == nil || tree == "" {
		t.Fatalf("unexpected admission result: %v", err)
	}
	if refs := worktreeFixtureGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/starscode/checkpoints/"); refs != "" {
		t.Fatalf("uncommitted refs: %s", refs)
	}
	if slots, err := c.checkpointStore().List(tree); err != nil || len(slots) != 0 {
		t.Fatalf("uncommitted slots: %v, %v", slots, err)
	}
}

func TestCheckpointSealedBeforeRunFinished(t *testing.T) {
	for _, status := range []string{session.CheckpointReady, session.CheckpointUnavailable} {
		t.Run(status, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			base := worktreeFixtureRepo(t, dir, map[string]string{"file": "before"})
			path := filepath.Join(dir, "file")
			writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
			log := historyDiskLog(t, config)
			atAppend := make(chan session.CheckpointMeta, 1)
			hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, h int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
				if typ == runFinished {
					slots, err := log.Checkpoints(config).List(id)
					if err != nil || len(slots) != 1 {
						t.Errorf("slots at finish: %v, %v", slots, err)
						atAppend <- session.CheckpointMeta{}
					} else {
						atAppend <- slots[0]
					}
					if err := os.WriteFile(path, []byte("manual save"), 0600); err != nil {
						t.Error(err)
					}
				}
				return appendFixtureEvent(log, ctx, id, h, typ, p)
			}}
			c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
			run, _, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
			k := session.CheckpointKey{TreeID: run.TreeID, RunID: run.RunID, StartSeq: 1}
			writeWorktreeFixture(t, path, "after")
			if status == session.CheckpointUnavailable {
				worktreeFixtureGit(t, dir, "update-ref", checkpointRef(k), base)
			}
			finish()
			waitTaskLease(t, c, run)
			rows := readTree(t, log, run.TreeID)
			if last := rows[len(rows)-1]; last.Type != runFinished || taskTreeView(t, c, run.TreeID).TreeState[0].State != completed {
				t.Fatalf("snapshot changed run result: %+v", last)
			}
			m := <-atAppend
			if m.Status != status || m.CheckpointKey != k {
				t.Fatalf("at run.finished append: %+v", m)
			}
			if status == session.CheckpointReady {
				if got := worktreeFixtureGit(t, dir, "show", checkpointRef(k)+":file"); got != "after" {
					t.Fatalf("after image captured a later edit: %q", got)
				}
				if _, err := c.PreviewCodeRewind(t.Context(), dir, []session.CheckpointKey{k}); !errors.Is(err, ErrRewindConflict) {
					t.Fatalf("manual save did not conflict: %v", err)
				}
			}
		})
	}
}

func TestRewindConsecutiveProjectedTurns(t *testing.T) {
	for _, tc := range []struct {
		later, earlier            string
		overlap, replace, missing bool
	}{
		{later: "both", earlier: "both"},
		{later: "both", earlier: "code", overlap: true},
		{later: "code", earlier: "both", overlap: true},
		{later: "both", earlier: "conversation"},
		{later: "conversation", earlier: "both"},
		{later: "both", earlier: "both", overlap: true, replace: true},
		{missing: true},
	} {
		t.Run(tc.later+"-then-"+tc.earlier, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 3, 16))
			log, store := historyDiskLog(t, config), session.NewMemory()
			c, _, calls := startTaskTreeCore(t, config, log, store)
			ctx := t.Context()
			a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
			first, call, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
			checkpointNativeCall(t, call.ctx, tools.New(), dir, "write", `{"path":"a","content":"one"}`)
			finish()
			waitTaskLease(t, c, first)
			second, call, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID})
			reg := tools.New()
			if tc.overlap {
				checkpointNativeCall(t, call.ctx, reg, dir, "read", `{"path":"a"}`)
				checkpointNativeCall(t, call.ctx, reg, dir, "write", `{"path":"a","content":"two"}`)
			}
			checkpointNativeCall(t, call.ctx, reg, dir, "write", `{"path":"b","content":"two"}`)
			finish()
			waitTaskLease(t, c, second)
			rewind := func(run, scope, status string) {
				t.Helper()
				p := localipc.CheckpointParams{Workspace: dir, TreeID: first.TreeID, RunID: run, HeadSeq: taskTreeView(t, c, first.TreeID).Seq}
				r, err := c.CheckpointCommand(ctx, localipc.RewindPreview, p)
				if err != nil || r.Checkpoint.Status != status {
					t.Fatalf("preview %s: %+v, %v", scope, r.Checkpoint, err)
				}
				if status != "ready" {
					return
				}
				if run == first.RunID && !slices.Equal(r.Checkpoint.Paths, []string{"a"}) {
					t.Fatalf("retired paths leaked into plan: %+v", r.Checkpoint)
				}
				p.Token, p.Scope = r.Checkpoint.Token, scope
				got, err := c.CheckpointCommand(ctx, localipc.RewindApply, p)
				if err != nil || got.Checkpoint.Status != "applied" {
					t.Fatalf("apply %s: %+v, %v", scope, got.Checkpoint, err)
				}
			}
			if tc.missing {
				slots, err := c.checkpointStore().List(first.TreeID)
				if err != nil || len(slots) != 2 {
					t.Fatal(slots, err)
				}
				if err := c.checkpointStore().Remove(slots[1].CheckpointKey); err != nil {
					t.Fatal(err)
				}
				rewind(first.RunID, "both", "unavailable")
				return
			}
			rewind(second.RunID, tc.later, "ready")
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, _, _ = startTaskTreeCore(t, config, historyDiskLog(t, config), store)
			if tc.replace {
				recreateCheckpointFile(t, a)
				rewind(first.RunID, tc.earlier, "conflict")
				return
			}
			rewind(first.RunID, tc.earlier, "ready")
			for file, scope := range map[string]string{a: tc.earlier, b: tc.later} {
				if _, err := os.Stat(file); scope == "conversation" && err != nil || scope != "conversation" && !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected file state after %s: %s: %v", scope, file, err)
				}
			}
		})
	}
}
