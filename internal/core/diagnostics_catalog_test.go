package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestCatalogDiagnosticsSnapshotAndManagement(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "SENSITIVE-home")
	if err := providerconfig.CreateHome(dir); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	writeSelectionConfig(t, dir, `{"SENSITIVE-broken":`)
	_, err := c.loadSnapshot()
	requireCode(t, err, "config_error")
	if currentView(t, c).State != "invalid" {
		t.Fatal("bad JSON should fail before catalog loading")
	}

	writeSelectionConfig(t, dir, `{"model":"SENSITIVE-provider/alias","provider":{"SENSITIVE-provider":{
		"options":{"baseURL":"https://SENSITIVE-host.invalid","apiKey":"{file:SENSITIVE-key}"},
		"models":{"alias":{"id":"SENSITIVE-model"}}}}}`)
	before := currentView(t, c)
	if before.State != "editable" || before.SavedRevision == "" || before.RuntimeRevision != nil {
		t.Fatal("missing cache prevented configuration management")
	}
	cache := filepath.Join(dir, modelcatalog.CacheDirName, modelcatalog.CacheFilename)
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	catalog := func(view, basis string) {
		t.Helper()
		got, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: view})
		if err != nil || got.Catalog.Basis != basis || got.Catalog.Main != before.Main {
			t.Fatalf("wrong %s catalog: %v", view, err)
		}
	}
	catalog("running", "prospective") // Directory at the cache path fails to read.
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	writeCache := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(cache, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	small := []byte(`{"SENSITIVE-model":{"id":"SENSITIVE-model","limit":{"context":80000}}}`)
	writeCache(small)
	_, err = c.loadSnapshot() // Missing credential fails after the cache was checked.
	requireCode(t, err, "config_error")
	if c.snapshot != nil || c.runtimeRevision != "" {
		t.Fatal("failed snapshot pinned runtime state")
	}
	if err := os.WriteFile(filepath.Join(dir, "SENSITIVE-key"), []byte("SENSITIVE-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "modelcatalog", "data", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(small, &entries); err != nil {
		t.Fatal(err)
	}
	full, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	writeCache(full)
	running, err := c.loadSnapshot()
	if err != nil || c.runtimeRevision != before.SavedRevision {
		t.Fatalf("retry failed or metadata changed the revision: %v", err)
	}
	writeCache([]byte(`{"SENSITIVE-cache":`))
	if again, err := c.loadSnapshot(); err != nil || again != running {
		t.Fatalf("successful snapshot was not reused: %v", err)
	}
	catalog("running", "running")
	catalog("saved", "saved")
	if after := currentView(t, c); after.SavedRevision != before.SavedRevision || after.RestartRequired ||
		after.RuntimeRevision == nil || *after.RuntimeRevision != before.SavedRevision {
		t.Fatal("catalog fallback changed the configuration revision")
	}

	// The candidate needs the larger window. Validation must read the current
	// cache even though this Core already has a successful runtime snapshot.
	edit := localipc.ConfigApplyParams{ExpectedRevision: before.SavedRevision, Ops: []providerconfig.Operation{
		{Op: "put_model", ProviderID: "SENSITIVE-provider", ModelKey: "alias", Fields: providerconfig.Fields{"maxTokens": 40000}},
	}}
	writeCache(small)
	_, err = c.ConfigApply(edit)
	requireCode(t, err, "config_invalid")
	writeCache(full)
	saved, err := c.ConfigApply(edit)
	if err != nil || !saved.ConfigWrite.RestartRequired || saved.ConfigWrite.SavedRevision == before.SavedRevision {
		t.Fatalf("candidate did not use the new cache: %v", err)
	}
	_, err = c.ConfigApply(edit)
	requireCode(t, err, "config_conflict")
	model, err := running.Resolve(running.Main)
	if err != nil || model.ContextWindow != 80000 || model.MaxTokens != modelcatalog.DefaultMaxOutput || model.APIKey != "SENSITIVE-secret" ||
		c.snapshot != running || c.runtimeRevision != before.SavedRevision {
		t.Fatal("saved edits or cache replacement changed the running model")
	}
	requireCatalogDiagnostics(t, c, int64(len(entries)))
}

func requireCatalogDiagnostics(t *testing.T, c *Core, fullCount int64) {
	t.Helper()
	if err := c.Close(); err != nil || c.diag == nil {
		t.Fatalf("catalog diagnostics did not drain: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(c.configDir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENSITIVE")) || bytes.Contains(data, []byte(modelcatalog.CacheFilename)) {
		t.Fatalf("missing or unredacted catalog diagnostics: %v", err)
	}
	want := []struct {
		next   diagnostics.Operation
		level  diagnostics.Level
		result diagnostics.Result
		count  *int64
	}{
		{diagnostics.ConfigGet, diagnostics.Info, diagnostics.OK, nil},
		{diagnostics.ConfigCatalog, diagnostics.Warn, diagnostics.Failed, nil},
		{diagnostics.SnapshotLoad, diagnostics.Warn, diagnostics.CatalogTooSmall, new(int64(1))},
		{diagnostics.SnapshotLoad, diagnostics.Info, diagnostics.OK, &fullCount},
		{diagnostics.ConfigCatalog, diagnostics.Warn, diagnostics.CacheInvalid, nil},
		{diagnostics.ConfigGet, diagnostics.Warn, diagnostics.CacheInvalid, nil},
		{diagnostics.ConfigApply, diagnostics.Warn, diagnostics.CatalogTooSmall, new(int64(1))},
		{diagnostics.ConfigApply, diagnostics.Info, diagnostics.OK, &fullCount},
	}
	total := bytes.Count(data, []byte("\n"))
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.diag.ReadLive(e.Seq)
		if err != nil || int(v.Head) != total || v.IngressDropped != 0 || !reflect.DeepEqual(v.Entry, e) {
			t.Fatalf("live and stored diagnostics differ at %d: %v", e.Seq, err)
		}
		if e.Operation != diagnostics.CatalogInit {
			continue
		}
		if len(want) == 0 {
			t.Fatalf("extra catalog load at %d", e.Seq)
		}
		w := want[0]
		want = want[1:]
		fields := diagnostics.Fields{InstanceID: c.InstanceID(), Attrs: diagnostics.Attrs{Count: w.count}}
		next, err := c.diag.ReadLive(e.Seq + 1)
		if err != nil || next.Entry.Operation != w.next || e.Component != "modelcatalog" ||
			e.Level != w.level || e.Result != w.result || !reflect.DeepEqual(e.Fields, fields) {
			t.Fatalf("unexpected catalog outcome at %d before %s: %s/%s", e.Seq, next.Entry.Operation, e.Level, e.Result)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %d catalog diagnostics", len(want))
	}
}
