package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modernc.org/sqlite"
)

var sqliteEpoch = time.Date(2026, 12, 1, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

func openTestSQLite(t *testing.T, dir string, ephemeral bool) *SQLiteStore {
	t.Helper()
	s, err := OpenSQLite(t.Context(), dir, ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func testStart(id string) TreeDelta {
	return TreeDelta{
		TreeID: id, Type: "run.started", Payload: []byte("{}"), At: sqliteEpoch,
		Create: &TreeWorkspace{WorkspaceID: "identity", Workspace: "workspace"},
		Run:    &RunDelta{RunID: NewID(), StartSeq: 1, InstanceID: NewID(), Source: "user", State: "running"},
	}
}

func testDelta(id string, head int64, kind string) TreeDelta {
	return TreeDelta{TreeID: id, ExpectedHead: head, Type: kind, Payload: []byte("{}"), At: sqliteEpoch}
}

func testEnd(start TreeDelta, head int64) TreeDelta {
	d := testDelta(start.TreeID, head, "run.finished")
	d.Run = &RunDelta{RunID: start.Run.RunID, StartSeq: start.Run.StartSeq, State: "completed"}
	return d
}

func appendSQLite(t *testing.T, s *SQLiteStore, d TreeDelta) TreeEvent {
	t.Helper()
	event, err := s.Append(t.Context(), d)
	if err != nil || event.Seq != d.ExpectedHead+1 || event.Type != d.Type || !bytes.Equal(event.Payload, d.Payload) {
		t.Fatalf("append %s at %d: %+v %v", d.Type, d.ExpectedHead, event, err)
	}
	return event
}

func assertSQLitePragmas(t *testing.T, s *SQLiteStore, mode string) {
	t.Helper()
	for name, want := range map[string]string{
		"journal_mode": mode, "foreign_keys": "1", "synchronous": "1", "user_version": "1", "temp_store": "2", "busy_timeout": "5000",
	} {
		var got string
		if err := s.db.QueryRow("PRAGMA " + name).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %s, want %s: %v", name, got, want, err)
		}
	}
	if stats := s.db.Stats(); stats.MaxOpenConnections != 1 || stats.Idle != 1 {
		t.Fatalf("pool: %+v", stats)
	}
	var tables, strict int
	if err := s.db.QueryRow(`SELECT count(*),sum(strict) FROM pragma_table_list
		WHERE schema='main' AND name NOT LIKE 'sqlite_%'`).Scan(&tables, &strict); err != nil || tables != 6 || strict != 6 {
		t.Fatalf("schema: %d tables, %d strict, %v", tables, strict, err)
	}
}

func discardSQLiteConn(t *testing.T, s *SQLiteStore) {
	t.Helper()
	conn, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatal(err)
	}
	conn.Close()
}

func TestSQLitePhysicalConnections(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "résumé #百分号%")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := openTestSQLite(t, dir, false)
	assertSQLitePragmas(t, s, "wal")
	if _, err := os.Stat(filepath.Join(dir, "platform", "v2", "core.db")); err != nil || !s.Persistent() {
		t.Fatalf("database location: %v", err)
	}
	start := testStart(NewID())
	appendSQLite(t, s, start)
	discardSQLiteConn(t, s)
	assertSQLitePragmas(t, s, "wal")
	if row, err := s.GetTree(t.Context(), start.TreeID); err != nil || row.HeadSeq != 1 {
		t.Fatalf("reopen: %+v %v", row, err)
	}
	if err := s.CheckpointTruncate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA user_version=2"); err != nil {
		t.Fatal(err)
	}
	discardSQLiteConn(t, s)
	if err := s.db.Ping(); err == nil || !strings.Contains(err.Error(), "user_version") {
		t.Fatalf("accepted newer database: %v", err)
	}
}

func TestSQLiteEphemeral(t *testing.T) {
	dir := t.TempDir()
	s := openTestSQLite(t, filepath.Join(dir, "missing"), true)
	assertSQLitePragmas(t, s, "memory")
	if s.Persistent() {
		t.Fatal("memory store reported persistent")
	}
	start := testStart(NewID())
	appendSQLite(t, s, start)
	other := openTestSQLite(t, "\x00invalid path", true)
	if _, err := other.GetTree(t.Context(), start.TreeID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("shared ephemeral state: %v", err)
	}
	if err := errors.Join(s.CheckpointTruncate(t.Context()), s.CheckpointFull(t.Context())); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("ephemeral files: %v %v", entries, err)
	}
	discardSQLiteConn(t, s)
	if err := s.db.Ping(); err == nil {
		t.Fatal("lost the memory connection and opened an empty database")
	}
}

