package core

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	codexMCPAccept  = `{"action":"accept","content":null,"_meta":null}`
	codexMCPDecline = `{"action":"decline","content":null,"_meta":null}`
)

func awaitCodexInteraction(t *testing.T, c *Core, run localipc.StartTurnResult, kind, previous string) localipc.InteractionParams {
	t.Helper()
	var pending localipc.Pending
	waitCodexFixture(t, func() bool {
		view := taskTreeView(t, c, run.TreeID)
		if len(view.Pending) > 1 {
			t.Fatalf("same invocation has more than one active interaction: %+v", view.Pending)
		}
		if len(view.Pending) == 1 && view.Pending[0].ID != previous {
			pending = view.Pending[0]
			return true
		}
		return false
	})
	if pending.TaskID != run.TreeID || pending.Kind != kind {
		t.Fatalf("wrong pending item: %+v", pending)
	}
	return localipc.InteractionParams{TreeID: run.TreeID, TaskID: pending.TaskID, Kind: kind, ID: pending.ID}
}

func assertCodexLedger(t *testing.T, f *codexCase, run localipc.StartTurnResult, requested, answered, canceled int) {
	t.Helper()
	rows := readCodexTree(t, f.log, run.TreeID)
	var requestCount, answerCount, cancelCount, finishes int
	for _, row := range rows {
		for _, secret := range []string{codexfixture.RPCSentinel, codexfixture.StderrSentinel, codexfixture.CommandSentinel, codexfixture.DiffSentinel, codexfixture.QuestionSentinel, codexfixture.OptionSentinel, codexfixture.AnswerSentinel, codexfixture.CredentialSentinel} {
			if strings.Contains(string(row.Payload), secret) {
				t.Fatalf("private payload leaked into %s at %d", row.Type, row.Seq)
			}
		}
		switch row.Type {
		case interactionRequested:
			requestCount++
			var req interactionRequestRecord
			if err := json.Unmarshal(row.Payload, &req); err != nil || req.TaskID != run.TreeID ||
				req.RunID != run.RunID || !slices.Equal(req.Lineage, []localipc.LineageEntry{{TaskID: run.TreeID, AdmissionSeq: rows[0].Seq}}) {
				t.Fatalf("wrong committed interaction lineage at %d: %s", row.Seq, row.Payload)
			}
		case interactionAnswered:
			answerCount++
		case taskCancel:
			cancelCount++
		case runFinished:
			finishes++
		}
	}
	if requestCount != requested || answerCount != answered || cancelCount != canceled || finishes != 1 {
		t.Fatalf("ledger requests=%d answers=%d cancels=%d terminals=%d, want %d/%d/%d/1",
			requestCount, answerCount, cancelCount, finishes, requested, answered, canceled)
	}
	core := f.host
	if core.life.Err() != nil {
		core, _ = f.core(t, f.log, allowFixturePolicy)
	}
	if pending := taskTreeView(t, core, run.TreeID).Pending; len(pending) != 0 {
		t.Fatalf("terminal left pending items: %+v", pending)
	}
}

func codexReplies(t *testing.T, f *codexCase) []codexfixture.Record {
	t.Helper()
	var replies []codexfixture.Record
	for _, row := range f.trace(t) {
		if row.Method == "server-reply" {
			replies = append(replies, row)
		}
	}
	return replies
}

