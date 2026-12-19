package core

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestRootArchiveAndPinTransitions(t *testing.T) {
	dir, id := t.TempDir(), session.NewID()
	c, _, log := openWorkspaceIndexClient(t, t.TempDir(), true)
	appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "reply")
	for i, kind := range []string{rootPinned, rootUnpinned, rootPinned, rootArchived, rootUnarchived} {
		head := int64(4 + i)
		for _, base := range []int64{head - 1, head} {
			var err error
			switch kind {
			case rootPinned, rootUnpinned:
				err = c.SetRootPinned(t.Context(), localipc.SetRootPinnedParams{
					Workspace: dir, TreeID: id, BaseHeadSeq: base, Pinned: kind == rootPinned,
				})
			default:
				err = c.SetRootArchived(t.Context(), localipc.SetRootArchivedParams{
					Workspace: dir, TreeID: id, BaseHeadSeq: base, Archived: kind == rootArchived,
				})
			}
			if err != nil {
				t.Fatalf("%s at %d: %v", kind, base, err)
			}
			rows := readTree(t, log, id)
			if int64(len(rows)) != head || rows[head-1].Type != kind {
				t.Fatalf("%s at %d: unexpected event log %+v", kind, base, rows)
			}
			var pin, archive string
			if kind == rootPinned {
				pin = rows[head-1].At
			}
			if kind == rootArchived {
				archive = rows[head-1].At
			}
			view, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
			if err != nil || view.RootView.HeadSeq != head || view.RootView.ArchivedAt != archive || view.RootView.PinnedAt != pin {
				t.Fatalf("%s at %d: unexpected root view %+v, %v", kind, base, view, err)
			}
			page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir, Archived: archive != ""})
			if err != nil || page.Partial || len(page.Sessions) != 1 || page.Sessions[0].ArchivedAt != archive || page.Sessions[0].PinnedAt != pin {
				t.Fatalf("%s at %d: unexpected index %+v, %v", kind, base, page, err)
			}
		}
	}
}

func TestArchivedRootRejectsWritesOverIPC(t *testing.T) {
	log, l := memorySQLite(t), newTestListener()
	dir, id := t.TempDir(), session.NewID()
	start := rootViewRecordedStart(t, dir, id)
	appendRootViewRun(t, log, id, 0, start, "reply")
	appendSelectionTestRow(t, log, id, 3, rootArchived, rootStateRecord{})
	startTestCore(t, t.TempDir(), l, log, noACPBackend(t))
	peer := versionedPeer(t, l, localipc.GroupCore)
	run := start.RunID
	for _, tc := range []struct {
		method string
		params any
	}{
		{"start_turn", localipc.StartTurnParams{Workspace: dir, SessionID: &id, Input: "next"}},
		{localipc.PrepareHandoff, localipc.PrepareHandoffParams{Workspace: dir, TreeID: id, Driver: "codex", Model: "desk/model"}},
		{localipc.UpdateSharedContext, localipc.UpdateSharedContextParams{Workspace: dir, TreeID: id, BaseHeadSeq: 4, Op: "pin", Ref: "1:1:1"}},
		{localipc.SteerTurn, localipc.SteerTurnParams{Workspace: dir, TreeID: id, RunID: run, StartSeq: 1, BindingSeq: 1, Input: "stop"}},
		{localipc.WithdrawSteer, localipc.WithdrawSteerParams{Workspace: dir, TreeID: id, RunID: run, SteerID: "old"}},
		{localipc.CancelTask, localipc.CancelTaskParams{Workspace: dir, TreeID: id, RunID: run, TaskID: session.NewID(), AdmissionSeq: 2}},
		{"cancel_run", localipc.RunParams{TreeID: id, RunID: run}},
		{localipc.RenameRoot, localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 4, Title: "new"}},
		{localipc.SetRootPinned, localipc.SetRootPinnedParams{Workspace: dir, TreeID: id, BaseHeadSeq: 4, Pinned: true}},
		{localipc.ResolveRootRun, localipc.ResolveRootRunParams{Workspace: dir, TreeID: id, BaseHeadSeq: 4, State: failed, Confirmed: true}},
	} {
		got := callWire(t, peer, tc.method, tc.method, tc.params)
		if e, ok := got.(localipc.Error); !ok || e.RequestID != tc.method || e.Code != "session_archived" {
			t.Errorf("%s: got %#v, want session_archived", tc.method, got)
		}
	}
	if rows := readTree(t, log, id); len(rows) != 4 {
		t.Fatalf("rejected writes changed archived head to %d", len(rows))
	}
}

