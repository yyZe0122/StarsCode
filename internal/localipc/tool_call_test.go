package localipc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func linkedToolEvent(seq int64, kind, text string) TreeEvent {
	e := eventAt(seq)
	e.Type = "driver.event"
	e.Payload = json.RawMessage(fmt.Sprintf(`{"run_id":%q,"event":{"type":%q,"tool":"read","tool_call_seq":"2","text":%q}}`, testInstance, kind, text))
	return e
}

func TestToolCallGrantIsFrozenPerSubscription(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	seedAt(t, server, 1)
	connect := func() *Client {
		peer, _ := startPeer(t, server, nil)
		return connectClient(t, peer)
	}
	negotiate := func(c *Client) {
		sendClient(t, c, "probe", ToolCallCapabilities, ToolCallCapabilitiesParams{Version: 1})
		if got := mustClientRead(t, c); got != (Result{RequestID: "probe", Value: ToolCallCapabilitiesResult{Version: 1}}) ||
			!c.toolCalls.Load() || c.continuity.Load() {
			t.Fatalf("unexpected probe %+v", got)
		}
	}
	subscribe := func(c *Client, after, head int64) *Cursor {
		cursor := subscribeClient(t, c, "sub", testTree, after)
		mustSubscribeResult(t, c, cursor, "replay", head)
		return cursor
	}
	check := func(c *Client, cursor *Cursor, seq int64, want bool) {
		t.Helper()
		got := mustClientRead(t, c).(Event)
		var p publicToolEvent
		if json.Unmarshal(got.Event.Payload, &p) != nil || got.Event.Seq != seq || p.Event.Tool != "read" ||
			(p.Event.ToolCallSeq == 2) != want || strings.Contains(string(got.Event.Payload), `"tool_call_seq":`) != want {
			t.Fatalf("event %d received the wrong projection for grant=%t", seq, want)
		}
		applyFrame(t, cursor, got)
		if err := c.SubscribeApplied(cursor.id, seq); err != nil {
			t.Fatal(err)
		}
	}
	legacy, current := connect(), connect()
	old := subscribe(legacy, 1, 1)
	negotiate(current)
	fresh := subscribe(current, 1, 1)
	publish := func(e TreeEvent) {
		if err := server.Publish(testTree, e, viewAt(e.Seq)); err != nil {
			t.Fatal(err)
		}
	}
	publish(linkedToolEvent(2, "tool_start", "tool_call_seq"))
	check(legacy, old, 2, false)
	check(current, fresh, 2, true)
	negotiate(legacy) // A probe may not upgrade an already admitted stream.
	publish(linkedToolEvent(3, "tool_progress", "active"))
	check(legacy, old, 3, false)
	check(current, fresh, 3, true)
	_ = current.Close()
	_ = legacy.Close()
	publish(linkedToolEvent(4, "tool_end", strings.Repeat("x", MaxBatchBytes)))
	for _, enabled := range []bool{false, true} {
		peer := connect()
		if enabled {
			negotiate(peer)
		}
		cursor := subscribe(peer, 1, 4)
		for seq := int64(2); seq <= 4; seq++ {
			check(peer, cursor, seq, enabled)
		}
		_ = peer.Close()
	}
}