func TestSQLiteRejectsPlatformLogs(t *testing.T) {
	const legacy = "core.db is missing. Legacy platform JSONL is unsupported. Back up the configuration directory and use a separate STARSCODE_HOME for a fresh database. Refusing to initialize over legacy data at "
	const deletion = "core.db is missing. Incomplete legacy platform deletion detected; refusing to initialize an empty database. Back up the configuration directory and use a separate STARSCODE_HOME for a fresh database. Found "
	pending := ".delete-" + NewID()
	for _, tc := range []struct{ name, path, prefix, found string }{
		{"trees/events", filepath.Join("trees", NewID(), "events.jsonl"), legacy, "events.jsonl"},
		{"trees/commit", filepath.Join("trees", NewID(), "commit.json"), legacy, "commit.json"},
		{"routing/events", filepath.Join("routing", NewID(), "events.jsonl"), legacy, "events.jsonl"},
		{"routing/commit", filepath.Join("routing", NewID(), "commit.json"), legacy, "commit.json"},
		{"delete/manifest", filepath.Join("trees", pending+".json"), deletion, pending + ".json"},
		{"delete/staged", filepath.Join("trees", pending, "tree-"+strings.Repeat("a", 64), "events.jsonl"), deletion, pending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := t.TempDir()
			base := filepath.Join(config, "platform", "v2")
			path := filepath.Join(base, tc.path)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("keep me"), 0600); err != nil {
				t.Fatal(err)
			}
			s, err := OpenSQLite(t.Context(), config, false)
			if err == nil {
				s.Close()
				t.Fatal("initialized over older log")
			}
			if !strings.HasPrefix(err.Error(), tc.prefix+`"`) || !strings.HasSuffix(err.Error(), tc.found+`"`) {
				t.Fatalf("missing log diagnosis: %v", err)
			}
			if _, err := os.Stat(filepath.Join(base, "core.db")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("created database: %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "keep me" {
				t.Fatalf("altered log: %q %v", data, err)
			}
		})
	}
}

func TestSQLiteAllowsPrivateFilesWithoutPlatformLogs(t *testing.T) {
	for name, relative := range map[string]string{
		"native": filepath.Join("native-sessions", strings.Repeat("a", 64), "events.jsonl"),
		"logs":   filepath.Join("logs", "diag-1.jsonl"),
		"inputs": filepath.Join("trees", NewID(), "inputs", "events.jsonl"),
	} {
		t.Run(name, func(t *testing.T) {
			config := t.TempDir()
			path := filepath.Join(config, "platform", "v2", relative)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("keep me"), 0600); err != nil {
				t.Fatal(err)
			}
			s := openTestSQLite(t, config, false)
			assertSQLitePragmas(t, s, "wal")
			if data, err := os.ReadFile(path); err != nil || string(data) != "keep me" {
				t.Fatalf("altered private file: %q %v", data, err)
			}
		})
	}
}

func TestSQLiteIndexPlans(t *testing.T) {
	s := openTestSQLite(t, "", true)
	check := func(index, query string, args ...any) {
		t.Helper()
		lines, err := sqlitePage(t.Context(), s.db, func(row sqliteScanner) (string, error) {
			var id, parent, unused int
			var plan string
			err := row.Scan(&id, &parent, &unused, &plan)
			return plan, err
		}, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("%s\n%s", index, plan)
		if !strings.Contains(plan, "SEARCH ") || !strings.Contains(plan, "INDEX "+index+" ") ||
			strings.Contains(plan, "SCAN ") || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("expected indexed seek on %s without scan or sorting", index)
		}
	}
	check("tree_page", treePageSQL, "key", false, "id", 5)
	for _, index := range []string{"tree_recent", "tree_pin"} {
		first, tied, older := recentTreeSQL(index == "tree_pin")
		check(index, first, "key", 5)
		check(index, tied, "key", "stamp", "id", 5)
		check(index, older, "key", "stamp", 5)
	}
	check("tree_expiry", treeExpirySQL, "to", "from", "id", 5)
	check("tree_cleanup", treeCleanupSQL, "from", "id", 5)
	check("native_owner", nativeOwnerSQL, "ref")
	check("routing_time", routingRangeSQL, "from", "id", "to", 5)
	check("receipt_retire", retireCommandSQL, "now", "instance")
}

