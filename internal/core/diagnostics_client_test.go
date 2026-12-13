package core

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func openDiagnosticsClient(t *testing.T, dir string, ephemeral bool) (*Core, *coreclient.Client, coreclient.Redial) {
	t.Helper()
	var c *Core
	var conn net.Conn
	var dial coreclient.Redial
	if ephemeral {
		var err error
		c, conn, err = StartEphemeral(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		c.factory = memoryFactory
		dial = c.DialEphemeralLogs
	} else {
		l := newTestListener()
		c = startTestCore(t, dir, l, session.NewMemoryTreeLog(), memoryFactory)
		dial = func(context.Context) (net.Conn, error) {
			server, peer := net.Pipe()
			l.incoming <- server
			return peer, nil
		}
		conn, _ = dial(t.Context())
	}
	main, err := coreclient.Open(t.Context(), conn, coreclient.Handshake{
		MinMinor: 7, MaxMinor: 7, Capabilities: []string{"tree", localipc.ConfigCatalog},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = main.Close() })
	return c, main, dial
}

func subscribeClientLogs(t *testing.T, main *coreclient.Client, dial coreclient.Redial, filter localipc.LogsFilter, after coreclient.LogCursor) (*coreclient.Logs, diagnostics.Sequence) {
	t.Helper()
	logs, err := main.OpenLogs(t.Context(), dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	sub, err := logs.Subscribe(t.Context(), filter, after)
	if err != nil {
		t.Fatal(err)
	}
	return logs, sub.HeadSeq
}

func TestDiagnosticsClientFilteredResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		c, main, dial := openDiagnosticsClient(t, t.TempDir(), false)
		filter := localipc.LogsFilter{Level: diagnostics.Warn, Component: "core", TreeID: strings.Repeat("a", 32)}
		appendQueryLogs(t, c, localipc.LogsMaxLimit, diagnostics.Info, diagnostics.TreeCommit, filter.TreeID)
		publish := func() diagnostics.Sequence {
			t.Helper()
			// Miss each filter separately, then publish one match.
			appendQueryLogs(t, c, 1, diagnostics.Info, diagnostics.TreeCommit, filter.TreeID)
			appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.WorktreeGit, filter.TreeID)
			appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.TreeCommit, strings.Repeat("b", 32))
			appendQueryLogs(t, c, 1, diagnostics.Warn, diagnostics.TreeCommit, filter.TreeID)
			view, err := c.LogsLive(0)
			if err != nil {
				t.Fatal(err)
			}
			return view.Head
		}
		history := publish()
		pipe, _ := dial(ctx)
		logs, head := subscribeClientLogs(t, main, func(context.Context) (net.Conn, error) { return pipe, nil }, filter, coreclient.LogCursor{})
		if head != history {
			t.Fatalf("subscription head %d, want %d", head, history)
		}
		// A live push blocks on the pipe before the query, and another before
		// Next's own catch-up. Both must follow the history through head.
		live := publish()
		page, err := logs.Query(ctx, localipc.LogsQueryParams{LogsFilter: filter, HeadSeq: &head, AfterSeq: querySeq(0)})
		if err != nil {
			t.Fatal(err)
		}
		requireLogsPage(t, page, localipc.LogsPage{HeadSeq: head, HasMore: true, NextAfterSeq: querySeq(localipc.LogsMaxLimit)})
		pending := publish()
		next := func(seq diagnostics.Sequence) coreclient.LogCursor {
			t.Helper()
			item, err := logs.Next(ctx)
			want := coreclient.LogCursor{InstanceID: c.InstanceID(), Seq: seq}
			if err != nil || item.Gap != nil || item.Cursor != want || item.Entry.Seq != seq || !filter.Matches(item.Entry) {
				t.Fatalf("next at %d: %+v, %v", seq, item, err)
			}
			return item.Cursor
		}
		next(history)
		applied := next(live)
		next(pending) // Delivered but not applied before transport loss.
		_ = pipe.Close()
		if _, err := logs.Next(ctx); err != net.ErrClosed {
			t.Fatalf("disconnect: %v", err)
		}
		logs, _ = subscribeClientLogs(t, main, dial, filter, applied)
		next(pending)
		next(publish())
		if err := logs.Unsubscribe(ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func readCatalogDiagnostic(t *testing.T, c *Core, main *coreclient.Client, filter localipc.LogsFilter) diagnostics.Entry {
	t.Helper()
	r, err := main.ConfigCatalog(t.Context(), localipc.ConfigCatalogParams{View: "saved"})
	if err != nil || r.Catalog.Main != "test/model" {
		t.Fatalf("main connection catalog: %q, %v", r.Catalog.Main, err)
	}
	synctest.Wait()
	p := queryLogs(t, c, localipc.LogsQueryParams{LogsFilter: filter, Limit: 1})
	if len(p.Entries) != 1 || p.Entries[0].Operation != diagnostics.ConfigCatalog ||
		p.Entries[0].Result != diagnostics.OK || p.Entries[0].InstanceID != c.InstanceID() {
		t.Fatalf("missing catalog diagnostic: %+v", p)
	}
	return p.Entries[0]
}

func TestDiagnosticsClientGenerations(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			dir := configHome(t)
			writeCoreConfig(t, dir, "http://127.0.0.1")
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				filter := localipc.LogsFilter{Level: diagnostics.Info, Component: "config"}
				applied := coreclient.LogCursor{Ephemeral: mode == "ephemeral"}
				var offline diagnostics.Entry
				for generation := range 2 {
					c, main, dial := openDiagnosticsClient(t, dir, applied.Ephemeral)
					if c.InstanceID() == applied.InstanceID {
						t.Fatal("restart reused the previous instance")
					}
					current := readCatalogDiagnostic(t, c, main, filter)
					logs, head := subscribeClientLogs(t, main, dial, filter, applied)
					live := readCatalogDiagnostic(t, c, main, filter)
					if current.Seq > head || live.Seq <= head {
						t.Fatalf("catalog reads %d and %d did not straddle head %d", current.Seq, live.Seq, head)
					}
					want := []diagnostics.Entry{current, live}
					if generation == 1 && !applied.Ephemeral {
						want = []diagnostics.Entry{offline, current, live}
					}
					for _, entry := range want {
						item, err := logs.Next(ctx)
						cursor := coreclient.LogCursor{InstanceID: c.InstanceID(), Seq: entry.Seq, Ephemeral: applied.Ephemeral}
						if err != nil || item.Gap != nil || !reflect.DeepEqual(item.Entry, entry) || item.Cursor != cursor {
							t.Fatalf("want %+v with cursor %+v, got %+v, %v", entry, cursor, item, err)
						}
						applied = item.Cursor
					}
					if err := logs.Close(); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					if generation == 0 {
						offline = readCatalogDiagnostic(t, c, main, filter)
					} else {
						run, _, err := main.StartTurn(ctx, localipc.StartTurnParams{Workspace: t.TempDir(), Input: "hello"})
						if err != nil {
							t.Fatal(err)
						}
						synctest.Wait()
						if status, _, err := main.Status(ctx, localipc.RunParams(run)); err != nil || status.State != completed {
							t.Fatalf("turn after closing log connection: %+v, %v", status, err)
						}
					}
					if err := c.Close(); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}