func TestToolCallStrictWire(t *testing.T) {
	for _, params := range []string{`{}`, `{"version":"1"}`, `{"version":0}`, `{"version":2}`, `{"version":1,"version":1}`, `{"version":1,"unknown":true}`} {
		raw := fmt.Sprintf(`{"kind":"request","instance_id":%q,"request_id":"probe","method":"tool_call_capabilities","params":%s}`, testInstance, params)
		if _, err := decodeFrame([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid parameters %s", params)
		}
	}
	start := linkedToolEvent(2, "tool_start", "read")
	raw := string(mustEncode(t, Event{SubscriptionID: "sub", Event: start})[frameHeaderSize:])
	for _, bad := range []string{`2`, `"02"`, `"0"`, `"-2"`, `"+2"`, `"1"`, `"3"`, `null`, `"9223372036854775808"`, `"2","tool_call_seq":"2"`, `"2","tool_call_id":"private"`} {
		if _, err := decodeFrame([]byte(strings.Replace(raw, `"tool_call_seq":"2"`, `"tool_call_seq":`+bad, 1))); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, kind := range []string{"tool_progress", "tool_end", "delta", "task_end"} {
		if _, err := decodeFrame([]byte(strings.Replace(raw, "tool_start", kind, 1))); err == nil {
			t.Errorf("accepted a start pointer on %s", kind)
		}
	}
	for _, malformed := range []string{
		strings.Replace(raw, "tool_call_seq", "Tool_Call_Seq", 1),
		strings.Replace(raw, `"tool":"read",`, "", 1),
		strings.Replace(raw, `"event":{"type"`, `"tool_call_seq":"2","event":{"type"`, 1),
		strings.Replace(raw, `"event":{"type"`, `"admission_seq":1,"event":{"type"`, 1),
		strings.Replace(raw, `"event":{"type"`, `"event":{"task_id":"`+otherTree+`","type"`, 1),
	} {
		if _, err := decodeFrame([]byte(malformed)); err == nil {
			t.Fatal("accepted a misplaced sequence or inconsistent admission")
		}
	}
	hello := Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}}
	ack := HelloAck{Mode: ModePersistent, Major: ProtocolMajor, Minor: ProtocolMinor, InstanceID: testInstance, Capabilities: hello.Capabilities}
	peer, client, err := handshakeWithTestPeer(t, hello, mustEncode(t, ack))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := client.Read(); done <- err }()
	writePeer(t, peer, mustEncode(t, EventsBatch{SubscriptionID: "sub", TreeID: testTree, Events: []TreeEvent{start}}))
	if err := awaitValue(t, done); err == nil {
		t.Fatal("client accepted a tool association before negotiation")
	}
}

func TestToolCallHistoryRangeAndTerminalValidation(t *testing.T) {
	row := RootHistoryRecord{RunID: testInstance, Seq: 2, ToolCallSeq: 2, Tool: "read", Type: "tool_start", At: testAt}
	end := row
	end.Seq, end.Type = 3, "tool_end"
	page := RootHistoryPage{TreeID: testTree, HeadSeq: 4, NextBeforeSeq: 2, NextAfterSeq: 4, Records: []RootHistoryRecord{row, end}}
	if err := page.validate(); err != nil {
		t.Fatal(err)
	}
	reply := mustEncode(t, Result{RequestID: "write", Value: RootHistoryResult{RootHistory: page}})
	if (CommandReceipt{State: "done", Reply: string(reply[frameHeaderSize:])}).ValidateFor("write") == nil {
		t.Fatal("read-only tool history escaped through the command receipt channel")
	}
	duplicate := end
	duplicate.Seq = 4
	page.Records = append(page.Records, duplicate)
	if page.validate() == nil {
		t.Fatal("accepted a duplicate terminal")
	}
	page.Records = []RootHistoryRecord{end}
	if page.validate() == nil {
		t.Fatal("accepted a nonexistent start within the covered range")
	}
	page.NextBeforeSeq = 3
	if err := page.validate(); err != nil {
		t.Fatal("rejected a start in a prior page", err)
	}
	task := TaskHistoryRecord{RunID: testInstance, Seq: 3, ToolCallSeq: 2, AdmissionSeq: 2, Tool: "read", Type: "tool_end", At: testAt}
	if (TaskHistoryPage{TreeID: testTree, TaskID: otherTree, HeadSeq: 3, NextBeforeSeq: 3, NextAfterSeq: 3, Records: []TaskHistoryRecord{task}}).validate() == nil {
		t.Fatal("accepted a link from another admission")
	}
	item := TurnItem{Type: "tool_end", Tool: "read", ToolCallSeq: 2, FirstSeq: 3, LastSeq: 3, At: testAt}
	if (RootTurnItemsPage{TreeID: testTree, RunID: testInstance, StartSeq: 1, HeadSeq: 3, Section: "process", EOF: true, Items: []TurnItem{item}}).validate() == nil {
		t.Fatal("accepted a linked result as the first process item")
	}
}
