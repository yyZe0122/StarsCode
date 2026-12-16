package localipc

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestHandoffImportProtocol(t *testing.T) {
	v := sharedTestPreview()
	v.Target.BackendRef = "target"
	imp := &HandoffImport{Mode: "model", Model: "slot/summary"}
	r := &TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, Import: imp, State: HandoffApplied, Effective: HandoffBinding{Seq: 7, Selection: v.Target}}
	frame := Result{RequestID: "query", Value: TurnHandoffResult{r}}
	reject := func(value Frame) {
		t.Helper()
		if _, err := EncodeFrame(value); err == nil {
			t.Fatal("encoded an invalid import")
		}
	}
	reject(frame)
	for _, plan := range []string{"model", "local"} {
		imp.Mode, imp.Model = plan, ""
		if plan == "model" {
			imp.Model = "slot/summary"
		}
		for _, mode := range []string{"local", "model", "other"} {
			for _, attempted := range []bool{true, false} {
				for _, reason := range []string{"", "empty", "unavailable", "failed", "invalid", "overflow", "other"} {
					imp.Result = &HandoffImportResult{Mode: mode, Attempted: attempted, Reason: reason, Bytes: driver.MaxHandoffBytes, SHA256: strings.Repeat("c", 64)}
					ok := mode == "model" && plan == "model" && attempted && reason == "" ||
						mode == "local" && plan == "local" && !attempted && (reason == "" || reason == "empty" || reason == "unavailable") ||
						mode == "local" && plan == "model" && (reason == "overflow" || reason == "unavailable" && !attempted || attempted && (reason == "failed" || reason == "invalid"))
					_, err := EncodeFrame(frame)
					if (err == nil) != ok {
						t.Fatalf("plan %s, result %+v: %v", plan, imp.Result, err)
					}
				}
			}
		}
	}
	imp.Result = &HandoffImportResult{Mode: "local", Bytes: 3, SHA256: strings.Repeat("c", 64)}
	raw := string(mustEncode(t, frame)[4:])
	bad := func(raw, old, change string) {
		t.Helper()
		if !strings.Contains(raw, old) {
			t.Fatal("fixture missing", old)
		}
		if _, err := decodeFrame([]byte(strings.Replace(raw, old, change, 1))); err == nil {
			t.Error("accepted", old, change)
		}
	}
	for _, field := range []string{"", `"attempted":null,`, `"attempted":false,"attempted":false,`, `"attempted":false,"reason":"",`, `"attempted":false,"text":"private",`} {
		bad(raw, `"attempted":false,`, field)
	}
	bad(raw, `"mode":"local"`, `"mode":"local","model":"slot/summary"`)
	bad(raw, strings.Repeat("c", 64), strings.Repeat("C", 64))
	bad(raw, `"seq":"7"`, `"seq":"4"`)
	imp.Result.Bytes = driver.MaxHandoffBytes + 1
	reject(frame)
	r.State, r.Effective, r.Reason, imp.Result = HandoffUnconfirmed, r.Source, "handoff_resume_unverified", nil
	reject(frame)
	r.Reason = ""
	mustEncode(t, frame)

	v = sharedTestPreview()
	preview := Result{RequestID: "p", Value: v}
	raw = string(mustEncode(t, preview)[4:])
	bad(raw, `"2:2:1"`, `"2:6:1"`)
	bad(raw, `"refs":["2:2:1"]`, `"refs":[]`)
	bad(raw, `"mode":"model"`, `"mode":"model","reason":"empty"`)
	bad(raw, `"model":"desk/compact"`, `"model":"desk/\ud800"`)
	bad(raw, `"model":"desk/model"`, `"model":"desk/\ud800"`)
	bad(raw, `"model":"desk/compact"`, `"model":"compact"`)
	bad(raw, `"sent":[]`, `"sent":["1:1:1"]`)
	bad(raw, `"import":`, `"other":`)
	v.Plan.Import.Model = "desk/\xff"
	reject(preview)
	v.Plan.Import = &HandoffImportPlan{Mode: "local", Refs: []string{}, Reason: "empty"}
	mustEncode(t, preview)
	v.Plan.Import.Refs = nil
	reject(preview)
	v.Plan.Import.Refs = []string{"2:2:1"}
	reject(preview)
	v.Plan.Import.Reason = "failed"
	reject(preview)
	v.Plan.Import.Reason = "unavailable"
	mustEncode(t, preview)
	v.Plan.Import = nil
	reject(preview)
}

