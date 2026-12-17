package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func checkProviderHostReceipt(t *testing.T, value any, source localipc.InspectionSource, id, revision string) {
	t.Helper()
	if source.ProviderID != id || source.SavedRevision != revision {
		t.Fatal("receipt did not identify the selected saved instance")
	}
	// EncodeFrame also decodes the payload, including UTC timestamps and nullable fields.
	wire, err := localipc.EncodeFrame(localipc.Result{RequestID: "check", Value: value})
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"synthetic-", "private-", "127.0.0.1"} {
		if bytes.Contains(wire, []byte(marker)) {
			t.Fatal("private input or remote diagnostic in inspection receipt")
		}
	}
}

func checkProviderHostObservation(t *testing.T, got localipc.ProbeObservation, state, reason string, checked bool) {
	t.Helper()
	if got.State != state || got.Reason != reason || (got.CheckedAt != nil) != checked {
		t.Fatalf("expected state=%s reason=%s checked=%t", state, reason, checked)
	}
}

func TestProviderHostLocalAndRejectedInputs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("local or rejected check sent an HTTP request")
	}))
	defer server.Close()
	dir := configHome(t)
	t.Setenv("STARSCODE_TEST_PROVIDER_REF", "{file:private-token}")
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"missing/m","provider":{
		"missing":{"options":{"baseURL":"%[1]s","apiKey":"{file:private-missing}"}},
		"nested":{"options":{"baseURL":"%[1]s","apiKey":"{env:STARSCODE_TEST_PROVIDER_REF}"}},
		"invalid":{"options":{"baseURL":"%[1]s?token=synthetic-query"}},
		"header":{"options":{"baseURL":"%[1]s","headers":{"X-Forwarded-Host":"private-host"}}},
		"local":{"options":{"baseURL":"%[1]s"}}
	}}`, server.URL))
	c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	revision := currentView(t, c).SavedRevision
	for _, tc := range []struct{ id, scope, state, reason string }{
		{"local", "", "ok", ""},
		{"missing", "remote", "failed", "credential_unavailable"},
		{"nested", "remote", "failed", "credential_unavailable"},
		{"invalid", "remote", "failed", "config_invalid"},
		{"header", "local", "failed", "config_invalid"},
	} {
		probe, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: tc.id, Scope: tc.scope})
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		r := probe.ProviderProbe
		checkProviderHostReceipt(t, probe, r.InspectionSource, tc.id, revision)
		checkProviderHostObservation(t, r.Config, tc.state, tc.reason, true)
		checkProviderHostObservation(t, r.Executable, "unsupported", "", false)
		checkProviderHostObservation(t, r.Network, "unknown", "", false)
		checkProviderHostObservation(t, r.Auth, "unknown", "", false)
		if tc.reason != "" {
			_, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: tc.id})
			if !errors.Is(err, localipc.CommandError(tc.reason)) {
				t.Fatalf("%s: expected only %s", tc.id, tc.reason)
			}
		}
	}
	for _, tc := range []struct{ id, revision, code string }{
		{"absent", revision, "unknown_provider"}, {"local", "stale", "config_conflict"},
	} {
		_, probeErr := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: tc.id, ExpectedRevision: tc.revision, Scope: "remote"})
		_, discoverErr := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: tc.id, ExpectedRevision: tc.revision})
		if probeErr != localipc.CommandError(tc.code) || discoverErr != probeErr {
			t.Fatalf("expected only %s from both operations", tc.code)
		}
	}
	// A rejected input file has no revision to attach to a failed observation.
	if err := os.WriteFile(filepath.Join(dir, providerconfig.Filename), make([]byte, (1<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "local"}); !errors.Is(err, localipc.CommandError("config_invalid")) {
		t.Fatal("expected a fixed error for an oversized configuration")
	}
	if c.snapshot != nil || c.runtimeRevision != "" {
		t.Fatal("inspection pinned a runtime snapshot")
	}
}

func TestProviderHostRemoteEvidence(t *testing.T) {
	for _, tc := range []struct {
		status                int
		network, auth, reason string
	}{
		{200, "ok", "unknown", ""},
		{302, "ok", "unknown", "redirect_blocked"},
		{401, "ok", "failed", "auth_required"},
		{403, "ok", "unknown", "forbidden"},
		{404, "ok", "unknown", "unsupported"},
		{407, "failed", "unknown", "remote_unavailable"},
		{429, "ok", "unknown", "rate_limited"},
		{503, "ok", "unknown", "remote_unavailable"},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			key, authorization := "", ""
			if tc.status != 200 {
				key = "synthetic-error-key"
				authorization = "Bearer " + key
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.RequestURI != "/v1/models" || r.Header.Get("Authorization") != authorization {
					t.Error("unexpected list request or credential")
				}
				w.WriteHeader(tc.status)
				if tc.status == 200 {
					fmt.Fprint(w, `{"data":[]}`)
				} else {
					fmt.Fprintf(w, `{"error":{"message":%q}}`, r.Header.Get("Authorization"))
				}
			}))
			defer server.Close()
			dir := configHome(t)
			writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"test/m","provider":{"test":{"options":{"baseURL":%q,"apiKey":%q}}}}`, server.URL, key))
			c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
			revision := currentView(t, c).SavedRevision
			probe, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "test", Scope: "remote"})
			if err != nil {
				t.Fatal(err)
			}
			r := probe.ProviderProbe
			checkProviderHostReceipt(t, probe, r.InspectionSource, "test", revision)
			checkProviderHostObservation(t, r.Config, "ok", "", true)
			checkProviderHostObservation(t, r.Executable, "unsupported", "", false)
			networkReason, authReason := "", tc.reason
			if tc.network == "failed" {
				networkReason, authReason = tc.reason, ""
			}
			checkProviderHostObservation(t, r.Network, tc.network, networkReason, true)
			checkProviderHostObservation(t, r.Auth, tc.auth, authReason, tc.network == "ok")
			result, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: "test"})
			d := result.ProviderModelsDiscover
			if tc.reason != "" && tc.reason != "unsupported" {
				if !errors.Is(err, localipc.CommandError(tc.reason)) || d.State != "" || d.IDs != nil {
					t.Fatalf("expected only %s", tc.reason)
				}
				return
			}
			want := "complete"
			if tc.reason == "unsupported" {
				want = "unsupported"
			}
			if err != nil || d.State != want || d.IDs == nil || len(d.IDs) != 0 {
				t.Fatalf("expected %s with an empty list", want)
			}
			checkProviderHostReceipt(t, result, d.InspectionSource, "test", revision)
		})
	}
}

