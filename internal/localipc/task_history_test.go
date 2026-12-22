package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type taskHistoryTestHost struct {
	rulesTestHost
	logsHost
	root func(RootHistoryParams) (RootHistoryResult, error)
	task func(context.Context, TaskHistoryParams) (TaskHistoryResult, error)
	read func(context.Context, HistoryInputReadParams) (HistoryInputReadResult, error)
}

func (h *taskHistoryTestHost) RootHistory(_ context.Context, p RootHistoryParams) (RootHistoryResult, error) {
	h.calls.Add(1)
	return h.root(p)
}

func (h *taskHistoryTestHost) TaskHistory(ctx context.Context, p TaskHistoryParams) (TaskHistoryResult, error) {
	h.calls.Add(1)
	return h.task(ctx, p)
}

func (h *taskHistoryTestHost) HistoryInputRead(ctx context.Context, p HistoryInputReadParams) (HistoryInputReadResult, error) {
	h.calls.Add(1)
	return h.read(ctx, p)
}

func TestTaskHistoryNegotiationAndOptionGates(t *testing.T) {
	if s, err := NewServer(testInstance, ModePersistent, []string{GroupCore}, struct{ Host }{}, ipcTestStore(t)); s != nil || err == nil {
		t.Fatal("advertised task_history without its queries")
	}
	all := []string{GroupCore, GroupDiagnostics}
	other := []string{GroupProfiles}
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
	}{
		{"server only", 0, all, other, nil},
		{"client only", 0, other, []string{GroupCore}, nil},
		{"logs only", 0, all, []string{GroupDiagnostics}, []string{GroupDiagnostics}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &taskHistoryTestHost{}
			s := testServer(t, host, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: tc.offer})
			if err != nil || !slices.Equal(c.Negotiated().Capabilities, tc.want) {
				t.Fatalf("negotiation failed: %v", err)
			}
			before := wire.written
			for _, err := range []error{
				c.TaskHistory("a", TaskHistoryParams{Workspace: "\xff"}),
				c.HistoryInputRead("a", HistoryInputReadParams{Offset: -1}),
				c.Send("a", RootHistory, &RootHistoryParams{IncludeInput: true, Workspace: "\xff"}),
			} {
				if err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("weak peer: %v, wrote %d bytes", err, wire.written-before)
				}
			}
			for method, bad := range map[string][]string{
				TaskHistory:      {"", "null", `{"task_id":1,"task_id":2}`},
				HistoryInputRead: {"[]", `{"offset":-1}`},
				RootHistory:      {`{"head_seq":1,"include_input":true}`, `{"x":1,"x":2,"include_\u0069nput":true}`},
			} {
				for _, raw := range bad {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
			}
			mustPing(t, c)
			if host.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("gate failure called a host or registered a write")
			}
		})
	}
}