func TestResolveOrdinaryLostRootRun(t *testing.T) {
	for _, state := range []string{failed, cancelled} {
		t.Run(state, func(t *testing.T) {
			log, l := memorySQLite(t), newTestListener()
			dir, id := t.TempDir(), session.NewID()
			start := rootViewRecordedStart(t, dir, id)
			appendSelectionTestRow(t, log, id, 0, runStarted, start)
			c := startTestCore(t, t.TempDir(), l, log, noACPBackend(t))
			peer := versionedPeer(t, l, localipc.GroupCore)
			p := localipc.ResolveRootRunParams{Workspace: dir, TreeID: id, State: state, BaseHeadSeq: 2, Confirmed: true}
			requireCode(t, c.ResolveRootRun(t.Context(), p), errHeadConflict)
			p.BaseHeadSeq = 1
			resultWire[localipc.Empty](t, callWire(t, peer, "resolve", localipc.ResolveRootRun, p), "resolve")
			requireCode(t, c.ResolveRootRun(t.Context(), p), errHeadConflict)
			rows := readTree(t, log, id)
			if len(rows) != 2 || rows[1].Type != runFinished {
				t.Fatalf("resolution did not append one finish: %+v", rows)
			}
			record, err := decodeTreeRecord(rows[1])
			if err != nil || record != (finishRecord{RunID: start.RunID, State: state, RunResolution: "manual_lost_run"}) {
				t.Fatalf("unexpected manual resolution: %+v, %v", record, err)
			}
			requireStatus(t, c, localipc.RunParams{TreeID: id, RunID: start.RunID}, state)
			if err := c.SetRootArchived(t.Context(), localipc.SetRootArchivedParams{Workspace: dir, TreeID: id, BaseHeadSeq: 2, Archived: true}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSessionArchiveFilteredBeforePagination(t *testing.T) {
	config, dir, log := t.TempDir(), t.TempDir(), memorySQLite(t)
	ids := []string{session.NewID(), session.NewID(), session.NewID(), session.NewID()}
	slices.Sort(ids)
	w := latestRootStart(t, dir)
	for _, id := range ids {
		root, _, _ := workflowControlFixture(t, config, id)
		root.Workspace, root.WorkspaceID = w.Workspace, w.WorkspaceID
		root.Input = &inputRecord{Kind: inputUser, State: inputWithheld}
		appendSelectionTestRow(t, log, id, 0, runStarted, root)
	}
	c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	for _, id := range []string{ids[0], ids[2]} {
		v, err := c.WorkflowView(t.Context(), localipc.WorkflowViewParams{Workspace: dir, TreeID: id})
		if err != nil {
			t.Fatal(err)
		}
		items := v.WorkflowView.Items
		pending := items[len(items)-2].Pending
		if err := c.WorkflowResolveRun(localipc.WorkflowResolveRunParams{
			Workspace: dir, TreeID: id, RunID: pending.RunID, PendingID: pending.PendingID, ExpectedStateSeq: 1,
			State: failed, Confirmed: true, Terminate: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetRootArchived(t.Context(), localipc.SetRootArchivedParams{Workspace: dir, TreeID: id, BaseHeadSeq: 2, Archived: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, archived := range []bool{false, true} {
		after := ""
		for i, id := range ids {
			if archived != (i%2 == 0) {
				continue
			}
			next := ""
			if i < 2 {
				next = id
			}
			page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir, Archived: archived, AfterID: after, Limit: 1})
			if err != nil || page.Partial || page.Truncated != (next != "") || page.NextAfterID != next ||
				len(page.Sessions) != 1 || page.Sessions[0].TreeID != id || (page.Sessions[0].ArchivedAt != "") != archived {
				t.Fatalf("archived=%t after %q: %+v, %v", archived, after, page, err)
			}
			if !archived {
				runs, err := c.ListWorkflowRuns(t.Context(), localipc.ListWorkflowRunsParams{Workspace: dir, AfterID: after, Limit: 1})
				if err != nil || runs.Partial || runs.NextAfterID != next || len(runs.Runs) != 1 || runs.Runs[0].TreeID != id {
					t.Fatalf("workflow runs after %q: %+v, %v", after, runs, err)
				}
			}
			after = next
		}
	}
}

func TestArchivedRootRetention(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		_, active, _ := deleteRootFixture(t, config, dir, log)
		_, due, _ := archivedDeleteFixture(t, config, dir, log)
		cutoff := time.Now().Add(14 * 24 * time.Hour)
		time.Sleep(time.Nanosecond)
		_, recent, _ := archivedDeleteFixture(t, config, dir, log)
		c := startTestCore(t, config, newTestListener(), log, nil)
		synctest.Wait()
		c.cleanExpiredRoots(cutoff)
		c.cleanExpiredRoots(cutoff.AddDate(10, 0, 0))
		for _, p := range []localipc.DeleteRootParams{active, due, recent} {
			if got := readTree(t, log, p.TreeID); int64(len(got)) != p.BaseHeadSeq {
				t.Fatalf("age changed retained tree %s: %+v", p.TreeID, got)
			}
		}
	})
}

func TestEphemeralSkipsArchiveCleanup(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		c, _, log := openWorkspaceIndexClient(t, config, true)
		id := session.NewID()
		start := acpJournalStart(t, config, dir, id, "acp")
		appendSelectionTestRow(t, log, id, 0, runStarted, start)
		appendSelectionTestRow(t, log, id, 1, runFinished, finishRecord{RunID: start.RunID, State: failed, ReclaimScope: proctree.Tree})
		p := archiveForDelete(t, c, localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 2})
		time.Sleep(15 * 24 * time.Hour)
		synctest.Wait()
		if got := readTree(t, log, id); int64(len(got)) != p.BaseHeadSeq || got[2].Type != rootArchived {
			t.Fatalf("ephemeral cleanup changed the archive: %+v", got)
		}
		if err := c.DeleteRoot(t.Context(), p); err != nil {
			t.Fatalf("expired archive must still be manually deletable: %v", err)
		}
	})
}
