package localipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestQuestionGroupStrictWireAndBudget(t *testing.T) {
	const row1 = `{"key":"3.1","question":"first","multiple":false,"options":[" A "],"descriptions":["note"],"choice_only":true}`
	const row2 = `{"key":"3.2","question":"second","multiple":true,"options":["A","B"],"answer_separator":", "}`
	const a1 = `{"key":"3.1","answer":" A "}`
	const a2 = `{"key":"3.2","answer":" x,\n;y "}`
	const rows = `"questions":[` + row1 + "," + row2 + `]`
	const answers = `"answers":[` + a1 + "," + a2 + `]`
	request := func(fields string) string {
		return `{"kind":"request","instance_id":"` + testInstance + `","request_id":"q","method":"answer_question","params":{"tree_id":"` + testTree + `","task_id":"` + testTree + `","question_id":"3",` + fields + `}}`
	}
	result := func(fields string) string {
		return `{"kind":"result","request_id":"q","value":{"interaction":{"kind":"question","tree_id":"` + testTree + `","run_id":"` + testInstance + `","task_id":"` + testTree + `","id":"3","lineage":[{"task_id":"` + testTree + `","admission_seq":"1"}],` + fields + `}}}`
	}
	for _, raw := range []string{request(answers), result(rows), result(`"question":"single","multiple":false,"options":["A"],"choice_only":true`), result(`"question":"native","multiple":true,"options":["A","B"]`)} {
		if _, err := decodeFrame([]byte(raw)); err != nil {
			t.Fatalf("valid interaction = %v", err)
		}
		exact := raw + strings.Repeat(" ", MaxPayloadBytes-len(raw)-(maxRequestID-1))
		if _, err := decodeFrame([]byte(exact)); err != nil {
			t.Fatalf("longest request ID budget = %v", err)
		}
		if _, err := decodeFrame([]byte(exact + " ")); !errors.Is(err, ErrFrameSize) {
			t.Fatalf("one byte too large = %v", err)
		}
	}
	reject := func(raw string) {
		t.Helper()
		if !json.Valid([]byte(raw)) {
			t.Fatalf("invalid test input %.160s", raw)
		}
		if _, err := decodeFrame([]byte(raw)); err == nil {
			t.Fatalf("accepted %.500s", raw)
		}
	}
	for _, bad := range []string{
		rows + `,"multiple":false`, rows + `,"effects":0`, rows + `,"summary":"approval"`, rows + `,"media":[]`, rows + `,"question":"single"`,
		rows + `,"choice_only":true`, rows + `,"answer_separator":", "`, rows + "," + rows, `"questions":null`, `"questions":[null,` + row2 + `]`, `"questions":[` + row1 + `]`,
		`"question":"single","multiple":false,"choice_only":true`, `"question":"single","multiple":true,"choice_only":true,"options":["A"]`,
		`"question":"single","multiple":true,"options":["A","B"],"answer_separator":"; "`,
	} {
		reject(result(bad))
	}
	for _, change := range [][2]string{
		{"3.2", "3.1"}, {"3.2", "4.2"}, {`"choice_only":true`, `"choice_only":false`}, {`"choice_only":true`, `"choice_only":null`},
		{`"note"`, "null"}, {`"note"`, `"more","notes"`}, {`" A "`, "null"}, {`"note"`, `"\ud800"`},
		{`"question":"first"`, `"question":"first","question":"other"`}, {`"multiple":false`, `"multiple":null`},
		{`"multiple":false`, `"multiple":true`}, {`"multiple":false`, `"multiple":false,"extra":true`},
		{`,"answer_separator":", "`, ""}, {`"answer_separator":", "`, `"answer_separator":"; "`}, {`"multiple":true`, `"multiple":false`},
	} {
		reject(result(strings.Replace(rows, change[0], change[1], 1)))
	}
	for _, bad := range []string{
		answers + `,"answer":""`, answers + `,"decision":"allow"`, answers + "," + answers, `"answers":null`, `"answers":[]`, `"answers":[null,` + a2 + `]`,
		`"answers":[` + a1 + `]`, `"answers":[` + a2 + "," + a1 + `]`, `"answer":null`, `"answer":""`, `"answer":"value","answer":"other"`,
	} {
		reject(request(bad))
	}
	for _, change := range [][2]string{
		{"3.2", "3.1"}, {"3.2", "4.2"}, {`" A "`, "null"}, {`" A "`, `""`}, {`" A "`, `"\udc00"`},
		{`" A "`, `" A ","answer":"other"`}, {`" A "`, `" A ","extra":"other"`}, {" A ", strings.Repeat("<", 8193)},
	} {
		reject(request(strings.Replace(answers, change[0], change[1], 1)))
	}
	p := QuestionParams{TreeID: testTree, TaskID: testTree, QuestionID: "3"}
	for i := range 4 {
		p.Answers = append(p.Answers, QuestionAnswer{Key: QuestionKey("3", i), Answer: strings.Repeat("<", 8192)})
	}
	frame := mustEncode(t, Request{InstanceID: testInstance, RequestID: strings.Repeat("q", maxRequestID), Method: methodQuestion, Params: p})
	got, err := ReadFrame(bytes.NewReader(frame))
	if err != nil || got.(Request).Params.(QuestionParams).Answers[3] != p.Answers[3] || len(frame) > MaxPayloadBytes+frameHeaderSize {
		t.Fatalf("escaped maximum group = %d bytes, %v", len(frame), err)
	}
}