func TestHistoryStrictWireRequests(t *testing.T) {
	const base = `"workspace":"/工作区","tree_id":"` + testTree + `","head_seq":"5"`
	const task = base + `,"task_id":"` + otherTree + `"`
	const read = task + `,"run_id":"` + testInstance + `","admission_seq":"2"`
	host := &taskHistoryTestHost{}
	s := testServer(t, host, GroupCore)
	for method, requests := range map[string][]string{
		TaskHistory: {
			"", "null", "[]", `{` + base + `}`, `{` + task + `,"admission_seq":"0"}`, `{` + task + `,"admission_seq":"02"}`,
			`{` + task + `,"before_seq":null}`, `{` + task + `,"before_seq":"5","after_seq":"0"}`, `{` + task + `,"after_seq":0}`,
			`{` + task + `,"after_seq":"9223372036854775808"}`, `{` + task + `,"include_input":true}`,
			`{` + task + `,"model_fallback_notice":true}`,
			`{` + task + `,"include_planet_failure":null}`, `{` + task + `,"include_planet_failure":1}`, `{` + task + `,"allow_workflows":true}`,
			`{` + task + `,"head_seq":"7"}`, `{` + task + `,"run_id":"` + testInstance + `"}`,
			strings.Replace(`{`+task+`}`, otherTree, "bad", 1), strings.Replace(`{`+task+`}`, "/工作区", `\ud800`, 1),
		},
		HistoryInputRead: {`{` + task + `}`, `{` + read + `}`, `{` + read + `,"offset":"1"}`, `{` + read + `,"offset":0,"ref":{}}`},
		RootHistory: {`{` + base + `,"include_input":null}`, `{` + base + `,"include_input":1}`, `{` + base + `,"include_unknown":true}`,
			`{` + base + `,"model_fallback_notice":true}`,
			`{` + base + `,"include_input":true,"include_input":false}`},
	} {
		for _, raw := range requests {
			_, peer := inspectionClient(t, s, GroupCore)
			writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			data := logsRequestPayload(testInstance, method, raw)
			if _, err := decodeFrame(data); err == nil {
				t.Fatalf("accepted malformed %s request: %s", method, raw)
			}
			writePeer(t, peer, framedPayload(data))
			mustError(t, readPeer(t, peer), "", "protocol_error")
		}
	}
	if host.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("invalid history request reached host or added a write")
	}
	p := TaskHistoryParams{Workspace: "/工作区", TreeID: testTree, TaskID: otherTree, HeadSeq: 9223372036854775807,
		AdmissionSeq: new(int64(9007199254740993)), AfterSeq: new(int64(0))}
	for _, params := range outboundForms(p) {
		raw := mustEncode(t, Request{testInstance, "a", TaskHistory, params})
		if !bytes.Contains(raw, []byte(`"admission_seq":"9007199254740993","after_seq":"0"`)) ||
			!reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)).(Request).Params, p) {
			t.Fatal("task history lost a sequence or zero cursor")
		}
	}
	requireInvalidFrameUTF8(t, Request{testInstance, "a", TaskHistory, TaskHistoryParams{Workspace: "\xff"}})
	requireInvalidFrameUTF8(t, Request{testInstance, "a", HistoryInputRead, &HistoryInputReadParams{Workspace: "\xff"}})
}

func historyRootResult(input *HistoryInput) RootHistoryResult {
	return RootHistoryResult{RootHistoryPage{
		TreeID: testTree, HeadSeq: 1, NextBeforeSeq: 1, NextAfterSeq: 1,
		Records: []RootHistoryRecord{{Seq: 1, At: testAt, RunID: otherTree, Type: "run.started", Input: input}},
	}}
}

func TestModelFallbackHistoryWire(t *testing.T) {
	root := RootHistoryResult{RootHistoryPage{
		TreeID: testTree, HeadSeq: 2, NextBeforeSeq: 2, NextAfterSeq: 2, HasMore: true,
		Records: []RootHistoryRecord{{Seq: 2, At: testAt, RunID: otherTree, Type: "model_fallback", Text: "session"}},
	}}
	task := TaskHistoryResult{TaskHistoryPage{
		TreeID: testTree, TaskID: otherTree, HeadSeq: 2, NextBeforeSeq: 2, NextAfterSeq: 2, HasMore: true,
		Records: []TaskHistoryRecord{{Seq: 2, At: testAt, RunID: testInstance, AdmissionSeq: 1, Type: "model_fallback", Text: "local"}},
	}}
	for scope, result := range map[string]any{"session": root, "local": task} {
		frame := Result{"a", result}
		raw := mustEncode(t, frame)
		if !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), frame) {
			t.Fatal("model fallback did not round trip")
		}
		for _, replacement := range []string{"", `,"text":"private"`, `,"text":"local","tool":"read"`, `,"text":"session","model":"private"`} {
			bad := strings.Replace(string(raw[frameHeaderSize:]), `,"text":"`+scope+`"`, replacement, 1)
			if _, err := decodeFrame([]byte(bad)); err == nil {
				t.Fatalf("accepted invalid fallback fields %q", replacement)
			}
		}
	}
	// Local projection flags come from the negotiated group.
	host := &taskHistoryTestHost{
		root: func(p RootHistoryParams) (RootHistoryResult, error) {
			if !p.ModelFallbackNotice {
				t.Error("missing root fallback projection")
			}
			return root, nil
		},
		task: func(_ context.Context, p TaskHistoryParams) (TaskHistoryResult, error) {
			if !p.ModelFallbackNotice {
				t.Error("missing task fallback projection")
			}
			return task, nil
		},
	}
	s := testServer(t, host, GroupCore)
	seedAt(t, s, 2)
	c, _ := inspectionClient(t, s, GroupCore)
	sendClient(t, c, "a", RootHistory, RootHistoryParams{Workspace: "/work", TreeID: testTree, HeadSeq: 2})
	if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{"a", root}) {
		t.Fatal(got)
	}
	sendClient(t, c, "b", TaskHistory, TaskHistoryParams{Workspace: "/work", TreeID: testTree, TaskID: otherTree, HeadSeq: 2})
	if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{"b", task}) {
		t.Fatal(got)
	}
}

