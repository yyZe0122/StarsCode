// Package providerhttp contains shared HTTP mechanics for JSON model providers.
package providerhttp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const DefaultMaxResponseBytes int64 = 4 << 20

func ParseBaseURL(label, value string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("%s base URL must be an absolute HTTP(S) URL", label)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("%s base URL must not contain userinfo, query, or fragment", label)
	}
	return parsed, nil
}

func Endpoint(base *url.URL, endpoint string) (*url.URL, error) {
	reference, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || reference.IsAbs() || reference.Host != "" || reference.Fragment != "" || !strings.HasPrefix(reference.Path, "/") {
		return nil, errors.New("provider endpoint must be an absolute path with an optional query")
	}
	result := *base
	basePath := strings.TrimRight(base.Path, "/")
	path := reference.Path
	if strings.HasSuffix(basePath, "/v1") && strings.HasPrefix(path, "/v1/") {
		path = strings.TrimPrefix(path, "/v1")
	}
	result.Path = basePath + path
	result.RawPath = ""
	result.RawQuery = reference.RawQuery
	return &result, nil
}

func Headers(values map[string]string) (http.Header, error) {
	headers := make(http.Header, len(values))
	for name, value := range values {
		name = strings.TrimSpace(name)
		if name == "" || strings.ContainsAny(name, "\r\n:") {
			return nil, errors.New("provider header name is invalid")
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("provider header %q contains a newline", name)
		}
		headers.Set(name, value)
	}
	return headers, nil
}

func ApplyHeaders(request *http.Request, headers http.Header) {
	for name, values := range headers {
		request.Header.Del(name)
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
}

// Any configured header or endpoint query may carry credentials. When present,
// use local diagnostics to prevent remote echoes, including partial values.
func RedactErrors(apiKey string, headers http.Header, endpoint string) bool {
	return apiKey != "" || len(headers) != 0 || strings.Contains(endpoint, "?")
}

// Keep the signal used by compact-and-retry without wrapping the remote text.
func RedactedDetail(detail error, fallback string) error {
	if providerapi.IsContextOverflow(detail) {
		fallback += " (context_length_exceeded)"
	}
	return errors.New(fallback)
}

func ReadLimited(reader io.Reader, maximum int64) ([]byte, error) {
	limited := io.LimitReader(reader, maximum+1)
	payload, err := io.ReadAll(limited)
	if err != nil {
		return nil, bodyReadError(err)
	}
	if int64(len(payload)) > maximum {
		return nil, errors.New("provider response body exceeds configured limit")
	}
	return payload, nil
}

// A transport error can quote a malformed HTTP trailer. Only propagate
// trusted sentinel errors needed for cancellation, limits and retries.
func bodyReadError(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	for _, cause := range []error{context.DeadlineExceeded, io.ErrUnexpectedEOF, bufio.ErrTooLong} {
		if errors.Is(err, cause) {
			return providerapi.WithFailure(cause, ResponseFailure(cause))
		}
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return providerapi.WithFailure(context.DeadlineExceeded, transportFailure(err))
	}
	return providerapi.WithFailure(errors.New("cannot read provider response"), transportFailure(err))
}

func NetworkError(provider string, ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return &providerapi.ProviderError{Provider: provider, Kind: providerapi.ErrorUnavailable, Err: context.Canceled}
	}
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		(errors.As(err, &networkError) && networkError.Timeout()) {
		failure := transportFailure(err)
		if failure.Code == "transport_unknown" {
			failure = providerapi.NewFailure("timeout")
		}
		return &providerapi.ProviderError{
			Failure: failure, Provider: provider, Kind: providerapi.ErrorTimeout, Retryable: true, Err: context.DeadlineExceeded,
		}
	}
	return &providerapi.ProviderError{
		Failure: transportFailure(err), Provider: provider, Kind: providerapi.ErrorUnavailable, Retryable: true, Err: errors.New("HTTP request failed"),
	}
}

type modelDispatchKey struct{}

// A request and its protocol fallback run serially. The adapter owns the
// current snapshot until it returns, even when the caller has cancelled.
type modelDispatch struct {
	start func() error
	usage providerapi.Usage
}

func WithModelDispatch(ctx context.Context, start func() error) context.Context {
	return context.WithValue(ctx, modelDispatchKey{}, &modelDispatch{start: start})
}

func ReportUsage(ctx context.Context, u providerapi.Usage) {
	if d, ok := ctx.Value(modelDispatchKey{}).(*modelDispatch); ok {
		d.usage = u
	}
}

func ReportedUsage(ctx context.Context) providerapi.Usage {
	if d, ok := ctx.Value(modelDispatchKey{}).(*modelDispatch); ok {
		return d.usage
	}
	return providerapi.Usage{}
}

