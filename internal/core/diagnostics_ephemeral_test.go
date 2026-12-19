package core

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func startEphemeralLogHost(t *testing.T, ctx context.Context, dir string) (*Core, *localipc.Client) {
	t.Helper()
	c, pipe, err := StartEphemeral(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.factory = memoryFactory
	main, err := localipc.NewClient(pipe, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = main.Close() })
	return c, main
}

func dialEphemeralLogs(t *testing.T, c *Core) net.Conn {
	t.Helper()
	var dial coreclient.Redial = c.DialEphemeralLogs
	ctx, cancel := context.WithCancel(t.Context())
	conn, err := dial(ctx)
	cancel() // The dial context ends before the IPC handshake.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func connectEphemeralLogs(t *testing.T, c *Core) (*localipc.Client, net.Conn) {
	t.Helper()
	conn := dialEphemeralLogs(t, c)
	caps := []string{localipc.GroupDiagnostics}
	client, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	if ack := client.Negotiated(); ack.InstanceID != c.InstanceID() || ack.Minor != localipc.ProtocolMinor || !slices.Equal(ack.Capabilities, caps) {
		t.Fatalf("diagnostics handshake: %+v", ack)
	}
	return client, conn
}

func requireEphemeralPipes(t *testing.T, c *Core, count int) {
	t.Helper()
	synctest.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.conns) != count || c.active != count {
		t.Fatalf("connections=%d active=%d, want %d each", len(c.conns), c.active, count)
	}
}

func TestEphemeralLogsAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, main := startEphemeralLogHost(t, t.Context(), t.TempDir())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if conn, err := c.DialEphemeralLogs(ctx); conn != nil || err != context.Canceled {
			t.Fatalf("cancelled dial: %v, %v", conn, err)
		}
		for _, hello := range []localipc.Hello{
			{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor},
			{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore}},
			{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupDiagnostics}},
		} {
			conn := dialEphemeralLogs(t, c)
			if err := localipc.WriteFrame(conn, hello); err != nil {
				t.Fatal(err)
			}
			if f, err := localipc.ReadFrame(conn); err != nil || f != (localipc.Error{Code: "protocol_error"}) {
				t.Fatalf("logs pipe handshake for %+v: %#v, %v", hello, f, err)
			}
		}
		requireEphemeralPipes(t, c, 1)
		logs, conn := connectEphemeralLogs(t, c)
		// Bypass the client's own gate with a valid business request.
		req := localipc.Request{InstanceID: c.InstanceID(), RequestID: "run", Method: "start_turn",
			Params: localipc.StartTurnParams{Workspace: t.TempDir(), Input: "forbidden"}}
		if err := localipc.WriteFrame(conn, req); err != nil {
			t.Fatal(err)
		}
		if got := readWire(t, logs); got != (localipc.Error{RequestID: "run", Code: "unsupported_command"}) {
			t.Fatalf("business command on logs pipe: %#v", got)
		}
		for _, peer := range []*localipc.Client{logs, main} {
			resultWire[localipc.Empty](t, callWire(t, peer, "ping", "ping", localipc.Empty{}), "ping")
		}
	})
}

