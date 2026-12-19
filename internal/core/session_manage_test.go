package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func requireSessionTitle(t *testing.T, c *Core, dir, id string, head int64, title string) {
	t.Helper()
	page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir})
	if err != nil || page.Partial || page.Truncated || len(page.Sessions) != 1 {
		t.Fatalf("session page at %d: %d items, %v", head, len(page.Sessions), err)
	}
	s := page.Sessions[0]
	if s.TreeID != id || s.HeadSeq != head || s.Title != title {
		t.Fatalf("unexpected session identity, head or title at %d", head)
	}
}

func TestSessionMetadataAfterSteerWithdrawal(t *testing.T) {
	for _, state := range []string{steerWithdrawn, steerApplied, "invalid"} {
		t.Run(state, func(t *testing.T) {
			id, dir, log := session.NewID(), t.TempDir(), memorySQLite(t)
			start := rootViewRecordedStart(t, dir, id)
			appendSelectionTestRow(t, log, id, 0, runStarted, start)
			appendSelectionTestRow(t, log, id, 1, steerQueued, steerQueuedRecord{
				RunID: start.RunID, SteerID: "hint", StartSeq: 1, BindingSeq: 1, Input: &inputRecord{Kind: inputUser, State: inputWithheld},
			})
			appendSelectionTestRow(t, log, id, 2, runFinished, finishRecord{RunID: start.RunID, State: failed})
			appendSelectionTestRow(t, log, id, 3, steerState, steerStateRecord{RunID: start.RunID, SteerID: "hint", State: state})
			appendSelectionTestRow(t, log, id, 4, rootRenamed, renameRecord{Title: "after withdrawal"})
			appendSelectionTestRow(t, log, id, 5, rootPinned, rootStateRecord{})
			c := startTestCore(t, t.TempDir(), newTestListener(), log, noACPBackend(t))
			page, err := c.ListSessions(t.Context(), localipc.ListSessionsParams{Workspace: dir})
			if state != steerWithdrawn {
				_, err = c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
				requireCode(t, err, errStorage)
				return
			}
			if err != nil || page.Partial || len(page.Sessions) != 1 || page.Sessions[0].Title != "after withdrawal" ||
				page.Sessions[0].PinnedAt != readTree(t, log, id)[5].At {
				t.Fatalf("withdrawal hid the rename or pin: %+v, %v", page, err)
			}
			view, err := c.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
			if err != nil || view.RootView.PinnedAt != page.Sessions[0].PinnedAt {
				t.Fatalf("cold replay disagrees with session metadata: %+v, %v", view, err)
			}
		})
	}
}

func TestRenameRootTitlesAndColdRead(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			dir, config, id := t.TempDir(), t.TempDir(), session.NewID()
			before := indexFiles(t, config)
			c, _, store := openWorkspaceIndexClient(t, config, mode == "ephemeral")
			first := appendIndexInput(t, store, dir, id, "\n 首  标题 ")
			start, err := decodeFirstRoot(first, c.history)
			if err != nil {
				t.Fatal(err)
			}
			appendSelectionTestRow(t, store, id, 1, runFinished, finishRecord{RunID: start.RunID, State: completed})
			requireSessionTitle(t, c, dir, id, 2, "首 标题")
			p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 2, Title: "  新  标题 <&> 🌟 "}
			disconnected, cancel := context.WithCancel(t.Context())
			cancel()
			if err := c.RenameRoot(disconnected, p); err != nil {
				t.Fatal(err)
			}
			requireSessionTitle(t, c, dir, id, 3, p.Title)
			// Preserve the exact index boundary even when a rename wins between
			// enumeration and the selected page's title reads.
			index, _, err := c.indexSessions(t.Context(), dir)
			if err != nil || len(index) != 1 {
				t.Fatalf("index: %v", err)
			}
			old := p.Title
			p.BaseHeadSeq, p.Title = 3, strings.Repeat("🌟", 64)
			if err := c.RenameRoot(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			if title, err := c.sessionLabel(t.Context(), index[0], index[0].title); err != nil || title != old {
				t.Fatalf("title advanced past the scan: %v", err)
			}
			head := int64(4)
			for range 22 {
				next := rootViewRecordedStart(t, dir, id)
				next.InputVersion, next.Input = inputVersion, &inputRecord{Kind: inputUser, State: inputWithheld}
				appendRootViewRun(t, store, id, head, next, "later reply")
				head += 3
			}
			requireSessionTitle(t, c, dir, id, head, p.Title)
			if c.snapshot != nil || len(c.workspaces) != 0 || len(c.turns) != 0 {
				t.Fatal("rename opened a workspace or started a turn")
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			if mode == "ephemeral" {
				if !maps.Equal(before, indexFiles(t, config)) {
					t.Fatal("ephemeral rename changed persistent storage")
				}
				return
			}

			cold, client, _ := openWorkspaceIndexClient(t, config, false)
			before = indexFiles(t, config)
			requireSessionTitle(t, cold, dir, id, head, p.Title)
			if cold.snapshot != nil || len(cold.trees) != 0 || len(cold.workspaces) != 0 || !maps.Equal(before, indexFiles(t, config)) {
				t.Fatal("cold list loaded Core state or wrote storage")
			}
			sub, err := client.Subscribe(t.Context(), localipc.SubscribeParams{TreeID: id})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sub.Next(t.Context(), nil, func(localipc.Frame) error { return errors.New("unexpected view") })
			requireIndexError(t, err, "tree_not_found")
			view, err := cold.RootView(localipc.RootViewParams{Workspace: dir, TreeID: id})
			if err != nil || view.RootView.HeadSeq != head || view.RootView.RootReply.Text != "later reply" {
				t.Fatalf("cold view after renames: %v", err)
			}
		})
	}
}