func TestCodexNativeApprovalsSerializeOneTimeEffects(t *testing.T) {
	f := newCodexInstall(t).codexScenario(t, "approval-sequence", "", true)
	c, l := f.core(t, f.log, allowFixturePolicy)
	peer := versionedPeer(t, l, localipc.GroupCore)
	run := f.start(t, c, f.params())
	f.awaitMethod(t, "burst-sent")
	want := []struct {
		id, decision, result, target, effect string
		permission                           driver.Permission
	}{
		{`12`, "allow", `{"decision":"accept"}`, "Run command", "command-yes", driver.Shell},
		{`"12"`, "deny", `{"decision":"decline"}`, "Run command", "command-no", driver.Shell},
		{`"file-yes"`, "allow", `{"decision":"accept"}`, `move "source.txt" to "target.txt"`, "file-yes", driver.FileWrite},
		{`"file-no"`, "deny", `{"decision":"decline"}`, `move "source.txt" to "target.txt"`, "file-no", driver.FileWrite},
		{`"stdin"`, "allow", `{"decision":"accept"}`, "existing terminal", "stdin", driver.Shell},
		{`"mcp-yes"`, "allow", codexMCPAccept, `Call MCP tool "fixture_tool" on server "fixture"`, "mcp-yes", driver.MCP},
		{`"mcp-no"`, "deny", codexMCPDecline, `Call MCP tool "fixture_tool" on server "fixture"`, "mcp-no", driver.MCP},
	}
	lineage := []localipc.LineageEntry{{TaskID: run.TreeID, AdmissionSeq: readCodexTree(t, f.log, run.TreeID)[0].Seq}}
	previous := ""
	for _, expected := range want {
		p := awaitCodexInteraction(t, c, run, localipc.ApprovalKind, previous)
		if slices.ContainsFunc(codexReplies(t, f), func(reply codexfixture.Record) bool { return reply.ID == expected.id }) {
			t.Fatalf("native reply %s escaped before its approval", expected.id)
		}
		detail := resultWire[localipc.InteractionResult](t, callWire(t, peer, "get", localipc.GetInteraction, p), "get").Interaction
		if detail.RunID != run.RunID || !slices.Equal(detail.Lineage, lineage) {
			t.Fatalf("wrong approval lineage for %s: %+v", expected.id, detail)
		}
		if detail.Effects == nil || driver.Permission(*detail.Effects) != expected.permission || len(detail.Summary) > 4096 ||
			!strings.Contains(detail.Summary, expected.target) || strings.Contains(detail.Summary, codexfixture.CommandSentinel) ||
			strings.Contains(detail.Summary, codexfixture.DiffSentinel) || strings.Contains(detail.Summary, codexfixture.CredentialSentinel) {
			t.Fatalf("wrong approval summary for %s: %+v", expected.id, detail)
		}
		method, payload := answerParams(p, expected.decision)
		resultWire[localipc.Empty](t, callWire(t, peer, p.ID, method, payload), p.ID)
		previous = p.ID
	}
	f.finish(t, run, completed)
	replies := codexReplies(t, f)
	if len(replies) != len(want) {
		t.Fatalf("native replies = %+v", replies)
	}
	for i, expected := range want {
		reply := replies[i]
		if reply.ID != expected.id || reply.Text != expected.result {
			t.Fatalf("native response = %s %s, want %s %s", reply.ID, reply.Text, expected.id, expected.result)
		}
		body, err := os.ReadFile(filepath.Join(f.work, "effect-"+expected.effect))
		if expected.decision == "allow" && (err != nil || string(body) != expected.effect) ||
			expected.decision == "deny" && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("wrong executed effect for %s: %q, %v", expected.id, body, err)
		}
	}
	if count := countMethod(f.methods(t), "effect"); count != 4 {
		t.Fatalf("executed %d sentinel effects, want 4", count)
	}
	assertCodexLedger(t, f, run, len(want), len(want), 0)
}