func Dispatch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Value(modelDispatchKey{}).(*modelDispatch); ok {
		d.usage = providerapi.Usage{}
		return d.start()
	}
	return nil
}

// Do keeps the shared client's normal behavior outside a single attempt.
// Only a complete HTTP error response can supply rejection evidence. Once a
// successful status opens a stream, no later frame can establish it.
func Do(provider string, client *http.Client, req *http.Request, singleAttempt bool, classify func([]byte) providerapi.RequestRejection, usage ErrorUsage) (*http.Response, error) {
	if singleAttempt {
		req.GetBody = nil
		once := *client
		once.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &once
	}
	if err := Dispatch(req.Context()); err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, NetworkError(provider, req.Context(), err)
	}
	if !singleAttempt || response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	if response.StatusCode != http.StatusTooManyRequests || classify == nil {
		defer response.Body.Close()
		return nil, StatusError(provider, response, usage)
	}
	failure := &providerapi.ProviderError{
		Provider: provider, Kind: providerapi.ErrorRateLimited, StatusCode: response.StatusCode,
		Err: errors.New("provider rejected the request"),
	}
	raw, readErr := ReadStatus(response, 16<<10, usage)
	if closeErr := response.Body.Close(); readErr == nil && closeErr == nil && req.Context().Err() == nil {
		failure.Rejection = classify(raw)
	}
	failure.Failure = StatusFailure(response, failure.Rejection)
	return nil, failure
}

type ErrorUsage func(*http.Response, []byte) providerapi.Usage

// A complete error envelope may still contain a billable receipt. Only
// decode the protocol's own top-level usage, never fields in an error echo.
func ReadStatus(response *http.Response, limit int64, usage ErrorUsage) ([]byte, error) {
	raw, err := ReadLimited(response.Body, limit)
	if err == nil && response.Request != nil {
		ReportUsage(response.Request.Context(), usage(response, raw))
	}
	return raw, err
}

func StatusError(provider string, response *http.Response, usage ErrorUsage) error {
	kind := providerapi.ErrorProtocol
	retryable := false
	switch response.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		kind = providerapi.ErrorInvalidRequest
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = providerapi.ErrorAuthentication
	case http.StatusTooManyRequests:
		kind, retryable = providerapi.ErrorRateLimited, true
	default:
		if response.StatusCode >= 500 {
			kind, retryable = providerapi.ErrorUnavailable, true
		}
	}
	message := "provider rejected the request"
	var raw []byte
	if response.Body != nil {
		raw, _ = ReadStatus(response, 16<<10, usage)
	}
	var details struct {
		Error struct {
			Message string          `json:"message"`
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &details) == nil && details.Error.Message != "" {
		message = strings.Join(strings.Fields(details.Error.Message), " ")
		if len(message) > 1500 {
			message = message[:1500]
		}
		if details.Error.Type != "" {
			message = details.Error.Type + ": " + message
		}
		if len(details.Error.Code) > 0 && len(details.Error.Code) < 160 {
			message += " (" + string(details.Error.Code) + ")"
		}
	}
	detail := errors.New(message)
	detail = RedactedDetail(detail, "provider rejected the request")
	var evidence providerapi.RequestRejection
	if response.StatusCode == 429 {
		evidence = Rejection(raw)
	}
	return &providerapi.ProviderError{
		Failure: StatusFailure(response, evidence), Provider: provider, Kind: kind, StatusCode: response.StatusCode, Retryable: retryable,
		RetryAfter: ParseRetryAfter(response.Header.Get("Retry-After")), Err: detail,
	}
}

func Invalid(provider string, err error) error {
	return &providerapi.ProviderError{Failure: providerapi.NewFailure("invalid_request"), Provider: provider, Kind: providerapi.ErrorInvalidRequest, Err: err}
}

func Protocol(provider string, err error) error {
	// Decoder errors can include a value from the response.
	switch problem := err.(type) {
	case *json.SyntaxError:
		err = fmt.Errorf("invalid JSON response at byte %d", problem.Offset)
	case *json.UnmarshalTypeError:
		err = fmt.Errorf("invalid response field type at byte %d", problem.Offset)
	}
	return &providerapi.ProviderError{Failure: ResponseFailure(err), Provider: provider, Kind: providerapi.ErrorProtocol, Retryable: true, Err: err}
}

// ParseRetryAfter accepts a delay in seconds or an HTTP date.
func ParseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if wait := time.Until(when); wait > 0 {
			return wait
		}
	}
	return 0
}

// NewClient permits long streaming generations while bounding connection setup
// and the entire request. Callers can impose shorter operation deadlines.
func NewClient() *http.Client {
	transport := NewTransport()
	transport.ResponseHeaderTimeout = 180 * time.Second
	return &http.Client{Transport: transport, Timeout: 20 * time.Minute}
}
