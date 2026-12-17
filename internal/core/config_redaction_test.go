package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeCredentialFailureRedaction(t *testing.T) {
	const key = "STARSCODE_TEST_REDACTION_KEY"
	const secret = "synthetic-api-sentinel=#\"value"
	const header = "Token synthetic-header-sentinel"
	t.Setenv(key, "")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	check := func(source, text string) {
		t.Helper()
		for _, marker := range []string{"missing-file-sentinel", "synthetic-api-sentinel", "synthetic-header-sentinel"} {
			if strings.Contains(text, marker) {
				t.Errorf("credential leaked in %s", source)
			}
		}
	}
	t.Cleanup(func() {
		slog.SetDefault(previous)
		check("logs", logs.String())
	})
	observed := make(chan []providerapi.Message, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req selectionWireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Error("invalid provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Model {
		case "parent":
			if req.Messages[len(req.Messages)-1].Role == providerapi.RoleTool {
				observed <- req.Messages
				writeSelectionReply(w, "done")
				return
			}
			writeSelectionReply(w, "",
				providerapi.ToolCall{ID: "file", Name: "task", Arguments: `{"model":"locked/child","prompt":"read"}`},
				providerapi.ToolCall{ID: "http", Name: "task", Arguments: `{"model":"remote/http","prompt":"request"}`},
				providerapi.ToolCall{ID: "stream", Name: "task", Arguments: `{"model":"remote/stream","prompt":"stream"}`})
		case "http", "stream":
			auth, custom := r.Header.Get("Authorization"), r.Header.Get("X-Token")
			if auth != "Bearer "+secret || custom != header {
				t.Error("fixture did not receive configured credentials")
			}
			body, _ := json.Marshal(map[string]any{"error": map[string]string{"message": auth, "type": custom, "code": auth, "param": custom}})
			if req.Model == "stream" {
				fmt.Fprintf(w, "event: error\ndata: %s\n\n", body)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write(body)
		default:
			t.Error("unavailable model was dispatched")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	config, workspace := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"main/parent","provider":{
		"main":{"options":{"baseURL":%[1]q}},
		"locked":{"options":{"baseURL":%[1]q,"apiKey":"{file:missing-file-sentinel}"},"models":{"child":{}}},
		"locked-header":{"options":{"baseURL":%[1]q,"headers":{"Authorization":"{file:missing-file-sentinel}"}}},
		"remote":{"options":{"baseURL":%[1]q,"apiKey":"{env:%[2]s}","headers":{"X-Token":%[3]q}},
			"models":{"http":{},"stream":{}}}},
		"chat":{"web":{"enabled":false},"skills":{"enabled":false},"compaction":{"enabled":false}},"mcp":{"enabled":false}}`, server.URL, key, header))
	listener := newTestListener()
	c := startTestCore(t, config, listener, nil, openNative)
	peer := versionedPeer(t, listener, 7, localipc.ConfigManage, localipc.TurnSelection, localipc.RootHistory, localipc.TurnRules)
	call := func(id, method string, params any) localipc.Frame {
		t.Helper()
		frame := callWire(t, peer, id, method, params)
		raw, err := localipc.EncodeFrame(frame)
		if err != nil {
			t.Fatal(err)
		}
		check(method, string(raw))
		return frame
	}
	set := localipc.CredentialSetParams{ExpectedRevision: currentView(t, c).SavedRevision,
		Target: providerconfig.CredentialTarget{ProviderID: "remote", Field: "apiKey"}, Key: key, Value: secret}
	resultWire[localipc.ConfigWriteResult](t, call("set", localipc.CredentialSet, set), "set")
	params := localipc.StartTurnParams{Workspace: workspace, Input: "root", Model: new("locked/child")}
	if reply := call("reject", "start_turn", params).(localipc.Error); !matchesMissingCredential(reply, "reject") {
		t.Fatalf("missing file rejection: %v, %+v", reply, reply.Failure)
	}
	for _, ref := range []string{"locked/child", "locked-header/child"} {
		_, err := c.snapshot.Resolve(ref)
		var pathErr *os.PathError
		if !errors.Is(err, os.ErrNotExist) || errors.As(err, &pathErr) {
			t.Fatal("missing credential must retain only the safe file error")
		}
		check("snapshot error", err.Error())
	}
	params.Model = nil
	run := resultWire[localipc.StartTurnResult](t, call("root", "start_turn", params), "root")
	awaitTurn(t, listener, run, completed)
	select {
	case messages := <-observed:
		// An explicit task target outside the available catalog must not
		// disclose which credential is missing. The client error is checked above.
		want := map[string]string{"file": "unknown_model", "http": "http_authentication", "stream": "stream_unknown"}
		for _, m := range messages {
			check("parent request", m.Content)
			if m.Role == providerapi.RoleTool && strings.Contains(m.Content, want[m.ToolCallID]) {
				delete(want, m.ToolCallID)
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing parent tool errors: %v", want)
		}
	default:
		t.Fatal("parent did not receive task results")
	}
	rows := readTree(t, c.log.(*session.TreeLog), run.TreeID)
	store := nativeV2Store(t, config)
	ids := []string{run.TreeID}
	var tools, failures int
	for _, row := range rows {
		check("committed event", string(row.Payload))
		if row.Type != driverOutput {
			continue
		}
		var out outputRecord
		if err := json.Unmarshal(row.Payload, &out); err != nil {
			t.Fatal(err)
		}
		switch out.Event.Type {
		case "task_end":
			if out.Event.State == failed {
				failures++
				ids = append(ids, out.Event.TaskID)
			}
		case "tool_end":
			tools++
		}
	}
	if tools != 3 || failures != 2 {
		t.Fatalf("got %d tool results and %d failed children", tools, failures)
	}
	for _, id := range ids {
		records, err := store.Records(t.Context(), id, 0)
		if err != nil || len(records) == 0 {
			t.Fatalf("read Native session: %v", err)
		}
		raw, err := json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		check("Native session", string(raw))
	}
	history := localipc.RootHistoryParams{TreeID: run.TreeID, Workspace: workspace, HeadSeq: int64(len(rows))}
	page := resultWire[localipc.RootHistoryResult](t, call("history", localipc.RootHistory, history), "history").RootHistory
	var historyTools int
	for _, record := range page.Records {
		if record.Type == "tool_end" {
			historyTools++
		}
	}
	if historyTools != tools {
		t.Fatal("missing task results in root history")
	}
	sub := connectTest(t, listener)
	if got := subscribeWire(t, sub, "replay", run.TreeID, 1); got.Mode != "replay" || got.HeadSeq != history.HeadSeq {
		t.Fatal("missing IPC replay")
	}
	for range rows[1:] {
		check("IPC event", string(readWire(t, sub).(localipc.Event).Event.Payload))
	}
}
