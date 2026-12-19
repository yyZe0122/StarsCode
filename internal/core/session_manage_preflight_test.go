package core

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestSessionManageColdPreflight(t *testing.T) {
	for _, method := range []string{localipc.RenameRoot, localipc.DeleteRoot} {
		t.Run(method, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			log := historyDiskLog(t, config)
			fixture := deleteRootFixture
			if method == localipc.DeleteRoot {
				fixture = archivedDeleteFixture
			}
			_, root, _ := fixture(t, config, dir, log)
			id, head := root.TreeID, root.BaseHeadSeq
			before := readTree(t, log, id)
			params := func(base int64) any {
				if method == localipc.RenameRoot {
					return localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: base, Title: "accepted"}
				}
				return localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: base}
			}

			listener := newTestListener()
			c := startTestCore(t, config, listener, nil, nil)
			peer := versionedPeer(t, listener, localipc.GroupCore)
			sub := localipc.SubscribeParams{TreeID: id, AfterSeq: head}
			sessionWireError(t, peer, "before", "subscribe", sub, "tree_not_found")
			sessionWireError(t, peer, "stale", method, params(head-1), "head_conflict")
			if len(c.trees) != 0 {
				t.Error("stale request cached the cold tree")
			}
			if !reflect.DeepEqual(readTree(t, log, id), before) {
				t.Fatal("stale request changed the committed log")
			}
			// Subscription replies are cached per connection and request ID.
			sessionWireError(t, peer, "after", "subscribe", sub, "tree_not_found")

			resultWire[localipc.Empty](t, callWire(t, peer, "apply", method, params(head)), "apply")
			other := versionedPeer(t, listener, localipc.GroupCore)
			resultWire[localipc.Empty](t, callWire(t, other, "apply", method, params(head)), "apply")
			sessionWireError(t, other, "stale", method, params(head-1), "head_conflict")
			if method == localipc.RenameRoot {
				requireSessionTitle(t, c, dir, id, head+1, "accepted")
				if got := subscribeWire(t, other, "renamed", id, head+1); got.HeadSeq != head+1 {
					t.Fatalf("renamed subscription: %+v", got)
				}
			} else {
				sessionWireError(t, other, "removed", "subscribe", sub, "tree_not_found")
				if _, err := log.FirstEvent(t.Context(), id); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("deleted tree still readable: %v", err)
				}
			}
		})
	}
}

func TestSessionManageIncrementalPreflight(t *testing.T) {
	log, dir, id := memorySQLite(t), t.TempDir(), session.NewID()
	appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "first")
	listener := newTestListener()
	probe := &historyLogProbe{treeLog: log}
	c := startTestCore(t, t.TempDir(), listener, probe, nil)
	live := connectTest(t, listener)
	if _, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id}); err != nil {
		t.Fatal(err)
	}
	subscribeWire(t, live, "live", id, 3)
	checkUnchanged := func(requestID string) {
		t.Helper()
		if got := c.trees[id].state.view.Seq; got != 3 {
			t.Errorf("rejected request advanced the cached head to %d", got)
		}
		sessionWireError(t, live, requestID, "subscribe", localipc.SubscribeParams{TreeID: id, AfterSeq: 4}, "cursor_ahead")
	}

	next := rootViewRecordedStart(t, dir, id)
	appendSelectionTestRow(t, log, id, 3, runStarted, next)
	requireCode(t, c.DeleteRoot(t.Context(), localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3}), errRunUnresolved)
	checkUnchanged("unfinished")
	appendSelectionTestRow(t, log, id, 4, runFinished, finishRecord{RunID: next.RunID, State: completed})
	p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "accepted"}
	probe.confirmErr = errors.New("confirmation failed")
	requireCode(t, c.RenameRoot(t.Context(), p), errStorage)
	checkUnchanged("unconfirmed")
	probe.confirmErr = nil
	requireCode(t, c.RenameRoot(t.Context(), p), errHeadConflict)
	checkUnchanged("stale")

	p.BaseHeadSeq = 5
	if err := c.RenameRoot(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{runStarted, runFinished, rootRenamed} {
		frame, ok := readWire(t, live).(localipc.Event)
		if !ok || frame.SubscriptionID != "live" || frame.Event.Seq != int64(4+i) || frame.Event.Type != kind {
			t.Fatalf("expected %s at %d on the original subscription, got %+v", kind, 4+i, frame)
		}
	}
}
