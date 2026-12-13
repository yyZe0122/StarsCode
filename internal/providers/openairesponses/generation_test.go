package openairesponses

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func generationFixture(t *testing.T, serve http.HandlerFunc) (*Provider, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 1 {
			http.Error(w, "unexpected replay", http.StatusBadRequest)
			return
		}
		serve(w, r)
	}))
	t.Cleanup(server.Close)
	p, err := New(Config{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return p, &requests
}

const imageCall = `{"type":"image_generation_call","status":"completed","result":"%s"}`

func TestGenerationHTTP(t *testing.T) {
	input := []byte("\x89PNG\r\n\x1a\ninput")
	ref := providerapi.MediaRef{WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "image/png", Bytes: len(input), SHA256: fmt.Sprintf("%x", sha256.Sum256(input))}
	message, err := providerapi.NewMediaMessage(providerapi.RoleUser, "draw", ref)
	if err != nil {
		t.Fatal(err)
	}
	image := make([]byte, providerapi.MaxImageBytes)
	copy(image, "RIFF....WEBPprivate")
	encoded := base64.StdEncoding.EncodeToString(image)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			item := fmt.Sprintf(imageCall, encoded)
			var want string
			if stream {
				item = strings.Replace(item, `"result":`, `"output_format":"webp","result":`, 1) +
					`,{"type":"message","status":"completed","content":[{"type":"output_text","text":"caption"}]}`
				want = "caption"
			}
			p, calls := generationFixture(t, func(w http.ResponseWriter, r *http.Request) {
				var body, wire map[string]any
				expected := `{"model":"actual","store":false,"input":[{"role":"system","content":"rules"},
					{"role":"user","content":[{"type":"input_text","text":"draw"},{"type":"input_image","image_url":"data:image/png;base64,` +
					base64.StdEncoding.EncodeToString(input) + `"}]}],
					"tools":[{"type":"image_generation","action":"generate","output_format":"webp"}],"tool_choice":{"type":"image_generation"}}`
				if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" ||
					json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(expected), &wire) != nil || !reflect.DeepEqual(body, wire) {
					t.Error("wrong generation request")
				}
				fmt.Fprint(w, `{"status":"completed","error":null,"incomplete_details":null,"tools":[{"type":"image_generation","output_format":"webp"}],"output":[`+item+`],"usage":{"input_tokens":7,"output_tokens":3}}`)
			})
			writes := 0
			req := providerapi.CompletionRequest{Model: "actual", Messages: []providerapi.Message{{Role: providerapi.RoleSystem, Content: "rules"}, message},
				Tools:     []providerapi.ToolDefinition{{Name: "ordinary", InputSchema: json.RawMessage(`{}`)}},
				ReadMedia: func(context.Context, providerapi.MediaRef) ([]byte, error) { return input, nil },
				WriteImage: func(ctx context.Context, got []byte) error {
					writes++
					if ctx != t.Context() || !bytes.Equal(got, image) {
						t.Error("wrong image or context")
					}
					return nil
				}}
			var got providerapi.CompletionResponse
			var err error
			if stream {
				got, err = providerapi.CollectStream(t.Context(), p, req)
			} else {
				got, err = p.Complete(t.Context(), req)
			}
			if err != nil || calls.Load() != 1 || writes != 1 || got.Content != want || got.Outcome != providerapi.CompletionComplete ||
				got.Usage.InputTokens != 7 || got.Usage.OutputTokens != 3 || got.Replay != nil || got.Thinking != "" || len(got.ToolCalls) != 0 {
				t.Fatalf("invalid completion or delivery count, calls=%d writes=%d err=%v", calls.Load(), writes, err)
			}
		})
	}
}