func TestQuestionGroupChecksTypedReceipt(t *testing.T) {
	const ok = `{"kind":"result","request_id":"q","value":{}}`
	for _, raw := range []string{`{"kind":"result","request_id":"q","value":{"state":"running"}}`,
		strings.Replace(ok, `"q"`, `"other"`, 1), `{"kind":"error","request_id":"q","code":"invalid_answer","detail":"private"}`,
		`{"kind":"error","request_id":"q","code":"not_found"}`, `{"kind":"error","request_id":"q","code":"auth_required"}`} {
		if err := (CommandReceipt{State: "done", Reply: raw}).QuestionResult("q"); err != (Error{RequestID: "q", Code: "run_unresolved"}) {
			t.Fatalf("receipt unlocked: %v", err)
		}
	}
	if err := (CommandReceipt{State: "done", Reply: ok}).QuestionResult("q"); err != nil {
		t.Fatal(err)
	}
}

type privateQuestionHost struct{ fakeHost }

func (*privateQuestionHost) GetInteraction(InteractionParams) (InteractionResult, error) {
	return InteractionResult{}, testRulesDetail{CommandError("interaction_not_pending"), "private prompt"}
}

func (*privateQuestionHost) AnswerQuestion(p QuestionParams) error {
	return testRulesDetail{CommandError("invalid_answer"), p.Answers[1].Answer}
}

func TestQuestionGroupSuppressesPrivateHostDiagnostics(t *testing.T) {
	s := testServer(t, &privateQuestionHost{}, GroupCore)
	peer, _ := startPeer(t, s, nil)
	client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sendClient(t, client, "detail", GetInteraction, InteractionParams{TreeID: testTree, TaskID: testTree, Kind: QuestionKind, ID: "3"})
	if reply := mustError(t, readPeer(t, peer), "detail", "interaction_not_pending"); reply.Detail != "" {
		t.Fatal("private prompt entered a live error")
	}
	sendClient(t, client, "answer", methodQuestion, QuestionParams{TreeID: testTree, TaskID: testTree, QuestionID: "3", Answers: []QuestionAnswer{
		{Key: "3.1", Answer: "first"}, {Key: "3.2", Answer: "private answer"},
	}})
	if reply := mustError(t, readPeer(t, peer), "answer", "invalid_answer"); reply.Detail != "" {
		t.Fatal("private answer entered a live error")
	}
	sendClient(t, client, "read", GetCommandReceipt, GetCommandReceiptParams{OriginInstance: testInstance, RequestID: "answer", Method: methodQuestion})
	receipt := readPeer(t, peer).(Result).Value.(GetCommandReceiptResult).CommandReceipt
	if receipt.QuestionResult("answer") != (Error{RequestID: "answer", Code: "invalid_answer"}) || strings.Contains(receipt.Reply, "private") {
		t.Fatal("private answer entered a stored error")
	}
}

