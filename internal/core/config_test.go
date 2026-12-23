package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func configHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "home")
	if err := providerconfig.CreateHome(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func currentView(t *testing.T, c *Core) localipc.ConfigView {
	t.Helper()
	got, err := c.ConfigGet(localipc.ConfigGetParams{})
	if err != nil {
		t.Fatal(err)
	}
	return got.Config
}

func TestManagedConfigInitAndStaleWindows(t *testing.T) {
	dir := configHome(t)
	env := filepath.Join(dir, providerconfig.EnvFilename)
	if err := os.WriteFile(env, []byte("KEEP=yes"), 0600); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	missing := currentView(t, c)
	if missing.State != "missing" || missing.ActiveFile != nil || missing.RuntimeRevision != nil || missing.RestartRequired {
		t.Fatal("wrong missing view")
	}
	_, err := c.StartTurn(localipc.StartTurnParams{Workspace: t.TempDir(), Input: "first"})
	requireCode(t, err, "config_error")
	p := localipc.ConfigInitParams{ExpectedRevision: missing.SavedRevision, Provider: providerconfig.NewProvider{
		ID: "codex", Fields: providerconfig.Fields{"driver": "codex", "executable": "codex"}}, Main: "other/m"}
	_, err = c.ConfigInit(p)
	requireCode(t, err, "config_invalid")
	p.Main = "codex/m"
	compete := func(write func() error, code localipc.CommandError) {
		t.Helper()
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- write() }()
		}
		a, b := <-done, <-done
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, code) {
			t.Fatalf("competing writes: %v, %v", a, b)
		}
	}
	compete(func() error { _, err := c.ConfigInit(p); return err }, "config_exists")
	if data, err := os.ReadFile(env); err != nil || string(data) != "KEEP=yes" {
		t.Fatal("initialization replaced env")
	}
	v := currentView(t, c)
	if v.State != "editable" || v.Main != "codex/m" || v.RuntimeRevision != nil || v.RestartRequired {
		t.Fatal("init pinned runtime")
	}
	apply := localipc.ConfigApplyParams{ExpectedRevision: v.SavedRevision, Ops: []providerconfig.Operation{{Op: "set_binding", Slot: "main", Ref: new("codex/n")}}}
	compete(func() error { _, err := c.ConfigApply(apply); return err }, "config_conflict")
	apply.ExpectedRevision = currentView(t, c).SavedRevision
	if err := os.WriteFile(env, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = c.ConfigApply(apply)
	requireCode(t, err, "config_conflict")
	apply.ExpectedRevision = currentView(t, c).SavedRevision
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	_, err = c.ConfigApply(apply)
	requireCode(t, err, "config_conflict")
	apply.ExpectedRevision = currentView(t, c).SavedRevision
	raw, err := os.ReadFile(filepath.Join(dir, providerconfig.Filename))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, providerconfig.LocalFilename), raw, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = c.ConfigApply(apply)
	requireCode(t, err, "config_conflict")
	if _, err := c.loadSnapshot(); err != nil {
		t.Fatal(err)
	}
	now := currentView(t, c)
	if *now.ActiveFile != providerconfig.LocalFilename || *now.RuntimeRevision != now.SavedRevision || now.RestartRequired {
		t.Fatal("official-only load failed")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	other := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	if currentView(t, other).SavedRevision == now.SavedRevision {
		t.Fatal("generation key reused")
	}
}