func TestCodexNativeCommandDenialCancelsTurn(t *testing.T) {
	install := newCodexInstall(t)
	for _, test := range []struct{ behavior, wantID string }{
		{"command-cancel", `"cancel"`},
		{"write-stdin-cancel", `"cancel"`},
		{"approval-sequence", `12`},
	} {
		t.Run(test.behavior, func(t *testing.T) {
			f := install.codexScenario(t, test.behavior, "", true)
			c, _ := f.core(t, f.log, allowFixturePolicy)
			run := f.start(t, c, f.params())
			if test.behavior == "approval-sequence" {
				f.awaitMethod(t, "burst-sent")
			}
			p := awaitCodexInteraction(t, c, run, localipc.ApprovalKind, "")
			if err := answerFixture(c, p, "deny"); err != nil {
				t.Fatal(err)
			}
			if finish := f.finish(t, run, cancelled); !finish.BackendInterrupted {
				t.Fatalf("native cancellation did not interrupt the backend turn: %+v", finish)
			}
			replies := codexReplies(t, f)
			if len(replies) != 1 || replies[0].ID != test.wantID || replies[0].Text != `{"decision":"cancel"}` ||
				slices.Contains(f.methods(t), "effect") {
				t.Fatalf("denied approval got the wrong native reply or effect: %+v", f.trace(t))
			}
			assertCodexLedger(t, f, run, 1, 1, 0)
		})
	}
}

func TestCodexConcurrentNotificationsSurviveApproval(t *testing.T) {
	f := newCodexInstall(t).codexScenario(t, "approval-with-notifications", "", true)
	c, listener := f.core(t, f.log, allowFixturePolicy)
	run := f.start(t, c, f.params())
	captured := captureCodexRun(t, listener, run, func() {
		f.write(t, ".allow-approval-request", "go")
		p := awaitCodexInteraction(t, c, run, localipc.ApprovalKind, "")
		f.write(t, ".send-pending-notifications", "go")
		f.awaitMethod(t, "pending-notifications-sent")
		if err := answerFixture(c, p, "allow"); err != nil {
			t.Fatal(err)
		}
	})
	f.finish(t, run, completed)
	assertCodexLedger(t, f, run, 1, 1, 0)
	want := []driver.Event{
		{Type: "tool_start", Tool: "shell"},
		{Type: "tool_start", Tool: "web"},
		{Type: driver.EventMessagePreview, Text: "甲"},
		{Type: "tool_end", Tool: "web", Text: "completed"},
		{Type: "usage", Usage: &providerapi.Usage{Reported: codexUsageFields, InputTokens: 7, OutputTokens: 3, TotalTokens: 13, CacheReadTokens: 2, CacheWriteTokens: 1}},
		{Type: driver.EventMessagePreview},
		{Type: "delta", Text: "甲乙"},
		{Type: "usage", Usage: &providerapi.Usage{Reported: codexUsageFields, InputTokens: 9, OutputTokens: 3, TotalTokens: 15, CacheReadTokens: 2, CacheWriteTokens: 1}},
	}
	var live []driver.Event
	for _, row := range captured {
		live = append(live, row.Event)
	}
	// The two starts are checked against their event numbers by captureCodexRun.
	// The web result must keep its own number while the shell awaits approval.
	if len(live) == len(want) {
		want[0].ToolCallSeq = live[0].ToolCallSeq
		want[1].ToolCallSeq = live[1].ToolCallSeq
		want[3].ToolCallSeq = live[1].ToolCallSeq
	}
	if !reflect.DeepEqual(live, want) {
		t.Fatalf("live projected events = %+v, want %+v", live, want)
	}
	before := len(f.trace(t))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	log, err := diskSQLite(t, f.config)
	if err != nil {
		t.Fatal(err)
	}
	cold, _ := f.core(t, log, allowFixturePolicy)
	requireStatus(t, cold, localipc.RunParams(run), completed)
	view := taskTreeView(t, cold, run.TreeID)
	if len(view.PartialText) != 1 || view.PartialText[0].Text != "甲乙" {
		t.Fatalf("cold partial text = %+v, want 甲乙", view.PartialText)
	}
	replayed := codexOutputs(t, readCodexTree(t, log, run.TreeID))[run.RunID]
	if !reflect.DeepEqual(replayed, captured) || len(f.trace(t)) != before {
		t.Fatalf("cold replay changed projected events or started Codex: %+v", replayed)
	}
}

