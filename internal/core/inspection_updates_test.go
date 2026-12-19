package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type updateRoundTrip func(*http.Request) (*http.Response, error)

func (f updateRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func startUpdateCore(t *testing.T, dir string, exchange updateRoundTrip) *Core {
	t.Helper()
	var c *Core
	transport := updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if !c.configMu.TryLock() {
			t.Fatal("anonymous request held the configuration lock")
		}
		c.configMu.Unlock()
		if !c.mu.TryLock() {
			t.Fatal("anonymous request held the Core lock")
		}
		c.mu.Unlock()
		if r.Method != http.MethodGet || r.Body != nil || len(r.Header) != 1 || r.Header.Get("User-Agent") != "StarsCode/0" {
			t.Fatal("expected an anonymous GET")
		}
		return exchange(r)
	})
	c = startRegistryCore(t, dir, startOptions{log: memorySQLite(t), factory: memoryFactory, anonymousHTTP: transport})
	return c
}

func requireUpdateFrame(t *testing.T, value any) {
	t.Helper()
	want := localipc.Result{RequestID: "check", Value: value}
	raw, err := localipc.EncodeFrame(want)
	if err != nil || bytes.Contains(raw, []byte("private-marker")) {
		t.Fatalf("invalid or unsafe inspection frame: %v", err)
	}
	if got, err := localipc.ReadFrame(bytes.NewReader(raw)); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("inspection frame did not round trip: %v", err)
	}
}

func TestModelMetadataRefreshHost(t *testing.T) {
	full, err := os.ReadFile(filepath.Join("..", "modelcatalog", "data", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(full, &entries); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body []byte
		want localipc.ModelMetadataRefreshReport
		code localipc.CommandError
	}{
		{"publish", full, localipc.ModelMetadataRefreshReport{ModelCount: len(entries), Cache: "stored", EffectiveFor: "next_snapshot"}, ""},
		{"small", []byte(`{"m":{"id":"m","limit":{"context":1}}}`), localipc.ModelMetadataRefreshReport{ModelCount: 1, Cache: "unchanged", EffectiveFor: "none", Reason: "catalog_too_small"}, ""},
		{"invalid", []byte("private-marker"), localipc.ModelMetadataRefreshReport{}, "response_invalid"},
		{"disconnect", full, localipc.ModelMetadataRefreshReport{}, "cancelled"},
		{"shutdown", full, localipc.ModelMetadataRefreshReport{}, errClosing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := configHome(t)
			// A configuration read would fail on this leaf.
			if err := os.Mkdir(filepath.Join(dir, providerconfig.LocalFilename), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, modelcatalog.CacheDirName, modelcatalog.CacheFilename)
			if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			old := append([]byte(" "), full...)
			if err := os.WriteFile(path, old, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			calls := 0
			var c *Core
			c = startUpdateCore(t, dir, func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > 3*time.Second || r.URL.String() != modelcatalog.SourceURL {
					t.Fatal("unexpected metadata endpoint or deadline")
				}
				switch tc.code {
				case "cancelled":
					cancel(errors.New("private-marker"))
				case errClosing:
					go c.Close()
					<-r.Context().Done()
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(tc.body))}, nil
			})
			got, err := c.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{TimeoutMS: 3000})
			if tc.code != "" {
				if err != tc.code || got != (localipc.ModelMetadataRefreshResult{}) {
					t.Fatalf("expected only the fixed code %s", tc.code)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				requireUpdateFrame(t, got)
				report := got.ModelMetadataRefresh
				report.CheckedAt = ""
				if report != tc.want {
					t.Fatalf("refresh = %+v, want %+v", report, tc.want)
				}
			}
			want := old
			if tc.want.Cache == "stored" {
				want = full
			}
			if cached, err := os.ReadFile(path); err != nil || !bytes.Equal(cached, want) {
				t.Fatal("unexpected cache contents")
			}
			if calls != 1 || c.snapshot != nil || c.active != 0 || len(c.inspections) != 0 {
				t.Fatal("refresh repeated, loaded a snapshot or retained activity")
			}
		})
	}
}

const inspectionDecoy = "private-marker.exe"

func newInspectionDecoy(t *testing.T) (string, []byte) {
	t.Helper()
	// Executable lookup excludes system temp directories. Use a disposable
	// directory outside them and a copy of the test image as inert evidence.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	install, err := os.MkdirTemp(home, "starscode-check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(install); err != nil {
			t.Error(err)
		}
	})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(install, inspectionDecoy)
	if err := os.WriteFile(program, image, 0700); err != nil {
		t.Fatal(err)
	}
	return program, image
}

