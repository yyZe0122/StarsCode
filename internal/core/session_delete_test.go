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
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func deleteRootFixture(t *testing.T, config, dir string, log *session.TreeLog) (*session.Store, localipc.DeleteRootParams, string) {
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

type interruptedDeleteLog struct {
	treeLog
	moved, resume chan struct{}
}

func (l interruptedDeleteLog) StageTreeDelete(ctx context.Context, w, id string, head int64, refs []session.NativeDeleteRef, check session.NativeWorkspaceCheck) (bool, error) {
	moved, err := l.treeLog.StageTreeDelete(ctx, w, id, head, refs, check)
	if !moved || err != nil {
		return moved, err
	}
	close(l.moved)
	<-l.resume
	return true, errors.New("injected directory sync failure after move")
}

func TestDeleteRootIPCInterruptedCleanup(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	log := historyDiskLog(t, config)
	store, p, run := deleteRootFixture(t, config, dir, log)
	l := newTestListener()
	hook := interruptedDeleteLog{log, make(chan struct{}), make(chan struct{})}
	c := startTestCore(t, config, l, hook, nil)
	resume := sync.OnceFunc(func() { close(hook.resume) })
	defer resume()
	sender := versionedPeer(t, l, 7, localipc.SessionManage)
	peer := versionedPeer(t, l, 7, "tree", localipc.SessionManage, localipc.RootView, localipc.WorkspaceIndex, localipc.RootHistory, localipc.TaskHistory)
	trees := filepath.Join(config, "platform", "v2", "trees")
	// An unexpected file must prevent the move and leave the confirmed head usable.
	extra := filepath.Join(trees, p.TreeID, "unexpected")
	if err := os.WriteFile(extra, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, sender, "denied", localipc.DeleteRoot, p, "storage_error")
	requireSessionTitle(t, c, dir, p.TreeID, 2, "private input")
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

	pending := filepath.Join(trees, ".delete-"+p.TreeID)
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
	resultWire[localipc.Empty](t, callWire(t, peer, "resume", localipc.DeleteRoot, p), "resume")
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
	_, p, run := deleteRootFixture(t, config, dir, log)
	id, ctx := p.TreeID, t.Context()
	hook := pausedDeleteHistory{log, make(chan struct{}, 3), make(chan struct{})}
	c := startTestCore(t, config, newTestListener(), hook, nil)
	resume := sync.OnceFunc(func() { close(hook.resume) })
	defer resume()
	done := make(chan error, 3)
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
	for range 3 {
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
	for range 3 {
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
		hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
			row, err := log.AppendEvent(ctx, id, seq, typ, raw)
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
	requireCode(t, c.DeleteRoot(t.Context(), p), errStorage)
	if len(readTree(t, log, p.TreeID)) != 3 {
		t.Fatal("detached tree without its original Native store")
	}
	// A recorded non-Native root has no memory sessions to claim.
	p.TreeID, p.BaseHeadSeq = session.NewID(), 2
	start := acpJournalStart(t, config, dir, p.TreeID, "acp")
	appendSelectionTestRow(t, log, p.TreeID, 0, runStarted, start)
	appendSelectionTestRow(t, log, p.TreeID, 1, runFinished, finishRecord{RunID: start.RunID, State: failed, ReclaimScope: proctree.Tree})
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
