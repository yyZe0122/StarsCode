package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestUsageFromCachedPrompt(t *testing.T) {
	u := usageFrom(tokenUsage{
		PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120,
		PromptTokensDetails: &struct {
			CachedTokens int64 `json:"cached_tokens"`
		}{CachedTokens: 40},
	})
	if int64(u.CacheReadTokens) != 40 {
		t.Fatalf("cache read = %d", u.CacheReadTokens)
	}
	if int64(u.InputTokens) != 60 {
		t.Fatalf("uncached input = %d", u.InputTokens)
	}
	rate, ok := u.CacheHitRate()
	if !ok || rate != 0.4 {
		t.Fatalf("rate=%v ok=%v", rate, ok)
	}
}

func TestUsageRejectsImpossibleCacheSplit(t *testing.T) {
	var counts tokenUsage
	frame := chatUsage{PromptTokens: new(int64(5)), CompletionTokens: new(int64(0))}
	frame.PromptTokensDetails.CachedTokens = new(int64(6))
	counts.merge(frame)
	u := usageFrom(counts)
	if _, ok := u.CacheHitRate(); ok || u.InputTokens != 5 || u.CacheReadTokens != 0 || u.Reported != providerapi.UsageInput|providerapi.UsageOutput {
		t.Fatalf("inconsistent cache breakdown: %+v", u)
	}
}

func TestStreamUsageFallbackBudget(t *testing.T) {
	for _, tc := range []struct {
		name, param      string
		single, fallback bool
	}{
		{"outer retry", "stream_options.include_usage", false, true},
		{"unrelated option", "stream_options.other", false, false},
		{"single attempt", "stream_options.include_usage", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				opts, present := body["stream_options"]
				if present != (n == 1) || present && string(opts) != `{"include_usage":true}` {
					t.Errorf("request %d stream_options = %s", n, opts)
				}
				if n == 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":{"message":"Unsupported parameter: %s","code":"unsupported_parameter","param":%q}}`, tc.param, tc.param)
			}))
			defer server.Close()
			p, err := New(Config{BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithStreamRetries(t.Context())
			req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "hello"}}, SingleAttempt: tc.single}
			check := func(wantCalls int32, status int) {
				t.Helper()
				err := p.Stream(ctx, req, func(providerapi.StreamEvent) error {
					t.Error("rejected request emitted output")
					return nil
				})
				f := providerapi.FailureOf(err)
				if f == nil || f.HTTPStatus != status || calls.Load() != wantCalls {
					t.Fatalf("failure %+v after %d requests, want status %d after %d", f, calls.Load(), status, wantCalls)
				}
			}
			if tc.fallback {
				check(2, 503)
				check(3, 400)
			} else {
				check(1, 400)
			}
		})
	}
}
