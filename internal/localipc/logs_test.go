package localipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
)

func TestLogsTypedRequests(t *testing.T) {
	id := strings.Repeat("q", maxRequestID)
	filter := LogsFilter{Level: diagnostics.Warn, Component: "core", TreeID: testTree}
	zero, head := diagnostics.Sequence(0), diagnostics.Sequence(math.MaxInt64)
	for _, tc := range []struct {
		method string
		forms  [2]any
	}{
		{LogsQuery, outboundForms(LogsQueryParams{})},
		{LogsQuery, outboundForms(LogsQueryParams{LogsFilter: filter, HeadSeq: &head, AfterSeq: &zero, Limit: 256})},
		{LogsQuery, outboundForms(LogsQueryParams{HeadSeq: &zero, BeforeSeq: &zero, Limit: 1})},
		// The query handler decides whether a well-formed cursor exceeds H.
		{LogsQuery, outboundForms(LogsQueryParams{HeadSeq: &zero, AfterSeq: &head})},
		{LogsSubscribe, outboundForms(LogsSubscribeParams{filter})},
		{LogsUnsubscribe, outboundForms(LogsUnsubscribeParams{SubscriptionID: id})},
	} {
		want := tc.forms[0]
		if p, ok := want.(LogsQueryParams); ok && p.Limit == 0 {
			p.Limit = 64
			want = p
		}
		for _, params := range tc.forms {
			req := Request{InstanceID: testInstance, RequestID: id, Method: tc.method, Params: params}
			raw := mustEncode(t, req)
			got := mustRead(t, bytes.NewReader(raw)).(Request)
			if !reflect.DeepEqual(got.Params, want) {
				t.Fatalf("%s: got %#v, want %#v", tc.method, got.Params, want)
			}
			deferred, err := decodeServerFrame(raw[frameHeaderSize:])
			if err != nil {
				t.Fatal(err)
			}
			p, err := decodeLogsParams(tc.method, deferred.(Request).Params.(json.RawMessage))
			if err != nil || !reflect.DeepEqual(p, want) {
				t.Fatalf("%s: deferred parameters = %#v, %v", tc.method, p, err)
			}
		}
	}
}

func logsRequestPayload(instance, method, params string) []byte {
	if params != "" {
		params = `,"params":` + params
	}
	return []byte(`{"kind":"request","instance_id":"` + instance + `","request_id":"a","method":"` + method + `"` + params + `}`)
}

func TestLogsStrictParamsAndDeferredGates(t *testing.T) {
	host := &fakeHost{}
	s := testServer(t, host, GroupCore)
	peer, _ := startPeer(t, s, nil)
	handshakePeer(t, peer)
	for method, invalid := range map[string][]string{
		LogsQuery: {
			`{"limit":0}`, `{"limit":257}`, `{"limit":-1}`, `{"limit":"1"}`, `{"limit":1.5}`, `{"limit":null}`,
			`{"after_seq":"0","before_seq":"0"}`, `{"before_seq":"00"}`, `{"head_seq":"9223372036854775808"}`,
			`{"after_seq":1}`, `{"after_seq":"-1"}`, `{"after_seq":"+1"}`, `{"head_seq":null}`, `{"head_seq":""}`,
			`{"level":"trace"}`, `{"component":""}`, `{"tree_id":"x"}`, `{"tree_id":null}`,
		},
		LogsSubscribe: {
			`{"limit":1}`, `{"head_seq":"1"}`, `{"before_seq":"0"}`, `{"after_seq":"0"}`, `{"level":""}`,
			`{"level":"INFO"}`, `{"component":"private"}`, `{"tree_id":""}`, `{"Tree_ID":"` + testTree + `"}`,
		},
		LogsUnsubscribe: {
			`{}`, `{"subscription_id":null}`, `{"subscription_id":""}`, `{"subscription_id":"x y"}`,
			`{"subscription_id":"` + strings.Repeat("x", 65) + `"}`, `{"subscription_id":"a","level":"info"}`,
		},
	} {
		for _, params := range append(invalid, "", `null`, `[]`, `{"level":"info","\u006cevel":"info"}`, `{"SECRET":"SECRET"}`) {
			body := logsRequestPayload(testInstance, method, params)
			if got, err := ReadFrame(bytes.NewReader(framedPayload(body))); err == nil || got != nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("%s accepted or echoed %q: %#v, %v", method, params, got, err)
			}
			got, err := decodeServerFrame(body)
			if err != nil {
				t.Fatal(err)
			}
			raw := got.(Request).Params.(json.RawMessage)
			if string(raw) != params {
				t.Fatalf("%s deferred %q as %q", method, params, raw)
			}
			if _, err := decodeLogsParams(method, raw); err != errLogsParams {
				t.Fatalf("%s deferred invalid params: %v", method, err)
			}
		}
		writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, "null")))
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, "null")))
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
		params := `{}`
		if method == LogsUnsubscribe {
			params = `{"subscription_id":"s"}`
		}
		writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, params)))
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
	}
	if host.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("unnegotiated logs command reached the host or registered a write")
	}
	for _, raw := range [][]byte{
		logsRequestPayload("invalid", LogsQuery, "{}"),
		logsRequestPayload(testInstance, LogsQuery, `{},"params":{}`),
		logsRequestPayload(testInstance, LogsSubscribe, `{},"extra":1`),
	} {
		if _, err := decodeServerFrame(raw); err == nil {
			t.Fatalf("deferred invalid envelope %s", raw)
		}
	}
}

