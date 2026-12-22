package localipc

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type supplementTestHost struct{ workflowControlTestHost }

func (h *supplementTestHost) WorkflowSupplement(p WorkflowSupplementParams) error {
	h.calls.Add(1)
	if p.ExpectedStateSeq != 9 {
		return testRulesDetail{CommandError(CodeWorkflowDecisionConflict), p.Input}
	}
	return nil
}

func TestWorkflowSupplementHostAndReceipts(t *testing.T) {
	p := WorkflowSupplementParams{Workspace: "/w", TreeID: testTree, ExpectedStateSeq: 9, Input: "private requirement"}
	// Hide just the embedded supplement method. The server must reject an
	// incomplete workflow group before advertising it to any client.
	missing := &struct {
		workflowControlTestHost
		WorkflowSupplement struct{}
	}{}
	if _, err := NewServer(testInstance, ModePersistent, []string{GroupWorkflows}, missing, ipcTestStore(t)); err == nil {
		t.Fatal("accepted a workflow host without supplement support")
	}

	h := &supplementTestHost{}
	s := testServer(t, h, GroupCore, GroupWorkflows)
	var c *Client
	for range 2 {
		c, _ = inspectionClient(t, s, GroupCore, GroupWorkflows)
		sendClient(t, c, "first", WorkflowSupplement, p)
		if got := mustClientRead(t, c); got != (Result{RequestID: "first", Value: Empty{}}) {
			t.Fatalf("unexpected supplement receipt: %T", got)
		}
	}
	p.Input += "!"
	sendClient(t, c, "first", WorkflowSupplement, p)
	mustError(t, mustClientRead(t, c), "first", CodeRequestIdConflict)
	p.ExpectedStateSeq++
	sendClient(t, c, "second", WorkflowSupplement, p)
	mustError(t, mustClientRead(t, c), "second", CodeWorkflowDecisionConflict)
	r := storedWrite(t, s, "second")
	if h.calls.Load() != 2 || len(r.bytes) > maxReceiptBytes || bytes.Contains(r.bytes, []byte("private")) || r.detailedBytes != nil {
		t.Fatal("supplement duplicated or leaked its body")
	}
	query := GetCommandReceiptParams{OriginInstance: testInstance, RequestID: "first", Method: WorkflowSupplement}
	sendClient(t, c, "query", GetCommandReceipt, query)
	receipt := mustClientRead(t, c).(Result).Value.(GetCommandReceiptResult).CommandReceipt
	if receipt.State != "done" || receipt.Reply != string(storedWrite(t, s, "first").bytes[frameHeaderSize:]) {
		t.Fatal("lost original receipt")
	}
}

func TestWorkflowSupplementStrictInput(t *testing.T) {
	const common = `{"workspace":"/w","tree_id":"` + testTree + `","expected_state_seq":"9007199254740993","input":`
	for _, tail := range []string{`null`, `""`, `" \t"`, `"x\u0000"`, `"\ud800"`, `"ok","input":"repeat"`,
		`"ok","pending_id":"` + otherTree + `"`, `"ok","prompt_language":"zh"`, `"ok","args":{}`} {
		if _, err := decodeWorkflowControlParams(WorkflowSupplement, []byte(common+tail+"}")); err == nil {
			t.Errorf("accepted %s", tail)
		}
	}
	for _, seq := range []string{`0`, `"0"`, `"01"`, `"9223372036854775808"`} {
		raw := strings.Replace(common, `"9007199254740993"`, seq, 1) + `"text"}`
		if _, err := decodeWorkflowControlParams(WorkflowSupplement, []byte(raw)); err == nil {
			t.Errorf("accepted sequence %s", seq)
		}
	}
	p := WorkflowSupplementParams{Workspace: "/w", TreeID: testTree, ExpectedStateSeq: 9007199254740993,
		Input: strings.Repeat("🌟", workflow.MaxPublicationBytes/4)}
	r := Request{InstanceID: testInstance, RequestID: "write", Method: WorkflowSupplement, Params: p}
	if got, err := ReadFrame(bytes.NewReader(mustEncode(t, r))); err != nil || got.(Request).Params != p {
		t.Fatalf("lost input or sequence: %v", err)
	}
	for _, input := range []string{p.Input + "a", "\xff"} {
		p.Input = input
		r.Params = p
		if _, err := EncodeFrame(r); err == nil {
			t.Fatal("accepted oversized or invalid UTF-8")
		}
	}
}

