package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var inspectionCaps = []string{ProviderProbe, ProviderModelsDiscover, ModelMetadataRefresh, OfficialCLICheck}

func TestInspectionCorrelationVectorAndScope(t *testing.T) {
	const instance = "0123456789abcdef0123456789abcdef"
	const ticket = "ticket-1.A:B"
	const want = "5d09eff3b7755385d1093ca5c83561d7"
	id := func(host, method, request string) string {
		return InspectionCorrelationID(inspectionContext(t.Context(), host, method, request))
	}
	if id(instance, OfficialQuotaRead, ticket) != want || id(instance, OfficialQuotaRead, ticket+"2") == want ||
		id(strings.Repeat("a", 32), OfficialQuotaRead, ticket) == want || InspectionCorrelationID(t.Context()) != "" {
		t.Fatal("correlation does not bind the original inspection envelope")
	}
	for _, method := range []string{ProviderProbe, ProviderModelsDiscover, PresetModelsDiscover, OfficialCLICheck, OfficialSetupCheck, OfficialModelsDiscover, ACPInspect} {
		if got := id(instance, method, ticket); got == want || !hexIDPattern.MatchString(got) {
			t.Fatalf("invalid correlation for %s", method)
		}
	}
	for _, method := range []string{OfficialAccountRead, OfficialCLIUpdateApply, OfficialCLIUpdatePreview, ModelMetadataRefresh, ConfigApply} {
		if id(instance, method, ticket) != "" {
			t.Fatalf("unexpected correlation for %s", method)
		}
	}
}

type inspectionTestHost struct {
	rulesTestHost
	onCall func(context.Context, any) error
}

func (*inspectionTestHost) LatestRootID(context.Context, LatestRootParams) (LatestRootResult, error) {
	return LatestRootResult{RootID: testTree}, nil
}

func (*inspectionTestHost) RootView(RootViewParams) (RootViewResult, error) {
	return testRootView(), nil
}

func (h *inspectionTestHost) inspect(ctx context.Context, p any) error {
	h.calls.Add(1)
	if h.onCall != nil {
		return h.onCall(ctx, p)
	}
	return nil
}

var inspected = InspectionSource{ProviderID: "p", SavedRevision: "r", CheckedAt: testAt}

func (h *inspectionTestHost) ProviderProbe(ctx context.Context, p ProviderProbeParams) (ProviderProbeResult, error) {
	return ProviderProbeResult{ProviderProbeReport{
		InspectionSource: inspected,
		Config:           ProbeObservation{State: "failed", Reason: "credential_unavailable", CheckedAt: new(testAt)},
		Executable:       ProbeObservation{State: "unsupported"},
		Network:          ProbeObservation{State: "unknown"}, Auth: ProbeObservation{State: "unknown"},
	}}, h.inspect(ctx, p)
}

func (h *inspectionTestHost) ProviderModelsDiscover(ctx context.Context, p ProviderModelsDiscoverParams) (ProviderModelsDiscoverResult, error) {
	return ProviderModelsDiscoverResult{ProviderModelsDiscoverReport{InspectionSource: inspected, State: "complete"}}, h.inspect(ctx, p)
}

func (h *inspectionTestHost) ModelMetadataRefresh(ctx context.Context, p ModelMetadataRefreshParams) (ModelMetadataRefreshResult, error) {
	return ModelMetadataRefreshResult{ModelMetadataRefreshReport{
		CheckedAt: testAt, ModelCount: 12, Cache: "unchanged", EffectiveFor: "none", Reason: "catalog_too_small",
	}}, h.inspect(ctx, p)
}

func (h *inspectionTestHost) OfficialCLICheck(ctx context.Context, p OfficialCLICheckParams) (OfficialCLICheckResult, error) {
	return OfficialCLICheckResult{OfficialCLICheckReport{
		InspectionSource: inspected, Product: "codex", VerifiedVersion: "0.171.0", Compatibility: "unknown",
		Local: LocalCLI{State: "missing", SHA256: "not_applicable"}, Upstream: UpstreamCLI{State: "not_checked"},
	}}, h.inspect(ctx, p)
}

func inspectionClient(t *testing.T, s *Server, caps ...string) (*Client, net.Conn) {
	t.Helper()
	peer, _ := startPeer(t, s, nil)
	c, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	return c, peer
}

