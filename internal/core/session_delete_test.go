package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func deleteRootFixture(t *testing.T, config, dir string, log *session.SQLiteStore) (*session.Store, localipc.DeleteRootParams, string) {
	t.Helper()
	store := nativeV2Store(t, config)
	item, err := store.Create(t.Context(), session.Session{Workspace: dir, Mode: session.Plan, Model: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	first := appendIndexInput(t, log, dir, item.ID, "private input")
	root, err := decodeFirstRoot(first, publishedV2DriverRules)
	if err != nil {
		t.Fatal(err)
	}
	appendSelectionTestRow(t, log, item.ID, 1, runFinished, finishRecord{RunID: root.RunID, State: completed})
	return store, localipc.DeleteRootParams{Workspace: dir, TreeID: item.ID, BaseHeadSeq: 2}, root.RunID
}

func archivedDeleteFixture(t *testing.T, config, dir string, log *session.SQLiteStore) (*session.Store, localipc.DeleteRootParams, string) {
	t.Helper()
	store, p, run := deleteRootFixture(t, config, dir, log)
	appendSelectionTestRow(t, log, p.TreeID, p.BaseHeadSeq, rootArchived, rootStateRecord{})
	p.BaseHeadSeq++
	return store, p, run
}

func archiveForDelete(t *testing.T, c *Core, p localipc.DeleteRootParams) localipc.DeleteRootParams {
	t.Helper()
	if err := c.SetRootArchived(t.Context(), localipc.SetRootArchivedParams{
		Workspace: p.Workspace, TreeID: p.TreeID, BaseHeadSeq: p.BaseHeadSeq, Archived: true,
	}); err != nil {
		t.Fatal(err)
	}
	p.BaseHeadSeq++
	return p
}

type interruptedDeleteLog struct {
	treeLog
	moved, resume chan struct{}
}

func (l interruptedDeleteLog) CheckpointFull(ctx context.Context) error {
	select {
	case <-l.moved:
		return l.treeLog.CheckpointFull(ctx)
	default:
		close(l.moved)
		<-l.resume
		return errors.New("injected FULL checkpoint failure")
	}
}

func TestDeleteRootIPCInterruptedCleanup(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	log := historyDiskLog(t, config)
	store, p, run := archivedDeleteFixture(t, config, dir, log)
	l := newTestListener()
	hook := interruptedDeleteLog{log, make(chan struct{}), make(chan struct{})}
	c := startTestCore(t, config, l, hook, nil)
	worktreeFixtureRepo(t, dir, map[string]string{"git-file": "baseline"})
	key := session.CheckpointKey{TreeID: p.TreeID, RunID: run, StartSeq: 1}
	finishCheckpoint(t, beginCheckpoint(t, c, dir, key))
	node := key
	node.NodeID = "part"
	node.AttemptNo = 1
	finishCheckpoint(t, beginCheckpoint(t, c, t.TempDir(), node))
	resume := sync.OnceFunc(func() { close(hook.resume) })
	defer resume()
	sender := versionedPeer(t, l, localipc.GroupCore)
	peer := versionedPeer(t, l, localipc.GroupCore)
	trees := filepath.Join(config, "platform", "v2", "trees")
	// An unexpected file must prevent the move and leave the confirmed head usable.
	extra := filepath.Join(trees, p.TreeID, "unexpected")
	if err := os.WriteFile(extra, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, sender, "denied", localipc.DeleteRoot, p, "storage_error")
	page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir, Archived: true})
	if err != nil || page.Partial || page.Truncated || len(page.Sessions) != 1 || page.Sessions[0].TreeID != p.TreeID ||
		page.Sessions[0].HeadSeq != p.BaseHeadSeq || page.Sessions[0].Title != "private input" {
		t.Fatalf("failed delete changed the archived session: %+v, %v", page, err)
	}
	subscribeWire(t, peer, "old", p.TreeID, p.BaseHeadSeq)
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}

	pinned := c.tree(p.TreeID)
	if err := sender.Send("delete", localipc.DeleteRoot, p); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hook.moved:
	case <-time.After(5 * time.Second):
		t.Fatal("tree did not reach the move")
	}
	_ = sender.Close()
	resume()
	sessionWireError(t, peer, "delete", localipc.DeleteRoot, p, "delete_incomplete")
	requireDeletedRoot(t, peer, p, run)
	if c.trees[p.TreeID] != pinned || pinned.cached || pinned.seeded || pinned.state.view.Seq != 0 {
		t.Fatal("move kept the prior projection or detached the pinned tree lock")
	}
	c.releaseTree(pinned)
	if len(c.trees) != 0 || c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatal("cold delete retained the tree or loaded an Engine")
	}

	pending := filepath.Join(trees, p.TreeID)
	if _, err := log.GetDeletingTree(t.Context(), p.TreeID); err != nil {
		t.Fatal(err)
	}
	other := p
	other.Workspace = t.TempDir()
	sessionWireError(t, peer, "wrong-workspace", localipc.DeleteRoot, other, "not_found")
	other = p
	other.TreeID = session.NewID()
	sessionWireError(t, peer, "wrong-tree", localipc.DeleteRoot, other, "not_found")
	other = p
	other.BaseHeadSeq++
	sessionWireError(t, peer, "wrong-head", localipc.DeleteRoot, other, "head_conflict")
	blocker := filepath.Join(pending, "unexpected")
	if err := os.WriteFile(blocker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, peer, "blocked", localipc.DeleteRoot, p, "delete_incomplete")
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, peer, "delete", localipc.DeleteRoot, p, "delete_incomplete")
	if _, err := store.Get(t.Context(), p.TreeID); err != nil {
		t.Fatalf("receipt replay or wrong target resumed deletion: %v", err)
	}
	if slots, err := c.checkpointStore().List(p.TreeID); err != nil || len(slots) != 2 {
		t.Fatalf("early cleanup before valid retry: %v %v", slots, err)
	}
	resultWire[localipc.Empty](t, callWire(t, peer, "resume", localipc.DeleteRoot, p), "resume")
	if slots, err := c.checkpointStore().List(p.TreeID); err != nil || len(slots) != 0 {
		t.Fatalf("checkpoint retry: %v %v", slots, err)
	}
	if refs := worktreeFixtureGit(t, dir, "for-each-ref", checkpointRef(key)); refs != "" {
		t.Fatal("hidden checkpoint ref survived retry")
	}
	sessionWireError(t, peer, "delete", localipc.DeleteRoot, p, "delete_incomplete")
	if _, err := store.Get(t.Context(), p.TreeID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Native not cleaned on retry: %v", err)
	}
	if entries, err := os.ReadDir(trees); err != nil || len(entries) != 0 {
		t.Fatalf("cleanup left tree data: %v, %v", entries, err)
	}
}