func TestHumanInteractionsNegotiationGatesReadsAndWriteReceipts(t *testing.T) {
	host := &fakeHost{}
	server := testServer(t, host, GroupCore)
	scope := InteractionParams{TreeID: testTree, TaskID: testTree, Kind: QuestionKind, ID: "3"}
	commands := []struct {
		name string
		args any
	}{
		{GetInteraction, scope},
		{methodApproval, ApprovalParams{TreeID: testTree, TaskID: testTree, ApprovalID: "3", Decision: "deny"}},
		{methodQuestion, QuestionParams{TreeID: testTree, TaskID: testTree, QuestionID: "3", Answer: "answer"}},
	}
	view := TreeView{
		TreeID: testTree, Seq: 3,
		TreeState: []TreeNode{{TaskID: testTree, State: "waiting"}},
		Pending:   []Pending{{Kind: QuestionKind, ID: "3", TaskID: testTree}},
	}
	if err := server.Seed(testTree, view.Seq, view); err != nil {
		t.Fatal(err)
	}
	type peerState struct {
		minor  uint32
		wire   *byteCountingConn
		client *Client
	}
	var peers []peerState
	checkUnsupported := func(t *testing.T, p peerState, prefix string) {
		t.Helper()
		baseline := p.wire.written
		for _, cmd := range commands {
			id := prefix + cmd.name
			want := Error{RequestID: id, Code: "unsupported_command"}
			if err := p.client.Send(id, cmd.name, cmd.args); err != want || p.wire.written != baseline {
				t.Fatalf("%s with minor %d wrote bytes or returned %v", cmd.name, p.minor, err)
			}
			writePeer(t, p.wire.Conn, mustEncode(t, Request{InstanceID: testInstance, RequestID: id, Method: cmd.name, Params: cmd.args}))
			mustError(t, readPeer(t, p.wire.Conn), id, want.Code)
			// The server makes the same decision before decoding method parameters.
			raw := fmt.Sprintf(`{"kind":"request","instance_id":%q,"request_id":%q,"method":%q,"params":{}}`, testInstance, id, cmd.name)
			writePeer(t, p.wire.Conn, framedPayload([]byte(raw)))
			mustError(t, readPeer(t, p.wire.Conn), id, want.Code)
		}
	}
	countWrites := func() int {
		server.writeMu.Lock()
		defer server.writeMu.Unlock()
		return len(server.writes)
	}
	snapshotID := strings.Repeat("s", maxRequestID)
	for minor := uint32(0); minor <= ProtocolMinor; minor++ {
		t.Run(fmt.Sprint(minor), func(caseT *testing.T) {
			peer, _ := startPeer(t, server, nil)
			wire := &byteCountingConn{Conn: peer}
			var offer []string
			client, err := NewClient(wire, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: offer})
			if err != nil || client.Negotiated().Supports(GroupCore) {
				caseT.Fatalf("unnegotiated handshake %v, %v", client, err)
			}
			p := peerState{minor, wire, client}
			peers = append(peers, p)
			checkUnsupported(caseT, p, "")
			if _, err := client.Subscribe(snapshotID, testTree, 0); err == nil {
				caseT.Fatal("subscription without core")
			}
		})
	}
	if calls, writes := host.calls.Load(), countWrites(); calls != 0 || writes != 0 {
		t.Fatalf("unnegotiated access reached host %d times with %d receipts", calls, writes)
	}
	peer, _ := startPeer(t, server, nil)
	client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
	if err != nil || !client.Negotiated().Supports(GroupCore) {
		t.Fatalf("negotiated handshake %v, %v", client, err)
	}
	if _, err := client.Subscribe(snapshotID, testTree, 0); err != nil {
		t.Fatal(err)
	}
	if got := mustClientRead(t, client).(Result).Value.(SubscribeResult); got.Mode != "snapshot" || got.HeadSeq != 3 {
		t.Fatalf("subscription boundary = %+v", got)
	}
	if snapshot := mustClientRead(t, client).(Snapshot); snapshot.SubscriptionID != snapshotID ||
		len(snapshot.View.Pending) != 1 || snapshot.View.Pending[0] != view.Pending[0] {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	for _, cmd := range commands {
		sendClient(t, client, cmd.name, cmd.name, cmd.args)
		got := mustClientRead(t, client).(Result)
		if cmd.name == GetInteraction {
			encoded := mustEncode(t, got)
			if len(encoded) <= maxReceiptBytes || !strings.Contains(got.Value.(InteractionResult).Interaction.Question, "题<") {
				t.Fatalf("detail did not exceed the write-receipt boundary: %d bytes", len(encoded))
			}
		} else if got.Value != (Empty{}) {
			t.Fatalf("write result = %#v", got)
		}
	}
	calls, writes := host.calls.Load(), countWrites()
	storedWrite(t, server, methodApproval)
	storedWrite(t, server, methodQuestion)
	if calls != 3 || writes != 0 {
		t.Fatalf("reads were registered as writes: host calls=%d, receipts=%d", calls, writes)
	}
	for _, p := range peers {
		checkUnsupported(t, p, "") // also try the negotiated client's receipt IDs
		checkUnsupported(t, p, "after-")
	}
	if gotCalls, gotWrites := host.calls.Load(), countWrites(); gotCalls != calls || gotWrites != writes {
		t.Fatalf("unnegotiated peers added %d host calls and %d receipts", gotCalls-calls, gotWrites-writes)
	}
	view.Seq++
	event := TreeEvent{TreeID: testTree, Seq: view.Seq, At: "2026-01-01T00:00:00Z", Type: "driver.event", Payload: []byte(`{"run_id":"` + otherTree + `","event":{"type":"delta","text":"progress"}}`)}
	if err := server.Publish(testTree, event, view); err != nil {
		t.Fatal(err)
	}
	for _, p := range []peerState{{client: client}} {
		if live := mustClientRead(t, p.client).(Event); live.SubscriptionID != snapshotID || live.Event.Seq != view.Seq {
			t.Fatalf("minor %d lost its live subscription: %+v", p.minor, live)
		}
		if _, err := p.client.Subscribe("replay", testTree, view.Seq-1); err != nil {
			t.Fatal(err)
		}
		if got := mustClientRead(t, p.client).(Result).Value.(SubscribeResult); got.Mode != "replay" || got.HeadSeq != view.Seq {
			t.Fatalf("minor %d replay boundary = %+v", p.minor, got)
		}
		if replay := mustClientRead(t, p.client).(Event); replay.SubscriptionID != "replay" || replay.Event.Seq != view.Seq {
			t.Fatalf("minor %d replay = %+v", p.minor, replay)
		}
	}
}

