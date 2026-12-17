package providers

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type listTransport func(*http.Request) (*http.Response, error)

func (f listTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func listResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func testModelList(t *testing.T, config providerconfig.Resolved, transport http.RoundTripper) *ModelList {
	t.Helper()
	list, err := NewModelList(config, transport)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestModelListProtocols(t *testing.T) {
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("followed a remote list URL")
	}))
	defer trap.Close()
	cursor := trap.URL + "/elsewhere?other=1&key=bad +#"
	for _, tc := range []struct {
		protocol, base, path, query, cursorKey string
		header, value, version                 string
		first, last, state                     string
		ids                                    []string
	}{
		{providerconfig.ProtocolOpenAIChat, "/tenant", "/tenant/v1/models", "", "",
			"Authorization", "Bearer fixture", "",
			`{"data":[{"id":"vendor/a"},{"id":"B"}]}`, "", "complete", []string{"B", "vendor/a"}},
		{providerconfig.ProtocolOpenAIResponses, "/tenant%2Fname/v1/", "/tenant%2Fname/v1/models", "", "",
			"Authorization", "Bearer override", "",
			fmt.Sprintf(`{"data":[{"id":"C"}],"next":%q}`, trap.URL), "", "truncated", []string{"C"}},
		{providerconfig.ProtocolAnthropicMessages, "/tenant/v1/", "/tenant/v1/models", "limit=100", "after_id",
			"X-Api-Key", "fixture", "2023-06-01",
			fmt.Sprintf(`{"data":[{"id":"C"}],"has_more":true,"last_id":%q}`, cursor),
			`{"data":[{"id":"A"},{"id":"C"}],"has_more":false,"last_id":"ignored"}`, "complete", []string{"A", "C"}},
		{providerconfig.ProtocolGeminiGenerate, "/tenant/v1beta/", "/tenant/v1beta/models", "pageSize=100", "pageToken",
			"X-Goog-Api-Key", "fixture", "",
			fmt.Sprintf(`{"models":[{"name":"models/embed","supportedGenerationMethods":["embedContent"]},{"name":"models/models/B","supportedGenerationMethods":["countTokens","generateContent"]}],"nextPageToken":%q}`, cursor),
			`{"models":[{"name":"models/vendor/a","supportedGenerationMethods":["generateContent"]},{"name":"ignored"}]}`, "complete", []string{"models/B", "vendor/a"}},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				if r.Method != http.MethodGet || r.URL.EscapedPath() != tc.path || r.ContentLength != 0 {
					t.Error("unexpected list route, method or request body")
				}
				if r.Header.Get(tc.header) != tc.value || r.Header.Get("Anthropic-Version") != tc.version ||
					r.Header.Get("X-Instance") != "fixture-header" || r.Header.Get("Accept") != "application/json" {
					t.Error("unexpected instance headers")
				}
				if call <= 2 {
					if r.URL.RawQuery != tc.query {
						t.Error("unexpected first-page query")
					}
					_, _ = io.WriteString(w, tc.first)
					return
				}
				want, _ := url.ParseQuery(tc.query)
				want.Set(tc.cursorKey, cursor)
				if call != 3 || tc.last == "" || r.URL.RawQuery != want.Encode() {
					t.Error("unexpected continuation request")
				}
				_, _ = io.WriteString(w, tc.last)
			}))
			defer server.Close()
			config := providerconfig.Resolved{Protocol: tc.protocol, BaseURL: server.URL + tc.base, APIKey: "fixture",
				CompletionPath: "/inference?key=unused", Headers: map[string]string{"X-Instance": "fixture-header"}}
			if tc.protocol == providerconfig.ProtocolOpenAIResponses {
				config.Headers["authorization"] = tc.value
			}
			list := testModelList(t, config, nil)
			probe, err := list.Probe(t.Context())
			if err != nil || calls.Load() != 1 || probe.Network.State != "ok" || probe.Auth != (HTTPObservation{State: "unknown"}) {
				t.Fatalf("probe = %+v, err = %v, calls = %d", probe, err, calls.Load())
			}
			got, err := list.Discover(t.Context())
			wantCalls := int32(2)
			if tc.last != "" {
				wantCalls++
			}
			if err != nil || calls.Load() != wantCalls || got.State != tc.state || !slices.Equal(got.IDs, tc.ids) {
				t.Errorf("discovery state = %q, err = %v, calls = %d, IDs = %d", got.State, err, calls.Load(), len(got.IDs))
			}
		})
	}
}