type pausedDeleteHistory struct {
	treeLog
	reading, resume chan struct{}
}

func (l pausedDeleteHistory) ReadPage(ctx context.Context, id string, head, first int64, limit int) ([]session.TreeEvent, error) {
	rows, err := l.treeLog.ReadPage(ctx, id, head, first, limit)
	if err == nil && limit == 2 {
		l.reading <- struct{}{}
		<-l.resume
	}
	return rows, err
}

func (l pausedDeleteHistory) ReadTreeInput(ctx context.Context, ref session.TreeInputRef) (string, error) {
	text, err := l.treeLog.ReadTreeInput(ctx, ref)
	if err == nil {
		l.reading <- struct{}{}
		<-l.resume
	}
	return text, err
}

func TestDeleteRootDuringHistoryRead(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	log := historyDiskLog(t, config)
	_, p, run := archivedDeleteFixture(t, config, dir, log)
	id, ctx := p.TreeID, t.Context()
	const readers = 4
	hook := pausedDeleteHistory{log, make(chan struct{}, readers), make(chan struct{})}
	c := startTestCore(t, config, newTestListener(), hook, nil)
	resume := sync.OnceFunc(func() { close(hook.resume) })
	defer resume()
	done := make(chan error, readers)
	go func() {
		page, err := c.TurnUsage(ctx, localipc.TurnUsageParams{Workspace: dir, TreeID: id, RunID: run, HeadSeq: 2})
		if len(page.TurnUsage.Rows) != 0 {
			t.Error("returned detached turn usage")
		}
		done <- err
	}()
	go func() {
		page, err := c.RootHistory(ctx, localipc.RootHistoryParams{Workspace: dir, TreeID: id, HeadSeq: 2})
		if len(page.RootHistory.Records) != 0 {
			t.Error("returned detached root history")
		}
		done <- err
	}()
	go func() {
		page, err := c.TaskHistory(ctx, localipc.TaskHistoryParams{Workspace: dir, TreeID: id, TaskID: id, HeadSeq: 2})
		if len(page.TaskHistory.Records) != 0 {
			t.Error("returned detached task history")
		}
		done <- err
	}()
	go func() {
		chunk, err := c.HistoryInputRead(ctx, localipc.HistoryInputReadParams{
			Workspace: dir, TreeID: id, TaskID: id, RunID: run, HeadSeq: 2, AdmissionSeq: 1,
		})
		if chunk.Text != "" {
			t.Error("returned detached input")
		}
		done <- err
	}()
	for range readers {
		select {
		case <-hook.reading:
		case err := <-done:
			t.Fatalf("history returned before the read barrier: %v", err)
		}
	}
	if err := c.DeleteRoot(ctx, p); err != nil {
		t.Fatal(err)
	}
	resume()
	for range readers {
		if err := <-done; err != errNotFound {
			t.Errorf("history interrupted by deletion: got %v, want not_found", err)
		}
	}
	if len(c.trees) != 0 {
		t.Fatal("last reader kept the deleted lock cached")
	}
}