func TestSQLiteDeleteAndResume(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s := openTestSQLite(t, dir, false)
	start := testStart(NewID())
	id := start.TreeID
	key := testCommand()
	if _, _, err := s.RegisterCommand(ctx, key, sqliteEpoch); err != nil {
		t.Fatal(err)
	}
	start.Receipt = &CommandResult{CommandKey: key, Reply: []byte("created"), CompletedAt: sqliteEpoch}
	start.Bindings = []BackendBinding{{TaskID: id, Driver: "native", BackendRef: id, FirstSeq: 1}}
	appendSQLite(t, s, start)
	d := testDelta(id, 1, "driver.event")
	d.Items = []TurnItemRow{{RunID: start.Run.RunID, Section: "body", Kind: "delta", FirstSeq: 2, LastSeq: 2, TextBytes: 1}}
	appendSQLite(t, s, d)
	appendSQLite(t, s, testEnd(start, 2))
	target := PendingDelete{TreeID: id, WorkspaceID: start.Create.WorkspaceID, HeadSeq: 3}
	cleanup := []byte("verified manifest")
	if err := s.MarkTreeDeleting(ctx, target, sqliteEpoch, cleanup); err == nil {
		t.Fatal("marked unarchived tree")
	}
	appendSQLite(t, s, testDelta(id, 3, RootArchived))
	if err := s.MarkTreeDeleting(ctx, target, sqliteEpoch, cleanup); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("marked stale tree: %v", err)
	}
	target.HeadSeq = 4
	if err := s.PurgeTree(ctx, id); err == nil {
		t.Fatal("purged without marker")
	}
	peer := openTestSQLite(t, dir, false)
	reader, err := peer.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	var head int64
	if err := reader.QueryRow("SELECT head_seq FROM trees WHERE tree_id=?", id).Scan(&head); err != nil || head != 4 {
		t.Fatalf("reader: %d %v", head, err)
	}
	if err := s.MarkTreeDeleting(ctx, target, sqliteEpoch, cleanup); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTreeDeleting(ctx, target, sqliteEpoch, []byte("replacement")); err == nil {
		t.Fatal("replaced cleanup authorization")
	}
	if _, err := s.db.Exec("PRAGMA busy_timeout=1"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckpointFull(ctx); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("reader did not block WAL checkpoint: %v", err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(peer.Close(), s.Close()); err != nil {
		t.Fatal(err)
	}
	s = openTestSQLite(t, dir, false)
	if _, err := s.GetTree(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("visible after marking: %v", err)
	}
	if _, err := s.ReadEvents(ctx, id, 1, 4, 4); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("events still visible: %v", err)
	}
	if page, err := s.ListAllTrees(ctx, "", 10); err != nil || len(page) != 0 {
		t.Fatalf("listed after marking: %+v %v", page, err)
	}
	if _, err := s.Append(ctx, testDelta(id, 4, "root.unarchived")); err == nil {
		t.Fatal("revived deleting tree")
	}
	if owner, err := s.NativeOwner(ctx, id); err != nil || owner != id {
		t.Fatalf("released native ref too soon: %q %v", owner, err)
	}
	queue, err := s.DeletingTrees(ctx, nil, 1)
	if err != nil || len(queue) != 1 || queue[0].TreeID != id || !bytes.Equal(queue[0].Cleanup, cleanup) {
		t.Fatalf("resume: %+v %v", queue, err)
	}
	if tail, err := s.DeletingTrees(ctx, &queue[0], 1); err != nil || len(tail) != 0 {
		t.Fatalf("duplicate cleanup: %+v %v", tail, err)
	}
	if err := s.CheckpointFull(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeTree(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"trees", "runs", "turn_items", "backend_bindings", "events"} {
		var count int
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("left %d rows in %s: %v", count, table, err)
		}
	}
	if r, err := s.GetCommandReceipt(ctx, key.OriginInstance, key.RequestID, key.Method); err != nil || string(r.Reply) != "created" {
		t.Fatalf("deleted receipt: %+v %v", r, err)
	}
}