func TestRenameRootIdentityAndHead(t *testing.T) {
	log, dir, other, id := memorySQLite(t), t.TempDir(), t.TempDir(), session.NewID()
	c := startTestCore(t, t.TempDir(), newTestListener(), log, nil)
	start := rootViewRecordedStart(t, dir, id)
	appendSelectionTestRow(t, log, id, 0, runStarted, start)
	p := localipc.RenameRootParams{Workspace: other, TreeID: id, BaseHeadSeq: 9, Title: "new"}
	requireCode(t, c.RenameRoot(t.Context(), p), errNotFound)
	if len(c.trees) != 0 {
		t.Fatal("foreign root cached")
	}
	for _, path := range []string{"relative", filepath.Join(dir, "missing")} {
		p.Workspace = path
		requireCode(t, c.RenameRoot(t.Context(), p), errInvalidWorkspace)
	}
	p.Workspace = dir
	requireCode(t, c.RenameRoot(t.Context(), p), errRunUnresolved)
	appendSelectionTestRow(t, log, id, 1, runFinished, finishRecord{RunID: start.RunID, State: cancelled})
	for _, head := range []int64{1, 3} {
		p.BaseHeadSeq = head
		requireCode(t, c.RenameRoot(t.Context(), p), errHeadConflict)
	}
	p.Workspace = other
	requireCode(t, c.RenameRoot(t.Context(), p), errNotFound)
	p.Workspace, p.TreeID = dir, session.NewID()
	requireCode(t, c.RenameRoot(t.Context(), p), errNotFound)
	p.TreeID, p.BaseHeadSeq = id, 2
	alias := filepath.Join(other, "alias")
	linkDirectory(t, dir, alias)
	p.Workspace = alias
	done := make(chan error, 2)
	for _, title := range []string{"a", "b"} {
		q := p
		q.Title = title
		go func() { done <- c.RenameRoot(t.Context(), q) }()
	}
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, errHeadConflict) || len(readTree(t, log, id)) != 3 {
		t.Fatalf("same-head rename results: %v, %v", a, b)
	}
	p.Workspace, p.BaseHeadSeq = dir, 3
	moved := filepath.Join(other, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	requireCode(t, c.RenameRoot(t.Context(), p), errNotFound)
	p.Workspace = moved
	requireCode(t, c.RenameRoot(t.Context(), p), errNotFound)
}

