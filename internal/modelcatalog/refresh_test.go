package modelcatalog

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func catalogResponse(body []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

func fullCatalog(t *testing.T, model string, limits Limits) []byte {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(embeddedModels, &doc); err != nil {
		t.Fatal(err)
	}
	doc[model] = json.RawMessage(fmt.Sprintf(`{"id":%q,"limit":{"context":%d,"output":%d}}`, model, limits.Context, limits.Output))
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRefreshWritesCacheForNextLoad(t *testing.T) {
	body := fullCatalog(t, "lab/demo-model", Limits{Context: 12345, Output: 678})
	calls := 0
	transport := catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.String() != "https://models.dev/models.json" || r.Body != nil {
			t.Fatalf("unexpected catalog request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("missing user-agent")
		}
		if len(r.Header) != 1 {
			t.Error("unexpected headers on anonymous request")
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Error("missing default deadline")
		}
		return catalogResponse(body), nil
	})
	root := t.TempDir()
	before := Load(root)
	result, err := Refresh(context.Background(), root, transport)
	want := RefreshResult{ModelCount: embedCount() + 1, Cache: "stored", EffectiveFor: "next_snapshot"}
	if err != nil || calls != 1 || result != want {
		t.Fatalf("refresh = %+v, %v, calls = %d", result, err, calls)
	}
	if got := before.Lookup("demo-model"); got != (Limits{Context: DefaultContextWindow, Output: DefaultMaxOutput}) {
		t.Fatalf("refresh changed the previous catalog: %+v", got)
	}
	lim := Load(root).Lookup("demo-model")
	if lim.Context != 12345 || lim.Output != 678 {
		t.Fatalf("after refresh %+v", lim)
	}
	cached, err := os.ReadFile(filepath.Join(root, CacheDirName, CacheFilename))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cached, body) {
		t.Fatal("cache differs from the refreshed catalog")
	}
}

func unchangedCache(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	old := fullCatalog(t, "lab/previous", Limits{Context: 16384, Output: 1024})
	path := cachePath(root)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, old) {
			t.Errorf("previous cache changed: %v", err)
		}
		files, err := os.ReadDir(filepath.Dir(path))
		if err != nil || len(files) != 1 {
			t.Errorf("unexpected cache files: %v, %v", files, err)
		}
	})
	return root
}

func TestRefreshRejectsBadResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   RefreshError
	}{
		{"redirect", 302, "private redirect body", "redirect_blocked"},
		{"error", 503, "private server message", "remote_unavailable"},
		{"partial", 206, string(embeddedModels), "remote_unavailable"},
		{"malformed", 200, `{"private":"body"`, "response_invalid"},
		{"empty", 200, `{}`, "response_invalid"},
		{"null", 200, `{"m":null}`, "response_invalid"},
		{"no ID", 200, `{"m":{"id":" ","limit":{"context":7}}}`, "response_invalid"},
		{"missing limit", 200, `{"m":{"id":"m"},"n":{"id":"n","limit":{"context":5}}}`, "response_invalid"},
		{"no window", 200, `{"m":{"id":"m","limit":{"context":0}}}`, "response_invalid"},
		{"negative", 200, `{"m":{"id":"m","limit":{"context":7,"output":-1}}}`, "response_invalid"},
		{"conflicting limits", 200, `{"m":{"id":"m","limit":{"context":7}},"n":{"id":"M","limit":{"context":8}}}`, "response_invalid"},
		{"overflow", 200, `{"m":{"id":"m","limit":{"context":9223372036854775808}}}`, "response_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			result, err := Refresh(t.Context(), unchangedCache(t), catalogTransport(func(*http.Request) (*http.Response, error) {
				calls++
				r := catalogResponse([]byte(tc.body))
				r.StatusCode = tc.status
				r.Header.Set("Location", "https://other.invalid/private")
				return r, nil
			}))
			if calls != 1 || result != (RefreshResult{}) || err != tc.want {
				t.Fatalf("refresh = %+v, %v, calls = %d", result, err, calls)
			}
		})
	}
}