func logsTestEntry(t *testing.T) diagnostics.Entry {
	t.Helper()
	record, err := diagnostics.NewRecord(diagnostics.Info, diagnostics.TurnFinish, "SECRET_RESULT", diagnostics.Fields{
		TreeID: testTree, ProviderID: diagnostics.NewProviderHasher()("SECRET_PROVIDER"),
		Attrs: diagnostics.Attrs{Driver: "native", Count: new(int64(0))},
	})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := record.Entry(41, time.Date(2026, 12, 4, 1, 2, 3, 123456789, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestLogsResultsAndPushFrames(t *testing.T) {
	id := strings.Repeat("s", maxRequestID)
	first := logsTestEntry(t)
	second := first
	second.Seq = 43
	page := LogsPage{
		HeadSeq: 50, FloorSeq: 40, Entries: []diagnostics.Entry{first, second},
		HasMore: true, NextAfterSeq: new(diagnostics.Sequence(45)),
		Gap: &LogGapRange{Code: "cursor_expired", FromSeq: 40, ToSeq: 40}, IngressDropped: 7,
	}
	empty := LogsPage{HeadSeq: 50, FloorSeq: 40, Entries: []diagnostics.Entry{}, HasMore: true, NextBeforeSeq: new(diagnostics.Sequence(42))}
	for _, forms := range [][2]any{
		outboundForms(LogsQueryResult{page}), outboundForms(LogsQueryResult{empty}),
		outboundForms(LogsSubscribeResult{LogsSubscription{SubscriptionID: id, HeadSeq: 0}}),
		outboundForms(Empty{}),
	} {
		for _, value := range forms {
			raw := mustEncode(t, Result{RequestID: id, Value: value})
			got := mustRead(t, bytes.NewReader(raw)).(Result)
			if got.RequestID != id || !reflect.DeepEqual(got.Value, forms[0]) || bytes.Contains(raw, []byte("SECRET")) {
				t.Fatalf("invalid result round trip: %s", raw[frameHeaderSize:])
			}
		}
	}
	zero := mustEncode(t, Result{RequestID: id, Value: LogsQueryResult{}})
	if !bytes.Contains(zero, []byte(`"entries":[]`)) || !bytes.Contains(zero, []byte(`"ingress_dropped":0`)) || bytes.Contains(zero, []byte("next_")) {
		t.Fatalf("empty page: %s", zero[frameHeaderSize:])
	}
	for _, f := range []Frame{
		LogEntry{SubscriptionID: id, Entry: first},
		LogGap{SubscriptionID: id, LogGapRange: LogGapRange{Code: "slow_consumer", FromSeq: 1, ToSeq: math.MaxInt64}},
		Error{RequestID: id, Code: "diagnostics_unavailable"},
		Error{RequestID: id, Code: "diagnostics_connection_required"},
	} {
		raw := mustEncode(t, f)
		if !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), f) || bytes.Contains(raw, []byte("SECRET")) {
			t.Fatalf("invalid frame round trip: %s", raw[frameHeaderSize:])
		}
	}
}

func TestLogsRejectInvalidResultsAndPushFrames(t *testing.T) {
	const result = `{"kind":"result","request_id":"s","value":`
	const page = result + `{"logs_page":{"head_seq":"50","floor_seq":"40","entries":[],"has_more":false,"ingress_dropped":0}}}`
	const subscription = result + `{"logs_subscription":{"subscription_id":"s","head_seq":"0"}}}`
	const entry = `{"seq":"41","at":"` + testAt + `","level":"info","component":"core","operation":"start","result":"ok"}`
	const event = `{"kind":"log_entry","subscription_id":"s","entry":` + entry + `}`
	const gap = `{"kind":"log_gap","subscription_id":"s","code":"slow_consumer","from_seq":"1","to_seq":"2"}`
	for _, raw := range []string{page, subscription, event, gap} {
		mustRead(t, bytes.NewReader(framedPayload([]byte(raw))))
	}
	for _, tc := range []struct{ raw, from, to string }{
		{page, `"50"`, `"39"`}, {page, `"40"`, `40`}, {page, `"50"`, `"050"`},
		{page, `[]`, `null`}, {page, `[]`, `[null]`}, {page, `[]`, `[],"entries":[]`},
		{page, `"has_more":false`, `"Has_more":false`}, {page, `false`, `true`},
		{page, `false`, `true,"next_after_seq":"50"`}, {page, `false`, `true,"next_before_seq":"41"`},
		{page, `false`, `false,"next_after_seq":"42"`}, {page, `false`, `false,"next_before_seq":"42"`},
		{page, `false`, `true,"next_after_seq":"42","next_before_seq":"43"`},
		{page, `false`, `true,"next_after_seq":"40"`}, {page, `false`, `true,"next_before_seq":"01"`},
		{page, `false`, `false,"gap":null`},
		{page, `false`, `false,"gap":{"code":"slow_consumer","from_seq":"40","to_seq":"40"}`},
		{page, `false`, `false,"gap":{"code":"cursor_expired","from_seq":"40","to_seq":"41"}`},
		{page, `false`, `false,"gap":{"code":"cursor_expired","from_seq":"40","to_seq":"40","detail":"SECRET"}`},
		{page, `,"ingress_dropped":0`, ""}, {page, `:0`, `:-1`}, {page, `:0`, `:"0"`}, {page, `:0`, `:1.5`},
		{page, `}}}`, `},"extra":{}}}`}, {page, `[]`, `[` + entry + `,` + entry + `]`},
		{subscription, `"0"`, `0`}, {subscription, `"s","head_seq"`, `"x","head_seq"`},
		{subscription, `"0"`, `"0","tree_id":"SECRET"`}, {subscription, `,"head_seq":"0"`, ""},
		{event, `"s"`, `""`}, {event, `"entry":`, `"extra":"SECRET","entry":`},
		{gap, `"s"`, `"s x"`}, {gap, `"1"`, `"0"`}, {gap, `"1"`, `"3"`}, {gap, `"2"`, `2`},
		{gap, `"2"`, `"2","to_seq":"2"`}, {gap, "slow_consumer", "cursor_expired"},
	} {
		raw := strings.Replace(tc.raw, tc.from, tc.to, 1)
		if !json.Valid([]byte(raw)) || raw == tc.raw {
			t.Fatalf("bad test case: %s", raw)
		}
		if got, err := decodeFrame([]byte(raw)); err == nil || got != nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("accepted or echoed %s: %#v, %v", raw, got, err)
		}
	}
	for _, bad := range []string{
		strings.Replace(entry, `"41"`, `"0"`, 1),
		strings.Replace(entry, testAt, "2026-12-04T01:02:03+00:00", 1),
		strings.Replace(entry, `"ok"`, `"SECRET"`, 1),
		strings.Replace(entry, `"ok"`, `"ok","provider_id":"SECRET"`, 1),
		strings.Replace(entry, `"ok"`, `"ok","attrs":{"text":"SECRET"}`, 1),
	} {
		for _, raw := range []string{strings.Replace(event, entry, bad, 1), strings.Replace(page, "[]", "["+bad+"]", 1)} {
			if got, err := decodeFrame([]byte(raw)); err == nil || got != nil || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("accepted or echoed invalid entry: %#v, %v", got, err)
			}
		}
	}
}