func TestSQLiteRouting(t *testing.T) {
	ctx := t.Context()
	s := openTestSQLite(t, "", true)
	r := RoutingUsage{At: sqliteEpoch.UTC().Format(time.RFC3339Nano), WorkspaceKey: treeInputDigest([]byte("identity")),
		ProviderID: "router", ModelRef: "router/model", ModelID: "model", Purpose: "routing", CallID: sqliteID(2)}
	if err := s.SaveRoutingUsage(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRoutingUsage(ctx, r); err != nil {
		t.Fatalf("idempotent routing: %v", err)
	}
	changed := r
	changed.Failed = true
	if err := s.SaveRoutingUsage(ctx, changed); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("conflicting usage: %v", err)
	}
	changed.TreeID = NewID()
	if err := s.SaveRoutingUsage(ctx, changed); err == nil {
		t.Fatal("independent usage with tree ID")
	}
	for _, n := range []int{1, 3, 4} {
		next := r
		next.CallID = sqliteID(n)
		if n > 2 {
			next.At = sqliteEpoch.UTC().Add(time.Duration(n - 2)).Format(time.RFC3339Nano)
		}
		if err := s.SaveRoutingUsage(ctx, next); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.RoutingUsageRange(ctx, sqliteEpoch, sqliteEpoch.Add(2), nil, 1)
	if err != nil || len(page) != 1 || page[0].CallID != sqliteID(1) {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = s.RoutingUsageRange(ctx, sqliteEpoch, sqliteEpoch.Add(2), &page[0], 10)
	if err != nil || len(page) != 2 || page[0] != r || page[1].CallID != sqliteID(3) {
		t.Fatalf("time range: %+v %v", page, err)
	}
	if page, err := s.ListRoutingUsage(ctx, sqliteID(3), 10); err != nil || len(page) != 1 || page[0].CallID != sqliteID(4) {
		t.Fatalf("ID page: %+v %v", page, err)
	}
}

func TestSQLiteConstraints(t *testing.T) {
	s := openTestSQLite(t, "", true)
	start := testStart(NewID())
	appendSQLite(t, s, start)
	if _, _, err := s.RegisterCommand(t.Context(), testCommand(), sqliteEpoch); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"UPDATE trees SET archived_at='now',pinned_at='now'",
		"UPDATE trees SET deleting_at='now',cleanup=x'00'",
		"UPDATE trees SET cleanup=x'00'",
		"UPDATE trees SET archived_at='now',deleting_at='now'",
		"UPDATE runs SET state='completed'",
		"UPDATE runs SET state='failed',end_seq=start_seq,ended_at='now'",
		"UPDATE runs SET ended_at='now'",
		"UPDATE runs SET end_seq=2,ended_at='now'",
		"UPDATE events SET payload=zeroblob(262145)",
		"UPDATE events SET routing_call_id='x'",
		"UPDATE events SET kind='routing'",
		"UPDATE events SET tree_id=NULL",
		"UPDATE events SET seq=NULL",
		"UPDATE events SET tree_id=NULL,seq=NULL,kind='routing'",
		"UPDATE events SET tree_id=NULL,seq=NULL,routing_call_id='x'",
		"UPDATE command_receipts SET signature=zeroblob(31)",
		"UPDATE command_receipts SET signature=zeroblob(33)",
		"UPDATE command_receipts SET reply=x'01'",
		"UPDATE command_receipts SET state='done',retire_at='now'",
		"UPDATE command_receipts SET state='done',reply=zeroblob(1025),retire_at='now'",
		"UPDATE command_receipts SET state='unknown',reply=x'01'",
	} {
		if _, err := s.db.Exec(query); err == nil || !strings.Contains(err.Error(), "CHECK constraint") {
			t.Errorf("expected CHECK failure for %q, got %v", query, err)
		}
	}
}

func TestSQLiteCASAndFixedHead(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	start := testStart(NewID())
	appendSQLite(t, s, start)
	if _, err := s.Append(ctx, start); !errors.Is(err, ErrTreeSeqConflict) {
		t.Fatalf("duplicate tree: %v", err)
	}
	d := testDelta(start.TreeID, 1, "driver.event")
	d.Payload = []byte(`"` + strings.Repeat("x", 262143) + `"`)
	if _, err := s.Append(ctx, d); !errors.Is(err, ErrInvalidTreeInput) {
		t.Fatalf("oversize payload: %v", err)
	}
	d.Payload = []byte(`"` + strings.Repeat("x", 262142) + `"`)
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			_, err := s.Append(ctx, d)
			results <- err
		}()
	}
	var committed int
	for range cap(results) {
		err := <-results
		if err == nil {
			committed++
		} else if !errors.Is(err, ErrTreeSeqConflict) {
			t.Fatal(err)
		}
	}
	if committed != 1 {
		t.Fatalf("%d concurrent winners", committed)
	}
	appendSQLite(t, s, testEnd(start, 2))
	page, err := s.ReadEvents(ctx, start.TreeID, 1, 3, 2)
	if err != nil || len(page) != 2 || page[0].Seq != 1 || page[1].Seq != 2 || !bytes.Equal(page[1].Payload, d.Payload) {
		t.Fatalf("fixed page: %d %v", len(page), err)
	}
	if page, err := s.ReadEvents(ctx, start.TreeID, 3, 9, 2); err != nil || len(page) != 0 {
		t.Fatalf("past cutoff: %d %v", len(page), err)
	}
	if _, err := s.ReadEvents(ctx, start.TreeID, 1, 2, 4); !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("unavailable head: %v", err)
	}
	if _, err := s.db.Exec("DELETE FROM events WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadEvents(ctx, start.TreeID, 1, 3, 3); !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("undetected gap: %v", err)
	}
}

func TestSQLiteAppendCanceledAtCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openTestSQLite(t, "", true)
		start := testStart(NewID())
		appendSQLite(t, s, start)
		key := testCommand()
		if _, _, err := s.RegisterCommand(t.Context(), key, sqliteEpoch); err != nil {
			t.Fatal(err)
		}
		d := testDelta(start.TreeID, 1, "driver.event")
		d.Title = new("uncommitted")
		d.Receipt = &CommandResult{CommandKey: key, Reply: []byte("ok"), CompletedAt: sqliteEpoch}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var commits int
		err = conn.Raw(func(raw any) error {
			raw.(sqlite.HookRegisterer).RegisterCommitHook(func() int32 {
				commits++
				cancel()
				synctest.Wait() // Let the driver observe cancellation before rolling back.
				return 1
			})
			return nil
		})
		if err := errors.Join(err, conn.Close()); err != nil {
			t.Fatal(err)
		}
		if row, err := s.Append(ctx, d); commits != 1 || row.Seq != 0 || err != context.Canceled {
			t.Fatalf("commit attempts = %d, row = %+v, err = %v", commits, row, err)
		}
		if tree, err := s.GetTree(t.Context(), d.TreeID); err != nil || tree.HeadSeq != 1 || tree.Title != "" {
			t.Fatalf("canceled tree update: %+v %v", tree, err)
		}
		var count int
		if err := s.db.QueryRow("SELECT count(*) FROM events WHERE tree_id=?", d.TreeID).Scan(&count); err != nil || count != 1 {
			t.Fatalf("events after cancellation: %d %v", count, err)
		}
		if r, err := s.GetCommandReceipt(t.Context(), key.OriginInstance, key.RequestID, key.Method); err != nil || r.State != "pending" {
			t.Fatalf("canceled receipt: %+v %v", r, err)
		}
	})
}

func TestSQLiteCanceledCommitCheckTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openTestSQLite(t, "", true)
		conn, err := s.db.Conn(t.Context()) // Hold the only connection past the read deadline.
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		row, err := s.failedTreeCommit(ctx, NewID(), TreeEvent{Seq: 1}, context.Canceled)
		if closeErr := conn.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if row.Seq != 1 || !errors.Is(err, ErrTreeCommitUnknown) || !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unverified creation: %+v %v", row, err)
		}
	})
}

func TestSQLiteFailedTreeCommitEvidence(t *testing.T) {
	s := openTestSQLite(t, t.TempDir(), false)
	start := testStart(NewID())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Time{})
	defer stop()
	if row, err := s.failedTreeCommit(expired, start.TreeID, TreeEvent{Seq: 1}, context.DeadlineExceeded); row.Seq != 0 || err != context.DeadlineExceeded {
		t.Fatalf("expired creation: %+v %v", row, err)
	}
	d := testDelta(start.TreeID, 1, "driver.event")
	candidate := TreeEvent{Seq: 2, At: sqliteTime(d.At), Type: d.Type, Payload: d.Payload}
	unknown := func(ctx context.Context, cause error) {
		t.Helper()
		row, err := s.failedTreeCommit(ctx, d.TreeID, candidate, cause)
		if !errors.Is(err, ErrTreeCommitUnknown) || !errors.Is(err, cause) || row.Seq != candidate.Seq ||
			row.At != candidate.At || row.Type != candidate.Type || !bytes.Equal(row.Payload, candidate.Payload) {
			t.Fatalf("lost candidate or failure: %+v %v", row, err)
		}
	}
	unknown(ctx, context.Canceled) // An existing tree cannot disappear.
	appendSQLite(t, s, start)
	if row, err := s.failedTreeCommit(ctx, d.TreeID, candidate, sql.ErrTxDone); row.Seq != 0 || err != context.Canceled {
		t.Fatalf("automatic rollback: %+v %v", row, err)
	}
	fault := errors.New("commit failed")
	unknown(t.Context(), fault)
	unknown(t.Context(), context.Canceled)
	unknown(ctx, fault)
	unknown(ctx, errors.Join(context.Canceled, fault))
	appendSQLite(t, s, d)
	unknown(ctx, context.Canceled)
	if _, err := s.ConfirmEvent(t.Context(), d.TreeID, candidate); err != nil {
		t.Fatal(err)
	}
	candidate.Payload = []byte(`{"other":true}`)
	unknown(ctx, context.Canceled)
	if _, err := s.ConfirmEvent(t.Context(), d.TreeID, candidate); !errors.Is(err, ErrTreeCommitUnknown) {
		t.Fatalf("confirmed a conflicting event: %v", err)
	}
	if _, err := s.db.Exec("UPDATE trees SET head_seq=1 WHERE tree_id=?", d.TreeID); err != nil {
		t.Fatal(err)
	}
	unknown(ctx, context.Canceled) // The old head alone cannot disprove a write.
	if _, err := s.ConfirmEvent(t.Context(), d.TreeID, candidate); !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("accepted event beyond head: %v", err)
	}
}

func testCommand() CommandKey {
	sum := sha256.Sum256([]byte("{}"))
	return CommandKey{OriginInstance: NewID(), RequestID: "request:1", Method: "start_turn", Signature: sum[:], Grants: 7}
}

func sqliteID(n int) string {
	return fmt.Sprintf("%032x", n)
}