func TestConfigEffortReceiptGrantsAcrossRestart(t *testing.T) {
	dir, listener := configHome(t), newTestListener()
	c := startTestCore(t, dir, listener, nil, memoryFactory)
	origin := c.InstanceID()
	writer := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupInspection)
	fields := providerconfig.Fields{
		"driver": "codex", "executable": "codex", "model_ids": []string{"m"},
		"model_efforts": map[string]string{"m": "high"},
	}
	init := localipc.ConfigInitParams{ExpectedRevision: currentView(t, c).SavedRevision, Main: "work/m",
		Provider: providerconfig.NewProvider{ID: "work", Fields: fields}}
	resultWire[localipc.ConfigWriteResult](t, callWire(t, writer, "init", localipc.ConfigInit, init), "init")
	apply := func(id string, fields providerconfig.Fields) {
		t.Helper()
		p := localipc.ConfigApplyParams{ExpectedRevision: currentView(t, c).SavedRevision,
			Ops: []providerconfig.Operation{{Op: "put_provider", ProviderID: "work", Fields: fields}}}
		resultWire[localipc.ConfigWriteResult](t, callWire(t, writer, id, localipc.ConfigApply, p), id)
	}
	apply("sparse", providerconfig.Fields{"model_efforts": map[string]string{"m": "low"}})
	apply("ordinary", providerconfig.Fields{"display_name": "work"})
	check := func() {
		t.Helper()
		limited := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupProfiles)
		full := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupInspection)
		for id, method := range map[string]string{"init": localipc.ConfigInit, "sparse": localipc.ConfigApply, "ordinary": localipc.ConfigApply} {
			p := localipc.GetCommandReceiptParams{OriginInstance: origin, RequestID: id, Method: method}
			peer := full
			if id == "ordinary" {
				peer = limited
			} else {
				got, ok := callWire(t, limited, id, localipc.GetCommandReceipt, p).(localipc.Error)
				if !ok || got.RequestID != id || got.Code != "unsupported_command" {
					t.Fatalf("unprivileged receipt query for %s: %+v", id, got)
				}
			}
			r := resultWire[localipc.GetCommandReceiptResult](t, callWire(t, peer, id, localipc.GetCommandReceipt, p), id)
			if r.CommandReceipt.State != "done" || !strings.Contains(r.CommandReceipt.Reply, "saved_revision") {
				t.Fatalf("authorized receipt query for %s: %+v", id, r)
			}
		}
	}
	check()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	listener = newTestListener()
	startTestCore(t, dir, listener, nil, memoryFactory)
	check()
}

