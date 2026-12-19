package agentenv_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/core"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const (
	fixtureRef    = "  Agent/session/会話🧌  "
	fixtureModel  = "fixture-model"
	fixtureSecret = "private-fixture-file-content"
)

type acpObject = map[string]any

type productionACP struct {
	config, work, blocker string
	log                   *session.SQLiteStore
}

func newProductionACP(t *testing.T, base, program, duration string, approval bool) productionACP {
	t.Helper()
	dir, err := os.MkdirTemp(base, "core-")
	if err != nil {
		t.Fatal(err)
	}
	f := productionACP{config: filepath.Join(dir, "config"), work: filepath.Join(dir, "work"), blocker: filepath.Join(dir, "blocker")}
	for _, path := range []string{f.config, f.work, f.blocker} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.configure(t, program, duration, true, approval)
	f.log, err = session.OpenSQLite(t.Context(), f.config, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.log.Close() })
	return f
}

func (f productionACP) configure(t *testing.T, program, duration string, mcp, approval bool) {
	t.Helper()
	official := acpObject{"driver": "acp", "acp_profile": "kimi-code", "executable": program}
	if approval {
		official["permission_mode"] = "approval"
	}
	writeACPJSON(t, filepath.Join(f.config, providerconfig.Filename), acpObject{
		"model": "kimi/" + fixtureModel, "provider": acpObject{"kimi": official, "alternate": official},
		"chat": acpObject{"max_duration": duration, "task": acpObject{"max_concurrency": 1}}, "mcp": acpObject{"enabled": mcp},
	})
}

