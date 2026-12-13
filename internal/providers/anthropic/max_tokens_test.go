package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRequestBodyUsesCatalogOrDefaultMaxTokens(t *testing.T) {
	provider, err := New(Config{BaseURL: "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		model           string
		requested, want int64
	}{
		{"claude-sonnet-5", 0, 128000},
		{"claude-sonnet-5", 128, 128},
		{"trendyol/asure-12b", 0, modelcatalog.DefaultMaxOutput},
		{"unknown-model-xyz", 0, modelcatalog.DefaultMaxOutput},
	} {
		body, err := provider.requestBody(providerapi.CompletionRequest{
			Model: test.model, MaxOutputTokens: test.requested,
			Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			MaxTokens int64 `json:"max_tokens"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.MaxTokens != test.want {
			t.Fatalf("%s requested %d, max_tokens = %d, want %d", test.model, test.requested, payload.MaxTokens, test.want)
		}
	}
}
