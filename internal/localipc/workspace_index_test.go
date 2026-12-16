package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	indexKey   = testTree + testTree
	indexOther = otherTree + otherTree
)

type workspaceIndexTestHost struct {
	rulesTestHost
	workspaces func(context.Context, ListWorkspacesParams) (ListWorkspacesResult, error)
	sessions   func(context.Context, ListSessionsParams) (ListSessionsResult, error)
}

func (h *workspaceIndexTestHost) ListWorkspaces(ctx context.Context, p ListWorkspacesParams) (ListWorkspacesResult, error) {
	h.calls.Add(1)
	return h.workspaces(ctx, p)
}

func (h *workspaceIndexTestHost) ListSessions(ctx context.Context, p ListSessionsParams) (ListSessionsResult, error) {
	h.calls.Add(1)
	return h.sessions(ctx, p)
}

func (*workspaceIndexTestHost) ListRoots(context.Context, ListRootsParams) (ListRootsResult, error) {
	return ListRootsResult{Roots: []RootSummary{{RootID: testTree, UpdatedAt: testAt}}}, nil
}

func (*workspaceIndexTestHost) RootView(RootViewParams) (RootViewResult, error) {
	return testRootView(), nil
}

func (*workspaceIndexTestHost) RootHistory(context.Context, RootHistoryParams) (RootHistoryResult, error) {
	return RootHistoryResult{RootHistoryPage{
		TreeID: testTree, HeadSeq: 1, NextBeforeSeq: 1, NextAfterSeq: 1,
		Records: []RootHistoryRecord{{Seq: 1, At: testAt, RunID: otherTree, Type: "run.started"}},
	}}, nil
}

func TestWorkspaceIndexNegotiationAndGates(t *testing.T) {
	if s, err := NewServer(testInstance, []string{WorkspaceIndex}, &fakeHost{}); err == nil || s != nil {
		t.Fatal("workspace_index advertised without its host")
	}
	cli := []string{"tree", TurnSelection, TurnRules, HumanInteractions, LatestRoot}
	tui := []string{"tree", RootView, LatestRoot, ListRoots, TurnSelection, HumanInteractions, TurnHandoff, RootHistory}
	old := sortedCapabilities(slices.Concat(cli, tui))
	all := append(slices.Clone(old), WorkspaceIndex, DiagnosticsLogs)
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
	}{
		{"CLI", 6, all, cli, cli},
		{"TUI", 7, all, tui, tui},
		{"minor 6 both", 6, all, all, append(slices.Clone(cli), TurnHandoff)},
		{"old server", 7, old, all, old},
		{"logs only", 7, all, []string{DiagnosticsLogs}, []string{DiagnosticsLogs}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &struct {
				workspaceIndexTestHost
				latestRootHost
				handoffHost
				logsHost
			}{}
			s := testServer(t, host, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			if ack := c.Negotiated(); ack.Minor != tc.minor || !slices.Equal(ack.Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("unexpected handshake: %+v", ack)
			}
			for _, method := range []string{ListWorkspaces, ListSessions} {
				before := wire.written
				if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
					t.Fatalf("unsupported %s: %v, wrote %d bytes", method, err, wire.written-before)
				}
				for _, raw := range []string{"", "null", "[]", `{"limit":1,"limit":2}`} {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", "unsupported_command")
				}
			}
			mustPing(t, c)
			if host.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejected request reached host or registered a write")
			}
			if tc.name == "TUI" {
				roots, _ := host.ListRoots(t.Context(), ListRootsParams{})
				history, _ := host.RootHistory(t.Context(), RootHistoryParams{})
				for _, q := range []struct {
					method       string
					params, want any
				}{
					{ListRoots, ListRootsParams{Workspace: "/工作区"}, roots},
					{RootView, RootViewParams{Workspace: "/工作区", TreeID: testTree}, testRootView()},
					{RootHistory, RootHistoryParams{Workspace: "/工作区", TreeID: testTree, HeadSeq: 1}, history},
				} {
					sendClient(t, c, "old", q.method, q.params)
					if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{RequestID: "old", Value: q.want}) {
						t.Fatalf("%s changed: %#v", q.method, got)
					}
				}
			}
		})
	}
}