func TestSQLiteTreePages(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	key := treeInputDigest([]byte("identity"))
	for n, ns := range []int{0, 1, 1, 100000000, 100000001, 100000002} {
		start := testStart(sqliteID(n + 1))
		if n == 5 {
			start.Create.WorkspaceID = "different"
		}
		appendSQLite(t, s, start)
		end := testEnd(start, 1)
		end.At = sqliteEpoch.Add(time.Duration(ns))
		end.Title = new(fmt.Sprint(n + 1))
		end.Summary = []byte("done")
		appendSQLite(t, s, end)
	}
	row, err := s.GetTree(ctx, sqliteID(1))
	if err != nil || row.UpdatedAt != "2026-12-01T00:00:00.000000000Z" || row.Title != "1" || string(row.Summary) != "done" {
		t.Fatalf("metadata: %+v %v", row, err)
	}
	page, err := s.ListTrees(ctx, key, false, sqliteID(1), 2)
	if err != nil || len(page) != 2 || page[0].TreeID != sqliteID(2) || page[1].TreeID != sqliteID(3) {
		t.Fatalf("ID page: %+v %v", page, err)
	}
	checkRecent := func(pins bool, want ...int) {
		t.Helper()
		var after *TreeRow
		for index, n := range want {
			page, err := s.RecentTrees(ctx, key, pins, after, 2)
			if err != nil || len(page) != min(2, len(want)-index) || page[0].TreeID != sqliteID(n) ||
				len(page) == 2 && page[1].TreeID != sqliteID(want[index+1]) {
				t.Fatalf("recent (pins=%t) %d: %+v %v", pins, index, page, err)
			}
			after = &page[0]
		}
		if rest, err := s.RecentTrees(ctx, key, pins, after, 2); err != nil || len(rest) != 0 {
			t.Fatalf("extra page: %+v %v", rest, err)
		}
	}
	checkRecent(false, 5, 4, 2, 3, 1)
	for _, n := range []int{1, 3} {
		appendSQLite(t, s, testDelta(sqliteID(n), 2, "root.pinned"))
	}
	checkRecent(true, 1, 3, 5, 4, 2)
	checkRecent(false, 5, 4, 2, 1, 3)
	for _, n := range []int{1, 3} {
		appendSQLite(t, s, testDelta(sqliteID(n), 3, RootArchived))
	}
	checkRecent(true, 5, 4, 2)
	page, err = s.ListTrees(ctx, key, true, "", 10)
	if err != nil || len(page) != 2 || page[0].PinnedAt != "" || page[0].ArchivedAt != row.UpdatedAt {
		t.Fatalf("archived: %+v %v", page, err)
	}
	deadline := sqliteEpoch.Add(14 * 24 * time.Hour)
	if early, err := s.ExpiredTrees(ctx, deadline.Add(-1), nil, 2); err != nil || len(early) != 0 {
		t.Fatalf("expired early: %+v %v", early, err)
	}
	due, err := s.ExpiredTrees(ctx, deadline, &page[0], 2)
	if err != nil || len(due) != 1 || due[0].TreeID != sqliteID(3) {
		t.Fatalf("expiry boundary: %+v %v", due, err)
	}
	if _, err := s.Append(ctx, testDelta(sqliteID(1), 4, "root.pinned")); err == nil {
		t.Fatal("changed archived tree")
	}
	appendSQLite(t, s, testDelta(sqliteID(1), 4, "root.unarchived"))
	if row, err := s.GetTree(ctx, sqliteID(1)); err != nil || row.ArchivedAt != "" || row.PinnedAt != "" {
		t.Fatalf("unarchive: %+v %v", row, err)
	}
}

func TestSQLiteTurnsAndCheckpoints(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	start := testStart(NewID())
	start.Create.Workspace = t.TempDir()
	id, run := start.TreeID, start.Run.RunID
	meta := CheckpointMeta{
		CheckpointKey: CheckpointKey{TreeID: id, RunID: run, StartSeq: 1}, Version: CheckpointVersion,
		Kind: CheckpointNative, Status: CheckpointCapturing, Workspace: start.Create.Workspace, WorkspaceID: start.Create.WorkspaceID,
	}
	start.Run.CheckpointMeta = &meta
	appendSQLite(t, s, start)
	r, err := s.GetRun(ctx, id, run)
	if err != nil || r.CheckpointMeta == nil || r.CheckpointMeta.Status != CheckpointCapturing || r.CheckpointMeta.SHA256 == "" ||
		r.InstanceID != start.Run.InstanceID || r.State != "running" || r.EndSeq != 0 || r.StartedAt != sqliteTime(sqliteEpoch) {
		t.Fatalf("started: %+v %v", r, err)
	}
	second := testStart(id)
	second.ExpectedHead, second.Create, second.Run.StartSeq = 1, nil, 2
	if _, err := s.Append(ctx, second); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("overlapping run: %v", err)
	}
	body := TurnItemRow{RunID: run, Section: "body", Kind: "delta", FirstSeq: 2, LastSeq: 2, TextBytes: 3}
	d := testDelta(id, 1, "driver.event")
	d.Items = []TurnItemRow{body}
	appendSQLite(t, s, d)
	d.ExpectedHead = 2
	d.Items[0].LastSeq, d.Items[0].TextBytes = 3, 6
	d.Items[0].Meta = []byte("tail")
	appendSQLite(t, s, d)
	d.ExpectedHead = 3
	d.Items[0].LastSeq, d.Items[0].TextBytes = 4, 1
	if _, err := s.Append(ctx, d); err == nil {
		t.Fatal("accepted regressing text length")
	}
	d.Items = []TurnItemRow{{RunID: run, Section: "process", Kind: "tool_start", FirstSeq: 4, LastSeq: 4}}
	appendSQLite(t, s, d)
	item, err := s.GetTurnItem(ctx, id, run, "body", 0)
	if err != nil || item.FirstSeq != 2 || item.LastSeq != 3 || item.TextBytes != 6 || string(item.Meta) != "tail" {
		t.Fatalf("merged item: %+v %v", item, err)
	}
	items, err := s.ListTurnItems(ctx, id, run, "process", 0, 2)
	if err != nil || len(items) != 1 || items[0].Kind != "tool_start" {
		t.Fatalf("process: %+v %v", items, err)
	}
	end := testEnd(start, 4)
	meta.Status = CheckpointReady
	end.Run.CheckpointMeta = &meta
	end.Run.Summary = []byte("sealed")
	appendSQLite(t, s, end)
	if _, err := s.Append(ctx, testEnd(start, 5)); err == nil {
		t.Fatal("updated sealed run")
	}
	second.ExpectedHead, second.Run.StartSeq = 5, 6
	appendSQLite(t, s, second)
	page, err := s.ListRuns(ctx, id, 0, 1)
	if err != nil || len(page) != 1 || page[0].RunID != second.Run.RunID {
		t.Fatalf("newest: %+v %v", page, err)
	}
	page, err = s.ListRuns(ctx, id, page[0].StartSeq, 2)
	if err != nil || len(page) != 1 || page[0].EndSeq != 5 || page[0].State != "completed" ||
		string(page[0].Summary) != "sealed" || page[0].CheckpointMeta == nil || page[0].CheckpointMeta.Status != CheckpointReady {
		t.Fatalf("sealed: %+v %v", page, err)
	}
	encoded, err := EncodeCheckpoint(meta)
	var raw []byte
	if err != nil || s.db.QueryRow("SELECT checkpoint_meta FROM runs WHERE run_id=?", run).Scan(&raw) != nil || !bytes.Equal(raw, encoded) {
		t.Fatalf("checkpoint encoding: %v", err)
	}
	for _, change := range []func(*CheckpointMeta){
		func(m *CheckpointMeta) { m.Status = "bogus" },
		func(m *CheckpointMeta) { m.WorkspaceID = "other" },
		func(m *CheckpointMeta) { m.RunID = NewID() },
		func(m *CheckpointMeta) { m.StartSeq++ },
		func(m *CheckpointMeta) { m.NodeID = "planet"; m.AttemptNo = 1 },
	} {
		bad := meta
		change(&bad)
		if err := s.SetRunCheckpoint(ctx, meta.CheckpointKey, &bad); err == nil {
			t.Fatal("accepted mismatched checkpoint")
		}
	}
	if _, err := s.db.Exec("UPDATE runs SET checkpoint_meta=x'01' WHERE run_id=?", run); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRun(ctx, id, run); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("accepted corrupt checkpoint: %v", err)
	}
	if err := s.SetRunCheckpoint(ctx, meta.CheckpointKey, nil); err != nil {
		t.Fatal(err)
	}
	if r, err := s.GetRun(ctx, id, run); err != nil || r.CheckpointMeta != nil {
		t.Fatalf("retirement: %+v %v", r, err)
	}
}

