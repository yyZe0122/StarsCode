package providers

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
	"golang.org/x/net/http/httpguts"
)

const maxModelPageBytes = 512 << 10

// ModelListError contains only a fixed code. Never wrap transport, header,
// decoding or context cause errors, which can include private request data.
type ModelListError string

func (e ModelListError) Error() string { return string(e) }

const (
	listUnsupported  ModelListError = "unsupported"
	listAuthRequired ModelListError = "auth_required"
	listUnavailable  ModelListError = "remote_unavailable"
	listInvalid      ModelListError = "response_invalid"
	listCancelled    ModelListError = "cancelled"
	listDeadline     ModelListError = "deadline_exceeded"
)

var defaultModelListTransport = providerhttp.NewTransport()

// ModelList binds a fixed list request and credentials from one resolved
// HTTP instance. No selection, model, completion path or snapshot is needed.
type ModelList struct {
	protocol  string
	request   *http.Request
	transport http.RoundTripper
	secrets   []string
}

// NewModelList validates locally. A nil transport shares the proxy-aware list transport.
func NewModelList(config providerconfig.Resolved, transport http.RoundTripper) (*ModelList, error) {
	base, err := providerhttp.ParseBaseURL("models", config.BaseURL)
	if err != nil || base.Hostname() == "" || strings.ContainsAny(config.BaseURL, "?#") || strings.HasSuffix(base.Host, ":") {
		return nil, providerconfig.ErrInvalid
	}
	if port := base.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, providerconfig.ErrInvalid
		}
	}
	version, query := "/v1", ""
	authHeader, prefix := "Authorization", "Bearer "
	switch config.Protocol {
	case providerconfig.ProtocolOpenAIChat, providerconfig.ProtocolOpenAIResponses:
	case providerconfig.ProtocolAnthropicMessages:
		query, authHeader, prefix = "?limit=100", "X-Api-Key", ""
	case providerconfig.ProtocolGeminiGenerate:
		version, query, authHeader, prefix = "/v1beta", "?pageSize=100", "X-Goog-Api-Key", ""
	default:
		return nil, providerconfig.ErrInvalid
	}
	// Preserve the escaped base path, including encoded slashes.
	target := strings.TrimRight(base.String(), "/")
	if !strings.HasSuffix(strings.TrimRight(base.EscapedPath(), "/"), version) {
		target += version
	}
	req, err := http.NewRequest(http.MethodGet, target+"/models"+query, nil)
	if err != nil || !httpguts.ValidHeaderFieldValue(config.APIKey) {
		return nil, providerconfig.ErrInvalid
	}
	req.Header.Set("Accept", "application/json")
	if config.APIKey != "" {
		req.Header.Set(authHeader, prefix+config.APIKey)
	}
	if config.Protocol == providerconfig.ProtocolAnthropicMessages {
		version := strings.TrimSpace(config.AnthropicVersion)
		if version == "" {
			version = "2023-06-01"
		}
		if !httpguts.ValidHeaderFieldValue(version) {
			return nil, providerconfig.ErrInvalid
		}
		req.Header.Set("Anthropic-Version", version)
	}
	headers, err := providerhttp.Headers(config.Headers)
	if err != nil || len(headers) != len(config.Headers) {
		return nil, providerconfig.ErrInvalid
	}
	secrets := []string{strings.TrimSpace(config.APIKey)}
	for name, value := range config.Headers {
		if !allowedListHeader(name) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, providerconfig.ErrInvalid
		}
		secrets = append(secrets, strings.TrimSpace(value))
	}
	for _, value := range secrets {
		if (strings.HasPrefix(value, "{env:") || strings.HasPrefix(value, "{file:")) && strings.HasSuffix(value, "}") {
			return nil, ModelListError("credential_unavailable")
		}
		// An authentication scheme can be stripped before the value is echoed.
		if i := strings.IndexAny(value, " \t"); i >= 0 {
			secrets = append(secrets, strings.TrimSpace(value[i:]))
		}
	}
	providerhttp.ApplyHeaders(req, headers)
	for _, cookie := range req.Cookies() {
		secrets = append(secrets, cookie.Value)
	}
	if transport == nil {
		transport = defaultModelListTransport
	}
	return &ModelList{protocol: config.Protocol, request: req, transport: transport, secrets: secrets}, nil
}

func allowedListHeader(name string) bool {
	if !httpguts.ValidHeaderFieldName(name) {
		return false
	}
	key := strings.ReplaceAll(strings.ToLower(name), "_", "-")
	switch key {
	case "host", "forwarded", "x-host", "x-http-host", "x-http-host-override", "x-proxy-authorization",
		"x-http-method", "x-http-method-override", "x-method-override", "x-envoy-original-path", "x-envoy-original-host",
		"connection", "keep-alive", "upgrade", "transfer-encoding", "content-length", "te", "trailer":
		return false
	}
	return !strings.HasPrefix(key, "proxy-") && !strings.HasPrefix(key, "x-forwarded-") &&
		!strings.HasPrefix(key, "x-original-") && !strings.HasPrefix(key, "x-rewrite-")
}

