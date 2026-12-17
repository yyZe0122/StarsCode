package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestConfigDiagnosticsIPC(t *testing.T) {
	const (
		provider = "SENTINEL provider"
		model    = "SENTINEL-model"
		header   = "X-SENTINEL-Header"
		key      = "SENTINEL_CONFIG_KEY"
	)
	t.Setenv(key, "")
	dir := configHome(t)
	listener := newTestListener()
	c := startTestCore(t, dir, listener, nil, memoryFactory)
	if c.diag == nil {
		t.Fatal("configuration diagnostics unavailable")
	}
	connect := func() *localipc.Client {
		return versionedPeer(t, listener, 7, localipc.ConfigManage, localipc.ConfigCatalog)
	}
	peer := connect()
	write := func(id, method string, params any) localipc.ConfigWriteReceipt {
		t.Helper()
		return resultWire[localipc.ConfigWriteResult](t, callWire(t, peer, id, method, params), id).ConfigWrite
	}
	reject := func(id, method string, params any, code string) {
		t.Helper()
		if got := callWire(t, peer, id, method, params); !matchesCommandError(got, id, code) {
			t.Fatalf("%s: expected %s", id, code)
		}
	}
	get := func(id, name string) localipc.ConfigView {
		t.Helper()
		p := localipc.ConfigGetParams{ProviderID: name}
		return resultWire[localipc.ConfigGetResult](t, callWire(t, peer, id, localipc.ConfigGet, p), id).Config
	}
	init := localipc.ConfigInitParams{ExpectedRevision: get("initial", "").SavedRevision, Main: provider + "/" + model,
		Provider: providerconfig.NewProvider{ID: provider, Fields: providerconfig.Fields{"options": providerconfig.Fields{
			"baseURL": "https://SENTINEL-endpoint.invalid", "headers": providerconfig.Fields{header: "{env:" + key + "}"}}}}}
	saved := write("init", localipc.ConfigInit, init)
	reject("exists", localipc.ConfigInit, init, "config_exists")
	if get("known", provider).Provider == nil || get("unknown", "SENTINEL-unknown").Provider != nil {
		t.Fatal("unexpected provider lookup")
	}
	catalog := localipc.ConfigCatalogParams{View: "saved"}
	resultWire[localipc.ConfigCatalogResult](t, callWire(t, peer, "page", localipc.ConfigCatalog, catalog), "page")
	catalog.Cursor = "SENTINEL-cursor"
	reject("cursor", localipc.ConfigCatalog, catalog, "config_conflict")
	apply := localipc.ConfigApplyParams{ExpectedRevision: saved.SavedRevision, Ops: []providerconfig.Operation{
		{Op: "put_model", ProviderID: provider, ModelKey: model, Fields: providerconfig.Fields{"name": "SENTINEL-name"}},
	}}
	saved = write("apply", localipc.ConfigApply, apply)
	reject("stale", localipc.ConfigApply, apply, "config_conflict")
	apply.ExpectedRevision = saved.SavedRevision
	apply.Ops = append(apply.Ops, providerconfig.Operation{Op: "put_provider", ProviderID: "SENTINEL-other",
		Fields: providerconfig.Fields{"options": providerconfig.Fields{"baseURL": "https://example.invalid"}}})
	saved = write("batch", localipc.ConfigApply, apply)
	set := localipc.CredentialSetParams{ExpectedRevision: saved.SavedRevision, Key: key, Value: "SENTINEL-secret\r",
		Target: providerconfig.CredentialTarget{ProviderID: provider, Field: "headers", Header: header}}
	reject("invalid", localipc.CredentialSet, set, "credential_invalid")
	set.Value = "SENTINEL-secret=#"
	saved = write("set", localipc.CredentialSet, set)
	_ = peer.Close()
	peer = connect()
	if retry := write("set", localipc.CredentialSet, set); retry != saved {
		t.Fatal("same-generation retry changed the receipt")
	}
	set.Value = "SENTINEL-different"
	reject("set", localipc.CredentialSet, set, "request_id_conflict")
	remove := localipc.CredentialDeleteParams{ExpectedRevision: saved.SavedRevision, Target: set.Target, Key: "SENTINEL_OTHER_KEY"}
	reject("wrong-key", localipc.CredentialDelete, remove, "credential_invalid")
	remove.Key = key
	saved = write("delete", localipc.CredentialDelete, remove)
	view := get("after", provider)
	if view.SavedRevision != saved.SavedRevision || view.Provider.Options.Headers[header].LocalSet || c.snapshot != nil {
		t.Fatal("unexpected saved or running state")
	}
	if err := os.Mkdir(filepath.Join(dir, providerconfig.LocalFilename), 0700); err != nil {
		t.Fatal(err)
	}
	reject("unsafe", localipc.ConfigGet, localipc.ConfigGetParams{ProviderID: provider}, "config_unsafe")

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENTINEL")) || bytes.Contains(data, []byte(providerconfig.LocalFilename)) {
		t.Fatalf("missing or unredacted diagnostic file: %v", err)
	}
	id := c.hashProvider(provider)
	if id.String() == "" || id == startTestCore(t, configHome(t), newTestListener(), nil, memoryFactory).hashProvider(provider) {
		t.Fatal("expected a per-generation provider digest")
	}
	var none diagnostics.ProviderID
	want := []struct {
		op     diagnostics.Operation
		result diagnostics.Result
		id     diagnostics.ProviderID
	}{
		{diagnostics.CoreStart, diagnostics.OK, none},
		{diagnostics.ConfigGet, diagnostics.OK, none},
		{diagnostics.ConfigInit, diagnostics.OK, id},
		{diagnostics.ConfigInit, "config_exists", none},
		{diagnostics.ConfigGet, diagnostics.Failed, none},
		{diagnostics.ConfigGet, diagnostics.OK, none},
		{diagnostics.ConfigCatalog, diagnostics.OK, none},
		{diagnostics.ConfigCatalog, "config_conflict", none},
		{diagnostics.ConfigApply, diagnostics.OK, id},
		{diagnostics.ConfigApply, "config_conflict", none},
		{diagnostics.ConfigApply, diagnostics.OK, none},
		{diagnostics.CredentialSet, "credential_invalid", none},
		{diagnostics.CredentialSet, diagnostics.OK, id},
		{diagnostics.CredentialDelete, "credential_invalid", none},
		{diagnostics.CredentialDelete, diagnostics.OK, id},
		{diagnostics.ConfigGet, diagnostics.Failed, none},
		{diagnostics.ConfigGet, "config_unsafe", none},
		{diagnostics.CoreStop, diagnostics.OK, none},
	}
	total := bytes.Count(data, []byte("\n"))
	for i := range total {
		v, err := c.diag.ReadLive(diagnostics.Sequence(i + 1))
		if err != nil || int(v.Head) != total || v.IngressDropped != 0 {
			t.Fatalf("head = %d, dropped = %d, err = %v", v.Head, v.IngressDropped, err)
		}
		e := v.Entry
		line, err := e.Line()
		if err != nil || bytes.Contains(line, []byte("SENTINEL")) || bytes.Contains(line, []byte(providerconfig.LocalFilename)) {
			t.Fatalf("invalid or unredacted entry %d", i+1)
		}
		if e.Operation == diagnostics.CatalogInit {
			continue
		}
		if len(want) == 0 {
			t.Fatalf("extra diagnostic at entry %d: %s", i+1, e.Operation)
		}
		w := want[0]
		want = want[1:]
		if w.result == diagnostics.Failed && (e.Failure == nil || e.Failure.Code != "credential_missing" || !e.Failure.Valid()) {
			t.Fatalf("entry %d: missing credential diagnostic = %+v", i+1, e.Failure)
		}
		if e.Component != w.op.Component() || e.Operation != w.op || e.Result != w.result || e.ProviderID != w.id || e.InstanceID != c.InstanceID() {
			t.Fatalf("entry %d: got %s/%s, expected %s/%s with host identifiers", i+1, e.Operation, e.Result, w.op, w.result)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %d diagnostics, starting with %s", len(want), want[0].op)
	}
}