func TestInteractionWirePreservesUnicodeAndEnforcesFinalFrameSize(t *testing.T) {
	makeFrame := func(answer string) []byte {
		return []byte(`{"kind":"request","instance_id":"` + testInstance + `","request_id":"u","method":"answer_question","params":{"tree_id":"` +
			testTree + `","task_id":"task","question_id":"3","answer":"` + answer + `"}}`)
	}
	for raw, want := range map[string]string{`\ud83d\ude00`: "😀", `\ud83d\ude00\ufffd`: "😀�", `\\ud800`: `\ud800`, `\uFFFD`: "�"} {
		frame, err := decodeFrame(makeFrame(raw))
		if err != nil || frame.(Request).Params.(QuestionParams).Answer != want {
			t.Errorf("JSON %q decoded as %v, %v", raw, frame, err)
		}
	}
	for _, invalid := range []string{`\ud800`, `\udc00`, `\ufffd\ud800`, `\ud800\u0020`, `\ud800text\udc00`, "\xff"} {
		if _, err := decodeFrame(makeFrame(invalid)); err == nil {
			t.Errorf("accepted invalid Unicode %q", invalid)
		}
	}
	s := Snapshot{SubscriptionID: strings.Repeat("s", maxRequestID), View: TreeView{
		TreeID: testTree, Seq: 3, Pending: []Pending{{Kind: QuestionKind, ID: "3", TaskID: testTree}},
		TreeState: []TreeNode{{TaskID: testTree, State: "waiting"}}, PartialText: []PartialText{{TaskID: testTree, Text: "题<"}},
	}}
	room := MaxPayloadBytes - int(binary.BigEndian.Uint32(mustEncode(t, s)))
	s.View.PartialText[0].Text += strings.Repeat("x", room)
	encoded := mustEncode(t, s)
	if got := int(binary.BigEndian.Uint32(encoded)); got != MaxPayloadBytes || len(encoded) != MaxPayloadBytes+frameHeaderSize {
		t.Fatalf("exact boundary = %d payload bytes, %d total", got, len(encoded))
	}
	if _, err := ReadFrame(bytes.NewReader(encoded)); err != nil {
		t.Fatal(err)
	}
	s.View.PartialText[0].Text += "x"
	if _, err := EncodeFrame(s); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("one byte beyond wire capacity: %v", err)
	}
}
