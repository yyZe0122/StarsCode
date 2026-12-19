package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func openWorkspaceIndexClient(t *testing.T, config string, ephemeral bool) (*Core, *coreclient.Client, *session.SQLiteStore) {
	t.Helper()
	var c *Core
	var conn net.Conn
	var store *session.SQLiteStore
	if ephemeral {
		var err error
		c, conn, err = StartEphemeral(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		store = c.log.(*session.SQLiteStore)
	} else {
		listener := newTestListener()
		c = startTestCore(t, config, listener, nil, memoryFactory)
		store = historyDiskLog(t, config)
		server, peer := net.Pipe()
		listener.incoming <- server
		conn = peer
	}
	client, err := coreclient.Open(t.Context(), conn, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return c, client, store
}

func appendIndexInput(t *testing.T, store *session.SQLiteStore, dir, id, text string) session.TreeEvent {
	t.Helper()
	start := rootViewRecordedStart(t, dir, id)
	body, err := session.NewTreeInput(id, start.RunID, id, 1, text)
	if err != nil {
		t.Fatal(err)
	}
	start.InputVersion, start.Input = inputVersion, inputWithBody(inputUser, inputRecorded, body)
	raw, err := json.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	event, err := appendFixtureEvent(store, session.WithTreeInput(t.Context(), body), id, 0, runStarted, raw)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func requireIndexError(t *testing.T, err error, code string) {
	t.Helper()
	if problem, ok := err.(localipc.Error); !ok || problem.Code != code || problem.Detail != "" {
		t.Fatalf("expected %s without detail, got %v", code, err)
	}
}

func indexFiles(t *testing.T, dir string) map[string]int64 {
	t.Helper()
	files := make(map[string]int64)
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[path] = -1
			return nil
		}
		info, err := entry.Info()
		if err == nil {
			files[path] = info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestWorkspaceIndexClientPages(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			ephemeral := mode == "ephemeral"
			var before map[string]int64
			if ephemeral {
				appendIndexInput(t, historyDiskLog(t, config), dir, session.NewID(), "disk only")
				before = indexFiles(t, config)
			}
			c, client, store := openWorkspaceIndexClient(t, config, ephemeral)
			ctx := t.Context()
			w, err := client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{})
			if err != nil || w.Workspaces == nil || len(w.Workspaces) != 0 || w.Partial || w.Truncated {
				t.Fatalf("initial workspaces = %+v, %v", w, err)
			}
			s, err := client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir})
			if err != nil || s.Sessions == nil || len(s.Sessions) != 0 || s.Partial || s.Truncated {
				t.Fatalf("initial sessions = %+v, %v", s, err)
			}
			if !ephemeral {
				requireOnlyDiagnosticStorage(t, config)
			}

			var sessions []localipc.SessionSummary
			var workspaces []localipc.WorkspaceSummary
			root := latestRootStart(t, dir)
			for i := 1; i <= 51; i++ {
				id := fmt.Sprintf("%08x%024x", i, 0)
				title := fmt.Sprintf("第 %d 项", i)
				row := appendIndexInput(t, store, dir, id, title)
				sessions = append(sessions, localipc.SessionSummary{TreeID: id, TreeKind: localipc.TreeKindAgent, Title: title, UpdatedAt: row.At, HeadSeq: 1})
				if i == 51 {
					workspaces = append(workspaces, localipc.WorkspaceSummary{
						WorkspaceKey: workspaceKey(root.WorkspaceID), Workspace: root.Workspace, UpdatedAt: row.At, TreeCount: 51,
					})
					break
				}
				other := latestRootStart(t, t.TempDir())
				row = appendIndexInput(t, store, other.Workspace, session.NewID(), "other")
				workspaces = append(workspaces, localipc.WorkspaceSummary{
					WorkspaceKey: workspaceKey(other.WorkspaceID), Workspace: other.Workspace, UpdatedAt: row.At, TreeCount: 1,
				})
			}
			for i := range workspaces {
				if !ephemeral {
					workspaces[i].WorkspaceProject = mainProject(workspaces[i].Workspace, workspaces[i].WorkspaceKey)
				}
			}
			for i := range sessions {
				sessions[i].Agent = "native"
				sessions[i].State = "unresolved"
				if !ephemeral {
					sessions[i].WorkspaceProject = mainProject(root.Workspace, workspaceKey(root.WorkspaceID))
				}
			}
			slices.SortFunc(workspaces, func(a, b localipc.WorkspaceSummary) int { return cmp.Compare(a.WorkspaceKey, b.WorkspaceKey) })
			if !ephemeral {
				before = indexFiles(t, config)
			}
			w, err = client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{})
			if err != nil || !slices.Equal(w.Workspaces, workspaces[:50]) || w.Partial || !w.Truncated || w.NextAfterKey != workspaces[49].WorkspaceKey {
				t.Fatalf("first workspace page: %d, %v", len(w.Workspaces), err)
			}
			w, err = client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{AfterKey: w.NextAfterKey})
			if err != nil || !slices.Equal(w.Workspaces, workspaces[50:]) || w.Partial || w.Truncated || w.NextAfterKey != "" {
				t.Fatalf("last workspace page: %+v, %v", w, err)
			}
			s, err = client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir})
			if err != nil || !slices.Equal(s.Sessions, sessions[:50]) || s.Partial || !s.Truncated || s.NextAfterID != sessions[49].TreeID {
				t.Fatalf("first session page: %d, %v", len(s.Sessions), err)
			}
			s, err = client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir, AfterID: s.NextAfterID})
			if err != nil || !slices.Equal(s.Sessions, sessions[50:]) || s.Partial || s.Truncated || s.NextAfterID != "" {
				t.Fatalf("last session page: %+v, %v", s, err)
			}
			w, err = client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{AfterKey: workspaces[0].WorkspaceKey, Limit: 2})
			if err != nil || !slices.Equal(w.Workspaces, workspaces[1:3]) || !w.Truncated || w.NextAfterKey != workspaces[2].WorkspaceKey {
				t.Fatalf("short workspace page: %+v, %v", w, err)
			}
			after := "00000001" + strings.Repeat("f", 24) // A cursor need not still identify a tree.
			s, err = client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir, AfterID: after, Limit: 1})
			if err != nil || !slices.Equal(s.Sessions, sessions[1:2]) || !s.Truncated || s.NextAfterID != sessions[1].TreeID {
				t.Fatalf("short session page: %+v, %v", s, err)
			}
			roots, err := client.ListRoots(ctx, localipc.ListRootsParams{Workspace: dir})
			if err != nil || len(roots.Roots) != 50 || !roots.Truncated || roots.Partial {
				t.Fatalf("list_roots: %d, %v", len(roots.Roots), err)
			}
			slices.SortFunc(sessions, func(a, b localipc.SessionSummary) int {
				x, _ := time.Parse(time.RFC3339Nano, a.UpdatedAt)
				y, _ := time.Parse(time.RFC3339Nano, b.UpdatedAt)
				return cmp.Or(y.Compare(x), cmp.Compare(a.TreeID, b.TreeID))
			})
			for i, r := range roots.Roots {
				if r.RootID != sessions[i].TreeID || r.UpdatedAt != sessions[i].UpdatedAt {
					t.Fatal("list_roots lost activity order")
				}
			}
			sub, err := client.Subscribe(ctx, localipc.SubscribeParams{TreeID: sessions[0].TreeID})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sub.Next(ctx, nil, func(localipc.Frame) error { return errors.New("unexpected view") })
			requireIndexError(t, err, "tree_not_found")
			if c.snapshot != nil || len(c.trees) != 0 || len(c.workspaces) != 0 || !maps.Equal(before, indexFiles(t, config)) {
				t.Fatal("query loaded runtime state or changed storage")
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			if ephemeral && !maps.Equal(before, indexFiles(t, config)) {
				t.Fatal("ephemeral Core changed persistent storage")
			}
			requireCoreDiagnosticPair(t, c, 1, diagnostics.OK)
		})
	}
}

