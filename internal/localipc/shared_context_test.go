package localipc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type sharedTestHost struct {
	taskHistoryTestHost
	readPage func(ReadSharedContextParams) (ReadSharedContextResult, error)
}

var sharedTestCaps = []string{GroupCore}

func (h *sharedTestHost) ReadSharedContext(_ context.Context, p ReadSharedContextParams) (ReadSharedContextResult, error) {
	h.calls.Add(1)
	return h.readPage(p)
}

func (h *sharedTestHost) UpdateSharedContext(context.Context, UpdateSharedContextParams) error {
	h.calls.Add(1)
	return nil
}

func sharedTestPreview() PrepareHandoffResult {
	return PrepareHandoffResult{Body: "abc", HandoffMetadata: HandoffMetadata{
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))), ConfirmationSHA256: strings.Repeat("a", 64), Bytes: 3,
		BaseSeq: 5, Source: HandoffBinding{Seq: 1, Selection: HandoffSelection{RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: testPermissionRules}},
		Target: HandoffSelection{Driver: "codex", Model: "desk/model", RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: testPermissionRules}},
		Plan: &HandoffPlan{Action: "replace", Reason: "resume_point_missing", Sent: []string{}, Skipped: []string{"3:4:1"},
			Import: &HandoffImportPlan{Refs: []string{"2:2:1"}, Mode: "model", Model: "desk/compact"}}}
}

func (h *sharedTestHost) PrepareHandoff(PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.calls.Add(1)
	return sharedTestPreview(), nil
}

func (h *sharedTestHost) GetTurnHandoff(RunParams) (TurnHandoffResult, error) {
	h.calls.Add(1)
	v := sharedTestPreview()
	return TurnHandoffResult{Handoff: &TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, Effective: v.Source,
		State: HandoffUnconfirmed, Reason: "handoff_context_overflow", Import: &HandoffImport{Mode: "model", Model: v.Plan.Import.Model}}}, nil
}

func TestSharedContextDeliveredHistoryReason(t *testing.T) {
	const reason = "handoff_history_unverified"
	v := sharedTestPreview()
	v.Plan.Reason = reason
	v.Source.Selection = v.Target
	v.Source.Selection.BackendRef = "old"
	check := func(value any, valid bool) {
		t.Helper()
		if _, err := EncodeFrame(Result{RequestID: "check", Value: value}); (err == nil) != valid {
			t.Fatalf("valid=%t: %v", valid, err)
		}
	}
	check(v, true)
	v.Target.BackendRef = "old"
	check(v, false)
	v.Source.Selection.Driver = "native"
	r := TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: HandoffApplied,
		Effective: HandoffBinding{Seq: 7, Selection: v.Target}, Reason: reason}
	check(TurnHandoffResult{&r}, true)
	r.Target.Driver, r.Effective.Selection.Driver = "native", "native"
	check(TurnHandoffResult{&r}, false)
	r.Target.Driver, r.State, r.Effective = "codex", HandoffUnconfirmed, r.Source
	check(TurnHandoffResult{&r}, false)
}