func TestDeleteRootTurnLease(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeCoreConfig(t, config, "http://127.0.0.1")
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		store := nativeV2Store(t, config)
		preparing, resume := make(chan struct{}), make(chan struct{})
		cleaning, retire := make(chan struct{}), make(chan struct{})
		hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
			row, err := appendFixtureEvent(log, ctx, id, seq, typ, raw)
			if typ == runFinished && seq > 3 {
				close(cleaning)
				<-retire
			}
			return row, err
		}}
		calls := make(chan driverCall, 1)
		c := startTestCore(t, config, newTestListener(), hook, func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
			return gatedSessionEngine{&testEngine{dir: path, store: store, run: controlledRunner(calls)}, preparing, resume}, nil
		})
		first, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "first"})
		if err != nil {
			t.Fatal(err)
		}
		(<-calls).finish <- nil
		synctest.Wait()
		p := localipc.DeleteRootParams{Workspace: dir, TreeID: first.TreeID, BaseHeadSeq: 3}
		busy := func() {
			t.Helper()
			requireCode(t, c.DeleteRoot(t.Context(), p), errRunBusy)
			requireCode(t, c.ResolveRootRun(t.Context(), localipc.ResolveRootRunParams{
				Workspace: dir, TreeID: p.TreeID, BaseHeadSeq: p.BaseHeadSeq, State: failed, Confirmed: true,
			}), errRunBusy)
			foreign := p
			foreign.Workspace = other
			requireCode(t, c.DeleteRoot(t.Context(), foreign), errNotFound)
		}
		done := make(chan error, 1)
		go func() {
			_, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "next"})
			done <- err
		}()
		<-preparing
		busy()
		close(resume)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		call := <-calls
		busy()
		call.finish <- nil
		<-cleaning
		p.BaseHeadSeq = 6
		busy()
		close(retire)
		synctest.Wait()
		p = archiveForDelete(t, c, p)
		disconnected, cancel := context.WithCancel(t.Context())
		cancel()
		if err := c.DeleteRoot(disconnected, p); err != nil {
			t.Fatal(err)
		}
		if _, ok := call.tasks.Lookup(first.TreeID); ok {
			t.Fatal("retired callback reached a deleted binding")
		}
	})
}

