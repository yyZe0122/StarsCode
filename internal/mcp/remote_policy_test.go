package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteOrigin(t *testing.T) {
	for _, tc := range []struct {
		base, endpoint string
		allow          bool
	}{
		{"https://Example.org/dir/sse", "../post?session=1", true},
		{"http://EXAMPLE.org:80", "http://example.ORG/messages", true},
		{"https://example.org", "HTTPS://EXAMPLE.ORG:443/messages", true},
		{"https://example.org", "//Example.org:0443/post", true},
		{"https://[2001:db8::1]/sse", "https://[2001:DB8:0:0::1]:443/post", true},
		{"https://bücher.example", "https://xn--bcher-kva.example/post", true},
		{"https://i.example", "https://İ.example/post", false},
		{"https://user:pass@example.org/sse", "/post", true},
		{"https://user:pass@example.org/sse", "//other:pass@example.org/post", false},
		{"https://example.org", "http://example.org:443/post", false},
		{"http://example.org", "https://example.org:80/post", false},
		{"https://example.org", "https://other.example.org/post", false},
		{"https://example.org", "//example.org:444/post", false},
		{"https://example.org", "https://user:pass@example.org/post", false},
		{"https://example.org", "//@example.org/post", false},
		{"https://example.org", "https://example.org:/post", false},
		{"https://example.org", "https://example.org:0/post", false},
		{"https://example.org", "https://example.org:65536/post", false},
		{"https://example.org", "https:opaque", false},
		{"https://example.org", "file:///tmp/post", false},
		{"https://example.org", "https:///post", false},
		{"https://example.org", "/%zz", false},
		{"https://example.org", "/post?session=%zz", false},
		{"https://example.org", "/post?session=%2", false},
		{"https://example.org", "/post?session=a%2Fb;ok=1", true},
		{"https://example.org", " ", false},
	} {
		base, err := url.Parse(tc.base)
		if err != nil {
			t.Fatal(err)
		}
		origin, err := originFor(base)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := origin.resolveMessageURL(base, tc.endpoint); (err == nil) != tc.allow {
			t.Errorf("%s -> %q: endpoint error = %v", tc.base, tc.endpoint, err)
		}
		if target, err := base.Parse(tc.endpoint); err == nil && strings.TrimSpace(tc.endpoint) != "" {
			if err := origin.checkRedirect(&http.Request{URL: target}, nil); (err == nil) != tc.allow {
				t.Errorf("%s -> %q: redirect error = %v", tc.base, tc.endpoint, err)
			}
		}
	}
}

func serveLegacyEvents(w http.ResponseWriter, r *http.Request, endpoint string, messages <-chan string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpoint)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-messages:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			w.(http.Flusher).Flush()
		}
	}
}

func waitForStreamClose(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE reader did not release the connection")
	}
}

func TestLegacySSERejectsEndpointBeforePosting(t *testing.T) {
	var requests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", 403)
	}))
	defer other.Close()
	for _, endpoint := range []string{other.URL + "/post", "//" + other.Listener.Addr().String(), "credentials", "/%zz", "/post?session=%zz", ""} {
		t.Run(endpoint, func(t *testing.T) {
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					requests.Add(1)
					http.Error(w, "unexpected post", 403)
					return
				}
				ep := endpoint
				if ep == "credentials" {
					ep = "http://user:pass@" + r.Host + "/post"
				}
				defer close(done)
				serveLegacyEvents(w, r, ep, nil)
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			client, err := Dial(ctx, RemoteConfig{Name: "sse", URL: srv.URL, Mode: "sse", Headers: map[string]string{"X-Secret": "private"}})
			if client != nil {
				client.Close()
			}
			if err == nil || ctx.Err() != nil || requests.Load() != 0 {
				t.Fatalf("dial = %v, requests = %d", err, requests.Load())
			}
			waitForStreamClose(t, done)
		})
	}
}