func TestSQLiteBindingsAndAtomicReceipt(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	start := testStart(NewID())
	id := start.TreeID
	native := BackendBinding{TaskID: id, Driver: "native", BackendRef: id, FirstSeq: 1, EffectiveSeq: 1}
	child := BackendBinding{TaskID: NewID(), Driver: "native", BackendRef: NewID(), FirstSeq: 1}
	official := BackendBinding{TaskID: id, Driver: "codex", Provider: "one", BackendRef: id, FirstSeq: 1, EffectiveSeq: 1}
	start.Bindings = []BackendBinding{native, child, official}
	appendSQLite(t, s, start)
	other := testStart(NewID())
	other.Bindings = []BackendBinding{native}
	if _, err := s.Append(ctx, other); !errors.Is(err, ErrNativeOwnerConflict) {
		t.Fatalf("shared native ref: %v", err)
	}
	if _, err := s.GetTree(ctx, other.TreeID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed creation retained tree: %v", err)
	}
	other.Bindings = []BackendBinding{official}
	other.Bindings[0].TaskID = other.TreeID
	appendSQLite(t, s, other)
	if owner, err := s.NativeOwner(ctx, id); err != nil || owner != id {
		t.Fatalf("owner: %q %v", owner, err)
	}
	if list, err := s.ListBackendBindings(ctx, id); err != nil || len(list) != 3 {
		t.Fatalf("binding list: %+v %v", list, err)
	}
	key := testCommand()
	if _, fresh, err := s.RegisterCommand(ctx, key, sqliteEpoch); err != nil || !fresh {
		t.Fatalf("registration: %v %v", fresh, err)
	}
	d := testDelta(id, 1, "driver.event")
	child.EffectiveSeq, child.Evidence = 2, []byte("bound")
	d.Bindings = []BackendBinding{child}
	d.Title = new("new title")
	d.Run = &RunDelta{RunID: start.Run.RunID, StartSeq: 1, State: "running", Summary: []byte("new summary")}
	d.Items = []TurnItemRow{{RunID: start.Run.RunID, Section: "body", Kind: "delta", FirstSeq: 2, LastSeq: 2, TextBytes: 6}}
	d.Receipt = &CommandResult{CommandKey: key, Reply: []byte("ok"), CompletedAt: sqliteEpoch}
	d.Receipt.Grants++
	if _, err := s.Append(ctx, d); !errors.Is(err, ErrCommandNotPending) {
		t.Fatalf("settled with wrong grants: %v", err)
	}
	if tree, err := s.GetTree(ctx, id); err != nil || tree.HeadSeq != 1 || tree.Title != "" {
		t.Fatalf("partial tree write: %+v %v", tree, err)
	}
	if r, err := s.GetRun(ctx, id, start.Run.RunID); err != nil || r.Summary != nil {
		t.Fatalf("partial run write: %+v %v", r, err)
	}
	if _, err := s.GetTurnItem(ctx, id, start.Run.RunID, "body", 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("partial item write: %v", err)
	}
	if r, err := s.GetBackendBinding(ctx, id, "native", "", child.BackendRef); err != nil || r.EffectiveSeq != 0 {
		t.Fatalf("partial binding: %+v %v", r, err)
	}
	d.Receipt.Grants = key.Grants
	appendSQLite(t, s, d)
	if r, err := s.GetBackendBinding(ctx, id, "native", "", child.BackendRef); err != nil || r.FirstSeq != 1 || r.EffectiveSeq != 2 || string(r.Evidence) != "bound" {
		t.Fatalf("binding update: %+v %v", r, err)
	}
	if r, err := s.GetCommandReceipt(ctx, key.OriginInstance, key.RequestID, key.Method); err != nil || r.State != "done" || string(r.Reply) != "ok" {
		t.Fatalf("settlement: %+v %v", r, err)
	}
}