func TestInspectionNegotiationBeforeParams(t *testing.T) {
	for _, method := range []string{GroupInspection} {
		if _, err := NewServer(testInstance, ModePersistent, []string{method}, struct{ Host }{}, ipcTestStore(t)); err == nil {
			t.Fatalf("%s advertised without its host", method)
		}
	}
	other := []string{GroupCore}
	all := []string{GroupCore, GroupInspection, GroupDiagnostics}
	for _, tc := range []struct {
		name                string
		server, offer, want []string
	}{
		{"client lacks group", all, other, other},
		{"server lacks group", other, all[:2], other},
		{"diagnostics only", all, []string{GroupDiagnostics}, []string{GroupDiagnostics}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &inspectionTestHost{}
			s := testServer(t, host, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			if ack := c.Negotiated(); ack.Minor != ProtocolMinor || !slices.Equal(ack.Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("unexpected negotiation: %+v", ack)
			}
			for _, method := range inspectionCaps {
				if slices.Contains(tc.want, GroupInspection) {
					continue
				}
				before := wire.written
				if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("%s was not gated before encoding: %v", method, err)
				}
				for _, raw := range []string{`null`, `[]`, `{"provider_id":"p","provider_id":"q"}`} {
					sendConfigRaw(t, peer, otherTree, method, raw)
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					sendConfigRaw(t, peer, testInstance, method, raw)
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
			}
			mustPing(t, c)
			if host.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejected checks reached the host or write receipts")
			}
		})
	}
}

func TestInspectionStrictParams(t *testing.T) {
	host := &inspectionTestHost{}
	s := testServer(t, host, GroupCore, GroupInspection)
	for _, tc := range []struct{ method, raw string }{
		{ProviderProbe, `{}`}, {ProviderProbe, `{"provider_id":"p","scope":"other"}`},
		{ProviderProbe, `{"provider_id":"p","scope":null}`}, {ProviderProbe, `{"provider_id":"p","scope":""}`},
		{ProviderProbe, `{"provider_id":"p","base_url":"https://example.invalid"}`},
		{ProviderProbe, `{"provider_id":"p","timeout_ms":30001}`}, {ProviderProbe, `{"provider_id":"p","timeout_ms":0}`},
		{ProviderModelsDiscover, `{"provider_id":"p","headers":{"Authorization":"secret"}}`},
		{ProviderModelsDiscover, `{"provider_id":"p","api_key":"secret"}`}, {ProviderModelsDiscover, `{"provider_id":"p","scope":"remote"}`},
		{ProviderModelsDiscover, `{"provider_id":"p","expected_revision":null}`}, {ProviderModelsDiscover, `{"provider_id":"p","expected_revision":""}`},
		{ProviderModelsDiscover, `{"provider_id":"https://example.invalid"}`}, {ProviderModelsDiscover, `{"provider_id":"\ud800"}`},
		{ProviderModelsDiscover, `{"provider_id":"p","timeout_ms":0.5}`}, {ProviderModelsDiscover, `{"provider_id":"p","timeout_ms":"1"}`},
		{ModelMetadataRefresh, `null`}, {ModelMetadataRefresh, `[]`}, {ModelMetadataRefresh, `{"provider_id":"p"}`},
		{ModelMetadataRefresh, `{"expected_revision":"r"}`}, {ModelMetadataRefresh, `{"url":"https://example.invalid"}`},
		{ModelMetadataRefresh, `{"timeout_ms":null}`}, {ModelMetadataRefresh, `{"timeout_ms":1,"timeout_ms":2}`},
		{OfficialCLICheck, `{"provider_id":"p","check_upstream":null}`}, {OfficialCLICheck, `{"provider_id":"p","check_upstream":1}`},
		{OfficialCLICheck, `{"provider_id":"p","executable":"other"}`}, {OfficialCLICheck, `{"provider_id":"p","timeout_ms":-1}`},
		{OfficialCLICheck, `{"provider_id":""}`}, {OfficialCLICheck, `{"Provider_ID":"p"}`},
	} {
		_, peer := inspectionClient(t, s, GroupInspection)
		sendConfigRaw(t, peer, otherTree, tc.method, tc.raw)
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, tc.method, tc.raw)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	if host.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("malformed checks reached the host or write receipts")
	}
	for _, p := range []any{ProviderProbeParams{ProviderID: "p", Scope: "other"}, &ProviderProbeParams{ProviderID: "p", TimeoutMS: 30001},
		ProviderModelsDiscoverParams{ProviderID: "p"}, (*ProviderProbeParams)(nil), json.RawMessage(`{"provider_id":"p"}`)} {
		requireRejectedFrame(t, Request{InstanceID: testInstance, RequestID: "a", Method: ProviderProbe, Params: p}, func(err error) bool { return err != nil })
	}
	requireInvalidFrameUTF8(t, Request{InstanceID: testInstance, RequestID: "a", Method: OfficialCLICheck, Params: OfficialCLICheckParams{ProviderID: "p", ExpectedRevision: "\xff"}})
}