func TestOfficialModelsDiscoverRejectsUnverifiedBeforeLaunch(t *testing.T) {
	dir := configHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "test-login"))
	program, _ := newInspectionDecoy(t)
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"work/m","provider":{
		"work":{"driver":"claude","auth_mode":"local","executable":%q}}}`, program))
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	params := localipc.OfficialModelsDiscoverParams{
		Product: "claude", ProviderID: "work", ExpectedRevision: currentView(t, c).SavedRevision,
	}
	got, err := c.OfficialModelsDiscover(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(program + ".started"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unverified program started or receipt inaccessible: %v", err)
	}
	report := got.OfficialModelsDiscover
	if !report.Matches(params) || report.State != "unverified" || len(report.Programs) != 1 ||
		report.Programs[0].State != "unverified" || report.Programs[0].Source != "configured" || len(report.Models) != 0 {
		t.Fatalf("unexpected discovery state %q or programs %+v", report.State, report.Programs)
	}
	if f := report.Failure; f == nil || f.Source != "agentenv" || f.Code != "digest_mismatch" || f.Stage != "initialize" {
		t.Fatalf("wrong pre-launch failure: %+v", f)
	}
	requireUpdateFrame(t, got)
	requireInspectionDiagnostics(t, c, wantInspectionDiagnostic{diagnostics.OfficialModelsDiscover, diagnostics.Failed, "work", nil})
}

func TestOfficialModelsDiscoverKeepsExplicitInstallationFailure(t *testing.T) {
	c := startTestCore(t, configHome(t), newTestListener(), nil, memoryFactory)
	i := mustBeginInspection(t, c, t.Context(), "work", 0)
	defer i.end()
	instance, err := providerconfig.OfficialSetupInstance("codex")
	if err != nil {
		t.Fatal(err)
	}
	programs := []agentenv.OfficialProgram{
		{ID: strings.Repeat("a", 64), State: "unsafe", Failure: providerapi.NewFailure("executable_unsafe")},
		{ID: strings.Repeat("b", 64), State: "unverified", Failure: providerapi.OfficialFailure("agentenv", "version_mismatch")},
	}
	for _, tc := range []struct{ id, code, stage string }{
		{programs[1].ID, "version_mismatch", "initialize"},
		{strings.Repeat("c", 64), "installation_changed", "admission"},
	} {
		report := localipc.OfficialModelsDiscoverReport{Product: "codex", InstallationID: tc.id}
		i.discoverOfficialModels(instance, nil, programs, &report)
		f := report.Failure
		if report.State != "unverified" || report.InstallationID != tc.id || f == nil ||
			f.Source != "agentenv" || f.Code != tc.code || f.Stage != tc.stage {
			t.Errorf("selection %s: state %q, failure %+v, want %s", tc.id, report.State, f, tc.code)
		}
	}
}

func TestOfficialCLICheckSavedVersions(t *testing.T) {
	dir := configHome(t)
	t.Setenv("XDG_CONFIG_HOME", dir)
	program, image := newInspectionDecoy(t)
	writeCoreConfig(t, dir, "https://old.invalid")
	var status, calls int
	c := startUpdateCore(t, dir, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest" {
			t.Fatal("release source did not follow the saved driver")
		}
		body := "private-marker"
		if status == 200 {
			body = fmt.Sprintf(`{"name":"@anthropic-ai/claude-code","version":%q}`, claude.PinnedVersion)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	running, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	before := c.runtimeRevision
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"https://main.invalid","apiKey":"{file:private-marker}"}},
		"codex":{"driver":"claude","executable":%q}}}`, program))
	saved := currentView(t, c).SavedRevision
	manifest := filepath.Join(filepath.Dir(program), "package.json")
	var recorded []wantInspectionDiagnostic
	for _, tc := range []struct {
		name, version, compatibility string
		status                       int
		upstream, reason             string
		update                       *bool
		diagnostic                   diagnostics.Result
	}{
		{"default", claude.PinnedVersion, "verified", 0, "not_checked", "", nil, diagnostics.OK},
		{"limited", claude.PinnedVersion, "verified", 429, "unknown", "rate_limited", nil, "rate_limited"},
		{"older", "1.0.0", "unverified", 200, "available", "", new(true), diagnostics.Failed},
		{"newer", "99.0.0", "unverified", 200, "available", "", new(false), diagnostics.Failed},
		{"unknown", "private-marker", "unknown", 200, "available", "", nil, diagnostics.Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fmt.Sprintf(`{"name":"@anthropic-ai/claude-code","version":%q,"bin":{"claude":"private-marker.exe"}}`, tc.version)
			if err := os.WriteFile(manifest, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			status, calls = tc.status, 0
			got, err := c.OfficialCLICheck(t.Context(), localipc.OfficialCLICheckParams{
				ProviderID: "codex", ExpectedRevision: saved, CheckUpstream: status != 0,
			})
			if err != nil {
				t.Fatal(err)
			}
			requireUpdateFrame(t, got)
			r := got.OfficialCLICheck
			local := localipc.LocalCLI{State: "detected", Version: tc.version, SHA256: "not_applicable"}
			if tc.compatibility == "unverified" && (r.Failure == nil || r.Failure.Code != "version_mismatch" || r.Failure.Source != "agentenv") {
				t.Fatalf("missing version failure: %+v", r.Failure)
			}
			if tc.compatibility == "unknown" {
				local.State, local.Version = "unknown", ""
			}
			if r.ProviderID != "codex" || r.SavedRevision != saved || r.Product != "claude" ||
				r.VerifiedVersion != claude.PinnedVersion || r.Local != local || r.Compatibility != tc.compatibility {
				t.Fatalf("wrong local evidence: %+v", r)
			}
			version := ""
			if status == 200 {
				version = claude.PinnedVersion
			}
			if (calls == 0) != (status == 0) || calls > 1 || r.Upstream.State != tc.upstream || r.Upstream.Reason != tc.reason ||
				r.Upstream.Version != version || !reflect.DeepEqual(r.UpdateAvailable, tc.update) {
				t.Fatalf("wrong upstream evidence: %+v, calls %d", r, calls)
			}
			if got, err := os.ReadFile(manifest); err != nil || string(got) != data {
				t.Fatal("inspection changed installation metadata")
			}
			recorded = append(recorded, wantInspectionDiagnostic{diagnostics.OfficialCLICheck, tc.diagnostic, "codex", nil})
		})
	}
	if saved == before || currentView(t, c).SavedRevision != saved || c.snapshot != running || c.runtimeRevision != before {
		t.Fatal("inspection changed the saved inputs or runtime snapshot")
	}
	requireOnlyDiagnosticStorage(t, dir)
	if got, err := os.ReadFile(program); err != nil || !bytes.Equal(got, image) {
		t.Fatal("inspection changed the program")
	}
	requireInspectionDiagnostics(t, c, recorded...)
}

