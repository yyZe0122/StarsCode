package core

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestDiagnosticsIPCNegotiation(t *testing.T) {
	l := newTestListener()
	startTestCore(t, t.TempDir(), l, nil, memoryFactory)
	cli := []string{localipc.HumanInteractions, localipc.LatestRoot, "tree", localipc.TurnRules, localipc.TurnSelection}
	old := versionedPeer(t, l, 6, append(cli, localipc.DiagnosticsLogs)...)
	if ack := old.Negotiated(); ack.Minor != 6 || !slices.Equal(ack.Capabilities, cli) {
		t.Fatalf("CLI handshake: %+v", ack)
	}
	tui := []string{
		localipc.HumanInteractions, localipc.LatestRoot, localipc.ListRoots, localipc.RootHistory,
		localipc.RootView, "tree", localipc.TurnHandoff, localipc.TurnSelection,
	}
	if ack := versionedPeer(t, l, 7, tui...).Negotiated(); !slices.Equal(ack.Capabilities, tui) {
		t.Fatalf("unrequested capability: %+v", ack)
	}

	c, conn, err := StartEphemeral(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: 1, Minor: 7,
		Capabilities: []string{"tree", localipc.ConfigCatalog, localipc.ConfigManage, localipc.DiagnosticsLogs}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if ack := peer.Negotiated(); ack.InstanceID != c.InstanceID() ||
		!slices.Equal(ack.Capabilities, []string{localipc.ConfigCatalog, localipc.DiagnosticsLogs, "tree"}) {
		t.Fatalf("ephemeral handshake: %+v", ack)
	}
}

func openDiagnosticsIPC(t *testing.T, dir string) (*Core, *localipc.Client, *localipc.Client) {
	t.Helper()
	l := newTestListener()
	c := startTestCore(t, dir, l, nil, memoryFactory)
	caps := []string{localipc.ConfigCatalog, localipc.ConfigManage, localipc.DiagnosticsLogs, "tree"}
	main := versionedPeer(t, l, 7, caps...)
	logs := versionedPeer(t, l, 7, localipc.DiagnosticsLogs)
	a, b := main.Negotiated(), logs.Negotiated()
	if a.InstanceID != c.InstanceID() || b.InstanceID != a.InstanceID || !slices.Equal(a.Capabilities, caps) ||
		!slices.Equal(b.Capabilities, []string{localipc.DiagnosticsLogs}) {
		t.Fatalf("main and diagnostic handshakes: %+v, %+v", a, b)
	}
	return c, main, logs
}

func TestDiagnosticsIPCHistoryAndLiveAcrossRestart(t *testing.T) {
	dir := configHome(t)
	const provider = "SENTINEL-provider"
	writeSelectionConfig(t, dir, `{"model":"SENTINEL-provider/m","provider":{"SENTINEL-provider":{
		"options":{"baseURL":"https://SENTINEL-endpoint.invalid","apiKey":"SENTINEL-key"}}}}`)
	synctest.Test(t, func(t *testing.T) {
		filter := localipc.LogsFilter{Component: "config", Level: diagnostics.Info}
		var owners []*Core
		var applied []diagnostics.Entry
		var after diagnostics.Sequence
		for generation := range 2 {
			c, main, logs := openDiagnosticsIPC(t, dir)
			if generation == 1 && c.InstanceID() == owners[0].InstanceID() {
				t.Fatal("restart reused the old generation")
			}
			get := func(id string) {
				t.Helper()
				p := localipc.ConfigGetParams{ProviderID: provider}
				v := resultWire[localipc.ConfigGetResult](t, callWire(t, main, id, localipc.ConfigGet, p), id).Config
				if v.State != "editable" || v.Provider == nil || v.Provider.ID != provider {
					t.Fatal("configuration lookup did not resolve the provider")
				}
				owners = append(owners, c)
			}
			head := func() diagnostics.Sequence {
				t.Helper()
				synctest.Wait()
				v, err := c.LogsLive(0)
				if err != nil || v.IngressDropped != 0 {
					t.Fatalf("diagnostic head: %+v, %v", v, err)
				}
				return v.Head
			}

			get("before")
			h := head()
			if err := logs.Send("sub", localipc.LogsSubscribe, localipc.LogsSubscribeParams{LogsFilter: filter}); err != nil {
				t.Fatal(err)
			}
			// The writer is blocked on the pipe with H fixed. Publish another
			// matching entry before allowing the client to read the receipt.
			if head() != h {
				t.Fatal("subscribe emitted diagnostics")
			}
			get("during")
			pending := head()
			sub := resultWire[localipc.LogsSubscribeResult](t, readWire(t, logs), "sub").LogsSubscription
			if sub.SubscriptionID != "sub" || sub.HeadSeq != h || pending <= h {
				t.Fatalf("subscription %+v, want head %d", sub, h)
			}
			if head() != pending {
				t.Fatal("subscription acknowledgement or push emitted diagnostics")
			}
			bad := localipc.ConfigCatalogParams{View: "saved", Cursor: "SENTINEL-cursor"}
			if f := callWire(t, main, "filtered", localipc.ConfigCatalog, bad); !matchesCommandError(f, "filtered", "config_conflict") {
				t.Fatalf("expected a filtered warning, got %v", f)
			}
			get("after")
			published := head()
			q := localipc.LogsQueryParams{LogsFilter: filter, HeadSeq: &sub.HeadSeq, AfterSeq: &after}
			if err := logs.Send("history", localipc.LogsQuery, q); err != nil {
				t.Fatal(err)
			}
			// The page and live frames can interleave. Apply history first.
			var history, live []diagnostics.Entry
			for range 3 {
				frame := readWire(t, logs)
				raw, err := localipc.EncodeFrame(frame)
				if err != nil || bytes.Contains(raw, []byte("SENTINEL")) {
					t.Fatalf("invalid or unredacted diagnostic frame: %v", err)
				}
				if event, ok := frame.(localipc.LogEntry); ok {
					if event.SubscriptionID != sub.SubscriptionID || event.Entry.Seq <= sub.HeadSeq {
						t.Fatalf("unexpected live event at %d", event.Entry.Seq)
					}
					live = append(live, event.Entry)
					continue
				}
				page := resultWire[localipc.LogsQueryResult](t, frame, "history").LogsPage
				if page.HeadSeq != sub.HeadSeq || page.HasMore || page.Gap != nil || page.IngressDropped != 0 {
					t.Fatalf("unexpected history page at %d", page.HeadSeq)
				}
				history = page.Entries
			}
			if len(history) != generation+1 || history[0].Seq <= after || len(live) != 2 {
				t.Fatalf("after %d through %d: history=%d live=%d", after, h, len(history), len(live))
			}
			applied = append(applied, history...)
			applied = append(applied, live...)
			after = applied[len(applied)-1].Seq
			synctest.Wait()
			unsub := localipc.LogsUnsubscribeParams{SubscriptionID: sub.SubscriptionID}
			resultWire[localipc.Empty](t, callWire(t, logs, "stop", localipc.LogsUnsubscribe, unsub), "stop")
			if head() != published {
				t.Fatal("query, delivery or unsubscribe emitted diagnostics")
			}
			if generation == 0 {
				get("offline") // Only the next generation can deliver this entry.
				synctest.Wait()
				resultWire[localipc.Empty](t, callWire(t, logs, "ping", "ping", localipc.Empty{}), "ping")
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}

		data, err := os.ReadFile(filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl"))
		if err != nil || bytes.Contains(data, []byte("SENTINEL")) {
			t.Fatalf("missing or unredacted diagnostics: %v", err)
		}
		var stored []diagnostics.Entry
		for line := range bytes.Lines(data) {
			e, err := diagnostics.DecodeLine(line)
			if err != nil {
				t.Fatal(err)
			}
			if e.Component == "config" && e.Level == diagnostics.Info {
				stored = append(stored, e)
			}
		}
		if len(applied) != len(owners) || !reflect.DeepEqual(applied, stored) {
			t.Fatalf("config reads=%d applied=%d stored=%d: history/live mismatch", len(owners), len(applied), len(stored))
		}
		for i, e := range applied {
			if e.Operation != diagnostics.ConfigGet || e.Result != diagnostics.OK ||
				e.InstanceID != owners[i].InstanceID() || e.ProviderID != owners[i].hashProvider(provider) {
				t.Fatalf("wrong operation or generation at sequence %d", e.Seq)
			}
		}
	})
}

func TestDiagnosticsIPCUnavailable(t *testing.T) {
	dir := configHome(t)
	owner, err := diagnostics.OpenLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(t.Context())
	c, main, logs := openDiagnosticsIPC(t, dir)
	for method, params := range map[string]any{
		localipc.LogsQuery: localipc.LogsQueryParams{}, localipc.LogsSubscribe: localipc.LogsSubscribeParams{},
	} {
		f := callWire(t, logs, method, method, params)
		want := localipc.Error{RequestID: method, Code: "diagnostics_unavailable"}
		if method == localipc.LogsSubscribe && f != want || method == localipc.LogsQuery && !matchesCommandError(f, method, want.Code) {
			t.Fatalf("unexpected diagnostic error for %s: %#v", method, f)
		}
	}
	resultWire[localipc.Empty](t, callWire(t, logs, "ping", "ping", localipc.Empty{}), "ping")
	v := resultWire[localipc.ConfigGetResult](t, callWire(t, main, "get", localipc.ConfigGet, localipc.ConfigGetParams{}), "get")
	if v.Config.State != "missing" {
		t.Fatalf("main connection lost configuration access: %s", v.Config.State)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
