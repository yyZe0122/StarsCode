package agentrelease

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func checkOnce(t *testing.T, product string, exchange transportFunc) Upstream {
	t.Helper()
	calls := 0
	got, err := Check(t.Context(), product, true, transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return exchange(req)
	}))
	if calls != 1 || err != nil || got.CheckedAt == nil {
		t.Fatalf("got %+v, error %v, calls %d", got, err, calls)
	}
	at, err := time.Parse(time.RFC3339Nano, *got.CheckedAt)
	if err != nil || at.IsZero() || at.UTC().Format(time.RFC3339Nano) != *got.CheckedAt {
		t.Fatalf("invalid UTC observation time %q", *got.CheckedAt)
	}
	return got
}

func TestCheckSkipsNetwork(t *testing.T) {
	noRequest := transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected upstream request")
		return nil, nil
	})
	for _, tc := range []struct {
		product string
		check   bool
		state   string
	}{
		{"codex", false, "not_checked"},
		{"claude", false, "not_checked"},
		{"kimi-code", false, "not_checked"},
		{"", false, "unsupported"},
		{"acp", true, "unsupported"},
		{"Codex", true, "unsupported"},
		{"https://other.invalid/cli", true, "unsupported"},
	} {
		got, err := Check(t.Context(), tc.product, tc.check, noRequest)
		raw, marshalErr := json.Marshal(got)
		if err != nil || marshalErr != nil || string(raw) != `{"state":"`+tc.state+`","checked_at":null}` {
			t.Fatalf("%q: got %s, errors %v, %v", tc.product, raw, err, marshalErr)
		}
	}
}

const codexRelease = `{"tag_name":"rust-v1.10.0","draft":false,"prerelease":false,"assets":[{"url":"https://other.invalid/installer"}]}`

