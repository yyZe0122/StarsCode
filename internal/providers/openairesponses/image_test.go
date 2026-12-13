package openairesponses

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestImageIsolation(t *testing.T) {
	const output = `[{"type":"message","content":[{"type":"output_image","text":"private"}]}]`
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"status":"completed","output":`+output+"}")
	}))
	defer server.Close()
	p, err := New(Config{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "ask"}}}
	if result, err := p.Complete(t.Context(), req); err == nil || result.Replay != nil || result.Content != "" {
		t.Fatal("accepted unexpected output media")
	}
	if replay, _, err := p.Compact(t.Context(), req, ""); err == nil || replay != nil {
		t.Fatal("retained media in compacted replay")
	}
	req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) {
		t.Fatal("unexpected read")
		return nil, nil
	}
	ref := providerapi.MediaRef{WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "image/png", Bytes: 8, SHA256: strings.Repeat("d", 64)}
	req.Messages[0], err = providerapi.NewMediaMessage(providerapi.RoleUser, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Compact(t.Context(), req, ""); err == nil {
		t.Fatal("compacted an image window")
	}
	req.Messages[0] = providerapi.Message{Role: providerapi.RoleAssistant, Replay: &providerapi.Replay{
		Provider: p.name + "/openai-responses", Model: req.Model, Data: []byte(`[{"type":"image_generation_call","result":"private"}]`)}}
	if _, err := p.Complete(t.Context(), req); err == nil || calls.Load() != 2 {
		t.Fatal("unexpected replay or compact request")
	}
}
