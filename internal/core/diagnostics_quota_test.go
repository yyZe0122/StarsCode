package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Replace only the vendor query. The real IPC dispatch, slot, saved target,
// second authorization check, publication and diagnostics stay in the path.
type quotaPeer struct {
	*Core
	query quotaQuery
}

func (h quotaPeer) OfficialQuotaRead(ctx context.Context, p localipc.OfficialQuotaReadParams) (localipc.OfficialQuotaReadResult, error) {
	return h.readQuota(ctx, p, h.query)
}

func (h quotaPeer) connect(t *testing.T) *localipc.Client {
	t.Helper()
	s, err := localipc.NewServer(h.InstanceID(), localipc.ModePersistent, []string{localipc.GroupInspection}, h, h.log.Database())
	if err != nil {
		t.Fatal(err)
	}
	server, peer := net.Pipe()
	go s.Serve(server)
	client, err := localipc.NewClient(peer, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupInspection}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func quotaSample(i *inspection, p localipc.OfficialQuotaReadParams, owner byte) quotaEntry {
	return quotaEntry{installation: "private-install", scope: "private-scope", authType: "chatgpt", owner: [32]byte{owner}, expires: time.Now().Add(time.Minute),
		report: localipc.OfficialQuotaReport{InspectionSource: i.providerSource(p.ExpectedRevision), Product: "codex", State: "ok",
			Groups: []localipc.QuotaGroup{{GroupName: "private-group", Buckets: []localipc.QuotaBucket{{
				BucketID: "private-bucket", Label: "private-label", Window: "primary", RemainingPercent: new(37.25),
			}}}}}}
}

func TestOfficialQuotaDiagnosticsIPC(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"private-work/m","provider":{
		"private-work":{"driver":"codex","auth_mode":"local","executable":"codex"},
		"private-off":{"driver":"codex","executable":"codex","usage_access":false},
		"private-http":{"options":{"baseURL":"https://private.invalid","apiKey":"private-key"}}}}`)
	synctest.Test(t, func(t *testing.T) {
		l := newTestListener()
		c := startTestCore(t, dir, l, memorySQLite(t), memoryFactory)
		p := localipc.OfficialQuotaReadParams{ProviderID: "private-work", ExpectedRevision: currentView(t, c).SavedRevision, Refresh: true}
		// A direct read produces an old-format row with no correlation field.
		if r, err := c.ProviderProbe(t.Context(), localipc.ProviderProbeParams{ProviderID: "private-http", Scope: "local"}); err != nil || r.ProviderProbe.Config.State != "ok" {
			t.Fatalf("fixture: %+v %v", r.ProviderProbe.Config, err)
		}
		synctest.Wait()
		logs := versionedPeer(t, l, localipc.GroupDiagnostics)
		filter := localipc.LogsFilter{Component: "inspection"}
		sub := localipc.LogsSubscribeParams{LogsFilter: filter}
		resultWire[localipc.LogsSubscribeResult](t, callWire(t, logs, "sub", localipc.LogsSubscribe, sub), "sub")
		var live []diagnostics.Entry
		check := func(ticket string, want diagnostics.Result, resolved bool, failure *providerapi.Failure) {
			t.Helper()
			push, ok := readWire(t, logs).(localipc.LogEntry)
			e := push.Entry
			sum := sha256.Sum256([]byte("starscode/diagnostics/inspection/v1\x00" + c.InstanceID() + "\x00official_quota_read\x00" + ticket))
			provider := diagnostics.ProviderID{}
			if resolved {
				provider = c.hashProvider(p.ProviderID)
			}
			if !ok || push.SubscriptionID != "sub" || e.Operation != diagnostics.OfficialQuotaRead || e.Result != want ||
				e.InstanceID != c.InstanceID() || e.ProviderID != provider || e.CorrelationID != hex.EncodeToString(sum[:16]) ||
				e.DurationMS == nil || *e.DurationMS < 0 || !reflect.DeepEqual(e.Failure, failure) || (e.Level == diagnostics.Info) != (want == diagnostics.OK) {
				t.Fatalf("quota push for %s: %+v", ticket, push)
			}
			live = append(live, e)
		}
		exiting := make(chan struct{})
		old := quotaPeer{c, func(i *inspection, _ localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, _ quotaEntry) (quotaEntry, error) {
			<-i.ctx.Done()
			<-exiting
			return quotaEntry{}, errors.New("private-cancel")
		}}.connect(t)
		if err := old.Send("private-original", localipc.OfficialQuotaRead, p); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		old.Close()
		synctest.Wait()
		main := versionedPeer(t, l, localipc.GroupInspection)
		if f := callWire(t, main, "private-busy", localipc.OfficialQuotaRead, p); !matchesCommandError(f, "private-busy", "inspection_busy") {
			t.Fatalf("old worker lost its slot: %+v", f)
		}
		check("private-busy", "inspection_busy", false, nil)
		close(exiting)
		check("private-original", diagnostics.Cancelled, true, nil)
		for _, tc := range []struct{ provider, code string }{{"private-off", "forbidden"}, {"private-unknown", "unknown_provider"}} {
			bad := p
			bad.ProviderID = tc.provider
			if f := callWire(t, main, tc.provider, localipc.OfficialQuotaRead, bad); !matchesCommandError(f, tc.provider, tc.code) {
				t.Fatalf("incorrect admission: %+v", f)
			}
			check(tc.provider, diagnostics.Result(tc.code), false, nil)
		}
		exit := providerapi.OfficialFailure("codex", "process_exit")
		exit.ExitCode = new(int32(17))
		peer := quotaPeer{c, func(i *inspection, p localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, _ quotaEntry) (quotaEntry, error) {
			switch {
			case p.TimeoutMS == 10:
				<-i.ctx.Done()
				return quotaEntry{}, quotaFailure(i.ctx.Err())
			case !p.Refresh:
				return quotaEntry{}, quotaFailure(providerapi.WithFailure(errors.New("private-raw-error"), exit))
			}
			return quotaSample(i, p, 1), nil
		}}.connect(t)
		got := resultWire[localipc.OfficialQuotaReadResult](t, callWire(t, peer, "private-ok", localipc.OfficialQuotaRead, p), "private-ok")
		if got.OfficialQuotaRead.Groups[0].GroupName != "private-group" {
			t.Fatal("lost business result")
		}
		check("private-ok", diagnostics.OK, true, nil)
		p.Refresh = false
		f := callWire(t, peer, "private-failed", localipc.OfficialQuotaRead, p)
		if !reflect.DeepEqual(f, localipc.Error{RequestID: "private-failed", Code: "command_failed", Failure: exit}) {
			t.Fatalf("lost original failure: %+v", f)
		}
		check("private-failed", diagnostics.Failed, true, exit)
		p.TimeoutMS = 10
		if f := callWire(t, peer, "private-timeout", localipc.OfficialQuotaRead, p); !matchesCommandError(f, "private-timeout", "deadline_exceeded") {
			t.Fatalf("unexpected timeout: %+v", f)
		}
		check("private-timeout", diagnostics.DeadlineExceeded, true, nil)
		if *live[len(live)-1].DurationMS < 10 {
			t.Fatal("duration omitted worker time")
		}
		// Account reads stay outside the inspection log, even on a known error.
		account := localipc.OfficialAccountReadParams{ProviderID: "private-missing", ExpectedRevision: p.ExpectedRevision}
		if f := callWire(t, main, "private-account", localipc.OfficialAccountRead, account); !matchesCommandError(f, "private-account", "unknown_provider") {
			t.Fatalf("unexpected account receipt: %+v", f)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl"))
		if err != nil || bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("37.25")) ||
			bytes.Contains(raw, []byte(p.ExpectedRevision)) || bytes.Contains(raw, []byte("request_id")) {
			t.Fatalf("missing or unredacted quota diagnostics: %v", err)
		}
		_, _, again := openDiagnosticsIPC(t, dir)
		q := localipc.LogsQueryParams{LogsFilter: filter}
		page := resultWire[localipc.LogsQueryResult](t, callWire(t, again, "history", localipc.LogsQuery, q), "history").LogsPage
		if len(page.Entries) != len(live)+1 || page.Entries[0].CorrelationID != "" || page.Entries[0].Operation != diagnostics.ProviderProbe ||
			!reflect.DeepEqual(page.Entries[1:], live) || page.IngressDropped != 0 {
			t.Fatal("expected one record per read and identical mixed history after restart")
		}
	})
}

func TestOfficialQuotaLoginTypes(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"work/m","provider":{"work":{"driver":"codex","auth_mode":"local","executable":"codex"}}}`)
	synctest.Test(t, func(t *testing.T) {
		c := startTestCore(t, dir, newTestListener(), memorySQLite(t), memoryFactory)
		p := localipc.OfficialQuotaReadParams{ProviderID: "work", ExpectedRevision: currentView(t, c).SavedRevision, TimeoutMS: 10}
		failure := providerapi.OfficialFailure(codex.ID, "rpc_rejected")
		failure.RPCCode = new(int32(-32001))
		c.officialModels = map[string]*officialModelReport{
			"alias": {product: codex.ID, revision: p.ExpectedRevision, scope: "private-scope", account: agentenv.Account{AuthType: "chatgpt"}},
		}
		for n, step := range []struct {
			authType string
			owner    byte
			timeout  bool
			want     localipc.CommandError
		}{
			{"chatgpt", 1, false, ""},
			{"apiKey", 0, true, "auth_required"},
			{"apiKey", 0, false, "auth_required"},
			{"", 0, false, "auth_required"},
			{"apiKey", 0, false, ""},
			{"apiKey", 0, false, "command_failed"},
			{"chatgpt", 2, false, "auth_required"},
			{"chatgpt", 0, false, ""},
			{"chatgpt", 0, true, "deadline_exceeded"},
			{"gcp", 0, false, "auth_required"},
			{"gcp", 0, false, ""},
			{"amazonBedrock", 0, false, "auth_required"},
			{"chatgpt", 2, false, ""},
			{"chatgpt", 2, false, "command_failed"},
		} {
			result, err := c.readQuota(t.Context(), p, func(i *inspection, p localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, _ quotaEntry) (quotaEntry, error) {
				q := quotaSample(i, p, step.owner)
				q.authType = step.authType
				if step.want == "" {
					return q, nil
				}
				if step.timeout {
					<-i.ctx.Done()
				}
				return q, quotaFailure(providerapi.WithFailure(errors.New("private"), failure))
			})
			stored := c.quotas[p.ProviderID]
			if step.want == "" {
				if err != nil || result.OfficialQuotaRead.State != "ok" || stored.changed || stored.authType != step.authType ||
					(stored.report.Groups != nil) != (step.owner != 0) {
					t.Fatalf("step %d: wrong identity or cache eligibility on success: %v", n, err)
				}
				continue
			}
			if !errors.Is(err, step.want) || stored.changed != (step.want == "auth_required") || stored.report.Groups != nil || result.OfficialQuotaRead.Groups != nil {
				t.Fatalf("step %d: expected %s without a reusable reading, got %v", n, step.want, err)
			}
			if step.want != "deadline_exceeded" && !reflect.DeepEqual(providerapi.FailureOf(err), failure) {
				t.Fatalf("step %d: lost the specific RPC failure", n)
			}
			if step.authType == "apiKey" && c.officialModels["alias"] != nil {
				t.Fatal("quota observation did not revoke the previous login's model report")
			}
		}
	})
}

