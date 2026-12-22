package providerconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

func TestSnapshotResolvesSelectedModelOptions(t *testing.T) {
	root := t.TempDir()
	config := `{
  "model": "deepseek/deepseek-v4-flash",
  "provider": {
    "deepseek": {
      "type": "openai-compatible",
      "options": {
        "baseURL": "https://api.deepseek.com"
      },
      "models": {
        "deepseek-v4-flash": {
          "name": "DeepSeek V4 Flash",
          "temperature": 0.25,
          "maxTokens": 2048,
          "contextWindow": 65536,
          "reasoningEffort": "high"
        }
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(root, LocalFilename), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := snapshot.Resolve(snapshot.Main)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Temperature == nil || *resolved.Temperature != 0.25 {
		t.Fatalf("temperature = %v", resolved.Temperature)
	}
	if resolved.MaxTokens != 2048 || resolved.ContextWindow != 65536 || resolved.ReasoningEffort != "high" {
		t.Fatalf("resolved model options = %+v", resolved)
	}
	if resolved.ResponseFormat != "" {
		t.Fatalf("response format = %q, want automatic", resolved.ResponseFormat)
	}
}

func TestSnapshotFillsContextWindowFromCatalog(t *testing.T) {
	root := t.TempDir()
	config := `{
  "model": "deepseek1/deepseek-v4-flash",
  "provider": {
    "deepseek1": {
      "type": "openai-compatible",
      "options": {"baseURL": "https://api.deepseek.com"},
      "models": {"deepseek-v4-flash": {"name": "Flash"}}
    }
  }
}`
	if err := os.WriteFile(filepath.Join(root, LocalFilename), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := snapshot.Resolve(snapshot.Main)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.MaxTokens != 262_144 || resolved.MaxTokens != resolved.ContextWindow/4 || resolved.MaxTokens >= resolved.ContextWindow ||
		resolved.Budget.OutputSource != "catalog" || resolved.Budget.ClippedBy != "window" {
		t.Fatalf("maxTokens must leave a bounded output reserve, got %d", resolved.MaxTokens)
	}
	if resolved.ContextWindow != 1_048_576 {
		t.Fatalf("contextWindow = %d, want catalog fill", resolved.ContextWindow)
	}
}

func TestWireModelBudgets(t *testing.T) {
	provider := Provider{Options: ProviderOptions{BaseURL: "https://example.invalid"}}
	for _, tc := range []struct {
		model Model
		want  ModelBudget
	}{
		{Model{ID: "deepseek-flash", Limit: &ModelLimit{}}, ModelBudget{32768, 8192, "fallback", "fallback", false, ""}},
		{Model{ID: "trendyol/asure-12b"}, ModelBudget{131072, 8192, "catalog", "fallback", true, ""}},
		{Model{ID: "claude-sonnet-5"}, ModelBudget{1_000_000, 128_000, "catalog", "catalog", true, ""}},
		{Model{ID: "deepseek-flash", ContextWindow: 8192}, ModelBudget{8192, 2048, "explicit", "fallback", false, "window"}},
		{Model{ID: "deepseek-v4-flash", Limit: &ModelLimit{Context: 8192}}, ModelBudget{8192, 2048, "limit", "catalog", true, "window"}},
		{Model{ID: "deepseek-flash", MaxTokens: 90000, Limit: &ModelLimit{Context: 100000}}, ModelBudget{100000, 90000, "limit", "explicit", false, ""}},
	} {
		got, err := resolveProvider("", "test", "deepseek-v4-flash", provider, tc.model, modelcatalog.Catalog{})
		if err != nil || got.Budget != tc.want || got.MaxTokens != tc.want.MaxTokens || got.ContextWindow != tc.want.ContextWindow {
			t.Fatalf("%s: got %+v, %v, want %+v", tc.model.ID, got.Budget, err, tc.want)
		}
	}
	for _, tc := range []struct {
		base           string
		window, output int64
	}{
		{"https://api.deepseek.com", 1_048_576, 262_144},
		{"https://API.DeepSeek.com:443/v1/", 1_048_576, 262_144},
		{"https://token.sensenova.cn/v1", 1_048_576, 65_536},
		{"https://gateway.dothoosh.com/v1", 1_048_576, 262_144},
		{"https://www.ruapi.ai/v1", 1_000_000, 250_000},
		{"https://api.302.ai/v1", 1_000_000, 250_000},
	} {
		provider.Options.BaseURL = tc.base
		m := Model{ID: "deepseek-flash"}
		resolved, err := resolveProvider("", "my-provider", "my-model", provider, m, modelcatalog.Catalog{})
		if err != nil || resolved.ModelID != m.ID || resolved.ContextWindow != tc.window || resolved.MaxTokens != tc.output || !resolved.Budget.CatalogMatched {
			t.Fatalf("%s: %+v, %v", tc.base, resolved.Budget, err)
		}
	}
	provider.Options.BaseURL = "https://proxy.invalid"
	for _, m := range []Model{{ID: "deepseek-flash", Limit: &ModelLimit{Context: 8192}}, {ID: "deepseek-flash", ContextWindow: 8192}} {
		resolved, err := resolveProvider("", "deepseek", "gpt-4", provider, m, modelcatalog.Catalog{})
		rows := resolved.ModelDetails(m, true).Candidates
		if err != nil || resolved.Budget.CatalogMatched || len(rows) != 5 {
			t.Fatalf("unverified service = %+v, %v", rows, err)
		}
		for _, row := range rows {
			if row.Context != 8192 || row.Output != 2048 {
				t.Fatalf("suggestion ignored final window: %+v", row)
			}
		}
	}
}

func TestSnapshotAcceptsLimitAlias(t *testing.T) {
	root := t.TempDir()
	config := `{
  "model": "test/custom",
  "provider": {
    "test": {
      "type": "openai-compatible",
      "options": {"baseURL": "https://provider.example"},
      "models": {"custom": {"name": "Custom", "limit": {"context": 200000, "output": 32000}}}
    }
  }
}`
	if err := os.WriteFile(filepath.Join(root, LocalFilename), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := snapshot.Resolve(snapshot.Main)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ContextWindow != 200000 || resolved.MaxTokens != 32000 || resolved.Budget.ContextSource != "limit" || resolved.Budget.OutputSource != "limit" {
		t.Fatalf("limit alias = %+v", resolved)
	}
}

func TestSnapshotExplicitFieldsBeatLimit(t *testing.T) {
	root := t.TempDir()
	config := `{
  "model": "test/custom",
  "provider": {
    "test": {
      "type": "openai-compatible",
      "options": {"baseURL": "https://provider.example"},
      "models": {
        "custom": {
          "maxTokens": 1111,
          "contextWindow": 2222,
          "limit": {"context": 999999, "output": 888888}
        }
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(root, LocalFilename), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := snapshot.Resolve(snapshot.Main)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ContextWindow != 2222 || resolved.MaxTokens != 1111 || resolved.Budget.ContextSource != "explicit" || resolved.Budget.OutputSource != "explicit" {
		t.Fatalf("explicit should win: %+v", resolved)
	}
}

func TestSnapshotRejectsInvalidSelectedModelOptions(t *testing.T) {
	tests := []struct {
		name       string
		provider   string
		modelBlock string
		want       string
	}{
		{name: "temperature", provider: "openai-compatible", modelBlock: `"temperature": 2.1`, want: "temperature"},
		{name: "max tokens", provider: "openai-compatible", modelBlock: `"maxTokens": -1`, want: "maxTokens"},
		{name: "context window", provider: "openai-compatible", modelBlock: `"contextWindow": -1`, want: "contextWindow"},
		{name: "limit context", provider: "openai-compatible", modelBlock: `"limit": {"context": -1, "output": 1}`, want: "limit.context"},
		{name: "negative unused alias", provider: "openai-compatible", modelBlock: `"maxTokens": 8, "limit": {"output": -1}`, want: "limit.output"},
		{name: "no input space", provider: "openai-compatible", modelBlock: `"contextWindow": 8192, "maxTokens": 8192`, want: "maxTokens"},
		{name: "unsupported reasoning", provider: "anthropic", modelBlock: `"reasoningEffort": "high"`, want: "reasoningEffort"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			config := `{
  "model": "test/model",
  "provider": {
    "test": {
      "type": "` + test.provider + `",
      "options": {"baseURL": "https://provider.example"},
      "models": {"model": {` + test.modelBlock + `}}
    }
  }
}`
			if err := os.WriteFile(filepath.Join(root, LocalFilename), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadSnapshot(root)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}
