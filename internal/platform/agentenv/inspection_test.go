package agentenv

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestOfficialEffortInstallationLimit(t *testing.T) {
	var candidates []installation
	for n := range 32 {
		candidates = append(candidates, installation{path: fmt.Sprintf("program-%d", n), source: "path", state: "unsafe"})
	}
	candidates = append(candidates, candidates[0])
	if items, err := catalogPrograms(t.Context(), "codex", candidates, nil); err != nil || len(items) != 32 {
		t.Fatal("duplicate consumed an installation slot")
	}
	candidates = append(candidates, installation{path: "extra", source: "path", state: "unsafe"})
	if items, err := catalogPrograms(t.Context(), "codex", candidates, nil); err != ErrInstallationLimit || items != nil {
		t.Fatal("truncated programs published")
	}
}

func TestInstallationCatalogKeepsEachVerificationFailure(t *testing.T) {
	candidates := []installation{
		{path: "unsigned", source: "path"},
		{path: "outdated", source: "configured"},
		{path: "unreadable", source: "npm"},
		{path: "unsafe", source: "path", state: "unsafe"},
	}
	programs, err := catalogPrograms(t.Context(), "codex", candidates, func(_ context.Context, product, path string) (string, error) {
		if product != "codex" {
			t.Fatalf("unexpected product %q", product)
		}
		switch path {
		case "unsigned":
			return "", errNativeMismatch
		case "outdated":
			return "", errNativeVersion
		case "unreadable":
			return "", errNativeUnknown
		default:
			t.Fatalf("unexpected verification of %q", path)
			return "", nil
		}
	})
	if err != nil || len(programs) != len(candidates) {
		t.Fatalf("catalog returned %d programs, %v", len(programs), err)
	}
	for n, code := range []string{"digest_mismatch", "version_mismatch", "verification_unknown", "executable_unsafe"} {
		p := programs[n]
		state := "unverified"
		if code == "executable_unsafe" {
			state = "unsafe"
		}
		if p.State != state || p.Version != "" || p.Executable != "" || p.Failure == nil ||
			!p.Failure.Valid() || p.Failure.Source != "agentenv" || p.Failure.Code != code {
			t.Errorf("%s: program %+v, failure %+v, want %s", candidates[n].path, p, p.Failure, code)
		}
		if raw, err := json.Marshal(p); err != nil || strings.Contains(string(raw), code) {
			t.Errorf("private candidate failure serialized: %s, %v", raw, err)
		}
	}
}

func checkInspection(t *testing.T, f fixture, inst providerconfig.OfficialInstance, workspaces []string, probe ExecutableProbe, local LocalCLI) LocalCLI {
	t.Helper()
	platform := filepath.Join(f.config, "platform")
	requireAbsent(t, platform)
	if got, err := ProbeExecutable(t.Context(), inst, f.config, workspaces); err != nil || got != probe {
		t.Fatalf("location got %+v, %v, want %+v", got, err, probe)
	}
	requireAbsent(t, platform)
	got, err := CheckLocalCLI(t.Context(), inst, f.config, workspaces)
	if err != nil || got != local {
		t.Fatalf("local CLI got %+v, %v, want %+v", got, err, local)
	}
	requireAbsent(t, platform)
	return got
}