func (f productionACP) start(t *testing.T) *core.Core {
	t.Helper()
	c, err := core.Start(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

func (f productionACP) params(tree *string) localipc.StartTurnParams {
	return localipc.StartTurnParams{Workspace: f.work, Input: "offline fixture prompt", SessionID: tree, Driver: new("acp"), Model: new("kimi/" + fixtureModel)}
}

func writeACPFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeACPJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	writeACPFile(t, path, string(raw))
}

func fixtureScenario(turn, mode string) acpObject {
	return acpObject{"Turn": turn, "SessionResult": acpObject{
		"sessionId": fixtureRef, "modes": acpObject{"currentModeId": mode},
		"configOptions": []acpObject{
			{"id": "model", "type": "select", "category": "model", "name": "Model",
				"currentValue": fixtureModel, "options": []acpObject{{"value": fixtureModel, "name": "Fixture model"}}},
			{"id": "mode", "type": "select", "category": "mode", "name": "Mode",
				"currentValue": mode, "options": []acpObject{{"value": "default", "name": "Default"}, {"value": "auto", "name": "Auto"}, {"value": "yolo", "name": "YOLO"}}},
		},
	}}
}

func acpUpdate(update acpObject) acpObject {
	return acpObject{"jsonrpc": "2.0", "method": "session/update", "params": acpObject{"sessionId": fixtureRef, "update": update}}
}

func acpText(text string) acpObject {
	return acpObject{"sessionUpdate": "agent_message_chunk", "content": acpObject{"type": "text", "text": text}}
}

func requestFixtureApproval() acpObject {
	return acpObject{"Frames": []acpObject{
		acpUpdate(acpText("before approval")),
		acpUpdate(acpObject{"sessionUpdate": "tool_call", "toolCallId": "20:write-1", "title": "Write file", "kind": "edit", "status": "in_progress",
			"rawInput": acpObject{"path": "fixture.txt", "content": fixtureSecret}}),
		{"jsonrpc": "2.0", "method": "session/request_permission", "id": "approval-rpc-1", "params": acpObject{
			"sessionId": fixtureRef, "toolCall": acpObject{"toolCallId": "20:write-1", "title": "Write", "locations": []acpObject{{"path": "fixture.txt"}}},
			"options": []acpObject{
				{"optionId": "approve_always", "name": "Always", "kind": "allow_always"},
				{"optionId": "reject", "name": "Deny", "kind": "reject_once"},
				{"optionId": "approve_once", "name": "Allow once", "kind": "allow_once"},
			},
		}},
	}}
}

var acpIPCCaps = []string{localipc.GroupCore}

func acpPeer(t *testing.T, c *core.Core, caps []string) (*localipc.Client, net.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	conn, err := endpoint.Dial(ctx, c.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	return peer, conn
}

func readACPIPC(t *testing.T, peer *localipc.Client) localipc.Frame {
	t.Helper()
	frame, err := peer.Read()
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func callACPIPC(t *testing.T, peer *localipc.Client, id, method string, params any) localipc.Frame {
	t.Helper()
	if err := peer.Send(id, method, params); err != nil {
		t.Fatal(err)
	}
	return readACPIPC(t, peer)
}

func acpResult[T any](t *testing.T, frame localipc.Frame, id string) T {
	t.Helper()
	result, ok := frame.(localipc.Result)
	if !ok || result.RequestID != id {
		t.Fatalf("IPC result for %s = %+v", id, frame)
	}
	value, ok := result.Value.(T)
	if !ok {
		t.Fatalf("IPC result for %s has value %+v", id, result.Value)
	}
	return value
}

func acpIPCError(t *testing.T, frame localipc.Frame, id, code string) localipc.Error {
	t.Helper()
	got, ok := frame.(localipc.Error)
	if !ok || got.RequestID != id || got.Code != code {
		t.Fatalf("IPC error for %s = %+v, want %s", id, frame, code)
	}
	return got
}

func acpWait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func acpJournal(t *testing.T, log *session.SQLiteStore, id string) []session.TreeEvent {
	t.Helper()
	var rows []session.TreeEvent
	if err := log.WalkCommitted(t.Context(), id, 0, func(row session.TreeEvent) error { rows = append(rows, row); return nil }); err != nil {
		t.Fatal(err)
	}
	return rows
}

func copyACPEvent(t *testing.T, db *session.SQLiteStore, id string, row session.TreeEvent) {
	t.Helper()
	d := session.TreeDelta{TreeID: id, ExpectedHead: row.Seq - 1, Type: row.Type, Payload: row.Payload}
	if row.Type == "run.started" {
		p := acpRecord[map[string]any](t, row.Payload)
		if row.Seq == 1 {
			d.Create = &session.TreeWorkspace{WorkspaceID: p["workspace_id"].(string), Workspace: p["workspace"].(string)}
		}
		d.Run = &session.RunDelta{RunID: p["run_id"].(string), InstanceID: p["instance_id"].(string), State: "running", StartSeq: row.Seq, Source: "user"}
	} else if row.Type == "run.finished" {
		p := acpRecord[map[string]any](t, row.Payload)
		run, err := db.GetRun(t.Context(), id, p["run_id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		d.Run = &session.RunDelta{RunID: run.RunID, StartSeq: run.StartSeq, State: p["state"].(string)}
	}
	if _, err := db.Append(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func acpRecord[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var record T
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func (f productionACP) pending(t *testing.T, run localipc.StartTurnResult) localipc.InteractionParams {
	t.Helper()
	var params localipc.InteractionParams
	acpWait(t, "committed approval", func() bool {
		for _, row := range acpJournal(t, f.log, run.TreeID) {
			if row.Type == "interaction.requested" {
				params = localipc.InteractionParams{TreeID: run.TreeID, TaskID: run.TreeID,
					Kind: localipc.ApprovalKind, ID: strconv.FormatInt(row.Seq, 10)}
				return true
			}
			if row.Type == "run.finished" {
				t.Fatalf("ACP finished before requesting approval: %s", row.Payload)
			}
		}
		return false
	})
	return params
}

type acpFinish struct {
	RunID       string          `json:"run_id"`
	State       string          `json:"state"`
	Reclaim     string          `json:"reclaim_scope"`
	ReclaimErr  string          `json:"reclaim_error"`
	Interrupted bool            `json:"backend_interrupted"`
	Usage       json.RawMessage `json:"usage"`
	Error       string          `json:"error"`
}

func (f productionACP) finish(t *testing.T, peer *localipc.Client, run localipc.StartTurnResult, state string) acpFinish {
	t.Helper()
	acpWait(t, "terminal run", func() bool {
		got := acpResult[localipc.StatusResult](t, callACPIPC(t, peer, "status", "status", localipc.RunParams(run)), "status").State
		if got == "running" {
			return false
		}
		if got != state {
			rows := acpJournal(t, f.log, run.TreeID)
			t.Fatalf("run ended %q, want %q: %s", got, state, rows[len(rows)-1].Payload)
		}
		return true
	})
	for _, row := range slices.Backward(acpJournal(t, f.log, run.TreeID)) {
		if row.Type == "run.finished" {
			finish := acpRecord[acpFinish](t, row.Payload)
			if finish.RunID != run.RunID {
				continue
			}
			if finish.State != state || finish.Reclaim != proctree.Tree || finish.ReclaimErr != "" || finish.Usage != nil {
				t.Fatalf("unexpected ACP terminal evidence: %+v", finish)
			}
			return finish
		}
	}
	t.Fatal("missing confirmed ACP terminal row")
	return acpFinish{}
}

type fixtureMessage struct {
	Method             string
	ID, Params, Result json.RawMessage
}

type fixtureTrace struct {
	Kind, Detail string
	Message      fixtureMessage
}

func acpTrace(t *testing.T, workspace string) []fixtureTrace {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(workspace, "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var result []fixtureTrace
	for {
		line, rest, complete := bytes.Cut(raw, []byte{'\n'})
		if !complete {
			return result
		}
		trace := acpRecord[fixtureTrace](t, line)
		if trace.Kind == "fixture-error" {
			t.Fatalf("ACP fixture fault: %s", trace.Detail)
		}
		result = append(result, trace)
		raw = rest
	}
}

func acpFixtureMethods(trace []fixtureTrace) []string {
	var result []string
	for _, event := range trace {
		if event.Kind == "recv" && event.Message.Method != "" {
			result = append(result, event.Message.Method)
		}
	}
	return result
}

func acpPermissionReplies(trace []fixtureTrace) []fixtureMessage {
	var result []fixtureMessage
	for _, event := range trace {
		if event.Kind == "recv" && string(event.Message.ID) == `"approval-rpc-1"` {
			result = append(result, event.Message)
		}
	}
	return result
}

func assertApprovalGroupGate(t *testing.T, c *core.Core, params localipc.InteractionParams, answer localipc.ApprovalParams) {
	t.Helper()
	for _, caps := range [][]string{nil, {localipc.GroupProfiles}} {
		peer, conn := acpPeer(t, c, caps)
		for _, request := range []localipc.Request{
			{RequestID: "detail", Method: localipc.GetInteraction, Params: params},
			{RequestID: "answer", Method: "answer_approval", Params: answer},
		} {
			request.InstanceID = c.InstanceID()
			if err := localipc.WriteFrame(conn, request); err != nil {
				t.Fatal(err)
			}
			acpIPCError(t, readACPIPC(t, peer), request.RequestID, "unsupported_command")
		}
		_ = peer.Close()
	}
}

func testACPApprovalIPC(t *testing.T, base, program string, timeout bool) {
	duration := "2s"
	if timeout {
		duration = "30s"
	}
	f := newProductionACP(t, base, program, duration, true)
	scenario := fixtureScenario("permissions", "default")
	output := acpObject{"Frames": []acpObject{acpUpdate(acpText(" then buffered output"))}, "Signal": "tail-written"}
	queuedOutput := acpObject{"Frames": []acpObject{acpUpdate(acpText(" and queued output"))}, "Signal": "queued-tail-written"}
	after := acpObject{"Read": 1, "Action": "end_turn"}
	if timeout {
		after = acpObject{"Read": 2, "Action": "cancelled"}
	}
	scenario["PermissionSteps"] = []acpObject{requestFixtureApproval(), {"Gate": "tail"}, output,
		{"Gate": "queued"}, queuedOutput, after}
	writeACPJSON(t, filepath.Join(f.work, "scenario.json"), scenario)
	writeACPJSON(t, filepath.Join(f.blocker, "scenario.json"), fixtureScenario("gated", "default"))
	c := f.start(t)
	a, _ := acpPeer(t, c, acpIPCCaps)
	begin := f.params(nil)
	if timeout {
		begin.TimeoutMS = new(5000)
	}
	run := acpResult[localipc.StartTurnResult](t, callACPIPC(t, a, "start-a", "start_turn", begin), "start-a")
	pending := f.pending(t, run)
	_ = a.Close()

	if !timeout {
		// This disconnected wait exceeds the first call's execution budget.
		// Its human wait must pause that budget.
		time.Sleep(2100 * time.Millisecond)
	}
	b, _ := acpPeer(t, c, acpIPCCaps)
	detail := acpResult[localipc.InteractionResult](t, callACPIPC(t, b, "takeover", localipc.GetInteraction, pending), "takeover").Interaction
	lineage := []localipc.LineageEntry{{TaskID: run.TreeID, AdmissionSeq: 1}}
	if detail.RunID != run.RunID || detail.Effects == nil || *detail.Effects != uint8(driver.FileWrite) ||
		!slices.Equal(detail.Lineage, lineage) || !strings.Contains(detail.Summary, "fixture.txt") ||
		strings.Contains(detail.Summary, fixtureSecret) {
		t.Fatalf("wrong approval after disconnect: %+v", detail)
	}
	allow := localipc.ApprovalParams{TreeID: run.TreeID, TaskID: run.TreeID, ApprovalID: pending.ID, Decision: "allow"}
	deny := allow
	deny.Decision = "deny"
	if !timeout {
		assertApprovalGroupGate(t, c, pending, deny)
	}

	blockerParams := f.params(nil)
	blockerParams.Workspace = f.blocker
	blocker := acpResult[localipc.StartTurnResult](t, callACPIPC(t, b, "start-b", "start_turn", blockerParams), "start-b")
	acpWait(t, "turn B prompt on the only slot", func() bool {
		return slices.Contains(acpFixtureMethods(acpTrace(t, f.blocker)), "session/prompt")
	})
	writeACPFile(t, filepath.Join(f.work, "permission-gate-tail"), "send while awaiting approval")
	acpWait(t, "buffered fixture output", func() bool {
		return slices.ContainsFunc(acpTrace(t, f.work), func(e fixtureTrace) bool { return e.Kind == "tail-written" })
	})

	a, _ = acpPeer(t, c, acpIPCCaps)
	if err := a.Send("allow", "answer_approval", allow); err != nil {
		t.Fatal(err)
	}
	if err := b.Send("deny", "answer_approval", deny); err != nil {
		t.Fatal(err)
	}
	left, right := readACPIPC(t, a), readACPIPC(t, b)
	winner, won, changed, option := "allow", allow, deny, "approve_once"
	if _, ok := right.(localipc.Result); ok {
		acpIPCError(t, left, "allow", "interaction_not_pending")
		acpResult[localipc.Empty](t, right, "deny")
		winner, won, changed, option = "deny", deny, allow, "reject"
	} else {
		acpIPCError(t, right, "deny", "interaction_not_pending")
		acpResult[localipc.Empty](t, left, "allow")
	}
	acpResult[localipc.Empty](t, callACPIPC(t, b, winner, "answer_approval", won), winner)
	acpIPCError(t, callACPIPC(t, b, winner, "answer_approval", changed), winner, "request_id_conflict")
	writeACPFile(t, filepath.Join(f.work, "permission-gate-queued"), "send after the ledger records a decision")
	acpWait(t, "output while the answered call is queued", func() bool {
		return slices.ContainsFunc(acpTrace(t, f.work), func(e fixtureTrace) bool { return e.Kind == "queued-tail-written" })
	})

	queued := acpJournal(t, f.log, run.TreeID)
	if queued[len(queued)-1].Type != "interaction.answered" || len(acpPermissionReplies(acpTrace(t, f.work))) != 0 ||
		slices.ContainsFunc(queued, func(row session.TreeEvent) bool {
			return bytes.Contains(row.Payload, []byte("then buffered output")) || bytes.Contains(row.Payload, []byte("and queued output"))
		}) {
		t.Fatal("turn A published its decision or buffered output while turn B owned the slot")
	}

	wantOutcome, wantOption := "selected", option
	if timeout {
		finish := f.finish(t, b, run, "cancelled")
		if finish.Interrupted || finish.Error != "turn_failed" ||
			!slices.Contains(acpFixtureMethods(acpTrace(t, f.work)), "session/cancel") {
			t.Fatalf("absolute timeout did not take precedence: %+v", finish)
		}
		if got := acpResult[localipc.StatusResult](t, callACPIPC(t, b, "b-status", "status", localipc.RunParams(blocker)), "b-status"); got.State != "running" {
			t.Fatalf("turn A deadline also stopped turn B: %+v", got)
		}
		wantOutcome, wantOption = "cancelled", ""
	}
	writeACPFile(t, filepath.Join(f.blocker, "exit-gate"), "release B")
	f.finish(t, b, blocker, "completed")
	if !timeout {
		f.finish(t, b, run, "completed")
	}
	replies := acpPermissionReplies(acpTrace(t, f.work))
	if len(replies) != 1 {
		t.Fatalf("ACP got %d replies, want exactly one", len(replies))
	}
	reply := acpRecord[struct {
		Outcome struct{ Outcome, OptionID string }
	}](t, replies[0].Result)
	if reply.Outcome.Outcome != wantOutcome || reply.Outcome.OptionID != wantOption {
		t.Fatalf("ACP reply = %s, want %s %s", replies[0].Result, wantOutcome, wantOption)
	}
	var projected string
	var requests, answers int
	rows := acpJournal(t, f.log, run.TreeID)
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte(fixtureSecret)) {
			t.Fatal("raw approval data entered the ACP journal")
		}
		switch row.Type {
		case "interaction.requested":
			requests++
		case "interaction.answered":
			answers++
		case "driver.event":
			event := acpRecord[struct{ Event driver.Event }](t, row.Payload).Event
			if event.Type == "delta" {
				projected += event.Text
			}
		}
	}
	wantText := "before approval"
	if !timeout {
		wantText += " then buffered output and queued output"
	}
	if requests != 1 || answers != 1 || projected != wantText {
		t.Fatalf("ledger requests=%d answers=%d, output %q, want %q", requests, answers, projected, wantText)
	}
}

func requireACPRule(t *testing.T, peer *localipc.Client, run localipc.StartTurnResult, state string) {
	t.Helper()
	p := localipc.TurnRulesParams{TreeID: run.TreeID, RunID: run.RunID}
	rules := acpResult[localipc.TurnRulesResult](t, callACPIPC(t, peer, "rules", localipc.TurnRules, p), "rules")
	if len(rules) != 1 || rules[0].State != state || rules[0].TaskID != run.TreeID {
		t.Fatalf("recorded rules = %+v, want %s", rules, state)
	}
	got := acpRecord[driver.RuleSummary](t, rules[0].Rules)
	initial := driver.RulesPrepared
	if state == driver.RulesEmpty {
		initial = driver.RulesEmpty
	}
	if got.Delivery != (driver.RuleDelivery{Method: driver.DriverInput, State: initial}) || (got.Bytes == 0) != (state == driver.RulesEmpty) {
		t.Fatalf("recorded initial delivery = %+v", got)
	}
}

func testACPRuleOrigins(t *testing.T, base, program string) {
	f := newProductionACP(t, base, program, "30s", false)
	scenario := fixtureScenario("script", "yolo")
	scenario["Updates"] = []acpObject{{"sessionUpdate": "usage_update", "used": 32, "size": 128}}
	scenarioPath := filepath.Join(f.work, "scenario.json")
	writeACPJSON(t, scenarioPath, scenario)
	hot := f.start(t)
	peer, _ := acpPeer(t, hot, acpIPCCaps)
	first := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "initial", "start_turn", f.params(nil)), "initial")
	f.finish(t, peer, first, "completed")
	requireACPRule(t, peer, first, driver.RulesEmpty)

	again := f.params(&first.TreeID)
	for _, tc := range []struct {
		name, code string
		change     func(*localipc.StartTurnParams)
	}{
		{"model", "binding_mismatch", func(p *localipc.StartTurnParams) { p.Model = new("kimi/other") }},
		{"instance", "binding_mismatch", func(p *localipc.StartTurnParams) { p.Model = new("alternate/" + fixtureModel) }},
		{"provider-only", "binding_mismatch", func(p *localipc.StartTurnParams) { p.Provider = new("alternate") }},
		{"workspace", "workspace_mismatch", func(p *localipc.StartTurnParams) { p.Workspace = f.blocker }},
	} {
		p := again
		tc.change(&p)
		acpIPCError(t, callACPIPC(t, peer, tc.name, "start_turn", p), tc.name, tc.code)
	}
	want := []string{"initialize", "session/new", "session/prompt"}
	if methods := acpFixtureMethods(acpTrace(t, f.work)); !slices.Equal(methods, want) || len(acpTrace(t, f.blocker)) != 0 {
		t.Fatalf("binding rejection started an Agent: %v", methods)
	}
	second := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "hot-resume", "start_turn", again), "hot-resume")
	f.finish(t, peer, second, "completed")
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}

	f.configure(t, program, "30s", false, false)
	limited := f.start(t)
	peer, _ = acpPeer(t, limited, acpIPCCaps)
	before := acpTrace(t, f.work)
	acpIPCError(t, callACPIPC(t, peer, "mask", "start_turn", again), "mask", "permission_unsupported")
	if len(acpTrace(t, f.work)) != len(before) {
		t.Fatal("changed permissions started an Agent")
	}
	if err := limited.Close(); err != nil {
		t.Fatal(err)
	}
	f.configure(t, program, "30s", true, false)

	cold := f.start(t)
	peer, _ = acpPeer(t, cold, acpIPCCaps)
	requireACPRule(t, peer, second, driver.RulesEmpty)
	if len(acpTrace(t, f.work)) != len(before) {
		t.Fatal("cold rule query launched an Agent")
	}
	third := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "cold-resume", "start_turn", again), "cold-resume")
	f.finish(t, peer, third, "completed")
	requireACPRule(t, peer, third, driver.RulesEmpty)
	if first.TreeID != second.TreeID || second.TreeID != third.TreeID || first.RunID == second.RunID || second.RunID == third.RunID {
		t.Fatalf("unexpected continuation IDs: %v %v %v", first, second, third)
	}
	rows := acpJournal(t, f.log, first.TreeID)
	var starts int
	for _, row := range rows {
		switch row.Type {
		case "run.started":
			record := acpRecord[struct {
				Selection driver.Selection
				Profile   struct{ Name, Version string } `json:"acp_profile"`
			}](t, row.Payload)
			if record.Selection.BackendRef != fixtureRef || record.Profile.Name != "kimi-code" || record.Profile.Version != "2.9.1" {
				t.Fatalf("lost opaque reference or sealed profile: %+v", record)
			}
			starts++
		case "driver.event":
			if e := acpRecord[struct{ Event driver.Event }](t, row.Payload).Event; e.Type == "usage" || e.Usage != nil {
				t.Fatalf("ACP window usage was recorded as billable usage: %+v", e)
			}
		}
	}
	want = append(want, "initialize", "session/resume", "session/prompt", "initialize", "session/resume", "session/prompt")
	wire := acpTrace(t, f.work)
	if methods := acpFixtureMethods(wire); starts != 3 || !slices.Equal(methods, want) {
		t.Fatalf("ACP wire methods = %v, start rows=%d", methods, starts)
	}
	for _, event := range wire {
		switch event.Message.Method {
		case "session/new", "session/resume":
			p := acpRecord[struct {
				SessionID string
				MCP       json.RawMessage `json:"mcpServers"`
				Rules     json.RawMessage `json:"systemPrompt"`
			}](t, event.Message.Params)
			if string(p.MCP) != "[]" || p.Rules != nil ||
				(event.Message.Method == "session/new" && p.SessionID != "") ||
				(event.Message.Method == "session/resume" && p.SessionID != fixtureRef) {
				t.Fatalf("unexpected ACP binding parameters: %s", event.Message.Params)
			}
		}
	}

	scenario["Bind"] = "unknown"
	writeACPJSON(t, scenarioPath, scenario)
	acpIPCError(t, callACPIPC(t, peer, "unknown", "start_turn", again), "unknown", "unknown_session")
	if len(acpJournal(t, f.log, first.TreeID)) != len(rows) ||
		!slices.Equal(acpFixtureMethods(acpTrace(t, f.work)), append(want, "initialize", "session/resume")) {
		t.Fatal("an unknown reference reached the prompt or added a start row")
	}

	delete(scenario, "Bind")
	writeACPJSON(t, scenarioPath, scenario)
	global := filepath.Join(f.config, "AGENTS.md")
	writeACPFile(t, global, "These global system rules require verified delivery.")
	for _, tc := range []struct {
		id     string
		params localipc.StartTurnParams
	}{{"nonempty", f.params(nil)}, {"resume-with-rules", again}} {
		run := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, tc.id, "start_turn", tc.params), tc.id)
		f.finish(t, peer, run, "completed")
		requireACPRule(t, peer, run, driver.RulesApplied)
		if (run.TreeID == first.TreeID) != (tc.params.SessionID != nil) {
			t.Fatalf("unexpected rule delivery tree: %+v", run)
		}
	}
	before = acpTrace(t, f.work)
	roots, err := cold.ListRoots(t.Context(), localipc.ListRootsParams{Workspace: f.work})
	if err != nil || roots.Partial || len(roots.Roots) != 2 {
		t.Fatalf("roots with nonempty rules: %+v, %v", roots, err)
	}
	if err := cold.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	latest := f.start(t)
	peer, _ = acpPeer(t, latest, acpIPCCaps)
	next := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "resume-after-rules", "start_turn", again), "resume-after-rules")
	f.finish(t, peer, next, "completed")
	requireACPRule(t, peer, next, driver.RulesEmpty)
	want = append(acpFixtureMethods(before), "initialize", "session/resume", "session/prompt")
	if got := acpFixtureMethods(acpTrace(t, f.work)); next.TreeID != first.TreeID || !slices.Equal(got, want) {
		t.Fatalf("empty-rule session did not resume after inline rules: %+v, %v", next, got)
	}
}