func TestConfigDiagnosticsUnavailable(t *testing.T) {
	for _, mode := range []string{"missing", "closed"} {
		t.Run(mode, func(t *testing.T) {
			dir := configHome(t)
			if mode == "missing" {
				owner, err := diagnostics.OpenLog(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer owner.Close(t.Context())
			}
			c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
			if mode == "closed" {
				if c.diag == nil {
					t.Fatal("expected a diagnostic writer")
				}
				c.diag.Close(t.Context())
			} else if c.diag != nil {
				t.Fatal("Core acquired diagnostics while writer.lock was held")
			}
			p := localipc.ConfigInitParams{ExpectedRevision: currentView(t, c).SavedRevision, Main: "p/m",
				Provider: providerconfig.NewProvider{ID: "p", Fields: providerconfig.Fields{"options": providerconfig.Fields{"baseURL": "https://example.invalid"}}}}
			r, err := c.ConfigInit(p)
			if err != nil || currentView(t, c).SavedRevision != r.ConfigWrite.SavedRevision {
				t.Fatalf("initialization failed: %v", err)
			}
			_, err = c.ConfigInit(p)
			requireCode(t, err, "config_exists")
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConfigDiagnosticsUnknownFailure(t *testing.T) {
	c := &Core{diag: diagnostics.NewMemoryLog()}
	c.recordConfig(diagnostics.ConfigGet, errors.New("SENTINEL-system-error"), diagnostics.ProviderID{})
	c.recordConfig(diagnostics.ConfigGet, localipc.CommandError("ok"), diagnostics.ProviderID{})
	c.diag.Close(t.Context())
	for seq := diagnostics.Sequence(1); seq <= 2; seq++ {
		v, err := c.diag.ReadLive(seq)
		if err != nil || v.Entry.Result != diagnostics.Failed {
			t.Fatalf("unrecognized error at %d did not map to failed", seq)
		}
	}
}