func TestWorkspaceIndexStrictRequests(t *testing.T) {
	for _, tc := range []struct {
		method string
		forms  [2]any
		want   any
	}{
		{ListWorkspaces, outboundForms(ListWorkspacesParams{}), ListWorkspacesParams{Limit: 50}},
		{ListWorkspaces, outboundForms(ListWorkspacesParams{AfterKey: indexKey, Limit: 1}), ListWorkspacesParams{AfterKey: indexKey, Limit: 1}},
		{ListSessions, outboundForms(ListSessionsParams{Workspace: "/目录"}), ListSessionsParams{Workspace: "/目录", Limit: 50}},
		{ListSessions, outboundForms(ListSessionsParams{Workspace: "/目录", AfterID: testTree, Limit: 50}), ListSessionsParams{Workspace: "/目录", AfterID: testTree, Limit: 50}},
	} {
		want := Request{InstanceID: testInstance, RequestID: "query", Method: tc.method, Params: tc.want}
		for _, params := range tc.forms {
			req := want
			req.Params = params
			requireFrameRoundTrip(t, req, want)
		}
	}
	requireInvalidFrameUTF8(t, Request{testInstance, "a", ListWorkspaces, ListWorkspacesParams{AfterKey: "\xff"}})
	requireInvalidFrameUTF8(t, Request{testInstance, "a", ListSessions, ListSessionsParams{Workspace: "\xff"}})
	for _, req := range []Request{
		{testInstance, "a", ListWorkspaces, ListSessionsParams{Workspace: "/work"}},
		{testInstance, "a", ListWorkspaces, json.RawMessage("{}")},
		{testInstance, "a", ListSessions, (*ListSessionsParams)(nil)},
		{testInstance, "a", ListSessions, ListSessionsParams{Workspace: "/work", Limit: 51}},
	} {
		requireRejectedFrame(t, req, func(err error) bool { return err != nil })
	}
	h := &workspaceIndexTestHost{}
	s := testServer(t, h, WorkspaceIndex)
	for method, bad := range map[string][]string{
		ListWorkspaces: {
			`{"after_key":""}`, `{"after_key":null}`, `{"after_key":"` + testTree + `"}`,
			`{"after_key":"` + strings.ToUpper(indexKey) + `"}`, `{"workspace":"/work"}`, `{"Limit":1}`,
		},
		ListSessions: {
			`{}`, `{"workspace":""}`, `{"workspace":"\ud800"}`, `{"workspace":1}`,
			`{"workspace":"/w","after_id":""}`, `{"workspace":"/w","after_id":"` + indexKey + `"}`,
			`{"workspace":"/w","after_id":"` + strings.ToUpper(testTree) + `"}`, `{"workspace":"/w","after_key":""}`,
		},
	} {
		bad = append(bad, "", "null", "[]")
		for _, limit := range []string{"0", "-1", "51", "1.5", "null", `"1"`, `1,"limit":2`} {
			prefix := `{`
			if method == ListSessions {
				prefix += `"workspace":"/w",`
			}
			bad = append(bad, prefix+`"limit":`+limit+`}`)
		}
		for _, params := range bad {
			raw := logsRequestPayload(testInstance, method, params)
			if _, err := decodeFrame(raw); err == nil {
				t.Fatalf("decoded %s %s", method, params)
			}
			_, peer := inspectionClient(t, s, WorkspaceIndex)
			writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, params)))
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			writePeer(t, peer, framedPayload(raw))
			mustError(t, readPeer(t, peer), "", "protocol_error")
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("invalid request reached the host or registered a write")
	}
}

