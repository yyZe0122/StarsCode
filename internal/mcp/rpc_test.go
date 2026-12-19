package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	precisionArguments = `{"nested":[9007199254740993,{"negative":-9223372036854775809,"decimal":0.123456789012345678901234567890}]}`
	precisionSchema    = `{"type":"object","properties":{"sample":{"default":` + precisionArguments + `}}}`
	precisionToolList  = `{"tools":[{"name":"echo","inputSchema":` + precisionSchema + `}]}`
)

func checkRPCPrecision(t *testing.T, client Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tools, err := client.ListTools(ctx)
	if err != nil || len(tools) != 1 || string(tools[0].InputSchema) != precisionSchema {
		t.Fatalf("tools = %s, error = %v", tools, err)
	}
	for _, args := range []string{precisionArguments, ""} {
		result, err := client.CallTool(ctx, "echo", json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		if args == "" {
			args = "{}"
		}
		if string(result) != args {
			t.Errorf("echo = %s, want %s", result, args)
		}
	}
	if _, err := client.CallTool(ctx, "echo", json.RawMessage(`{}{}`)); err == nil {
		t.Fatal("accepted trailing tool argument JSON")
	}
}

func TestStdioRPCPrecision(t *testing.T) {
	checkRPCPrecision(t, startStdioHelper(t, "precision", ""))
}

func TestRemoteRPCPrecision(t *testing.T) {
	for _, path := range []string{"http-json", "http-sse", "legacy-sse", "legacy-post"} {
		t.Run(path, func(t *testing.T) {
			events := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					serveLegacyEvents(w, r, "/post", events)
					return
				}
				var req struct {
					ID     json.RawMessage
					Method string
					Params struct{ Arguments json.RawMessage }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var result string
				switch req.Method {
				case "initialize":
					result = "{}"
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
					return
				case "tools/list":
					result = precisionToolList
				case "tools/call":
					result = string(req.Params.Arguments)
				}
				msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
				switch path {
				case "legacy-sse":
					events <- msg
					w.WriteHeader(http.StatusAccepted)
				case "http-sse":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", msg)
				default:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, msg)
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			mode := "http"
			if strings.HasPrefix(path, "legacy") {
				mode = "sse"
			}
			client, err := Dial(ctx, RemoteConfig{Name: "precision", URL: srv.URL, Mode: mode})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			checkRPCPrecision(t, client)
		})
	}
}

func TestRPCResponseValidation(t *testing.T) {
	for name, body := range map[string]string{
		"wrong-id":                `{"id":2,"result":{}}`,
		"rounded-id":              `{"id":1.00000000000000001,"result":{}}`,
		"duplicate-id":            `{"id":2,"id":1,"result":{}}`,
		"missing-id":              `{"result":{}}`,
		"trailing":                `{"id":1,"result":{}} {}`,
		"trailing-garbage":        `{"id":1,"result":{}}!`,
		"duplicate-result":        `{"id":1,"result":{"value":1},"res\u0075lt":{"value":2}}`,
		"duplicate-nested-result": `{"id":1,"result":{"isError":true,"isError":false}}`,
		"duplicate-tool-schema":   `{"id":1,"result":{"tools":[{"name":"t","inputSchema":{"type":"object"},"inputSchema":{"type":"string"}}]}}`,
		"truncated":               `{"id":1,"result":{}`,
		"both":                    `{"id":1,"result":{},"error":{"code":-1}}`,
		"null-error":              `{"id":1,"result":{},"error":null}`,
		"null-result":             `{"id":1,"result":null}`,
		"nonobject-result":        `{"id":1,"result":[]}`,
		"missing-result":          `{"id":1}`,
		"empty":                   "",
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			client, err := Dial(t.Context(), RemoteConfig{Name: "invalid", URL: srv.URL, Mode: "http"})
			if err == nil {
				client.Close()
				t.Fatalf("accepted %q", body)
			}
		})
	}
	const want = 9007199254740993
	for _, id := range []string{"9007199254740993", `"9007199254740993"`} {
		stream := "data: {\"id\":9007199254740992,\"result\":{}}\n\ndata: {\"id\":" + id + ",\"result\":{}}\n\n"
		msg, err := readSSEJSONRPCResponse(strings.NewReader(stream), want)
		if err != nil || string(msg["id"]) != id {
			t.Fatalf("matched id %s instead of %s: %v", msg["id"], id, err)
		}
	}
}

func TestRPCMessageLimits(t *testing.T) {
	oversized := `{"id":1,"result":{"text":"` + strings.Repeat("x", maxRPCMessageBytes) + `"}}`
	if _, err := readRPCBody(strings.NewReader(oversized)); err == nil {
		t.Error("accepted oversized HTTP response")
	}
	client := &Client{stdout: bufio.NewScanner(strings.NewReader(oversized))}
	client.stdout.Buffer(make([]byte, 4096), maxRPCMessageBytes+2)
	if _, err := client.readMessage(); err == nil {
		t.Error("accepted oversized stdio response")
	}
	line := "data: " + strings.Repeat("x", 1<<20) + "\n"
	stream := strings.Repeat(line, 8) + "\n"
	if _, err := readSSEJSONRPCResponse(strings.NewReader(stream), 1); err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB") {
		t.Fatalf("oversized SSE event error = %v", err)
	}

	// Outbound remote messages must enforce the final encoded 8 MiB limit
	// (including HTML escaping expansion for '<', '>', '&') before issuing any HTTP request.
	expandedArgs := json.RawMessage(`{"text":"` + strings.Repeat("<", (maxRPCMessageBytes/6)+1024) + `"}`)
	if len(expandedArgs) >= maxRPCMessageBytes {
		t.Fatalf("raw args unexpectedly >= limit: %d", len(expandedArgs))
	}
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	streamable := &RemoteClient{name: "http", transport: "http", baseURL: srv.URL, http: srv.Client()}
	if _, err := streamable.CallTool(t.Context(), "echo", expandedArgs); err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB") {
		t.Fatalf("streamable oversized outbound error = %v", err)
	}

	legacy := &RemoteClient{
		name: "sse", transport: "sse", baseURL: srv.URL, messageURL: srv.URL + "/post",
		legacy: true, http: srv.Client(), pending: make(map[int64]chan rpcMessage), sseDone: make(chan struct{}),
	}
	if _, err := legacy.CallTool(t.Context(), "echo", expandedArgs); err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB") {
		t.Fatalf("legacy oversized outbound error = %v", err)
	}
	if sent.Load() != 0 {
		t.Fatalf("oversized remote call sent %d HTTP requests", sent.Load())
	}
	legacy.pendingMu.Lock()
	pendingCount := len(legacy.pending)
	legacy.pendingMu.Unlock()
	if pendingCount != 0 {
		t.Fatalf("legacy oversized call leaked %d pending entries", pendingCount)
	}
}