func TestFirstSuccessfulSnapshotAndSecretBoundary(t *testing.T) {
	dir := configHome(t)
	const key = "STARSCODE_TEST_PRIVATE_A2"
	const secret = "synthetic-sentinel=#\"value"
	t.Setenv(key, "")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	var opened []*providerconfig.Snapshot
	listener := newTestListener()
	c := startTestCore(t, dir, listener, nil, func(_ context.Context, _, dir string, o agent.OpenOptions) (workspaceEngine, error) {
		store, err := session.Open(o.SessionDir)
		if err != nil {
			return nil, err
		}
		opened = append(opened, o.Snapshot)
		return &testEngine{dir: dir, store: store}, nil
	})
	peer := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupProfiles)
	call := func(id, method string, p any) localipc.Frame {
		t.Helper()
		frame := callWire(t, peer, id, method, p)
		raw, err := localipc.EncodeFrame(frame)
		if err != nil || bytes.Contains(raw, []byte("synthetic-sentinel")) || bytes.Contains(raw, []byte("expected_revision")) {
			t.Fatal("raw request or secret in receipt")
		}
		return frame
	}
	init := localipc.ConfigInitParams{ExpectedRevision: currentView(t, c).SavedRevision, Main: "http/vendor/model",
		Provider: providerconfig.NewProvider{ID: "http", Fields: providerconfig.Fields{"options": providerconfig.Fields{"baseURL": "https://example.invalid", "apiKey": "{env:" + key + "}"}}}}
	saved := resultWire[localipc.ConfigWriteResult](t, call("init", localipc.ConfigInit, init), "init").ConfigWrite
	before := resultWire[localipc.ConfigGetResult](t, call("get", localipc.ConfigGet, localipc.ConfigGetParams{ProviderID: "http"}), "get").Config
	if before.State != "editable" || before.RuntimeRevision != nil || before.Provider.Options.APIKey.LocalSet {
		t.Fatal("missing credential blocked queries")
	}
	if _, err := c.loadSnapshot(); !errors.Is(err, localipc.CommandError("config_error")) {
		t.Fatalf("missing credential: %v", err)
	}
	prospect := resultWire[localipc.ConfigCatalogResult](t, call("catalog", localipc.ConfigCatalog, localipc.ConfigCatalogParams{View: "running"}), "catalog").Catalog
	if prospect.Basis != "prospective" || prospect.Items[0].Model != "http/vendor/model" || c.snapshot != nil {
		t.Fatal("preview pinned a snapshot")
	}
	set := localipc.CredentialSetParams{ExpectedRevision: saved.SavedRevision, Target: providerconfig.CredentialTarget{ProviderID: "http", Field: "apiKey"}, Key: key, Value: secret + "\r"}
	if got := call("bad", localipc.CredentialSet, set); !matchesCommandError(got, "bad", "credential_invalid") {
		t.Fatal("wrong rejection")
	}
	if currentView(t, c).SavedRevision != saved.SavedRevision {
		t.Fatal("failed credential step changed JSON or env")
	}
	set.Value = secret
	saved = resultWire[localipc.ConfigWriteResult](t, call("set", localipc.CredentialSet, set), "set").ConfigWrite
	if saved.RestartRequired || c.snapshot != nil {
		t.Fatal("early restart")
	}
	first := t.TempDir()
	run := func(dir string, tree *string) localipc.StartTurnResult {
		t.Helper()
		started, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: tree, Input: "run"})
		if err != nil {
			t.Fatal(err)
		}
		awaitTurn(t, listener, started, "completed")
		waitTaskLease(t, c, started)
		return started
	}
	started := run(first, nil)
	if *currentView(t, c).RuntimeRevision != saved.SavedRevision {
		t.Fatal("runtime revision does not match loaded inputs")
	}
	edit := localipc.ConfigApplyParams{ExpectedRevision: saved.SavedRevision, Ops: []providerconfig.Operation{{Op: "set_binding", Slot: "main", Ref: new("http/next")}}}
	updated := resultWire[localipc.ConfigWriteResult](t, call("apply", localipc.ConfigApply, edit), "apply").ConfigWrite
	deleted := resultWire[localipc.ConfigWriteResult](t, call("delete", localipc.CredentialDelete, localipc.CredentialDeleteParams{ExpectedRevision: updated.SavedRevision, Target: set.Target, Key: key}), "delete").ConfigWrite
	after := resultWire[localipc.ConfigGetResult](t, call("again", localipc.ConfigGet, localipc.ConfigGetParams{ProviderID: "http"}), "again").Config
	if updated.RestartRequired || deleted.RestartRequired || after.RestartRequired || after.SavedRevision != deleted.SavedRevision || after.Provider.Options.APIKey.LocalSet {
		t.Fatal("wrong restart/credential state")
	}
	for view, basis := range map[string]string{"running": "prospective", "saved": "saved"} {
		page := resultWire[localipc.ConfigCatalogResult](t, call("cat", localipc.ConfigCatalog, localipc.ConfigCatalogParams{View: view}), "cat").Catalog
		if page.Basis != basis || page.Main != "http/next" {
			t.Fatalf("wrong %s catalog", view)
		}
	}
	second := t.TempDir()
	_, err := c.StartTurn(localipc.StartTurnParams{Workspace: first, SessionID: &started.TreeID, Input: "resume"})
	requireCode(t, err, "model_unavailable")
	_, err = c.StartTurn(localipc.StartTurnParams{Workspace: second, Input: "new"})
	requireCode(t, err, "config_error")
	if len(opened) != 1 || after.RuntimeRevision != nil {
		t.Fatal("missing credential reused the previous runtime")
	}
	set.ExpectedRevision, set.Value = deleted.SavedRevision, "synthetic-sentinel-rotated"
	restored := resultWire[localipc.ConfigWriteResult](t, call("restore", localipc.CredentialSet, set), "restore").ConfigWrite
	run(first, &started.TreeID)
	other := run(second, nil)
	runtime := currentView(t, c).RuntimeRevision
	if len(opened) != 3 || opened[0] == opened[1] || opened[1] != opened[2] || opened[1].Main != "http/next" ||
		runtime == nil || *runtime != restored.SavedRevision {
		t.Fatal("new and resumed workspaces did not share the restored configuration")
	}
	for id, model := range map[string]string{started.TreeID: "http/vendor/model", other.TreeID: "http/next"} {
		resolved, err := opened[1].Resolve(model)
		if err != nil || resolved.APIKey != set.Value {
			t.Fatal("model did not use the rotated credential")
		}
		rows := readTree(t, c.log.(*session.SQLiteStore), id)
		for _, row := range rows {
			if bytes.Contains(row.Payload, []byte("synthetic-sentinel")) {
				t.Fatal("secret in event")
			}
			if row.Type == runStarted && claudeRecord[startRecord](t, row).Selection.Model != model {
				t.Fatal("wrong model for tree")
			}
		}
	}
	if strings.Contains(logs.String(), "synthetic-sentinel") || os.Getenv(key) != "" {
		t.Fatal("secret in log or environment")
	}
}