func TestRenameRootTitlePrivacy(t *testing.T) {
	log, config, dir, id := memorySQLite(t), configHome(t), t.TempDir(), session.NewID()
	writeSelectionConfig(t, config, `{"model":"p/m","provider":{"p":{"options":{"baseURL":"https://example.invalid","apiKey":"synthetic-running"}}}}`)
	c := startTestCore(t, config, newTestListener(), log, nil)
	if _, err := c.loadSnapshot(); err != nil {
		t.Fatal(err)
	}
	appendRootViewRun(t, log, id, 0, rootViewRecordedStart(t, dir, id), "reply")
	p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "synthetic-saved"}
	if err := c.RenameRoot(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	c.configMu.Lock()
	c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "TEST", &p.Title)
	c.configMu.Unlock()
	requireSessionTitle(t, c, dir, id, 4, "会话 "+id[:8])
	p.BaseHeadSeq = 4
	for _, title := range []string{
		"", "\u3000 ", "\xff", "a\u2028b", "a\u2029b", "a\nb", "a\x00b", strings.Repeat("星", 65),
		"prefix synthetic-running", "synthetic-saved suffix", "aUtHoRiZaTiOn: Bearer synthetic",
		"-----BEGIN PRIVATE KEY-----", "data:video/mp4;base64,AAAA",
	} {
		p.Title = title
		if err := c.RenameRoot(t.Context(), p); err != errInvalidTitle {
			t.Fatalf("invalid title did not return a bare invalid_title: %v", err)
		}
	}
	if len(readTree(t, log, id)) != 4 {
		t.Fatal("rejected title reached storage")
	}
}

func TestOpenRejectsLinkedPlatformDatabase(t *testing.T) {
	config := t.TempDir()
	db := historyDiskLog(t, config)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "platform", "v2", "core.db")
	if err := os.Link(path, filepath.Join(t.TempDir(), "outside")); err != nil {
		t.Fatal(err)
	}
	if other, err := diskSQLite(t, config); err == nil {
		other.Close()
		t.Fatal("linked database accepted")
	}
}

func TestRenameRootRechecksLeaseAndShutdown(t *testing.T) {
	config, dir, id := t.TempDir(), t.TempDir(), session.NewID()
	start := rootViewRecordedStart(t, dir, id)
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		appendRootViewRun(t, log, id, 0, start, "reply")
		c := startTestCore(t, config, newTestListener(), log, nil)
		tree := c.tree(id)
		defer c.releaseTree(tree)
		p := localipc.RenameRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 3, Title: "denied"}
		done := make(chan error, 1)
		waitForLock := func() {
			tree.mu.Lock()
			go func() { done <- c.RenameRoot(t.Context(), p) }()
			synctest.Wait()
		}
		waitForLock()
		tree.lease.Store(&turn{tree: tree, workspace: start.Workspace, workspaceID: start.WorkspaceID})
		tree.mu.Unlock()
		requireCode(t, <-done, errRunBusy)
		tree.mu.Lock()
		tree.lease.Store(nil)
		tree.mu.Unlock()
		waitForLock()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		tree.mu.Unlock()
		requireCode(t, <-done, errClosing)
		requireCode(t, c.RenameRoot(t.Context(), p), errClosing)
		if len(readTree(t, log, id)) != 3 {
			t.Fatal("blocked rename reached storage")
		}
	})
}

func TestRenameRootTurnLease(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeCoreConfig(t, config, "https://example.invalid")
	synctest.Test(t, func(t *testing.T) {
		store := memorySQLite(t)
		preparing, resume := make(chan struct{}), make(chan struct{})
		cleaning, retire := make(chan struct{}), make(chan struct{})
		hook := logHook{SQLiteStore: store, append: func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
			row, err := appendFixtureEvent(store, ctx, id, seq, typ, raw)
			if typ == runFinished && seq > 3 {
				close(cleaning)
				<-retire
			}
			return row, err
		}}
		calls := make(chan driverCall, 2)
		c := startTestCore(t, config, newTestListener(), hook, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
			return gatedSessionEngine{&testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}, preparing, resume}, nil
		})
		first, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "first"})
		if err != nil {
			t.Fatal(err)
		}
		(<-calls).finish <- nil
		synctest.Wait()
		p := localipc.RenameRootParams{Workspace: dir, TreeID: first.TreeID, BaseHeadSeq: 3, Title: "mine"}
		if err := c.RenameRoot(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		p.BaseHeadSeq, p.Title = 4, "denied"
		busy := func() {
			t.Helper()
			requireCode(t, c.RenameRoot(t.Context(), p), errRunBusy)
			foreign := p
			foreign.Workspace = other
			requireCode(t, c.RenameRoot(t.Context(), foreign), errNotFound)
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
		p.BaseHeadSeq = 7
		busy()
		close(retire)
		synctest.Wait()
		requireSessionTitle(t, c, dir, first.TreeID, 7, "mine")
		if err := c.RenameRoot(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	})
}