func TestCheckUsesOneAnonymousProductSource(t *testing.T) {
	for _, tc := range []struct{ product, url, body, version string }{
		{"codex", "https://api.github.com/repos/openai/codex/releases/latest", codexRelease, "1.10.0"},
		{"claude", "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest",
			`{"name":"@anthropic-ai/claude-code","version":"2.3.4+build.1","dist":{"tarball":"https://other.invalid/cli.tgz"}}`, "2.3.4+build.1"},
		{"kimi-code", "https://api.github.com/repos/MoonshotAI/kimi-code/releases/latest",
			`{"tag_name":"@moonshot-ai/kimi-code@3.0.0","draft":false,"prerelease":false}`, "3.0.0"},
	} {
		t.Run(tc.product, func(t *testing.T) {
			got := checkOnce(t, tc.product, func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != tc.url || req.Method != http.MethodGet || req.Body != nil ||
					len(req.Header) != 1 || req.Header.Get("User-Agent") != "StarsCode/0" {
					t.Fatalf("unexpected request %s %s %v", req.Method, req.URL, req.Header)
				}
				if end, ok := req.Context().Deadline(); !ok || time.Until(end) > 5*time.Second {
					t.Fatal("missing upstream deadline")
				}
				return response(200, tc.body), nil
			})
			if got.State != "available" || got.Version != tc.version || got.Reason != "" {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestCheckRejectsInvalidReleaseEvidence(t *testing.T) {
	for _, tc := range []struct{ name, product, body string }{
		{"wrong codex tag", "codex", `{"tag_name":"v1.2.3","draft":false,"prerelease":false}`},
		{"wrong kimi tag", "kimi-code", codexRelease},
		{"draft", "codex", `{"tag_name":"rust-v1.2.3","draft":true,"prerelease":false}`},
		{"prerelease", "kimi-code", `{"tag_name":"@moonshot-ai/kimi-code@1.2.3","draft":false,"prerelease":true}`},
		{"missing flag", "codex", `{"tag_name":"rust-v1.2.3","draft":false}`},
		{"null flag", "codex", `{"tag_name":"rust-v1.2.3","draft":null,"prerelease":false}`},
		{"duplicate", "codex", `{"tag_name":"rust-v1.2.3","draft":true,"draft":false,"prerelease":false}`},
		{"unstable", "codex", `{"tag_name":"rust-v1.2.3-rc.1","draft":false,"prerelease":false}`},
		{"trailing object", "codex", codexRelease + `{}`},
		{"wrong package", "claude", `{"name":"other/claude-code","version":"1.2.3"}`},
		{"invalid npm version", "claude", `{"name":"@anthropic-ai/claude-code","version":"1.2.3\nprivate-marker"}`},
		{"oversized version", "claude", `{"name":"@anthropic-ai/claude-code","version":"1.2.` + strings.Repeat("1", 509) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkOnce(t, tc.product, func(*http.Request) (*http.Response, error) {
				return response(200, tc.body), nil
			})
			if got.State != "unknown" || got.Reason != "response_invalid" || got.Version != "" {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestUpdateAvailable(t *testing.T) {
	for _, tc := range []struct {
		local, upstream string
		want            bool
	}{
		{"1.9.99", "1.10.0", true},
		{"1.10.0", "1.9.99", false},
		{"1.0.9", "1.0.10", true},
		{"2.0.0", "1.999.0", false},
		{"0.0.0", "0.0.0", false},
		{"1.2.3+abc.1", "1.2.3+xyz.2", false},
		{"18446744073709551616.0.0", "18446744073709551617.0.0", true},
	} {
		got := UpdateAvailable(tc.local, tc.upstream)
		if got == nil || *got != tc.want {
			t.Errorf("%q to %q: want %v", tc.local, tc.upstream, tc.want)
		}
	}
	for _, bad := range []string{"", "unknown", "v1.2.3", "1.2", "01.2.3", "1.02.3", "1.2.03", "1.2.3-rc.1", "1.2.3+", "1.2.3+a..b", "1.2.3 "} {
		if UpdateAvailable(bad, "1.2.3") != nil || UpdateAvailable("1.2.3", bad) != nil {
			t.Errorf("compared unknown version %q", bad)
		}
	}
}

func TestCheckReturnsOnlyFixedFailureCodes(t *testing.T) {
	const marker = "private-marker"
	for _, tc := range []struct {
		name   string
		status int
		reason string
	}{
		{"offline", 0, "remote_unavailable"},
		{"transport timeout", 0, "deadline_exceeded"},
		{"read error", 200, "response_invalid"},
		{"bad gzip", 200, "response_invalid"},
		{"partial", 206, "remote_unavailable"},
		{"redirect", 302, "redirect_blocked"},
		{"github rate limit", 403, "rate_limited"},
		{"forbidden", 403, "forbidden"},
		{"rate limit", 429, "rate_limited"},
		{"unavailable", 503, "remote_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkOnce(t, "codex", func(*http.Request) (*http.Response, error) {
				r := response(tc.status, marker)
				r.Header.Set("Location", "https://other.invalid/"+marker)
				switch tc.name {
				case "offline":
					return nil, errors.New(marker)
				case "transport timeout":
					return nil, fmt.Errorf("%s: %w", marker, context.DeadlineExceeded)
				case "read error":
					r.Body = io.NopCloser(iotest.ErrReader(errors.New(marker)))
				case "bad gzip":
					r.Header.Set("Content-Encoding", "gzip")
				case "github rate limit":
					r.Header.Set("X-RateLimit-Remaining", "0")
				}
				return r, nil
			})
			if got.State != "unknown" || got.Reason != tc.reason || got.Version != "" || UpdateAvailable("1.0.0", got.Version) != nil {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestCheckLimitsDecodedBody(t *testing.T) {
	const limit = 1 << 20
	for _, size := range []int{limit, limit + 1} {
		raw := codexRelease + strings.Repeat(" ", size-len(codexRelease))
		for _, encoding := range []string{"identity", "gzip"} {
			got := checkOnce(t, "codex", func(*http.Request) (*http.Response, error) {
				var compressed bytes.Buffer
				if encoding == "gzip" {
					z := gzip.NewWriter(&compressed)
					if _, err := io.WriteString(z, raw); err != nil {
						t.Fatal(err)
					}
					if err := z.Close(); err != nil {
						t.Fatal(err)
					}
					r := response(200, compressed.String())
					r.Header.Set("Content-Encoding", encoding)
					return r, nil
				}
				return response(200, raw), nil
			})
			if size == limit {
				if got.State != "available" || got.Version != "1.10.0" {
					t.Errorf("at limit, %s: %+v", encoding, got)
				}
			} else if got.State != "unknown" || got.Reason != "response_too_large" || got.Version != "" {
				t.Errorf("over limit, %s: %+v", encoding, got)
			}
		}
	}
}

func TestCheckCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	calls := 0
	transport := transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		cancel(errors.New("private disconnect cause"))
		if req.Context().Err() != context.Canceled {
			t.Fatal("request did not receive cancellation")
		}
		return response(200, codexRelease), nil
	})
	// Cancel during the first exchange. The second must not start.
	for range 2 {
		got, err := Check(ctx, "codex", true, transport)
		if err != context.Canceled || got != (Upstream{}) || calls != 1 {
			t.Fatalf("disconnect: %+v, %v, calls %d", got, err, calls)
		}
	}
}

func TestCheckDistinguishesCallerAndUpstreamDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, budget := range []time.Duration{time.Second, 9 * time.Second} {
			start := time.Now()
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			got, err := Check(ctx, "codex", true, transportFunc(func(req *http.Request) (*http.Response, error) {
				<-req.Context().Done()
				return nil, errors.New("private timeout details")
			}))
			cancel()
			if elapsed := time.Since(start); elapsed != min(budget, 5*time.Second) {
				t.Fatalf("budget %v, elapsed %v", budget, elapsed)
			}
			if budget == time.Second {
				if err != context.DeadlineExceeded || got != (Upstream{}) {
					t.Fatalf("caller deadline: %+v, %v", got, err)
				}
			} else if err != nil || got.State != "unknown" || got.Reason != "deadline_exceeded" || got.CheckedAt == nil || got.Version != "" {
				t.Fatalf("upstream timeout: %+v, %v", got, err)
			}
		}
	})
}