func TestInspectionTypedDispatchAndNoReplay(t *testing.T) {
	calls := make(chan any, 1)
	host := &inspectionTestHost{onCall: func(ctx context.Context, p any) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing inspection deadline")
		}
		calls <- p
		return nil
	}}
	s := testServer(t, host, GroupCore, GroupInspection)
	for _, tc := range []struct {
		method       string
		params, want any
	}{
		{ProviderProbe, ProviderProbeParams{ProviderID: "p"}, ProviderProbeParams{ProviderID: "p", Scope: "local", TimeoutMS: 10000}},
		{ProviderModelsDiscover, ProviderModelsDiscoverParams{ProviderID: "p"}, ProviderModelsDiscoverParams{ProviderID: "p", TimeoutMS: 10000}},
		{ModelMetadataRefresh, ModelMetadataRefreshParams{}, ModelMetadataRefreshParams{TimeoutMS: 10000}},
		{OfficialCLICheck, OfficialCLICheckParams{ProviderID: "p"}, OfficialCLICheckParams{ProviderID: "p", TimeoutMS: 10000}},
	} {
		c, _ := inspectionClient(t, s, GroupInspection)
		for range 2 {
			sendClient(t, c, "same-id", tc.method, tc.params)
			got, ok := mustClientRead(t, c).(Result)
			if !ok || got.RequestID != "same-id" || awaitValue(t, calls) != tc.want {
				t.Fatalf("unexpected %s dispatch: %+v", tc.method, got)
			}
			wire := mustEncode(t, got)
			if !bytes.Contains(wire, []byte(`"value":{"`+tc.method+`":{`)) || !bytes.Contains(wire, []byte(`"checked_at":"`+testAt+`"`)) {
				t.Fatalf("incorrect result wrapper: %s", wire)
			}
			switch r := got.Value.(type) {
			case ProviderProbeResult:
				if r.ProviderProbe.Config.Reason != "credential_unavailable" || r.ProviderProbe.Network.CheckedAt != nil {
					t.Fatalf("probe observations: %+v", r)
				}
			case ProviderModelsDiscoverResult:
				if ids := r.ProviderModelsDiscover.IDs; ids == nil || len(ids) != 0 {
					t.Fatal("empty list lost")
				}
			case ModelMetadataRefreshResult:
				if r.ModelMetadataRefresh.Reason != "catalog_too_small" {
					t.Fatal("missing refresh reason")
				}
			case OfficialCLICheckResult:
				if r.OfficialCLICheck.Upstream.CheckedAt != nil || r.OfficialCLICheck.UpdateAvailable != nil {
					t.Fatal("unchecked upstream reported a version comparison")
				}
			default:
				t.Fatalf("unexpected result type %T", r)
			}
		}
	}
	if len(s.writes) != 0 || host.calls.Load() != 8 {
		t.Fatal("inspection was retained or replayed")
	}
}

func TestInspectionExplicitOptions(t *testing.T) {
	for method, forms := range map[string][2]any{
		ProviderProbe:          outboundForms(ProviderProbeParams{ProviderID: "p", Scope: "remote", ExpectedRevision: "r", TimeoutMS: 1}),
		ProviderModelsDiscover: outboundForms(ProviderModelsDiscoverParams{ProviderID: "p", ExpectedRevision: "r", TimeoutMS: 10000}),
		ModelMetadataRefresh:   outboundForms(ModelMetadataRefreshParams{TimeoutMS: 1}),
		OfficialCLICheck:       outboundForms(OfficialCLICheckParams{ProviderID: "p", ExpectedRevision: "r", CheckUpstream: true, TimeoutMS: 10000}),
	} {
		want := Request{InstanceID: testInstance, RequestID: "a", Method: method, Params: forms[0]}
		requireFrameRoundTrip(t, want, want)
		ptr := want
		ptr.Params = forms[1]
		requireFrameRoundTrip(t, ptr, want)
	}
}

