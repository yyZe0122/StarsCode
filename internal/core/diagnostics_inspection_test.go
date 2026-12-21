package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type wantInspectionDiagnostic struct {
	op       diagnostics.Operation
	result   diagnostics.Result
	provider string
	count    *int64
}

func requireInspectionDiagnostics(t *testing.T, c *Core, want ...wantInspectionDiagnostic) {
	t.Helper()
	if err := c.Close(); err != nil || c.diag == nil {
		t.Fatalf("inspection diagnostics did not drain: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(c.configDir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENSITIVE")) || bytes.Contains(data, []byte("://")) {
		t.Fatalf("missing or unredacted inspection diagnostics: %v", err)
	}
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		live, err := c.diag.ReadLive(e.Seq)
		if err != nil || live.IngressDropped != 0 || !reflect.DeepEqual(e, live.Entry) {
			t.Fatalf("live and stored diagnostics differ at %d: %v", e.Seq, err)
		}
		if e.Component != "inspection" && e.Operation != diagnostics.ModelMetadataRefresh {
			continue
		}
		if len(want) == 0 {
			t.Fatalf("extra diagnostic for %s", e.Operation)
		}
		w := want[0]
		want = want[1:]
		component := "inspection"
		if w.op == diagnostics.ModelMetadataRefresh {
			component = "modelcatalog"
		}
		if e.Failure != nil && (!e.Failure.Valid() || e.Result == diagnostics.OK || e.Result == diagnostics.Cancelled) {
			t.Fatalf("unexpected inspection failure: %+v", e.Failure)
		}
		fields := diagnostics.Fields{InstanceID: c.InstanceID(), Failure: e.Failure, ProviderID: c.hashProvider(w.provider), Attrs: diagnostics.Attrs{Count: w.count}}
		if e.Component != component || e.Operation != w.op || e.Result != w.result || !reflect.DeepEqual(e.Fields, fields) {
			t.Fatalf("entry %d: got %s/%s/%s, want %s/%s/%s with confirmed IDs and count", e.Seq, e.Component, e.Operation, e.Result, component, w.op, w.result)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %d diagnostics, starting with %s", len(want), want[0].op)
	}
}

func TestInspectionDiagnosticsProviders(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SENSITIVE-path/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"vendor/SENSITIVE-model"},{"id":"SENSITIVE-key"}],"has_more":true}`)
			return
		case "/auth/v1/models":
			w.WriteHeader(http.StatusUnauthorized)
		case "/proxy/v1/models":
			w.WriteHeader(http.StatusProxyAuthRequired)
		case "/limited/v1/models":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/cancel/v1/models":
			cancel(errors.New("SENSITIVE-disconnect"))
			return
		default:
			t.Error("unexpected list request")
		}
		fmt.Fprint(w, "SENSITIVE-response")
	}))
	defer server.Close()
	dir := configHome(t)
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"SENSITIVE-name/m","provider":{
		"SENSITIVE-name":{"options":{"baseURL":"%[1]s/SENSITIVE-path","apiKey":"SENSITIVE-key","headers":{"X-Demo":"SENSITIVE-header"}}},
		"credential":{"options":{"baseURL":"%[1]s","apiKey":"{file:SENSITIVE-missing}"}},
		"auth":{"options":{"baseURL":"%[1]s/auth"}},
		"proxy":{"options":{"baseURL":"%[1]s/proxy"}},
		"limited":{"options":{"baseURL":"%[1]s/limited"}},
		"cancel":{"options":{"baseURL":"%[1]s/cancel"}}
	}}`, server.URL))
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	probe := func(id, scope string) localipc.ProviderProbeReport {
		t.Helper()
		got, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: id, Scope: scope})
		if err != nil || got.ProviderProbe.ProviderID != id || got.ProviderProbe.SavedRevision == "" {
			t.Fatalf("missing probe receipt: %v", err)
		}
		return got.ProviderProbe
	}
	const id = "SENSITIVE-name"
	checkProviderHostObservation(t, probe(id, "local").Network, "unknown", "", false)
	checkProviderHostObservation(t, probe(id, "remote").Auth, "unknown", "", true)
	checkProviderHostObservation(t, probe("credential", "remote").Config, "failed", "credential_unavailable", true)
	checkProviderHostObservation(t, probe("auth", "remote").Auth, "failed", "auth_required", true)
	checkProviderHostObservation(t, probe("proxy", "remote").Network, "failed", "remote_unavailable", true)
	checkProviderHostObservation(t, probe("limited", "remote").Auth, "unknown", "rate_limited", true)
	got, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: id})
	if err != nil || got.ProviderModelsDiscover.State != "truncated" || !slices.Equal(got.ProviderModelsDiscover.IDs, []string{"vendor/SENSITIVE-model"}) {
		t.Fatal("unexpected discovery receipt")
	}
	_, err = c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: "auth"})
	requireCode(t, err, "auth_required")
	_, err = c.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: "cancel"})
	requireCode(t, err, "cancelled")
	_, err = c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "SENSITIVE-unknown"})
	requireCode(t, err, "unknown_provider")
	_, err = c.OfficialCLICheck(t.Context(), localipc.OfficialCLICheckParams{ProviderID: id, ExpectedRevision: "SENSITIVE-stale"})
	requireCode(t, err, "config_conflict")
	writeSelectionConfig(t, dir, `{"SENSITIVE-broken":`)
	checkProviderHostObservation(t, probe(id, "local").Config, "failed", "config_invalid", true)
	requireInspectionDiagnostics(t, c,
		wantInspectionDiagnostic{diagnostics.ProviderProbe, diagnostics.OK, id, nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, diagnostics.OK, id, nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "credential_unavailable", "credential", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "auth_required", "auth", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "remote_unavailable", "proxy", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "rate_limited", "limited", nil},
		wantInspectionDiagnostic{diagnostics.ProviderModelsDiscover, diagnostics.OK, id, new(int64(1))},
		wantInspectionDiagnostic{diagnostics.ProviderModelsDiscover, "auth_required", "auth", nil},
		wantInspectionDiagnostic{diagnostics.ProviderModelsDiscover, diagnostics.Cancelled, "cancel", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, diagnostics.UnknownProvider, "", nil},
		wantInspectionDiagnostic{diagnostics.OfficialCLICheck, "config_conflict", "", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "config_invalid", "", nil},
	)
}

