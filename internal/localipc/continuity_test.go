package localipc

import (
	"fmt"
	"strings"
	"testing"
)

func continuityFixture() HandoffContinuity {
	allowed := Capability{State: "allowed", Reason: "supported"}
	return HandoffContinuity{
		Resume:      Capability{State: "conditional", Reason: "acp_resume_required", Conditions: []string{"acp_resume_required"}},
		TextContext: allowed, DeliveryReceipt: allowed,
		ProgressProof:     Capability{State: "blocked", Reason: "progress_proof_unsupported"},
		StructuredHistory: Capability{State: "blocked", Reason: "structured_history_unsupported"},
		ContextRecall:     Capability{State: "blocked", Reason: "context_recall_unsupported"},
	}
}

func TestContinuityStrictWire(t *testing.T) {
	for _, raw := range []string{`{}`, `{"version":2}`, `{"Version":1}`, `{"version":"1"}`, `{"version":1,"version":1}`, `{"version":1,"other":true}`} {
		for _, frame := range []string{
			fmt.Sprintf(`{"kind":"request","request_id":"a","instance_id":%q,"method":"handoff_capabilities","params":%s}`, testInstance, raw),
			fmt.Sprintf(`{"kind":"result","request_id":"a","value":%s}`, raw),
		} {
			if decoded, err := decodeFrame([]byte(frame)); err == nil {
				if result, ok := decoded.(Result); ok && result.Value == (Empty{}) {
					continue // A legal result for a different request.
				}
				t.Fatalf("accepted %s", frame)
			}
		}
	}
	v := continuityFixture()
	allowed := v.TextContext
	page := ConfigCatalogResult{Catalog: CatalogPage{View: "saved", Basis: "saved", Items: []CatalogItem{{
		Capabilities: CatalogCapabilities{Root: allowed, Resume: v.Resume, Handoff: allowed, Continuity: &v},
	}}}}
	raw := string(mustEncode(t, Result{RequestID: "catalog", Value: page})[frameHeaderSize:])
	for _, change := range [][2]string{
		{`"continuity":{`, `"continuity":{"extra":{},`},
		{`"continuity":{`, `"continuity":null,"continuity":{`},
		{`"context_recall":`, `"Context_recall":`},
		{`"delivery_receipt":{"state":"allowed","reason":"supported"}`, `"delivery_receipt":{"state":"allowed","reason":"delivery_receipt_unsupported"}`},
		{`"reason":"progress_proof_unsupported"`, `"reason":"supported"`},
		{`"conditions":["acp_resume_required"]`, `"conditions":[]`},
		{`"conditions":["acp_resume_required"]`, `"conditions":["unknown"]`},
		{`"resume":{"state":"conditional"`, `"resume":{"state":"blocked"`},
		{`"handoff":{"state":"allowed","reason":"supported"}`, `"handoff":{"state":"blocked","reason":"handoff_unsupported"}`},
		{`"text_context":{`, `"text_context":{"state":"allowed",`},
	} {
		bad := strings.Replace(raw, change[0], change[1], 1)
		if _, err := decodeFrame([]byte(bad)); bad == raw || err == nil {
			t.Errorf("did not reject %s", change[1])
		}
	}
	preview := sharedTestPreview()
	preview.Plan.Reason = CodeResumeUnavailable
	for _, detail := range []*HandoffContinuity{nil, &v} {
		preview.Continuity = detail
		if _, err := EncodeFrame(Result{RequestID: "a", Value: preview}); err == nil {
			t.Fatal("resume_unavailable without a blocked resume")
		}
	}
	v.Resume = Capability{State: "blocked", Reason: CodeResumeUnavailable}
	mustEncode(t, Result{RequestID: "a", Value: preview})
	v.DeliveryReceipt = Capability{State: "blocked", Reason: "delivery_receipt_unsupported"}
	if _, err := EncodeFrame(Result{RequestID: "a", Value: preview}); err == nil {
		t.Fatal("accepted handoff without a receipt")
	}
}