func TestSharedContextNegotiationAndReceipt(t *testing.T) {
	h := &sharedTestHost{}
	s := testServer(t, h, sharedTestCaps...)
	seedAt(t, s, 5)
	ctx := &HandoffContext{InputBytes: 1, InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("q")))}
	p := PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "codex", Model: "desk/model", Context: ctx}
	q := ReadSharedContextParams{Workspace: p.Workspace, TreeID: testTree, HeadSeq: 5}
	u := UpdateSharedContextParams{Workspace: p.Workspace, TreeID: testTree, BaseHeadSeq: 5, Ref: "2:2:1", Op: "pin"}
	start := StartTurnParams{Workspace: p.Workspace, Input: "q", SessionID: &p.TreeID, Driver: &p.Driver, Model: &p.Model,
		Handoff: &HandoffConfirmation{Confirmed: true, BaseSeq: 5, ConfirmationSHA256: strings.Repeat("a", 64), Body: "abc", Context: ctx, Action: "replace", ConfirmNew: true}}
	for _, missing := range sharedTestCaps {
		caps := slices.DeleteFunc(slices.Clone(sharedTestCaps), func(cap string) bool { return cap == missing })
		peer, _ := startPeer(t, s, nil)
		wire := &byteCountingConn{Conn: peer}
		client, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: caps})
		if err != nil || client.Negotiated().Supports(GroupCore) || slices.Contains(client.Negotiated().Capabilities, GroupCore) {
			t.Fatal("incomplete grant", missing, err)
		}
		baseline := wire.written
		for method, arg := range map[string]any{ReadSharedContext: q, UpdateSharedContext: u, PrepareHandoff: p, methodStartTurn: start} {
			if err := client.Send(method, method, arg); err != (Error{RequestID: method, Code: "unsupported_command"}) || wire.written != baseline {
				t.Fatal("client gate", missing, method, err)
			}
			writePeer(t, peer, mustEncode(t, Request{InstanceID: testInstance, RequestID: method, Method: method, Params: arg}))
			mustError(t, readPeer(t, peer), method, "unsupported_command")
		}
		_ = client.Close()
	}
	if len(s.writes) != 0 || h.calls.Load() != 0 {
		t.Fatal("unnegotiated request dispatched")
	}
	peer, _ := startPeer(t, s, nil)
	c, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: sharedTestCaps})
	if err != nil {
		t.Fatal(err)
	}
	sendClient(t, c, "prepare", PrepareHandoff, p)
	if got := mustClientRead(t, c).(Result).Value.(PrepareHandoffResult); got.Plan.Reason != "resume_point_missing" {
		t.Fatal(got)
	}
	for range 2 {
		sendClient(t, c, "update", UpdateSharedContext, u)
		if got := mustClientRead(t, c).(Result).Value; got != (Empty{}) {
			t.Fatal(got)
		}
	}
	u.Op = "withdraw"
	sendClient(t, c, "update", UpdateSharedContext, u)
	mustError(t, mustClientRead(t, c), "update", "request_id_conflict")
	if h.calls.Load() != 2 {
		t.Fatal("duplicate update executed")
	}
	sendClient(t, c, "check", GetTurnHandoff, RunParams{TreeID: testTree, RunID: testInstance})
	if got := mustClientRead(t, c).(Result).Value.(TurnHandoffResult); got.Handoff.Reason != "handoff_context_overflow" || got.Handoff.Import == nil {
		t.Fatal(got)
	}
	peer, _ = startPeer(t, s, nil)
	c, err = NewClient(peer, Hello{Major: ProtocolMajor, Capabilities: []string{GroupProfiles}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send("restricted", GetTurnHandoff, RunParams{TreeID: testTree, RunID: testInstance}); err != (Error{RequestID: "restricted", Code: "unsupported_command"}) {
		t.Fatal(err)
	}
}

func TestSharedContextStrictWire(t *testing.T) {
	q := ReadSharedContextParams{Workspace: "work", TreeID: testTree, HeadSeq: 4, Target: &SharedContextTarget{Driver: "codex", Model: "desk/model", Action: "resume", Mode: "agent"}}
	u := UpdateSharedContextParams{Workspace: "work", TreeID: testTree, BaseHeadSeq: 4, Ref: "1:3:1", Op: "correct", Text: strings.Repeat("a", 4096)}
	item := SharedContextItem{Ref: "1:3:1", Kind: "reply", RunID: testInstance, TaskID: testTree, AdmissionSeq: 1, State: "eligible", Excerpt: "ok"}
	v := ReadSharedContextResult{SharedContextPage{HeadSeq: 4, Items: []SharedContextItem{item}}}
	request := func(method string, p any) Request {
		return Request{InstanceID: testInstance, RequestID: "req", Method: method, Params: p}
	}
	raw := func(f Frame) string { return string(mustEncode(t, f)[4:]) }
	read := raw(request(ReadSharedContext, q))
	update := raw(request(UpdateSharedContext, u))
	page := raw(Result{RequestID: "req", Value: v})
	preview := raw(Result{RequestID: "req", Value: sharedTestPreview()})
	reject := func(frame, old, repl string) {
		t.Helper()
		if !strings.Contains(frame, old) {
			t.Fatal("fixture missing", old)
		}
		if _, err := decodeFrame([]byte(strings.Replace(frame, old, repl, 1))); err == nil {
			t.Errorf("accepted %s", repl)
		}
	}
	reject(read, `"head_seq":"4",`, "")
	for _, head := range []string{`"0"`, `"04"`, `4`, `null`} {
		reject(read, `"4"`, head)
	}
	reject(read, `,"mode":"agent"`, "")
	for _, mode := range []string{`""`, `"Agent"`, `"other"`, `null`, `1`} {
		reject(read, `"agent"`, mode)
	}
	for _, field := range []string{`"backend_ref":"x"`, `"point":{}`, `"action":"replace"`, `"mode":"plan"`, `"effective_mode":"plan"`, `"effective_permission":15`} {
		reject(read, `"target":{`, `"target":{`+field+",")
	}
	q.Target.Mode = "plan"
	raw(request(ReadSharedContext, q))
	q.Target.Mode = ""
	if _, err := EncodeFrame(request(ReadSharedContext, q)); err == nil {
		t.Fatal("encoded a target without a valid mode")
	}
	q.Target = nil
	raw(request(ReadSharedContext, q))
	for _, bad := range []string{"0:1:1", "1:3:0", "1:3:+1", "1:3:01", "1:3:1:2", "1:3", "1:5:1", "4:2:1", "1:3:9223372036854775808"} {
		reject(update, "1:3:1", bad)
		reject(page, "1:3:1", bad)
	}
	reject(update, `"correct"`, `"restore"`)
	reject(update, `"text":"`, `"text":"x`)
	reject(update, `"text":"`, `"text":"\ud800`)
	reject(page, `"excerpt":"ok"`, `"excerpt":"ok","input_ref":{}`)
	reject(page, `"eligible"`, `"withdrawn"`)
	reject(page, `"eligible"`, `"excluded"`)
	reject(preview, `"resume_point_missing"`, `"private_error"`)
	reject(preview, `"replace"`, `"open"`)
	reject(preview, "3:4:1", "2:2:1")
	reject(preview, `"omitted_count":0`, `"omitted_count":-1`)
	v.SharedContext.Items = append(v.SharedContext.Items, item)
	if _, err := EncodeFrame(Result{RequestID: "x", Value: v}); err == nil {
		t.Fatal("duplicate ref")
	}
	q.Keyword = strings.Repeat("x", MaxPayloadBytes)
	if _, err := EncodeFrame(request(ReadSharedContext, q)); !errors.Is(err, ErrFrameSize) {
		t.Fatal("ordinary budget expanded", err)
	}
	for _, payload := range []string{`{"shared":{"input":"private"}}`, `{"handoff":{"delivery":{"sent":[]}}}`, `{"metadata":{"tools_sha256":"private"}}`, `{"handoff":{"import":{"mode":"local"}}}`} {
		e := eventAt(2)
		e.Type, e.Payload = "driver.event", json.RawMessage(payload)
		if _, err := EncodeFrame(Event{SubscriptionID: "s", Event: e}); err == nil {
			t.Fatal("unexpected shared metadata in subscription", payload)
		}
	}
	for _, name := range []string{"backend.progress", "context.changed", "context.recall", "context.received", "handoff.compacted"} {
		e := eventAt(2)
		e.Type, e.Payload = name, json.RawMessage("{}")
		raw(Event{SubscriptionID: "s", Event: e})
		e.Payload = json.RawMessage(`{"private":1}`)
		if _, err := EncodeFrame(Event{SubscriptionID: "s", Event: e}); err == nil {
			t.Fatal("exposed private event", name)
		}
	}
}

func TestSharedContextExclusionsAreOnlyRestoreMarkers(t *testing.T) {
	q := ReadSharedContextParams{Workspace: "work", TreeID: testTree, HeadSeq: 4, RunID: testInstance}
	v := ReadSharedContextResult{SharedContextPage{HeadSeq: 4, Items: []SharedContextItem{{
		Ref: "1:3:1", Kind: "tool", RunID: testInstance, TaskID: testTree, AdmissionSeq: 1, State: "excluded",
	}}}}
	frame := Result{RequestID: "req", Value: v}
	raw := string(mustEncode(t, frame)[4:])
	if !v.Matches(q) {
		t.Fatal("cannot restore by source")
	}
	for _, field := range []string{"pinned", "confirmed"} {
		if _, err := decodeFrame([]byte(strings.Replace(raw, field+`":false`, field+`":true`, 1))); err == nil {
			t.Error("accepted private flag on excluded item", field)
		}
	}
	v.SharedContext.Items[0].State = "known"
	if v.Matches(q) {
		t.Fatal("claimed receipt without a target")
	}
	for _, action := range []string{"open", "resume", "replace"} {
		q.Target = &SharedContextTarget{Driver: "codex", Model: "desk/model", Action: action, Mode: "agent"}
		if v.Matches(q) != (action == "resume") {
			t.Fatalf("incorrect receipt eligibility for %s", action)
		}
	}
	q.Target = nil
	v.SharedContext.Items[0].State = "excluded"
	for _, field := range []string{`"path":"a.go"`, `"excerpt":"secret"`, `"excerpt":""`, `"path":null`} {
		if _, err := decodeFrame([]byte(strings.Replace(raw, `"excluded"`, `"excluded",`+field, 1))); err == nil {
			t.Error("accepted excluded data", field)
		}
	}
	q.Keyword = "secret"
	if v.Matches(q) {
		t.Fatal("keyword exposed an excluded source")
	}
	q.Path, q.Keyword = "a.go", ""
	if v.Matches(q) {
		t.Fatal("path exposed an excluded source")
	}
	v.SharedContext.Items[0].Path = q.Path
	if _, err := EncodeFrame(frame); err == nil || v.Matches(q) {
		t.Fatal("server allowed an excluded path")
	}
}

func TestSharedContextMismatchedReplies(t *testing.T) {
	hello := Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: sharedTestCaps}
	ack := HelloAck{Mode: ModePersistent, Major: ProtocolMajor, Minor: ProtocolMinor, InstanceID: testInstance, Capabilities: sharedTestCaps}
	peer, client, err := handshakeWithTestPeer(t, hello, mustEncode(t, ack))
	if err != nil {
		t.Fatal(err)
	}
	item := SharedContextItem{Ref: "2:2:1", Kind: "tool", RunID: testInstance, TaskID: testTree, AdmissionSeq: 1, State: "excluded"}
	page := ReadSharedContextResult{SharedContextPage{HeadSeq: 3, Items: []SharedContextItem{item}}}
	for _, tc := range []struct {
		method, code string
		params       any
	}{
		{ReadSharedContext, "protocol_error", ReadSharedContextParams{TreeID: testTree, Workspace: "work", HeadSeq: 3, Keyword: "hidden"}},
		{UpdateSharedContext, "run_unresolved", UpdateSharedContextParams{TreeID: testTree, Workspace: "work", BaseHeadSeq: 3, Op: "restore", Ref: item.Ref}},
	} {
		sent := make(chan error, 1)
		go func() { sent <- client.Send(tc.method, tc.method, tc.params) }()
		readPeer(t, peer)
		if err := awaitValue(t, sent); err != nil {
			t.Fatal(err)
		}
		result := make(chan Frame, 1)
		go func() {
			reply, _ := client.Read()
			result <- reply
		}()
		writePeer(t, peer, mustEncode(t, Result{RequestID: tc.method, Value: page}))
		mustError(t, awaitValue(t, result), tc.method, tc.code)
	}
}