func TestPlanetFailureHistoryWire(t *testing.T) {
	p := TaskHistoryParams{Workspace: "/work", TreeID: testTree, TaskID: otherTree, HeadSeq: 4, IncludePlanetFailure: true}
	host := &taskHistoryTestHost{}
	c, peer := inspectionClient(t, testServer(t, host, GroupCore), GroupCore)
	if err := c.TaskHistory("a", p); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
		t.Fatal(err)
	}
	writePeer(t, peer, mustEncode(t, Request{testInstance, "a", TaskHistory, p}))
	mustError(t, readPeer(t, peer), "a", "unsupported_command")
	if host.calls.Load() != 0 {
		t.Fatal("ungranted request reached host")
	}
	page := TaskHistoryResult{TaskHistoryPage{
		TreeID: testTree, TaskID: otherTree, HeadSeq: 4, NextBeforeSeq: 1, NextAfterSeq: 4,
		Records: []TaskHistoryRecord{{Seq: 4, At: testAt, RunID: testInstance, AdmissionSeq: 1, Type: "task_end",
			State: "failed", Failure: providerapi.NewFailure("response_invalid"), PlanetFailure: &PlanetFailure{
				Version: 1, Reason: "output_truncated", CallSeq: 3, MaxOutputTokens: 9007199254740993,
				OutputTokens: new(int64), CheckToolEffects: true,
			}}},
	}}
	for _, grant := range []bool{false, true} {
		for _, request := range []bool{false, true} {
			p.AllowWorkflows, p.IncludePlanetFailure = grant, request
			if page.Matches(p) != (grant && request) {
				t.Fatal("incorrect history projection gate", grant, request)
			}
		}
	}
	frame := Result{"a", page}
	raw := mustEncode(t, frame)
	if !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), frame) {
		t.Fatal("lost a sequence or reported zero")
	}
	for _, change := range [][2]string{
		{`"version":1`, `"version":2`}, {`"check_tool_effects":true`, `"path":"private"`},
		{`"call_seq":"3"`, `"call_seq":"1"`}, {`"call_seq":"3"`, `"call_seq":"4"`},
		{`"output_tokens":"0"`, `"output_tokens":0`}, {`"output_tokens":"0"`, `"output_tokens":"00"`},
		{`"output_tokens":"0"`, `"output_tokens":"9223372036854775808"`}, {`"output_tokens":"0"`, `"output_tokens":null`},
		{`"9007199254740993"`, `"0"`}, {"output_truncated", "workflow_output_invalid"}, {"output_truncated", "task_budget_exceeded"},
		{"task_end", "run.finished"}, {"failed", "cancelled"},
	} {
		bad := strings.Replace(string(raw[frameHeaderSize:]), change[0], change[1], 1)
		if _, err := decodeFrame([]byte(bad)); err == nil {
			t.Fatal("accepted invalid planet failure", change)
		}
	}
}