func testKimiLocalRegionBinding(t *testing.T, base, program string) {
	const mainland = `[providers."managed:kimi-code"]
type = "kimi"
base_url = "https://api.kimi.com/coding/v1"
api_key = ""
[providers."managed:kimi-code".oauth]
storage = "file"
key = "oauth/kimi-code"
`
	const global = `[providers."managed:kimi-code"]
type = "kimi"
base_url = "https://api.kimi.ai/coding/v1"
[providers."managed:kimi-code".oauth]
storage = "file"
key = "oauth/kimi-code-env-0e4f99c69cc27850"
oauth_host = "https://auth.kimi.ai"
`
	home := filepath.Join(base, "kimi-home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIMI_CODE_HOME", home)
	policy := filepath.Join(home, "config.toml")
	writeACPFile(t, filepath.Join(home, "region"), "global")
	local := func() productionACP {
		f := newProductionACP(t, base, program, "30s", false)
		writeACPJSON(t, filepath.Join(f.config, providerconfig.Filename), acpObject{
			"model": "kimi/" + fixtureModel, "provider": acpObject{
				"kimi":     acpObject{"driver": "acp", "acp_profile": "kimi-code", "executable": program, "auth_mode": "local"},
				"isolated": acpObject{"driver": "acp", "acp_profile": "kimi-code", "executable": program},
			},
		})
		return f
	}
	f := local()
	writeACPJSON(t, filepath.Join(f.work, "scenario.json"), fixtureScenario("script", "yolo"))
	hot := f.start(t)
	peer, _ := acpPeer(t, hot, acpIPCCaps)
	unconfigured := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "missing", "start_turn", f.params(nil)), "missing")
	f.finish(t, peer, unconfigured, "completed")
	writeACPFile(t, policy, mainland)
	first := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "first", "start_turn", f.params(nil)), "first")
	f.finish(t, peer, first, "completed")
	rows := acpJournal(t, f.log, first.TreeID)
	scope := func(rows []session.TreeEvent) string {
		return acpRecord[struct {
			Scope string `json:"official_scope"`
		}](t, rows[0].Payload).Scope
	}
	cn := scope(rows)
	legacy := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{"kimi-code", "2.9.1", "local", home}, "\x00"))))
	if len(cn) != 64 || cn == legacy || cn == scope(acpJournal(t, f.log, unconfigured.TreeID)) {
		t.Fatal("mainland login did not bind a new scope")
	}
	writeACPFile(t, policy, strings.Replace(mainland, `[providers."managed:kimi-code"]`, `[[providers."managed:kimi-code"]]`, 1))
	array := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "array", "start_turn", f.params(nil)), "array")
	f.finish(t, peer, array, "completed")
	if scope(acpJournal(t, f.log, array.TreeID)) != cn {
		t.Fatal("equivalent provider changed the region")
	}
	again := f.params(&first.TreeID)
	before := len(acpTrace(t, f.work))
	writeACPFile(t, policy, global)
	acpIPCError(t, callACPIPC(t, peer, "cross-region", "start_turn", again), "cross-region", "session_connection_changed")
	for name, invalid := range map[string]string{
		"unknown": strings.Replace(mainland, "api.kimi.com", "example.invalid", 1),

		"no-oauth":     strings.Split(mainland, "storage")[0],
		"mixed-key":    strings.Replace(global, "oauth/kimi-code-env-0e4f99c69cc27850", "oauth/kimi-code", 1),
		"mixed-host":   mainland + "oauth_host = \"https://auth.kimi.ai\"\n",
		"missing-host": strings.Split(global, "oauth_host")[0],
	} {
		writeACPFile(t, policy, invalid)
		acpIPCError(t, callACPIPC(t, peer, name, "start_turn", again), name, "config_error")
	}
	for name, config := range map[string]string{"no-provider": "[providers]\n", "additional-service": global + `[services.moonshot_fetch]
base_url = "https://api.kimi.com/coding/v1/fetch"
[services.moonshot_fetch.oauth]
storage = "file"
key = "oauth/kimi-code"`} {
		writeACPFile(t, policy, config)
		acpIPCError(t, callACPIPC(t, peer, name, "start_turn", again), name, "session_connection_changed")
	}
	if len(acpTrace(t, f.work)) != before || len(acpJournal(t, f.log, first.TreeID)) != len(rows) {
		t.Fatal("rejected login change started an Agent or committed a new turn")
	}
	writeACPFile(t, policy, global)
	other := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "global", "start_turn", f.params(nil)), "global")
	f.finish(t, peer, other, "completed")
	if got := scope(acpJournal(t, f.log, other.TreeID)); len(got) != 64 || got == cn || got == legacy {
		t.Fatal("global login did not bind a distinct scope")
	}
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}

	before = len(acpTrace(t, f.work))
	t.Run("drift before launch", func(t *testing.T) {
		agentenv.SwitchKimiPolicyOnPrepare(t, policy, global)
		peer, _ := acpPeer(t, f.start(t), acpIPCCaps)
		for id, params := range map[string]localipc.StartTurnParams{"drift-open": f.params(nil), "drift-resume": again} {
			writeACPFile(t, policy, mainland)
			acpIPCError(t, callACPIPC(t, peer, id, "start_turn", params), id, "binding_mismatch")
		}
		if len(acpTrace(t, f.work)) != before || len(acpJournal(t, f.log, first.TreeID)) != len(rows) {
			t.Fatal("launch scope drift started an Agent or committed a new turn")
		}
	})

	// Replay the original turn with only its pre-region digest substituted.
	old := local()
	for _, row := range rows {
		if row.Type == "run.started" {
			row.Payload = bytes.Replace(row.Payload, []byte(cn), []byte(legacy), 1)
		}
		copyACPEvent(t, old.log, first.TreeID, row)
	}
	writeACPFile(t, policy, "")
	history := old.start(t)
	peer, _ = acpPeer(t, history, acpIPCCaps)
	requireACPRule(t, peer, first, driver.RulesEmpty)
	writeACPFile(t, policy, mainland)
	acpIPCError(t, callACPIPC(t, peer, "old", "start_turn", again), "old", "session_connection_changed")
	if len(acpTrace(t, f.work)) != before || len(acpJournal(t, old.log, first.TreeID)) != len(rows) {
		t.Fatal("legacy scope permitted a launch or changed history")
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}

	cold := f.start(t)
	peer, _ = acpPeer(t, cold, acpIPCCaps)
	writeACPFile(t, policy, strings.Replace(mainland, "/v1", "/v1/", 1)+"oauth_host = \"\"\n")
	next := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "same-region", "start_turn", again), "same-region")
	f.finish(t, peer, next, "completed")
	if next.TreeID != first.TreeID || !slices.Equal(acpFixtureMethods(acpTrace(t, f.work)[before:]), []string{"initialize", "session/resume", "session/prompt"}) {
		t.Fatal("same region did not resume the committed session after restart")
	}
	writeACPFile(t, policy, "")
	params := f.params(nil)
	params.Model = new("isolated/" + fixtureModel)
	isolated := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "isolated", "start_turn", params), "isolated")
	f.finish(t, peer, isolated, "completed")
	if scope(acpJournal(t, f.log, isolated.TreeID)) != "" {
		t.Fatal("isolated login acquired a local scope")
	}
}

