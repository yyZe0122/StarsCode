package localipc

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowStartTestHost struct {
	workflowTestHost
	failure error
}

func workflowStartTarget() WorkflowStartParams {
	return WorkflowStartParams{
		Workspace: "/目录", Ref: workflow.Ref{Scope: driver.ProjectScope, WorkflowID: "demo", Revision: indexKey},
		Input: " 任务🌟 ",
	}
}

func (h *workflowStartTestHost) WorkflowStart(p WorkflowStartParams) (StartTurnResult, error) {
	h.calls.Add(1)
	want := workflowStartTarget()
	want.NoProfileCandidates = true
	if p != want {
		return StartTurnResult{}, CommandError("invalid_input")
	}
	return StartTurnResult{TreeID: testTree, RunID: otherTree}, h.failure
}

func TestWorkflowStartIndependentGates(t *testing.T) {
	if _, err := NewServer(testInstance, []string{WorkflowsRun}, &workflowTestHost{}); err == nil {
		t.Fatal("advertised workflow start with only a template host")
	}
	all := []string{WorkflowsRun, WorkflowsUse, DiagnosticsLogs}
	for _, tc := range []struct {
		minor               uint32
		server, offer, want []string
	}{
		{6, all, all, nil},
		{7, all, []string{WorkflowsUse}, []string{WorkflowsUse}},
		{7, []string{WorkflowsUse}, all, []string{WorkflowsUse}},
		{7, all, []string{DiagnosticsLogs}, []string{DiagnosticsLogs}},
	} {
		h := &workflowStartTestHost{}
		s := testServer(t, h, tc.server...)
		peer, _ := startPeer(t, s, nil)
		wire := &byteCountingConn{Conn: peer}
		c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
		if err != nil || !slices.Equal(c.Negotiated().Capabilities, tc.want) {
			t.Fatalf("unexpected negotiation: %v", err)
		}
		before := wire.written
		if c.Send("a", WorkflowStart, nil) != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
			t.Fatal("ungated workflow start")
		}
		sendConfigRaw(t, peer, otherTree, WorkflowStart, "null")
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, WorkflowStart, `{"input":0,"input":1}`)
		mustError(t, readPeer(t, peer), "a", "unsupported_command")
		mustPing(t, c)
		if h.calls.Load() != 0 || len(s.writes) != 0 {
			t.Fatal("rejected request reached the host or write table")
		}
	}
}

func TestWorkflowStartStrictParams(t *testing.T) {
	p := workflowStartTarget()
	req := Request{testInstance, "a", WorkflowStart, &p}
	raw := mustEncode(t, req)
	if got := mustRead(t, bytes.NewReader(raw)).(Request); got.Method != "workflow_start" || got.Params != p {
		t.Fatal("lost exact workflow reference or input")
	}
	mapped := p
	mapped.Ref.WorkflowID = "../demo"
	frame := Request{testInstance, "a", WorkflowStart, mapped}
	requireFrameRoundTrip(t, frame, frame)
	for _, field := range []*string{&p.Input, &p.Workspace, &p.Ref.WorkflowID, &p.Ref.Revision} {
		*field = "\xff"
		requireInvalidFrameUTF8(t, req)
		p = workflowStartTarget()
	}
	p.Input += strings.Repeat("x", MaxPayloadBytes+frameHeaderSize-len(raw))
	if len(mustEncode(t, req)) != MaxPayloadBytes+frameHeaderSize {
		t.Fatal("incorrect request boundary")
	}
	p.Input += "x"
	if _, err := EncodeFrame(req); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("oversized request: %v", err)
	}

	h := &workflowStartTestHost{}
	s := testServer(t, h, WorkflowsRun)
	const prefix = `{"workspace":"/w","workflow_ref":{"scope":"project","workflow_id":"demo","revision":"` + indexKey + `"}`
	const valid = prefix + `,"input":"task"}`
	for _, bad := range []string{
		prefix + "}", prefix + `,"input":null}`, prefix + `,"input":"a","\u0069nput":"b"}`,
		prefix + `,"input":"task","session_id":"s"}`, prefix + `,"input":"\ud800"}`,
		strings.Replace(valid, "/w", `\udfff`, 1), strings.Replace(valid, "/w", `\u0000`, 1),
		strings.Replace(valid, indexKey, "absent", 1), strings.Replace(valid, "demo", `../demo\u0000`, 1),
		strings.Replace(valid, "project", "unknown", 1), strings.Replace(valid, `"scope"`, `"scope":"global","scope"`, 1),
	} {
		_, peer := inspectionClient(t, s, WorkflowsRun)
		sendConfigRaw(t, peer, otherTree, WorkflowStart, bad)
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		sendConfigRaw(t, peer, testInstance, WorkflowStart, bad)
		mustError(t, readPeer(t, peer), "", "protocol_error")
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("invalid start executed or retained")
	}
}

