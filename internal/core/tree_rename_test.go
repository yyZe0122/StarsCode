package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestRenameRootSubscriptionsAndHistory(t *testing.T) {
	log, dir, id := session.NewMemoryTreeLog(), t.TempDir(), session.NewID()
	appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "first")
	listener := newTestListener()
	hot := startTestCore(t, configHome(t), listener, log, nil)
	live := versionedPeer(t, listener, 6, "tree")
	warm, incremental := startRootViewReader(t, t.TempDir(), log, nil)
	view := func(c *Core) localipc.RootViewSnapshot {
		t.Helper()
		r, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
		if err != nil {
			t.Fatal(err)
		}
		return r.RootView
	}
	first := view(hot)
	if !reflect.DeepEqual(first, view(warm)) {
		t.Fatal("initial projections differ")
	}
	for _, peer := range []*localipc.Client{live, incremental} {
		if sub := subscribeWire(t, peer, "live", id, 3); sub.Mode != "replay" || sub.HeadSeq != 3 {
			t.Fatalf("initial subscription: %+v", sub)
		}
	}

	p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "SENSITIVE-1"}
	if err := hot.RenameRoot(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	first.HeadSeq++
	if !reflect.DeepEqual(first, view(hot)) {
		t.Fatal("rename changed the last run, its binding or its public state")
	}
	appendRootViewRun(t, log, id, 4, rootViewRecordedStart(t, dir, id), "second")
	p.BaseHeadSeq, p.Title = 7, "SENSITIVE-2"
	if err := hot.RenameRoot(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if got := view(warm); got.HeadSeq != 8 || !reflect.DeepEqual(got, view(hot)) {
		t.Fatal("incremental replay disagreed with the writer")
	}
	rows := readTree(t, log, id)
	if !slices.Equal(eventKinds(rows), []string{runStarted, driverOutput, runFinished, rootRenamed, runStarted, driverOutput, runFinished, rootRenamed}) {
		t.Fatal("unexpected log effects")
	}
	check := func(peer *localipc.Client, sub string) {
		t.Helper()
		for _, row := range rows[3:] {
			want := row.Payload
			if row.Type == rootRenamed {
				if !bytes.Contains(want, []byte("SENSITIVE")) {
					t.Fatal("lost the stored rename payload")
				}
				want = []byte("{}")
			}
			frame, ok := readWire(t, peer).(localipc.Event)
			e := frame.Event
			if !ok || frame.SubscriptionID != sub || e.TreeID != id || e.Seq != row.Seq || e.At != row.At || e.Type != row.Type || !bytes.Equal(e.Payload, want) {
				t.Fatalf("wrong public event at %d", row.Seq)
			}
		}
	}
	for _, peer := range []*localipc.Client{live, incremental} {
		check(peer, "live")
		if sub := subscribeWire(t, peer, "cached", id, 3); sub.Mode != "replay" || sub.HeadSeq != 8 {
			t.Fatalf("replay boundary: %+v", sub)
		}
		check(peer, "cached")
	}
	page, err := hot.RootHistory(t.Context(), localipc.RootHistoryParams{Workspace: dir, TreeID: id, HeadSeq: 8})
	h := page.RootHistory
	if err != nil || h.NextAfterSeq != 8 || len(h.Records) != 6 {
		t.Fatalf("default history: %d records, %v", len(h.Records), err)
	}
	for i, seq := range []int64{1, 2, 3, 5, 6, 7} {
		if h.Records[i].Seq != seq || h.Records[i].Input != nil {
			t.Fatal("rename changed default history fields or record range")
		}
	}
	roots, err := hot.ListRoots(t.Context(), localipc.ListRootsParams{Workspace: dir})
	if err != nil || len(roots.Roots) != 1 || roots.Roots[0].UpdatedAt != rows[7].At {
		t.Fatalf("list_roots did not advance to the new activity time: %v", err)
	}
	for _, result := range []any{roots, h, view(hot)} {
		if raw, err := json.Marshal(result); err != nil || bytes.Contains(raw, []byte("SENSITIVE")) || bytes.Contains(raw, []byte("root.renamed")) {
			t.Fatalf("unexpected default projection: %v", err)
		}
	}
	ok := turnDiagnostic{op: diagnostics.TreeCommit, result: diagnostics.OK}
	requireTurnDiagnostics(t, hot, ok, ok)
}

func TestRenameRootConfirmation(t *testing.T) {
	for _, fault := range []string{"none", "mismatch", "failed", "conflict"} {
		t.Run(fault, func(t *testing.T) {
			log, dir, id := session.NewMemoryTreeLog(), t.TempDir(), session.NewID()
			appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "reply")
			p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "SENSITIVE"}
			hook := logHook{TreeLog: log}
			hook.append = func(ctx context.Context, tree string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
				if fault == "conflict" && seq == 3 {
					appendSelectionTestRow(t, log, tree, seq, rootRenamed, renameRecord{Title: "won"})
				}
				row, err := log.AppendEvent(ctx, tree, seq, typ, raw)
				if err != nil {
					return row, err
				}
				return row, session.ErrTreeCommitUnknown
			}
			hook.confirm = func(ctx context.Context, tree string, row session.TreeEvent) (session.TreeEvent, error) {
				confirmed, err := log.ConfirmEvent(ctx, tree, row)
				if row.Type == rootRenamed {
					if !bytes.Contains(row.Payload, []byte("SENSITIVE")) && fault != "conflict" {
						t.Fatal("attempted to confirm the public payload")
					}
					switch fault {
					case "failed":
						return session.TreeEvent{}, errors.New("confirmation failed")
					case "mismatch":
						confirmed.Payload = []byte("{}")
					}
				}
				return confirmed, err
			}
			listener := newTestListener()
			c := startTestCore(t, t.TempDir(), listener, hook, nil)
			err := c.RenameRoot(t.Context(), p)
			switch fault {
			case "none":
				if err != nil {
					t.Fatal(err)
				}
				requireSessionTitle(t, c, dir, id, 4, p.Title)
			case "conflict":
				requireCode(t, err, errHeadConflict)
				p.BaseHeadSeq = 4
				if err := c.RenameRoot(t.Context(), p); err != nil {
					t.Fatal(err)
				}
				requireSessionTitle(t, c, dir, id, 5, p.Title)
			default:
				requireCode(t, err, errStorage)
				if sub := subscribeWire(t, connectTest(t, listener), "prior", id, 3); sub.HeadSeq != 3 {
					t.Fatal("unconfirmed rename advanced the subscription")
				}
				page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir})
				requireCode(t, err, errStorage)
				if len(page.Sessions) != 0 {
					t.Fatal("unconfirmed title returned")
				}
			}
		})
	}
}