func TestInspectionBindsProductAndVersionToSelectedInstallation(t *testing.T) {
	f := newFixture(t)
	first := filepath.Join(f.install, executableName("codex"))
	second := filepath.Join(f.base, "second", executableName("different-name"))
	claude := filepath.Join(f.base, "third", executableName("launcher"))
	starts := filepath.Join(f.base, "unexpected-start")
	for _, program := range []string{second, claude, filepath.Join(f.workspace, executableName("codex"))} {
		mkdirFixture(t, filepath.Dir(program))
		copyProbe(t, program)
		writeFixture(t, program+".decoy", starts)
	}
	writeFixture(t, first+".decoy", starts)
	writeFixture(t, filepath.Join(f.base, "package.json"), fmt.Sprintf(`{"name":"@openai/codex","version":%q,"bin":{"codex":"./bin/%s"}}`, CodexVersion, filepath.Base(first)))
	writeFixture(t, filepath.Join(filepath.Dir(second), "package.json"), fmt.Sprintf(`{"name":"@openai/codex","version":"1.2.3","bin":{"codex":%q}}`, filepath.Base(second)))
	writeFixture(t, filepath.Join(filepath.Dir(claude), "package.json"), fmt.Sprintf(`{"name":"@anthropic-ai/claude-code","version":"2.3.4","bin":{"claude":%q}}`, filepath.Base(claude)))
	alias := filepath.Join(f.base, "alias")
	mkdirFixture(t, alias)
	linkTestDirectory(t, f.install, filepath.Join(alias, "bin"))
	writeFixture(t, filepath.Join(alias, "package.json"), fmt.Sprintf(`{"name":"@openai/codex","version":"9.9.9","bin":{"codex":"bin/%s"}}`, filepath.Base(first)))
	useStartupPATH(t, ".", f.workspace, f.install)
	t.Setenv("PATH", f.workspace)
	s := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"codex","executable":"codex"},
		"claude":{"driver":"codex","executable":%q},"codex":{"driver":"claude","executable":%q},
		"alias":{"driver":"codex","executable":%q}`, second, claude, filepath.Join(alias, "bin", filepath.Base(first))))
	before := snapshotEntries(t, f.base)
	for _, tc := range []struct{ id, product, version, pin string }{
		{"alpha", "codex", CodexVersion, CodexVersion},
		{"alias", "codex", CodexVersion, CodexVersion},
		{"claude", "codex", "1.2.3", CodexVersion},
		{"codex", "claude", "2.3.4", "2.3.0"},
	} {
		want := LocalCLI{Product: tc.product, State: "detected", Version: tc.version, SHA256: "not_applicable"}
		local := checkInspection(t, f, instance(t, s, tc.product, tc.id), []string{f.workspace}, ExecutableProbe{State: "ok"}, want)
		if got := local.VerifiedVersion("2.3.0"); got != tc.pin {
			t.Fatalf("verified version for %s = %q, want %q", tc.id, got, tc.pin)
		}
	}
	requireAbsent(t, starts)
	if !maps.Equal(before, snapshotEntries(t, f.base)) {
		t.Fatal("inspection changed the configuration, workspace or installation")
	}
}

func TestInspectionRequiresBoundUnambiguousVersionEvidence(t *testing.T) {
	f := newFixture(t)
	useStartupPATH(t, f.install)
	name := executableName("codex")
	starts := filepath.Join(f.base, "unexpected-start")
	writeFixture(t, filepath.Join(f.install, name+".decoy"), starts)
	s := f.snapshot(t, `"alpha":{"driver":"codex","executable":"codex","env":{"LANG":"private-marker"}}`)
	a := instance(t, s, "codex", "alpha")
	want := LocalCLI{Product: "codex", State: "unknown", SHA256: "not_applicable", Reason: "version_unknown"}
	check := func(t *testing.T) {
		t.Helper()
		checkInspection(t, f, a, nil, ExecutableProbe{State: "ok"}, want)
		requireAbsent(t, starts)
	}
	check(t)
	manifest := filepath.Join(f.install, "package.json")
	for _, tc := range []struct{ name, data string }{
		{"wrong product", `{"name":"@anthropic-ai/claude-code","version":"1.2.3","bin":{"codex":"FILE"}}`},
		{"wrong command", `{"name":"@openai/codex","version":"1.2.3","bin":{"claude":"FILE"}}`},
		{"other file", `{"name":"@openai/codex","version":"1.2.3","bin":{"codex":"other"}}`},
		{"no binding", `{"name":"@openai/codex","version":"1.2.3"}`},
		{"duplicate", `{"name":"other","name":"@openai/codex","version":"1.2.3","bin":{"codex":"FILE"}}`},
		{"wrong version", `{"name":"@openai/codex","version":"01.2.3","bin":{"codex":"FILE"}}`},
		{"multiple lines", `{"name":"@openai/codex","version":"1.2.3\nprivate-marker","bin":{"codex":"FILE"}}`},
		{"program output", "codex-cli 1.2.3\nprivate-marker"},
		{"oversized", strings.Repeat(" ", 64<<10) + `{"name":"@openai/codex","version":"1.2.3","bin":{"codex":"FILE"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFixture(t, manifest, strings.ReplaceAll(tc.data, "FILE", name))
			check(t)
		})
	}
}