func TestRootHistoryInputOnlyOnExplicitOptIn(t *testing.T) {
	input := &HistoryInput{Kind: "user", State: "recorded", Text: "提问", Bytes: 6}
	p := RootHistoryParams{Workspace: "/work", TreeID: testTree, HeadSeq: 1}
	req := mustEncode(t, Request{testInstance, "a", RootHistory, p})
	if !bytes.Equal(req, framedPayload(logsRequestPayload(testInstance, RootHistory,
		`{"workspace":"/work","tree_id":"`+testTree+`","head_seq":"1"}`))) {
		t.Fatalf("default request changed: %s", req[frameHeaderSize:])
	}
	want := fmt.Sprintf(`{"kind":"result","request_id":"a","value":{"root_history":{"tree_id":%q,"head_seq":"1","records":[{"seq":"1","at":%q,"run_id":%q,"type":"run.started"}],"has_more":false,"next_before_seq":"1","next_after_seq":"1"}}}`, testTree, testAt, otherTree)
	if got := mustEncode(t, Result{"a", historyRootResult(nil)}); string(got[frameHeaderSize:]) != want {
		t.Fatal("default history response changed")
	}
	host := &taskHistoryTestHost{root: func(p RootHistoryParams) (RootHistoryResult, error) {
		if p.IncludeInput {
			return historyRootResult(input), nil
		}
		return historyRootResult(nil), nil
	}}
	s := testServer(t, host, GroupCore)
	seedAt(t, s, 1)
	c, _ := inspectionClient(t, s, GroupCore)
	for _, value := range []*HistoryInput{nil, input, nil} {
		p.IncludeInput = value != nil
		if err := c.RootHistory("a", p); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(mustClientRead(t, c), Result{"a", historyRootResult(value)}) {
			t.Fatal("input was lost or disclosed to a default request")
		}
	}
	_, peer := inspectionClient(t, s, GroupCore)
	writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, RootHistory,
		`{"include_input":false,"workspace":"/work","tree_id":"`+testTree+`","head_seq":"1"}`)))
	if !reflect.DeepEqual(readPeer(t, peer), Result{"a", historyRootResult(nil)}) {
		t.Fatal("explicit false required the extra capability")
	}
	if host.calls.Load() != 4 || len(s.writes) != 0 {
		t.Fatal("root queries were replayed or stored")
	}
}

func TestEnhancedRootRecordScope(t *testing.T) {
	result := historyRootResult(&HistoryInput{Kind: "user", State: "unrecorded"})
	p := RootHistoryParams{TreeID: testTree, HeadSeq: 1, IncludeInput: true}
	if !result.Matches(p) {
		t.Fatal("missing original text should be explicitly unrecorded")
	}
	p.BeforeSeq = new(int64(1))
	if result.Matches(p) {
		t.Fatal("returned input at the excluded cursor")
	}
	p.BeforeSeq, p.AfterSeq = nil, new(int64(1))
	if result.Matches(p) {
		t.Fatal("returned input before the forward window")
	}
	frame := Result{"a", result}
	r := &result.RootHistory.Records[0]
	r.Input.Kind = "delegation"
	requireRejectedFrame(t, frame, func(err error) bool { return err != nil })
	r.Input.Kind = "user"
	r.Type = "delta"
	requireRejectedFrame(t, frame, func(err error) bool { return err != nil })
	r.Type = "run.started"
	r.Input = &HistoryInput{Kind: "user", State: "recorded", Text: "中", Bytes: 3}
	raw := string(mustEncode(t, frame)[frameHeaderSize:])
	for _, bad := range []string{
		strings.Replace(raw, `"input":{`, `"input":{"ref":{},`, 1),
		strings.Replace(raw, `"input":{`, `"input":null,"input":{`, 1),
		strings.Replace(raw, `"type":"run.started"`, `"type":"tool_end"`, 1),
	} {
		if _, err := decodeFrame([]byte(bad)); err == nil {
			t.Fatal("accepted malformed root input")
		}
	}
}