func TestWorkspaceIndexClientPartial(t *testing.T) {
	_, client, store := openWorkspaceIndexClient(t, t.TempDir(), false)
	ctx, dir := t.Context(), t.TempDir()
	p := localipc.ListSessionsParams{Workspace: dir, Limit: 1}
	bad := latestRootStart(t, dir)
	bad.Selection.Driver = "unknown-driver"
	appendSelectionTestRow(t, store, strings.Repeat("0", 32), 0, runStarted, bad)
	_, err := client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{})
	requireIndexError(t, err, "storage_error")
	_, err = client.ListSessions(ctx, p)
	requireIndexError(t, err, "storage_error")
	other := t.TempDir()
	appendSelectionTestRow(t, store, session.NewID(), 0, runStarted, latestRootStart(t, other))
	healthy, err := client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: other})
	if err != nil || len(healthy.Sessions) != 1 || healthy.Partial {
		t.Fatalf("foreign damage crossed the workspace index: %+v, %v", healthy, err)
	}
	for range 2 {
		appendSelectionTestRow(t, store, session.NewID(), 0, runStarted, latestRootStart(t, dir))
	}
	first, err := client.ListSessions(ctx, p)
	if err != nil || len(first.Sessions) != 1 || !first.Partial || !first.Truncated {
		t.Fatalf("partial first page: %+v, %v", first, err)
	}
	p.AfterID = first.NextAfterID
	last, err := client.ListSessions(ctx, p)
	if err != nil || len(last.Sessions) != 1 || last.Partial || last.Truncated || last.Sessions[0].TreeID <= p.AfterID {
		t.Fatalf("page after corrupt row: %+v, %v", last, err)
	}
	w, err := client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{Limit: 1})
	if err != nil || len(w.Workspaces) != 1 || !w.Partial || !w.Truncated {
		t.Fatalf("partial workspaces: %+v, %v", w, err)
	}
	_, err = client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: "relative"})
	requireIndexError(t, err, "invalid_workspace")
}