func TestModelListAuthenticationEvidence(t *testing.T) {
	const openAI = "https://api.openai.com"
	for _, tc := range []struct {
		base, protocol, key, override, value, auth string
	}{
		{openAI, providerconfig.ProtocolOpenAIChat, "", "", "", "unknown"},
		{openAI, providerconfig.ProtocolOpenAIChat, "fixture", "Authorization", "Basic fixture", "unknown"},
		{openAI, providerconfig.ProtocolOpenAIChat, "fixture", "authorization", "Bearer ", "unknown"},
		{openAI, providerconfig.ProtocolOpenAIChat, "fixture", "", "", "ok"},
		{"https://API.OPENAI.COM:443/v1", providerconfig.ProtocolOpenAIResponses, "", "authorization", "Bearer fixture", "ok"},
		{"http://api.openai.com", providerconfig.ProtocolOpenAIChat, "fixture", "", "", "unknown"},
		{openAI + ".invalid", providerconfig.ProtocolOpenAIChat, "fixture", "", "", "unknown"},
		{openAI + ":8443", providerconfig.ProtocolOpenAIChat, "fixture", "", "", "unknown"},
		{openAI + "/gateway", providerconfig.ProtocolOpenAIChat, "fixture", "", "", "unknown"},
		{openAI, providerconfig.ProtocolAnthropicMessages, "fixture", "", "", "unknown"},
		{"https://api.anthropic.com", providerconfig.ProtocolAnthropicMessages, "", "x-api-key", "fixture", "ok"},
		{"https://api.anthropic.com", providerconfig.ProtocolAnthropicMessages, "fixture", "x-api-key", "", "unknown"},
		{"https://generativelanguage.googleapis.com", providerconfig.ProtocolGeminiGenerate, "fixture", "", "", "ok"},
		{"https://generativelanguage.googleapis.com", providerconfig.ProtocolGeminiGenerate, "fixture", "X-Goog-Api-Key", "", "unknown"},
	} {
		config := providerconfig.Resolved{Protocol: tc.protocol, BaseURL: tc.base, APIKey: tc.key, Headers: map[string]string{}}
		if tc.override != "" {
			config.Headers[tc.override] = tc.value
		}
		config.AnthropicVersion = "custom-version"
		if tc.protocol == providerconfig.ProtocolAnthropicMessages && tc.key != "" {
			config.Headers["anthropic-version"] = "override-version"
		}
		list := testModelList(t, config, listTransport(func(req *http.Request) (*http.Response, error) {
			if tc.override != "" && req.Header.Get(tc.override) != tc.value {
				t.Error("credential override missing")
			}
			if tc.protocol == providerconfig.ProtocolAnthropicMessages {
				want := "custom-version"
				if tc.key != "" {
					want = "override-version"
				}
				if req.Header.Get("Anthropic-Version") != want {
					t.Error("version override missing")
				}
			}
			if tc.protocol == providerconfig.ProtocolGeminiGenerate {
				return listResponse(200, `{"models":[]}`), nil
			}
			return listResponse(200, `{"data":[]}`), nil
		}))
		got, err := list.Probe(t.Context())
		if err != nil || got.Network.State != "ok" || got.Auth != (HTTPObservation{State: tc.auth}) {
			t.Errorf("%s at %s: probe = %+v, err = %v", tc.protocol, tc.base, got, err)
		}
	}
}

