package localipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
)

type taskCancelTestHost struct {
	rulesTestHost
	logsHost
	cancel func(CancelTaskParams) error
}

func (h *taskCancelTestHost) CancelTask(p CancelTaskParams) error {
	h.calls.Add(1)
	if h.cancel != nil {
		return h.cancel(p)
	}
	return nil
}

func TestTaskCancelNegotiationBeforeParams(t *testing.T) {
	if s, err := NewServer(testInstance, []string{TaskCancel}, &fakeHost{}); err == nil || s != nil {
		t.Fatal("advertised task_cancel without a host")
	}
	cli := []string{"tree", TurnSelection, TurnRules, HumanInteractions, LatestRoot}
	tui := []string{"tree", RootView, LatestRoot, ListRoots, TurnSelection, HumanInteractions, TurnHandoff, RootHistory}
	old := sortedCapabilities(slices.Concat(cli, tui))
	all := append(slices.Clone(old), TaskCancel, DiagnosticsLogs)
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
	}{
		{"CLI", 6, all, cli, cli},
		{"old minor", 6, all, all, append(slices.Clone(cli), TurnHandoff)},
		{"TUI", 7, all, tui, tui},
		{"old Core", 7, old, all, old},
		{"logs only", 7, all, []string{DiagnosticsLogs}, []string{DiagnosticsLogs}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The optional query hosts are only needed for the original handshakes.
			h := &struct {
				taskCancelTestHost
				latestRootHost
				rootViewHost
				listRootsHost
				rootHistoryHost
				handoffHost
			}{}
			s := testServer(t, h, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			if ack := c.Negotiated(); ack.Major != 1 || ack.Minor != tc.minor || ack.InstanceID != testInstance ||
				!slices.Equal(ack.Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("unexpected negotiation: %+v", ack)
			}
			before := wire.written
			if err := c.Send("a", CancelTask, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
				t.Fatalf("ungated client send: %v, wrote %d bytes", err, wire.written-before)
			}
			for _, raw := range []string{"", "null", "[]", `{"task_id":1,"task_id":2}`} {
				writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, CancelTask, raw)))
				mustError(t, readPeer(t, peer), "a", "instance_changed")
				writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, CancelTask, raw)))
				mustError(t, readPeer(t, peer), "a", "unsupported_command")
			}
			mustPing(t, c)
			if h.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejected cancellation reached the host or registered a write")
			}
		})
	}

	_, c, err := handshakeWithTestPeer(t, Hello{Major: 1, Minor: 7, Capabilities: []string{TaskCancel}},
		mustEncode(t, HelloAck{Major: 1, Minor: 6, InstanceID: testInstance, Capabilities: []string{TaskCancel}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Negotiated().Capabilities) != 0 || c.Send("a", CancelTask, nil) != (Error{RequestID: "a", Code: "unsupported_command"}) {
		t.Fatal("an older peer echoed task_cancel")
	}
}

func TestCancelTaskStrictWire(t *testing.T) {
	p := CancelTaskParams{Workspace: "/目录", TreeID: testTree, RunID: testInstance, TaskID: otherTree, AdmissionSeq: math.MaxInt64}
	req := Request{InstanceID: testInstance, RequestID: "a", Method: CancelTask, Params: &p}
	raw := mustEncode(t, req)
	if got := mustRead(t, bytes.NewReader(raw)).(Request); got.Method != "cancel_task" || got.Params != p ||
		!bytes.Contains(raw, []byte(`"admission_seq":"9223372036854775807"`)) {
		t.Fatalf("lost admission identity: %#v", got)
	}
	p.Workspace = "\xff"
	requireInvalidFrameUTF8(t, req)
	for _, params := range []any{(*CancelTaskParams)(nil), RunParams{}, json.RawMessage(`{}`)} {
		req.Params = params
		requireRejectedFrame(t, req, func(err error) bool { return err != nil })
	}

	h := &taskCancelTestHost{}
	s := testServer(t, h, TaskCancel)
	fields := fmt.Sprintf(`"workspace":"/目录","tree_id":%q,"run_id":%q,"task_id":%q`, testTree, testInstance, otherTree)
	valid := `{` + fields + `,"admission_seq":"1"}`
	bad := []string{"", "null", "[]", "{}", `{` + fields + `}`,
		`{` + fields + `,"admission_seq":"1","admission_seq":"2"}`,
		`{` + fields + `,"admission_seq":"1","extra":true}`,
		strings.Replace(valid, "workspace", "Workspace", 1),
		strings.Replace(valid, "/目录", `\ud800`, 1),
		strings.Replace(valid, "/目录", "", 1),
		strings.Replace(valid, testTree, "short", 1),
		strings.Replace(valid, testInstance, "", 1),
		strings.Replace(valid, otherTree, strings.ToUpper(otherTree), 1),
	}
	for _, seq := range []string{"1", "null", `""`, `"0"`, `"01"`, `"-1"`, `"+1"`, `" 1"`, `"9223372036854775808"`} {
		bad = append(bad, `{`+fields+`,"admission_seq":`+seq+`}`)
	}
	for _, params := range bad {
		raw := framedPayload(logsRequestPayload(testInstance, CancelTask, params))
		if got, err := ReadFrame(bytes.NewReader(raw)); got != nil || err == nil {
			t.Fatalf("accepted malformed cancel_task: %q", params)
		}
		_, peer := inspectionClient(t, s, TaskCancel)
		writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, CancelTask, params)))
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		writePeer(t, peer, raw)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("malformed cancellation reached the host or registered a write")
	}
}