func TestDeleteRootUnresolvedAndForeignNative(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	log, store := historyDiskLog(t, config), nativeV2Store(t, config)
	item, err := store.Create(t.Context(), session.Session{Workspace: t.TempDir(), Mode: session.Plan, Model: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	start := rootViewRecordedStart(t, dir, item.ID)
	appendSelectionTestRow(t, log, item.ID, 0, runStarted, start)
	c := startTestCore(t, config, newTestListener(), log, nil)
	p := localipc.DeleteRootParams{Workspace: dir, TreeID: item.ID, BaseHeadSeq: 1}
	requireCode(t, c.DeleteRoot(t.Context(), p), errRunUnresolved)
	appendSelectionTestRow(t, log, item.ID, 1, runFinished, finishRecord{RunID: start.RunID, State: completed})
	p.BaseHeadSeq++
	p = archiveForDelete(t, c, p)
	requireCode(t, c.DeleteRoot(t.Context(), p), errStorage)
	requireStatus(t, c, localipc.RunParams{TreeID: item.ID, RunID: start.RunID}, completed)
	if _, err := store.Get(t.Context(), item.ID); err != nil {
		t.Fatalf("removed foreign Native session: %v", err)
	}
}

func TestDeleteRootMemoryWithoutEngine(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	c, _, log := openWorkspaceIndexClient(t, config, true)
	p := localipc.DeleteRootParams{Workspace: dir, TreeID: session.NewID(), BaseHeadSeq: 3}
	appendRootViewRun(t, log, p.TreeID, 0, rootViewRecordedStart(t, dir, p.TreeID), "keep")
	p = archiveForDelete(t, c, p)
	requireCode(t, c.DeleteRoot(t.Context(), p), errStorage)
	if len(readTree(t, log, p.TreeID)) != 4 {
		t.Fatal("detached tree without its original Native store")
	}
	// A recorded non-Native root has no memory sessions to claim.
	p.TreeID, p.BaseHeadSeq = session.NewID(), 2
	start := acpJournalStart(t, config, dir, p.TreeID, "acp")
	appendSelectionTestRow(t, log, p.TreeID, 0, runStarted, start)
	appendSelectionTestRow(t, log, p.TreeID, 1, runFinished, finishRecord{RunID: start.RunID, State: failed, ReclaimScope: proctree.Tree})
	p = archiveForDelete(t, c, p)
	if err := c.DeleteRoot(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := log.FirstEvent(t.Context(), p.TreeID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory root survived: %v", err)
	}
	if len(c.workspaces) != 0 || c.snapshot != nil || len(indexFiles(t, config)) != 1 {
		t.Fatal("memory delete opened a workspace, loaded configuration or wrote files")
	}
}

func officialDeleteFixture(t *testing.T, config, dir string, log *session.SQLiteStore, child string) localipc.DeleteRootParams {
	t.Helper()
	id := session.NewID()
	s, add := ownershipJournal(t, log, id)
	start := acpJournalStart(t, config, dir, id, "codex")
	start.Selection.Permission = driver.AllEffects
	run := start.RunID
	add(runStarted, start)
	root := taskStateRecord{RunID: run, TaskID: id, Seq: 1, State: running}
	add(taskState, root)
	if child != "" {
		selected := recordedRuleSelection(child, driver.FileWrite)
		rules := acpJournalStart(t, config, dir, child, driver.NativeID).Rules
		add(taskAdmitted, taskAdmissionRecord{
			RunID: run, TaskID: child, ParentID: id, ParentSeq: 1, Depth: 1, Op: "create", Source: hostTask,
			Selection: selected, SampledAt: utcTime(time.Now().UTC()), WorktreeMode: inheritWorktree,
			Remaining: *start.Budget, Budget: *start.Budget,
		})
		add(taskState, taskStateRecord{RunID: run, TaskID: id, Seq: 1, State: waiting, Children: []int64{3}})
		add(driverOutput, outputRecord{RunID: run, AdmissionSeq: new(int64(3)), Selection: selected, Rules: rules,
			Event: driver.Event{Type: "task_start", TaskID: child, Text: selected.Role}})
		add(driverOutput, outputRecord{RunID: run, AdmissionSeq: new(int64(3)),
			Event: driver.Event{Type: "task_end", TaskID: child, State: driver.TaskCompleted}})
		add(taskState, root)
	}
	add(runFinished, finishRecord{RunID: run, State: completed, ReclaimScope: proctree.Tree})
	return localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: s.view.Seq}
}

func TestCleanExpiredOwnership(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		probe := &ownershipProbe{SQLiteStore: log, replays: make(map[string]int)}
		c := startTestCore(t, config, newTestListener(), probe, nil)
		synctest.Wait()
		store, first, _ := deleteRootFixture(t, config, dir, log)
		_, second, _ := deleteRootFixture(t, config, other, log)
		roots := []localipc.DeleteRootParams{first, second}
		for i, p := range roots {
			roots[i] = archiveForDelete(t, c, p)
		}
		clear(probe.replays)
		c.cleanExpiredRoots(time.Now().AddDate(1, 0, 0))
		if probe.lookups != 0 || len(probe.replays) != 0 {
			t.Fatal("retained archives triggered ownership checks")
		}
		for _, p := range roots {
			if err := c.DeleteRoot(t.Context(), p); err != nil {
				t.Fatal(err)
			}
		}
		if probe.lookups != len(roots) || len(probe.replays) != 0 {
			t.Fatalf("lookups: %d, replays: %v", probe.lookups, probe.replays)
		}
		for _, p := range roots {
			if _, err := log.FirstEvent(t.Context(), p.TreeID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("tree survived: %v", err)
			}
			if _, err := store.Get(t.Context(), p.TreeID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("native survived: %v", err)
			}
		}
	})
}