func TestModelListRejectsInvalidInputsLocally(t *testing.T) {
	valid := providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: "https://example.invalid"}
	deny := listTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid input caused a network request")
		return nil, nil
	})
	reject := func(config providerconfig.Resolved, want error) {
		t.Helper()
		list, err := NewModelList(config, deny)
		if list != nil || err != want {
			t.Error("invalid list input was not rejected with its fixed error")
		}
	}
	for _, raw := range []string{"", "/relative", "ftp://example.invalid", "https://:443", "https://example.invalid:99999",
		"https://user:credential@example.invalid", "https://example.invalid?", "https://example.invalid?key=credential",
		"https://example.invalid#", "https://example.invalid#fragment", "https://example.invalid/%xx"} {
		config := valid
		config.BaseURL = raw
		reject(config, providerconfig.ErrInvalid)
	}
	for _, name := range []string{"HOST", ":authority", "X-Forwarded-Host", "x_forwarded_uri", "Forwarded", "X-Original-URL",
		"X-Rewrite-Url", "X-HTTP-Method-Override", "Proxy-Authorization", "X-Proxy-Authorization", "Proxy-Connection", "Connection", "Transfer-Encoding", "content-length", "Bad Name"} {
		config := valid
		config.Headers = map[string]string{name: "fixture"}
		reject(config, providerconfig.ErrInvalid)
	}
	config := valid
	config.Protocol = "invalid"
	reject(config, providerconfig.ErrInvalid)
	config = valid
	config.Headers = map[string]string{"Authorization": "one", "authorization": "two"}
	reject(config, providerconfig.ErrInvalid)
	config.Headers = map[string]string{"Authorization": "fixture\r\nHost: other"}
	reject(config, providerconfig.ErrInvalid)
	config.Headers = map[string]string{"X-Token": "{file:synthetic}"}
	reject(config, ModelListError("credential_unavailable"))
	config = valid
	config.APIKey = "{env:SYNTHETIC}"
	reject(config, ModelListError("credential_unavailable"))
	config.APIKey = "fixture\x00"
	reject(config, providerconfig.ErrInvalid)
}

func TestModelListRedirectAndInstanceIsolation(t *testing.T) {
	var escaped, calls atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { escaped.Add(1) }))
	defer trap.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if r.Header.Get("Authorization") != "Bearer key-"+id || r.Header.Get("X-Custom") != "header-"+id {
			t.Error("credentials crossed instances")
		}
		w.Header().Set("Location", trap.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	headers := map[string]string{}
	makeList := func(id string) *ModelList {
		headers["X-Custom"] = "header-" + id
		return testModelList(t, providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: server.URL + "/" + id,
			Headers: headers, APIKey: "key-" + id}, nil)
	}
	for _, list := range []*ModelList{makeList("first"), makeList("second")} {
		probe, err := list.Probe(t.Context())
		if err != nil || probe.Network.State != "ok" || probe.Auth.State != "unknown" || probe.Auth.Reason != "redirect_blocked" || !matchesFailure(probe.Auth.Failure, "http_unknown", 307) {
			t.Error("redirect did not preserve HTTP evidence")
		}
		if _, err := list.Discover(t.Context()); !errors.Is(err, ModelListError("redirect_blocked")) || !matchesFailure(providerapi.FailureOf(err), "http_unknown", 307) {
			t.Error("redirect was not blocked")
		}
	}
	if calls.Load() != 4 || escaped.Load() != 0 {
		t.Fatal("unexpected request to redirect target or wrong number of requests")
	}
}

func TestModelListTLSFailure(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("untrusted TLS peer received request")
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	tr := server.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.RootCAs = x509.NewCertPool()
	list := testModelList(t, providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: server.URL, APIKey: "fixture"}, tr)
	probe, err := list.Probe(t.Context())
	if err != nil || probe.Network.State != "failed" || probe.Network.Reason != "remote_unavailable" || !matchesFailure(probe.Network.Failure, "tls", 0) || probe.Auth.State != "unknown" {
		t.Fatal("TLS failure must not attest reachability or authentication")
	}
}