func testACPPrepareWithMCPSettings(t *testing.T, base, program string) {
	f := newProductionACP(t, base, program, "30s", false)
	snapshot, err := providerconfig.LoadSnapshot(f.config)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := snapshot.OfficialInstance("acp", "kimi")
	if err != nil {
		t.Fatal(err)
	}
	launch, err := agentenv.Prepare(instance, f.config, f.work, false)
	if err != nil {
		t.Fatal(err)
	}
	writeACPJSON(t, filepath.Join(f.work, "scenario.json"), fixtureScenario("script", "yolo"))
	c := f.start(t)
	peer, _ := acpPeer(t, c, acpIPCCaps)
	for _, tc := range []struct{ name, path string }{
		{"instance-mcp", filepath.Join(launch.AuthDir, "mcp.json")},
		{"workspace-mcp", filepath.Join(f.work, ".mcp.json")},
	} {
		writeACPFile(t, tc.path, fixtureSecret)
		run := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, tc.name, "start_turn", f.params(nil)), tc.name)
		f.finish(t, peer, run, "completed")
		for _, row := range acpJournal(t, f.log, run.TreeID) {
			if bytes.Contains(row.Payload, []byte(fixtureSecret)) {
				t.Fatal("MCP settings leaked into the journal")
			}
		}
		if data, err := os.ReadFile(tc.path); err != nil || string(data) != fixtureSecret {
			t.Fatalf("preflight changed %s: %v", tc.name, err)
		}
		if err := os.Remove(tc.path); err != nil {
			t.Fatal(err)
		}
	}
	if len(acpFixtureMethods(acpTrace(t, f.work))) != 6 {
		t.Fatal("expected two complete ACP sessions")
	}
}