func TestSaveAndSnapshotChooseConsistentInputs(t *testing.T) {
	dir := configHome(t)
	t.Setenv("A2_RACE_KEY", "")
	writeSelectionConfig(t, dir, `{"model":"x/a","provider":{"x":{"options":{"baseURL":"https://example.invalid","apiKey":"{env:A2_RACE_KEY}"}}}}`)
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("A2_RACE_KEY=before"), 0600); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	before := currentView(t, c).SavedRevision
	var snapshot *providerconfig.Snapshot
	loaded := make(chan error, 1)
	go func() {
		var err error
		snapshot, err = c.acquireSnapshot(nil)
		loaded <- err
	}()
	wrote, err := c.CredentialSet(localipc.CredentialSetParams{ExpectedRevision: before, Target: providerconfig.CredentialTarget{ProviderID: "x", Field: "apiKey"}, Key: "A2_RACE_KEY", Value: "after"})
	if err := <-loaded; err != nil {
		t.Fatal(err)
	}
	defer c.releaseSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	model, err := snapshot.Resolve("x/a")
	if err != nil {
		t.Fatal(err)
	}
	c.configMu.Lock()
	rev := c.inUse[snapshot].revision
	c.configMu.Unlock()
	runtime := currentView(t, c).RuntimeRevision
	if wrote.ConfigWrite.RestartRequired {
		t.Fatal("credential replacement requested a restart")
	}
	if rev == before && model.APIKey == "before" && runtime == nil {
		return
	}
	if rev != wrote.ConfigWrite.SavedRevision || model.APIKey != "after" || runtime == nil || *runtime != rev {
		t.Fatal("runtime revision and secret came from different reads")
	}
}