func TestTaskHistoryInvocationRecords(t *testing.T) {
	page := TaskHistoryPage{TreeID: testTree, TaskID: otherTree, HeadSeq: 18, NextBeforeSeq: 1, NextAfterSeq: 18}
	add := func(seq, admission int64, kind string) *TaskHistoryRecord {
		page.Records = append(page.Records, TaskHistoryRecord{
			Seq: seq, At: testAt, RunID: testInstance, AdmissionSeq: admission, Type: kind,
		})
		return &page.Records[len(page.Records)-1]
	}
	add(2, 2, "task.admitted").Input = &HistoryInput{Kind: "delegation", State: "unrecorded"}
	add(3, 2, "task_start")
	add(4, 2, "child.admitted").Child = &LineageEntry{TaskID: strings.Repeat("c", 32), AdmissionSeq: 4}
	add(5, 2, "task.state").State = "waiting"
	add(7, 2, "task.state").State = "running"
	add(8, 2, "thinking").Text = "想"
	add(9, 2, "delta").Text = "答"
	add(10, 2, "assistant_end")
	add(11, 2, "tool_start").Tool = "ask_user"
	add(12, 2, "tool_progress").Tool = "ask_user"
	add(13, 2, "tool_end").Tool = "ask_user"
	add(14, 2, "task_end").State = "completed"
	add(15, 15, "task.admitted").Input = &HistoryInput{Kind: "delegation", State: "withheld"}
	add(16, 15, "task.cancel_requested").Reason = "cancel_subtree"
	add(17, 15, "task.state").State = "cancelled"
	frame := Result{"a", TaskHistoryResult{page}}
	raw := mustEncode(t, frame)
	if !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), frame) {
		t.Fatal("same-node invocations did not round trip")
	}
	for _, change := range [][2]string{
		{`"head_seq":"18"`, `"head_seq":"018"`}, {`"next_before_seq":"1"`, `"next_before_seq":1`},
		{`"records":[`, `"admission_seq":"2","records":[`}, {`"has_more":false`, `"has_more":false,"extra":true`},
		{`"seq":"7"`, `"seq":"5"`}, {`"seq":"9"`, `"seq":"19"`}, {`"seq":"3"`, `"seq":"03"`},
		{`"type":"task_start"`, `"type":"task_start","text":""`}, {`"type":"task_end"`, `"type":"task_end","error":"private"`},
		{`"type":"thinking"`, `"type":"interaction.requested"`}, {`"type":"delta"`, `"type":"delta","tool":"shell"`},
		{`"kind":"delegation"`, `"kind":"user"`}, {`"state":"unrecorded"`, `"state":"unrecorded","ref":{}`},
		{`"child":{`, `"child":{"input":{},`}, {`"admission_seq":"4"`, `"admission_seq":"5"`},
		{strings.Repeat("c", 32), otherTree}, {strings.Repeat("c", 32), testTree},
		{`"reason":"cancel_subtree"`, `"reason":"private"`}, {`"state":"waiting"`, `"state":"queued"`},
		{`"admission_seq":"15","type":"task.state"`, `"admission_seq":"2","type":"task.state"`},
		{`"type":"tool_progress"`, `"type":"tool_progress","text":"private"`},
		{`"type":"tool_end"`, `"type":"tool_end","input":{"kind":"user","state":"withheld"}`},
		{`"text":"答"`, `"text":"\ud800"`},
	} {
		payload := string(raw[frameHeaderSize:])
		bad := strings.Replace(payload, change[0], change[1], 1)
		if payload == bad || !json.Valid([]byte(bad)) {
			t.Fatalf("bad fixture: %v", change)
		}
		if _, err := decodeFrame([]byte(bad)); err == nil {
			t.Fatalf("accepted mutation: %v", change)
		}
	}
	page.Records[5].Text = "\xff"
	requireInvalidFrameUTF8(t, frame)
	page.Records[5].Text = ""
	page.Records[11].Text = "private"
	requireRejectedFrame(t, frame, func(err error) bool { return err != nil })

	page = TaskHistoryPage{TreeID: testTree, TaskID: testTree, HeadSeq: 5, NextBeforeSeq: 1, NextAfterSeq: 5}
	add(1, 1, "run.started").Input = &HistoryInput{Kind: "user", State: "recorded", Bytes: 9000}
	add(2, 1, "tool_end").Text = "orphan"
	add(3, 1, "run.finished").State = "completed"
	start := add(4, 4, "run.started")
	start.RunID, start.Input = otherTree, &HistoryInput{Kind: "user", State: "unrecorded"}
	add(5, 4, "delta").RunID = otherTree
	mustEncode(t, Result{"a", TaskHistoryResult{page}})
	page.Records[4].RunID = testInstance
	requireRejectedFrame(t, Result{"a", TaskHistoryResult{page}}, func(err error) bool { return err != nil })
}