func testACPBackendInterruption(t *testing.T, base, program string) {
	f := newProductionACP(t, base, program, "30s", true)
	scenario := fixtureScenario("permissions", "default")
	scenario["PermissionSteps"] = []acpObject{requestFixtureApproval(), {"Gate": "interrupt", "Action": "cancelled"}}
	writeACPJSON(t, filepath.Join(f.work, "scenario.json"), scenario)
	c := f.start(t)
	peer, _ := acpPeer(t, c, acpIPCCaps)
	run := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "start", "start_turn", f.params(nil)), "start")
	pending := f.pending(t, run)
	writeACPFile(t, filepath.Join(f.work, "permission-gate-interrupt"), "independent backend cancellation")
	finish := f.finish(t, peer, run, "cancelled")
	if !finish.Interrupted || finish.Error != "turn_failed" {
		t.Fatalf("missing backend interruption evidence: %+v", finish)
	}
	acpIPCError(t, callACPIPC(t, peer, "ended", localipc.GetInteraction, pending), "ended", "interaction_not_pending")
	rows := acpJournal(t, f.log, run.TreeID)
	if !slices.ContainsFunc(rows, func(row session.TreeEvent) bool {
		return row.Type == "task.cancel_requested" && acpRecord[struct{ Reason string }](t, row.Payload).Reason == "backend_interrupted"
	}) || len(acpPermissionReplies(acpTrace(t, f.work))) != 0 {
		t.Fatal("backend interruption failed to retire the pending interaction")
	}
}

