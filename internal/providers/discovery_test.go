package providers

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestDiscoveryFiltersModelIDsAndEchoes(t *testing.T) {
	config := providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIResponses, BaseURL: "https://example.invalid",
		APIKey: "synthetic-api-key", Headers: map[string]string{"Authorization": "Bearer synthetic-override",
			"X-Auth": "Token synthetic-token", "X-Custom": "synthetic-custom"}}
	exact := strings.Repeat("é", 128)
	list := testModelList(t, config, listTransport(func(req *http.Request) (*http.Response, error) {
		var data []map[string]string
		for _, id := range []string{"vendor/one", "One", "one", "vendor/one", "vendor/model:free", "model:latest", exact, exact + "x",
			"", " ", " outer", "inner space", "line\nbreak", "\x00", "\x7f", "\u0080", "\u2003", "//host/path", "HTTPS://host",
			"data:text/plain,private", "https:opaque", "file:private", "hidden\u202econtrol",
			"vendor/http://host", "vendor/" + config.APIKey, req.Header.Get("Authorization"), "prefix-synthetic-override",
			"vendor/synthetic-token", req.Header.Get("X-Custom") + "/suffix"} {
			data = append(data, map[string]string{"id": id})
		}
		raw, err := json.Marshal(map[string]any{"data": data})
		if err != nil {
			t.Fatal(err)
		}
		return listResponse(200, string(raw)), nil
	}))
	got, err := list.Discover(t.Context())
	if err != nil || got.State != "complete" || !slices.Equal(got.IDs, []string{"One", "model:latest", "one", "vendor/model:free", "vendor/one", exact}) {
		t.Fatal("unsafe or missing candidate, duplicate or incorrect order")
	}
}

func TestDiscoveryFiltersCookieValues(t *testing.T) {
	for _, tc := range []struct {
		cookie string
		want   []string
	}{
		{"session=synthetic-session", []string{"vendor/ok", "vendor/synthetic-token"}},
		{"session=synthetic-session; token=synthetic-token", []string{"vendor/ok"}},
	} {
		config := providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: "https://example.invalid",
			Headers: map[string]string{"Cookie": tc.cookie}}
		list := testModelList(t, config, listTransport(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Cookie") != tc.cookie {
				t.Fatal("cookie header changed")
			}
			return listResponse(200, `{"data":[{"id":"vendor/synthetic-session"},{"id":"vendor/ok"},{"id":"vendor/synthetic-token"}]}`), nil
		}))
		got, err := list.Discover(t.Context())
		if err != nil || got.State != "complete" || !slices.Equal(got.IDs, tc.want) {
			t.Error("cookie value leaked or unrelated model missing")
		}
	}
}

func TestDiscoveryPageShapesAndOpenAIHints(t *testing.T) {
	for _, tc := range []struct {
		protocol, body, link, state string
	}{
		{providerconfig.ProtocolOpenAIChat, `{"data":[]}`, `<https://other.invalid/>; rel="prev"`, "complete"},
		{providerconfig.ProtocolOpenAIResponses, `{"data":[],"has_more":true}`, "", "truncated"},
		{providerconfig.ProtocolOpenAIChat, `{"data":[],"next_page_url":"https://other.invalid/"}`, "", "truncated"},
		{providerconfig.ProtocolOpenAIChat, `{"data":[]}`, `<https://other.invalid/>; REL = "next"`, "truncated"},
		{providerconfig.ProtocolOpenAIResponses, `{"data":[],"next":null,"next_page":false}`, "", "complete"},
		{providerconfig.ProtocolAnthropicMessages, `{"data":[],"has_more":false}`, "", "complete"},
		{providerconfig.ProtocolGeminiGenerate, `{"models":[]}`, "", "complete"},
		{providerconfig.ProtocolOpenAIChat, `{"data":null}`, "", ""},
		{providerconfig.ProtocolOpenAIResponses, `{"data":[{"id":34}]}`, "", ""},
		{providerconfig.ProtocolOpenAIChat, `{"data":[]}{bad}`, "", ""},
		{providerconfig.ProtocolOpenAIChat, `{"data":[{}]}`, "", ""},
		{providerconfig.ProtocolAnthropicMessages, `{"data":[],"has_more":true}`, "", ""},
		{providerconfig.ProtocolAnthropicMessages, `{"data":[],"has_more":true,"last_id":" "}`, "", ""},
		{providerconfig.ProtocolGeminiGenerate, `{"data":[]}`, "", ""},
		{providerconfig.ProtocolGeminiGenerate, `{"models":[],"nextPageToken":" "}`, "", ""},
	} {
		calls := 0
		list := testModelList(t, providerconfig.Resolved{Protocol: tc.protocol, BaseURL: "https://example.invalid"},
			listTransport(func(*http.Request) (*http.Response, error) {
				calls++
				resp := listResponse(200, tc.body)
				resp.Header.Set("Link", tc.link)
				return resp, nil
			}))
		got, err := list.Discover(t.Context())
		if calls != 1 || got.State != tc.state || len(got.IDs) != 0 ||
			tc.state == "" && (!errors.Is(err, listInvalid) || !matchesFailure(providerapi.FailureOf(err), "response_invalid", 0)) ||
			tc.state != "" && (got.IDs == nil || err != nil) {
			t.Errorf("%s %s: state=%q calls=%d err=%v", tc.protocol, tc.body, got.State, calls, err)
		}
	}
}