func TestSQLiteReceipts(t *testing.T) {
	ctx := t.Context()
	s := openTestSQLite(t, "", true)
	key := testCommand()
	short := key
	short.Signature = short.Signature[:31]
	if _, _, err := s.RegisterCommand(ctx, short, sqliteEpoch); err == nil {
		t.Fatal("accepted short signature")
	}
	if r, fresh, err := s.RegisterCommand(ctx, key, sqliteEpoch); err != nil || !fresh || r.State != "pending" {
		t.Fatalf("first registration: %+v %t %v", r, fresh, err)
	}
	if r, fresh, err := s.RegisterCommand(ctx, key, sqliteEpoch.Add(time.Hour)); err != nil || fresh || r.CreatedAt != sqliteTime(sqliteEpoch) {
		t.Fatalf("retry: %+v %t %v", r, fresh, err)
	}
	for _, tc := range []struct {
		change func(*CommandKey)
		want   error
	}{
		{func(k *CommandKey) { k.Method = "delete_root" }, ErrCommandConflict},
		{func(k *CommandKey) { k.Signature = make([]byte, 32) }, ErrCommandConflict},
		{func(k *CommandKey) { k.Grants-- }, ErrCommandGrants},
		{func(k *CommandKey) { k.Grants++ }, ErrCommandGrants},
	} {
		changed := key
		tc.change(&changed)
		if _, fresh, err := s.RegisterCommand(ctx, changed, sqliteEpoch); !errors.Is(err, tc.want) || fresh {
			t.Fatalf("mismatch: %v %t", err, fresh)
		}
	}
	completed := sqliteEpoch.Add(time.Hour)
	result := CommandResult{CommandKey: key, Reply: make([]byte, 1025), CompletedAt: completed}
	if err := s.SettleCommand(ctx, result); err == nil {
		t.Fatal("accepted oversize reply")
	}
	result.Reply = result.Reply[:1024]
	if err := s.SettleCommand(ctx, result); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleCommand(ctx, result); !errors.Is(err, ErrCommandNotPending) {
		t.Fatalf("changed terminal receipt: %v", err)
	}
	if r, fresh, err := s.RegisterCommand(ctx, key, completed); err != nil || fresh || len(r.Reply) != 1024 || r.State != "done" {
		t.Fatalf("retry terminal result: %s %t %v", r.State, fresh, err)
	}
	if _, err := s.GetCommandReceipt(ctx, key.OriginInstance, key.RequestID, "other"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("receipt for different method: %v", err)
	}
	current := testCommand()
	old := key
	old.RequestID = "abandoned"
	for _, k := range []CommandKey{current, old} {
		if _, fresh, err := s.RegisterCommand(ctx, k, completed); err != nil || !fresh {
			t.Fatalf("scoped registration: %t %v", fresh, err)
		}
	}
	if n, err := s.RecoverCommands(ctx, current.OriginInstance); err != nil || n != 1 {
		t.Fatalf("recovery: %d %v", n, err)
	}
	result.CommandKey = old
	if err := s.SettleCommand(ctx, result); !errors.Is(err, ErrCommandNotPending) {
		t.Fatalf("overwrote unknown: %v", err)
	}
	if r, fresh, err := s.RegisterCommand(ctx, old, completed); err != nil || fresh || r.State != "unknown" || r.Reply != nil {
		t.Fatalf("replayed unknown: %+v %t %v", r, fresh, err)
	}
	result.CommandKey = current
	if err := s.SettleCommand(ctx, result); err != nil {
		t.Fatal(err)
	}
	boundary := completed.Add(14 * 24 * time.Hour)
	if n, err := s.RetireCommands(ctx, current.OriginInstance, boundary.Add(-1)); err != nil || n != 0 {
		t.Fatalf("early retirement: %d %v", n, err)
	}
	if n, err := s.RetireCommands(ctx, current.OriginInstance, boundary); err != nil || n != 1 {
		t.Fatalf("retirement boundary: %d %v", n, err)
	}
	if _, err := s.GetCommandReceipt(ctx, key.OriginInstance, key.RequestID, key.Method); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old completion survived retirement: %v", err)
	}
	for _, k := range []CommandKey{current, old} {
		if _, err := s.GetCommandReceipt(ctx, k.OriginInstance, k.RequestID, k.Method); err != nil {
			t.Fatalf("removed current or unknown command: %v", err)
		}
	}
}
