package core

import (
	"bytes"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeTaskToolInputPrivacy(t *testing.T) {
	const ordinary = `{"kind": "explore", "prompt" : "普通\u6307令"}`
	const other = `{"prompt":"Authorization: example"}`
	prefix := strings.Repeat("a", 8<<10)
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, user string, last providerapi.Message) {
		switch user {
		case "root":
			if last.Role == providerapi.RoleTool {
				writeSelectionReply(w, "finished")
				return
			}
			writeSelectionReply(w, "",
				worktreeTask("key", `{"prompt":"检查 SENSITIVE-\u006bey"}`),
				worktreeTask("header", `{"pr\u006fmpt":"`+prefix+`\nAuthorization\u003a Bearer SENSITIVE-header"}`),
				worktreeTask("duplicate", `{"prompt":"SENSITIVE-shadow","pr\u006fmpt":"ignored"}`),
				worktreeTask("ordinary", ordinary),
				worktreeTool("unregistered", "other", other))
		case "检查 SENSITIVE-key":
			writeSelectionReply(w, "key result")
		case prefix + "\nAuthorization: Bearer SENSITIVE-header":
			writeSelectionReply(w, "header result")
		case "普通指令":
			writeSelectionReply(w, "ordinary result")
		default:
			t.Error("unexpected Native delegation")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":%q,"apiKey":"SENSITIVE-key"},"models":{"model":{}}}},"mcp":{"enabled":false},"chat":%s}`,
		provider.URL, taskTreeChat(2, 8, 16)))
	log, listener := session.NewMemoryTreeLog(), newTestListener()
	c := startTestCore(t, config, listener, log, openNative)
	run := worktreeStart(t, c, dir, "root", nil)
	awaitTurn(t, listener, run, completed)

	rows := readTree(t, log, run.TreeID)
	head := int64(len(rows))
	sub := versionedPeer(t, listener, 6, "tree")
	if got := subscribeWire(t, sub, "events", run.TreeID, 0); got.Mode != "replay" || got.HeadSeq != head {
		t.Fatal("missing ordinary tree replay")
	}
	type display struct{ kind, tool, text string }
	var stored, shown []display
	var states []string
	for _, row := range rows {
		got, ok := readWire(t, sub).(localipc.Event)
		if bytes.Contains(row.Payload, []byte("SENSITIVE-")) || !ok || got.Event.Seq != row.Seq ||
			!bytes.Equal(got.Event.Payload, expectedTreePayload(t, row)) {
			t.Fatalf("exposed or mismatched tree event at %d", row.Seq)
		}
		record, err := decodeTreeRecord(row)
		if err != nil {
			t.Fatal(err)
		}
		var identity string
		switch r := record.(type) {
		case startRecord:
			identity = r.Binding.Identity
		case taskAdmissionRecord:
			identity = r.Binding.Identity
			states = append(states, r.Input.State)
		case outputRecord:
			if e := r.Event; e.Tool != "" {
				stored = append(stored, display{e.Type, e.Tool, e.Text})
			}
		}
		if row.Type == runStarted || row.Type == taskAdmitted {
			if identity == "" || !bytes.Contains(row.Payload, []byte(`"session_binding":`)) ||
				bytes.Contains(got.Event.Payload, []byte(`"session_binding"`)) || bytes.Contains(got.Event.Payload, []byte(`"identity_sha256"`)) ||
				bytes.Contains(got.Event.Payload, []byte(identity)) {
				t.Fatalf("missing private binding or leaked binding at %d", row.Seq)
			}
		}
	}
	if !slices.Equal(states, []string{inputWithheld, inputWithheld, inputRecorded}) {
		t.Fatalf("unexpected admissions: %v", states)
	}
	peer := versionedPeer(t, listener, 7, localipc.RootHistory)
	page := historyPage(t, peer, localipc.RootHistoryParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: head})
	for _, record := range page.Records {
		if strings.Contains(record.Text, "SENSITIVE-") {
			t.Fatalf("exposed delegation in root history at %d", record.Seq)
		}
		if record.Tool != "" {
			shown = append(shown, display{record.Type, record.Tool, record.Text})
		}
	}
	want := []struct{ tool, args, result string }{
		{"task", "", "key result"},
		{"task", "", "header result"},
		{"task", "", "invalid_selection"},
		{"task", ordinary, "ordinary result"},
		{"unregistered", other, `{"error":"tool_failed"}`},
	}
	if page.HasMore || !slices.Equal(stored, shown) || len(shown) != 2*len(want) {
		t.Fatal("default history did not preserve the committed tool events")
	}
	for i, call := range want {
		start, end := shown[2*i], shown[2*i+1]
		if start != (display{"tool_start", call.tool, call.args}) ||
			end.kind != "tool_end" || end.tool != call.tool || !strings.Contains(end.text, call.result) {
			t.Fatalf("unexpected argument display or execution result for tool call %d", i)
		}
	}
}