func TestCleanExpiredIncompleteOwnership(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		probe := &ownershipProbe{SQLiteStore: log, replays: make(map[string]int), partial: true}
		c := startTestCore(t, config, newTestListener(), probe, nil)
		synctest.Wait()
		official := func() localipc.DeleteRootParams {
			return archiveForDelete(t, c, officialDeleteFixture(t, config, dir, log, ""))
		}
		if err := c.DeleteRoot(t.Context(), official()); err != nil {
			t.Fatal(err)
		}
		p := official()
		now := time.Now().AddDate(1, 0, 0)
		clear(probe.replays)
		c.cleanExpiredRoots(now)
		if probe.lookups != 0 || len(probe.replays) != 0 {
			t.Fatal("official roots should not require a Native lookup")
		}
		if _, err := log.FirstEvent(t.Context(), p.TreeID); err != nil {
			t.Fatalf("official archive removed: %v", err)
		}
		_, first, _ := archivedDeleteFixture(t, config, dir, log)
		_, second, _ := archivedDeleteFixture(t, config, dir, log)
		c.cleanExpiredRoots(now)
		if probe.lookups != 0 {
			t.Fatal("archive age triggered an ownership check")
		}
		for _, req := range []localipc.DeleteRootParams{first, second} {
			if err := c.DeleteRoot(t.Context(), req); err == nil {
				t.Fatal("incomplete ownership permitted deletion")
			}
		}
		if probe.lookups != 2 {
			t.Fatal("expected two failed ownership lookups")
		}
		probe.partial = false
		for _, req := range []localipc.DeleteRootParams{first, second} {
			if err := c.DeleteRoot(t.Context(), req); err != nil {
				t.Fatal(err)
			}
		}
		if probe.lookups != 4 {
			t.Fatal("expected two ownership retries")
		}
		for _, id := range []string{first.TreeID, second.TreeID} {
			if _, err := log.FirstEvent(t.Context(), id); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("retry left exclusive tree %s: %v", id, err)
			}
		}
	})
}

func TestCleanExpiredRestoredRootAndInterruptedDelete(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		store, pending, _ := archivedDeleteFixture(t, config, dir, log)
		_, restored, _ := archivedDeleteFixture(t, config, dir, log)
		hook := interruptedDeleteLog{log, make(chan struct{}), make(chan struct{})}
		close(hook.resume)
		c := startTestCore(t, config, newTestListener(), hook, nil)
		synctest.Wait()
		requireCode(t, c.DeleteRoot(t.Context(), pending), errDeleteIncomplete)
		expired, partial, err := c.sessionPage(t.Context(), localipc.ListSessionsParams{Workspace: dir, Archived: true}, 32)
		if err != nil || partial || len(expired) != 1 || expired[0].TreeID != restored.TreeID {
			t.Fatalf("unexpected archive selection: %+v, %v, %v", expired, partial, err)
		}
		// Restoration wins after candidate selection and before its lock.
		if err := c.SetRootArchived(t.Context(), localipc.SetRootArchivedParams{
			Workspace: dir, TreeID: restored.TreeID, BaseHeadSeq: restored.BaseHeadSeq,
		}); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(archiveRetention)
		requireCode(t, c.deleteExpiredRoot(expired[0], now), errHeadConflict)
		c.cleanExpiredRoots(now)
		if _, err := store.Get(t.Context(), pending.TreeID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("interrupted deletion was not finished: %v", err)
		}
		if receipts, err := log.DeletingTrees(t.Context(), nil, 16); err != nil || len(receipts) != 0 {
			t.Fatalf("pending receipts after cleanup: %+v, %v, %v", receipts, partial, err)
		}
		if rows := readTree(t, log, restored.TreeID); rows[len(rows)-1].Type != rootUnarchived {
			t.Fatal("cleanup changed the restored root")
		}
		if _, err := store.Get(t.Context(), restored.TreeID); err != nil {
			t.Fatalf("restored Native session lost: %v", err)
		}
	})
}
