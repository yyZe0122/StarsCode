package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestProviderRedactsRemoteFailures(t *testing.T) {
	const secret = "synthetic-provider-sentinel=#\"value"
	request := providerapi.CompletionRequest{Model: "test", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "hello"}}}
	for _, protocol := range []struct {
		name, header, terminal string
	}{
		{providerconfig.ProtocolOpenAIChat, "Authorization", `{"choices":[{"finish_reason":%q}]}`},
		{providerconfig.ProtocolOpenAIResponses, "Authorization", `{"status":"incomplete","incomplete_details":{"reason":%q}}`},
		{providerconfig.ProtocolAnthropicMessages, "X-Api-Key", `{"stop_reason":%q}`},
		{providerconfig.ProtocolGeminiGenerate, "X-Goog-Api-Key", `{"promptFeedback":{"blockReason":%q}}`},
	} {
		for _, mode := range []string{"status", "stream", "terminal"} {
			t.Run(protocol.name+"/"+mode, func(t *testing.T) {
				config := providerconfig.Resolved{Protocol: protocol.name, ProviderID: "test"}
				header := protocol.header
				if mode == "stream" {
					header = "X-Custom-Auth"
					config.Headers = map[string]string{header: "Token " + secret}
				} else {
					config.APIKey = secret
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					echo := r.Header.Get(header)
					if !strings.Contains(echo, secret) {
						t.Error("missing fixture credential")
					}
					switch mode {
					case "status":
						w.Header().Set("Retry-After", "7")
						w.WriteHeader(http.StatusTooManyRequests)
						fmt.Fprintf(w, `{"error":{"message":%[1]q,"type":%[1]q,"code":%[1]q,"param":%[1]q}}`, echo)
					case "stream":
						body := `{"type":"error","error":{"type":"server_error","message":%q}}`
						if protocol.name == providerconfig.ProtocolOpenAIResponses {
							body = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":%q}}}`
						}
						fmt.Fprintf(w, "data: "+body+"\n\n", echo)
					case "terminal":
						fmt.Fprintf(w, protocol.terminal, echo)
					}
				}))
				defer server.Close()
				config.BaseURL = server.URL
				p, err := NewConfigured(config)
				if err != nil {
					t.Fatal(err)
				}
				assertError := func(err error, kind providerapi.ErrorKind, status int, delay time.Duration) {
					t.Helper()
					var remote *providerapi.ProviderError
					if !errors.As(err, &remote) || remote.Kind != kind || remote.StatusCode != status || !remote.Retryable || remote.RetryAfter != delay {
						t.Fatal("lost error classification or retry information")
					}
					for cause := err; cause != nil; cause = errors.Unwrap(cause) {
						if strings.Contains(cause.Error(), "synthetic-provider-sentinel") {
							t.Fatal("remote credential echoed in error chain")
						}
					}
				}
				switch mode {
				case "status":
					_, err := p.Complete(t.Context(), request)
					assertError(err, providerapi.ErrorRateLimited, 429, 7*time.Second)
					_, err = providerapi.CollectStream(t.Context(), p, request)
					assertError(err, providerapi.ErrorRateLimited, 429, 7*time.Second)
					if protocol.name == providerconfig.ProtocolOpenAIResponses {
						compactor := p.(interface {
							Compact(context.Context, providerapi.CompletionRequest, string) (*providerapi.Replay, providerapi.Usage, error)
						})
						_, _, err := compactor.Compact(t.Context(), request, "")
						assertError(err, providerapi.ErrorRateLimited, 429, 7*time.Second)
					}
				case "stream":
					_, err := providerapi.CollectStream(t.Context(), p, request)
					assertError(err, providerapi.ErrorUnavailable, 0, 0)
				case "terminal":
					response, err := p.Complete(t.Context(), request)
					if err != nil || response.Outcome != providerapi.CompletionUnknown || response.FinishReason != "unknown" {
						t.Fatal("untrusted finish reason was not safely classified")
					}
				}
			})
		}
	}
}

func TestRedactedChatFormatFallbackAndOverflow(t *testing.T) {
	const secret = "synthetic-query-sentinel"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ResponseFormat struct{ Type string } `json:"response_format"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Query().Get("key") != secret {
			t.Error("invalid fixture request")
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		switch body.ResponseFormat.Type {
		case "json_schema":
			fmt.Fprintf(w, `{"error":{"message":"unsupported value %s","param":"response_format"}}`, secret)
		case "json_object":
			fmt.Fprintf(w, `{"error":{"message":"maximum context length exceeded %s"}}`, secret)
		default:
			t.Error("unexpected response format")
		}
	}))
	defer server.Close()
	p, err := NewConfigured(providerconfig.Resolved{Protocol: providerconfig.ProtocolOpenAIChat, BaseURL: server.URL, CompletionPath: "/chat?key=" + secret})
	if err != nil {
		t.Fatal(err)
	}
	request := providerapi.CompletionRequest{Model: "model", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "hello"}},
		ResponseSchema: &providerapi.JSONSchema{Name: "answer", Schema: json.RawMessage(`{"type":"object"}`)}}
	_, err = p.Complete(t.Context(), request)
	if !providerapi.IsContextOverflow(err) || strings.Contains(err.Error(), secret) {
		t.Fatal("redaction lost format fallback, overflow classification, or query privacy")
	}
}
