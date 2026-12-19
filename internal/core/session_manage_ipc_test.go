package core

import (
	"context"
	"errors"
	"maps"
	"net"
	"os"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func sessionWireError(t *testing.T, peer *localipc.Client, id, method string, p any, code string) {
	t.Helper()
	if code == "unsupported_command" {
		if err := peer.Send(id, method, p); err != nil {
			if err != (localipc.Error{RequestID: id, Code: code}) {
				t.Fatal(err)
			}
			return
		}
	} else if err := peer.Send(id, method, p); err != nil {
		t.Fatal(err)
	}
	got := readWire(t, peer)
	if method == localipc.DeleteRoot || method == localipc.RenameRoot || method == localipc.WorkflowSubscribe || method == localipc.WorkflowSave || method == localipc.WorkflowPreflight {
		if got != (localipc.Error{RequestID: id, Code: code}) {
			t.Fatalf("%s: private reply = %#v, want %s", method, got, code)
		}
		return
	}
	if !matchesCommandError(got, id, code) {
		t.Fatalf("%s: got %#v, want %s without detail", method, got, code)
	}
}

func requireDeletedRoot(t *testing.T, peer *localipc.Client, p localipc.DeleteRootParams, runID string) {
	t.Helper()
	dir, id, head := p.Workspace, p.TreeID, p.BaseHeadSeq
	sessionWireError(t, peer, "continue", "start_turn", localipc.StartTurnParams{
		Workspace: dir, SessionID: &id, Input: "next",
	}, "not_found")
	sessionWireError(t, peer, "status", "status", localipc.RunParams{TreeID: id, RunID: runID}, "not_found")
	sessionWireError(t, peer, "view", localipc.RootView, localipc.RootViewParams{Workspace: dir, TreeID: id}, "not_found")
	sessionWireError(t, peer, "root", localipc.RootHistory, localipc.RootHistoryParams{
		Workspace: dir, TreeID: id, HeadSeq: head, IncludeInput: true,
	}, "not_found")
	sessionWireError(t, peer, "task", localipc.TaskHistory, localipc.TaskHistoryParams{
		Workspace: dir, TreeID: id, TaskID: id, HeadSeq: head,
	}, "not_found")
	sessionWireError(t, peer, "input", localipc.HistoryInputRead, localipc.HistoryInputReadParams{
		Workspace: dir, TreeID: id, TaskID: id, RunID: runID, AdmissionSeq: 1, HeadSeq: head,
	}, "not_found")
	for _, sub := range []string{"old", "fresh"} {
		sessionWireError(t, peer, sub, "subscribe", localipc.SubscribeParams{TreeID: id, AfterSeq: head}, "tree_not_found")
	}
	page := resultWire[localipc.ListSessionsResult](t, callWire(t, peer, "list", localipc.ListSessions,
		localipc.ListSessionsParams{Workspace: dir}), "list")
	if page.Partial || page.Truncated || len(page.Sessions) != 0 {
		t.Fatalf("removed tree still listed: %+v", page)
	}
}

func TestSessionManageIPCRenameAndDeleteNative(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "http://127.0.0.1")
			before := indexFiles(t, config)
			// Use the real Engine and its private Store, suppressing inference.
			factory := func(ctx context.Context, config, path string, opts agent.OpenOptions) (workspaceEngine, error) {
				e, err := agent.Open(ctx, config, path, opts)
				return quietEngine{e}, err
			}
			var c *Core
			var conn net.Conn
			if mode == "ephemeral" {
				var err error
				c, conn, err = StartEphemeral(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close() })
				c.factory = factory
			} else {
				l := newTestListener()
				c = startTestCore(t, config, l, nil, factory)
				server, client := net.Pipe()
				l.incoming <- server
				conn = client
			}
			peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			if ack := peer.Negotiated(); ack.Minor != localipc.ProtocolMinor || !slices.Contains(ack.Capabilities, localipc.GroupCore) {
				t.Fatalf("session management not negotiated: %+v", ack)
			}
			start := localipc.StartTurnParams{Workspace: dir, Input: "original input"}
			run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", "start_turn", start), "start")
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)
			engine := c.workspaces[0].engine
			id := run.TreeID
			head := taskTreeView(t, c, id).Seq
			rename := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: head, Title: "新标题"}
			for range 2 {
				resultWire[localipc.Empty](t, callWire(t, peer, "rename", localipc.RenameRoot, rename), "rename")
			}
			p := localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: head}
			sessionWireError(t, peer, "stale", localipc.DeleteRoot, p, "head_conflict")
			p.BaseHeadSeq++
			foreign := p
			foreign.Workspace = t.TempDir()
			sessionWireError(t, peer, "foreign", localipc.DeleteRoot, foreign, "not_found")
			sessionWireError(t, peer, "active", localipc.DeleteRoot, p, "not_archived")
			requireSessionTitle(t, c, dir, id, p.BaseHeadSeq, rename.Title)
			if _, err := engine.GetSession(t.Context(), id); err != nil {
				t.Fatalf("denied delete changed Native session: %v", err)
			}
			resultWire[localipc.Empty](t, callWire(t, peer, "archive", localipc.SetRootArchived, localipc.SetRootArchivedParams{
				Workspace: dir, TreeID: id, BaseHeadSeq: p.BaseHeadSeq, Archived: true,
			}), "archive")
			p.BaseHeadSeq++
			subscribeWire(t, peer, "old", id, p.BaseHeadSeq)
			for range 2 {
				resultWire[localipc.Empty](t, callWire(t, peer, "delete", localipc.DeleteRoot, p), "delete")
			}
			sessionWireError(t, peer, "delete", localipc.RenameRoot, rename, "request_id_conflict")
			sessionWireError(t, peer, "again", localipc.DeleteRoot, p, "not_found")
			requireDeletedRoot(t, peer, p, run.RunID)
			if _, err := engine.GetSession(t.Context(), id); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("deleted Native session: %v", err)
			}
			if len(c.workspaces) != 1 || len(c.trees) != 0 {
				t.Fatal("delete retained the tree or opened another workspace")
			}
			if mode == "ephemeral" && !maps.Equal(before, indexFiles(t, config)) {
				t.Fatal("ephemeral management changed persistent storage")
			}
		})
	}
}