func TestWorkspaceIndexEscapedFrameBoundary(t *testing.T) {
	// Size synthetic paths independently of the host filesystem's path limit.
	groups := make(map[string]indexedWorkspace)
	for i := 1; i <= 50; i++ {
		groups[fmt.Sprintf("%064x", i)] = indexedWorkspace{path: "/" + strings.Repeat("&", 3500), treeCount: 1, updatedAt: time.Unix(0, 0).UTC()}
	}
	check := func(n int) int {
		t.Helper()
		page, err := packWorkspacePage(groups, true, localipc.ListWorkspacesParams{})
		if err != nil || len(page.Workspaces) != n || !page.Partial || !page.Truncated || page.NextAfterKey != fmt.Sprintf("%064x", n) {
			t.Fatalf("escaped page: %d, want %d, %v", len(page.Workspaces), n, err)
		}
		frame, err := localipc.EncodeFrame(localipc.Result{RequestID: strings.Repeat("r", 64), Value: page})
		if err != nil {
			t.Fatal(err)
		}
		return len(frame)
	}
	key := fmt.Sprintf("%064x", 49)
	group := groups[key]
	group.path += strings.Repeat("x", localipc.MaxPayloadBytes-check(49))
	groups[key] = group
	if n := check(49); n != localipc.MaxPayloadBytes {
		t.Fatalf("frame including header = %d bytes", n)
	}
	group.path += "x"
	groups[key] = group
	check(48)
	next, err := packWorkspacePage(groups, true, localipc.ListWorkspacesParams{AfterKey: fmt.Sprintf("%064x", 48)})
	if err != nil || len(next.Workspaces) != 2 || next.Workspaces[0].WorkspaceKey != key || next.Truncated || next.NextAfterKey != "" {
		t.Fatalf("could not resume after shortened page: %d, %v", len(next.Workspaces), err)
	}
}