func TestInspectionDiagnosticsOfficial(t *testing.T) {
	dir := configHome(t)
	t.Setenv("XDG_CONFIG_HOME", dir)
	program := filepath.Join(dir, "platform", "v2", "auth", "SENSITIVE-program.exe")
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"work/m","provider":{"work":{"driver":"codex","executable":%q}}}`, program))
	calls := 0
	c := startUpdateCore(t, dir, func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			const release = `{"tag_name":"rust-v1.2.3+SENSITIVE-version","draft":false,"prerelease":false}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(release))}, nil
		}
		return nil, errors.New("SENSITIVE-transport")
	})
	p, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "work"})
	if err != nil {
		t.Fatal(err)
	}
	checkProviderHostObservation(t, p.ProviderProbe.Executable, "failed", "executable_unsafe", true)
	d, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: "work"})
	if err != nil || d.ProviderModelsDiscover.State != "unsupported" || len(d.ProviderModelsDiscover.IDs) != 0 {
		t.Fatal("unexpected official discovery receipt")
	}
	for _, tc := range []struct{ state, version, reason string }{
		{"not_checked", "", ""}, {"available", "1.2.3+SENSITIVE-version", ""}, {"unknown", "", "remote_unavailable"},
	} {
		r, err := c.OfficialCLICheck(t.Context(), localipc.OfficialCLICheckParams{ProviderID: "work", CheckUpstream: tc.state != "not_checked"})
		u := r.OfficialCLICheck.Upstream
		if err != nil || r.OfficialCLICheck.Local.State != "unsafe" || u.State != tc.state || u.Version != tc.version || u.Reason != tc.reason {
			t.Fatal("unexpected official check receipt")
		}
	}
	requireInspectionDiagnostics(t, c,
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "executable_unsafe", "work", nil},
		wantInspectionDiagnostic{diagnostics.ProviderModelsDiscover, "unsupported", "work", new(int64(0))},
		wantInspectionDiagnostic{diagnostics.OfficialCLICheck, "executable_unsafe", "work", nil},
		wantInspectionDiagnostic{diagnostics.OfficialCLICheck, "executable_unsafe", "work", nil},
		wantInspectionDiagnostic{diagnostics.OfficialCLICheck, "remote_unavailable", "work", nil},
	)
}