func matchesFailure(f *providerapi.Failure, code string, status int) bool {
	if code == "" {
		return f == nil
	}
	return f != nil && f.Valid() && f.Code == code && f.HTTPStatus == status
}

func TestModelListFailuresAreFixedCodes(t *testing.T) {
	const secret = "synthetic-list-secret"
	config := providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: "https://api.openai.com", APIKey: secret}
	for _, tc := range []struct {
		status                       int
		network, auth, code, failure string
	}{
		{0, "failed", "unknown", "remote_unavailable", "transport_unknown"},
		{200, "ok", "unknown", "response_invalid", "response_invalid"},
		{201, "ok", "unknown", "response_invalid", "response_invalid"},
		{302, "ok", "unknown", "redirect_blocked", "http_unknown"},
		{401, "ok", "failed", "auth_required", "http_authentication"},
		{403, "ok", "unknown", "forbidden", "http_permission"},
		{404, "ok", "unknown", "unsupported", "http_unknown"},
		{405, "ok", "unknown", "unsupported", "http_unknown"},
		{407, "failed", "unknown", "remote_unavailable", "proxy_authentication"},
		{429, "ok", "unknown", "rate_limited", "http_unknown"},
		{500, "ok", "unknown", "remote_unavailable", "http_upstream"},
		{501, "ok", "unknown", "unsupported", "http_upstream"},
		{503, "ok", "unknown", "remote_unavailable", "http_upstream"},
	} {
		list := testModelList(t, config, listTransport(func(req *http.Request) (*http.Response, error) {
			if tc.status == 0 {
				return nil, errors.New("TLS handshake failed: " + secret)
			}
			resp := listResponse(tc.status, fmt.Sprintf(`{"error":{"message":%q},"data":[]}`, req.Header.Get("Authorization")))
			resp.Header.Set("Location", "https://%zz/"+secret)
			if tc.status == 201 {
				resp.Body = io.NopCloser(iotest.ErrReader(errors.New("trailer: " + secret)))
			} else if tc.status == 407 {
				resp.Body = nil
			}
			return resp, nil
		}))
		probe, probeErr := list.Probe(t.Context())
		got, err := list.Discover(t.Context())
		if strings.Contains(fmt.Sprint(probe, probeErr, got, err), secret) {
			t.Fatal("credential echoed in probe, discovery or error")
		}
		if probeErr != nil || probe.Network.State != tc.network || probe.Auth.State != tc.auth || probe.ListUnsupported != (tc.code == "unsupported") {
			t.Errorf("status %d: probe = %+v, err = %v", tc.status, probe, probeErr)
		}
		status := tc.status
		if status >= 200 && status < 300 {
			status = 0
		}
		observed := probe.Auth.Failure
		if tc.network == "failed" {
			observed = probe.Network.Failure
		}
		reported := providerapi.FailureOf(err)
		if tc.code == "unsupported" {
			reported = got.Failure
		}
		if !matchesFailure(observed, tc.failure, status) || !matchesFailure(reported, tc.failure, status) {
			t.Errorf("status %d: probe failure %+v, discovery failure %+v", tc.status, observed, reported)
		}
		if tc.code == "unsupported" {
			if err != nil || got.State != "unsupported" || got.IDs == nil || len(got.IDs) != 0 {
				t.Errorf("status %d: unsupported list misclassified", tc.status)
			}
		} else if !errors.Is(err, ModelListError(tc.code)) || got.IDs != nil || got.State != "" || probe.Network.Reason+probe.Auth.Reason != tc.code {
			t.Errorf("status %d: wrong failure code or partial result", tc.status)
		}
	}
}
