package localipc

import (
	"bytes"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type configTestHost struct{ fakeHost }

func (h *configTestHost) ConfigCatalog(ConfigCatalogParams) (ConfigCatalogResult, error) {
	h.calls.Add(1)
	return ConfigCatalogResult{}, CommandError("config_invalid")
}
func (h *configTestHost) ConfigGet(ConfigGetParams) (ConfigGetResult, error) {
	h.calls.Add(1)
	return ConfigGetResult{}, CommandError("config_invalid")
}
func (h *configTestHost) write() (ConfigWriteResult, error) {
	h.calls.Add(1)
	return ConfigWriteResult{ConfigWrite: ConfigWriteReceipt{SavedRevision: strings.Repeat("a", 64)}}, nil
}
func (h *configTestHost) ConfigInit(ConfigInitParams) (ConfigWriteResult, error)   { return h.write() }
func (h *configTestHost) ConfigApply(ConfigApplyParams) (ConfigWriteResult, error) { return h.write() }
func (h *configTestHost) CredentialSet(CredentialSetParams) (ConfigWriteResult, error) {
	return h.write()
}
func (h *configTestHost) CredentialDelete(CredentialDeleteParams) (ConfigWriteResult, error) {
	return h.write()
}

func sendConfigRaw(t *testing.T, peer net.Conn, id, method, raw string) {
	t.Helper()
	body := fmt.Appendf(nil, `{"kind":"request","instance_id":%q,"method":%q,"request_id":"a","params":%s}`, id, method, raw)
	writePeer(t, peer, framedPayload(body))
}

func TestConfigCapabilitiesBeforeDecoding(t *testing.T) {
	other := []string{GroupCore}
	all := []string{GroupCore, GroupProfiles, GroupDiagnostics}
	for _, tc := range []struct {
		name                string
		server, offer, want []string
	}{
		{"client lacks group", all, other, other},
		{"server lacks group", other, all[:2], other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &configTestHost{}
			s := testServer(t, host, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			client, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: tc.offer})
			if err != nil || !slices.Equal(client.Negotiated().Capabilities, tc.want) {
				t.Fatalf("negotiation: %v", err)
			}
			for _, method := range []string{ConfigGet, ConfigCatalog, ConfigApply, ConfigInit, CredentialSet, CredentialDelete} {
				if slices.Contains(tc.want, Methods[method].Group) {
					continue
				}
				n := wire.written
				if err := client.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || n != wire.written {
					t.Fatalf("ungated send: %v", err)
				}
				sendConfigRaw(t, peer, otherTree, method, "null")
				mustError(t, readPeer(t, peer), "a", "instance_changed")
				sendConfigRaw(t, peer, testInstance, method, "null")
				mustError(t, readPeer(t, peer), "a", "unsupported_command")
			}
			if host.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("unsupported command reached host")
			}
			sendClient(t, client, "a", methodPing, Empty{})
			if got := mustClientRead(t, client); got != (Result{RequestID: "a", Value: Empty{}}) {
				t.Fatal("existing command failed")
			}
		})
	}
}

func TestTurnEffortCatalogRejectsMalformedChoices(t *testing.T) {
	for _, field := range []string{`"efforts":null`, `"EFFORTS":["low"]`, `"efforts":["low","low"]`, `"efforts":["-minimal"]`, `"efforts":[""]`} {
		data := `{"kind":"result","request_id":"catalog","value":{"catalog":{"view":"saved","basis":"saved","main":"work/m","items":[{"provider_id":"work","driver":"claude","model":"work/m",` + field + `}]}}}`
		if _, err := decodeFrame([]byte(data)); err == nil {
			t.Fatalf("invalid catalog effort accepted: %s", field)
		}
	}
}

func TestOfficialEffortCatalogAndDiscovery(t *testing.T) {
	levels := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent", "Future-X_1.2", strings.Repeat("A", 64)}
	for _, product := range []string{"codex", "claude"} {
		model := OfficialModel{ID: "vendor/m", Efforts: levels, DefaultEffort: "medium"}
		if !model.valid(product) || model.valid("antigravity") {
			t.Fatal("wrong discovery driver or level")
		}
		catalog := ConfigCatalogResult{Catalog: CatalogPage{View: "saved", Basis: "saved", Items: []CatalogItem{{ProviderID: "work", Model: "work/vendor/m", Driver: product, Efforts: levels}}}}
		if _, err := EncodeFrame(Result{RequestID: "catalog", Value: catalog}); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"--model", ".bad", "x\n", "medium", strings.Repeat("a", 65)} {
			model.Efforts = append(levels, bad)
			if model.valid(product) {
				t.Fatalf("accepted %q", bad)
			}
		}
		model.Efforts = slices.Clone(levels)
		for n := len(levels); n < 33; n++ {
			model.Efforts = append(model.Efforts, fmt.Sprint(n))
		}
		catalog.Catalog.Items[0].Efforts = model.Efforts
		if _, err := EncodeFrame(Result{RequestID: "catalog", Value: catalog}); err == nil || model.valid(product) {
			t.Fatal("oversized effort list accepted")
		}
	}
}