func TestSharedHandoffConfirmationAndBudget(t *testing.T) {
	ctx := &HandoffContext{InputBytes: 1, InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("q"))), Include: []string{"2:3:1"}}
	h := &HandoffConfirmation{Confirmed: true, BaseSeq: 5, ConfirmationSHA256: strings.Repeat("a", 64), Body: "abc", Context: ctx, Action: "replace", ConfirmNew: true}
	p := StartTurnParams{Workspace: "work", SessionID: new(testTree), Input: "q", Handoff: h, Driver: new("codex"), Model: new("desk/model")}
	frame := Request{InstanceID: testInstance, RequestID: "start", Method: methodStartTurn, Params: p}
	raw := string(mustEncode(t, frame)[4:])
	for _, change := range [][2]string{
		{`"confirm_new":true,`, ""}, {`"confirm_new":true`, `"confirm_new":false`}, {`"replace"`, `"resume"`},
		{`"input_bytes":1`, `"input_bytes":0`}, {`"include":`, `"exclude":["2:3:1"],"include":`},
		{`"model":"desk/model"`, `"model":"desk/\ud800"`}, {`"input":"q"`, `"input":"\ud800"`}, {`"handoff":{`, `"handoff":{"import":{"mode":"local"},`},
	} {
		if !strings.Contains(raw, change[0]) {
			t.Fatal("fixture missing", change[0])
		}
		if _, err := decodeFrame([]byte(strings.Replace(raw, change[0], change[1], 1))); err == nil {
			t.Error(change)
		}
	}
	for i := 2; i <= MaxSharedContextRefs; i++ {
		ctx.Include = append(ctx.Include, fmt.Sprintf("2:3:%d", i))
	}
	mustEncode(t, frame)
	ctx.Exclude = []string{"3:3:1"}
	if _, err := EncodeFrame(frame); err == nil {
		t.Fatal("2049 refs")
	}
	ctx.Exclude = nil
	p.Workspace = strings.Repeat("x", MaxPayloadBytes-len(raw))
	frame.Params = p
	if _, err := EncodeFrame(frame); !errors.Is(err, ErrFrameSize) {
		t.Fatal("refs claimed body budget", err)
	}
}