func TestWorkspaceIndexStrictResults(t *testing.T) {
	for field, value := range map[string]any{"workspaces": &ListWorkspacesResult{}, "sessions": &ListSessionsResult{}} {
		raw := mustEncode(t, Result{"a", value})
		if !bytes.Contains(raw, []byte(`"value":{"`+field+`":[],"truncated":false,"partial":false}`)) {
			t.Fatalf("wrong empty page: %s", raw[frameHeaderSize:])
		}
	}
	w := WorkspaceSummary{indexKey, "/工作区", testAt, 1}
	w2 := WorkspaceSummary{indexOther, "/other", testAt, 3}
	s := SessionSummary{TreeID: testTree, Title: strings.Repeat("😀", 64), UpdatedAt: testAt, HeadSeq: math.MaxInt64}
	s2 := SessionSummary{TreeID: otherTree, Title: "第二项", UpdatedAt: testAt, HeadSeq: 1}
	good := Result{"a", ListSessionsResult{Sessions: []SessionSummary{s, s2}, Truncated: true, Partial: true, NextAfterID: otherTree}}
	raw := mustEncode(t, good)
	if !bytes.Contains(raw, []byte(`"head_seq":"9223372036854775807"`)) || !reflect.DeepEqual(mustRead(t, bytes.NewReader(raw)), good) {
		t.Fatal("session page lost title or head sequence")
	}
	for _, v := range []any{
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{w2, w}},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{w, w}},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{{indexKey, "/w", testAt, 0}}},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{{indexKey, "/w", "2026-02-30T00:00:00Z", 1}}},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{{testTree, "/w", testAt, 1}}},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{w}, Truncated: true, NextAfterKey: indexOther},
		ListWorkspacesResult{Workspaces: []WorkspaceSummary{w}, NextAfterKey: indexKey},
		ListSessionsResult{Sessions: []SessionSummary{s2, s}},
		ListSessionsResult{Sessions: []SessionSummary{s, s}},
		ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, Title: "title", UpdatedAt: testAt, HeadSeq: 0}}},
		ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, Title: "title", UpdatedAt: "2026-01-01T00:00:00+00:00", HeadSeq: 1}}},
		ListSessionsResult{Sessions: []SessionSummary{{TreeID: strings.ToUpper(testTree), Title: "title", UpdatedAt: testAt, HeadSeq: 1}}},
		ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, Title: s.Title + "x", UpdatedAt: testAt, HeadSeq: 1}}},
		ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, Title: "line\nbreak", UpdatedAt: testAt, HeadSeq: 1}}},
		ListSessionsResult{Sessions: []SessionSummary{s}, Truncated: true},
		ListSessionsResult{Sessions: []SessionSummary{s}, Truncated: true, NextAfterID: otherTree},
		ListSessionsResult{Truncated: true, NextAfterID: testTree},
	} {
		requireRejectedFrame(t, Result{"a", v}, func(err error) bool { return err != nil })
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeFrame(fmt.Appendf(nil, `{"kind":"result","request_id":"a","value":%s}`, body)); err == nil {
			t.Fatalf("decoded invalid page %s", body)
		}
	}
	requireInvalidFrameUTF8(t, Result{"a", ListWorkspacesResult{Workspaces: []WorkspaceSummary{{indexKey, "\xff", testAt, 1}}}})
	requireInvalidFrameUTF8(t, Result{"a", ListSessionsResult{Sessions: []SessionSummary{{TreeID: testTree, Title: "\xff", UpdatedAt: testAt, HeadSeq: 1}}}})
	bad := []string{
		`"workspaces":null`, `"workspaces":[null]`, `"sessions":null`, `"sessions":[],"sessions":[]`,
		`"sessions":[],"next_after_id":""`, `"workspaces":[],"next_after_key":null`,
		`"sessions":[],"workspaces":[]`, `"sessions":[],"extra":true`,
		`"workspaces":[{"workspace_key":"` + indexKey + `","workspace":"/w","updated_at":"` + testAt + `"}]`,
	}
	entry := `"sessions":[{"tree_id":"` + testTree + `","title":"标题","updated_at":"` + testAt + `","head_seq":`
	for _, seq := range []string{`1`, `"01"`, `"-1"`, `"+1"`, `"9223372036854775808"`, `"1","title":"again"`, `"1","input":"private"`} {
		bad = append(bad, entry+seq+`}]`)
	}
	bad = append(bad, strings.Replace(entry, "标题", `\ud800`, 1)+`"1"}]`)
	for _, fields := range bad {
		if _, err := decodeFrame(fmt.Appendf(nil, `{"kind":"result","request_id":"a","value":{%s,"partial":false,"truncated":false}}`, fields)); err == nil {
			t.Fatalf("accepted %s", fields)
		}
	}
}

