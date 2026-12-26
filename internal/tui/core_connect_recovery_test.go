package tui

import (
	"context"
	"net"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// The IPC server records the actual write receipt before tuiServePipe drops
// its reply. Only the saved provider and credential state are simulated.
type connectRecoveryHost struct {
	tuiHost
	view localipc.ConfigView
}

func (h *connectRecoveryHost) ConfigInit(p localipc.ConfigInitParams) (localipc.ConfigWriteResult, error) {
	opts := p.Provider.Fields["options"].(providerconfig.Fields)
	key := strings.TrimSuffix(strings.TrimPrefix(opts["apiKey"].(string), "{env:"), "}")
	h.view = connectFixtureView("editable", "b")
	h.view.Main = p.Main
	h.view.Provider = &providerconfig.ProviderView{Enabled: true, ID: p.Provider.ID, Protocol: "openai-responses",
		Options: &providerconfig.OptionsView{BaseURL: opts["baseURL"].(string), APIKey: providerconfig.CredentialView{Source: "env", Key: key}}}
	return connectReceipt(h.view.SavedRevision), nil
}

func (h *connectRecoveryHost) CredentialSet(localipc.CredentialSetParams) (localipc.ConfigWriteResult, error) {
	h.view.Provider.Options.APIKey.LocalSet = true
	h.view.SavedRevision = strings.Repeat("c", 64)
	return connectReceipt(h.view.SavedRevision), nil
}

func (h *connectRecoveryHost) ConfigGet(p localipc.ConfigGetParams) (localipc.ConfigGetResult, error) {
	view := h.view
	if p.ProviderID == "" {
		view.Provider = nil
	}
	return localipc.ConfigGetResult{Config: view}, nil
}

func (h *connectRecoveryHost) ConfigCatalog(localipc.ConfigCatalogParams) (localipc.ConfigCatalogResult, error) {
	item := localipc.CatalogItem{Enabled: true, ProviderID: h.view.Provider.ID, Driver: "native", Model: h.view.Main}
	return localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "saved", Basis: "saved", Main: h.view.Main, Items: []localipc.CatalogItem{item}}}, nil
}

func droppedConnectInit(t *testing.T) (*coreModel, *localipc.Server, chan localipc.Request) {
	t.Helper()
	ctx := tuiTestContext(t)
	host := &connectRecoveryHost{view: connectFixtureView("missing", "a")}
	host.root = tuiRoot(tuiTreeA, tuiRun1, "running", "seed", 1, 3)
	server, err := localipc.NewServer(tuiInstance, localipc.ModePersistent, []string{localipc.GroupCore, localipc.GroupProfiles}, host, ipcTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan localipc.Request, 24)
	main := tuiServePipe(t, ctx, server, requests, localipc.ConfigInit)
	replacement := tuiServePipe(t, ctx, server, requests, "")
	dial := func(context.Context) (net.Conn, error) { return replacement, nil }
	client, err := coreclient.Open(ctx, main, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupProfiles},
	}, dial)
	if err != nil {
		t.Fatal(err)
	}
	cfg := tuiConfig(t, client, CoreTarget{}, dial)
	cfg.FirstSetup = true
	m := tuiTestModel(t, ctx, cfg)
	tuiStep(t, m, m.Init())
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	for _, row := range m.connect.panel.options() {
		if row.value == "openai" {
			break
		}
		tuiPress(m, tea.KeyDown)
	}
	tuiPress(m, tea.KeyEnter)
	m.input.SetValue("draft")
	connectEnter(t, m, "password", connectFixtureKey)
	connectEnter(t, m, "manual", "chat")
	m.Update(<-confirmConnect(t, m))
	write := tuiRecorded(t, ctx, requests, localipc.ConfigInit)
	original := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: write.RequestID, Method: localipc.ConfigInit}
	p := m.connect.panel
	if write.InstanceID != tuiInstance || m.connect.pending == nil || m.connect.pending.query != original ||
		p.password.text != "" || p.page != "receipt" || len(requests) != 0 || !client.Disconnected() {
		t.Fatal("lost the original write, retained the key or resumed without confirmation")
	}
	return m, server, requests
}

