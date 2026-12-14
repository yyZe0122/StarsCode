package localipc

import (
	"bytes"
	"strings"
	"testing"
)

type workflowControlTestHost struct{ workflowStartTestHost }

func (h *workflowControlTestHost) WorkflowDecide(p WorkflowDecideParams) error {
	h.calls.Add(1)
	return testRulesDetail{CommandError("workflow_decision_conflict"), p.Args.Input}
}

func (h *workflowControlTestHost) WorkflowResolveRun(WorkflowResolveRunParams) error {
	h.calls.Add(1)
	return nil
}

func TestWorkflowControlGatesAndReceipts(t *testing.T) {
	if _, err := NewServer(testInstance, []string{WorkflowsControl}, &workflowStartTestHost{}); err == nil {
		t.Fatal("accepted a start-only host")
	}
	h := &workflowControlTestHost{}
	s := testServer(t, h, WorkflowsControl, WorkflowsRun, WorkflowsManage, DiagnosticsLogs, TurnRules)
	for _, hello := range []Hello{
		{1, 6, []string{WorkflowsControl}}, {1, 7, []string{WorkflowsRun, WorkflowsManage}}, {1, 7, []string{DiagnosticsLogs}},
	} {
		peer, _ := startPeer(t, s, nil)
		c, err := NewClient(peer, hello)
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{WorkflowDecide, WorkflowResolveRun} {
			if c.Send("a", method, nil) != (Error{RequestID: "a", Code: "unsupported_command"}) {
				t.Fatal("control capability bypassed")
			}
			sendConfigRaw(t, peer, otherTree, method, "null")
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			sendConfigRaw(t, peer, testInstance, method, "null")
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
	}
	_, peer := inspectionClient(t, s, WorkflowsControl)
	sendConfigRaw(t, peer, testInstance, WorkflowDecide, "null")
	mustError(t, readPeer(t, peer), "", "protocol_error")
	if len(s.writes) != 0 || h.calls.Load() != 0 {
		t.Fatal("rejected control reached the host or receipt table")
	}
	p := WorkflowDecideParams{Workspace: "/w", TreeID: testTree, PendingID: otherTree, ExpectedStateSeq: 12,
		Action: "amend", Args: WorkflowDecisionArgs{NodeID: "star", Input: "private text"}}
	want := Error{RequestID: "same", Code: "workflow_decision_conflict"}
	for range 2 {
		c, peer := inspectionClient(t, s, WorkflowsControl, TurnRules)
		sendClient(t, c, "same", WorkflowDecide, p)
		if got := readPeer(t, peer); got != want {
			t.Fatalf("unsafe decision error: %#v", got)
		}
	}
	c, _ := inspectionClient(t, s, WorkflowsControl)
	p.Args.Input += "x"
	sendClient(t, c, "same", WorkflowDecide, p)
	mustError(t, mustClientRead(t, c), "same", "request_id_conflict")
	r := s.writes["same"]
	if h.calls.Load() != 1 || len(r.bytes) > maxReceiptBytes || !bytes.Equal(r.bytes, mustEncode(t, want)) || r.detailedBytes != nil {
		t.Fatal("repeated decision or unsafe retained receipt")
	}
}

func TestWorkflowControlStrictParams(t *testing.T) {
	const common = `{"workspace":"/w","tree_id":"` + testTree + `","pending_id":"` + otherTree + `","expected_state_seq":"9007199254740993",`
	const decide = common + `"action":"amend","args":`
	const resolve = common + `"run_id":"` + testInstance + `","state":"failed","confirmed":true}`
	for _, fields := range []string{
		`"action":"continue","args":{"node_id":""}`, `"action":"terminate","args":null`,
		`"action":"redirect","args":{"node_id":"n","edge_id":"e","review_seq":"1"}`,
		`"action":"redirect","args":{"edge_id":"e","review_seq":"01"}`,
		`"action":"redirect","args":{"edge_id":"e","review_seq":1}`,
		`"action":"amend","args":{"node_id":"n","input":"x","input_sha256":"hash","input_bytes":1}`,
		`"action":"amend","args":{"input":"x"}`, `"action":"amend","args":{"node_id":"n","model":"bare"}`,
		`"action":"amend","args":{"max_total_attempts":1025}`, `"action":"amend","args":{"max_retries":{"p":9}}`,
		`"action":"amend","args":{"max_retries":{"p":1,"\u0070":2}}`, `"action":"amend","args":{"max_reworks":{"e":null}}`,
	} {
		if _, err := decodeWorkflowControlParams(WorkflowDecide, []byte(common+fields+"}")); err == nil {
			t.Fatalf("accepted %s", fields)
		}
	}
	for _, raw := range []string{
		strings.Replace(resolve, "true", "false", 1), strings.Replace(resolve, "failed", "completed", 1),
		strings.Replace(resolve, otherTree, strings.ToUpper(otherTree), 1), strings.Replace(resolve, "9007199254740993", "01", 1),
		strings.Replace(resolve, `"confirmed"`, `"input":"x","confirmed"`, 1),
	} {
		if _, err := decodeWorkflowControlParams(WorkflowResolveRun, []byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{
		decide + `{"max_total_attempts":1024,"max_retries":{"p":8},"max_reworks":{"e":8}}}`,
		common + `"action":"redirect","args":{"edge_id":"e","review_seq":"2"}}`,
		common + `"action":"redirect","args":{"node_id":"p"}}`, common + `"action":"continue","args":{}}`,
		common + `"action":"terminate","args":{}}`,
	} {
		if p, err := decodeWorkflowControlParams(WorkflowDecide, []byte(raw)); err != nil || p.(WorkflowDecideParams).ExpectedStateSeq != 9007199254740993 {
			t.Fatalf("lost decision: %s", raw)
		}
	}
}
