package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestRootWorktreeIPCAndCleanedHistory(t *testing.T) {
	config, l := t.TempDir(), newTestListener()
	store := historyDiskLog(t, config)
	writeCoreConfig(t, config, "http://127.0.0.1")
	finish := make(chan struct{})
	c := startTestCore(t, config, l, store, func(_ context.Context, _, path string, _ agent.OpenOptions) (workspaceEngine, error) {
		return &testEngine{dir: path, store: session.NewMemory(), run: func(ctx context.Context, _ driver.TurnRequest, opts driver.TurnOptions) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-finish:
				opts.Emit(driver.Event{Type: "delta", Text: "retained"})
				return "retained", nil
			}
		}}, nil
	})
	c.worktreeTests.systemDirectories = worktreeTestDirectories
	peer := versionedPeer(t, l, localipc.GroupCore)
	req := rootWorktreeRequest(t, c)
	list := resultWire[localipc.RootWorktreeBranchesResult](t, callWire(t, peer, "branches", localipc.RootWorktreeBranches, localipc.RootWorktreeBranchesParams{ProjectRoot: req.ProjectRoot}), "branches").Listing
	if list.DefaultRef != req.BaseRef || list.ProjectToken != req.ProjectToken || len(list.Branches) != 1 {
		t.Fatal(list)
	}
	p := localipc.RootWorktreeCreateParams{ProjectRoot: list.ProjectRoot, ProjectToken: list.ProjectToken, BaseRef: list.DefaultRef, BaseOID: list.HeadOID, WorktreeID: req.ID, Name: "Feature"}
	create := func(id string) localipc.RootWorktreeCreated {
		return resultWire[localipc.RootWorktreeCreateResult](t, callWire(t, peer, id, localipc.RootWorktreeCreate, p), id).Created
	}
	created := create("checkout")
	if created != create("checkout") || created != create("retry") || created.Branch != "starscode/feature" {
		t.Fatalf("changed receipt: %+v", created)
	}
	p.Name = "other"
	if !matchesCommandError(callWire(t, peer, "checkout", localipc.RootWorktreeCreate, p), "checkout", "request_id_conflict") {
		t.Fatal("reused request ID")
	}
	dir := created.Workspace
	workspaces := func() []localipc.WorkspaceSummary {
		return resultWire[localipc.ListWorkspacesResult](t, callWire(t, peer, "list", localipc.ListWorkspaces, localipc.ListWorkspacesParams{}), "list").Workspaces
	}
	if rows := workspaces(); len(rows) != 1 || rows[0].TreeCount != 0 || rows[0].WorktreeID != req.ID || rows[0].WorktreeState != "active" {
		t.Fatalf("empty worktree missing: %+v", rows)
	}
	main := session.NewID()
	appendRootViewRun(t, store, main, 0, rootViewRecordedStart(t, req.ProjectRoot, main), "main")
	writeWorktreeFixture(t, filepath.Join(dir, "new"), "change\n")
	dp := localipc.RootWorktreeDiffParams{WorktreeID: req.ID}
	diff := resultWire[localipc.RootWorktreeDiffResult](t, callWire(t, peer, "diff", localipc.RootWorktreeDiff, dp), "diff").Diff
	if diff.BaseOID != p.BaseOID || len(diff.Entries) != 1 || diff.Entries[0].Path != "new" {
		t.Fatal(diff)
	}
	dp.EntryID = diff.Entries[0].EntryID
	if got := resultWire[localipc.RootWorktreeDiffResult](t, callWire(t, peer, "preview", localipc.RootWorktreeDiff, dp), "preview").Diff; got.Preview == nil || got.Preview.Kind != "text" {
		t.Fatal(got)
	}
	clean := func(id string) localipc.Frame {
		return callWire(t, peer, id, localipc.RootWorktreeClean, localipc.RootWorktreeCleanParams{WorktreeID: req.ID})
	}
	if got := clean("dirty"); got != (localipc.Error{RequestID: "dirty", Code: "worktree_dirty"}) {
		t.Logf("unexpected reply: %#v", got)
		t.Fatal("removed dirty worktree")
	}
	if err := os.Remove(filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	release, err := c.admitRootWorkspace(dir)
	if err != nil || release == nil {
		t.Fatal("admission", err)
	}
	if got := clean("opening"); got != (localipc.Error{RequestID: "opening", Code: "worktree_busy"}) {
		t.Logf("unexpected reply: %#v", got)
		t.Fatal("removed during admission")
	}
	release()
	start := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", "start_turn", localipc.StartTurnParams{Workspace: dir, Input: "ordinary root"}), "start")
	tree := start.TreeID
	if got := clean("busy"); got != (localipc.Error{RequestID: "busy", Code: "worktree_busy"}) {
		t.Logf("unexpected reply: %#v", got)
		t.Fatal("removed while leased")
	}
	if err := c.CleanRootWorktree(t.Context(), req.ID, rootWorktreeIdle); !errors.Is(err, ErrRootWorktreeBusy) {
		t.Fatalf("external idle check overrode Core's lease: %v", err)
	}
	close(finish)
	awaitTurn(t, l, start, completed)
	waitTaskLease(t, c, start)
	if err := c.CleanRootWorktree(t.Context(), req.ID, func(context.Context, session.RootWorktree) (bool, error) {
		if _, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "race"}); !errors.Is(err, errRunBusy) {
			t.Fatalf("admitted during cleanup: %v", err)
		}
		return true, nil
	}); !errors.Is(err, ErrRootWorktreeBusy) {
		t.Fatal(err)
	}
	for _, id := range []string{"clean", "again"} {
		if got := resultWire[localipc.RootWorktreeCleanResult](t, clean(id), id).Cleaned; got.WorktreeID != req.ID || got.WorktreeState != "cleaned" {
			t.Fatal(got)
		}
	}
	rows := workspaces()
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row.ProjectID != list.ProjectID || row.ProjectRoot != list.ProjectRoot || row.TreeCount != 1 {
			t.Fatal(row)
		}
		if row.Workspace == dir && (row.WorktreeState != "cleaned" || row.BaseOID != req.BaseOID || row.Branch != created.Branch) {
			t.Fatal(row)
		}
		if row.Workspace == req.ProjectRoot && (row.WorktreeID != "" || row.Branch != "fixture") {
			t.Fatal(row)
		}
	}
	sessions := resultWire[localipc.ListSessionsResult](t, callWire(t, peer, "threads", localipc.ListSessions, localipc.ListSessionsParams{Workspace: dir}), "threads")
	if sessions.Partial || len(sessions.Sessions) != 1 || sessions.Sessions[0].WorktreeState != "cleaned" || sessions.Sessions[0].State != "completed" {
		t.Fatalf("history index: %+v", sessions)
	}
	view := rootViewWire(t, peer, localipc.RootViewParams{Workspace: dir, TreeID: tree})
	if view.RootReply.Text != "retained" {
		t.Fatal(view)
	}
	requireRootViewWireError(t, peer, localipc.RootViewParams{Workspace: req.ProjectRoot, TreeID: tree}, "not_found")
	hist, err := c.RootHistory(t.Context(), localipc.RootHistoryParams{Workspace: dir, TreeID: tree, HeadSeq: view.HeadSeq})
	if err != nil || len(hist.RootHistory.Records) == 0 {
		t.Fatal(hist, err)
	}
	if _, err := c.RootTurns(t.Context(), localipc.RootTurnsParams{Workspace: dir, TreeID: tree, HeadSeq: view.HeadSeq}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, req.ProjectRoot} {
		if _, err := c.StartTurn(localipc.StartTurnParams{Workspace: path, SessionID: &tree, Input: "no"}); !errors.Is(err, ErrRootWorktreeCleaned) {
			t.Fatalf("resume in %s: %v", path, err)
		}
	}
	for _, p := range []localipc.StartTurnParams{
		{Workspace: dir, Input: "fresh"}, {Workspace: dir, SessionID: &tree, Input: "resume"},
		{Workspace: req.ProjectRoot, SessionID: &tree, Input: "redirect"},
	} {
		got := callWire(t, peer, p.Input, "start_turn", p)
		if failure, ok := got.(localipc.Error); !ok || failure.Code != "worktree_cleaned" || failure.RequestID != p.Input {
			t.Fatalf("cleaned start: %#v", got)
		}
	}
	if err := c.withMediaScope(t.Context(), dir, tree, func(string, *treeState) error {
		t.Fatal("writable media scope for cleaned worktree")
		return nil
	}); !errors.Is(err, errInvalidWorkspace) {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory recreated: %v", err)
	}
	if _, err := c.RootWorktreeDiff(t.Context(), dp); !errors.Is(err, ErrRootWorktreeCleaned) {
		t.Fatal(err)
	}
}