func TestCoreConnectDisconnectedReceiptRepairsCredential(t *testing.T) {
	m, _, requests := droppedConnectInit(t)
	ctx, p, client, original := m.ctx, m.connect.panel, m.client, m.connect.pending.query
	if tuiStep(t, m, tuiPress(m, tea.KeyEnter)) != nil {
		t.Fatal("checking a receipt scheduled another action")
	}
	query := tuiRecorded(t, ctx, requests, localipc.GetCommandReceipt)
	if query.InstanceID != tuiInstance || query.RequestID == original.RequestID || query.Params != original {
		t.Fatal("receipt lookup changed the original Core, method or request ID")
	}
	tuiRecorded(t, ctx, requests, localipc.ConfigCatalog)
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	if len(requests) != 0 || m.connect.pending != nil || !p.repair || p.password.text != "" || m.selections[""].model != nil {
		t.Fatal("checking a configuration receipt must stop for a new credential")
	}
	connectEnter(t, m, "password", connectFixtureKey+"-reentered")
	m.Update(<-confirmConnect(t, m))
	if m.connectActive() || m.connect.pending != nil || m.client == client || p.client != m.client || !m.readyToWrite() {
		t.Fatalf("the panel and main connection did not recover: %s", p.note)
	}
	tuiRecorded(t, ctx, requests, localipc.ConfigCatalog)
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	set := tuiRecorded(t, ctx, requests, localipc.CredentialSet)
	key := set.Params.(localipc.CredentialSetParams)
	if set.InstanceID != tuiInstance || set.RequestID == original.RequestID || key.ExpectedRevision != strings.Repeat("b", 64) ||
		key.Target.ProviderID != "openai" || key.Key != p.form.env || key.Value != connectFixtureKey+"-reentered" {
		t.Fatal("credential write did not match the saved revision, target and new key")
	}
	tuiRecorded(t, ctx, requests, localipc.ConfigCatalog)
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	if s := m.selections[""].model; s == nil || s.ref != "openai/chat" || m.input.Value() != "draft" {
		t.Fatal("credential repair did not preserve the original draft and stage the selection")
	}
	tuiStep(t, m, tuiSelectionSlash(m, "/model manage"))
	tuiStep(t, m, tuiPress(m, tea.KeyEnter))
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	tuiRecorded(t, ctx, requests, localipc.ConfigCatalog)
	tuiRecorded(t, ctx, requests, localipc.ConfigGet)
	got := m.connect.panel.form.original
	if got == nil || got.ID != "openai" || !got.Options.APIKey.LocalSet || len(requests) != 0 {
		t.Fatal("reopening management lost the saved key, repeated a write or sent chat")
	}
}

func TestCoreConnectRecoveryRejectsStaleConnections(t *testing.T) {
	for _, scenario := range []string{"lost profiles", "changed Core", "switched panel", "disconnected again", "exit before update"} {
		t.Run(scenario, func(t *testing.T) {
			m, _, requests := droppedConnectInit(t)
			client, original := m.client, m.connect.pending.query
			if scenario == "lost profiles" || scenario == "changed Core" {
				id, caps := tuiInstance, []string{localipc.GroupCore}
				if scenario == "changed Core" {
					id, caps = tuiRestarted, append(caps, localipc.GroupProfiles)
				}
				server, err := localipc.NewServer(id, localipc.ModePersistent, caps, &tuiHost{}, ipcTestStore(t))
				if err != nil {
					t.Fatal(err)
				}
				conn := tuiServePipe(t, m.ctx, server, requests, "")
				m.cfg.Redial = func(context.Context) (net.Conn, error) { return conn, nil }
			}
			check := tuiPress(m, tea.KeyEnter)().(*coreWork)
			next := check.result.client
			if next == nil {
				t.Fatal("expected a negotiated receipt connection")
			}
			switch scenario {
			case "switched panel":
				tuiPress(m, tea.KeyEscape)
				if m.openConnect("", true) != nil {
					t.Fatal("new panel bypassed the original lock")
				}
			case "disconnected again":
				_ = next.Close()
			case "lost profiles", "changed Core":
				if len(requests) != 0 {
					t.Fatal("queried a different or unauthorized Core")
				}
			}
			if scenario == "exit before update" {
				_ = m.close()
			} else {
				m.Update(check)
			}
			if !next.Disconnected() || m.client != client || m.connect.pending == nil ||
				m.connect.pending.query != original || m.connect.pending.job != nil || len(m.selections) != 0 {
				t.Fatal("stale receipt installed a connection, leaked it or unlocked the original write")
			}
		})
	}
}

func TestCoreConnectReceiptKeepsRecoveredSubscription(t *testing.T) {
	m, server, requests := droppedConnectInit(t)
	// Another view already recovered the main connection before the user
	// reopened the receipt panel. It must retain its live subscription.
	tuiSeed(t, server, tuiTreeA, 3)
	stream := tuiStep(t, m, m.enterView(CoreTarget{TreeID: tuiTreeA}))
	tuiRecorded(t, m.ctx, requests, localipc.RootView)
	tuiRecorded(t, m.ctx, requests, "subscribe")
	client, subscription := m.client, m.stream
	conn := tuiServePipe(t, m.ctx, server, requests, "")
	m.cfg.Redial = func(context.Context) (net.Conn, error) { return conn, nil }
	if m.openConnect("", true) != nil {
		t.Fatal("switching sessions bypassed the pending receipt")
	}
	check := tuiPress(m, tea.KeyEnter)().(*coreWork)
	m.Update(check)
	if !check.result.client.Disconnected() || m.client != client || m.stream != subscription || m.connect.pending != nil ||
		m.connect.panel.page != "stop" || len(m.selections) != 0 {
		t.Fatal("receipt lookup replaced the live connection or continued in another draft")
	}
	tuiPublish(t, server, tuiDriverEvent(t, tuiTreeA, tuiRun1, 4, driver.Event{Type: "delta", Text: " live"}))
	tuiStep(t, m, stream)
	if m.root.HeadSeq != 4 || m.root.RootReply.Text != "seed live" {
		t.Fatal("the existing subscription stopped receiving events")
	}
}