func TestOfficialQuotaConcurrentLoginChange(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"work/m","provider":{"work":{"driver":"codex","auth_mode":"local","executable":"codex"}}}`)
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	p := localipc.OfficialQuotaReadParams{ProviderID: "work", ExpectedRevision: currentView(t, c).SavedRevision}
	_, err := c.readQuota(t.Context(), p, func(i *inspection, p localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, _ quotaEntry) (quotaEntry, error) {
		return quotaSample(i, p, 1), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.readQuota(t.Context(), p, func(_ *inspection, p localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, old quotaEntry) (quotaEntry, error) {
		// An alias reports a different login after the cache hit but before publication.
		c.configMu.Lock()
		defer c.configMu.Unlock()
		c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, old.scope, agentenv.Account{AuthType: "apiKey"})
		return old, nil
	})
	requireCode(t, err, "auth_required")
	if !c.quotas[p.ProviderID].changed || got.OfficialQuotaRead.Groups != nil {
		t.Fatal("published the old sample after another login was observed")
	}
}

func TestOfficialQuotaIdentityAcrossFailures(t *testing.T) {
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"work/m","provider":{"work":{"driver":"codex","auth_mode":"local","executable":"codex"}}}`)
	synctest.Test(t, func(t *testing.T) {
		c := startTestCore(t, dir, newTestListener(), memorySQLite(t), memoryFactory)
		p := localipc.OfficialQuotaReadParams{ProviderID: "work", ExpectedRevision: currentView(t, c).SavedRevision, Refresh: true, TimeoutMS: 10}
		read := func(next func(*inspection, *quotaEntry) error, want localipc.CommandError) error {
			t.Helper()
			report, err := c.readQuota(t.Context(), p, func(i *inspection, p localipc.OfficialQuotaReadParams, _ providerconfig.InspectionTarget, _ quotaEntry) (quotaEntry, error) {
				entry := quotaSample(i, p, 1)
				err := next(i, &entry)
				return entry, err
			})
			if want == "" {
				if err != nil || report.OfficialQuotaRead.State != "ok" {
					t.Fatalf("lost verified sample: %v", err)
				}
			} else {
				requireCode(t, err, want)
				if report.OfficialQuotaRead.Groups != nil || c.quotas[p.ProviderID].report.Groups != nil {
					t.Fatal("failed refresh returned or preserved a reusable sample")
				}
			}
			return err
		}
		success := func(*inspection, *quotaEntry) error { return nil }
		outage := func(_ *inspection, q *quotaEntry) error {
			*q = quotaEntry{}
			return quotaFailure(errors.New("private network outage"))
		}
		driverFailure := providerapi.OfficialFailure(codex.ID, "process_exit")
		exit := providerapi.WithFailure(errors.New("private exit"), driverFailure)
		for _, tc := range []string{"owner", "installation", "scope", "notification", "signed out", "invalid result", "other login check", "other login type", "other installation check"} {
			read(success, "")
			read(outage, "remote_unavailable")
			read(outage, "remote_unavailable")
			if c.quotas[p.ProviderID].owner != ([32]byte{1}) {
				t.Fatal("lost the previous identity after an outage")
			}
			err := read(func(i *inspection, q *quotaEntry) error {
				switch tc {
				case "owner":
					q.owner = [32]byte{2}
					<-i.ctx.Done()
				case "installation":
					q.installation = "other"
				case "scope":
					q.scope = "other"
				case "notification":
					<-i.ctx.Done()
					return quotaFailure(errors.Join(codex.ErrAccountChanged, exit))
				case "signed out":
					return quotaFailure(providerapi.WithFailure(errors.New("private"), providerapi.OfficialFailure(codex.ID, "not_authenticated")))
				case "invalid result":
					q.owner, q.report.Groups = [32]byte{2}, nil
					return nil
				case "other login check":
					c.configMu.Lock()
					c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, q.scope, agentenv.Account{Owner: [32]byte{2}})
					c.configMu.Unlock()
				case "other login type":
					c.configMu.Lock()
					c.observeModelAccountLocked(codex.ID, p.ExpectedRevision, q.scope, agentenv.Account{AuthType: "apiKey"})
					c.configMu.Unlock()
				case "other installation check":
					c.configMu.Lock()
					c.observeQuotaSourceLocked(p.ProviderID, p.ExpectedRevision, "other", "")
					c.configMu.Unlock()
				}
				return quotaFailure(exit)
			}, "auth_required")
			if tc == "signed out" {
				if got := providerapi.FailureOf(err); got == nil || got.Code != "not_authenticated" {
					t.Fatal("lost verified sign-out")
				}
			} else if tc != "invalid result" && !reflect.DeepEqual(providerapi.FailureOf(err), driverFailure) {
				t.Fatalf("lost driver failure on %s", tc)
			}
		}
		read(success, "")
		read(func(i *inspection, q *quotaEntry) error {
			q.authType, q.owner = "apiKey", [32]byte{}
			i.cancel()
			return quotaFailure(exit)
		}, "cancelled")
		read(outage, "auth_required")
		read(success, "")
		read(func(_ *inspection, q *quotaEntry) error { q.owner = [32]byte{2}; return nil }, "")
		if c.quotas[p.ProviderID].owner != ([32]byte{2}) {
			t.Fatal("a valid new account sample was rejected")
		}
		read(outage, "remote_unavailable")
		read(func(i *inspection, _ *quotaEntry) error {
			_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: p.ExpectedRevision, Ops: []providerconfig.Operation{
				{Op: "put_provider", ProviderID: p.ProviderID, Fields: providerconfig.Fields{"usage_access": false}},
			}})
			if err != nil || i.ctx.Err() != context.Canceled {
				t.Fatalf("revocation did not cancel outstanding quota read: %v", err)
			}
			return quotaFailure(codex.ErrAccountChanged)
		}, "config_conflict")
		if len(c.quotas) != 0 || len(c.quotaQueries) != 0 {
			t.Fatal("revocation retained quota state")
		}
	})
}