func testACPOldPending(t *testing.T, base, program string) {
	f := newProductionACP(t, base, program, "30s", true)
	scenario := fixtureScenario("permissions", "default")
	scenario["PermissionSteps"] = []acpObject{requestFixtureApproval(), {"Read": 2, "Action": "cancelled"}}
	writeACPJSON(t, filepath.Join(f.work, "scenario.json"), scenario)
	hot := f.start(t)
	peer, _ := acpPeer(t, hot, acpIPCCaps)
	run := acpResult[localipc.StartTurnResult](t, callACPIPC(t, peer, "start", "start_turn", f.params(nil)), "start")
	pending := f.pending(t, run)
	rows := acpJournal(t, f.log, run.TreeID)
	old := newProductionACP(t, base, program, "30s", true)
	for _, row := range rows {
		copyACPEvent(t, old.log, run.TreeID, row)
	}
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}

	before := acpTrace(t, f.work)
	cold := old.start(t)
	peer, conn := acpPeer(t, cold, acpIPCCaps)
	requireACPRule(t, peer, run, driver.RulesEmpty)
	if _, err := peer.Subscribe("old-tree", run.TreeID, 0); err != nil {
		t.Fatal(err)
	}
	boundary := acpResult[localipc.SubscribeResult](t, readACPIPC(t, peer), "old-tree")
	frame := readACPIPC(t, peer)
	view, ok := frame.(localipc.Snapshot)
	if boundary.Mode != "snapshot" || !ok || len(view.View.Pending) != 1 || view.View.Pending[0].ID != pending.ID ||
		view.View.TreeState[0].State != "waiting" {
		t.Fatalf("cold snapshot lost the old pending request: %+v %+v", boundary, frame)
	}
	p := localipc.ApprovalParams{TreeID: run.TreeID, TaskID: run.TreeID, ApprovalID: pending.ID, Decision: "allow"}
	if err := localipc.WriteFrame(conn, localipc.Request{InstanceID: hot.InstanceID(), RequestID: "stale", Method: "answer_approval", Params: p}); err != nil {
		t.Fatal(err)
	}
	acpIPCError(t, readACPIPC(t, peer), "stale", "instance_changed")
	acpIPCError(t, callACPIPC(t, peer, "old-detail", localipc.GetInteraction, pending), "old-detail", "run_unresolved")
	acpIPCError(t, callACPIPC(t, peer, "old-answer", "answer_approval", p), "old-answer", "run_unresolved")
	if len(acpJournal(t, old.log, run.TreeID)) != len(rows) || len(acpTrace(t, f.work)) != len(before) {
		t.Fatal("cold query or answer started a backend or consumed a stale item")
	}
}

func TestACPCoreProduction(t *testing.T) {
	base, program := agentenv.BuildACPProductionFixture(t)
	t.Run("IPC takeover and slot reacquisition", func(t *testing.T) { testACPApprovalIPC(t, base, program, false) })
	t.Run("IPC answered while queued reaches absolute timeout", func(t *testing.T) { testACPApprovalIPC(t, base, program, true) })
	t.Run("hot and cold rule provenance and opaque reference", func(t *testing.T) { testACPRuleOrigins(t, base, program) })
	t.Run("Kimi local region binding", func(t *testing.T) { testKimiLocalRegionBinding(t, base, program) })
	t.Run("agentenv allows MCP settings", func(t *testing.T) { testACPPrepareWithMCPSettings(t, base, program) })
	t.Run("independent backend interruption", func(t *testing.T) { testACPBackendInterruption(t, base, program) })
	t.Run("old generation pending item cannot be consumed", func(t *testing.T) { testACPOldPending(t, base, program) })
}
