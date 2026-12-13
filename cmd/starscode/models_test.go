package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

type modelsTransport func(*http.Request) (*http.Response, error)

func (f modelsTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestModelsRefreshOutput(t *testing.T) {
	catalog, err := os.ReadFile(filepath.Join("..", "..", "internal", "modelcatalog", "data", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	const config = `{"model":"p/b","provider":{"p":{"options":{"baseURL":"https://example.invalid"},"models":{"a":{"name":"One"},"b":{}}}}}`
	const want = `[{"id":"p/a","name":"One"},{"id":"p/b"}]` + "\n"
	for _, tc := range []struct {
		name, warning string
	}{
		{"stored", ""},
		{"write failure", "warning: cache_write_failed\n"},
		{"small", "warning: catalog_too_small\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("STARSCODE_HOME", dir)
			body := catalog
			switch tc.name {
			case "write failure":
				if err := os.WriteFile(filepath.Join(dir, modelcatalog.CacheDirName), []byte("blocked"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "small":
				body = []byte(`{"lab/x":{"id":"lab/x","limit":{"context":100}}}`)
			}
			var out, diagnostics bytes.Buffer
			transport := modelsTransport(func(*http.Request) (*http.Response, error) {
				// The list must be read only after the refresh.
				if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
			})
			err := runModels(t.Context(), dir, []string{"refresh"}, &out, &diagnostics, transport)
			if err != nil || out.String() != want || diagnostics.String() != tc.warning {
				t.Fatalf("models refresh: stdout=%q stderr=%q err=%v", out.String(), diagnostics.String(), err)
			}
			out.Reset()
			diagnostics.Reset()
			if err := run(t.Context(), []string{"models"}, &out, &diagnostics); err != nil || out.String() != want || diagnostics.Len() != 0 {
				t.Fatalf("models: stdout=%q stderr=%q err=%v", out.String(), diagnostics.String(), err)
			}
		})
	}
}

func TestModelsRefreshSafeError(t *testing.T) {
	dir := t.TempDir()
	var out, diagnostics bytes.Buffer
	transport := modelsTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("private transport detail " + dir)
	})
	err := runModels(t.Context(), dir, []string{"refresh"}, &out, &diagnostics, transport)
	if err != modelcatalog.RefreshError("remote_unavailable") || out.Len() != 0 || diagnostics.Len() != 0 {
		t.Fatalf("models refresh: stdout=%q stderr=%q err=%v", out.String(), diagnostics.String(), err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(`{"private":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	transport = func(*http.Request) (*http.Response, error) {
		body := bytes.NewBufferString(`{"m":{"id":"m","limit":{"context":1}}}`)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
	}
	err = runModels(t.Context(), dir, []string{"refresh"}, &out, &diagnostics, transport)
	if err == nil || err.Error() != "config_invalid" || out.Len() != 0 || diagnostics.String() != "warning: catalog_too_small\n" {
		t.Fatalf("invalid config: stdout=%q stderr=%q err=%v", out.String(), diagnostics.String(), err)
	}
}