func TestCodexMCPApprovalRejectsRepeatForSameItem(t *testing.T) {
	f := newCodexInstall(t).codexScenario(t, "mcp-repeat-request", "", true)
	c, _ := f.core(t, f.log, allowFixturePolicy)
	run := f.start(t, c, f.params())
	p := awaitCodexInteraction(t, c, run, localipc.ApprovalKind, "")
	if err := answerFixture(c, p, "allow"); err != nil {
		t.Fatal(err)
	}
	if finish := f.finish(t, run, failed); !matchesOfficialFinish(finish, "codex", "turn_failed") {
		t.Fatalf("wrong terminal reason for repeated MCP approval: %+v", finish)
	}
	replies := codexReplies(t, f)
	if len(replies) != 2 || replies[0].ID != `"mcp-first"` || replies[0].Text != codexMCPAccept ||
		replies[1].ID != `"mcp-repeat"` || replies[1].Text != codexMCPDecline || countMethod(f.methods(t), "effect") != 1 {
		t.Fatalf("repeated MCP approval got the wrong reply or effect: %+v", f.trace(t))
	}
	assertCodexLedger(t, f, run, 1, 1, 1)
}

func TestCodexRejectsInvalidNativeInteractionGroups(t *testing.T) {
	install := newCodexInstall(t)
	for _, test := range []struct {
		behavior string
		result   string
	}{
		{"file-outside", `{"decision":"decline"}`},
		{"file-move-outside", `{"decision":"decline"}`},
		{"file-grant-root", `{"decision":"decline"}`},
		{"command-network", `{"decision":"decline"}`},
		{"command-additional", `{"decision":"decline"}`},
		{"human-command", `{"decision":"decline"}`},
		{"wrong-command-turn", `{"decision":"decline"}`},
		{"unknown-terminal", `{"decision":"decline"}`},
		{"command-without-once", `{"code":-32602,"message":"Invalid server request"}`},
		{"command-without-deny", `{"code":-32602,"message":"Invalid server request"}`},
		{"mcp-forged", codexMCPDecline},
		{"mcp-missing-marker", codexMCPDecline},
		{"mcp-requires-input", codexMCPDecline},
		{"mcp-nonboolean-input-flag", codexMCPDecline},
		{"mcp-null-input-flag", codexMCPDecline},
		{"mcp-ordinary-form", codexMCPDecline},
		{"mcp-required-field", codexMCPDecline},
		{"mcp-wrong-tool", codexMCPDecline},
		{"mcp-wrong-environment", codexMCPDecline},
		{"mcp-ambiguous-item", codexMCPDecline},
		{"mcp-url", codexMCPDecline},
		{"mcp-elicitation-id", codexMCPDecline},
		{"mcp-no-turn", codexMCPDecline},
		{"mcp-wrong-turn", codexMCPDecline},
		{"secret-question", `{"code":-32602,"message":"Invalid server request"}`},
		{"duplicate-question", `{"code":-32602,"message":"Invalid server request"}`},
		{"oversized-question", `{"code":-32602,"message":"Invalid server request"}`},
		{"install-question", `{"code":-32602,"message":"Invalid server request"}`},
		{"fallback-question", `{"code":-32602,"message":"Invalid server request"}`},
		{"async-question", ""},
		{"unsupported:item/tool/call", `{"code":-32601,"message":"Unsupported server request"}`},
		{"unsupported:account/chatgptAuthTokens/refresh", `{"code":-32601,"message":"Unsupported server request"}`},
		{"unsupported:attestation/generate", `{"code":-32601,"message":"Unsupported server request"}`},
		{"unsupported:applyPatchApproval", `{"code":-32601,"message":"Unsupported server request"}`},
		{"unsupported:execCommandApproval", `{"code":-32601,"message":"Unsupported server request"}`},
	} {
		t.Run(test.behavior, func(t *testing.T) {
			f := install.codexScenario(t, test.behavior, "", true)
			c, _ := f.core(t, f.log, allowFixturePolicy)
			run := f.start(t, c, f.params())
			state, cancelCount := failed, 1
			if test.result == "" {
				state, cancelCount = completed, 0
			}
			f.finish(t, run, state)
			assertCodexLedger(t, f, run, 0, 0, cancelCount)
			replies := codexReplies(t, f)
			if test.result == "" && len(replies) != 0 ||
				test.result != "" && (len(replies) != 1 || replies[0].Text != test.result) ||
				slices.Contains(f.methods(t), "effect") {
				t.Fatalf("out-of-scope interaction got a native effect or wrong reply: %v", f.trace(t))
			}
		})
	}
}