func TestLogsRejectInvalidOutboundFrames(t *testing.T) {
	seq := diagnostics.Sequence(0)
	bad := logsTestEntry(t)
	bad.Result = "SECRET"
	for _, f := range []Frame{
		Request{testInstance, "a", LogsQuery, json.RawMessage(`{}`)},
		Request{testInstance, "a", LogsQuery, LogsSubscribeParams{}},
		Request{testInstance, "a", LogsQuery, (*LogsQueryParams)(nil)},
		Request{testInstance, "a", LogsQuery, LogsQueryParams{AfterSeq: &seq, BeforeSeq: &seq}},
		Request{testInstance, "a", LogsQuery, LogsQueryParams{Limit: -1}},
		Request{testInstance, "a", LogsQuery, LogsQueryParams{HeadSeq: new(diagnostics.Sequence(-1))}},
		Request{testInstance, "a", LogsSubscribe, LogsQueryParams{}},
		Request{testInstance, "a", LogsSubscribe, LogsSubscribeParams{LogsFilter{Level: "private"}}},
		Request{testInstance, "a", LogsUnsubscribe, UnsubscribeParams{SubscriptionID: "s"}},
		Request{testInstance, "a", LogsUnsubscribe, LogsUnsubscribeParams{SubscriptionID: " "}},
		Result{"a", (*LogsQueryResult)(nil)}, Result{"a", (*LogsSubscribeResult)(nil)},
		Result{"a", LogsSubscribeResult{LogsSubscription{SubscriptionID: "b"}}},
		Result{"a", LogsQueryResult{LogsPage{HasMore: true}}},
		Result{"a", LogsQueryResult{LogsPage{HeadSeq: 41, Entries: []diagnostics.Entry{bad}}}},
		LogEntry{SubscriptionID: "a", Entry: bad},
		LogGap{SubscriptionID: "a", LogGapRange: LogGapRange{Code: "cursor_expired", FromSeq: 1, ToSeq: 1}},
		Error{Code: "diagnostics_unavailable"},
		Error{RequestID: "a", Code: "diagnostics_unavailable", Detail: "SECRET"},
		Error{RequestID: "a", Code: "diagnostics_connection_required", Detail: "SECRET"},
	} {
		requireRejectedFrame(t, f, func(err error) bool { return err != nil && !strings.Contains(err.Error(), "SECRET") })
	}
	requireInvalidFrameUTF8(t, Request{testInstance, "a", LogsQuery, LogsQueryParams{LogsFilter: LogsFilter{Component: "\xff"}}})
}