func TestRemoteRedirectsStayOnConfiguredOrigin(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		http.Error(w, "unexpected request", 403)
	}))
	defer other.Close()

	for _, mode := range []string{"remote", "sse"} {
		for _, stage := range []string{"connect", "initialize", "notifications/initialized", "tools/call", "delete"} {
			if mode == "remote" && stage == "connect" || mode == "sse" && stage == "delete" {
				continue
			}
			t.Run(mode+"/"+stage, func(t *testing.T) {
				var hops atomic.Int32
				done := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/hop" {
						hops.Add(1)
						if r.Header.Get("X-Secret") != "private" {
							t.Error("configured header missing on same-origin hop")
						}
						if mode == "remote" && stage != "initialize" && r.Header.Get("Mcp-Session-Id") != "session" {
							t.Error("session missing on same-origin hop")
						}
						http.Redirect(w, r, other.URL+"/404", http.StatusTemporaryRedirect)
						return
					}
					var msg struct {
						Method string
						ID     json.RawMessage
					}
					switch r.Method {
					case http.MethodGet:
						if mode != "sse" {
							t.Error("unexpected fallback on redirect rejection")
							w.WriteHeader(405)
							return
						}
						msg.Method = "connect"
					case http.MethodDelete:
						msg.Method = "delete"
					case http.MethodPost:
						if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
							t.Error(err)
							w.WriteHeader(400)
							return
						}
					}
					if msg.Method == stage {
						http.Redirect(w, r, "/hop", http.StatusTemporaryRedirect)
						return
					}
					switch msg.Method {
					case "connect":
						defer close(done)
						serveLegacyEvents(w, r, "/post", nil)
					case "initialize":
						w.Header().Set("Mcp-Session-Id", "session")
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprintf(w, `{"id":%s,"result":{}}`, msg.ID)
					default:
						w.WriteHeader(http.StatusAccepted)
					}
				}))
				defer srv.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				client, err := Dial(ctx, RemoteConfig{Name: "test", Mode: mode, URL: srv.URL, Headers: map[string]string{"X-Secret": "private"}})
				if client != nil {
					if stage == "tools/call" {
						_, err = client.CallTool(ctx, "echo", json.RawMessage(`{"secret":"value"}`))
					}
					if closeErr := client.Close(); closeErr != nil {
						t.Error(closeErr)
					}
				}
				// The optional session DELETE is best effort.
				if stage != "delete" && (err == nil || !strings.Contains(err.Error(), "outside configured origin")) {
					t.Errorf("redirect error = %v", err)
				}
				if hops.Load() != 1 || leaked.Load() != 0 {
					t.Fatalf("same-origin hops = %d, cross-origin requests = %d", hops.Load(), leaked.Load())
				}
				if mode == "sse" && stage != "connect" {
					waitForStreamClose(t, done)
				}
			})
		}
	}
}

func TestRemoteRedirectLimit(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	_, err := Dial(t.Context(), RemoteConfig{Name: "loop", URL: srv.URL})
	if err == nil || !strings.Contains(err.Error(), "too many redirects") || requests.Load() != 11 {
		t.Fatalf("redirect loop = %v, requests = %d", err, requests.Load())
	}
}