func TestSharedContextTargetUsesNegotiatedMediaOutput(t *testing.T) {
	grants := make(chan bool, 1)
	h := &sharedTestHost{readPage: func(p ReadSharedContextParams) (ReadSharedContextResult, error) {
		grants <- p.MediaOutput
		return ReadSharedContextResult{SharedContextPage{HeadSeq: p.HeadSeq, Items: []SharedContextItem{}}}, nil
	}}
	caps := append(slices.Clone(sharedTestCaps), GroupMedia)
	s := testServer(t, h, caps...)
	seedAt(t, s, 3)
	for _, allowed := range [][]string{sharedTestCaps, caps} {
		c, _ := inspectionClient(t, s, allowed...)
		output := c.Negotiated().Supports(GroupMedia)
		sendClient(t, c, "target", ReadSharedContext, ReadSharedContextParams{
			Workspace: "work", TreeID: testTree, HeadSeq: 3, MediaOutput: !output,
			Target: &SharedContextTarget{Driver: "codex", Model: "desk/model", Action: "resume", Mode: "agent"},
		})
		if _, ok := mustClientRead(t, c).(Result); !ok || <-grants != output {
			t.Fatalf("target admission did not use negotiated media output %t", output)
		}
		_ = c.Close()
	}
}

func TestSharedContextReadDoesNotCrossWithdrawal(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h := &sharedTestHost{readPage: func(p ReadSharedContextParams) (ReadSharedContextResult, error) {
		close(entered)
		<-release
		return ReadSharedContextResult{SharedContextPage{HeadSeq: p.HeadSeq, Items: []SharedContextItem{}}}, nil
	}}
	s := testServer(t, h, sharedTestCaps...)
	seedAt(t, s, 3)
	peer, _ := startPeer(t, s, nil)
	c, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: sharedTestCaps})
	if err != nil {
		t.Fatal(err)
	}
	sendClient(t, c, "old", ReadSharedContext, ReadSharedContextParams{TreeID: testTree, Workspace: "work", HeadSeq: 3})
	awaitValue(t, entered)
	e := eventAt(4)
	e.Type, e.Payload = "context.changed", json.RawMessage("{}")
	if err := s.Publish(testTree, e, viewAt(4)); err != nil {
		t.Fatal(err)
	}
	close(release)
	mustError(t, mustClientRead(t, c), "old", "head_conflict")
}