func TestWorkspaceIndexClientTitles(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	store := historyDiskLog(t, config)
	const savedKey = "synthetic-saved-credential"
	want := make(map[string]string)
	for _, tc := range []struct{ text, title string }{
		{"\t 甲\u3000乙\r\n" + strings.Repeat("界", 59) + "🌟尾部", "甲 乙 " + strings.Repeat("界", 59) + "🌟"},
		{"\x00 \t\n\u2028", ""},
		{strings.Repeat("短", 70) + "\nAuthorization: Bearer synthetic", ""},
		{strings.Repeat("敏", 70) + savedKey, ""},
		{"Authorization:\nBearer synthetic", ""},
		{"图像 data:image/png;base64,AAAA", ""},
	} {
		id := session.NewID()
		appendIndexInput(t, store, dir, id, tc.text)
		want[id] = cmp.Or(tc.title, "会话 "+id[:8])
	}
	for _, state := range []string{"", inputWithheld, inputUnrecorded} {
		id := session.NewID()
		start := rootViewRecordedStart(t, dir, id)
		if state != "" {
			start.InputVersion, start.Input = inputVersion, &inputRecord{Kind: inputUser, State: state}
		}
		appendRootViewRun(t, store, id, 0, start, "not a title")
		want[id] = "会话 " + id[:8]
	}
	c, client, _ := openWorkspaceIndexClient(t, config, false)
	c.configMu.Lock()
	c.savedCreds.Update(providerconfig.CredentialTarget{Field: "apiKey"}, "INDEX_TEST", new(savedKey))
	c.configMu.Unlock()
	ctx := t.Context()
	page, err := client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir})
	if err != nil || len(page.Sessions) != len(want) || page.Truncated || page.Partial {
		t.Fatalf("cold title page: %d, %v", len(page.Sessions), err)
	}
	for _, s := range page.Sessions {
		if s.Title != want[s.TreeID] {
			t.Errorf("wrong title for %s", s.TreeID)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	requireCoreDiagnosticPair(t, c, 1, diagnostics.OK)
}

func TestWorkspaceIndexClientDamagedInput(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	_, client, store := openWorkspaceIndexClient(t, config, false)
	first, last := strings.Repeat("a", 32), strings.Repeat("b", 32)
	event := appendIndexInput(t, store, dir, first, "first")
	record, err := decodeFirstRoot(event, publishedV2DriverRules)
	if err != nil {
		t.Fatal(err)
	}
	appendSelectionTestRow(t, store, first, 1, runFinished, finishRecord{RunID: record.RunID, State: completed})
	appendRootViewRun(t, store, first, 2, rootViewRecordedStart(t, dir, first), "later reply")
	appendIndexInput(t, store, dir, last, "second")
	inputs := filepath.Join(config, "platform", "v2", "trees", last, "inputs")
	files, err := os.ReadDir(inputs)
	if err != nil || len(files) != 1 {
		t.Fatalf("private input count %d, %v", len(files), err)
	}
	path := filepath.Join(inputs, files[0].Name())
	if err := os.WriteFile(path, []byte("forged"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	w, err := client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{})
	if err != nil || len(w.Workspaces) != 1 || w.Workspaces[0].TreeCount != 2 || w.Partial {
		t.Fatalf("workspace query read private input: %+v, %v", w, err)
	}
	s, err := client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir, Limit: 1})
	if err != nil || len(s.Sessions) != 1 || s.Sessions[0].Title != "first" || s.Sessions[0].HeadSeq != 5 || s.NextAfterID != first {
		t.Fatalf("first page with damaged next input: %+v, %v", s, err)
	}
	p := localipc.ListSessionsParams{Workspace: dir, AfterID: s.NextAfterID}
	_, err = client.ListSessions(ctx, p)
	requireIndexError(t, err, "storage_error")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = client.ListSessions(ctx, p)
	requireIndexError(t, err, "storage_error")
}

type waitingIndexInput struct {
	treeLog
	entered chan struct{}
}

func (l waitingIndexInput) ReadTreeInput(ctx context.Context, _ session.TreeInputRef) (string, error) {
	close(l.entered)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestWorkspaceIndexTitleCancellation(t *testing.T) {
	for _, action := range []string{"caller", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			dir, store := t.TempDir(), memorySQLite(t)
			appendIndexInput(t, store, dir, session.NewID(), "waiting")
			log := waitingIndexInput{treeLog: store, entered: make(chan struct{})}
			c := startTestCore(t, t.TempDir(), newTestListener(), log, nil)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			done := make(chan error, 1)
			go func() {
				_, err := c.ListSessions(ctx, localipc.ListSessionsParams{Workspace: dir})
				done <- err
			}()
			select {
			case <-log.entered:
			case <-time.After(time.Second):
				t.Fatal("title read did not start")
			}
			want := errors.New("stop reading")
			if action == "shutdown" {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				want = errClosing
			} else {
				cancel(want)
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
			case <-time.After(time.Second):
				t.Fatal("title read did not stop")
			}
		})
	}
}