func TestOfficialCLICheckUnsupportedAndErrors(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"https://main.invalid","apiKey":"{file:private-marker}"}},
		"http":{"options":{"baseURL":"https://other.invalid","apiKey":"private-marker"}},
		"unnamed":{"driver":"acp","executable":%q}}}`, filepath.Join(dir, "private-marker.exe")))
	c := startUpdateCore(t, dir, func(*http.Request) (*http.Response, error) {
		t.Fatal("unsupported or rejected target queried a release source")
		return nil, nil
	})
	revision := currentView(t, c).SavedRevision
	for _, id := range []string{"http", "unnamed"} {
		got, err := c.OfficialCLICheck(t.Context(), localipc.OfficialCLICheckParams{ProviderID: id, CheckUpstream: true})
		if err != nil {
			t.Fatal(err)
		}
		requireUpdateFrame(t, got)
		r := got.OfficialCLICheck
		if r.ProviderID != id || r.SavedRevision != revision || r.Product != "" || r.VerifiedVersion != "" ||
			r.Compatibility != "unknown" || r.Local.State != "unsupported" || r.Upstream.State != "unsupported" {
			t.Fatalf("unsupported instance claimed a product: %+v", r)
		}
	}
	reject := func(id, expected string, code localipc.CommandError) {
		t.Helper()
		got, err := c.OfficialCLICheck(t.Context(), localipc.OfficialCLICheckParams{ProviderID: id, ExpectedRevision: expected, CheckUpstream: true})
		if !errors.Is(err, code) || got != (localipc.OfficialCLICheckResult{}) {
			t.Fatalf("expected only the fixed code %s", code)
		}
	}
	reject("absent", "stale", "config_conflict")
	reject("absent", revision, "unknown_provider")
	reject("main", revision, "credential_unavailable")
	writeSelectionConfig(t, dir, `{"private-marker":`)
	reject("main", "", "config_invalid")
	if c.snapshot != nil || c.runtimeRevision != "" || c.active != 0 || len(c.inspections) != 0 {
		t.Fatal("inspection loaded a snapshot or retained activity")
	}
}