func TestCodexChoiceOnlyQuestionOverIPC(t *testing.T) {
	f := newCodexInstall(t).scenario(t, "restricted-question", "")
	c, l := f.core(t, f.log, allowFixturePolicy)
	peer := versionedPeer(t, l, localipc.GroupCore)
	run := f.start(t, c, f.params())
	p := awaitCodexInteraction(t, c, run, localipc.QuestionKind, "")
	d := resultWire[localipc.InteractionResult](t, callWire(t, peer, "get", localipc.GetInteraction, p), "get").Interaction
	if !d.ChoiceOnly || d.Multiple == nil || *d.Multiple || d.Question != codexfixture.QuestionSentinel+" first" ||
		!slices.Equal(d.Descriptions, []string{"Choose this option"}) || !slices.Equal(d.Options, []string{codexfixture.OptionSentinel}) {
		t.Fatal("missing choice-only single question or descriptions")
	}
	method, wrong := answerParams(p, codexfixture.OptionSentinel+" ")
	handoffWireError(t, callWire(t, peer, "invalid", method, wrong), "invalid", "invalid_answer")
	if _, err := c.GetInteraction(p); err != nil || len(codexReplies(t, f)) != 0 {
		t.Fatal("a non-member consumed the single question")
	}
	_, exact := answerParams(p, codexfixture.OptionSentinel)
	resultWire[localipc.Empty](t, callWire(t, peer, "exact", method, exact), "exact")
	f.finish(t, run, completed)
	assertCodexLedger(t, f, run, 1, 1, 0)
	if replies := codexReplies(t, f); len(replies) != 1 || replies[0].Text != `{"answers":{"one":{"answers":["`+codexfixture.OptionSentinel+`"]}}}` {
		t.Fatal("expected exactly one native label")
	}
}

