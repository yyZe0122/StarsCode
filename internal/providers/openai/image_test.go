package openai_test

import (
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

	"github.com/yyZe0122/starscode/v2/internal/providers/openai"
	"github.com/yyZe0122/starscode/v2/internal/providers/openairesponses"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const png = "\x89PNG\r\n\x1a\nprivate-fixture"

func imageRef() providerapi.MediaRef {
	return providerapi.MediaRef{
		WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "image/png", Bytes: len(png), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(png))),
	}
}

func imageProvider(t *testing.T, protocol string, serve http.HandlerFunc) providerapi.Provider {
	t.Helper()
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	var p providerapi.Provider
	var err error
	if protocol == "chat" {
		p, err = openai.New(openai.Config{BaseURL: server.URL})
	} else {
		p, err = openairesponses.New(openairesponses.Config{BaseURL: server.URL})
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImageInputHTTP(t *testing.T) {
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(png))
	ref := imageRef()
	image, _ := providerapi.NewMediaMessage(providerapi.RoleUser, "", ref)
	captioned, _ := providerapi.NewMediaMessage(providerapi.RoleUser, "ask", ref)
	history, _ := providerapi.NewMediaMessage(providerapi.RoleAssistant, "caption", ref)
	pure, _ := providerapi.NewMediaMessage(providerapi.RoleAssistant, "", ref)
	for _, protocol := range []string{"chat", "responses"} {
		key := "input"
		textPart := `{"text":"ask","type":"input_text"}`
		imagePart := `{"image_url":"` + url + `","type":"input_image"}`
		reply := `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`
		if protocol == "chat" {
			key = "messages"
			textPart = `{"text":"ask","type":"text"}`
			imagePart = `{"image_url":{"url":"` + url + `"},"type":"image_url"}`
			reply = `{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`
		}
		for _, tc := range []struct {
			name     string
			messages []providerapi.Message
			want     string
			reads    int
		}{
			{"text", []providerapi.Message{{Role: providerapi.RoleUser, Content: "ask"}}, `[{"role":"user","content":"ask"}]`, 0},
			{"image", []providerapi.Message{image}, `[{"role":"user","content":[` + imagePart + `]}]`, 1},
			{"both", []providerapi.Message{history, pure, captioned},
				`[{"role":"assistant","content":"caption"},{"role":"user","content":[` + textPart + "," + imagePart + `]}]`, 1},
		} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", protocol, tc.name, stream), func(t *testing.T) {
					p := imageProvider(t, protocol, func(w http.ResponseWriter, r *http.Request) {
						var body map[string]any
						var want any
						if json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(tc.want), &want) != nil ||
							(body["stream"] == true) != stream || !reflect.DeepEqual(body[key], want) {
							t.Error("unexpected wire messages or stream mode")
						}
						if !stream {
							fmt.Fprint(w, reply)
						} else if protocol == "chat" {
							fmt.Fprint(w, "data: "+strings.Replace(reply, "message", "delta", 1)+"\n\ndata: [DONE]\n\n")
						} else {
							fmt.Fprint(w, "data: "+`{"type":"response.completed","response":`+reply+"}\n\n")
						}
					})
					ctx := t.Context()
					reads := 0
					req := providerapi.CompletionRequest{Model: "m", Messages: tc.messages,
						ReadMedia: func(got context.Context, r providerapi.MediaRef) ([]byte, error) {
							reads++
							if got != ctx || r != ref {
								t.Error("changed context or media reference")
							}
							return []byte(png), nil
						}}
					var result providerapi.CompletionResponse
					var err error
					if stream {
						result, err = providerapi.CollectStream(ctx, p, req)
					} else {
						result, err = p.Complete(ctx, req)
					}
					if err != nil || result.Content != "ok" || reads != tc.reads {
						t.Fatalf("completion = %q, %v, reads = %d", result.Content, err, reads)
					}
				})
			}
		}
	}
}

func TestImageInputFailure(t *testing.T) {
	storage := errors.New("storage_error")
	encoded := base64.StdEncoding.EncodeToString([]byte(png))
	echo := "private request data:image/png;base64," + encoded
	for _, protocol := range []string{"chat", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			var calls atomic.Int32
			p := imageProvider(t, protocol, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct{ Stream bool }
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid request")
				}
				if body.Stream {
					fmt.Fprintf(w, "data: "+`{"type":"error","error":{"message":%q}}`+"\n\n", echo)
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":{"message":%q}}`, echo)
			})
			m, _ := providerapi.NewMediaMessage(providerapi.RoleUser, "", imageRef())
			req := providerapi.CompletionRequest{Model: "m", Messages: []providerapi.Message{m}}
			check := func(err error) {
				t.Helper()
				if err == nil {
					t.Fatal("expected failure")
				}
				for ; err != nil; err = errors.Unwrap(err) {
					if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "data:") || strings.Contains(err.Error(), encoded) {
						t.Fatal("media leaked in error chain")
					}
				}
			}
			_, err := p.Complete(t.Context(), req)
			check(err)
			video := imageRef()
			video.MIME, video.DurationMS = "video/mp4", 100
			clip, _ := providerapi.NewMediaMessage(providerapi.RoleUser, "", video)
			mixed := m
			mixed.Content = "duplicate body"
			req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) {
				panic("invalid message reached media reader")
			}
			for _, bad := range []providerapi.Message{clip, mixed} {
				req.Messages[0] = bad
				_, err = p.Complete(t.Context(), req)
				check(err)
			}
			req.Messages[0] = m
			req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) {
				return nil, fmt.Errorf("%w: %s", storage, echo)
			}
			_, err = providerapi.CollectStream(t.Context(), p, req)
			check(err)
			if !errors.Is(err, storage) {
				t.Fatal("lost storage sentinel")
			}
			for _, data := range []string{png + "!", "x" + png[1:], png[:len(png)-1] + "!"} {
				req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) { return []byte(data), nil }
				_, err = p.Complete(t.Context(), req)
				check(err)
			}
			if calls.Load() != 0 {
				t.Fatal("sent HTTP before validating media")
			}
			req.ReadMedia = func(context.Context, providerapi.MediaRef) ([]byte, error) { return []byte(png), nil }
			_, err = p.Complete(t.Context(), req)
			check(err)
			_, err = providerapi.CollectStream(t.Context(), p, req)
			check(err)
			if calls.Load() != 2 {
				t.Fatal("unexpected retry or missing request")
			}
		})
	}
}