func TestEphemeralDoesNotAcceptManagedWrites(t *testing.T) {
	dir := t.TempDir()
	c, conn, err := StartEphemeral(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupProfiles}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !slices.Equal(peer.Negotiated().Capabilities, []string{localipc.GroupProfiles}) {
		t.Fatal("ephemeral write capability")
	}
	for method, p := range map[string]any{
		localipc.ConfigInit:    localipc.ConfigInitParams{ExpectedRevision: "r", Main: "x/m", Provider: providerconfig.NewProvider{ID: "x", Fields: providerconfig.Fields{}}},
		localipc.CredentialSet: localipc.CredentialSetParams{ExpectedRevision: "r", Key: "X", Value: "secret", Target: providerconfig.CredentialTarget{ProviderID: "x", Field: "apiKey"}},
	} {
		if err := localipc.WriteFrame(conn, localipc.Request{InstanceID: c.InstanceID(), RequestID: "forced", Method: method, Params: p}); err != nil {
			t.Fatal(err)
		}
		if got := readWire(t, peer); got != (localipc.Error{RequestID: "forced", Code: "unsupported_command"}) {
			t.Fatalf("%s reached host", method)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("ephemeral wrote files")
	}
}

func TestConfigModelLimitCandidates(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"deepseek/custom","provider":{
		"deepseek":{"options":{"baseURL":"https://example.invalid","apiKey":"dothoosh"},
		"models":{"custom":{"id":"deepseek-flash","limit":{"context":8192}}}}}}`)
	c := &Core{configDir: dir, hashProvider: diagnostics.NewProviderHasher()}
	query := localipc.ConfigGetParams{ProviderID: "deepseek", ModelKey: "custom", IncludeBudget: true}
	view, err := c.ConfigGet(query)
	if err != nil || view.Config.Candidates != nil || view.Config.Budget.CatalogMatched {
		t.Fatalf("unsolicited candidate or match: %+v %v", view.Config.Candidates, err)
	}
	query.IncludeCandidates = true
	for _, running := range []bool{false, true} {
		if running {
			c.snapshot, err = providerconfig.LoadSnapshot(dir)
			if err != nil {
				t.Fatal(err)
			}
			c.runtimeRevision = view.Config.SavedRevision
		}
		result, err := c.ConfigGet(query)
		if err != nil || (result.Config.RuntimeRevision != nil) != running || len(result.Config.Candidates) != 4 {
			t.Fatalf("running=%v candidates=%+v, %v", running, result.Config.Candidates, err)
		}
		for _, row := range result.Config.Candidates {
			if row.ProviderID == "dothoosh" || row.ModelID != "deepseek-flash" || row.ContextWindow != 8192 || row.MaxTokens != 4096 {
				t.Fatalf("unsafe or incorrect candidate: %+v", row)
			}
		}
		frame, err := localipc.EncodeFrame(localipc.Result{RequestID: "limits", Value: result})
		if err != nil || bytes.Contains(frame, []byte("dothoosh")) {
			t.Fatalf("invalid projection: %v", err)
		}
		if _, err := localipc.ReadFrame(bytes.NewReader(frame)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfigPrefixedModelBudget(t *testing.T) {
	const model = "deepseek-v4-flash"
	const key = "lab/" + model
	dir := configHome(t)
	write := func(models string) {
		writeSelectionConfig(t, dir, `{"model":"lab/deepseek-v4-flash","provider":{"lab":{
			"options":{"baseURL":"https://token.sensenova.cn/v1"},"models":{`+models+`}}}}`)
	}
	write(`"lab/deepseek-v4-flash":{}`)
	l := newTestListener()
	c := startTestCore(t, dir, l, nil, memoryFactory)
	peer := versionedPeer(t, l, localipc.GroupProfiles)
	read := func(selected string, prefixed bool) localipc.ConfigView {
		t.Helper()
		q := localipc.ConfigGetParams{ProviderID: "lab", ModelKey: selected, PrefixedKey: prefixed, IncludeBudget: true, IncludeCandidates: true}
		return resultWire[localipc.ConfigGetResult](t, callWire(t, peer, "limits", localipc.ConfigGet, q), "limits").Config
	}
	for _, shadowed := range []bool{false, true} {
		if shadowed {
			write(`"lab/deepseek-v4-flash":{},"deepseek-v4-flash":{"limit":{"output":4321}},"lab/custom":{"id":"deepseek-flash"}`)
		}
		for _, running := range []bool{false, true} {
			if running {
				if _, err := c.loadSnapshot(); err != nil {
					t.Fatal(err)
				}
			}
			missing := read(model, shadowed)
			if missing.Model != nil || missing.Budget != nil || missing.Candidates != nil {
				t.Fatalf("shadowed=%v: projected an unselected declaration", shadowed)
			}
			output := int64(65_536)
			if shadowed {
				output = 4321
				alias := read("custom", true)
				if len(alias.Candidates) != 1 || alias.Candidates[0].ModelID != "deepseek-flash" || alias.Candidates[0].MaxTokens != 65_536 {
					t.Fatalf("explicit API ID ignored: %+v", alias.Candidates)
				}
			}
			v := read(model, !shadowed)
			if (v.RuntimeRevision != nil) != running || v.Budget == nil || v.Budget.MaxTokens != output ||
				len(v.Candidates) != 1 || v.Candidates[0].ProviderID != "sensenova" || v.Candidates[0].ModelID != model || v.Candidates[0].MaxTokens != output {
				t.Fatalf("running=%v shadowed=%v: %+v %+v", running, shadowed, v.Budget, v.Candidates)
			}
			double := read(key, false)
			if (double.RuntimeRevision != nil) != running || double.Budget == nil || double.Budget.MaxTokens != 384_000 ||
				len(double.Candidates) != 1 || double.Candidates[0].ProviderID != "" || double.Candidates[0].MaxTokens != 384_000 {
				t.Fatalf("explicit lab/%s: %+v %+v", key, double.Budget, double.Candidates)
			}
		}
	}
}

func TestConfigImageBindingProjection(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"art/chat","provider":{
		"art":{"protocol":"openai-responses","options":{"baseURL":"https://example.invalid"},
		"models":{"chat":{},"nested/draw":{"imageOutput":true}}}}}`)
	l := newTestListener()
	c := startTestCore(t, dir, l, nil, memoryFactory)
	peer := versionedPeer(t, l, localipc.GroupProfiles)
	checkBudget := func(active bool) {
		t.Helper()
		query := localipc.ConfigGetParams{ProviderID: "art", ModelKey: "chat", IncludeBudget: true}
		view := resultWire[localipc.ConfigGetResult](t, callWire(t, peer, "limits", localipc.ConfigGet, query), "limits").Config
		if (view.RuntimeRevision != nil) != active || view.Budget == nil || view.Budget.MaxTokens != 65536 || view.Budget.OutputSource != "fallback" || view.Model.MaxTokens != 0 {
			t.Fatalf("unexpected budget or changed declaration: %+v", view.Budget)
		}
	}
	bind := func(ref string) error {
		_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: currentView(t, c).SavedRevision,
			Ops: []providerconfig.Operation{{Op: "set_binding", Slot: "image", Ref: &ref}}})
		return err
	}
	requireCode(t, bind("art/chat"), "config_invalid")
	for _, ref := range []string{"art/nested/draw", ""} {
		if err := bind(ref); err != nil {
			t.Fatal(err)
		}
		checkBudget(false)
		view, err := c.ConfigGet(localipc.ConfigGetParams{ProviderID: "art", ModelKey: "nested/draw"})
		if err != nil || view.Config.Budget != nil || view.Config.Models["image"] != ref || view.Config.Model == nil || !view.Config.Model.ImageOutput {
			t.Fatal("config_get lost drawing binding or model capability", err)
		}
		if _, err := c.loadSnapshot(); err != nil {
			t.Fatal(err)
		}
		checkBudget(true)
		for _, source := range []string{"saved", "running"} {
			page, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: source})
			if err != nil || page.Catalog.Basis != source || page.Catalog.Models["image"] != ref || page.Catalog.Main != "art/chat" {
				t.Fatal("wrong image binding in catalog", source, err)
			}
		}
	}
}

