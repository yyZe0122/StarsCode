package localipc

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

func turnUsageFixture() (TurnUsageParams, TurnUsageResult) {
	p := TurnUsageParams{Workspace: "/work", TreeID: testTree, RunID: otherTree, HeadSeq: math.MaxInt64}
	s := TurnUsageSelection{Driver: "native", ProviderID: "test", ModelRef: "test/vendor/a", Role: "review"}
	totals := TurnUsageSummary{Calls: 1, UsageReportedCalls: 1, OutputTokens: new(int64(0)), OutputTokensCalls: 1, TotalTokens: new(int64(9007199254740993)), TotalTokensCalls: 1}
	r := TurnUsageRow{TaskID: testTree, AdmissionSeq: 1, StartSeq: 1, Scope: "primary", Selection: &s,
		FirstCallSeq: 9007199254740993, Call: &ModelUsageKey{ProviderID: "test", ModelRef: s.ModelRef, ModelID: "wire-id", Purpose: "chat"}, Summary: totals}
	return p, TurnUsageResult{TurnUsage: TurnUsagePage{TreeID: p.TreeID, RunID: p.RunID, HeadSeq: p.HeadSeq, StartSeq: 1, State: "completed", Selection: s, Summary: totals, Rows: []TurnUsageRow{r}}}
}

func TestTurnUsageStrictFrames(t *testing.T) {
	p, result := turnUsageFixture()
	requireFrameRoundTrip(t, Request{testInstance, "a", TurnUsage, p}, Request{testInstance, "a", TurnUsage, p})
	for _, v := range []any{result, &result} {
		requireFrameRoundTrip(t, Result{"a", v}, Result{"a", result})
	}
	for _, params := range []any{RootTurnsParams{}, (*TurnUsageParams)(nil), map[string]any{}} {
		if _, err := EncodeFrame(Request{testInstance, "a", TurnUsage, params}); err == nil {
			t.Fatalf("accepted %T", params)
		}
	}
	fields := fmt.Sprintf(`{"workspace":"/work","tree_id":%q,"run_id":%q,"head_seq":"9"`, testTree, otherTree)
	for _, extra := range []string{`,"offset":null`, `,"offset":"01"`, `,"offset":"9223372036854775808"`, `,"offset":-1`, `,"offset":"-1"`, `,"head_seq":"10"`, `,"workspace":"/other"`, `,"input":"private"`} {
		if _, err := decodeFrame(logsRequestPayload(testInstance, TurnUsage, fields+extra+"}")); err == nil {
			t.Fatal("accepted", extra)
		}
	}
	frame := mustEncode(t, Result{"a", result})
	body := string(frame[frameHeaderSize:])
	for _, mutation := range [][2]string{
		{`"turn_usage":`, `"root_turns":`},
		{`"head_seq":"9223372036854775807"`, `"head_seq":9223372036854775807`},
		{`"offset":"0"`, `"offset":"0","next_offset":"2"`},
		{`"offset":"0"`, `"offset":"9223372036854775807"`},
		{`"offset":"0"`, `"offset":"0","offset":"1"`},
		{`"scope":"primary"`, `"scope":"official"`},
		{`"provider_id":"test"`, `"provider_id":"wrong"`},
		{`"role":"review"`, `"role":"review","backend_ref":"private"`},
		{`"model_id":"wire-id"`, `"model_id":"wire-id","key":"secret"`},
		{`"model_id":"wire-id"`, `"model_id":"C:/private"`},
		{`"total_tokens_calls":"1"`, `"total_tokens_calls":"0"`},
		{`"output_tokens":"0"`, `"output_tokens":null`},
		{`"cache_write_tokens":null`, `"cache_write_tokens":"0"`},
		{`"calls":"1"`, `"calls":"1","calls":"2"`},
		{`"reasoning_tokens":null,`, `"reasoning_tokens":"01",`},
		{`"usage_reported_calls":"1"`, `"usage_reported_calls":"2"`},
		{`"first_call_seq":"9007199254740993"`, `"first_call_seq":"1"`},
	} {
		bad := strings.Replace(body, mutation[0], mutation[1], 1)
		if _, err := decodeFrame([]byte(bad)); err == nil || bad == body {
			t.Fatalf("accepted mutation %s", mutation[1])
		}
	}
	fits := body + strings.Repeat(" ", RootHistoryFrameBytes-frameHeaderSize-maxRequestID+1-len(body))
	if _, err := decodeFrame([]byte(fits)); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeFrame([]byte(fits + " ")); err == nil {
		t.Fatal("accepted frame without longest-id budget")
	}
	row := &result.TurnUsage.Rows[0]
	row.Scope, row.Selection, row.Call.Purpose = "auxiliary", nil, "workflow"
	requireFrameRoundTrip(t, Result{"a", result}, Result{"a", result})
	row.TaskID, row.AdmissionSeq, row.StartSeq = otherTree, 2, 3
	row.ParentTaskID, row.ParentAdmissionSeq = testTree, 1
	if row.valid(testTree, 1, p.HeadSeq) {
		t.Fatal("accepted a planet's call as a supervisor follow-up")
	}
}

type testTurnUsageHost struct {
	fakeHost
	run func(context.Context, TurnUsageParams) (TurnUsageResult, error)
}

func (h *testTurnUsageHost) TurnUsage(ctx context.Context, p TurnUsageParams) (TurnUsageResult, error) {
	h.calls.Add(1)
	return h.run(ctx, p)
}