func TestRenameRootStrictReplayAndPageScope(t *testing.T) {
	for _, raw := range []string{
		"{}", "{\"title\":null}", "{\"title\":1}", "{\"Title\":\"x\"}", "{\"title\":\"x\",\"title\":\"y\"}",
		"{\"title\":\"x\",\"other\":true}", "{\"title\":\"\\ud800\"}", "{\"title\":\"a\\nb\"}",
	} {
		if _, err := decodeTreeRecord(session.TreeEvent{Type: rootRenamed, Payload: []byte(raw)}); err == nil {
			t.Fatalf("accepted bad root.renamed record %s", raw)
		}
	}
	log, dir := session.NewMemoryTreeLog(), t.TempDir()
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	appendRootViewRun(t, log, first, 0, rootViewRecordedStart(t, dir, first), "reply")
	appendSelectionTestRow(t, log, first, 3, rootRenamed, renameRecord{Title: "first"})
	appendSelectionTestRow(t, log, second, 0, runStarted, rootViewRecordedStart(t, dir, second))
	c := startTestCore(t, t.TempDir(), newTestListener(), log, nil)
	tree := c.tree(second)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	_, err := c.loadTree(tree)
	if err == nil {
		err = c.commit(t.Context(), tree, rootRenamed, renameRecord{Title: "while active"})
	}
	tree.mu.Unlock()
	requireCode(t, err, errStorage)
	appendSelectionTestRow(t, log, second, 1, rootRenamed, renameRecord{Title: "while active"})
	_, err = c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: second})
	requireCode(t, err, errStorage)
	page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir, Limit: 1})
	if err != nil || !page.Truncated || len(page.Sessions) != 1 || page.Sessions[0].Title != "first" || page.NextAfterID != first {
		t.Fatalf("off-page bad rename affected the selected page: %v", err)
	}
	_, err = c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir, AfterID: first})
	requireCode(t, err, errStorage)
}