func TestRefreshDecodedSizeBound(t *testing.T) {
	for _, size := range []int{maxCatalogBytes, maxCatalogBytes + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := t.TempDir()
			if size > maxCatalogBytes {
				root = unchangedCache(t)
			}
			body := bytes.Repeat([]byte(" "), size)
			copy(body, embeddedModels)
			var compressed bytes.Buffer
			zw := gzip.NewWriter(&compressed)
			if _, err := zw.Write(body); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			result, err := Refresh(t.Context(), root, catalogTransport(func(*http.Request) (*http.Response, error) {
				r := catalogResponse(compressed.Bytes())
				r.Header.Set("Content-Encoding", "gzip")
				return r, nil
			}))
			if size > maxCatalogBytes {
				if err != RefreshError("response_too_large") || result != (RefreshResult{}) {
					t.Fatalf("oversized refresh = %+v, %v", result, err)
				}
				return
			}
			if err != nil || result.Cache != "stored" || result.ModelCount != embedCount() {
				t.Fatalf("refresh = %+v, %v", result, err)
			}
			if got, err := os.ReadFile(cachePath(root)); err != nil || !bytes.Equal(got, body) {
				t.Fatalf("cache differs from decoded response: %v", err)
			}
		})
	}
}

func TestRefreshDoesNotPublishSmallCatalog(t *testing.T) {
	// Multiple keys for the same lookup ID must not inflate the entry count.
	doc := make(map[string]json.RawMessage)
	for i := 0; i < embedCount(); i++ {
		doc[fmt.Sprint(i)] = json.RawMessage(`{"id":"lab/only","limit":{"context":131072}}`)
	}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Refresh(t.Context(), unchangedCache(t), catalogTransport(func(*http.Request) (*http.Response, error) {
		return catalogResponse(body), nil
	}))
	want := RefreshResult{ModelCount: 1, Cache: "unchanged", EffectiveFor: "none", Reason: "catalog_too_small"}
	if err != nil || result != want {
		t.Fatalf("refresh = %+v, %v", result, err)
	}
}

func TestRefreshWriteFailureKeepsCache(t *testing.T) {
	root := unchangedCache(t)
	path := cachePath(root)
	if runtime.GOOS != "windows" {
		if os.Geteuid() == 0 {
			t.Skip("root can write to a read-only directory")
		}
		path = filepath.Dir(path)
	}
	if err := os.Chmod(path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
	result, err := Refresh(t.Context(), root, catalogTransport(func(*http.Request) (*http.Response, error) {
		return catalogResponse(embeddedModels), nil
	}))
	want := RefreshResult{ModelCount: embedCount(), Cache: "unchanged", EffectiveFor: "none", Reason: "cache_write_failed"}
	if err != nil || result != want {
		t.Fatalf("refresh = %+v, %v", result, err)
	}
}

func TestRefreshCancellation(t *testing.T) {
	root := unchangedCache(t)
	expired, stop := context.WithDeadline(t.Context(), time.Time{})
	defer stop()
	_, err := Refresh(expired, root, catalogTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("issued a request past the deadline")
		return nil, nil
	}))
	if err != RefreshError("deadline_exceeded") {
		t.Fatalf("expired refresh: %v", err)
	}
	deadline := time.Now().Add(9 * time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	_, err = Refresh(ctx, root, catalogTransport(func(r *http.Request) (*http.Response, error) {
		if got, ok := r.Context().Deadline(); !ok || !got.Equal(deadline) {
			t.Fatal("request did not inherit the caller deadline")
		}
		cancel()
		return catalogResponse(embeddedModels), nil
	}))
	if err != RefreshError("cancelled") {
		t.Fatalf("cancelled refresh: %v", err)
	}
	// Exercise the last cancellation check independently of the HTTP checks.
	if err := writeCache(ctx, root, embeddedModels); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled publication: %v", err)
	}
}

func TestLoadPrefersLegacyFullCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, CacheDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(embeddedModels, &doc); err != nil {
		t.Fatal(err)
	}
	doc["lab/cached-only"] = json.RawMessage(`{
		"id":"lab/cached-only", "name":"Cached Only", "description":"Legacy model metadata",
		"modalities":{"input":["text"],"output":["text"]},
		"limit":{"context":4242,"input":4000,"output":99}
	}`)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, CacheFilename), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	lim := Load(root).Lookup("cached-only")
	if lim.Context != 4242 || lim.Output != 99 {
		t.Fatalf("cache lookup = %+v", lim)
	}
}

func TestLoadIgnoresSmallerCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, CacheDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"lab/tiny":{"id":"lab/tiny","limit":{"context":7,"output":7}}}`)
	if err := os.WriteFile(filepath.Join(dir, CacheFilename), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := Load(root)
	if catalog.Lookup("tiny").Context == 7 {
		t.Fatal("smaller cache must not override embed")
	}
	if catalog.Lookup("deepseek-v4-flash") != (Limits{Context: 1_000_000, Output: 384_000}) {
		t.Fatal("embed should remain after smaller cache")
	}
}

func TestCatalogPreservesLiteralConfigDirectory(t *testing.T) {
	const model = "lab/config-directory-fixture"
	plainLimits, literalLimits := Limits{Context: 12000, Output: 1200}, Limits{Context: 24000, Output: 2400}
	for _, sibling := range []string{"with_plain_sibling", "literal_only"} {
		t.Run(sibling, func(t *testing.T) {
			plain := filepath.Join(t.TempDir(), "cfg")
			literal := plain + " "
			if runtime.GOOS == "windows" {
				literal = `\\?\` + literal
			}
			if err := os.Mkdir(literal, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(literal); err != nil {
					t.Error(err)
				}
			})
			writeFixture := func(dir string, limits Limits) {
				t.Helper()
				cache := filepath.Join(dir, CacheDirName)
				if err := os.MkdirAll(cache, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cache, CacheFilename), fullCatalog(t, model, limits), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if sibling == "with_plain_sibling" {
				writeFixture(plain, plainLimits)
				if Load(literal).index != nil {
					t.Fatal("Load used the plain sibling with no literal cache present")
				}
			}
			writeFixture(literal, literalLimits)
			catalog := Load(literal)
			if got := catalog.Lookup(model); got != literalLimits {
				t.Fatalf("literal cache limits = %+v, want %+v", got, literalLimits)
			}
			if sibling == "literal_only" {
				next := Limits{Context: 36000, Output: 3600}
				refreshed := fullCatalog(t, model, next)
				transport := catalogTransport(func(*http.Request) (*http.Response, error) {
					return catalogResponse(refreshed), nil
				})
				if result, err := Refresh(t.Context(), literal, transport); err != nil || result.Cache != "stored" {
					t.Fatalf("refresh = %+v, %v", result, err)
				}
				got, err := os.ReadFile(filepath.Join(literal, CacheDirName, CacheFilename))
				if err != nil || !bytes.Equal(got, refreshed) {
					t.Fatalf("Refresh did not replace the literal cache: %v", err)
				}
				if catalog.Lookup(model) != literalLimits || Load(literal).Lookup(model) != next {
					t.Fatal("refresh did not isolate existing and subsequent loads")
				}
				if _, err := os.Stat(plain); !os.IsNotExist(err) {
					t.Fatalf("Refresh created or accessed the plain sibling: %v", err)
				}
			}
		})
	}
	if err := writeCache(t.Context(), "\u3000", []byte(`{}`)); err == nil {
		t.Fatal("writeCache accepted Unicode whitespace config directory")
	}
	if Load("\u3000").index != nil {
		t.Fatal("Load accepted Unicode whitespace config directory")
	}
}

func TestEmbedCountIsCached(t *testing.T) {
	if got := embedCount(); got != 734 {
		t.Fatalf("embedded count = %d, want 734", got)
	}
	original := embeddedModels
	t.Cleanup(func() { embeddedModels = original })
	embeddedModels = []byte(`{"lab/tiny":{"id":"lab/tiny","limit":{"context":7,"output":7}}}`)
	if got := embedCount(); got != 734 {
		t.Fatalf("embedded count was recalculated: got %d, want 734", got)
	}
}
