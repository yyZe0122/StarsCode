package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type coreFixtureInstall struct{ path, root string }

type coreFixtureBuild struct {
	sync.Once
	install coreFixtureInstall
	err     error
}

var codexFixture, claudeFixture coreFixtureBuild

func TestMain(m *testing.M) {
	// The inspection decoy records any process start, including --version.
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) == inspectionDecoy {
		if err := os.WriteFile(exe+".started", []byte("started"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(7)
	}
	status := m.Run()
	for _, fixture := range []*coreFixtureBuild{&codexFixture, &claudeFixture} {
		if root := fixture.install.root; root != "" {
			if err := os.RemoveAll(root); err != nil {
				fmt.Fprintln(os.Stderr, "remove Core fixture directory:", err)
				status = 1
			}
		}
	}
	os.Exit(status)
}

func newCodexInstall(t *testing.T) coreFixtureInstall {
	t.Helper()
	return codexFixture.get(t, codexfixture.Name, "./testdata/codexfixture/cmd")
}

func (fixture *coreFixtureBuild) get(t *testing.T, name, pkg string) coreFixtureInstall {
	t.Helper()
	fixture.Do(func() {
		fixture.install, fixture.err = buildCoreFixture(name, pkg)
	})
	if fixture.err != nil {
		t.Fatal(fixture.err)
	}
	return fixture.install
}

func buildCoreFixture(name, pkg string) (coreFixtureInstall, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return coreFixtureInstall{}, err
	}
	// Real agentenv excludes system temp directories for installations and
	// credential roots. A private, disposable sibling passes that check.
	base, err := os.MkdirTemp(home, name+"-")
	if err != nil {
		return coreFixtureInstall{}, err
	}
	install := coreFixtureInstall{root: base}
	dir, err := pathsecurity.RealPath(base)
	if err != nil {
		return install, err
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	install.root, install.path = dir, filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", install.path, pkg)
	cmd.Env = append(cmd.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if output, err := cmd.CombinedOutput(); err != nil {
		return install, fmt.Errorf("build the native %s fixture: %w\n%s", name, err, output)
	}
	return install, nil
}

type codexCase struct {
	config, work string
	log          *session.SQLiteStore
	setup        codexfixture.Scenario
	host         *Core
}

func (install coreFixtureInstall) scenario(t *testing.T, behavior, configFields string) *codexCase {
	return install.codexScenario(t, behavior, configFields, false)
}

func (install coreFixtureInstall) codexScenario(t *testing.T, behavior, configFields string, approval bool) *codexCase {
	t.Helper()
	base, err := os.MkdirTemp(install.root, "case-")
	if err != nil {
		t.Fatal(err)
	}
	f := &codexCase{config: filepath.Join(base, "config"), work: filepath.Join(base, "workspace")}
	for _, dir := range []string{f.config, f.work} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.setup.Approval, f.setup.Full = approval, !approval
	f.writeConfig(t, install.path, configFields)
	f.setBehavior(t, behavior)
	f.log, err = diskSQLite(t, f.config)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func approvalField(approval bool) string {
	if approval {
		return `,"permission_mode":"approval"`
	}
	return ""
}

func (f *codexCase) writeConfig(t *testing.T, executable, fields string) {
	t.Helper()
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":"work/vendor/model","provider":{
		"work":{"driver":"codex","executable":%q%s},"alt":{"driver":"codex","executable":%q%s}}%s}`, executable, approvalField(f.setup.Approval), executable, approvalField(f.setup.Approval), fields))
}

func (f *codexCase) setBehavior(t *testing.T, behavior string) {
	t.Helper()
	f.setup.Config, f.setup.Behavior = f.config, behavior
	raw, err := json.Marshal(f.setup)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, codexfixture.ConfigFile, string(raw))
}

func (f *codexCase) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.work, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *codexCase) core(t *testing.T, log treeLog, policy func(context.Context) error) (*Core, *testListener) {
	t.Helper()
	l := newTestListener()
	c, err := start(t.Context(), f.config, startOptions{
		listen: l.listen, log: log, idleFor: time.Hour, codexPolicy: policy,
		factory: func(context.Context, string, string, agent.OpenOptions) (workspaceEngine, error) {
			t.Error("Codex reached the Native engine factory")
			return nil, errors.New("unexpected Native engine")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	f.host = c
	return c, l
}

func allowFixturePolicy(context.Context) error { return nil }

func (f *codexCase) params() localipc.StartTurnParams {
	return localipc.StartTurnParams{Workspace: f.work, Driver: new("codex"), Input: "test Codex turn"}
}

func (f *codexCase) start(t *testing.T, c *Core, params localipc.StartTurnParams) localipc.StartTurnResult {
	t.Helper()
	run, err := c.StartTurn(params)
	if err != nil {
		t.Fatalf("start Codex: %v (fixture trace %v)", err, f.methods(t))
	}
	return run
}

func (f *codexCase) trace(t *testing.T) []codexfixture.Record {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.work, codexfixture.TraceFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var rows []codexfixture.Record
	for {
		line, remainder, ok := bytes.Cut(raw, []byte{'\n'})
		if !ok {
			return rows
		}
		var row codexfixture.Record
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		rows, raw = append(rows, row), remainder
	}
}

func (f *codexCase) methods(t *testing.T) []string {
	t.Helper()
	var methods []string
	for _, row := range f.trace(t) {
		methods = append(methods, row.Method)
	}
	return methods
}

func waitCodexFixture(t *testing.T, condition func() bool) {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for !condition() {
		if time.Now().After(until) {
			t.Fatal("Codex fixture did not reach its expected state")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *codexCase) awaitMethod(t *testing.T, method string) {
	t.Helper()
	waitCodexFixture(t, func() bool { return slices.Contains(f.methods(t), method) })
}

func readCodexTree(t *testing.T, log treeLog, treeID string) []session.TreeEvent {
	t.Helper()
	return readTree(t, log.Database(), treeID)
}

const codexUsageFields = providerapi.UsageInput | providerapi.UsageOutput | providerapi.UsageTotal | providerapi.UsageCacheRead | providerapi.UsageCacheWrite | providerapi.UsageReasoning

func matchesOfficialFinish(f finishRecord, source, code string) bool {
	if f.Error != code {
		return false
	}
	if f.State != failed {
		return f.Failure == nil
	}
	return f.Failure != nil && f.Failure.Valid() && f.Failure.Source == source &&
		(f.Failure.Code == code || code == "turn_failed" && f.Failure.Code == "driver_unknown")
}

func (f *codexCase) finish(t *testing.T, run localipc.StartTurnResult, state string) finishRecord {
	t.Helper()
	var got finishRecord
	waitCodexFixture(t, func() bool {
		for _, row := range readCodexTree(t, f.log, run.TreeID) {
			if row.Type == runFinished {
				var finish finishRecord
				if err := json.Unmarshal(row.Payload, &finish); err != nil {
					t.Fatal(err)
				}
				if finish.RunID == run.RunID {
					got = finish
					return true
				}
			}
		}
		return false
	})
	if got.State != state || got.ReclaimScope != proctree.Tree || got.ReclaimError != "" {
		t.Fatalf("finish = %+v, want state %s and confirmed tree reclamation (fixture %v)", got, state, f.methods(t))
	}
	tree := f.host.tree(run.TreeID)
	defer f.host.releaseTree(tree)
	waitCodexFixture(t, func() bool { return tree.lease.Load() == nil })
	return got
}

func TestCodexExplicitModelWithMissingDefaultCredential(t *testing.T) {
	install := newCodexInstall(t)
	f := install.scenario(t, "", "")
	t.Setenv("STARSCODE_TEST_DEEPSEEK_KEY", "")
	const main = "deepseek1/deepseek-chat"
	config := fmt.Sprintf(`{"model":%q,"provider":{
		"deepseek1":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid",
			"apiKey":"{env:STARSCODE_TEST_DEEPSEEK_KEY}","headers":{"X-Token":"synthetic-default-header"}}},
		"work":{"driver":"codex","executable":%q}}}`, main, install.path)
	writeSelectionConfig(t, f.config, config)
	c, _ := f.core(t, f.log, allowFixturePolicy)
	before := currentView(t, c)
	defaultTurn := localipc.StartTurnParams{Workspace: f.work, Input: "use default"}
	_, err := c.StartTurn(defaultTurn)
	requireCode(t, err, "config_error")
	if c.snapshot != nil || c.runtimeRevision != "" || c.slotLimit != 0 {
		t.Fatal("missing default credential pinned the runtime")
	}

	params := f.params()
	params.Model = new("work/vendor/model")
	run := f.start(t, c, params)
	f.finish(t, run, completed)
	if countMethod(f.methods(t), "turn/start") != 1 || !slices.ContainsFunc(f.trace(t), func(row codexfixture.Record) bool {
		return row.Method == "thread/start" && row.Instance == "work" && row.Model == "vendor/model"
	}) {
		t.Fatal("expected a Codex turn with the selected instance and model")
	}
	if !c.shouldWithholdInput("synthetic-default-header") {
		t.Fatal("missing API key hid another configured credential")
	}
	defaultTurn.Model = new(main)
	_, err = c.StartTurn(defaultTurn)
	requireCode(t, err, "model_unavailable")
	after := currentView(t, c)
	if after.Main != main || c.snapshot.Main != main || c.snapshot.Catalog().Main != main ||
		after.SavedRevision != before.SavedRevision || after.RuntimeRevision == nil ||
		*after.RuntimeRevision != before.SavedRevision || after.RestartRequired {
		t.Fatal("turn selection changed the configuration or default binding")
	}
}

func TestCodexStartupAndAdmission(t *testing.T) {
	install := newCodexInstall(t)
	for _, test := range []struct {
		name, fields, behavior       string
		change                       func(*localipc.StartTurnParams)
		policy                       string
		unreadablePolicy             bool
		memory, badProgram, noBridge bool
		code, detail                 string
		probes, launches             int
	}{
		{name: "ephemeral", memory: true, code: "config_error", detail: "ephemeral"},
		{name: "missing instance", change: func(p *localipc.StartTurnParams) { p.Model = new("missing/vendor/model") }, code: "config_error", detail: "official instance"},
		{name: "wrong program", badProgram: true, code: "config_error", detail: "executable"},
		{name: "unknown version", behavior: "unknown-version", code: "config_error", detail: "version_mismatch", probes: 1},
		{name: "keyring required", policy: "cli_auth_credentials_store = 'keyring'", code: "config_error", detail: "cli_auth_credentials_store must be file", probes: 1},
		{name: "MCP keyring required", policy: "mcp_oauth_credentials_store = 'keyring'", code: "config_error", detail: "mcp_oauth_credentials_store must be file", probes: 1},
		{name: "unreadable policy", unreadablePolicy: true, code: "config_error", detail: "cannot read a regular policy file", probes: 1},
		{name: "illegal policy table", policy: "[network] trailing-text", code: "config_error", detail: "cannot parse managed TOML policy", probes: 1},
		{name: "empty policy value", policy: "allowed_sandbox_modes =", code: "config_error", detail: "cannot parse managed TOML policy", probes: 1},
		{name: "handshake version", behavior: "bad-handshake-version", code: "config_error", detail: "version_mismatch", probes: 1, launches: 1},
		{name: "handshake home", behavior: "bad-handshake-home", code: "config_error", detail: "protocol_invalid", probes: 1, launches: 1},
		{name: "configuration fallback", behavior: "config-fallback", code: "engine_error", detail: "config_fallback", probes: 1, launches: 1},
		{name: "effective config", behavior: "bad-config", code: "engine_error", detail: "config_policy_conflict", probes: 1, launches: 1},
		{name: "MCP elicitation missing", behavior: "no-mcp-elicitation", code: "engine_error", detail: "protocol_invalid", probes: 1, launches: 1},
		{name: "user input missing", behavior: "no-user-input", code: "engine_error", detail: "protocol_invalid", probes: 1, launches: 1},
		{name: "requirements", behavior: "bad-requirements", code: "engine_error", detail: "config_policy_conflict", probes: 1, launches: 1},
		{name: "Native step limit", fields: `,"chat":{"max_iterations":50}`},
		{name: "plan", change: func(p *localipc.StartTurnParams) { p.Mode = new("plan") }, code: "strict_plan_unsupported", detail: "strict_plan_unsupported"},
		{name: "explore", change: func(p *localipc.StartTurnParams) { p.Role = new("explore") }, code: "strict_plan_unsupported", detail: "strict_plan_unsupported"},
		{name: "MCP disabled", fields: `,"mcp":{"enabled":false}`, code: "permission_unsupported", detail: "permission_unsupported"},
		{name: "approval bridge missing", noBridge: true, code: "approval_unavailable", detail: "approval_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := install.scenario(t, test.behavior, test.fields)
			if test.badProgram {
				invalid := filepath.Join(filepath.Dir(f.work), "codex-invalid.exe")
				if err := os.WriteFile(invalid, []byte("invalid program"), 0o700); err != nil {
					t.Fatal(err)
				}
				f.writeConfig(t, invalid, test.fields)
			}
			log := f.log
			if test.memory {
				log = memorySQLite(t)
			}
			policy := allowFixturePolicy
			if test.policy != "" || test.unreadablePolicy {
				const name = "fixture-requirements.toml"
				path := filepath.Join(f.work, name)
				if test.unreadablePolicy {
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
				} else {
					f.write(t, name, test.policy)
				}
				policy = func(ctx context.Context) error {
					return agentenv.CheckCodexPolicyFile(ctx, func() (string, error) { return path, nil })
				}
			}
			c, _ := f.core(t, log, policy)
			if test.noBridge {
				c.bindInteractions = nil
			}
			params := f.params()
			if test.change != nil {
				test.change(&params)
			}
			result, err := c.StartTurn(params)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				f.finish(t, result, completed)
				if countMethod(f.methods(t), "turn/start") != 1 {
					t.Fatal("expected exactly one Codex turn")
				}
				return
			}
			requireCode(t, err, localipc.CommandError(test.code))
			if result != (localipc.StartTurnResult{}) || !strings.Contains(err.Error(), test.detail) ||
				strings.Contains(err.Error(), codexfixture.RPCSentinel) || strings.Contains(err.Error(), codexfixture.ImageSentinel) {
				t.Fatalf("admission = %+v, %v", result, err)
			}
			methods := f.methods(t)
			if countMethod(methods, "version") != test.probes || countMethod(methods, "launch") != test.launches ||
				countMethod(methods, "eof") != test.launches || slices.Contains(methods, "thread/start") {
				t.Fatalf("startup trace = %v", methods)
			}
			if test.probes == 0 {
				if _, err := os.Lstat(filepath.Join(f.config, "platform", "v2", "auth")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("pre-probe refusal changed the auth directory: %v", err)
				}
			}
		})
	}
}

func TestCodexConfigRejectedAfterBinding(t *testing.T) {
	install := newCodexInstall(t)
	for behavior, want := range map[string]string{"bind-config-fallback": "config_fallback", "thread-feature-conflict": "config_policy_conflict"} {
		t.Run(behavior, func(t *testing.T) {
			f := install.scenario(t, behavior, "")
			c, _ := f.core(t, f.log, allowFixturePolicy)
			_, err := c.StartTurn(f.params())
			methods := f.methods(t)
			failure := providerapi.FailureOf(err)
			if failure == nil || failure.Code != want || strings.Contains(err.Error(), codexfixture.RPCSentinel) ||
				strings.Contains(err.Error(), codexfixture.ImageSentinel) || countMethod(methods, "launch") != 1 ||
				countMethod(methods, "thread/start") != 1 || countMethod(methods, "eof") != 1 ||
				slices.Contains(methods, "thread/inject_items") || slices.Contains(methods, "turn/start") {
				t.Fatalf("failed admission: %v, %v", err, methods)
			}
		})
	}
}

func TestCodexManagedApprovalPolicyUnion(t *testing.T) {
	install := newCodexInstall(t)
	for _, test := range []struct{ behavior, code, rejection string }{
		{"approval-list-mixed", "", ""},
		{"approval-list-empty", "", ""},
		{"approval-list-granular", "official_permission_unavailable", "official_permission_unavailable"},
		{"approval-list-other", "official_permission_unavailable", "official_permission_unavailable"},
		{"approval-list-malformed", "engine_error", "invalid Codex granular approval policy"},
	} {
		t.Run(test.behavior, func(t *testing.T) {
			f := install.scenario(t, test.behavior, "")
			f.setup.Full = true
			f.setBehavior(t, test.behavior)
			c, _ := f.core(t, f.log, allowFixturePolicy)
			p := f.params()
			p.PermissionTier = new("full")
			run, err := c.StartTurn(p)
			if test.rejection == "" {
				if err != nil {
					t.Fatal(err)
				}
				f.finish(t, run, completed)
				return
			}
			requireCode(t, err, localipc.CommandError(test.code))
			methods := f.methods(t)
			if !strings.Contains(err.Error(), test.rejection) || slices.Contains(methods, "thread/start") ||
				countMethod(methods, "launch") != 1 || countMethod(methods, "eof") != 1 {
				t.Fatalf("managed approval policy = %v, trace %v", err, methods)
			}
		})
	}
}

func countMethod(methods []string, method string) int {
	count := 0
	for _, candidate := range methods {
		if candidate == method {
			count++
		}
	}
	return count
}

func TestCodexIsolatedThreadBindingAndRestart(t *testing.T) {
	f := newCodexInstall(t).codexScenario(t, "", "", true)
	t.Setenv("STARSCODE_FIXTURE_SECRET", "host-only-secret")
	t.Setenv("OPENAI_API_KEY", "host-only-key")
	c, _ := f.core(t, f.log, allowFixturePolicy)
	first := f.start(t, c, f.params())
	f.finish(t, first, completed)
	otherParams := f.params()
	otherParams.Model = new("alt/acme/nested/model")
	second := f.start(t, c, otherParams)
	f.finish(t, second, completed)
	if first.TreeID == second.TreeID || first.TreeID == codexfixture.Thread || second.TreeID == codexfixture.AltThread {
		t.Fatalf("invalid Core tree IDs: %v, %v", first, second)
	}
	for _, instance := range []string{"work", "alt"} {
		credential := filepath.Join(f.config, "platform", "v2", "auth", "codex", instance, "auth.json")
		if err := os.WriteFile(credential, []byte("synthetic-"+instance), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	params := f.params()
	params.SessionID = &first.TreeID
	params.Driver = nil
	warm := f.start(t, c, params)
	f.finish(t, warm, completed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	before := len(f.trace(t))
	c, _ = f.core(t, f.log, allowFixturePolicy)
	view, err := c.Status(localipc.RunParams{TreeID: warm.TreeID, RunID: warm.RunID})
	if err != nil || view.State != completed || len(f.trace(t)) != before {
		t.Fatalf("cold status = %+v, %v, fixture trace = %v", view, err, f.methods(t))
	}
	cold := f.start(t, c, params)
	f.finish(t, cold, completed)
	for _, entry := range []struct {
		treeID, instance, model, ref string
	}{
		{first.TreeID, "work", "work/vendor/model", codexfixture.Thread},
		{second.TreeID, "alt", "alt/acme/nested/model", codexfixture.AltThread},
	} {
		for _, row := range readCodexTree(t, f.log, entry.treeID) {
			if row.Type != runStarted {
				continue
			}
			var start startRecord
			if err := json.Unmarshal(row.Payload, &start); err != nil {
				t.Fatal(err)
			}
			s := start.Selection
			if s.Driver != "codex" || s.Model != entry.model || s.Provider != entry.instance || s.BackendRef != entry.ref ||
				s.Permission != driver.AllEffects || start.Budget.LimitedSteps {
				t.Fatalf("binding = %+v, budget = %+v", s, start.Budget)
			}
		}
	}
	wantStart := []codexfixture.Record{
		{Method: "thread/start", Instance: "work", Model: "vendor/model"},
		{Method: "thread/start", Instance: "alt", Model: "acme/nested/model"},
	}
	var starts []codexfixture.Record
	for _, row := range f.trace(t) {
		if row.Method == "thread/start" {
			if row.DynamicTools == "" {
				t.Fatal("fresh root omitted its task registration")
			}
			row.DynamicTools = ""
			starts = append(starts, row)
		}
		if row.Method == "thread/resume" && (row.Instance != "work" || row.Thread != codexfixture.Thread || row.DynamicTools != "") {
			t.Fatalf("unexpected resume: %+v", row)
		}
	}
	if !slices.Equal(starts, wantStart) || countMethod(f.methods(t), "thread/resume") != 2 {
		t.Fatalf("thread trace = %v (starts %v)", f.methods(t), starts)
	}
	before = len(f.methods(t))
	bind := c.bindInteractions
	c.bindInteractions = nil
	_, err = c.StartTurn(params)
	requireCode(t, err, "approval_unavailable")
	if len(f.methods(t)) != before {
		t.Fatal("missing approval bridge reached Resume")
	}
	c.bindInteractions = bind

	persisted := filepath.Join(f.config, "platform", "v2", "auth", "codex", "work", ".fixture-thread")
	for _, tc := range []struct{ behavior, code string }{
		{"wrong-id", "engine_error"}, {"busy", "engine_error"}, {"wrong-model", "engine_error"}, {"wrong-cwd", "engine_error"},
		{"wrong-policy", "official_permission_unavailable"}, {"wide-network", "official_permission_unavailable"},
		{"wide-roots", "official_permission_unavailable"}, {"wrong-root", "official_permission_unavailable"},
		{"wide-tmp", "official_permission_unavailable"}, {"deleted", "engine_error"},
	} {
		behavior := tc.behavior
		t.Run(behavior, func(t *testing.T) {
			f.setBehavior(t, behavior)
			if behavior == "deleted" {
				if err := os.Remove(persisted); err != nil {
					t.Fatal(err)
				}
			}
			before := len(f.methods(t))
			_, err := c.StartTurn(params)
			requireCode(t, err, localipc.CommandError(tc.code))
			methods := f.methods(t)[before:]
			if countMethod(methods, "thread/resume") != 1 || countMethod(methods, "eof") != 1 ||
				slices.Contains(methods, "thread/start") || slices.Contains(methods, "turn/start") {
				t.Fatalf("failed resume trace = %v", methods)
			}
		})
	}
	before = len(f.methods(t))
	params.Model = new("alt/acme/nested/model")
	_, err = c.StartTurn(params)
	requireCode(t, err, "binding_mismatch")
	if len(f.methods(t)) != before {
		t.Fatal("a different instance reached the backend")
	}
}

func TestCodexStreamIPCAndColdReplay(t *testing.T) {
	f := newCodexInstall(t).scenario(t, "events", "")
	c, l := f.core(t, f.log, allowFixturePolicy)
	params := f.params()
	params.Input = "第一轮 \"输入\"\n"
	wantInputs := []string{params.Input}
	run := f.start(t, c, params)
	captured := captureCodexRun(t, l, run, func() { f.write(t, ".allow-events", "go") })
	assertCodexProjection(t, captured, false)
	f.finish(t, run, completed)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	log, err := diskSQLite(t, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.work, ".allow-events")); err != nil {
		t.Fatal(err)
	}
	c, l = f.core(t, log, allowFixturePolicy)
	params.SessionID = &run.TreeID
	params.Input = "第二轮 \\ 继续 😀"
	wantInputs = append(wantInputs, params.Input)
	second := f.start(t, c, params)
	secondCaptured := captureCodexRun(t, l, second, func() { f.write(t, ".allow-events", "go") })
	assertCodexProjection(t, secondCaptured, true)
	f.finish(t, second, completed)
	var inputs []string
	for _, row := range f.trace(t) {
		if row.Method == "turn/start" {
			inputs = append(inputs, row.Text)
		}
	}
	if len(inputs) != 2 || inputs[0] != wantInputs[0] {
		t.Fatal("wrong number of turns or altered initial user input")
	}
	block, question, ok := strings.Cut(inputs[1], "\n\n")
	var restored struct {
		Book struct {
			Notice string
			Data   struct{ Items []notebookItem }
		} `json:"task_notebook"`
	}
	if !ok || question != wantInputs[1] || json.Unmarshal([]byte(block), &restored) != nil ||
		restored.Book.Notice == "" || len(restored.Book.Data.Items) != 2 ||
		restored.Book.Data.Items[0] != (notebookItem{1, "input", "user", wantInputs[0], 1}) ||
		restored.Book.Data.Items[1].Kind != "run" || restored.Book.Data.Items[1].Author != "core" {
		t.Fatal("cold continuation changed its input or the recovered requirement")
	}
	for _, event := range readCodexTree(t, f.log, run.TreeID) {
		line := event.Payload
		if len(line) > 256<<10 || !json.Valid(line) || !utf8.Valid(line) {
			t.Fatalf("invalid event payload of %d bytes", len(line))
		}
		if bytes.Contains(line, []byte(codexfixture.RPCSentinel)) || bytes.Contains(line, []byte(codexfixture.StderrSentinel)) ||
			bytes.Contains(line, []byte(codexfixture.ImageSentinel)) {
			t.Fatal("raw protocol detail, stderr or image path was stored in the v2 log")
		}

	}
	before := len(f.methods(t))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cold, coldListener := f.core(t, log, allowFixturePolicy)
	requireStatus(t, cold, localipc.RunParams{TreeID: second.TreeID, RunID: second.RunID}, completed)
	events := readCodexTree(t, log, run.TreeID)
	outputs := codexOutputs(t, events)
	if !reflect.DeepEqual(captured, outputs[run.RunID]) || !reflect.DeepEqual(secondCaptured, outputs[second.RunID]) {
		t.Fatal("live IPC driver events differ from the committed replay")
	}
	assertCodexProjection(t, outputs[run.RunID], false)
	assertCodexProjection(t, outputs[second.RunID], true)
	wire := connectCodexTest(t, coldListener)
	if r := subscribeWire(t, wire, "cold", run.TreeID, 0); r.Mode != "snapshot" {
		t.Fatalf("cold subscription mode = %s", r.Mode)
	}
	view := readWire(t, wire).(localipc.Snapshot).View
	if view.TreeState[0].State != completed || view.Seq != events[len(events)-1].Seq || len(view.PartialText) != 1 ||
		!view.PartialText[0].Truncated || !strings.HasPrefix(codexfixture.Text(), view.PartialText[0].Text) {
		t.Fatalf("unexpected cold projection state: seq %d, nodes %v", view.Seq, view.TreeState)
	}
	for _, started := range []localipc.StartTurnResult{run, second} {
		rows := queryRules(t, cold, started, 0)
		if len(rows) != 1 || rows[0].State != driver.RulesEmpty {
			t.Fatalf("cold rules state = %v", rows)
		}
	}
	if len(f.methods(t)) != before {
		t.Fatal("cold replay started Codex")
	}
}

func TestCodexMessagePhasesReachOnlyTheirOwnHistory(t *testing.T) {
	f := newCodexInstall(t).scenario(t, "message-phases", "")
	c, listener := f.core(t, f.log, allowFixturePolicy)
	run := f.start(t, c, f.params())
	live := captureCodexRun(t, listener, run, func() { f.write(t, ".allow-events", "go") })
	f.finish(t, run, completed)
	var got []driver.Event
	for _, row := range live {
		got = append(got, row.Event)
	}
	want := []driver.Event{
		{Type: driver.EventMessagePreview, Text: "I'll dispatch once"},
		{Type: driver.EventMessagePreview},
		{Type: "thinking", Text: "I'll dispatch once..."},
		{Type: "delta", Text: "VIOLET-"},
		{Type: "delta", Text: "65"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("live message attribution = %+v", got)
	}
	check := func(c *Core) {
		t.Helper()
		view, err := c.RootView(localipc.RootViewParams{Workspace: f.work, TreeID: run.TreeID})
		if err != nil || view.RootView.RootReply.Text != "VIOLET-65" {
			t.Fatalf("root reply = %+v, %v", view, err)
		}
		head := view.RootView.HeadSeq
		history, err := c.RootHistory(t.Context(), localipc.RootHistoryParams{Workspace: f.work, TreeID: run.TreeID, HeadSeq: head})
		if err != nil {
			t.Fatal(err)
		}
		var reply, process strings.Builder
		for _, r := range history.RootHistory.Records {
			switch r.Type {
			case "delta":
				reply.WriteString(r.Text)
			case "thinking":
				process.WriteString(r.Text)
			case driver.EventMessagePreview:
				t.Fatal("preview leaked into paged history")
			}
		}
		if reply.String() != "VIOLET-65" || process.String() != "I'll dispatch once..." {
			t.Fatalf("history reply = %q, process = %q", reply.String(), process.String())
		}
		page, err := c.RootTurns(t.Context(), localipc.RootTurnsParams{Workspace: f.work, TreeID: run.TreeID, HeadSeq: head})
		turns := page.RootTurns.Turns
		if err != nil || len(turns) != 1 || len(turns[0].Reply) != 1 || turns[0].Reply[0].Text != "VIOLET-65" || turns[0].Process.ThinkingBlocks != 1 {
			t.Fatalf("turn transcript = %+v, %v", page, err)
		}
		shared := readSharedTestPage(t, c, localipc.ReadSharedContextParams{Workspace: f.work, TreeID: run.TreeID, HeadSeq: head})
		if len(shared.Items) != 2 || shared.Items[1].Kind != "reply" || shared.Items[1].Excerpt != "VIOLET-65" {
			t.Fatalf("shared reply = %+v", shared.Items)
		}
	}
	check(c)
	before := len(f.methods(t))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	log, err := diskSQLite(t, f.config)
	if err != nil {
		t.Fatal(err)
	}
	cold, _ := f.core(t, log, allowFixturePolicy)
	check(cold)
	if len(f.methods(t)) != before {
		t.Fatal("cold read restarted the backend")
	}
}

func TestCodexResumeUsageSnapshotAdvancesBaseline(t *testing.T) {
	install := newCodexInstall(t)
	for _, stage := range []string{"before-response", "after-response"} {
		t.Run(stage, func(t *testing.T) {
			f := install.scenario(t, "events", "")
			f.write(t, ".allow-events", "go")
			c, _ := f.core(t, f.log, allowFixturePolicy)
			params := f.params()
			first := f.start(t, c, params)
			f.finish(t, first, completed)

			f.setup.UsageReplay = stage
			f.setBehavior(t, "events")
			params.SessionID = &first.TreeID
			second := f.start(t, c, params)
			f.finish(t, second, completed)
			outputs := codexOutputs(t, readCodexTree(t, f.log, second.TreeID))
			assertCodexProjection(t, outputs[first.RunID], false)
			assertCodexProjection(t, outputs[second.RunID], true)
			head := taskTreeView(t, c, first.TreeID).Seq
			for run, want := range map[string]int64{first.RunID: 28, second.RunID: 31} {
				got, err := c.TurnUsage(t.Context(), localipc.TurnUsageParams{Workspace: f.work, TreeID: first.TreeID, RunID: run, HeadSeq: head})
				s := got.TurnUsage.Summary
				if err != nil || s.Calls != 1 || s.TotalTokensCalls != 1 || *s.TotalTokens != want {
					t.Fatalf("Codex incremental usage on %s: %+v %v", stage, s, err)
				}
			}
		})
	}
}

func codexOutputs(t *testing.T, events []session.TreeEvent) map[string][]outputRecord {
	t.Helper()
	out := make(map[string][]outputRecord)
	for _, row := range events {
		if row.Type == driverOutput {
			var output outputRecord
			if err := json.Unmarshal(expectedTreePayload(t, row), &output); err != nil {
				t.Fatal(err)
			}
			out[output.RunID] = append(out[output.RunID], output)
		}
	}
	return out
}

func connectCodexTest(t *testing.T, listener *testListener) *localipc.Client {
	t.Helper()
	server, peer := net.Pipe()
	if err := peer.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		t.Fatal(err)
	}
	listener.incoming <- server
	return connectWire(t, peer)
}

func captureCodexRun(t *testing.T, listener *testListener, run localipc.StartTurnResult, release func()) []outputRecord {
	t.Helper()
	wire := connectCodexTest(t, listener)
	defer wire.Close()
	negotiateToolCalls(t, wire)
	switch r := subscribeWire(t, wire, "codex", run.TreeID, 0); r.Mode {
	case "snapshot":
		_ = readWire(t, wire).(localipc.Snapshot)
	case "replay":
	default:
		t.Fatalf("initial subscription mode = %s", r.Mode)
	}
	release()
	var out []outputRecord
	for {
		frame := readWire(t, wire).(localipc.Event)
		raw, err := localipc.EncodeFrame(frame)
		if err != nil || binary.BigEndian.Uint32(raw[:4]) > 1<<20 {
			t.Fatalf("IPC frame does not fit: %v", err)
		}
		if bytes.Contains(raw, []byte(codexfixture.RPCSentinel)) || bytes.Contains(raw, []byte(codexfixture.StderrSentinel)) ||
			bytes.Contains(raw, []byte(codexfixture.ImageSentinel)) {
			t.Fatal("raw protocol detail, stderr or image path reached IPC")
		}
		switch frame.Event.Type {
		case driverOutput:
			var output outputRecord
			if err := json.Unmarshal(frame.Event.Payload, &output); err != nil {
				t.Fatal(err)
			}
			if output.Shared != nil {
				t.Fatal("private source evidence reached the subscriber")
			}
			if output.Event.Type == "tool_start" && output.Event.ToolCallSeq != frame.Event.Seq {
				t.Fatalf("tool call number does not match start event %d", frame.Event.Seq)
			}
			out = append(out, output)
		case runFinished:
			return out
		}
	}
}

func assertCodexProjection(t *testing.T, outputs []outputRecord, resumed bool) {
	t.Helper()
	var text, thinking strings.Builder
	var usage []providerapi.Usage
	var tools []string
	for _, row := range outputs {
		e := row.Event
		if !utf8.ValidString(e.Text) {
			t.Fatal("event split a UTF-8 rune")
		}
		switch e.Type {
		case "delta":
			text.WriteString(e.Text)
		case "thinking":
			thinking.WriteString(e.Text)
		case "usage":
			usage = append(usage, *e.Usage)
		case "tool_start", "tool_progress", "tool_end":
			tools = append(tools, e.Type+"/"+e.Tool+"/"+e.Text)
		}
	}
	if text.String() != codexfixture.Text() || thinking.String() != "outline done" {
		t.Fatalf("wrong projected text or summary: %d bytes, summary %q", text.Len(), thinking.String())
	}
	want := []providerapi.Usage{
		{InputTokens: 7, OutputTokens: 3, TotalTokens: 13, CacheReadTokens: 2, CacheWriteTokens: 1},
		{InputTokens: 9, OutputTokens: 3, TotalTokens: 15, CacheReadTokens: 2, CacheWriteTokens: 1},
	}
	if resumed {
		want = []providerapi.Usage{
			{InputTokens: 11, OutputTokens: 5, TotalTokens: 22, CacheReadTokens: 4, CacheWriteTokens: 2},
			{InputTokens: 5, OutputTokens: 2, TotalTokens: 9, CacheReadTokens: 1, CacheWriteTokens: 1},
		}
	}
	for i := range want {
		want[i].Reported = codexUsageFields
	}
	if !slices.Equal(usage, want) {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}
	if !slices.Equal(tools, []string{
		"tool_start/shell/", "tool_progress/shell/", "tool_end/shell/completed",
		"tool_start/view_image/", "tool_end/view_image/",
	}) {
		t.Fatalf("tool lifecycle = %v", tools)
	}
}