func TestEphemeralLogsDisconnectAndSlowReader(t *testing.T) {
	dir, workspace := configHome(t), t.TempDir()
	writeCoreConfig(t, dir, "http://127.0.0.1")
	synctest.Test(t, func(t *testing.T) {
		c, main := startEphemeralLogHost(t, t.Context(), dir)
		filter := localipc.LogsFilter{Component: "config"}
		subscribeAndReadCatalog := func() (*localipc.Client, localipc.LogsSubscription) {
			t.Helper()
			logs, _ := connectEphemeralLogs(t, c)
			p := localipc.LogsSubscribeParams{LogsFilter: filter}
			sub := resultWire[localipc.LogsSubscribeResult](t, callWire(t, logs, "sub", localipc.LogsSubscribe, p), "sub")
			catalog := localipc.ConfigCatalogParams{View: "saved"}
			resultWire[localipc.ConfigCatalogResult](t, callWire(t, main, "get", localipc.ConfigCatalog, catalog), "get")
			return logs, sub.LogsSubscription
		}
		logs, boundary := subscribeAndReadCatalog()
		live, ok := readWire(t, logs).(localipc.LogEntry)
		if !ok || live.SubscriptionID != boundary.SubscriptionID || live.Entry.Seq <= boundary.HeadSeq ||
			live.Entry.InstanceID != main.Negotiated().InstanceID || live.Entry.Operation != diagnostics.ConfigCatalog {
			t.Fatalf("unexpected diagnostic after %+v: %+v", boundary, live)
		}
		if err := logs.Close(); err != nil {
			t.Fatal(err)
		}
		requireEphemeralPipes(t, c, 1)

		// Leave the next notification blocked in net.Pipe throughout a full turn.
		_, slow := subscribeAndReadCatalog()
		requireEphemeralPipes(t, c, 2)
		start := localipc.StartTurnParams{Workspace: workspace, Input: "hello"}
		run := resultWire[localipc.StartTurnResult](t, callWire(t, main, "new", "start_turn", start), "new")
		subscribeWire(t, main, "events", run.TreeID, 0)
		for {
			event := readWire(t, main).(localipc.Event).Event
			if event.Type == runFinished {
				var finish finishRecord
				if err := json.Unmarshal(event.Payload, &finish); err != nil || finish.RunID != run.RunID || finish.State != completed {
					t.Fatalf("unexpected terminal event: %s, %v", event.Payload, err)
				}
				break
			}
		}
		requireEphemeralPipes(t, c, 2)
		time.Sleep(6 * time.Second) // Advance past the blocked IPC write deadline.
		requireEphemeralPipes(t, c, 1)
		resultWire[localipc.Empty](t, callWire(t, main, "ping", "ping", localipc.Empty{}), "ping")
		retry, _ := connectEphemeralLogs(t, c)
		q := localipc.LogsQueryParams{LogsFilter: filter, AfterSeq: &boundary.HeadSeq}
		page := resultWire[localipc.LogsQueryResult](t, callWire(t, retry, "query", localipc.LogsQuery, q), "query").LogsPage
		var replayed, missed bool
		for _, entry := range page.Entries {
			if entry.InstanceID == c.InstanceID() && entry.Operation == diagnostics.ConfigCatalog {
				replayed = replayed || entry.Seq == live.Entry.Seq
				missed = missed || entry.Seq > slow.HeadSeq
			}
		}
		if !replayed || !missed {
			t.Fatalf("missing delivered or blocked notification in history: %+v", page)
		}
	})
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("ephemeral runtime changed the config directory: %v, %v", entries, err)
	}
}

func TestEphemeralLogsShutdown(t *testing.T) {
	dir := t.TempDir()
	disk := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	if conn, err := disk.DialEphemeralLogs(t.Context()); conn != nil || err != localipc.CommandError("unsupported_command") {
		t.Fatalf("persistent Core accepted an ephemeral dial: %v, %v", conn, err)
	}
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl")
	// Recovery would truncate this incomplete line.
	before := worktreeFile(t, path) + `{"seq":`
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{"disconnect", "cancel"} {
		t.Run(trigger, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c, main := startEphemeralLogHost(t, ctx, dir)
				logs, ready := connectEphemeralLogs(t, c)
				pending := dialEphemeralLogs(t, c)
				requireEphemeralPipes(t, c, 3)
				q := localipc.LogsQueryParams{}
				page := resultWire[localipc.LogsQueryResult](t, callWire(t, logs, "query", localipc.LogsQuery, q), "query").LogsPage
				var started bool
				for _, e := range page.Entries {
					if e.InstanceID == disk.InstanceID() {
						t.Fatal("ephemeral query returned persistent diagnostics")
					}
					if e.Operation == diagnostics.CoreStart && e.InstanceID == c.InstanceID() {
						started = true
					}
				}
				if !started {
					t.Fatal("missing ephemeral Core start")
				}
				resultWire[localipc.LogsSubscribeResult](t, callWire(t, logs, "sub", localipc.LogsSubscribe, localipc.LogsSubscribeParams{}), "sub")
				if trigger == "cancel" {
					cancel()
				} else if err := main.Close(); err != nil {
					t.Fatal(err)
				}
				requireEphemeralPipes(t, c, 0)
				if err := c.Wait(); err != nil {
					t.Fatal(err)
				}
				for _, conn := range []net.Conn{ready, pending} {
					if f, err := localipc.ReadFrame(conn); f != nil || err != io.EOF {
						t.Fatalf("log pipe after shutdown: %#v, %v", f, err)
					}
				}
				if conn, err := c.DialEphemeralLogs(t.Context()); conn != nil || err != errClosing {
					t.Fatalf("dial after shutdown: %v, %v", conn, err)
				}
			})
			if worktreeFile(t, path) != before {
				t.Fatal("ephemeral logs pipe changed persistent diagnostics")
			}
		})
	}
}