func TestWorkspaceIndexPagesReuseRequestID(t *testing.T) {
	var workspaces []WorkspaceSummary
	var sessions []SessionSummary
	for i := 1; i <= 51; i++ {
		workspaces = append(workspaces, WorkspaceSummary{fmt.Sprintf("%064x", i), fmt.Sprintf("/项目/%d", i), testAt, i})
		sessions = append(sessions, SessionSummary{TreeID: fmt.Sprintf("%032x", i), Title: fmt.Sprintf("会话 %d", i), UpdatedAt: testAt, HeadSeq: int64(i)})
	}
	for _, value := range []any{ListWorkspacesResult{Workspaces: workspaces}, ListSessionsResult{Sessions: sessions}} {
		requireRejectedFrame(t, Result{"a", value}, func(err error) bool { return err != nil })
	}
	wKey, tree := workspaces[49].WorkspaceKey, sessions[49].TreeID
	firstW := ListWorkspacesResult{Workspaces: workspaces[:50], Truncated: true, NextAfterKey: wKey}
	firstS := ListSessionsResult{Sessions: sessions[:50], Truncated: true, Partial: true, NextAfterID: tree}
	lastW := ListWorkspacesResult{Workspaces: workspaces[50:], Partial: true}
	lastS := ListSessionsResult{Sessions: sessions[50:]}
	h := &workspaceIndexTestHost{
		workspaces: func(_ context.Context, p ListWorkspacesParams) (ListWorkspacesResult, error) {
			if p.Limit != 50 {
				t.Errorf("workspace limit = %d", p.Limit)
			}
			switch p.AfterKey {
			case "":
				return firstW, nil
			case wKey:
				return lastW, nil
			default:
				return ListWorkspacesResult{Partial: true}, nil
			}
		},
		sessions: func(_ context.Context, p ListSessionsParams) (ListSessionsResult, error) {
			if p.Workspace == "/空项目" {
				return ListSessionsResult{Partial: true}, nil
			}
			if p.Workspace != "/项目" || p.Limit != 50 {
				t.Errorf("session request = %+v", p)
			}
			if p.AfterID == "" {
				return firstS, nil
			}
			return lastS, nil
		},
	}
	s := testServer(t, h, WorkspaceIndex)
	c, _ := inspectionClient(t, s, WorkspaceIndex)
	id := strings.Repeat("q", maxRequestID)
	for _, q := range []struct {
		method       string
		params, want any
	}{
		{ListWorkspaces, ListWorkspacesParams{}, firstW},
		{ListSessions, ListSessionsParams{Workspace: "/项目"}, firstS},
		{ListWorkspaces, ListWorkspacesParams{AfterKey: wKey}, lastW},
		{ListSessions, ListSessionsParams{Workspace: "/项目", AfterID: tree}, lastS},
		{ListSessions, ListSessionsParams{Workspace: "/空项目"}, ListSessionsResult{Sessions: []SessionSummary{}, Partial: true}},
		{ListWorkspaces, ListWorkspacesParams{AfterKey: workspaces[50].WorkspaceKey}, ListWorkspacesResult{Workspaces: []WorkspaceSummary{}, Partial: true}},
	} {
		sendClient(t, c, id, q.method, q.params)
		if got := mustClientRead(t, c); !reflect.DeepEqual(got, Result{id, q.want}) {
			t.Fatalf("wrong %s page: %#v", q.method, got)
		}
	}
	if h.calls.Load() != 6 || len(s.writes) != 0 {
		t.Fatalf("host calls = %d, write receipts = %d", h.calls.Load(), len(s.writes))
	}
}