func TestInspectionStrictResults(t *testing.T) {
	cli := OfficialCLICheckReport{
		InspectionSource: inspected, Product: "kimi-code", VerifiedVersion: "2.9.1", Compatibility: "verified",
		Local:    LocalCLI{State: "detected", Version: "2.9.1", SHA256: "match", Verification: "known_sha256"},
		Upstream: UpstreamCLI{State: "available", Version: "2.9.1", CheckedAt: new(testAt)}, UpdateAvailable: new(false),
	}
	for _, forms := range [][2]any{
		outboundForms(OfficialCLICheckResult{cli}),
		outboundForms(ProviderModelsDiscoverResult{ProviderModelsDiscoverReport{InspectionSource: inspected, State: "truncated", IDs: []string{"Vendor/Model", "name:latest", "vendor/model"}}}),
		outboundForms(ModelMetadataRefreshResult{ModelMetadataRefreshReport{CheckedAt: testAt, ModelCount: 5000, Cache: "stored", EffectiveFor: "next_snapshot"}}),
	} {
		for _, value := range forms {
			raw := mustEncode(t, Result{RequestID: "a", Value: value})
			got := mustRead(t, bytes.NewReader(raw)).(Result)
			if !reflect.DeepEqual(got.Value, forms[0]) {
				t.Fatalf("result changed: %#v", got)
			}
		}
	}
	const source = `"provider_id":"p","saved_revision":"r","checked_at":"` + testAt + `",`
	const list = `"provider_models_discover":{` + source + `"state":"complete",`
	const obs = `{"state":"unknown","checked_at":null}`
	const probe = `"provider_probe":{` + source + `"config":` + obs + `,"network":` + obs + `,"auth":` + obs + `,"executable":`
	const check = `"official_cli_check":{` + source + `"product":"codex","verified_version":"0.171.0","compatibility":"unknown","local":{"state":"missing","sha256":"not_applicable"},`
	for _, invalid := range []string{
		list + `"ids":null}`, list + `"ids":[null]}`, list + `"ids":["a","a"]}`, list + `"ids":["https://example.invalid"]}`,
		list + `"ids":["DATA:text/plain,secret"]}`, list + `"ids":["file:private"]}`,
		list + `"ids":[],"ids":[]}`, list + `"ids":[],"reason":"secret-sentinel"}`, list + `"ids":[]},"other":{}`,
		strings.Replace(list, testAt, "2026-01-01T00:00:00+01:00", 1) + `"ids":[]}`,
		probe + `{"state":"unknown"}}`, probe + `{"state":"ok","checked_at":null}}`,
		probe + `{"state":"unknown","Checked_At":null}}`, probe + `{"state":"invalid","checked_at":null}}`,
		`"model_metadata_refresh":{"checked_at":"` + testAt + `","model_count":3,"cache":"stored","effective_for":"none"}`,
		check + `"upstream":{"state":"not_checked","checked_at":null}}`,
		check + `"upstream":{"state":"not_checked","checked_at":null},"update_available":false}`,
		check + `"upstream":{"state":"not_checked","checked_at":null,"url":"secret"},"update_available":null}`,
		check + `"upstream":{"state":"not_checked","checked_at":null},"update_available":"true"}`,
	} {
		if _, err := decodeFrame([]byte(`{"kind":"result","request_id":"a","value":{` + invalid + `}}`)); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestInspectionVerificationBindsSourceToProductAndState(t *testing.T) {
	for _, tc := range []struct {
		product, state, digest, verification, compatibility string
		valid                                               bool
	}{
		{"codex", "detected", "match", "known_sha256", "verified", true},
		{"claude", "detected", "match", "windows_signature", "verified", runtime.GOOS == "windows"},
		{"antigravity", "detected", "match", "windows_signature", "verified", runtime.GOOS == "windows"},
		{"kimi-code", "detected", "match", "windows_signature", "verified", false},
		{"codex", "detected", "match", "", "verified", false},
		{"codex", "detected", "match", "private-marker", "verified", false},
		{"codex", "detected", "match", "read_failed", "verified", false},
		{"codex", "detected", "not_applicable", "", "unknown", true},
		{"codex", "detected", "not_applicable", "", "verified", false},
		{"codex", "detected", "not_applicable", "known_sha256", "verified", false},
		{"codex", "unknown", "unknown", "read_failed", "unknown", true},
		{"codex", "unknown", "mismatch", "read_failed", "unknown", false},
		{"codex", "missing", "unknown", "known_sha256", "unknown", false},
		{"codex", "unsafe", "unknown", "windows_signature", "unknown", false},
	} {
		local := LocalCLI{State: tc.state, SHA256: tc.digest, Verification: tc.verification}
		if local.State == "detected" {
			local.Version = "2.9.1"
		}
		check := OfficialCLICheckReport{InspectionSource: inspected, Product: tc.product, Local: local,
			VerifiedVersion: "2.9.1", Compatibility: tc.compatibility, Upstream: UpstreamCLI{State: "not_checked"}}
		_, err := EncodeFrame(Result{RequestID: "a", Value: OfficialCLICheckResult{check}})
		if (err == nil) != tc.valid {
			t.Errorf("saved: %+v: %v", tc, err)
		}
		if ValidOfficialSetupProduct(tc.product) {
			setup := OfficialSetupCheckReport{CheckedAt: testAt, Product: tc.product, Local: local,
				VerifiedVersion: check.VerifiedVersion, Policy: "unchecked"}
			if tc.state == "detected" {
				setup.Policy = "compatible"
			}
			_, err := EncodeFrame(Result{RequestID: "a", Value: OfficialSetupCheckResult{setup}})
			if (err == nil) != (tc.valid && tc.digest != "not_applicable") {
				t.Errorf("setup: %+v: %v", tc, err)
			}
		}
	}
}

func TestInspectionDisconnectCancelsOnlyItsConnection(t *testing.T) {
	arrived, stopped := make(chan any, 4), make(chan error, 4)
	host := &inspectionTestHost{onCall: func(ctx context.Context, p any) error {
		arrived <- p
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}}
	s := testServer(t, host, GroupCore, GroupInspection)
	seedAt(t, s, 0)
	main, _ := inspectionClient(t, s, GroupCore)
	sendClient(t, main, "run", methodStartTurn, StartTurnParams{Workspace: ".", Input: "active"})
	if _, ok := mustClientRead(t, main).(Result); !ok {
		t.Fatal("start failed")
	}
	cursor := subscribeClient(t, main, "sub", testTree, 0)
	mustSubscribeResult(t, main, cursor, "replay", 0)
	short, _ := inspectionClient(t, s, GroupInspection)
	for method, params := range map[string]any{
		ProviderProbe:          ProviderProbeParams{ProviderID: "p", Scope: "local", TimeoutMS: 10000},
		ProviderModelsDiscover: ProviderModelsDiscoverParams{ProviderID: "q", TimeoutMS: 10000},
		ModelMetadataRefresh:   ModelMetadataRefreshParams{TimeoutMS: 10000},
		OfficialCLICheck:       OfficialCLICheckParams{ProviderID: "r", TimeoutMS: 10000},
	} {
		sendClient(t, short, method, method, params)
		if got := awaitValue(t, arrived); got != params {
			t.Fatalf("params = %#v", got)
		}
	}
	mustPing(t, short)
	publishAt(t, s, 1)
	mustEvent(t, main, cursor, 1)
	_ = short.Close()
	for range 4 {
		if err := awaitValue(t, stopped); !errors.Is(err, context.Canceled) {
			t.Fatalf("disconnect: %v", err)
		}
	}
	publishAt(t, s, 2)
	mustEvent(t, main, cursor, 2)
	if host.cancels.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("inspection changed active run or write receipts")
	}
}

func TestInspectionDeadlineAndErrorPrivacy(t *testing.T) {
	const secret = "secret-sentinel"
	for _, tc := range []struct {
		err  error
		code string
	}{
		{nil, "deadline_exceeded"}, {context.Canceled, "cancelled"},
		{errors.New(secret), "command_failed"}, {CommandError(secret), "command_failed"},
		{fmt.Errorf("%w: %s", CommandError("inspection_busy"), secret), "inspection_busy"},
		{testRulesDetail{CommandError("config_conflict"), secret}, "config_conflict"},
		{CommandError("unknown_provider"), "unknown_provider"}, {CommandError("core_closing"), "core_closing"},
	} {
		host := &inspectionTestHost{onCall: func(ctx context.Context, _ any) error {
			if tc.err != nil {
				return tc.err
			}
			<-ctx.Done()
			return ctx.Err()
		}}
		s := testServer(t, host, GroupCore, GroupInspection)
		c, _ := inspectionClient(t, s, GroupCore, GroupInspection)
		sendClient(t, c, "a", ProviderModelsDiscover, ProviderModelsDiscoverParams{ProviderID: "p", TimeoutMS: 1})
		got := mustError(t, mustClientRead(t, c), "a", tc.code)
		if got.Detail != "" || bytes.Contains(mustEncode(t, got), []byte(secret)) {
			t.Fatal("inspection leaked a diagnostic")
		}
		mustPing(t, c)
	}
}