func TestWorkflowStartSharesWriteReceipts(t *testing.T) {
	h := &workflowStartTestHost{}
	s := testServer(t, h, WorkflowsRun, WorkflowsUse)
	c, _ := inspectionClient(t, s, WorkflowsRun)
	if c.Send("same", WorkflowPreflight, nil) != (Error{RequestID: "same", Code: "unsupported_command"}) {
		t.Fatal("workflows_run granted workflows_use")
	}
	p := workflowStartTarget()
	sendClient(t, c, "same", WorkflowStart, &p)
	want := Result{"same", StartTurnResult{testTree, otherTree}}
	if got := mustClientRead(t, c); got != want {
		t.Fatalf("wrong start result: %#v", got)
	}
	c, _ = inspectionClient(t, s, WorkflowsRun)
	variants := []WorkflowStartParams{p, p, p, p, p}
	variants[0].Workspace += "x"
	variants[1].Input += "x"
	variants[2].Ref.Scope = driver.GlobalScope
	variants[3].Ref.WorkflowID = "other"
	variants[4].Ref.Revision = indexOther
	for _, changed := range variants {
		sendClient(t, c, "same", WorkflowStart, changed)
		mustError(t, mustClientRead(t, c), "same", "request_id_conflict")
	}
	sendClient(t, c, "same", methodStartTurn, StartTurnParams{Workspace: p.Workspace, Input: p.Input})
	mustError(t, mustClientRead(t, c), "same", "request_id_conflict")
	sendClient(t, c, "same", WorkflowStart, p)
	if got := mustClientRead(t, c); got != want || h.calls.Load() != 1 || len(s.writes) != 1 ||
		!bytes.Equal(s.writes["same"].bytes, mustEncode(t, want)) {
		t.Fatal("workflow start did not share the retained receipt")
	}
}

func TestWorkflowStartRetainsOnlyCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("private: %w", workflow.ErrConflict), "workflow_conflict"},
		{&workflow.ValidationError{Field: "node_id", Reason: "duplicate node"}, "workflow_invalid"},
		{driver.ProfileConflict, "profile_conflict"}, {driver.ApprovalUnavailable, "approval_unavailable"},
		{driver.ModalityUnsupported, "modality_unsupported"}, {driver.PermissionUnsupported, "permission_unsupported"},
		{testRulesDetail{CommandError("rules_error"), "/private/marker"}, "rules_error"},
		{CommandError("private-marker"), "command_failed"},
	} {
		h := &workflowStartTestHost{failure: tc.err}
		s := testServer(t, h, WorkflowsRun, TurnRules)
		for range 2 {
			c, peer := inspectionClient(t, s, WorkflowsRun, TurnRules)
			sendClient(t, c, "same", WorkflowStart, workflowStartTarget())
			if got := readPeer(t, peer); got != (Error{RequestID: "same", Code: tc.code}) {
				t.Fatalf("unsafe start failure: %#v", got)
			}
		}
		if r := s.writes["same"]; h.calls.Load() != 1 || len(r.bytes) > maxReceiptBytes || r.detailedBytes != nil {
			t.Fatal("repeated start or unsafe retained receipt")
		}
	}
}