func TestTaskHistoryWindowAndFrameLimit(t *testing.T) {
	p := TaskHistoryParams{Workspace: "/work", TreeID: testTree, TaskID: otherTree, HeadSeq: 129, AdmissionSeq: new(int64(2))}
	v := TaskHistoryResult{TaskHistoryPage{TreeID: p.TreeID, TaskID: p.TaskID, HeadSeq: p.HeadSeq, AdmissionSeq: p.AdmissionSeq,
		NextBeforeSeq: 66, NextAfterSeq: 129, HasMore: true}}
	id := strings.Repeat("q", maxRequestID)
	frame := Result{id, &v}
	if raw := mustEncode(t, frame); !bytes.Contains(raw, []byte(`"records":[]`)) || !v.Matches(p) {
		t.Fatal("full filtered page did not retain both continuations")
	}
	p.BeforeSeq = new(int64(66))
	if v.Matches(p) {
		t.Fatal("repeated backward page matched")
	}
	v.TaskHistory.NextBeforeSeq, v.TaskHistory.NextAfterSeq = 2, 65
	if !v.Matches(p) {
		t.Fatal("exclusive backward cursor did not match")
	}
	p.BeforeSeq, p.AfterSeq = nil, new(int64(1))
	if !v.Matches(p) {
		t.Fatal("exclusive forward cursor did not match")
	}
	v.TaskHistory.NextAfterSeq++
	requireRejectedFrame(t, frame, func(err error) bool { return err != nil })
	v.TaskHistory.NextAfterSeq--
	v.TaskHistory.Records = []TaskHistoryRecord{{Seq: 3, At: testAt, RunID: testInstance,
		AdmissionSeq: 2, Type: "delta", Text: "界<\x01"}}
	short := mustEncode(t, frame)
	v.TaskHistory.Records[0].Text += strings.Repeat("x", RootHistoryFrameBytes-len(short))
	limit := mustEncode(t, frame)
	if len(limit) != RootHistoryFrameBytes || !reflect.DeepEqual(mustRead(t, bytes.NewReader(limit)), Result{id, v}) {
		t.Fatal("full-size task history failed to round trip")
	}
	v.TaskHistory.Records[0].Text += "x"
	requireRejectedFrame(t, frame, func(err error) bool { return errors.Is(err, ErrFrameSize) })
	if _, err := decodeFrame(append(limit[frameHeaderSize:], ' ')); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("accepted an extra byte over the complete frame limit: %v", err)
	}
	v.TaskHistory.Records = nil
	v.TaskHistory.NextBeforeSeq, v.TaskHistory.NextAfterSeq, v.TaskHistory.HasMore = 0, 0, false
	if v.Matches(p) {
		t.Fatal("filtered page stalled")
	}
	p.AfterSeq = &p.HeadSeq
	if !v.Matches(p) {
		t.Fatal("empty endpoint rejected")
	}
}

