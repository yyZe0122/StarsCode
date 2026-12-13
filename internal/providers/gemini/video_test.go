package gemini

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const videoReply = `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`

func videoFixture(t *testing.T, serve http.HandlerFunc) (*Provider, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		serve(w, r)
	}))
	t.Cleanup(server.Close)
	p, err := New(Config{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return p, &calls
}

func videoRequest(t *testing.T, data []byte) providerapi.CompletionRequest {
	t.Helper()
	ref := providerapi.MediaRef{WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "video/mp4", Bytes: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), DurationMS: 60_000}
	m, err := providerapi.NewMediaMessage(providerapi.RoleUser, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	return providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{m},
		ReadMedia: func(ctx context.Context, got providerapi.MediaRef) ([]byte, error) {
			if ctx != t.Context() || got != ref {
				t.Fatal("changed media authorization")
			}
			return data, nil
		}}
}

func TestVideoRequests(t *testing.T) {
	req := videoRequest(t, []byte{0xfb, 0xff})
	webm := req.Messages[0].Blocks[0].Ref
	webm.MediaID, webm.MIME, webm.DurationMS = strings.Repeat("d", 32), "video/webm", 1007
	webm.Bytes, webm.SHA256 = 3, fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))
	captioned, err := providerapi.NewMediaMessage(providerapi.RoleUser, "ask", webm)
	if err != nil {
		t.Fatal(err)
	}
	req.Messages = append(req.Messages, captioned, providerapi.Message{Role: providerapi.RoleUser, Content: "again"})
	read := req.ReadMedia
	req.ReadMedia = func(ctx context.Context, ref providerapi.MediaRef) ([]byte, error) {
		if ref == webm && ctx == t.Context() {
			return []byte("abc"), nil
		}
		return read(ctx, ref)
	}
	const want = `{"contents":[
		{"role":"user","parts":[{"inlineData":{"mimeType":"video/mp4","data":"+/8="},"videoMetadata":{"fps":1,"endOffset":"60s"}}]},
		{"role":"user","parts":[{"text":"ask"},{"inlineData":{"mimeType":"video/webm","data":"YWJj"},"videoMetadata":{"fps":1,"endOffset":"1.007s"}}]},
		{"role":"user","parts":[{"text":"again"}]}]}`
	p, calls := videoFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var actual, expected any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&actual) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(actual, expected) {
			t.Error("unexpected Gemini video request")
		}
		if r.URL.Query().Get("alt") == "sse" {
			fmt.Fprint(w, "data: "+videoReply+"\n\n")
		} else {
			fmt.Fprint(w, videoReply)
		}
	})
	one, err := p.Complete(t.Context(), req)
	two, streamErr := providerapi.CollectStream(t.Context(), p, req)
	if err != nil || streamErr != nil || one.Content != "ok" || one.Replay == nil || !reflect.DeepEqual(one, two) || calls.Load() != 2 {
		t.Fatalf("unexpected video results: %v, %v", err, streamErr)
	}
}

func TestVideoBudget(t *testing.T) {
	p, calls := videoFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if n, err := io.Copy(io.Discard, r.Body); err != nil || n != 12<<20 {
			t.Errorf("video request size = %d, %v", n, err)
		}
		fmt.Fprint(w, videoReply)
	})
	req := videoRequest(t, make([]byte, providerapi.MaxVideoBytes))
	req.Messages = append([]providerapi.Message{{Role: providerapi.RoleSystem, Content: "<&\n"}}, req.Messages...)
	req.Tools = []providerapi.ToolDefinition{{Name: "f", InputSchema: json.RawMessage(`{"type":"object","description":"<"}`)}}
	req.ResponseSchema = &providerapi.JSONSchema{Name: "output", Schema: json.RawMessage(`{"type":"object"}`)}
	payload, err := p.requestBody(req)
	if err != nil {
		t.Fatal(err)
	}
	skeleton, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req.Messages[0].Content += strings.Repeat("x", (12<<20)-len(skeleton)-base64.StdEncoding.EncodedLen(providerapi.MaxVideoBytes))
	if _, err := p.Complete(t.Context(), req); err != nil || calls.Load() != 1 {
		t.Fatalf("exact limit: %v", err)
	}
	req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) {
		t.Fatal("read media before budget check")
		return nil, nil
	}
	req.Messages[0].Content += "x"
	if _, err := providerapi.CollectStream(t.Context(), p, req); !errors.Is(err, errVideoBudget) {
		t.Fatalf("one byte over limit: %v", err)
	}
	req.Messages[0] = req.Messages[1]
	if _, err := p.Complete(t.Context(), req); !errors.Is(err, errVideoBudget) || calls.Load() != 1 {
		t.Fatalf("two historical videos: %v", err)
	}
}

func TestVideoReadFailure(t *testing.T) {
	p, calls := videoFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("sent unverified media") })
	req := videoRequest(t, []byte("private"))
	storage := errors.New("storage_error")
	for _, data := range []string{"short", "privat!", ""} {
		req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) {
			if data == "" {
				return nil, fmt.Errorf("%w: private", storage)
			}
			return []byte(data), nil
		}
		_, err := p.Complete(t.Context(), req)
		if err == nil || calls.Load() != 0 || strings.Contains(err.Error(), "private") || data == "" && !errors.Is(err, storage) {
			t.Fatalf("unexpected storage error: %v", err)
		}
	}
}

func TestVideoIsolation(t *testing.T) {
	req := videoRequest(t, []byte("private"))
	for _, tc := range []struct {
		status int
		reply  string
	}{
		{200, `{"candidates":[{"content":{"parts":[{"text":"private"},{"inlineData":{"data":"private"}}]}}]}`},
		{200, `{"candidates":[{"content":{"parts":[{"text":"private","extra":{"file_data":{"fileUri":"private"}}}]}}]}`},
		{200, `{"candidates":[{"content":{"parts":[{"text":"data:video/mp4;base64,private"}]}}]}`},
		{200, `{"candidates":[{"content":{"parts":[{"text":"cHJpdmF0ZQ=="}]}}]}`},
		{200, `{"error":{"message":"private","code":"server_error"}}`},
		{200, ""},
		{307, videoReply}, {308, videoReply},
		{413, `{"error":{"message":"maximum context length exceeded private"}}`},
		{429, `{"error":{"message":"private"}}`},
	} {
		p, calls := videoFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/unexpected")
			w.Header().Set("Retry-After", "3")
			if tc.reply == "" {
				w.Header().Set("Content-Length", "999")
			}
			w.WriteHeader(tc.status)
			if r.URL.Query().Get("alt") == "sse" {
				fmt.Fprint(w, "data: "+tc.reply+"\n\n")
			} else {
				fmt.Fprint(w, tc.reply)
			}
		})
		result, err := p.Complete(t.Context(), req)
		streamErr := p.Stream(t.Context(), req, func(providerapi.StreamEvent) error { t.Fatal("unexpected event"); return nil })
		if result.Replay != nil || result.Content != "" || calls.Load() != 2 {
			t.Fatalf("media escaped or request repeated for HTTP %d", tc.status)
		}
		for _, failure := range []error{err, streamErr} {
			var remote *providerapi.ProviderError
			if !errors.As(failure, &remote) || remote.Retryable || remote.RetryAfter != 0 ||
				errors.Is(failure, io.ErrUnexpectedEOF) || providerapi.IsContextOverflow(failure) || strings.Contains(failure.Error(), "private") {
				t.Fatalf("expected terminal sanitized error for HTTP %d, got %v", tc.status, failure)
			}
		}
	}
}