func TestNegotiatedHandoffPreviewTarget(t *testing.T) {
	for _, tc := range []struct {
		name, driver, action, reason string
		sameModel, ref, valid        bool
	}{
		{"restricted", "codex", "", "", false, false, true},
		{"restricted with ref", "codex", "", "", false, true, false},
		{"open", "codex", "open", "", false, false, true},
		{"open with ref", "codex", "open", "", false, true, false},
		{"resume", "codex", "resume", "", false, true, true},
		{"resume without ref", "codex", "resume", "", false, false, false},
		{"replacement with ref", "codex", "replace", CodeContextWithdrawn, true, true, false},
		{"withdrawn", "native", "replace", CodeContextWithdrawn, true, false, true},
		{"unavailable", "acp", "replace", CodeResumeUnavailable, true, false, true},
		{"unverified history", "codex", "replace", CodeHandoffHistoryUnverified, true, false, true},
		{"non-Codex history", "acp", "replace", CodeHandoffHistoryUnverified, true, false, false},
		{"same unsupported", "acp", "replace", CodeResumeUnsupported, true, false, false},
		{"same missing", "codex", "replace", "resume_point_missing", true, false, false},
		{"same failed proof", "codex", "replace", CodeHandoffResumeUnverified, true, false, false},
		{"different unsupported", "acp", "replace", CodeResumeUnsupported, false, false, true},
		{"different missing", "codex", "replace", "resume_point_missing", false, false, true},
		{"native unsupported", "native", "replace", CodeResumeUnsupported, false, false, false},
		{"native missing", "native", "replace", "resume_point_missing", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := sharedTestPreview()
			v.Continuity = new(continuityFixture())
			v.Target.Driver = tc.driver
			v.Source.Selection = v.Target
			v.Source.Selection.BackendRef = "source"
			if !tc.sameModel {
				v.Source.Selection.Model = "desk/other"
			}
			if tc.ref {
				v.Target.BackendRef = "target"
			}
			switch tc.action {
			case "":
				v.Plan = nil
			case "open", "resume":
				v.Plan = &HandoffPlan{Action: tc.action, Sent: []string{}, Skipped: []string{}}
				v.Continuity.Resume, v.Continuity.ProgressProof = v.Continuity.TextContext, v.Continuity.TextContext
			case "replace":
				v.Plan.Reason = tc.reason
				if tc.reason == CodeResumeUnavailable {
					v.Continuity.Resume = Capability{State: "blocked", Reason: tc.reason}
				}
			}
			_, err := EncodeFrame(Result{RequestID: "preview", Value: v})
			want := sharedContextReply{method: PrepareHandoff, driver: v.Target.Driver, model: v.Target.Model, continuity: true, fresh: tc.reason == CodeHandoffResumeUnverified}
			if (err == nil) != tc.valid || want.matches(v) != tc.valid {
				t.Fatalf("valid=%t, err=%v, matched=%t", tc.valid, err, want.matches(v))
			}
			if v.Plan == nil {
				want.basic = true
				if want.matches(v) != tc.valid {
					t.Fatal("basic preview applied different target restrictions")
				}
			}
		})
	}
}

func TestNegotiatedHandoffRejectsBlankTargetReference(t *testing.T) {
	v := sharedTestPreview()
	v.Continuity, v.Plan = new(continuityFixture()), nil
	raw := string(mustEncode(t, Result{RequestID: "restricted", Value: v})[frameHeaderSize:])
	withRef := strings.Replace(raw, `"target":{`, `"target":{"backend_ref":"",`, 1)
	if _, err := decodeFrame([]byte(withRef)); err == nil {
		t.Fatal("a restricted preview contained a backend reference")
	}
	v.Plan = &HandoffPlan{Action: "resume", Sent: []string{}, Skipped: []string{}}
	v.Continuity.Resume, v.Continuity.ProgressProof = v.Continuity.TextContext, v.Continuity.TextContext
	v.Target.BackendRef = " "
	if _, err := EncodeFrame(Result{RequestID: "resume", Value: v}); err == nil {
		t.Fatal("a blank reference authorized resume")
	}
}

type continuityHost struct{ fakeHost }

func (h *continuityHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	v := sharedTestPreview()
	v.Plan = nil
	if p.Continuity {
		v.Continuity = new(continuityFixture())
	}
	return v, nil
}

