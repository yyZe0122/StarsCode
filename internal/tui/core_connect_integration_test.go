package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/core"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func connectOfflineModel(t *testing.T, server *core.Core) *coreModel {
	t.Helper()
	ctx := tuiTestContext(t)
	conn, err := endpoint.Dial(ctx, server.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	// Allow only profiles requests on the test connection, even if a key falls through to chat.
	wire := tuiWire{Conn: conn, write: func(frame localipc.Frame) bool {
		req, ok := frame.(localipc.Request)
		return !ok || localipc.Methods[req.Method].Group == localipc.GroupProfiles
	}}
	client, err := coreclient.Open(ctx, wire, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := tuiTestModel(t, ctx, CoreConfig{Client: client, ConfigDir: server.Endpoint().ConfigDir(), Workspace: t.TempDir(), Persistent: true})
	m.Init()
	return m
}

func TestCoreConnectOfflineRoundTrip(t *testing.T) {
	for _, tc := range []struct{ product, driver string }{{"openai", "native"}, {"codex", "codex"}} {
		t.Run(tc.product, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			t.Setenv("STARSCODE_HOME", home)
			t.Setenv("CODEX_HOME", t.TempDir())
			if err := providerconfig.CreateHome(home); err != nil {
				t.Fatal(err)
			}
			server, err := core.Start(t.Context(), home)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := server.Close(); err != nil {
					t.Error(err)
				}
			})
			m := connectOfflineModel(t, server)
			main := tc.product + "/offline/first"
			add := func(id, model, state string) string {
				t.Helper()
				tuiStep(t, m, tuiSelectionSlash(m, "/model add "+tc.product))
				p := m.connect.panel
				if p.view.State != state || p.form.id != id {
					t.Fatalf("opening %s: state=%q id=%q %s", id, p.view.State, p.form.id, p.note)
				}
				if tc.driver == "native" {
					connectEnter(t, m, "password", connectFixtureKey+"-"+id)
				}
				connectEnter(t, m, "manual", model)
				reply := (<-confirmConnect(t, m)).(coreConnectMsg)
				m.Update(reply)
				selected := m.selections[""].model
				if m.connectActive() || selected == nil || selected.driverID != tc.driver || selected.ref != id+"/"+model {
					t.Fatalf("saving %s via %s: %s", id, reply.outcome.method, p.note)
				}
				return reply.outcome.revision
			}
			add(tc.product, "offline/first", "missing")

			// Leave an edit open on a second connection while the first adds an instance.
			stale := connectOfflineModel(t, server)
			tuiStep(t, stale, tuiSelectionSlash(stale, "/model manage"))
			tuiStep(t, stale, tuiPress(stale, tea.KeyEnter))
			connectEnter(t, stale, "manual", "offline/stale")
			revision := add(tc.product+"-2", "offline/second", "editable")
			stale.Update(<-confirmConnect(t, stale))
			if !stale.connectActive() || !strings.Contains(stale.connect.panel.note, "冲突") || stale.selections[""].model != nil {
				t.Fatal("stale configuration edit was not rejected")
			}

			catalog, err := m.client.ConfigCatalog(m.ctx, localipc.ConfigCatalogParams{View: "saved"})
			if err != nil || catalog.Catalog.Main != main || len(catalog.Catalog.Items) != 2 {
				t.Fatalf("saved catalog: main=%q items=%d err=%v", catalog.Catalog.Main, len(catalog.Catalog.Items), err)
			}
			raw, err := os.ReadFile(filepath.Join(home, providerconfig.Filename))
			if err != nil || strings.Contains(string(raw), connectFixtureKey) {
				t.Fatalf("expected a readable configuration without literal credentials: %v", err)
			}
			env, err := providerconfig.LoadEnvFromConfigDir(home)
			if err != nil {
				t.Fatal(err)
			}
			for id, model := range map[string]string{tc.product: "offline/first", tc.product + "-2": "offline/second"} {
				if !slices.ContainsFunc(catalog.Catalog.Items, func(item localipc.CatalogItem) bool {
					return item.Enabled && item.ProviderID == id && item.Driver == tc.driver && item.Model == id+"/"+model
				}) {
					t.Fatalf("missing catalog entry for %s/%s", id, model)
				}
				result, err := m.client.ConfigGet(m.ctx, localipc.ConfigGetParams{ProviderID: id, ModelKey: model})
				v := result.Config
				p := v.Provider
				if err != nil || v.SavedRevision != revision || v.Main != main || v.State != "editable" || v.Failure != nil || p == nil || p.ID != id {
					t.Fatalf("config_get %s: state=%q main=%q err=%v", id, v.State, v.Main, err)
				}
				if tc.driver == "codex" {
					if p.Driver != "codex" || p.Executable != "codex" || p.AuthMode != "local" || !slices.Equal(p.ModelIDs, []string{model}) {
						t.Fatalf("wrong local Codex declaration for %s", id)
					}
					continue
				}
				if v.Model == nil || p.Protocol != providerconfig.ProtocolOpenAIResponses || p.Options == nil || p.Options.BaseURL != "https://api.openai.com" {
					t.Fatalf("wrong Native preset or model key for %s", id)
				}
				cred := p.Options.APIKey
				if cred.Source != "env" || !cred.LocalSet || cred.ProcessOverride ||
					!strings.Contains(string(raw), "{env:"+cred.Key+"}") || env[cred.Key] != connectFixtureKey+"-"+id {
					t.Fatalf("wrong local credential for %s", id)
				}
			}
		})
	}
}