func TestSupportedEffortsRequireProfiles(t *testing.T) {
	host := &configTestHost{}
	s := testServer(t, host, GroupCore, GroupProfiles)
	for _, grant := range []string{GroupCore} {
		peer, _ := startPeer(t, s, nil)
		client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{grant}})
		if err != nil {
			t.Fatal(err)
		}
		fields := providerconfig.Fields{"supported_efforts": map[string][]string{"v/key": {"low"}}}
		for method, params := range map[string]any{
			ConfigInit:  &ConfigInitParams{ExpectedRevision: "rev", Main: "api/v/key", Provider: providerconfig.NewProvider{ID: "api", Fields: fields}},
			ConfigApply: &ConfigApplyParams{ExpectedRevision: "rev", Ops: []providerconfig.Operation{{Op: "put_provider", ProviderID: "api", Fields: fields}}},
		} {
			if err := client.Send(method, method, params); err != (Error{RequestID: method, Code: "unsupported_command"}) {
				t.Fatal(err)
			}
			writePeer(t, peer, mustEncode(t, Request{InstanceID: testInstance, RequestID: method, Method: method, Params: params}))
			mustError(t, readPeer(t, peer), method, "unsupported_command")
		}
	}
	if len(s.writes) != 0 || host.calls.Load() != 0 {
		t.Fatal("unsupported writes reached the host or registered a receipt")
	}
}

func TestConfigStrictShapesAndPrivateReceipts(t *testing.T) {
	h := &configTestHost{}
	s := testServer(t, h, GroupProfiles)
	open := func() (*Client, net.Conn) {
		peer, _ := startPeer(t, s, nil)
		client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupProfiles}})
		if err != nil {
			t.Fatal(err)
		}
		return client, peer
	}
	for _, tc := range []struct{ method, raw string }{
		{ConfigGet, `{"model_key":"x"}`}, {ConfigGet, `{"Provider_ID":"x"}`},
		{ConfigGet, `{"provider_id":"p","include_budget":true}`}, {ConfigGet, `{"roles":true,"include_budget":true}`},
		{ConfigGet, `{"provider_id":"p","model_key":"m","include_candidates":true}`},
		{ConfigGet, `{"provider_id":"p","model_key":"m","include_budget":false,"include_candidates":true}`},
		{ConfigGet, `{"provider_id":"p","model_key":"m","prefixed_key":true}`},
		{ConfigGet, `{"provider_id":"p","model_key":"m","include_budget":true,"prefixed_key":false}`},
		{ConfigGet, `{"provider_id":"p","model_key":" m","include_budget":true,"prefixed_key":true}`},
		{ConfigCatalog, `{"view":"full"}`}, {ConfigCatalog, `{"view":"saved","view":"running"}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"drop_all"}]}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"set_permissions","fields":{"deny":null}}]}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"set_permissions","fields":{"ask":[1]}}]}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"set_permissions","fields":{"Allow":[]}}]}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"set_permissions","fields":{},"role":"general"}]}`},
		{ConfigApply, `{"expected_revision":"r","ops":[{"op":"put_model","provider_id":"p","model_key":"m","fields":{"id":"x","id":"y"}}]}`},
		{ConfigInit, `{"expected_revision":"r","provider":{"id":"p","fields":{},"extra":1},"main":"p/m"}`},
		{CredentialSet, `{"expected_revision":"r","target":{"field":"apiKey","provider_id":"p"},"key":"X","value":"\ud800"}`},
		{CredentialDelete, `{"expected_revision":"r","target":{"field":"apiKey","provider_id":"p"},"key":"X","value":"secret"}`},
	} {
		_, peer := open()
		sendConfigRaw(t, peer, otherTree, tc.method, tc.raw)
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, tc.method, tc.raw)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("malformed config reached host")
	}
	p := CredentialSetParams{ExpectedRevision: "r", Target: providerconfig.CredentialTarget{ProviderID: "x", Field: "apiKey"}, Key: "KEY", Value: "secret-sentinel"}
	id := strings.Repeat("a", 64)
	for i := 0; i < 2; i++ {
		client, _ := open()
		sendClient(t, client, id, CredentialSet, p)
		if _, ok := mustClientRead(t, client).(Result); !ok {
			t.Fatal("missing credential receipt")
		}
	}
	client, _ := open()
	p.Value = "other"
	sendClient(t, client, id, CredentialSet, p)
	mustError(t, mustClientRead(t, client), id, "request_id_conflict")
	r := storedWrite(t, s, id)
	if h.calls.Load() != 1 || len(r.bytes) > 1024 || bytes.Contains(r.bytes, []byte("secret-sentinel")) || r.detailedBytes != nil {
		t.Fatal("duplicate execution or unsafe receipt")
	}
}

func TestConfigCandidateValidation(t *testing.T) {
	const row = `{"basis":"alias","provider_id":"deepseek","model_id":"deepseek-flash","canonical_id":"deepseek/deepseek-v4.1-flash","context_window":"1048576","max_tokens":"262144"}`
	decode := func(rows string) (any, error) {
		raw := `{"state":"editable","main":"p/custom","saved_revision":"rev","model":{"id":"deepseek-flash"},"provider":{"id":"p","enabled":true,"options":{}},"budget":{"context_window":"32768","max_tokens":"8192","context_source":"fallback","output_source":"fallback","catalog_matched":false},"candidates":` + rows + `}`
		return decodeConfigResult(object{"config": []byte(raw)}, len(raw))
	}
	valid := "[" + row + "]"
	got, err := decode(valid)
	p := ConfigGetParams{ProviderID: "p", ModelKey: "custom", IncludeBudget: true}
	if err != nil || p.configReply().matches(got) {
		t.Fatalf("unexpected candidate reply: %v", err)
	}
	p.IncludeCandidates = true
	if !p.configReply().matches(got) {
		t.Fatal("candidate opt-in ignored")
	}
	for _, bad := range []string{"null", "[]", "[null]", "[" + row + "," + row + "]",
		strings.Replace(valid, "262144", "262145", 1), strings.Replace(valid, `"1048576"`, `1048576`, 1),
		strings.Replace(valid, "deepseek-flash", "sk-example-credential", 1), strings.Replace(valid, `"basis"`, `"url":"extra","basis"`, 1)} {
		if _, err := decode(bad); err == nil {
			t.Fatal("accepted malformed candidates", bad)
		}
	}
}
