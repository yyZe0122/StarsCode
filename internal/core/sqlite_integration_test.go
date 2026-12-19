package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestSQLiteHistoricalTurnCut(t *testing.T) {
	config, dir, id := t.TempDir(), t.TempDir(), session.NewID()
	db := historyDiskLog(t, config)
	hot := startTestCore(t, config, newTestListener(), db, nil)
	start := rootViewRecordedStart(t, dir, id)
	start.InstanceID = hot.InstanceID()
	appendSelectionTestRow(t, db, id, 0, runStarted, start)
	emit := func(n int64, kind, text string) {
		appendSelectionTestRow(t, db, id, n, driverOutput, outputRecord{RunID: start.RunID, Event: driver.Event{Type: kind, Text: text}})
	}
	emit(1, "delta", "first")
	tree := hot.tree(id)
	tree.lease.Store(&turn{id: start.RunID})
	query := localipc.RootTurnsParams{Workspace: dir, TreeID: id, HeadSeq: 2}
	before, err := hot.RootTurns(t.Context(), query)
	tree.lease.Store(nil)
	hot.releaseTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	emit(2, "delta", " later")
	emit(3, "thinking", "private")
	emit(4, "thinking", " future")
	emit(5, "delta", "tail")
	appendSelectionTestRow(t, db, id, 6, runFinished, finishRecord{RunID: start.RunID, State: completed})
	check := func(c *Core) {
		t.Helper()
		page, err := c.RootTurns(t.Context(), query)
		a, _ := json.Marshal(before)
		b, _ := json.Marshal(page)
		if err != nil || !bytes.Equal(a, b) || len(page.RootTurns.Turns) != 1 {
			t.Fatalf("historical page changed: %s / %s, %v", a, b, err)
		}
		turn := page.RootTurns.Turns[0]
		if turn.State != running || turn.EndSeq != 0 || turn.BodyCount != 1 || turn.Process.ItemCount != 0 || len(turn.Reply) != 1 || turn.Reply[0].Text != "first" {
			t.Fatalf("future text, count or state: %+v", turn)
		}
		for _, tc := range []struct {
			section, text string
			head          int64
		}{{"body", "first", 2}, {"process", "private", 4}} {
			v, err := c.RootTurnItems(t.Context(), localipc.RootTurnItemsParams{Workspace: dir, TreeID: id, RunID: start.RunID, HeadSeq: tc.head, Section: tc.section})
			items := v.RootTurnItems.Items
			if err != nil || len(items) != 1 || items[0].Text != tc.text || items[0].LastSeq != tc.head || items[0].TextBytes != int64(len(tc.text)) {
				t.Fatalf("%s at %d: %+v, %v", tc.section, tc.head, v, err)
			}
		}
		last := query
		last.HeadSeq = 7
		v, err := c.RootTurns(t.Context(), last)
		if err != nil || len(v.RootTurns.Turns) != 1 || v.RootTurns.Turns[0].State != completed || v.RootTurns.Turns[0].BodyCount != 2 || v.RootTurns.Turns[0].Process.ItemCount != 1 {
			t.Fatalf("terminal projection: %+v %v", v, err)
		}
	}
	check(hot)
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	check(startTestCore(t, config, newTestListener(), historyDiskLog(t, config), nil))
}

func TestSQLiteCommandReceiptAcrossRestartAndPurge(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	db := historyDiskLog(t, config)
	_, remove, _ := deleteRootFixture(t, config, dir, db)
	listener := newTestListener()
	hook := logHook{SQLiteStore: db}
	const title = "private-test-title"
	rename := localipc.RenameRootParams{Workspace: dir, TreeID: remove.TreeID, BaseHeadSeq: remove.BaseHeadSeq, Title: title}
	var origin string
	hook.append = func(ctx context.Context, id string, seq int64, kind string, raw json.RawMessage) (session.TreeEvent, error) {
		if kind != rootRenamed {
			return appendFixtureEvent(db, ctx, id, seq, kind, raw)
		}
		before, err := db.GetCommandReceipt(ctx, origin, "rename", localipc.RenameRoot)
		if err != nil || before.State != "pending" || len(before.Signature) != 32 || len(before.Reply) != 0 {
			t.Errorf("before commit: %+v, %v", before, err)
		}
		row, err := appendFixtureEvent(db, ctx, id, seq, kind, raw)
		after, readErr := db.GetCommandReceipt(ctx, origin, "rename", localipc.RenameRoot)
		if readErr != nil || after.State != "done" || bytes.Contains(after.Reply, []byte(title)) {
			t.Errorf("receipt missing from event transaction: %+v, %v", after, readErr)
		}
		return row, err
	}
	c := startTestCore(t, config, listener, hook, nil)
	origin = c.InstanceID()
	peer := connectTest(t, listener)
	for range 2 {
		resultWire[localipc.Empty](t, callWire(t, peer, "rename", localipc.RenameRoot, rename), "rename")
	}
	rename.Title = "different"
	sessionWireError(t, peer, "rename", localipc.RenameRoot, rename, "request_id_conflict")
	remove.BaseHeadSeq++
	remove = archiveForDelete(t, c, remove)
	resultWire[localipc.Empty](t, callWire(t, peer, "delete", localipc.DeleteRoot, remove), "delete")
	if _, err := db.GetTree(t.Context(), remove.TreeID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	signature := sha256.Sum256([]byte("external action"))
	key := session.CommandKey{OriginInstance: origin, RequestID: "effect", Method: "cancel_run", Signature: signature[:]}
	if _, fresh, err := db.RegisterCommand(t.Context(), key, time.Now()); err != nil || !fresh {
		t.Fatal(err)
	}
	check := func(client *localipc.Client, id, method, state string) {
		t.Helper()
		p := localipc.GetCommandReceiptParams{OriginInstance: origin, RequestID: id, Method: method}
		r := resultWire[localipc.GetCommandReceiptResult](t, callWire(t, client, "inspect", localipc.GetCommandReceipt, p), "inspect").CommandReceipt
		if r.State != state || len(r.Reply) > 1024 || strings.Contains(r.Reply, title) || (state == "done") != (r.Reply != "") {
			t.Fatalf("receipt for %s: %+v", id, r)
		}
	}
	check(peer, "effect", key.Method, "pending")
	check(peer, "delete", localipc.DeleteRoot, "done")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	listener = newTestListener()
	cold := startTestCore(t, config, listener, nil, memoryFactory)
	db = cold.ownedDB
	if cold.InstanceID() == origin {
		t.Fatal("instance reused")
	}
	peer = connectTest(t, listener)
	check(peer, "rename", localipc.RenameRoot, "done")
	check(peer, "delete", localipc.DeleteRoot, "done")
	check(peer, "effect", key.Method, "unknown")
	if r, fresh, err := db.RegisterCommand(t.Context(), key, time.Now()); err != nil || fresh || r.State != "unknown" {
		t.Fatalf("re-issued unknown command: %+v %v", r, err)
	}
}