func TestHandoffImportManifestAndProbe(t *testing.T) {
	if MaxSharedContextRefs != 2048 {
		t.Fatal("incorrect manifest limit")
	}
	v := sharedTestPreview()
	for len(v.Plan.Import.Refs) < 2047 {
		v.Plan.Import.Refs = append(v.Plan.Import.Refs, fmt.Sprintf("2:2:%d", len(v.Plan.Import.Refs)+1))
	}
	frame := Result{RequestID: "p", Value: v}
	mustEncode(t, frame)
	q := PrepareHandoffParams{Driver: v.Target.Driver, Model: v.Target.Model, Context: &HandoffContext{Include: []string{"2:2:2047"}, Exclude: v.Plan.Skipped}}
	if !q.previewReply().matches(v) {
		t.Fatal("lost selected import")
	}
	q.Context.Include = []string{"3:4:1"}
	if q.previewReply().matches(v) {
		t.Fatal("accepted exclusion of explicitly selected block")
	}
	q.Context.Include, q.Context.Fresh = nil, true
	if q.previewReply().matches(v) {
		t.Fatal("unrelated fresh preview")
	}
	v.Plan.Skipped = append(v.Plan.Skipped, "1:1:1")
	if _, err := EncodeFrame(frame); err == nil {
		t.Fatal("2049 refs")
	}
}

func TestHandoffPreviewRejectsWrongReply(t *testing.T) {
	caps := []string{TurnSelection, TurnHandoff}
	hello := Hello{Major: 1, Minor: 7, Capabilities: caps}
	ack := HelloAck{Major: 1, Minor: 7, InstanceID: testInstance, Capabilities: caps}
	peer, client, err := handshakeWithTestPeer(t, hello, mustEncode(t, ack))
	if err != nil {
		t.Fatal(err)
	}
	v := sharedTestPreview()
	r := TurnHandoffResult{Handoff: &TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: HandoffUnconfirmed, Effective: v.Source,
		Import: &HandoffImport{Mode: "local"}}}
	v.Plan = nil
	v.Body = strings.Repeat("x", MaxPayloadBytes)
	v.Bytes, v.SHA256 = len(v.Body), fmt.Sprintf("%x", sha256.Sum256([]byte(v.Body)))
	for _, tc := range []struct {
		id    string
		value any
	}{{"other", v}, {"id", v}, {"id", r}} {
		sent := make(chan error, 1)
		go func() { sent <- client.Send("id", GetTurnHandoff, RunParams{TreeID: testTree, RunID: testInstance}) }()
		readPeer(t, peer)
		if err := awaitValue(t, sent); err != nil {
			t.Fatal(err)
		}
		reply := make(chan Frame, 1)
		go func() {
			frame, _ := client.Read()
			reply <- frame
		}()
		writePeer(t, peer, mustEncode(t, Result{RequestID: tc.id, Value: tc.value}))
		mustError(t, awaitValue(t, reply), tc.id, "protocol_error")
	}
}

func TestHandoffEscapedPayloadBoundaries(t *testing.T) {
	if MaxHandoffPreviewPayloadBytes != 31<<20 || MaxHandoffStartPayloadBytes != 37<<20 || MaxPayloadBytes != 1<<20 {
		t.Fatal("invalid payload limits")
	}
	input, body := strings.Repeat("&", 1<<20), strings.Repeat("<", 5<<20)
	p := PrepareHandoffParams{TreeID: testTree, Driver: "codex", Model: "desk/model", Body: new("x")}
	start := StartTurnParams{Input: "y", SessionID: &p.TreeID, Driver: &p.Driver, Model: &p.Model,
		Handoff: &HandoffConfirmation{BaseSeq: 1, Confirmed: true, Body: "x", ConfirmationSHA256: strings.Repeat("a", 64)}}
	request := func(method string, params any) Request {
		return Request{InstanceID: testInstance, RequestID: "full", Method: method, Params: params}
	}
	// Size the remaining fields with a one-byte stand-in for each string.
	p.Workspace = strings.Repeat("x", MaxPayloadBytes+1-len(mustEncode(t, request(PrepareHandoff, p))[4:]))
	p.Body = &body
	if n := len(mustEncode(t, request(PrepareHandoff, p))); n != MaxHandoffPreviewPayloadBytes+4 {
		t.Fatal("preview request length", n)
	}
	start.Workspace = strings.Repeat("x", MaxPayloadBytes+2-len(mustEncode(t, request(methodStartTurn, start))[4:]))
	start.Input, start.Handoff.Body = input, body
	if n := len(mustEncode(t, request(methodStartTurn, start))); n != MaxHandoffStartPayloadBytes+4 {
		t.Fatal("start length", n)
	}
	v := sharedTestPreview()
	v.Body, v.Bytes, v.SHA256 = body, len(body), fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	if n := len(mustEncode(t, Result{RequestID: "full", Value: v})); n <= 30<<20 || n > MaxHandoffPreviewPayloadBytes+4 {
		t.Fatal("preview reply length", n)
	}
	oversized := func(frame Frame) {
		t.Helper()
		if _, err := EncodeFrame(frame); err == nil {
			t.Fatal("accepted over-limit frame")
		}
	}
	p.Workspace += "x"
	p.Body = new("x")
	oversized(request(PrepareHandoff, p))
	start.Input, start.Handoff.Body = "y", "x"
	start.Workspace += "x"
	oversized(request(methodStartTurn, start))
	v.Body, v.Bytes, v.SHA256 = "abc", 3, sharedTestPreview().SHA256
	v.Target.Model = strings.Repeat("x", MaxPayloadBytes)
	oversized(Result{RequestID: "full", Value: v})
	start.Workspace = "work"
	start.Input = strings.Repeat("a", (1<<20)+1)
	oversized(request(methodStartTurn, start))
	start.Input, start.Handoff.Body = "q", strings.Repeat("a", (5<<20)+1)
	oversized(request(methodStartTurn, start))
	p.Workspace, p.Body = "work", &start.Handoff.Body
	oversized(request(PrepareHandoff, p))
	start.Handoff, start.Input = nil, input
	oversized(request(methodStartTurn, start))
	oversized(Error{RequestID: "full", Code: "invalid_handoff", Detail: input})
}