func TestProviderHostSavedInstanceIsolation(t *testing.T) {
	dir := configHome(t)
	c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	var first, second atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !c.configMu.TryLock() {
			t.Error("HTTP request held the configuration lock")
		} else {
			c.configMu.Unlock()
		}
		var key string
		switch r.RequestURI {
		case "/test/v1/models":
			first.Add(1)
			key = "synthetic-first"
		case "/other/v1/models":
			second.Add(1)
			key = "synthetic-second"
		default:
			t.Error("unexpected list target")
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("wrong method or saved credential")
		}
		fmt.Fprintf(w, `{"data":[{"id":"vendor/%s"},{"id":"Vendor/Model"}],"has_more":%t}`, key, r.RequestURI == "/test/v1/models")
	}))
	defer server.Close()
	writeCoreConfig(t, dir, server.URL+"/old")
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	running := c.runtimeRevision
	t.Setenv("STARSCODE_TEST_PROVIDER_A", "")
	t.Setenv("STARSCODE_TEST_PROVIDER_B", "")
	const env = "STARSCODE_TEST_PROVIDER_A=synthetic-first\nSTARSCODE_TEST_PROVIDER_B=synthetic-second\n"
	if err := os.WriteFile(filepath.Join(dir, providerconfig.EnvFilename), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"%[1]s","apiKey":"{file:private-missing}"}},
		"test":{"options":{"baseURL":"%[1]s/test","apiKey":"{env:STARSCODE_TEST_PROVIDER_A}","completionPath":"/unused"}},
		"other":{"options":{"baseURL":"%[1]s/other","apiKey":"{env:STARSCODE_TEST_PROVIDER_B}"}}
	}}`, server.URL)
	writeSelectionConfig(t, dir, config)
	saved := currentView(t, c).SavedRevision
	for id, state := range map[string]string{"test": "truncated", "other": "complete"} {
		probe, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: id, Scope: "remote", ExpectedRevision: saved})
		if err != nil {
			t.Fatal(err)
		}
		checkProviderHostReceipt(t, probe, probe.ProviderProbe.InspectionSource, id, saved)
		checkProviderHostObservation(t, probe.ProviderProbe.Auth, "unknown", "", true)
		result, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: id, ExpectedRevision: saved})
		d := result.ProviderModelsDiscover
		if err != nil || d.State != state || !slices.Equal(d.IDs, []string{"Vendor/Model"}) {
			t.Fatal("wrong discovery state or unfiltered credential echo")
		}
		checkProviderHostReceipt(t, result, d.InspectionSource, id, saved)
	}
	if first.Load() != 2 || second.Load() != 2 {
		t.Fatal("expected one probe and one discovery per instance")
	}
	if saved == running || c.snapshot != snapshot || c.runtimeRevision != running || snapshot.Main != "test/model" {
		t.Fatal("inspection changed the runtime configuration")
	}
	for name, want := range map[string]string{providerconfig.Filename: config, providerconfig.EnvFilename: env} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Fatalf("inspection changed %s", name)
		}
	}
}

func TestProviderHostOfficial(t *testing.T) {
	dir := configHome(t)
	t.Setenv("XDG_CONFIG_HOME", dir)
	// An explicit path in the excluded auth subtree never searches installed programs.
	program := filepath.Join(dir, "platform", "v2", "auth", "private-program.exe")
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"work/m","provider":{
		"work":{"driver":"codex","executable":%[1]q},
		"plain":{"driver":"acp","executable":%[1]q}
	}}`, program))
	c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	revision := currentView(t, c).SavedRevision
	for _, tc := range []struct{ id, scope, state, reason string }{
		{"work", "remote", "failed", "executable_unsafe"},
		{"plain", "local", "unsupported", "unsupported_profile"},
	} {
		probe, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: tc.id, Scope: tc.scope})
		if err != nil {
			t.Fatal(err)
		}
		r := probe.ProviderProbe
		checkProviderHostReceipt(t, probe, r.InspectionSource, tc.id, revision)
		checkProviderHostObservation(t, r.Config, "ok", "", true)
		checkProviderHostObservation(t, r.Executable, tc.state, tc.reason, tc.state != "unsupported")
		checkProviderHostObservation(t, r.Network, "unsupported", "", false)
		checkProviderHostObservation(t, r.Auth, "unsupported", "", false)
		result, err := c.ProviderModelsDiscover(t.Context(), localipc.ProviderModelsDiscoverParams{ProviderID: tc.id})
		d := result.ProviderModelsDiscover
		if err != nil || d.State != "unsupported" || d.IDs == nil || len(d.IDs) != 0 {
			t.Fatal("official instance must not advertise model discovery")
		}
		checkProviderHostReceipt(t, result, d.InspectionSource, tc.id, revision)
	}
	requireOnlyDiagnosticStorage(t, dir)
}

func TestProviderHostCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel(errors.New("private-disconnect"))
		<-r.Context().Done()
	}))
	defer server.Close()
	dir := configHome(t)
	writeCoreConfig(t, dir, server.URL)
	c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	_, err := c.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: "test"})
	if err != localipc.CommandError("cancelled") {
		t.Fatal("expected a fixed cancellation error")
	}
	if _, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "test"}); err != nil {
		t.Fatal("cancellation retained the provider slot")
	}
}
