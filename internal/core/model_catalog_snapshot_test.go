package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/providers"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestModelCatalogSnapshotDuringTurn(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string
			Stream    bool
			MaxTokens int64 `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !req.Stream {
			if req.Model != "lab/first" || req.MaxTokens != 24000 {
				t.Errorf("Anthropic fallback = %+v", req)
			}
			fmt.Fprint(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}`)
			return
		}
		if req.MaxTokens != 16384 {
			t.Errorf("unexpected configured output budget: %+v", req)
		}
		if req.Model == "lab/first" {
			close(entered)
			<-resume
		} else if req.Model != "lab/later" {
			t.Errorf("unexpected model %q", req.Model)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"message_start","message":{}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`)
	}))
	defer server.Close()
	defer release()
	dir := configHome(t)
	writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"p/lab/first","provider":{"p":{
		"protocol":"anthropic-messages","options":{"baseURL":%q}}},
		"chat":{"skills":{"enabled":false},"web":{"enabled":false},"task":{"enabled":false}},"mcp":{"enabled":false}}`, server.URL))
	cache := filepath.Join(dir, modelcatalog.CacheDirName)
	if err := os.Mkdir(cache, 0700); err != nil {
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
	setLimits := func(window, output int) {
		t.Helper()
		for _, id := range []string{"lab/first", "lab/later"} {
			entries[id] = json.RawMessage(fmt.Sprintf(`{"id":%q,"limit":{"context":%d,"output":%d}}`, id, window, output))
		}
		data, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, modelcatalog.CacheFilename), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A failed attempt must not pin the cache for a later successful load.
	setLimits(1, 1)
	pending := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	_, err = pending.loadSnapshot()
	requireCode(t, err, "config_error")
	setLimits(120000, 24000)
	listener := newTestListener()
	c := startTestCore(t, dir, listener, nil, openNative)
	first, err := c.StartTurn(localipc.StartTurnParams{Workspace: t.TempDir(), Input: "first"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first workspace did not reach the local provider")
	}
	before := currentView(t, c)
	setLimits(60000, 1200)
	after := currentView(t, c)
	if after.SavedRevision != before.SavedRevision || after.RuntimeRevision == nil || *after.RuntimeRevision != before.SavedRevision || after.RestartRequired {
		t.Fatal("metadata changed the managed configuration revision")
	}
	next, err := pending.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	const late = "p/lab/later"
	second, err := c.StartTurn(localipc.StartTurnParams{Workspace: t.TempDir(), Model: new(late), Input: "later"})
	if err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, listener, second, completed)
	for _, ref := range []string{c.snapshot.Main, late} {
		old, err := c.snapshot.Resolve(ref)
		if err != nil || old.ContextWindow != 120000 || old.MaxTokens != 16384 {
			t.Fatalf("running %s: %+v, %v", ref, old, err)
		}
		fresh, err := next.Resolve(ref)
		if err != nil || fresh.ContextWindow != 60000 || fresh.MaxTokens != 1200 {
			t.Fatalf("next %s: %+v, %v", ref, fresh, err)
		}
	}
	// Bypass the factory's configured cap on a copy to exercise Anthropic's
	// own fallback with the catalog attached to the original resolution.
	resolved, err := c.snapshot.Resolve(c.snapshot.Main)
	if err != nil {
		t.Fatal(err)
	}
	resolved.MaxTokens = 0
	p, err := providers.NewConfigured(*resolved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Complete(t.Context(), providerapi.CompletionRequest{
		Model: resolved.ModelID, Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "fallback"}},
	}); err != nil {
		t.Fatal(err)
	}
	release()
	awaitTurn(t, listener, first, completed)
}