type waitingPreviewHost struct {
	handoffTestHost
	entered chan struct{}
	release chan struct{}
}

func (h *waitingPreviewHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.entered <- struct{}{}
	<-h.release
	return h.handoffTestHost.PrepareHandoff(p)
}

func TestHandoffPreviewSlotsAndSlowWriter(t *testing.T) {
	h := &waitingPreviewHost{entered: make(chan struct{}, 4), release: make(chan struct{}, 2)}
	defer close(h.release)
	s := testServer(t, h, TurnSelection, TurnHandoff)
	c, peer := inspectionClient(t, s, TurnSelection, TurnHandoff)
	p := PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "native", Model: "desk/model", Body: new("draft")}
	for _, id := range []string{"first", "second"} {
		sendClient(t, c, id, PrepareHandoff, p)
		awaitValue(t, h.entered)
	}
	sendClient(t, c, "busy", PrepareHandoff, p)
	mustError(t, mustClientRead(t, c), "busy", "run_busy")
	sendClient(t, c, "control", methodPing, Empty{})
	if mustClientRead(t, c).(Result).RequestID != "control" {
		t.Fatal("preview blocked ordinary control")
	}
	h.release <- struct{}{}
	// Reading just the header leaves the first preview in the writer.
	header := make([]byte, 4)
	if _, err := io.ReadFull(peer, header); err != nil {
		t.Fatal(err)
	}
	for i := range maxControlReplies {
		if i == maxControlReplies-1 {
			// Reading the last ping proves the server dispatched this preview
			// before we let the blocked writer finish.
			sendClient(t, c, "busy-again", PrepareHandoff, p)
		}
		sendClient(t, c, fmt.Sprint(i), methodPing, Empty{})
	}
	if _, err := readBody(peer, [4]byte(header), decodeFrame); err != nil {
		t.Fatal(err)
	}
	for i := range maxControlReplies {
		if i == maxControlReplies-1 {
			mustError(t, readPeer(t, peer), "busy-again", "run_busy")
		}
		if f, ok := readPeer(t, peer).(Result); !ok || f.RequestID != fmt.Sprint(i) {
			t.Fatal("lost control slot", i)
		}
	}
	h.release <- struct{}{}
	if _, ok := readPeer(t, peer).(Result); !ok {
		t.Fatal("second preview not delivered")
	}
	sendClient(t, c, "next", PrepareHandoff, p)
	awaitValue(t, h.entered)
	h.release <- struct{}{}
	if _, ok := readPeer(t, peer).(Result); !ok || h.calls.Load() != 3 {
		t.Fatal("preview did not release after write")
	}
}

func TestHandoffDisconnectStopsPreviewWaiters(t *testing.T) {
	h := &waitingPreviewHost{entered: make(chan struct{}, 2), release: make(chan struct{})}
	defer close(h.release)
	s := testServer(t, h, TurnSelection, TurnHandoff)
	peer, done := startPeer(t, s, nil)
	c, err := NewClient(peer, Hello{Major: 1, Minor: 7, Capabilities: []string{TurnSelection, TurnHandoff}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		sendClient(t, c, id, PrepareHandoff, PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "native", Model: "desk/model", Body: new("x")})
		awaitValue(t, h.entered)
	}
	_ = c.Close()
	if awaitValue(t, done) == nil {
		t.Fatal("disconnect not detected while waiting")
	}
}