func TestGenerationFailures(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte("RIFF....WEBPprivate"))
	call := fmt.Sprintf(imageCall, secret)
	oversize := make([]byte, providerapi.MaxImageBytes+1)
	copy(oversize, "RIFF....WEBP")
	complete := func(output string) string { return `{"status":"completed","output":[` + output + `]}` }
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"one byte over", 200, complete(fmt.Sprintf(imageCall, base64.StdEncoding.EncodeToString(oversize)))},
		{"encoded over", 200, complete(fmt.Sprintf(imageCall, strings.Repeat("A", base64.StdEncoding.EncodedLen(providerapi.MaxImageBytes)+4)))},
		{"body over", 200, complete(call)},
		{"fake WebP", 200, complete(fmt.Sprintf(imageCall, base64.StdEncoding.EncodeToString([]byte("RIFF....JPEG"))))},
		{"bad format", 200, complete(strings.Replace(call, `"result"`, `"output_format":"png","result"`, 1))},
		{"bad base64", 200, complete(fmt.Sprintf(imageCall, secret+"!"))},
		{"newline", 200, complete(fmt.Sprintf(imageCall, secret+`\n`))},
		{"duplicate result", 200, complete(strings.Replace(call, `"result"`, `"result":"other","result"`, 1))},
		{"missing", 200, complete("")},
		{"multiple", 200, complete(call + "," + call)},
		{"nested second image", 200, complete(call + `,{"type":"reasoning","summary":[` + call + `]}`)},
		{"partial", 200, complete(strings.Replace(call, "completed", "generating", 1))},
		{"conflicting error", 200, complete(strings.Replace(call, `"result"`, `"error":{"message":"private"},"result"`, 1))},
		{"partial payload", 200, complete(strings.Replace(call, `"result"`, `"partial_image_b64":"private","result"`, 1))},
		{"incomplete", 200, strings.Replace(complete(call), "completed", "incomplete", 1)},
		{"refusal", 200, complete(call + `,{"type":"message","content":[{"type":"refusal","refusal":""}]}`)},
		{"text echo", 200, complete(call + `,{"type":"message","content":[{"type":"output_text","text":"` + secret + `"}]}`)},
		{"function", 200, complete(call + "," + completedTool)},
		{"error", 200, `{"status":"failed","error":{"message":"` + secret + `"}}`},
		{"HTTP echo", 503, `{"error":{"message":"data:image/webp;base64,` + secret + `"}}`},
		{"overflow", 400, `{"error":{"message":"maximum context length exceeded ` + secret + `"}}`},
		{"temporary redirect", 307, complete(call)},
		{"permanent redirect", 308, complete(call)},
		{"lost response", 200, complete(call)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, calls := generationFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.status/100 == 3 {
					w.Header().Set("Location", "/unexpected")
				}
				if tc.name == "lost response" {
					w.Header().Set("Content-Length", "9999")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			if tc.name == "body over" {
				p.maxBodyBytes = int64(len(tc.body) - 1)
			}
			req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "draw"}},
				WriteImage: func(context.Context, []byte) error { t.Fatal("wrote invalid image"); return nil }}
			err := p.Stream(t.Context(), req, func(providerapi.StreamEvent) error { t.Fatal("premature stream event"); return nil })
			var remote *providerapi.ProviderError
			if !errors.As(err, &remote) || remote.Retryable || providerapi.IsContextOverflow(err) || calls.Load() != 1 {
				t.Fatal("expected a terminal error after one request")
			}
			for ; err != nil; err = errors.Unwrap(err) {
				if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "data:") {
					t.Fatal("generation leaked in error chain")
				}
			}
		})
	}
}

func TestGenerationWriteFailure(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte("RIFF....WEBPprivate"))
	for _, mode := range []string{"cancel before write", "cancel during write", "storage failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p, calls := generationFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "cancel before write" {
					cancel()
				}
				fmt.Fprintf(w, `{"status":"completed","output":[`+imageCall+`]}`, secret)
			})
			storage := errors.New("storage")
			writes := 0
			req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "draw"}},
				WriteImage: func(context.Context, []byte) error {
					writes++
					if mode == "cancel during write" {
						cancel()
						return nil
					}
					return fmt.Errorf("%w: %s", storage, secret)
				}}
			result, err := p.Complete(ctx, req)
			want, count := context.Canceled, 1
			if mode == "cancel before write" {
				count = 0
			} else if mode == "storage failure" {
				want = storage
			}
			if calls.Load() != 1 || writes != count || !errors.Is(err, want) || result.Outcome != providerapi.CompletionUnknown || result.Replay != nil {
				t.Fatal("incorrect failure or delivery count")
			}
			for ; err != nil; err = errors.Unwrap(err) {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("write failure leaked image")
				}
			}
		})
	}
}

func TestGenerationUnexpectedStreamMedia(t *testing.T) {
	for _, frame := range []string{
		`{"type":"response.image_generation_call.partial_image","partial_image_b64":"private"}`,
		`{"type":"response.output_item.added","item":{"type":"image_generation_call","result":"private"}}`,
		`{"type":"response.output_text.delta","delta":"private","partial_image_b64":"private"}`,
		`{"type":"response.output_text.delta","response":{},"delta":"data:image/webp;base64,private"}`,
		`{"type":"response.completed","response":{"output":[{"type":"image_generation_call","result":"private"}]}}`,
		`{"type":"response.completed","response":{"output":[{"type":"image_generation_call","result":"private","type":"message"}]}}`,
	} {
		p, calls := generationFixture(t, func(w http.ResponseWriter, r *http.Request) {
			writeResponseFrames(w, frame, `{"type":"response.completed","response":{"output":[]}}`)
		})
		req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "text"}}}
		err := p.Stream(t.Context(), req, func(providerapi.StreamEvent) error { t.Fatal("unexpected media event"); return nil })
		if !errors.Is(err, errUnexpectedMedia) || calls.Load() != 1 {
			t.Fatal("unexpected media not rejected")
		}
	}
}

func TestGenerationUnexpectedCompactMedia(t *testing.T) {
	req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{{Role: providerapi.RoleUser, Content: "text"}}}
	for _, status := range []int{200, 400} {
		p, calls := generationFixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			if status == 200 {
				fmt.Fprint(w, `{"output":[{"type":"image_generation_call","result":"private","type":"message"}]}`)
			} else {
				fmt.Fprint(w, `{"error":{"message":"data:image/webp;base64,private"}}`)
			}
		})
		replay, _, err := p.Compact(t.Context(), req, "")
		if err == nil || strings.Contains(err.Error(), "private") || replay != nil || calls.Load() != 1 {
			t.Fatal("unexpected media in compact replay or failure")
		}
	}
}