func TestHistoryReadsCheckHostAndDiscardPrivateErrors(t *testing.T) {
	tp := TaskHistoryParams{Workspace: "/work", TreeID: testTree, TaskID: otherTree, HeadSeq: 100}
	ip := HistoryInputReadParams{Workspace: tp.Workspace, TreeID: tp.TreeID, TaskID: tp.TaskID,
		RunID: testInstance, AdmissionSeq: 5, HeadSeq: tp.HeadSeq, Offset: 9}
	rp := RootHistoryParams{Workspace: tp.Workspace, TreeID: tp.TreeID, HeadSeq: 1, IncludeInput: true}
	page := TaskHistoryResult{TaskHistoryPage{TreeID: tp.TreeID, TaskID: tp.TaskID, HeadSeq: tp.HeadSeq,
		NextBeforeSeq: 37, NextAfterSeq: 100, HasMore: true, Records: []TaskHistoryRecord{}}}
	chunk := HistoryInputReadResult{Text: "界", NextOffset: 12, EOF: true}
	host := &taskHistoryTestHost{
		task: func(_ context.Context, p TaskHistoryParams) (TaskHistoryResult, error) {
			if p.Workspace == "/error" {
				return page, testRulesDetail{CommandError("storage_error"), "private"}
			}
			return page, nil
		},
		read: func(_ context.Context, p HistoryInputReadParams) (HistoryInputReadResult, error) {
			if p.Workspace == "/error" {
				return chunk, CommandError("private")
			}
			return chunk, nil
		},
		root: func(p RootHistoryParams) (RootHistoryResult, error) {
			if p.Workspace == "/error" {
				return RootHistoryResult{}, testRulesDetail{CommandError("not_found"), "private"}
			}
			if p.IncludeInput {
				return historyRootResult(nil), nil
			}
			return historyRootResult(&HistoryInput{Kind: "user", State: "withheld"}), nil
		},
	}
	s := testServer(t, host, GroupCore)
	seedAt(t, s, 2)
	c, peer := inspectionClient(t, s, GroupCore)
	for i := range 2 {
		if err := c.TaskHistory("a", tp); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(mustClientRead(t, c), Result{"a", page}) {
			t.Fatal("unexpected task page")
		}
		if err := c.HistoryInputRead("a", ip); err != nil {
			t.Fatal(err)
		}
		if got := mustClientRead(t, c); got != (Result{"a", chunk}) {
			t.Fatalf("chunk %d did not round trip", i)
		}
	}
	check := func(method string, p any, code string) {
		t.Helper()
		writePeer(t, peer, mustEncode(t, Request{testInstance, "a", method, p}))
		mustHostError(t, readPeer(t, peer), "a", code)
	}
	tp.AdmissionSeq, ip.Offset = &ip.AdmissionSeq, 8
	check(TaskHistory, tp, "invalid_result")
	check(HistoryInputRead, ip, "invalid_result")
	check(RootHistory, rp, "invalid_result")
	rp.IncludeInput = false
	check(RootHistory, rp, "invalid_result")
	tp.Workspace, ip.Workspace, rp.Workspace, rp.IncludeInput = "/error", "/error", "/error", true
	check(TaskHistory, tp, "storage_error")
	check(HistoryInputRead, ip, "command_failed")
	check(RootHistory, rp, "not_found")
	if host.calls.Load() != 11 || len(s.writes) != 0 {
		t.Fatal("read-only requests were cached or not executed")
	}
}

func TestHistoryReadsCancelWithConnection(t *testing.T) {
	entered, stopped := make(chan struct{}, 2), make(chan error, 2)
	block := func(ctx context.Context) error {
		entered <- struct{}{}
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}
	host := &taskHistoryTestHost{
		task: func(ctx context.Context, _ TaskHistoryParams) (TaskHistoryResult, error) {
			return TaskHistoryResult{}, block(ctx)
		},
		read: func(ctx context.Context, _ HistoryInputReadParams) (HistoryInputReadResult, error) {
			return HistoryInputReadResult{}, block(ctx)
		},
	}
	s := testServer(t, host, GroupCore)
	c, _ := inspectionClient(t, s, GroupCore)
	sendClient(t, c, "task", TaskHistory, TaskHistoryParams{Workspace: "/work", TreeID: testTree, TaskID: otherTree, HeadSeq: 5})
	sendClient(t, c, "input", HistoryInputRead, HistoryInputReadParams{
		Workspace: "/work", TreeID: testTree, TaskID: otherTree, RunID: testInstance, AdmissionSeq: 2, HeadSeq: 5})
	for range 2 {
		awaitValue(t, entered)
	}
	mustPing(t, c)
	_ = c.Close()
	for range 2 {
		if err := awaitValue(t, stopped); err != context.Canceled {
			t.Fatalf("lost connection did not cancel history: %v", err)
		}
	}
}