func TestCatalogAdmissionAndPaging(t *testing.T) {
	dir := configHome(t)
	program, _ := json.Marshal(filepath.Join(dir, "kimi"))
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"native/vendor/m","models":{"subagent":"claude/known"},"provider":{
    "native":{"options":{"baseURL":"https://example.invalid"},"models":{"vendor/m":{"name":"chosen"}}},
    "codex":{"driver":"codex","executable":"codex"},"claude":{"driver":"claude","executable":"claude"},
    "acp":{"driver":"acp","acp_profile":"kimi-code","executable":%s}}}`, program))
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	catalog, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved"})
	if err != nil {
		t.Fatal(err)
	}
	rows := catalog.Catalog.Items
	if len(rows) != 4 || rows[0].ProviderID != "acp" || rows[1].Model != "claude/known" || rows[2].Model != "" || !rows[2].Manual || rows[3].Model != "native/vendor/m" || rows[3].Name != "chosen" {
		t.Fatal("catalog ordering or implicit references")
	}
	for _, row := range rows[:3] {
		caps := row.Capabilities
		wantRoot, wantDelegation := "allowed", "allowed"
		if row.Driver == "acp" {
			wantDelegation = "blocked"
			if caps.Root.Reason != "supported" || caps.Resume.Reason != caps.Root.Reason || slices.Contains(caps.Resume.Conditions, "verified_rule_free_session") {
				t.Fatalf("unexpected ACP rule checks: %+v", caps)
			}
		}
		if caps.Root.State != wantRoot || caps.Resume.State != wantRoot || caps.Plan.Reason != "strict_plan_unsupported" || caps.Explore.Reason != "strict_plan_unsupported" {
			t.Fatalf("official admission: %+v", row)
		}
		if caps.Child.State != wantDelegation || caps.HostTasks.State != wantDelegation {
			t.Fatalf("wrong agent delegation: %+v", row)
		}
	}
	native := rows[3].Capabilities
	extended, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved", Continuity: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range extended.Catalog.Items {
		v := row.Capabilities.Continuity
		if rows[i].Capabilities.Continuity != nil || v == nil || v.StructuredHistory.State != "blocked" ||
			v.TextContext.State == "blocked" || v.DeliveryReceipt.State == "blocked" ||
			(v.ProgressProof.State == "allowed") != (row.Driver == "native" || row.Driver == "codex" || row.Driver == v2Antigravity) ||
			(v.Resume.State == "conditional") != (row.Driver == "acp") ||
			(row.Capabilities.Handoff.State == "conditional") != (row.Driver == "acp") ||
			(v.ContextRecall.State == "conditional") != (row.Driver != "acp" && row.Driver != v2Antigravity) {
			t.Fatalf("bad continuity capabilities for %s: %+v", row.Driver, v)
		}
	}
	if native.Plan.State != "allowed" || native.Explore.State != "allowed" || native.Worktree.State != "conditional" || !slices.Contains(native.Worktree.Conditions, "no_nested_worktree") {
		t.Fatal("native capability mismatch")
	}
	writeCoreConfig(t, dir, "https://example.invalid")
	catalog, err = c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved"})
	if err != nil || catalog.Catalog.Items[0].Capabilities.HostTasks.Reason != "task_disabled" || catalog.Catalog.Items[0].Capabilities.Web.Reason != "web_disabled" {
		t.Fatal("disabled task not reflected")
	}
	var doc strings.Builder
	doc.WriteString(`{"model":"x/a0000","provider":{"x":{"options":{"baseURL":"https://example.invalid"},"models":{`)
	for i := 0; i < 2000; i++ {
		if i != 0 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `"a%04d":{"name":"<&>"}`, i)
	}
	doc.WriteString("}}}}")
	writeSelectionConfig(t, dir, doc.String())
	page := func(continuity bool) localipc.ConfigCatalogParams {
		t.Helper()
		p := localipc.ConfigCatalogParams{View: "running", Continuity: continuity}
		total := 0
		for {
			result, err := c.ConfigCatalog(p)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := localipc.EncodeFrame(localipc.Result{RequestID: strings.Repeat("z", 64), Value: result})
			if err != nil || len(raw) > localipc.MaxPayloadBytes+4 {
				t.Fatalf("page exceeds frame budget: %v", err)
			}
			for _, row := range result.Catalog.Items {
				if row.Model != fmt.Sprintf("x/a%04d", total) || (row.Capabilities.Continuity != nil) != continuity {
					t.Fatal("paging changed capabilities, skipped or repeated a model")
				}
				total++
			}
			if result.Catalog.NextCursor == "" {
				break
			}
			p.Cursor = result.Catalog.NextCursor
		}
		if total != 2000 || p.Cursor == "" {
			t.Fatal("expected multiple pages")
		}
		return p
	}
	p := page(false)
	q := page(true)
	_, err = c.ConfigCatalog(localipc.ConfigCatalogParams{View: "running", Cursor: p.Cursor, Continuity: true})
	requireCode(t, err, "config_conflict")
	_, err = c.ConfigCatalog(localipc.ConfigCatalogParams{View: "running", Cursor: q.Cursor})
	requireCode(t, err, "config_conflict")
	_, err = c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved", Cursor: p.Cursor})
	requireCode(t, err, "config_conflict")
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("# edit"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = c.ConfigCatalog(p)
	requireCode(t, err, "config_conflict")
}