func TestTurnUsagePermissionsAndServerMatching(t *testing.T) {
	p, result := turnUsageFixture()
	host := &testTurnUsageHost{run: func(ctx context.Context, q TurnUsageParams) (TurnUsageResult, error) {
		if q != p {
			t.Errorf("query mismatch: %+v", q)
		}
		return result, nil
	}}
	s := testServer(t, host, GroupCore, GroupProfiles, GroupDiagnostics)
	for _, group := range []string{GroupCore, GroupProfiles, GroupDiagnostics} {
		c, peer := inspectionClient(t, s, group)
		if err := c.TurnUsage("a", TurnUsageParams{}); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
			t.Fatal("client gate", err)
		}
		for _, test := range []struct{ instance, code string }{{otherTree, "instance_changed"}, {testInstance, "unsupported_command"}} {
			writePeer(t, peer, framedPayload(logsRequestPayload(test.instance, TurnUsage, `{"offset":1,"offset":null}`)))
			mustError(t, readPeer(t, peer), "a", test.code)
		}
	}
	if host.calls.Load() != 0 {
		t.Fatal("denied request reached host")
	}
	seedAt(t, s, 1)
	c, _ := inspectionClient(t, s, GroupCore, GroupProfiles)
	sendClient(t, c, "a", TurnUsage, p)
	if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{"a", result}) {
		t.Fatalf("got %#v", got)
	}
	if host.calls.Load() != 1 || len(s.writes) != 0 {
		t.Fatal("usage created a write receipt")
	}
	bad := &testTurnUsageHost{run: func(ctx context.Context, q TurnUsageParams) (TurnUsageResult, error) {
		result.TurnUsage.HeadSeq--
		return result, nil
	}}
	wrong := testServer(t, bad, GroupCore, GroupProfiles)
	seedAt(t, wrong, 1)
	c, _ = inspectionClient(t, wrong, GroupCore, GroupProfiles)
	sendClient(t, c, "a", TurnUsage, p)
	mustError(t, mustClientRead(t, c), "a", "invalid_result")
}

func TestTurnUsageReplyIdentity(t *testing.T) {
	p, result := turnUsageFixture()
	for _, modify := range []func(*TurnUsagePage){
		func(r *TurnUsagePage) { r.RunID = testTree },
		func(r *TurnUsagePage) { r.TreeID = otherTree; r.Rows[0].TaskID = otherTree },
		func(r *TurnUsagePage) { r.HeadSeq-- },
		func(r *TurnUsagePage) { r.Offset = 1 },
	} {
		bad := result
		bad.TurnUsage.Rows = []TurnUsageRow{result.TurnUsage.Rows[0]}
		modify(&bad.TurnUsage)
		wire := mustRead(t, bytes.NewReader(mustEncode(t, Result{"a", bad}))).(Result)
		if p.matches(wire.Value) {
			t.Fatal("accepted mismatched page")
		}
	}
	if p.matches(RootTurnsResult{}) || (RootTurnsParams{}).matches(result) {
		t.Fatal("accepted wrong method")
	}
}

func TestTurnUsageDisconnectCancelsRead(t *testing.T) {
	entered, stopped := make(chan struct{}), make(chan error, 1)
	host := &testTurnUsageHost{run: func(ctx context.Context, _ TurnUsageParams) (TurnUsageResult, error) {
		close(entered)
		<-ctx.Done()
		stopped <- ctx.Err()
		return TurnUsageResult{}, ctx.Err()
	}}
	s := testServer(t, host, GroupCore, GroupProfiles)
	seedAt(t, s, 1)
	c, _ := inspectionClient(t, s, GroupCore, GroupProfiles)
	p, _ := turnUsageFixture()
	sendClient(t, c, "a", TurnUsage, p)
	awaitValue(t, entered)
	mustPing(t, c)
	_ = c.Close()
	if got := awaitValue(t, stopped); got != context.Canceled {
		t.Fatal("read survived disconnect", got)
	}
}

func TestSessionModelsOptIn(t *testing.T) {
	for method, fields := range map[string]string{ListSessions: `{"workspace":"/work"`, ListWorkflowSessions: `{"view":"active"`} {
		for _, bad := range []string{`null`, `"true"`, `true,"include_model":false`} {
			if _, err := decodeFrame(logsRequestPayload(testInstance, method, fields+`,"include_model":`+bad+"}")); err == nil {
				t.Fatal("accepted invalid opt-in", method, bad)
			}
		}
	}
	for _, model := range []string{"p/key/nested", "p/@default", "p/key"} {
		sessions := ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, TreeKind: TreeKindAgent, HeadSeq: 1, UpdatedAt: testAt, Title: "test", ModelRef: model}}}
		workflows := WorkflowSessionsPage{WorkflowSessions: []WorkflowSessionSummary{{TreeID: testTree, HeadSeq: 1, UpdatedAt: testAt, Title: "test", WorkflowName: "flow", Status: "running", ModelRef: model, Workspace: "/work", WorkspaceKey: indexKey}}}
		for _, v := range []any{sessions, workflows} {
			requireFrameRoundTrip(t, Result{"a", v}, Result{"a", v})
		}
		for _, include := range []bool{false, true} {
			if sessions.Matches(ListSessionsParams{IncludeModel: include}) != include ||
				(ListWorkflowSessionsParams{View: "active", IncludeModel: include}).indexReply().matches(workflows) != include {
				t.Fatal("server supplied model without opt-in")
			}
		}
	}
}