func TestDiscoveryCursorLoopsAndPageLimit(t *testing.T) {
	for _, protocol := range []string{providerconfig.ProtocolAnthropicMessages, providerconfig.ProtocolGeminiGenerate} {
		for _, tc := range []struct {
			last  string
			pages int
			state string
		}{{"first", 3, ""}, {"", 16, "complete"}, {"more", 16, "truncated"}} {
			calls := 0
			list := testModelList(t, providerconfig.Resolved{Protocol: protocol, BaseURL: "https://example.invalid"},
				listTransport(func(req *http.Request) (*http.Response, error) {
					calls++
					next := fmt.Sprint(calls)
					if calls == 1 {
						next = "first"
					}
					if calls == tc.pages {
						next = tc.last
					}
					if protocol == providerconfig.ProtocolAnthropicMessages {
						return listResponse(200, fmt.Sprintf(`{"data":[{"id":"repeated"}],"has_more":%t,"last_id":%q}`, next != "", next)), nil
					}
					return listResponse(200, fmt.Sprintf(`{"models":[{"name":"models/repeated","supportedGenerationMethods":["generateContent"]}],"nextPageToken":%q}`, next)), nil
				}))
			got, err := list.Discover(t.Context())
			if calls != tc.pages || got.State != tc.state || tc.state == "" && (!errors.Is(err, listInvalid) || got.IDs != nil) ||
				tc.state != "" && (err != nil || !slices.Equal(got.IDs, []string{"repeated"})) {
				t.Errorf("%s: state=%q err=%v pages=%d", protocol, got.State, err, calls)
			}
		}
	}
}

func TestDiscoveryUniqueLimit(t *testing.T) {
	for _, tc := range []struct {
		count int
		more  bool
		state string
	}{{1024, false, "complete"}, {1025, false, "truncated"}, {1024, true, "truncated"}} {
		entries := []string{`{"id":" "}`, `{"id":"m0000"}`}
		for i := 0; i < tc.count; i++ {
			entries = append(entries, fmt.Sprintf(`{"id":"m%04d"}`, i))
		}
		body := fmt.Sprintf(`{"data":[%s],"has_more":%t,"last_id":"next"}`, strings.Join(entries, ","), tc.more)
		calls := 0
		list := testModelList(t, providerconfig.Resolved{Protocol: providerconfig.ProtocolAnthropicMessages, BaseURL: "https://example.invalid"},
			listTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return listResponse(200, body), nil
			}))
		got, err := list.Discover(t.Context())
		if err != nil || calls != 1 || got.State != tc.state || len(got.IDs) != 1024 || got.IDs[0] != "m0000" || got.IDs[1023] != "m1023" {
			t.Errorf("unique=%d more=%t: state=%q err=%v calls=%d count=%d", tc.count, tc.more, got.State, err, calls, len(got.IDs))
		}
	}
}

func TestDiscoveryLimitAfterGzip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := 1 << 20
		if strings.HasPrefix(r.URL.Path, "/large/") {
			n++
		}
		w.Header().Set("Content-Encoding", "gzip")
		writer := gzip.NewWriter(w)
		defer writer.Close()
		const body = `{"data":[]}`
		_, _ = io.WriteString(writer, body+strings.Repeat(" ", n-len(body)))
	}))
	defer server.Close()
	for _, headers := range []map[string]string{nil, {"Accept-Encoding": "gzip"}} {
		config := providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: server.URL, Headers: headers}
		if got, err := testModelList(t, config, nil).Discover(t.Context()); err != nil || got.State != "complete" {
			t.Error("valid compressed list at byte limit was rejected")
		}
		config.BaseURL += "/large"
		list := testModelList(t, config, nil)
		if got, err := list.Discover(t.Context()); !errors.Is(err, ModelListError("response_too_large")) || !matchesFailure(providerapi.FailureOf(err), "response_invalid", 0) || got.IDs != nil {
			t.Error("oversized compressed list accepted")
		}
		if got, err := list.Probe(t.Context()); err != nil || got.Network.State != "ok" || got.Auth.State != "unknown" || got.Auth.Reason != "response_too_large" || !matchesFailure(got.Auth.Failure, "response_invalid", 0) {
			t.Error("probe misclassified oversized response")
		}
	}
}

func TestDiscoverySharesContextAndStopsAfterCancellation(t *testing.T) {
	deadline := time.Now().Add(5 * time.Second)
	ctx, stop := context.WithDeadline(t.Context(), deadline)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	calls := 0
	list := testModelList(t, providerconfig.Resolved{Protocol: providerconfig.ProtocolAnthropicMessages, BaseURL: "https://example.invalid"},
		listTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if got, ok := req.Context().Deadline(); !ok || !got.Equal(deadline) || req.Context().Err() != nil {
				t.Error("page request lost caller deadline or executed after cancellation")
			}
			if calls == 2 {
				cancel(errors.New("synthetic-private-cause"))
			}
			return listResponse(200, fmt.Sprintf(`{"data":[{"id":"partial"}],"has_more":true,"last_id":"p%d"}`, calls)), nil
		}))
	if got, err := list.Discover(ctx); !errors.Is(err, listCancelled) || providerapi.FailureOf(err) != nil || got.IDs != nil || calls != 2 {
		t.Fatal("mid-page cancellation did not discard partial results and stop pagination")
	}
	expired, stopExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stopExpired()
	for _, tc := range []struct {
		ctx     context.Context
		want    ModelListError
		failure string
	}{{ctx, listCancelled, ""}, {expired, listDeadline, "timeout"}} {
		if _, err := list.Probe(tc.ctx); !errors.Is(err, tc.want) || !matchesFailure(providerapi.FailureOf(err), tc.failure, 0) {
			t.Error("wrong interrupted probe code")
		}
		if _, err := list.Discover(tc.ctx); !errors.Is(err, tc.want) || !matchesFailure(providerapi.FailureOf(err), tc.failure, 0) {
			t.Error("wrong interrupted discovery code")
		}
	}
	if calls != 2 {
		t.Error("a cancelled or expired operation sent an HTTP request")
	}
}
