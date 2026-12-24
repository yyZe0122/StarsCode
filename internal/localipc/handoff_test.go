package localipc

import (
	"crypto/sha256"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestHandoffReceiptEffectiveSequence(t *testing.T) {
	v := sharedTestPreview()
	v.Target.BackendRef = "target"
	for _, tc := range []struct {
		state     string
		base, seq int64
		valid     bool
	}{
		{HandoffApplied, 5, 5, false},
		{HandoffApplied, 5, 6, false},
		{HandoffApplied, 5, 7, true},
		{HandoffApplied, math.MaxInt64, 1, false},
		{HandoffApplied, math.MaxInt64 - 1, math.MaxInt64, false},
		{HandoffApplied, math.MaxInt64 - 2, math.MaxInt64, true},
		{HandoffPending, 5, 1, true},
		{HandoffUnconfirmed, 5, 1, true},
		{HandoffPending, 5, 7, false},
		{HandoffUnconfirmed, 5, 7, false},
	} {
		r := TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: tc.state, Effective: v.Source}
		r.BaseSeq, r.Effective.Seq = tc.base, tc.seq
		if tc.state == HandoffApplied {
			r.Effective.Selection = r.Target
		}
		_, err := EncodeFrame(Result{RequestID: "detail", Value: TurnHandoffResult{Handoff: &r}})
		if (err == nil) != tc.valid {
			t.Errorf("%s base=%d effective=%d: valid=%t, err=%v", tc.state, tc.base, tc.seq, tc.valid, err)
		}
	}
}

func TestHandoffNotSentReceipt(t *testing.T) {
	v := sharedTestPreview()
	v.Source.Selection.Driver, v.Source.Selection.Model, v.Source.Selection.BackendRef = "native", "desk/original", "source"
	v.Target.BackendRef = "assigned"
	r := TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: HandoffUnconfirmed, Reason: HandoffNotSent, Effective: v.Source}
	check := func(record TurnHandoffRecord, valid bool) {
		t.Helper()
		_, err := EncodeFrame(Result{RequestID: "detail", Value: TurnHandoffResult{Handoff: &record}})
		if (err == nil) != valid {
			t.Fatalf("valid=%t: %+v, err=%v", valid, record, err)
		}
	}
	check(r, true)
	for _, change := range []func(*TurnHandoffRecord){
		func(r *TurnHandoffRecord) { r.State = HandoffPending },
		func(r *TurnHandoffRecord) {
			r.State, r.Effective = HandoffApplied, HandoffBinding{Seq: 7, Selection: r.Target}
		},
		func(r *TurnHandoffRecord) { r.Effective.Seq++ },
		func(r *TurnHandoffRecord) { r.Target = r.Source.Selection },
		func(r *TurnHandoffRecord) { r.Target.BackendRef = "" },
		func(r *TurnHandoffRecord) { r.Import = &HandoffImport{Mode: "local"} },
		func(r *TurnHandoffRecord) {
			r.Import = &HandoffImport{Mode: "local", Result: &HandoffImportResult{Mode: "local", Bytes: 3, SHA256: v.SHA256}}
		},
	} {
		bad := r
		change(&bad)
		check(bad, false)
	}
}

type handoffTestHost struct{ fakeHost }

func (h *handoffTestHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.calls.Add(1)
	return PrepareHandoffResult{
		HandoffMetadata: HandoffMetadata{BaseSeq: 1, Bytes: len(*p.Body), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(*p.Body))),
			Source: HandoffBinding{Selection: HandoffSelection{RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: testPermissionRules}},
			Target: HandoffSelection{RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: testPermissionRules}},
		Body: *p.Body,
	}, nil
}

func (h *handoffTestHost) GetTurnHandoff(RunParams) (TurnHandoffResult, error) {
	h.calls.Add(1)
	return TurnHandoffResult{}, nil
}

type handoffMediaHost struct {
	handoffTestHost
	mediaHost
	mediaVideoHost
	preview chan PrepareHandoffParams
}

func (h *handoffMediaHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.preview <- p
	return h.handoffTestHost.PrepareHandoff(p)
}