func TestInspectionDistinguishesMissingUnsafeAndUnsupported(t *testing.T) {
	f := newFixture(t)
	git, other := filepath.Join(f.base, "git"), filepath.Join(f.base, "other")
	mkdirFixture(t, filepath.Join(git, ".git"))
	mkdirFixture(t, other)
	linked := filepath.Join(f.base, "redirect")
	linkTestDirectory(t, other, linked)
	name := executableName("codex")
	for _, dir := range []string{git, other} {
		copyProbe(t, filepath.Join(dir, name))
	}
	invalid := filepath.Join(f.base, name)
	writeFixture(t, invalid, "private-marker")
	workspaces := []string{f.workspace, other}
	for _, tc := range []struct{ name, program, path, state string }{
		{"missing explicit with another install on PATH", filepath.Join(f.base, "private-marker", name), f.install, "missing"},
		{"missing on restricted PATH", "codex", other, "missing"},
		{"invalid on PATH", "codex", f.base, "unsafe"},
		{"invalid explicit", invalid, f.install, "unsafe"},
		{"workspace", filepath.Join(other, name), f.install, "unsafe"},
		{"workspace redirect", filepath.Join(linked, name), f.install, "unsafe"},
		{"git tree", filepath.Join(git, name), f.install, "unsafe"},
		{"auth", filepath.Join(f.auth("codex", "alpha"), name), f.install, "unsafe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useStartupPATH(t, tc.path)
			s := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"codex","executable":%q}`, tc.program))
			reason := "executable_" + tc.state
			checkInspection(t, f, instance(t, s, "codex", "alpha"), workspaces, ExecutableProbe{"failed", reason},
				LocalCLI{Product: "codex", State: tc.state, SHA256: "not_applicable", Reason: reason})
		})
	}
	s := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"acp","executable":%q}`, filepath.Join(f.install, name)))
	checkInspection(t, f, instance(t, s, "acp", "alpha"), nil, ExecutableProbe{"unsupported", "unsupported_profile"},
		LocalCLI{State: "unsupported", SHA256: "not_applicable", Reason: "unsupported_profile"})
}

func TestInspectionSetupAndSavedUseSameNativeEvidence(t *testing.T) {
	f := newFixture(t)
	useStartupPATH(t, f.install)
	t.Setenv("CODEX_HOME", filepath.Join(f.base, "missing-login"))
	program := filepath.Join(f.install, executableName("codex"))
	starts := filepath.Join(f.base, "unexpected-start")
	writeFixture(t, program+".decoy", starts)
	raw, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	prior := nativeSHA256["codex"]
	t.Cleanup(func() { nativeSHA256["codex"] = prior })
	nativeSHA256["codex"] = map[string][]string{runtime.GOOS + "/" + runtime.GOARCH: {fmt.Sprintf("%x", sha256.Sum256(raw))}}
	s := f.snapshot(t, fmt.Sprintf(`"alpha":{"driver":"codex","auth_mode":"local","executable":%q}`, program))
	a := instance(t, s, "codex", "alpha")
	setup, policy, err := CheckOfficialSetup(t.Context(), "codex", f.config, nil)
	if err != nil || policy != "profile_missing" || setup.Verification != "known_sha256" ||
		setup.SHA256 != "match" || setup.Version != CodexVersion || setup.InstallationID != ProgramID("codex", program, CodexVersion) {
		t.Fatalf("setup: %+v, %s, %v", setup, policy, err)
	}
	checkInspection(t, f, a, nil, ExecutableProbe{State: "ok"}, setup)
	nativeSHA256["codex"] = prior
	rejected, policy, err := CheckOfficialSetup(t.Context(), "codex", f.config, nil)
	if err != nil || policy != "unchecked" || rejected.Verification != "" || rejected.SHA256 != "mismatch" ||
		rejected.Version != "" || rejected.InstallationID != "" {
		t.Fatalf("unverified setup: %+v, %s, %v", rejected, policy, err)
	}
	checkInspection(t, f, a, nil, ExecutableProbe{State: "ok"}, rejected)
	if check, err := verifyNativeImage(t.Context(), "codex", filepath.Join(f.base, "absent")); err != errNativeUnknown ||
		check.verification != "read_failed" || check.version != "" {
		t.Fatalf("unreadable image: %+v, %v", check, err)
	}
	requireAbsent(t, starts)
}