func TestInspectionDiagnosticsRefresh(t *testing.T) {
	full, err := os.ReadFile(filepath.Join("..", "modelcatalog", "data", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(full, &entries); err != nil {
		t.Fatal(err)
	}
	small := []byte(`{"m":{"id":"SENSITIVE-model","limit":{"context":1}}}`)
	for _, tc := range []struct {
		result diagnostics.Result
		body   []byte
		want   localipc.ModelMetadataRefreshReport
	}{
		{diagnostics.OK, full, localipc.ModelMetadataRefreshReport{ModelCount: len(entries), Cache: "stored", EffectiveFor: "next_snapshot"}},
		{diagnostics.CatalogTooSmall, small, localipc.ModelMetadataRefreshReport{ModelCount: 1, Cache: "unchanged", EffectiveFor: "none", Reason: "catalog_too_small"}},
		{diagnostics.CacheWriteFailed, full, localipc.ModelMetadataRefreshReport{ModelCount: len(entries), Cache: "unchanged", EffectiveFor: "none", Reason: "cache_write_failed"}},
	} {
		t.Run(string(tc.result), func(t *testing.T) {
			dir := configHome(t)
			cache := filepath.Join(dir, modelcatalog.CacheDirName)
			if tc.result == diagnostics.CacheWriteFailed {
				if err := os.WriteFile(cache, []byte("SENSITIVE-blocked"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c := startUpdateCore(t, dir, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(tc.body))}, nil
			})
			got, err := c.ModelMetadataRefresh(t.Context(), localipc.ModelMetadataRefreshParams{})
			if err != nil {
				t.Fatal(err)
			}
			requireUpdateFrame(t, got)
			got.ModelMetadataRefresh.CheckedAt = ""
			if got.ModelMetadataRefresh != tc.want {
				t.Fatalf("refresh report = %+v, want %+v", got.ModelMetadataRefresh, tc.want)
			}
			if tc.result == diagnostics.OK {
				if saved, err := os.ReadFile(filepath.Join(cache, modelcatalog.CacheFilename)); err != nil || !bytes.Equal(saved, full) {
					t.Fatal("refresh did not publish the catalog")
				}
			}
			requireInspectionDiagnostics(t, c, wantInspectionDiagnostic{diagnostics.ModelMetadataRefresh, tc.result, "", new(int64(tc.want.ModelCount))})
		})
	}
}

func TestInspectionDiagnosticsACP(t *testing.T) {
	c, _, logs := openDiagnosticsIPC(t, configHome(t))
	sub := localipc.LogsSubscribeParams{LogsFilter: localipc.LogsFilter{Component: "inspection"}}
	resultWire[localipc.LogsSubscribeResult](t, callWire(t, logs, "sub", localipc.LogsSubscribe, sub), "sub")
	exit := providerapi.OfficialFailure("acp", "process_exit")
	exit.ExitCode = new(int32(17))
	exitErr := providerapi.WithFailure(errors.New("private exit"), exit)
	fallback := providerapi.NewFailure("command_failed")
	for _, tc := range []struct {
		reason string
		wire   *providerapi.Failure
		err    error
		want   diagnostics.Result
		detail *providerapi.Failure
	}{
		{"deadline_exceeded", fallback, context.DeadlineExceeded, diagnostics.DeadlineExceeded, nil},
		{"deadline_exceeded", fallback, errors.Join(context.DeadlineExceeded, exitErr), diagnostics.DeadlineExceeded, exit},
		{"process_exit", exit, exitErr, diagnostics.Failed, exit},
	} {
		report := localipc.ACPInspectReport{ProviderID: "work", ExpectedRevision: strings.Repeat("a", 64),
			State: "failed", Reason: tc.reason, Failure: tc.wire, Options: []localipc.ACPSelectOption{}}
		d := inspectionDiagnostic{provider: c.hashProvider(report.ProviderID)}
		d.result, d.failure = acpDiagnostic(report, tc.err)
		c.finishInspection(t.Context(), nil, diagnostics.ProviderProbe, d, nil)
		push, ok := readWire(t, logs).(localipc.LogEntry)
		if !ok || push.Entry.Result != tc.want || push.Entry.Operation != diagnostics.ProviderProbe ||
			!reflect.DeepEqual(push.Entry.Failure, tc.detail) || !report.Valid() || report.Failure != tc.wire {
			t.Fatalf("wrong ACP diagnostic for %s: %+v", tc.reason, push)
		}
	}
}

func TestInspectionDiagnosticsInterruption(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	var c *Core
	var shutdown bool
	c = startUpdateCore(t, configHome(t), func(r *http.Request) (*http.Response, error) {
		if shutdown {
			go c.Close()
		} else {
			cancel(errors.New("SENSITIVE-disconnect"))
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	const id = "SENSITIVE-unconfirmed"
	slot := mustBeginInspection(t, c, t.Context(), id, 0)
	_, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: id})
	slot.end()
	requireCode(t, err, "inspection_busy")
	// A host error outside the diagnostic vocabulary must keep its wire code.
	_, err = c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: id, TimeoutMS: -1})
	requireCode(t, err, "protocol_error")
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	_, err = c.ProviderModelsDiscover(expired, localipc.ProviderModelsDiscoverParams{ProviderID: id})
	requireCode(t, err, "deadline_exceeded")
	_, err = c.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
	requireCode(t, err, "cancelled")
	_, err = c.OfficialCLICheck(ctx, localipc.OfficialCLICheckParams{ProviderID: id})
	requireCode(t, err, "cancelled")
	shutdown = true
	_, err = c.ModelMetadataRefresh(t.Context(), localipc.ModelMetadataRefreshParams{})
	requireCode(t, err, errClosing)
	requireInspectionDiagnostics(t, c,
		wantInspectionDiagnostic{diagnostics.ProviderProbe, "inspection_busy", "", nil},
		wantInspectionDiagnostic{diagnostics.ProviderProbe, diagnostics.Failed, "", nil},
		wantInspectionDiagnostic{diagnostics.ProviderModelsDiscover, diagnostics.DeadlineExceeded, "", nil},
		wantInspectionDiagnostic{diagnostics.ModelMetadataRefresh, diagnostics.Cancelled, "", nil},
		wantInspectionDiagnostic{diagnostics.OfficialCLICheck, diagnostics.Cancelled, "", nil},
		wantInspectionDiagnostic{diagnostics.ModelMetadataRefresh, "core_closing", "", nil},
	)
}