func TestRemoteFallsBackOnceOnUnsupportedInitialize(t *testing.T) {
	for _, status := range []int{400, 404, 405, 415, 200} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var attempts, gets, posts atomic.Int32
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/mcp":
					if r.Method == http.MethodPost {
						attempts.Add(1)
						w.Header().Set("Content-Type", "text/plain")
						w.WriteHeader(status)
						fmt.Fprint(w, "use SSE")
						return
					}
					gets.Add(1)
					http.Redirect(w, r, "/nested/sse", http.StatusTemporaryRedirect)
				case "/nested/sse":
					defer close(done)
					serveLegacyEvents(w, r, "post?session=abc", nil)
				case "/nested/post":
					if r.Method != http.MethodPost || r.URL.RawQuery != "session=abc" {
						t.Errorf("unexpected message URL: %s %s", r.Method, r.URL)
					}
					if posts.Add(1) == 1 {
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"id":1,"result":{}}`)
					} else {
						w.WriteHeader(http.StatusAccepted)
					}
				default:
					t.Errorf("unexpected path %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			client, err := Dial(ctx, RemoteConfig{Name: "test", URL: srv.URL + "/mcp", Mode: "remote"})
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			waitForStreamClose(t, done)
			if client.transport != "sse" || attempts.Load() != 1 || gets.Load() != 1 || posts.Load() != 2 {
				t.Fatalf("transport = %s, attempts = %d, GETs = %d, POSTs = %d", client.transport, attempts.Load(), gets.Load(), posts.Load())
			}
		})
	}
}

func TestRemoteDoesNotFallbackOnOtherErrors(t *testing.T) {
	for _, tc := range []struct {
		name, mode, stage string
		status            int
	}{
		{"unauthorized", "remote", "initialize", 401},
		{"forbidden", "remote", "initialize", 403},
		{"server-error", "remote", "initialize", 500},
		{"rpc-error", "remote", "initialize", 200},
		{"rpc-bad-request", "remote", "initialize", 400},
		{"rpc-sse-bad-request", "remote", "initialize", 400},
		{"rpc-plain-text", "remote", "initialize", 200},
		{"truncated-response", "remote", "initialize", 405},
		{"network-error", "remote", "initialize", 0},
		{"timeout", "remote", "initialize", 0},
		{"notification", "remote", "notifications/initialized", 405},
		{"tool-http", "remote", "tools/call", 404},
		{"tool-rpc", "remote", "tools/call", 200},
		{"explicit-http", "http", "initialize", 405},
		{"explicit-sse", "sse", "connect", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, failures atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					gets.Add(1)
					w.WriteHeader(405)
					return
				}
				var msg struct {
					Method string
					ID     json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if msg.Method != tc.stage {
					if msg.Method == "initialize" {
						fmt.Fprintf(w, `{"id":%s,"result":{}}`, msg.ID)
					} else {
						w.WriteHeader(http.StatusAccepted)
					}
					return
				}
				failures.Add(1)
				switch tc.name {
				case "network-error":
					panic(http.ErrAbortHandler)
				case "timeout":
					<-r.Context().Done()
				case "truncated-response":
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(tc.status)
					fmt.Fprint(w, "truncated")
				case "rpc-sse-bad-request":
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32600,\"message\":\"invalid request\"}}\n\n", msg.ID)
				default:
					if tc.name == "rpc-plain-text" {
						w.Header().Set("Content-Type", "text/plain")
					}
					w.WriteHeader(tc.status)
					if msg.ID == nil {
						fmt.Fprint(w, "404/405")
						return
					}
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"streamable unsupported 404/405 status 400 status 415"}}`, msg.ID)
				}
			}))
			defer srv.Close()
			timeout := 3 * time.Second
			if tc.name == "timeout" {
				timeout = 250 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			client, err := Dial(ctx, RemoteConfig{Name: "test", Mode: tc.mode, URL: srv.URL + "/404/405"})
			if client != nil {
				defer client.Close()
				if tc.stage == "tools/call" {
					_, err = client.CallTool(ctx, "echo", nil)
				}
			}
			if err == nil || tc.name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error = %v", err)
			}
			if tc.mode == "sse" {
				if gets.Load() != 1 || failures.Load() != 0 {
					t.Fatalf("explicit SSE: GETs = %d, POST failures = %d", gets.Load(), failures.Load())
				}
			} else if gets.Load() != 0 || failures.Load() != 1 {
				t.Fatalf("unexpected fallback or retry: GETs = %d, POST failures = %d", gets.Load(), failures.Load())
			}
		})
	}
}