func TestCodexQuestionGroupOverIPC(t *testing.T) {
	f := newCodexInstall(t).scenario(t, "multi-question", "")
	c, l := f.core(t, f.log, allowFixturePolicy)
	peer := versionedPeer(t, l, localipc.GroupCore)
	run := f.start(t, c, f.params())
	p := awaitCodexInteraction(t, c, run, localipc.QuestionKind, "")
	detail := resultWire[localipc.InteractionResult](t, callWire(t, peer, "get", localipc.GetInteraction, p), "get").Interaction
	want := []localipc.InteractionQuestion{
		{Key: p.ID + ".1", Question: codexfixture.QuestionSentinel + " first", Options: []string{codexfixture.OptionSentinel}, Descriptions: []string{"Choose this option"}},
		{Key: p.ID + ".2", Question: codexfixture.QuestionSentinel + " second"},
		{Key: p.ID + ".3", Question: codexfixture.QuestionSentinel + " third", Options: []string{codexfixture.OptionSentinel, "  third;\n "}, Descriptions: []string{"", "Third detail"}, ChoiceOnly: true},
	}
	if detail.RunID != run.RunID || detail.Question != "" || detail.Multiple != nil || !reflect.DeepEqual(detail.Questions, want) {
		t.Fatal("one native request must expose just one ordered group with local keys")
	}
	copy, err := c.GetInteraction(p)
	if err != nil {
		t.Fatal(err)
	}
	copy.Interaction.Questions[0].Options[0] = "changed"
	copy.Interaction.Questions[0].Descriptions[0] = "changed"
	copy.Interaction.Questions[1].Key = "changed"
	answer := groupAnswerParams(p, codexfixture.OptionSentinel, codexfixture.AnswerSentinel, "  third;\n ")
	for _, change := range []func(*localipc.QuestionParams){
		func(v *localipc.QuestionParams) { v.Answers = nil; v.Answer = "single" },
		func(v *localipc.QuestionParams) { v.Answer = "mixed" },
		func(v *localipc.QuestionParams) { v.Answers = v.Answers[:2] },
		func(v *localipc.QuestionParams) { v.Answers[2].Key = v.Answers[1].Key },
		func(v *localipc.QuestionParams) { v.Answers[2].Key = "999.3" },
		func(v *localipc.QuestionParams) { slices.Reverse(v.Answers) },
		func(v *localipc.QuestionParams) { v.Answers[2].Answer = "" },
		func(v *localipc.QuestionParams) { v.Answers[2].Answer = "third;" },
		func(v *localipc.QuestionParams) { v.Answers[2].Answer = "\xff" },
		func(v *localipc.QuestionParams) { v.Answers[2].Answer = strings.Repeat("x", 8193) },
	} {
		invalid := answer
		invalid.Answers = slices.Clone(answer.Answers)
		change(&invalid)
		requireCode(t, c.AnswerQuestion(invalid), "invalid_answer")
	}
	if after, err := c.GetInteraction(p); err != nil || !reflect.DeepEqual(after.Interaction, detail) || len(codexReplies(t, f)) != 0 {
		t.Fatal("invalid or partial answers changed the group")
	}
	const method = "answer_question"
	resultWire[localipc.Empty](t, callWire(t, peer, "group", method, answer), "group")
	other := versionedPeer(t, l, localipc.GroupCore)
	receipt := localipc.GetCommandReceiptParams{OriginInstance: c.InstanceID(), RequestID: "group", Method: method}
	got := resultWire[localipc.GetCommandReceiptResult](t, callWire(t, other, "lookup", localipc.GetCommandReceipt, receipt), "lookup").CommandReceipt
	if got.State != "done" || got.ValidateFor("group") != nil || len(got.Reply)+4 > 1024 || strings.Contains(got.Reply, codexfixture.AnswerSentinel) {
		t.Fatal("group consumption did not commit a bounded, private receipt")
	}
	answer.Answers[2].Answer = "replacement"
	handoffWireError(t, callWire(t, other, "group", method, answer), "group", "request_id_conflict")
	handoffWireError(t, callWire(t, other, "second", method, answer), "second", "interaction_not_pending")
	f.finish(t, run, completed)
	replies := codexReplies(t, f)
	if len(replies) != 1 || replies[0].ID != `"qs"` ||
		replies[0].Text != `{"answers":{"  private-key  ":{"answers":["  third;\n "]},"one":{"answers":["`+codexfixture.OptionSentinel+`"]},"two":{"answers":["`+codexfixture.AnswerSentinel+`"]}}}` {
		t.Fatalf("wrong native reply for the question group: %+v", replies)
	}
	assertCodexLedger(t, f, run, 1, 1, 0)
	for _, row := range readCodexTree(t, f.log, run.TreeID) {
		if strings.Contains(string(row.Payload), "private-key") || strings.Contains(string(row.Payload), "Third detail") {
			t.Fatal("native key or description entered the ledger")
		}
		if row.Type == interactionRequested {
			var request interactionRequestRecord
			if json.Unmarshal(row.Payload, &request) != nil || request.OptionCount == nil || *request.OptionCount != 0 || request.Multiple == nil || *request.Multiple {
				t.Fatal("group metadata changed the ledger shape")
			}
		}
	}
}