func TestLogsPageEntryBounds(t *testing.T) {
	entry := logsTestEntry(t)
	entries := make([]diagnostics.Entry, 257)
	for i := range entries {
		entries[i] = entry
		entries[i].Seq = diagnostics.Sequence(i + 1)
	}
	frame := func(p LogsPage) Result {
		return Result{RequestID: strings.Repeat("q", maxRequestID), Value: LogsQueryResult{p}}
	}
	p := LogsPage{HeadSeq: 257, Entries: entries[:256], HasMore: true, NextAfterSeq: new(diagnostics.Sequence(256))}
	mustEncode(t, frame(p))
	for _, invalid := range []LogsPage{
		{HeadSeq: 257, Entries: entries},
		{HeadSeq: 257, Entries: []diagnostics.Entry{entries[2], entries[1]}},
		{HeadSeq: 1, Entries: entries[:2]},
		{HeadSeq: 2, FloorSeq: 1, Entries: entries[:2]},
		{HeadSeq: 4, Entries: entries[:2], HasMore: true, NextAfterSeq: new(diagnostics.Sequence(1))},
		{HeadSeq: 4, Entries: entries[:2], HasMore: true, NextBeforeSeq: new(diagnostics.Sequence(2))},
	} {
		requireRejectedFrame(t, frame(invalid), func(err error) bool { return err == errLogsFrame })
	}
}

func TestLogsCompleteFrameLimit(t *testing.T) {
	id := strings.Repeat("s", maxRequestID)
	req := Request{testInstance, id, LogsQuery, LogsQueryParams{Limit: 1, LogsFilter: LogsFilter{Component: "core"}}}
	for _, f := range []Frame{
		req,
		Result{id, LogsQueryResult{LogsPage{Entries: []diagnostics.Entry{}}}},
		Result{id, LogsSubscribeResult{LogsSubscription{SubscriptionID: id}}},
		LogEntry{SubscriptionID: id, Entry: logsTestEntry(t)},
		LogGap{SubscriptionID: id, LogGapRange: LogGapRange{Code: "slow_consumer", FromSeq: 1, ToSeq: 1}},
		Error{RequestID: id, Code: "diagnostics_unavailable"},
	} {
		raw := mustEncode(t, f)
		// Pad the JSON envelope without changing any bounded diagnostic field.
		body := append(raw[frameHeaderSize:], bytes.Repeat([]byte(" "), (1<<20)-len(raw))...)
		if got := mustRead(t, bytes.NewReader(framedPayload(body))); !reflect.DeepEqual(got, f) {
			t.Fatalf("frame at limit changed: %#v", got)
		}
		oversize := append(body, ' ')
		if got, err := ReadFrame(bytes.NewReader(framedPayload(oversize))); got != nil || !errors.Is(err, ErrFrameSize) {
			t.Fatalf("accepted oversized %T: %#v, %v", f, got, err)
		}
		if _, ok := f.(Request); ok {
			if _, err := decodeServerFrame(oversize); !errors.Is(err, ErrFrameSize) {
				t.Fatalf("deferred oversized request: %v", err)
			}
		}
	}
	// The escaped request exceeds the complete frame limit by one byte while
	// still fitting the generic payload ceiling. Size is checked before fields.
	n := (1 << 20) + 1 - len(mustEncode(t, req)) + len("core")
	p := req.Params.(LogsQueryParams)
	p.Component = strings.Repeat("<", n/6) + strings.Repeat("x", n%6)
	req.Params = p
	requireRejectedFrame(t, req, func(err error) bool { return errors.Is(err, ErrFrameSize) })
}
