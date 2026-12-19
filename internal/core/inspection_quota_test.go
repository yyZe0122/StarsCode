package core

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestOfficialQuotaPreservesDriverFailures(t *testing.T) {
	c := startTestCore(t, configHome(t), newTestListener(), nil, memoryFactory)
	i := mustBeginInspection(t, c, t.Context(), "work", 0)
	defer i.end()
	cause := errors.New("private-marker")
	for _, product := range []string{"codex", "antigravity"} {
		for _, code := range []string{"not_authenticated", "permission_denied", "process_exit", "protocol_invalid"} {
			t.Run(product+"/"+code, func(t *testing.T) {
				failure := providerapi.OfficialFailure(product, code)
				if code == "process_exit" {
					failure.ExitCode = new(int32(17))
				}
				driverErr := providerapi.WithFailure(cause, failure)
				err := i.updateFailure(quotaFailure(driverErr))
				requireCode(t, err, "command_failed")
				got := localipc.CommandFailure("command_failed", err)
				if got == nil || got.Source != product || got.Code != code ||
					code == "process_exit" && (got.ExitCode == nil || *got.ExitCode != 17) {
					t.Fatalf("quota failure = %+v, want %s/%s with original exit code", got, product, code)
				}
			})
		}
	}
	requireCode(t, i.updateFailure(quotaFailure(cause)), "remote_unavailable")
}

func TestOfficialQuotaDefaultAndRevocation(t *testing.T) {
	dir := configHome(t)
	// Claude reaches the normal unsupported result without running a CLI.
	writeSelectionConfig(t, dir, `{"model":"work/m","provider":{"work":{"driver":"claude","executable":"claude"}}}`)
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	checkViews := func(want bool) string {
		t.Helper()
		got, err := c.ConfigGet(localipc.ConfigGetParams{ProviderID: "work"})
		if err != nil || got.Config.Provider == nil || !got.Config.Provider.Enabled || got.Config.Provider.UsageAccess != want {
			t.Fatalf("config_get usage_access, want %t: %+v, %v", want, got.Config.Provider, err)
		}
		catalog, err := c.ConfigCatalog(localipc.ConfigCatalogParams{View: "saved"})
		if err != nil || len(catalog.Catalog.Items) != 1 || catalog.Catalog.Items[0].UsageAccess != want {
			t.Fatalf("config_catalog usage_access, want %t: %+v, %v", want, catalog.Catalog.Items, err)
		}
		return got.Config.SavedRevision
	}
	p := localipc.OfficialQuotaReadParams{ProviderID: "work", ExpectedRevision: checkViews(true)}
	got, err := c.OfficialQuotaRead(t.Context(), p)
	if err != nil || got.OfficialQuotaRead.Product != "claude" || got.OfficialQuotaRead.State != "unsupported" {
		t.Fatalf("default access did not reach the driver check: %+v, %v", got, err)
	}
	c.quotas = map[string]quotaEntry{"work": {report: got.OfficialQuotaRead}}
	saved, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: p.ExpectedRevision, Ops: []providerconfig.Operation{
		{Op: "put_provider", ProviderID: "work", Fields: providerconfig.Fields{"usage_access": false}},
	}})
	if err != nil || len(c.quotas) != 0 {
		t.Fatalf("revocation did not clear the cache on save: %v", err)
	}
	p.ExpectedRevision = checkViews(false)
	if p.ExpectedRevision != saved.ConfigWrite.SavedRevision {
		t.Fatal("reloaded a different configuration revision")
	}
	got, err = c.OfficialQuotaRead(t.Context(), p)
	requireCode(t, err, "forbidden")
	if !reflect.DeepEqual(got, localipc.OfficialQuotaReadResult{}) {
		t.Fatal("quota data returned after revocation")
	}
}

func TestOfficialQuotaGatesBeforeCache(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"default/m","provider":{
		"default":{"driver":"codex","executable":"codex"},
		"disabled":{"driver":"codex","executable":"codex","enabled":false},
		"disabled-on":{"driver":"codex","executable":"codex","enabled":false,"usage_access":true},
		"off":{"driver":"codex","executable":"codex","usage_access":false},
		"on":{"driver":"codex","executable":"codex","usage_access":true}}}`)
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	revision := currentView(t, c).SavedRevision
	c.quotas = make(map[string]quotaEntry)
	old := quotaEntry{installation: "previous", owner: [32]byte{1}, report: localipc.OfficialQuotaReport{Product: "codex", State: "ok"}}
	for _, id := range []string{"disabled", "disabled-on", "off", "on"} {
		p := localipc.OfficialQuotaReadParams{ProviderID: id, ExpectedRevision: revision}
		want := localipc.CommandError("forbidden")
		if id == "on" {
			p.ExpectedRevision, want = "stale", "config_conflict"
		}
		for _, refresh := range []bool{false, true} {
			c.quotas[id] = old
			p.Refresh = refresh
			got, err := c.OfficialQuotaRead(t.Context(), p)
			requireCode(t, err, want)
			if !reflect.DeepEqual(got, localipc.OfficialQuotaReadResult{}) || c.quotaQueries != nil {
				t.Errorf("rejected quota read for %s (refresh=%t) returned data or started a query", id, p.Refresh)
			}
			cached, ok := c.quotas[id]
			if ok != (want == "config_conflict") || ok && !reflect.DeepEqual(cached, old) {
				t.Errorf("wrong cache state for %s (refresh=%t) after %s", id, p.Refresh, want)
			}
		}
	}
	pending, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.quotaQueries = map[string]context.CancelFunc{"on": cancel}
	before := c.quotaGeneration
	_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: revision, Ops: []providerconfig.Operation{{Op: "set_binding", Slot: "main", Ref: new("default/n")}}})
	if err != nil || len(c.quotas) != 0 || c.quotaGeneration == before || pending.Err() != context.Canceled {
		t.Fatalf("configuration did not invalidate quota state: %v", err)
	}
}