func TestWorkflowAcceptanceFrames(t *testing.T) {
	state := &WorkflowState{StrictAcceptance: true, CompleteRequested: true, TotalAttempts: 3, FollowupAttempts: 1,
		Acceptance: &WorkflowAcceptance{Verified: 1, Unverified: 1, AcceptedGaps: true}}
	items := []WorkflowItem{{Key: "state", State: state}}
	page := WorkflowPage{TreeID: testTree, HeadSeq: 9, StateSeq: 9, Items: items}
	delta := WorkflowDelta{TreeID: testTree, PrevStateSeq: 8, StateSeq: 9, Changes: items}
	for _, frame := range []Frame{Result{"read", WorkflowViewResult{page}}, WorkflowDeltaFrame{"watch", delta}} {
		requireFrameRoundTrip(t, frame, frame)
		raw := mustEncode(t, frame)[frameHeaderSize:]
		for _, pair := range [][2]string{
			{`"verified":1,`, ""}, {`"verified":1`, `"verified":-1`}, {`"verified":1`, `"verified":1,"basis":"private"`},
			{`"unverified":1`, `"unverified":0`}, {`"failed":0`, `"failed":1`}, {`"failed":0`, `"failed":"0"`},
			{`"complete_requested":true`, `"complete_requested":false`}, {`"strict_acceptance":true`, `"strict_acceptance":false`},
			{`"accepted_gaps":true`, `"accepted_gaps":false`},
			{`"followup_attempts":1`, `"followup_attempts":0`}, {`"followup_attempts":1`, `"followup_attempts":3`},
		} {
			if _, err := decodeFrame(bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)); err == nil {
				t.Errorf("accepted invalid acceptance state %s", pair[1])
			}
		}
	}
	state.CompleteRequested, state.Completed, state.StrictAcceptance = false, true, false
	state.Acceptance = &WorkflowAcceptance{Unverified: 1, Failed: 1}
	mustEncode(t, WorkflowDeltaFrame{"watch", delta})
	for _, reason := range []string{"supervisor_request", "write_unconfirmed"} {
		delta.Changes = []WorkflowItem{{Key: "pending", Pending: &WorkflowPending{
			Kind: "needs_decision", PendingID: otherTree, RunID: testInstance, Reason: reason, Actions: []string{"continue", "terminate"},
		}}}
		mustEncode(t, WorkflowDeltaFrame{"watch", delta})
	}
}

func TestWorkflowSupplementStateFrames(t *testing.T) {
	state := &WorkflowState{CanSupplement: true, PendingRequirements: 2, RequirementsSeq: 9007199254740993}
	items := []WorkflowItem{{Key: "state", State: state}}
	page := WorkflowPage{TreeID: testTree, HeadSeq: state.RequirementsSeq, StateSeq: state.RequirementsSeq, Items: items}
	delta := WorkflowDelta{TreeID: testTree, PrevStateSeq: 8, StateSeq: page.StateSeq, Changes: items}
	for _, frame := range []Frame{Result{"read", WorkflowViewResult{page}}, WorkflowDeltaFrame{"watch", delta}} {
		raw := mustEncode(t, frame)[frameHeaderSize:]
		const marker = `"requirements_seq":"9007199254740993"`
		if !bytes.Contains(raw, []byte(marker)) {
			t.Fatal("non-canonical requirements sequence")
		}
		for _, pair := range [][2]string{{marker, `"requirements_seq":"01"`}, {marker, `"requirements_seq":1`},
			{marker, `"requirements_seq":"9007199254740994"`}, {marker, `"input":"private"`}, {marker, `"requirements_seq":"0"`},
			{`"can_supplement":true`, `"can_supplement":false`}, {`"pending_requirements":2`, `"pending_requirements":0`},
			{`"pending_requirements":2`, `"pending_requirements":-1`}, {`"can_complete":false`, `"can_complete":true`},
			{`"completed":false`, `"completed":true`}, {`"complete_requested":false`, `"complete_requested":true`},
			{`"terminated":false`, `"terminated":true`}} {
			if _, err := decodeFrame(bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)); err == nil {
				t.Errorf("accepted invalid supplement state %s", pair[1])
			}
		}
	}
	state.CanSupplement = false
	state.Terminated = true
	mustEncode(t, WorkflowDeltaFrame{"watch", delta})
	state.Terminated = false
	delta.Changes = append([]WorkflowItem{{Key: "pending", Pending: &WorkflowPending{
		Kind: "lost_run", PendingID: otherTree, RunID: testInstance, Actions: []string{"resolve_run"},
	}}}, items...)
	mustEncode(t, WorkflowDeltaFrame{"watch", delta})
	state.CanSupplement = true
	if _, err := EncodeFrame(WorkflowDeltaFrame{"watch", delta}); err == nil {
		t.Fatal("supplement offered while lease is lost")
	}
}