func TestHandoffPreviewUsesNegotiatedMediaGrants(t *testing.T) {
	host := &handoffMediaHost{preview: make(chan PrepareHandoffParams, 1)}
	s := testServer(t, host, GroupCore, GroupMedia)
	seedAt(t, s, 1)
	for _, grants := range [][]string{nil, {GroupMedia}} {
		c, _ := inspectionClient(t, s, append([]string{GroupCore}, grants...)...)
		video, drawing := c.Negotiated().Supports(GroupMedia), c.Negotiated().Supports(GroupMedia)
		sendClient(t, c, "prepare", PrepareHandoff, PrepareHandoffParams{
			Workspace: "work", TreeID: testTree, Driver: "codex", Model: "desk/model", Body: new("text"),
			VideoInput: !video, MediaOutput: !drawing,
		})
		if _, ok := mustClientRead(t, c).(Result); !ok {
			t.Fatalf("preview failed for %v", grants)
		}
		if p := <-host.preview; p.VideoInput != video || p.MediaOutput != drawing {
			t.Fatalf("grants %v gave video=%t drawing=%t", grants, p.VideoInput, p.MediaOutput)
		}
		_ = c.Close()
	}
}

func TestHandoffNegotiationGatesCommandsBeforeFramesAndReceipts(t *testing.T) {
	host := &handoffTestHost{}
	s := testServer(t, host, GroupCore)
	seedAt(t, s, 1)
	body := "<>&\x01中文版\u2028"
	p := StartTurnParams{Workspace: "work", Input: "query", SessionID: new(testTree), Driver: new("codex"), Model: new("work/model"),
		Handoff: &HandoffConfirmation{Confirmed: true, BaseSeq: 1, Body: body, ConfirmationSHA256: strings.Repeat("b", 64)}}
	prep := PrepareHandoffParams{Workspace: p.Workspace, TreeID: testTree, Driver: *p.Driver, Model: *p.Model, Body: &body}
	query := RunParams{TreeID: testTree, RunID: testInstance}
	for _, tc := range []struct {
		name string
		caps []string
	}{{"no core", nil}, {"unrelated", []string{GroupProfiles}}} {
		t.Run(tc.name, func(t *testing.T) {
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			client, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: tc.caps})
			if err != nil {
				t.Fatal(err)
			}
			baseline := wire.written
			for _, cmd := range []struct {
				name string
				arg  any
			}{{PrepareHandoff, prep}, {GetTurnHandoff, query}, {methodStartTurn, p}} {
				id := "same-" + cmd.name
				if err := client.Send(id, cmd.name, cmd.arg); err != (Error{RequestID: id, Code: "unsupported_command"}) || wire.written != baseline {
					t.Fatalf("%s gated after writing %d bytes or gave %v", cmd.name, wire.written-baseline, err)
				}
				frame := Request{InstanceID: testInstance, RequestID: id, Method: cmd.name, Params: cmd.arg}
				writePeer(t, peer, mustEncode(t, frame))
				mustError(t, readPeer(t, peer), id, "unsupported_command")
				rawParams := "{}"
				if cmd.name == methodStartTurn {
					rawParams = `{"handoff":null}`
				}
				raw := fmt.Sprintf(`{"kind":"request","instance_id":%q,"request_id":%q,"method":%q,"params":%s}`, testInstance, id, cmd.name, rawParams)
				writePeer(t, peer, framedPayload([]byte(raw)))
				mustError(t, readPeer(t, peer), id, "unsupported_command")
			}
		})
	}
	if host.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("unsupported commands reached the host or registered receipts")
	}
	peer, _ := startPeer(t, s, nil)
	client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
	if err != nil {
		t.Fatal(err)
	}
	sendClient(t, client, "same-prepare_handoff", PrepareHandoff, prep)
	if got := mustClientRead(t, client).(Result).Value.(PrepareHandoffResult); got.Body != body || got.Bytes != len(body) {
		t.Fatalf("editable body changed on the wire: %+v", got)
	}
	sendClient(t, client, "same-get_turn_handoff", GetTurnHandoff, query)
	if got := mustClientRead(t, client).(Result).Value.(TurnHandoffResult); got.Handoff != nil {
		t.Fatalf("ordinary run = %+v", got)
	}
	sendClient(t, client, "same-start_turn", methodStartTurn, p)
	if _, ok := mustClientRead(t, client).(Result); !ok || host.calls.Load() != 3 || len(s.writes) != 0 {
		t.Fatal("negotiated queries or accepted write reached the wrong host or receipt path")
	}
}

func TestHandoffWireRejectsBackendReferenceAndInvalidSummaryUnicode(t *testing.T) {
	for _, body := range []string{
		`"body":"summary","backend_ref":"client-selected"`,
		`"body":"\ud800"`,
	} {
		raw := fmt.Sprintf(`{"kind":"request","request_id":"id","instance_id":%q,"method":"start_turn","params":{
			"workspace":"/work","input":"next","handoff":{"confirmed":true,"base_seq":"1","confirmation_sha256":"hash",%s}}}`, testInstance, body)
		if _, err := decodeFrame([]byte(raw)); err == nil {
			t.Fatal("invalid handoff decoded")
		}
	}
}