// Check the final headers after overrides and the exact HTTPS list endpoint.
func (l *ModelList) authenticatedEndpoint() bool {
	u := l.request.URL
	if u.Scheme != "https" {
		return false
	}
	host, path := strings.TrimSuffix(strings.ToLower(u.Host), ":443"), u.EscapedPath()
	headers := l.request.Header
	switch l.protocol {
	case providerconfig.ProtocolOpenAIChat, providerconfig.ProtocolOpenAIResponses:
		fields := strings.Fields(headers.Get("Authorization"))
		return host == "api.openai.com" && path == "/v1/models" && len(fields) == 2 && strings.EqualFold(fields[0], "Bearer")
	case providerconfig.ProtocolAnthropicMessages:
		return host == "api.anthropic.com" && path == "/v1/models" && strings.TrimSpace(headers.Get("X-Api-Key")) != ""
	case providerconfig.ProtocolGeminiGenerate:
		return host == "generativelanguage.googleapis.com" && path == "/v1beta/models" && strings.TrimSpace(headers.Get("X-Goog-Api-Key")) != ""
	}
	return false
}

type HTTPObservation struct {
	Failure *providerapi.Failure
	State   string
	Reason  string
}

type HTTPProbe struct {
	Network         HTTPObservation
	Auth            HTTPObservation
	ListUnsupported bool
}

// Probe reads exactly the first page. Only cancellation and the caller's
// deadline fail the operation itself; other failures are observations.
func (l *ModelList) Probe(ctx context.Context) (HTTPProbe, error) {
	page, code := l.fetch(ctx, "")
	if code == listCancelled || code == listDeadline {
		return HTTPProbe{}, page.problem(code)
	}
	result := HTTPProbe{Network: HTTPObservation{State: "ok"}, Auth: HTTPObservation{State: "unknown"}}
	switch {
	case !page.received:
		result.Network = HTTPObservation{State: "failed", Reason: string(code), Failure: page.failure}
	case code == listUnsupported:
		result.ListUnsupported = true
		result.Auth.Failure = page.failure
	case code == listAuthRequired:
		result.Auth = HTTPObservation{State: "failed", Reason: string(code), Failure: page.failure}
	case code != "":
		result.Auth.Reason = string(code)
		result.Auth.Failure = page.failure
	case l.authenticatedEndpoint():
		result.Auth.State = "ok"
	}
	return result, nil
}

func listInterruption(err error) ModelListError {
	switch {
	case errors.Is(err, context.Canceled):
		return listCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return listDeadline
	}
	return ""
}

func (l *ModelList) fetch(ctx context.Context, cursor string) (modelPage, ModelListError) {
	req := l.request.Clone(ctx)
	if cursor != "" {
		query := req.URL.Query()
		if l.protocol == providerconfig.ProtocolAnthropicMessages {
			query.Set("after_id", cursor)
		} else {
			query.Set("pageToken", cursor)
		}
		req.URL.RawQuery = query.Encode()
	}
	if code := listInterruption(ctx.Err()); code != "" {
		return modelPage{}, code
	}
	// One exchange only. Never parse or follow a Location, even on the same host.
	resp, err := l.transport.RoundTrip(req)
	if err != nil {
		problem := providerhttp.NetworkError("models", ctx, err)
		page := modelPage{failure: providerapi.FailureOf(problem)}
		if code := listInterruption(problem); code != "" {
			return page, code
		}
		return page, listUnavailable
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	defer resp.Body.Close()
	if code := listInterruption(ctx.Err()); code != "" {
		return modelPage{}, code
	}
	// A challenge from a proxy says nothing about the target service.
	if resp.StatusCode == http.StatusProxyAuthRequired {
		return modelPage{failure: providerhttp.StatusFailure(resp, "")}, listUnavailable
	}
	page := modelPage{received: true}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var evidence providerapi.RequestRejection
		if resp.StatusCode == 429 {
			if raw, err := providerhttp.ReadLimited(resp.Body, 16<<10); err == nil {
				switch l.protocol {
				case providerconfig.ProtocolOpenAIChat, providerconfig.ProtocolOpenAIResponses:
					evidence = providerhttp.OpenAIRejection(raw)
				case providerconfig.ProtocolAnthropicMessages:
					evidence = providerhttp.AnthropicRejection(raw)
				case providerconfig.ProtocolGeminiGenerate:
					evidence = providerhttp.GeminiRejection(raw)
				}
			}
		}
		page.failure = providerhttp.StatusFailure(resp, evidence)
	}
	code := page.read(resp, l.protocol)
	if code != "" && page.failure == nil {
		page.failure = providerapi.NewFailure("response_invalid")
	}
	if stopped := listInterruption(ctx.Err()); stopped != "" {
		return modelPage{}, stopped
	}
	return page, code
}

func (page *modelPage) read(resp *http.Response, protocol string) ModelListError {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return listAuthRequired
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return listUnsupported
	case http.StatusTooManyRequests:
		return "rate_limited"
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "redirect_blocked"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return listUnavailable
	}
	body := io.Reader(resp.Body)
	// A caller-specified Accept-Encoding or injected transport can leave gzip intact.
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		reader, err := gzip.NewReader(body)
		if err != nil {
			return listInvalid
		}
		defer reader.Close()
		body = reader
	default:
		return listInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxModelPageBytes+1))
	if len(raw) > maxModelPageBytes {
		return "response_too_large"
	}
	if err != nil {
		page.failure = providerhttp.ResponseFailure(err)
		if code := listInterruption(err); code != "" {
			return code
		}
		return listInvalid
	}
	return page.decode(protocol, raw, resp.Header.Values("Link"))
}

func (p modelPage) problem(code ModelListError) error {
	if code == listDeadline && p.failure == nil {
		p.failure = providerapi.NewFailure("timeout")
	}
	if p.failure == nil || code == listCancelled {
		return code
	}
	return providerapi.WithFailure(code, p.failure)
}