func TestCancelTaskSharesPendingAndCompletedWrite(t *testing.T) {
	entered := make(chan CancelTaskParams, 1)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	h := &taskCancelTestHost{}
	h.cancel = func(p CancelTaskParams) error {
		if h.calls.Load() > 1 {
			return CommandError("not_found")
		}
		entered <- p
		<-release
		return nil
	}
	s := testServer(t, h, "task_cancel", DiagnosticsLogs)
	first, _ := inspectionClient(t, s, TaskCancel)
	id := strings.Repeat("a", maxRequestID)
	p := CancelTaskParams{Workspace: "/目录", TreeID: testTree, RunID: testInstance, TaskID: otherTree, AdmissionSeq: 9}
	sendClient(t, first, id, CancelTask, p)
	if got := awaitValue(t, entered); got != p {
		t.Fatalf("host received %+v", got)
	}
	_ = first.Close()
	retry, peer := inspectionClient(t, s, TaskCancel, DiagnosticsLogs)
	sendConfigRaw(t, peer, testInstance, LogsQuery, "null")
	mustError(t, readPeer(t, peer), "a", "diagnostics_connection_required")
	sendClient(t, retry, id, CancelTask, &p)
	mustPing(t, retry)
	for _, changed := range []CancelTaskParams{
		{"/other", p.TreeID, p.RunID, p.TaskID, p.AdmissionSeq},
		{p.Workspace, otherTree, p.RunID, p.TaskID, p.AdmissionSeq},
		{p.Workspace, p.TreeID, otherTree, p.TaskID, p.AdmissionSeq},
		{p.Workspace, p.TreeID, p.RunID, testTree, p.AdmissionSeq},
		{p.Workspace, p.TreeID, p.RunID, p.TaskID, p.AdmissionSeq + 1},
	} {
		sendClient(t, retry, id, CancelTask, changed)
		mustError(t, mustClientRead(t, retry), id, "request_id_conflict")
	}
	sendClient(t, retry, id, methodCancelRun, RunParams{p.TreeID, p.RunID})
	mustError(t, mustClientRead(t, retry), id, "request_id_conflict")
	finish()
	want := Result{RequestID: id, Value: Empty{}}
	if got := mustClientRead(t, retry); got != want {
		t.Fatalf("pending retry got %#v", got)
	}
	sendClient(t, retry, "fresh", CancelTask, p)
	mustError(t, mustClientRead(t, retry), "fresh", "not_found")
	again, _ := inspectionClient(t, s, TaskCancel)
	sendClient(t, again, id, CancelTask, p)
	if got := mustClientRead(t, again); got != want || h.calls.Load() != 2 || len(s.writes) != 2 {
		t.Fatalf("completed retry got %#v, calls = %d", got, h.calls.Load())
	}
	r := s.writes[id]
	if len(r.bytes) > 1024 || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil {
		t.Fatal("invalid retained cancellation receipt")
	}
}

func TestCancelTaskRootAndPrivateFailures(t *testing.T) {
	const secret = "private-marker"
	p := CancelTaskParams{Workspace: "/目录", TreeID: testTree, RunID: testInstance, TaskID: testTree, AdmissionSeq: 1}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{testRulesDetail{CommandError("not_found"), secret}, "not_found"},
		{fmt.Errorf("%w: %s", errInvalidWorkspace, secret), "invalid_workspace"},
		{CommandError("core_closing"), "core_closing"},
		{CommandError("storage_error"), "storage_error"},
		{CommandError(secret), "command_failed"},
		{errors.New(secret), "command_failed"},
	} {
		h := &taskCancelTestHost{cancel: func(got CancelTaskParams) error {
			if got != p {
				t.Errorf("root identity changed: %+v", got)
			}
			return tc.err
		}}
		s := testServer(t, h, TaskCancel, TurnRules)
		id := strings.Repeat("r", maxRequestID)
		want := Error{RequestID: id, Code: tc.code}
		for _, caps := range [][]string{{TaskCancel}, {TaskCancel, TurnRules}} {
			c, _ := inspectionClient(t, s, caps...)
			sendClient(t, c, id, CancelTask, p)
			if got := mustClientRead(t, c); got != want {
				t.Fatalf("unsafe cancellation error: %#v", got)
			}
		}
		r := s.writes[id]
		if h.calls.Load() != 1 || len(r.bytes) > 1024 || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil {
			t.Fatal("duplicated call or unsafe retained failure")
		}
	}
}