func TestWorkspaceIndexChecksHostWindowAndStripsErrors(t *testing.T) {
	w := WorkspaceSummary{indexKey, "/work", testAt, 1}
	summary := SessionSummary{TreeID: testTree, Title: "标题", UpdatedAt: testAt, HeadSeq: 1}
	h := &workspaceIndexTestHost{
		workspaces: func(context.Context, ListWorkspacesParams) (ListWorkspacesResult, error) {
			return ListWorkspacesResult{Workspaces: []WorkspaceSummary{w}}, nil
		},
		sessions: func(context.Context, ListSessionsParams) (ListSessionsResult, error) {
			return ListSessionsResult{Sessions: []SessionSummary{summary, {TreeID: otherTree, Title: "标题", UpdatedAt: testAt, HeadSeq: 2}}}, nil
		},
	}
	s := testServer(t, h, WorkspaceIndex)
	c, _ := inspectionClient(t, s, WorkspaceIndex)
	sendClient(t, c, "a", ListWorkspaces, ListWorkspacesParams{AfterKey: indexKey})
	mustError(t, mustClientRead(t, c), "a", "invalid_result")
	sendClient(t, c, "b", ListSessions, ListSessionsParams{Workspace: "/work", Limit: 1})
	mustError(t, mustClientRead(t, c), "b", "invalid_result")

	for _, tc := range []struct {
		err  error
		code string
	}{
		{testRulesDetail{CommandError("storage_error"), "private"}, "storage_error"},
		{fmt.Errorf("private: %w", errInvalidWorkspace), "invalid_workspace"},
		{CommandError("core_closing"), "core_closing"},
		{CommandError("private"), "command_failed"},
		{errors.New("private"), "command_failed"},
	} {
		host := &workspaceIndexTestHost{sessions: func(context.Context, ListSessionsParams) (ListSessionsResult, error) {
			return ListSessionsResult{}, tc.err
		}}
		server := testServer(t, host, WorkspaceIndex, TurnRules)
		client, _ := inspectionClient(t, server, WorkspaceIndex, TurnRules)
		if err := client.ListSessions("read", ListSessionsParams{Workspace: "/work"}); err != nil {
			t.Fatal(err)
		}
		if got := mustClientRead(t, client); got != (Error{RequestID: "read", Code: tc.code}) {
			t.Fatalf("unsafe error: %#v", got)
		}
	}
}

func TestWorkspaceIndexReadsAreConnectionScoped(t *testing.T) {
	entered := make(chan struct{})
	stopped := make(chan error, 1)
	host := &workspaceIndexTestHost{workspaces: func(ctx context.Context, _ ListWorkspacesParams) (ListWorkspacesResult, error) {
		close(entered)
		<-ctx.Done()
		stopped <- ctx.Err()
		return ListWorkspacesResult{}, ctx.Err()
	}}
	s := testServer(t, host, WorkspaceIndex)
	c, _ := inspectionClient(t, s, WorkspaceIndex)
	if err := c.ListWorkspaces("read", ListWorkspacesParams{}); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, entered)
	mustPing(t, c)
	_ = c.Close()
	if err := awaitValue(t, stopped); err != context.Canceled || len(s.writes) != 0 {
		t.Fatalf("disconnect = %v, write receipts = %d", err, len(s.writes))
	}
}

func TestWorkspaceIndexCompleteFrameLimit(t *testing.T) {
	id := strings.Repeat("q", maxRequestID)
	page := ListWorkspacesResult{Truncated: true}
	for i := 1; i < WorkspaceIndexLimit; i++ {
		key := fmt.Sprintf("%064x", i)
		path := fmt.Sprintf("/工作区/%d/", i) + strings.Repeat("&", 3500)
		page.Workspaces = append(page.Workspaces, WorkspaceSummary{key, path, testAt, 1})
		page.NextAfterKey = key
	}
	frame := Result{id, page}
	page.Workspaces[0].Workspace += strings.Repeat("x", MaxPayloadBytes-len(mustEncode(t, frame)))
	if raw := mustEncode(t, frame); len(raw) != MaxPayloadBytes || !page.Matches(ListWorkspacesParams{}) {
		t.Fatalf("workspace page at the frame limit: %d bytes", len(raw))
	}
	page.Workspaces[0].Workspace += "x"
	requireRejectedFrame(t, frame, func(err error) bool { return errors.Is(err, ErrFrameSize) })
	body, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeFrame(append([]byte(`{"kind":"result",`), body[1:]...)); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("decoded over-budget workspace page: %v", err)
	}
}
