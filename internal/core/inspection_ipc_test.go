package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

var inspectionIPCCaps = []string{localipc.ModelMetadataRefresh, localipc.OfficialCLICheck, localipc.ProviderModelsDiscover, localipc.ProviderProbe}

func openInspectionIPC(t *testing.T, dir string, factory engineFactory, transport updateRoundTrip) (*Core, *coreclient.Client, coreclient.Redial) {
	t.Helper()
	listener := newTestListener()
	c, err := start(t.Context(), dir, startOptions{
		listen: listener.listen, log: memorySQLite(t), factory: factory, anonymousHTTP: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	dial := func(context.Context) (net.Conn, error) {
		server, peer := net.Pipe()
		listener.incoming <- server
		return peer, nil
	}
	conn, _ := dial(t.Context())
	client, err := coreclient.Open(t.Context(), conn, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupInspection},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if ack := client.Negotiated(); ack.InstanceID != c.InstanceID() || !slices.Equal(ack.Capabilities, []string{localipc.GroupCore, localipc.GroupInspection}) {
		t.Fatalf("unexpected inspection handshake: %+v", ack)
	}
	return c, client, dial
}

func TestInspectionIPCPersistent(t *testing.T) {
	dir := configHome(t)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var lists, downloads, releases atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lists.Add(1)
		if r.Method != http.MethodGet || r.RequestURI != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Error("unexpected provider request or credential")
		}
		fmt.Fprint(w, `{"data":[{"id":"Vendor/Model"},{"id":"echo/synthetic-key"}]}`)
	}))
	defer server.Close()
	// The selected executable is in a forbidden subtree. Never search PATH.
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"http/m","provider":{
		"http":{"options":{"baseURL":%q,"apiKey":"synthetic-key"}},
		"work":{"driver":"codex","executable":%q}
	}}`, server.URL, filepath.Join(dir, "platform", "v2", "auth", "private-program.exe")))
	catalog, err := os.ReadFile(filepath.Join("..", "modelcatalog", "data", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, client, _ := openInspectionIPC(t, dir, memoryFactory, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Body != nil || len(r.Header) != 1 || r.Header.Get("User-Agent") != "StarsCode/0" {
			t.Error("expected an anonymous GET")
		}
		var body []byte
		switch r.URL.String() {
		case modelcatalog.SourceURL:
			downloads.Add(1)
			body = catalog
		case "https://api.github.com/repos/openai/codex/releases/latest":
			releases.Add(1)
			body = []byte(`{"tag_name":"rust-v0.172.0","draft":false,"prerelease":false}`)
		default:
			return nil, fmt.Errorf("unexpected anonymous endpoint")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	ctx := t.Context()
	revision := currentView(t, c).SavedRevision
	probe, err := client.ProviderProbe(ctx, localipc.ProviderProbeParams{ProviderID: "http", ExpectedRevision: revision, Scope: "remote"})
	if err != nil || lists.Load() != 1 {
		t.Fatalf("remote probe: %v, requests %d", err, lists.Load())
	}
	p := probe.ProviderProbe
	checkProviderHostReceipt(t, probe, p.InspectionSource, "http", revision)
	checkProviderHostObservation(t, p.Config, "ok", "", true)
	checkProviderHostObservation(t, p.Executable, "unsupported", "", false)
	checkProviderHostObservation(t, p.Network, "ok", "", true)
	checkProviderHostObservation(t, p.Auth, "unknown", "", true)

	models, err := client.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: "http", ExpectedRevision: revision})
	d := models.ProviderModelsDiscover
	if err != nil || lists.Load() != 2 || d.State != "complete" || !slices.Equal(d.IDs, []string{"Vendor/Model"}) {
		t.Fatalf("unexpected discovery or credential echo: %v", err)
	}
	checkProviderHostReceipt(t, models, d.InspectionSource, "http", revision)

	refresh, err := client.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
	m := refresh.ModelMetadataRefresh
	if err != nil || downloads.Load() != 1 || m.Cache != "stored" || m.EffectiveFor != "next_snapshot" || m.ModelCount == 0 {
		t.Fatalf("metadata refresh: %+v, %v", m, err)
	}
	if cached, err := os.ReadFile(filepath.Join(dir, modelcatalog.CacheDirName, modelcatalog.CacheFilename)); err != nil || !bytes.Equal(cached, catalog) {
		t.Fatal("refresh did not publish the downloaded catalog")
	}

	check, err := client.OfficialCLICheck(ctx, localipc.OfficialCLICheckParams{ProviderID: "work", ExpectedRevision: revision, CheckUpstream: true})
	r := check.OfficialCLICheck
	if err != nil || releases.Load() != 1 || r.Product != "codex" || r.Local.State != "unsafe" ||
		r.VerifiedVersion != "0.171.0" || r.Compatibility != "unknown" || r.UpdateAvailable != nil ||
		r.Upstream.State != "available" || r.Upstream.Version != "0.172.0" {
		t.Fatalf("unexpected CLI evidence: %v", err)
	}
	checkProviderHostReceipt(t, check, r.InspectionSource, "work", revision)
	if view := currentView(t, c); view.SavedRevision != revision || view.RuntimeRevision != nil {
		t.Fatal("inspection changed saved configuration or pinned a snapshot")
	}
	requireOnlyDiagnosticStorage(t, dir)
}

func TestInspectionIPCEphemeral(t *testing.T) {
	dir := t.TempDir()
	c, conn, err := StartEphemeral(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupInspection}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if got := peer.Negotiated().Capabilities; peer.Negotiated().Mode != localipc.ModeEphemeral || !slices.Equal(got, []string{localipc.GroupCore, localipc.GroupInspection}) {
		t.Fatalf("ephemeral capabilities: %v", got)
	}
	for _, method := range inspectionIPCCaps {
		// Bypass the client's capability and parameter checks. A host call
		// would first require decoding the invalid null parameter object.
		body := fmt.Appendf(nil, `{"kind":"request","instance_id":%q,"request_id":%q,"method":%q,"params":null}`, c.InstanceID(), method, method)
		header := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
		if _, err := conn.Write(append(header, body...)); err != nil {
			t.Fatal(err)
		}
		if got := readWire(t, peer); got != (localipc.Error{RequestID: method, Code: "unsupported_command"}) {
			t.Fatalf("%s bypassed the capability gate: %v", method, got)
		}
	}
	resultWire[localipc.Empty](t, callWire(t, peer, "ping", "ping", localipc.Empty{}), "ping")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || c.snapshot != nil || c.inspections != nil {
		t.Fatal("ephemeral inspection acquired a slot, loaded configuration or wrote files")
	}
}

func TestInspectionIPCDisconnect(t *testing.T) {
	dir, workspace := configHome(t), t.TempDir()
	writeCoreConfig(t, dir, "http://127.0.0.1")
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		calls := make(chan driverCall, 1)
		var blocked context.Context
		_, main, dial := openInspectionIPC(t, dir, registryTestEngine(calls), func(r *http.Request) (*http.Response, error) {
			if blocked == nil {
				blocked = r.Context()
				<-blocked.Done()
				return nil, blocked.Err()
			}
			body := bytes.NewBufferString(`{"m":{"id":"m","limit":{"context":1}}}`)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
		})
		run, _, err := main.StartTurn(ctx, localipc.StartTurnParams{Workspace: workspace, Input: "keep running"})
		if err != nil {
			t.Fatal(err)
		}
		call := <-calls
		defer close(call.finish)
		short, err := main.OpenInspection(ctx, dial)
		if err != nil {
			t.Fatal(err)
		}
		defer short.Close()
		done := make(chan error, 1)
		go func() {
			_, err := short.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
			done <- err
		}()
		synctest.Wait()
		if blocked == nil || blocked.Err() != nil {
			t.Fatal("dedicated connection did not start a blocking refresh")
		}
		_, err = main.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
		if problem, ok := err.(localipc.Error); !ok || problem.Code != "inspection_busy" {
			t.Fatalf("concurrent refresh: %v", err)
		}
		if err := short.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if problem, ok := (<-done).(localipc.Error); !ok || problem.Code != "run_unresolved" || blocked.Err() != context.Canceled || call.ctx.Err() != nil {
			t.Fatal("disconnect did not cancel only the dedicated refresh")
		}
		next, err := main.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
		if err != nil || next.ModelMetadataRefresh.Reason != "catalog_too_small" {
			t.Fatalf("refresh was not admitted after disconnect: %v", err)
		}
		call.finish <- nil
		synctest.Wait()
		if status, _, err := main.Status(ctx, localipc.RunParams(run)); err != nil || status.State != completed {
			t.Fatalf("turn on main connection: %+v, %v", status, err)
		}
	})
}