func TestCodexIPCReconnectAndCompetingDecisions(t *testing.T) {
	f := newCodexInstall(t).codexScenario(t, "approval-hold", "", true)
	c, l := f.core(t, f.log, allowFixturePolicy)
	a := versionedPeer(t, l, localipc.GroupCore)
	run := resultWire[localipc.StartTurnResult](t, callWire(t, a, "start", "start_turn", f.params()), "start")
	p := awaitCodexInteraction(t, c, run, localipc.ApprovalKind, "")
	_ = a.Close()
	b := versionedPeer(t, l, localipc.GroupCore)
	detail := resultWire[localipc.InteractionResult](t, callWire(t, b, "get", localipc.GetInteraction, p), "get").Interaction
	firstSeq := readCodexTree(t, f.log, run.TreeID)[0].Seq
	if detail.RunID != run.RunID || !slices.Equal(detail.Lineage, []localipc.LineageEntry{{TaskID: run.TreeID, AdmissionSeq: firstSeq}}) {
		t.Fatalf("reconnecting client got wrong lineage: %+v", detail)
	}
	method, allow := answerParams(p, "allow")
	_, deny := answerParams(p, "deny")
	for _, caps := range [][]string{{localipc.GroupProfiles}, nil} {
		server, raw := net.Pipe()
		defer raw.Close()
		_ = raw.SetDeadline(time.Now().Add(6 * time.Second))
		l.incoming <- server
		hello := localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps}
		limited, err := localipc.NewClient(raw, hello)
		if err != nil {
			t.Fatal(err)
		}
		for _, request := range []struct {
			id, method string
			params     any
		}{{"no-cap-get", localipc.GetInteraction, p}, {"receipt-probe", method, deny}} {
			want := localipc.Error{RequestID: request.id, Code: "unsupported_command"}
			if err := limited.Send(request.id, request.method, request.params); err != want {
				t.Fatalf("unnegotiated client guard returned %v", err)
			}
			if err := localipc.WriteFrame(raw, localipc.Request{InstanceID: c.InstanceID(), RequestID: request.id,
				Method: request.method, Params: request.params}); err != nil {
				t.Fatal(err)
			}
			if got := readWire(t, limited); got != want {
				t.Fatalf("unnegotiated server guard returned %+v", got)
			}
		}
	}
	wrongKind := p
	wrongKind.Kind = localipc.QuestionKind
	if got := callWire(t, b, "wrong-kind", localipc.GetInteraction, wrongKind); !matchesCommandError(got, "wrong-kind", "interaction_not_pending") {
		t.Fatalf("wrong kind reached the pending approval: %+v", got)
	}
	a = versionedPeer(t, l, localipc.GroupCore)
	if err := a.Send("receipt-probe", method, allow); err != nil {
		t.Fatal(err)
	}
	if err := b.Send("competing", method, deny); err != nil {
		t.Fatal(err)
	}
	win, lose := readWire(t, a), readWire(t, b)
	winner, loser, winning, changed := "receipt-probe", "competing", allow, deny
	if _, ok := lose.(localipc.Result); ok {
		win, lose, winner, loser, winning, changed = lose, win, loser, winner, changed, winning
	}
	resultWire[localipc.Empty](t, win, winner)
	if !matchesCommandError(lose, loser, "interaction_not_pending") {
		t.Fatalf("competing decision = %+v", lose)
	}
	resultWire[localipc.Empty](t, callWire(t, b, winner, method, winning), winner)
	if got := callWire(t, b, winner, method, changed); got != (localipc.Error{RequestID: winner, Code: "request_id_conflict"}) {
		t.Fatalf("changed decision with the same request ID = %+v", got)
	}
	f.finish(t, run, completed)
	replies := codexReplies(t, f)
	want := `{"decision":"accept"}`
	if winner == "competing" {
		want = `{"decision":"decline"}`
	}
	if len(replies) != 1 || replies[0].Text != want {
		t.Fatalf("the native request did not get exactly the winning decision: %+v", replies)
	}
	assertCodexLedger(t, f, run, 1, 1, 0)
}