func TestInspectionKimiNativeDigestOnly(t *testing.T) {
	f, program := newKimiFixture(t)
	a, _ := kimiInstances(t, f, program)
	starts := filepath.Join(f.base, "unexpected-start")
	writeFixture(t, program+".decoy", starts)
	fixtureDigest := expectedKimiCodeSHA256
	expectedKimiCodeSHA256 = func(_, _ string) string {
		t.Fatal("location probe requested version evidence")
		return ""
	}
	if got, err := ProbeExecutable(t.Context(), a, f.config, nil); err != nil || got != (ExecutableProbe{State: "ok"}) {
		t.Fatalf("Kimi program probe = %+v, %v", got, err)
	}
	script := filepath.Join(f.install, executableName("script"))
	if err := os.WriteFile(script, []byte("#!"+program+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	wrapper, _ := kimiInstances(t, f, script)
	checkInspection(t, f, wrapper, nil, ExecutableProbe{"failed", "executable_unsafe"},
		LocalCLI{Product: "kimi-code", State: "unsafe", SHA256: "unknown", Reason: "executable_unsafe"})
	for _, tc := range []struct {
		digest func(string, string) string
		want   LocalCLI
	}{
		{fixtureDigest, LocalCLI{Product: "kimi-code", State: "detected", Version: kimiCodeVersion, SHA256: "match", Verification: "known_sha256"}},
		{func(_, _ string) string { return strings.Repeat("0", 64) }, LocalCLI{Product: "kimi-code", State: "unknown", SHA256: "mismatch", Reason: "sha256_mismatch"}},
		{func(_, _ string) string { return "" }, LocalCLI{Product: "kimi-code", State: "unsupported", SHA256: "unsupported_platform", Reason: "unsupported_platform"}},
	} {
		expectedKimiCodeSHA256 = tc.digest
		local := checkInspection(t, f, a, []string{f.workspace}, ExecutableProbe{State: "ok"}, tc.want)
		if got := local.VerifiedVersion("2.3.0"); got != kimiCodeVersion {
			t.Fatalf("Kimi pin = %q", got)
		}
	}
	missing, _ := kimiInstances(t, f, filepath.Join(f.base, "missing", executableName("kimi")))
	checkInspection(t, f, missing, nil, ExecutableProbe{"failed", "executable_missing"},
		LocalCLI{Product: "kimi-code", State: "missing", SHA256: "unknown", Reason: "executable_missing"})
	requireAbsent(t, starts)
}

func TestInspectionCancellationDoesNotPublishPartialEvidence(t *testing.T) {
	f, program := newKimiFixture(t)
	a, _ := kimiInstances(t, f, program)
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if got, err := ProbeExecutable(expired, a, f.config, nil); err != context.DeadlineExceeded || got != (ExecutableProbe{}) {
		t.Fatalf("expired probe = %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	expectedKimiCodeSHA256 = func(_, _ string) string {
		cancel(errors.New("private-marker"))
		return strings.Repeat("0", 64)
	}
	if got, err := CheckLocalCLI(ctx, a, f.config, nil); err != context.Canceled || got != (LocalCLI{}) {
		t.Fatalf("cancelled digest = %+v, %v", got, err)
	}
	if err := checkKimiCodeDigest(ctx, program); err != context.Canceled {
		t.Fatalf("digest reader ignored cancellation: %v", err)
	}
	requireAbsent(t, filepath.Join(f.config, "platform"))
}
