package core

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeToolStartPrivacy(t *testing.T) {
	const read = `{"path" : "ord\u0069nary.txt"}`
	const task = `{"prompt":"child"}`
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, user string, last providerapi.Message) {
		switch {
		case last.Role == providerapi.RoleTool:
			writeSelectionReply(w, "finished")
		case user == "root":
			writeSelectionReply(w, "",
				worktreeTool("write", "SENSITIVE-id", `{"path":"denied.txt","content":"SENSITIVE-\u006bey"}`),
				worktreeTool("shell", "command", `{"command":"echo SENSITIVE-key"}`),
				worktreeTool("read", "ordinary", read),
				worktreeTask("delegate", task))
		case user == "child":
			writeSelectionReply(w, "",
				worktreeTool("mcp_demo", "nested", `{"arguments":{"items":[{"value":"SENSITIVE-\u006bey"}]}}`),
				worktreeTool("mcp_demo", "duplicate", `{"value":"SENSITIVE-\u006bey","v\u0061lue":"safe"}`),
				worktreeTool("mcp_demo", "header", `{"headers":{"Authoriz\u0061tion":"Bearer SENSITIVE-header"}}`),
				worktreeTool("mcp_demo", "text", `{"note":"one\nCookie\u003a SENSITIVE-cookie"}`))
		default:
			t.Error("unexpected Native input")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":%q,"apiKey":"SENSITIVE-key"},"models":{"model":{}}}},"mcp":{"enabled":false},
		"permissions":{"ask":["write"],"deny":["shell"]},"chat":%s}`, provider.URL, taskTreeChat(2, 8, 16)))
	db, listener := historyDiskLog(t, config), newTestListener()
	c := startTestCore(t, config, listener, db, openNative)
	run := worktreeStart(t, c, dir, "root", nil)
	pending := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
	sub := versionedPeer(t, listener, localipc.GroupCore)
	negotiateToolCalls(t, sub)
	if got := subscribeWire(t, sub, "events", run.TreeID, 0); got.Mode != "replay" {
		t.Fatal("missing events before approval")
	}
	if err := answerFixture(c, pending, "deny"); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, listener, run, completed)
	if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("denied write created a file or could not be checked")
	}

	rows := readTree(t, db, run.TreeID)
	var child string
	for _, row := range rows {
		got := readWire(t, sub).(localipc.Event).Event
		if got.Seq != row.Seq || !bytes.Equal(got.Payload, expectedTreePayload(t, row)) {
			t.Fatalf("subscription differs from stored event %d", row.Seq)
		}
		if bytes.Contains(row.Payload, []byte("SENSITIVE-")) {
			t.Errorf("private data reached stored event and subscription at %d", row.Seq)
		}
		if row.Type == taskAdmitted {
			record, err := decodeTreeRecord(row)
			if err != nil {
				t.Fatal(err)
			}
			child = record.(taskAdmissionRecord).TaskID
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cold := newTestListener()
	startTestCore(t, config, cold, historyDiskLog(t, config), openNative)
	peer := versionedPeer(t, cold, localipc.GroupCore)
	negotiateToolCalls(t, peer)
	visible := map[string]string{"read": read, "task": task}
	open := make(map[int64]string)
	var starts []string
	check := func(seq, call int64, kind, tool, text string) {
		t.Helper()
		if tool == "" {
			return
		}
		if kind == "tool_start" {
			starts = append(starts, tool)
			open[seq] = tool
			if call != seq || text != visible[tool] {
				t.Errorf("unexpected %s call number or argument display in history at %d", tool, seq)
			}
			return
		}
		if kind != "tool_end" || open[call] != tool || tool == "write" && !strings.Contains(text, "permission_denied") {
			t.Errorf("unexpected %s call number or result at %d", tool, seq)
		}
		delete(open, call)
	}
	head := int64(len(rows))
	for _, r := range historyPage(t, peer, localipc.RootHistoryParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: head}).Records {
		check(r.Seq, r.ToolCallSeq, r.Type, r.Tool, r.Text)
	}
	frame := callWire(t, peer, "child", localipc.TaskHistory, localipc.TaskHistoryParams{Workspace: dir, TreeID: run.TreeID, TaskID: child, HeadSeq: head})
	for _, r := range resultWire[localipc.TaskHistoryResult](t, frame, "child").TaskHistory.Records {
		check(r.Seq, r.ToolCallSeq, r.Type, r.Tool, r.Text)
	}
	if len(open) != 0 || !slices.Equal(starts, []string{"write", "shell", "read", "task", "mcp_demo", "mcp_demo", "mcp_demo", "mcp_demo"}) {
		t.Fatalf("unexpected history calls %v, still open %v", starts, open)
	}
}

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
	log, listener := memorySQLite(t), newTestListener()
	c := startTestCore(t, config, listener, log, openNative)
	run := worktreeStart(t, c, dir, "root", nil)
	awaitTurn(t, listener, run, completed)

	rows := readTree(t, log, run.TreeID)
	head := int64(len(rows))
	sub := versionedPeer(t, listener, localipc.GroupCore)
	negotiateToolCalls(t, sub)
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
	peer := versionedPeer(t, listener, localipc.GroupCore)
	page := historyPage(t, peer, localipc.RootHistoryParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: head})
	for _, record := range page.Records {
		if record.ToolCallSeq != 0 {
			t.Fatal("unnegotiated root history included a tool call number")
		}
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