func TestContinuityNegotiationReconnectAndReceipts(t *testing.T) {
	host := &continuityHost{}
	host.start = func(p StartTurnParams) (StartTurnResult, error) {
		if p.Continuity {
			return StartTurnResult{}, CommandError(CodeResumeUnavailable)
		}
		return StartTurnResult{}, CommandError(CodeResumeUnsupported)
	}
	s := testServer(t, host, GroupCore)
	seedAt(t, s, 5)
	connect := func() *Client {
		peer, _ := startPeer(t, s, nil)
		client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	negotiate := func(c *Client) {
		sendClient(t, c, "version", HandoffCapabilities, HandoffCapabilitiesParams{Version: 1})
		if got := mustClientRead(t, c); got != (Result{RequestID: "version", Value: HandoffCapabilitiesResult{Version: 1}}) {
			t.Fatalf("unexpected negotiation %+v", got)
		}
	}
	preview := func(c *Client, enabled bool) {
		sendClient(t, c, "preview", PrepareHandoff, PrepareHandoffParams{TreeID: testTree, Workspace: "work",
			Driver: "codex", Model: "desk/model", Continuity: !enabled})
		if got := mustClientRead(t, c).(Result).Value.(PrepareHandoffResult); (got.Continuity != nil) != enabled {
			t.Fatal("wrong grant for preview")
		}
	}
	client := connect()
	preview(client, false)
	negotiate(client)
	preview(client, true)
	start := StartTurnParams{Workspace: "work", SessionID: new(testTree), Input: "next"}
	sendClient(t, client, "attempt", methodStartTurn, start)
	want := Error{RequestID: "attempt", Code: CodeResumeUnavailable}
	if got := mustClientRead(t, client); got != want {
		t.Fatalf("unexpected rejection %+v", got)
	}
	_ = client.Close()
	other := connect()
	preview(other, false)
	key := GetCommandReceiptParams{OriginInstance: testInstance, RequestID: "attempt", Method: methodStartTurn}
	sendClient(t, other, "read", GetCommandReceipt, key)
	mustError(t, mustClientRead(t, other), "read", CodeUnsupportedCommand)
	sendClient(t, other, "attempt", methodStartTurn, start)
	mustError(t, mustClientRead(t, other), "attempt", CodeUnsupportedCommand)
	negotiate(other)
	sendClient(t, other, "read", GetCommandReceipt, key)
	r := mustClientRead(t, other).(Result).Value.(GetCommandReceiptResult).CommandReceipt
	if host.calls.Load() != 1 || r.State != "done" || r.Reply != string(mustEncode(t, want)[frameHeaderSize:]) ||
		r.ValidateFor("attempt") != nil || r.ValidateFor("wrong") == nil {
		t.Fatalf("wrong or repeated receipt %+v", r)
	}
	for _, state := range []string{"pending", "unknown"} {
		r.State = state
		if r.ValidateFor("attempt") == nil {
			t.Fatal("uncertain settlement returned a reply")
		}
	}
	result := Result{RequestID: "attempt", Value: HandoffCapabilitiesResult{Version: 1}}
	r = CommandReceipt{State: "done", Reply: string(mustEncode(t, result)[frameHeaderSize:])}
	if r.ValidateFor("attempt") == nil {
		t.Fatal("negotiation mistaken for a write receipt")
	}
	want.Failure = CommandFailure(CommandError(CodeResumeUnavailable), CommandError(CodeResumeUnavailable))
	r.Reply = string(mustEncode(t, want)[frameHeaderSize:])
	if r.ValidateFor("attempt") == nil {
		t.Fatal("a diagnostic failure was mistaken for a definite rejection")
	}
}

func TestContinuityClientRejectsUnsolicitedNegotiation(t *testing.T) {
	caps := []string{GroupCore}
	hello := Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: caps}
	ack := HelloAck{Mode: ModePersistent, Major: ProtocolMajor, Minor: ProtocolMinor, InstanceID: testInstance, Capabilities: caps}
	peer, client, err := handshakeWithTestPeer(t, hello, mustEncode(t, ack))
	if err != nil {
		t.Fatal(err)
	}
	// A valid shape never substitutes for the exact outstanding request.
	for _, value := range []any{HandoffCapabilitiesResult{Version: 1}, Empty{}} {
		if _, empty := value.(Empty); empty {
			client.privateRequests.Store("v", HandoffCapabilities)
		}
		reply := make(chan Frame, 1)
		go func() { frame, _ := client.Read(); reply <- frame }()
		writePeer(t, peer, mustEncode(t, Result{RequestID: "v", Value: value}))
		mustError(t, awaitValue(t, reply), "v", CodeProtocolError)
	}
	client.privateRequests.Store("write", turnReply{treeID: testTree})
	reply := make(chan Frame, 1)
	go func() { frame, _ := client.Read(); reply <- frame }()
	writePeer(t, peer, mustEncode(t, Result{RequestID: "write", Value: HandoffCapabilitiesResult{Version: 1}}))
	mustError(t, awaitValue(t, reply), "write", CodeRunUnresolved)
	if client.continuity.Load() {
		t.Fatal("unmatched response granted handoff support")
	}
}
