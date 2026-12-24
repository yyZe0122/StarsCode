package localipc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowViewTestHost struct {
	workflowControlTestHost
	next func(context.Context) (WorkflowDelta, error)
}

func (h *workflowViewTestHost) WorkflowView(_ context.Context, p WorkflowViewParams) (WorkflowViewResult, error) {
	h.calls.Add(1)
	return WorkflowViewResult{WorkflowPage{TreeID: p.TreeID, HeadSeq: 9, StateSeq: 4,
		Items: []WorkflowItem{{Key: "state", State: &WorkflowState{TotalAttempts: 1}}}}}, nil
}

func (h *workflowViewTestHost) WorkflowSubscribe(_ context.Context, p WorkflowSubscribeParams) (WorkflowStream, error) {
	h.calls.Add(1)
	if p.AfterStateSeq > 4 {
		return nil, testRulesDetail{CommandError("cursor_ahead"), "private"}
	}
	return h, nil
}

func (h *workflowViewTestHost) Next(ctx context.Context) (WorkflowDelta, error) { return h.next(ctx) }

func TestWorkflowViewGatesAndPages(t *testing.T) {
	if _, err := NewServer(testInstance, ModePersistent, []string{GroupWorkflows}, struct{ Host }{}, ipcTestStore(t)); err == nil {
		t.Fatal("control host granted graph access")
	}
	h := &workflowViewTestHost{}
	s := testServer(t, h, GroupCore, GroupDiagnostics, GroupWorkflows)
	for _, hello := range []Hello{{ProtocolMajor, ProtocolMinor, []string{GroupCore}}, {ProtocolMajor, ProtocolMinor, []string{GroupDiagnostics}}} {
		peer, _ := startPeer(t, s, nil)
		c, err := NewClient(peer, hello)
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{WorkflowView, WorkflowSubscribe} {
			mustError(t, c.Send("a", method, nil).(Error), "a", "unsupported_command")
			sendConfigRaw(t, peer, otherTree, method, "null")
			mustError(t, readPeer(t, peer), "a", "instance_changed")
			sendConfigRaw(t, peer, testInstance, method, "null")
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
	}
	const common = `{"workspace":"/w","tree_id":"` + testTree + `",`
	for _, tail := range []string{`"head_seq":"1"}`, `"after_key":"state"}`, `"head_seq":"1","after_key":"node/"}`, `"head_seq":"02","after_key":"graph"}`} {
		if _, err := decodeWorkflowViewParams(WorkflowView, []byte(common+tail)); err == nil {
			t.Fatal(tail)
		}
	}
	c, _ := inspectionClient(t, s, GroupCore, GroupWorkflows)
	p := WorkflowViewParams{Workspace: "/w", TreeID: testTree, HeadSeq: 9, AfterKey: "node/n"}
	sendClient(t, c, "p", WorkflowView, p)
	if got := mustClientRead(t, c).(Result).Value.(WorkflowViewResult).WorkflowView; got.StateSeq != 4 || got.HeadSeq != 9 {
		t.Fatal(got)
	}
	p.HeadSeq++
	sendClient(t, c, "p", WorkflowView, p)
	mustError(t, mustClientRead(t, c), "p", "invalid_result")
	sendClient(t, c, "s", WorkflowSubscribe, WorkflowSubscribeParams{"/w", testTree, 7})
	if e := mustError(t, mustClientRead(t, c), "s", "cursor_ahead"); e.Detail != "" || h.calls.Load() != 3 || len(s.writes) != 0 {
		t.Fatal(e)
	}
}

func graphTestDelta() WorkflowDelta {
	return WorkflowDelta{TreeID: testTree, PrevStateSeq: 4, StateSeq: 9, Changes: []WorkflowItem{
		{Key: "node/n", Node: &WorkflowNode{NodeID: "n", Status: workflow.NodeInvalidated, AttemptNo: 2, AdmissionSeq: 6}},
		{Key: "pending", Deleted: true},
	}}
}

func TestWorkflowViewSeedAttempts(t *testing.T) {
	check := func(valid bool, nodes ...*WorkflowNode) {
		t.Helper()
		var items []WorkflowItem
		for _, n := range nodes {
			items = append(items, WorkflowItem{Key: "node/" + n.NodeID, Node: n})
		}
		page := WorkflowPage{TreeID: testTree, HeadSeq: 9, StateSeq: 9, Items: items}
		delta := WorkflowDelta{TreeID: testTree, PrevStateSeq: 8, StateSeq: 9, Changes: items}
		for _, frame := range []Frame{Result{"read", WorkflowViewResult{page}}, WorkflowDeltaFrame{"watch", delta}} {
			if valid {
				requireFrameRoundTrip(t, frame, frame)
			} else if _, err := EncodeFrame(frame); err == nil {
				t.Fatalf("accepted invalid %T", frame)
			}
		}
	}
	star := &WorkflowNode{NodeID: "star", TaskID: testTree, Status: workflow.NodeRunning, Valid: true, AttemptNo: 2}
	out := workflow.Output{PortID: "seed", TypeID: "clip", Modality: "video", SHA256: strings.Repeat("a", 64), Bytes: 5}
	in := workflow.Input{NodeID: "star", AttemptNo: 2, OutputPort: "seed", InputPort: "in", TypeID: "clip", Modality: "video", SHA256: out.SHA256, Bytes: 5}
	gate := &WorkflowNode{NodeID: "gate", TaskID: testTree, Status: workflow.Approved, Valid: true, Inputs: []workflow.Input{in}}
	check(true, star)
	check(true, gate)
	check(false, gate, star)
	star.Inputs = []workflow.Input{in}
	check(false, star)
	star.Inputs = nil
	star.OutputAttemptNo = 2
	check(false, star)
	star.Outputs = []workflow.Output{out}
	star.OutputAttemptNo = 0
	check(false, star)
	star.OutputAttemptNo = 3
	check(false, star)
	for _, pair := range [][2]int{{1, 1}, {2, 2}, {3, 2}} {
		star.AttemptNo, star.OutputAttemptNo = pair[0], pair[1]
		check(true, star)
	}
	check(true, gate, star)
	gate.Inputs[0].SHA256 = strings.Repeat("b", 64)
	check(false, gate, star)
	gate.Inputs[0] = in
	gate.Inputs[0].AttemptNo = 1
	check(false, gate, star)
	star.Inputs = []workflow.Input{in}
	check(false, star)
	planet := *star
	planet.NodeID, planet.TaskID, planet.Status = "planet", otherTree, workflow.NodeCompleted
	check(false, &planet)
	planet.OutputAttemptNo = planet.AttemptNo
	check(true, &planet)
}

func TestWorkflowViewDeltaCodec(t *testing.T) {
	d := graphTestDelta()
	d.StateSeq = 9007199254740993
	raw := mustEncode(t, WorkflowDeltaFrame{largestSubscriptionID, d})
	if n, err := WorkflowDeltaSize(d); err != nil || n != len(raw) || !bytes.Contains(raw, []byte(`"state_seq":"9007199254740993"`)) {
		t.Fatal(n, err)
	}
	for _, pair := range [][2]string{
		{`"4"`, `"04"`}, {`"6"`, `6`}, {`"node/n"`, `"node/x"`}, {`"deleted":true`, `"deleted":true,"detail":"private"`},
		{`"invalidated"`, `"invalidated","input":"private"`}, {`"attempt_no":2`, `"attempt_no":2,"output_attempt_no":0`},
	} {
		if _, err := decodeFrame(bytes.Replace(raw[frameHeaderSize:], []byte(pair[0]), []byte(pair[1]), 1)); err == nil {
			t.Fatal(pair)
		}
	}
	d.Changes[0].Node.NodeID = strings.Repeat("n", MaxPayloadBytes)
	if _, err := WorkflowDeltaSize(d); !errors.Is(err, ErrFrameSize) {
		t.Fatal(err)
	}
	h := &workflowViewTestHost{next: func(context.Context) (WorkflowDelta, error) { return d, nil }}
	c, _ := inspectionClient(t, testServer(t, h, GroupWorkflows), GroupWorkflows)
	sendClient(t, c, "s", WorkflowSubscribe, WorkflowSubscribeParams{"/w", testTree, 4})
	if _, ok := mustClientRead(t, c).(Result); !ok {
		t.Fatal("missing acknowledgement")
	}
	mustError(t, mustClientRead(t, c), "s", "cursor_expired")
	mustPing(t, c)
}

func TestWorkflowOnlyUnsubscribeReleasesReaders(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	h := &workflowViewTestHost{next: func(ctx context.Context) (WorkflowDelta, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return WorkflowDelta{}, ctx.Err()
	}}
	server := testServer(t, h, GroupCore, GroupWorkflows, GroupDiagnostics)
	c, _ := inspectionClient(t, server, GroupWorkflows)
	other, _ := inspectionClient(t, server, GroupCore)
	for i := range maxLiveFrames + 2 {
		id, off := "s"+strconv.Itoa(i), "u"+strconv.Itoa(i)
		sendClient(t, c, id, WorkflowSubscribe, WorkflowSubscribeParams{"/w", testTree, 4})
		if got := mustClientRead(t, c); got != (Result{id, WorkflowSubscribeResult{WorkflowSubscription{id, testTree, 4}}}) {
			t.Fatal(got)
		}
		awaitValue(t, started)
		if i == 0 {
			sendClient(t, other, off, methodUnsubscribe, UnsubscribeParams{id})
			mustError(t, mustClientRead(t, other), off, CodeUnsupportedCommand)
		}
		sendClient(t, c, off, methodUnsubscribe, UnsubscribeParams{id})
		if got := mustClientRead(t, c); got != (Result{off, Empty{}}) {
			t.Fatal(got)
		}
		awaitValue(t, stopped)
	}
	mustPing(t, c)
	for _, caps := range [][]string{nil, {GroupDiagnostics}} {
		denied, peer := inspectionClient(t, server, caps...)
		if err := denied.Send("a", methodUnsubscribe, UnsubscribeParams{"s0"}); err != (Error{RequestID: "a", Code: CodeUnsupportedCommand}) {
			t.Fatalf("allowed unsubscribe with groups %v: %v", caps, err)
		}
		sendConfigRaw(t, peer, testInstance, methodUnsubscribe, `{"subscription_id":"s0"}`)
		mustError(t, readPeer(t, peer), "a", CodeUnsupportedCommand)
	}
}

func TestWorkflowStreamAckCancellationAndSlowPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, stopped := make(chan struct{}), make(chan struct{})
		h := &workflowViewTestHost{next: func(ctx context.Context) (WorkflowDelta, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return WorkflowDelta{}, ctx.Err()
		}}
		s := testServer(t, h, GroupCore, GroupWorkflows)
		c, _ := inspectionClient(t, s, GroupCore, GroupWorkflows)
		p := WorkflowSubscribeParams{"/w", testTree, 4}
		sendClient(t, c, "s", WorkflowSubscribe, p)
		synctest.Wait()
		select {
		case <-started:
			t.Fatal("read before acknowledgement")
		default:
		}
		if got := mustClientRead(t, c); got != (Result{"s", WorkflowSubscribeResult{WorkflowSubscription{"s", testTree, 4}}}) {
			t.Fatal(got)
		}
		awaitValue(t, started)
		sendClient(t, c, "u", methodUnsubscribe, UnsubscribeParams{"s"})
		awaitValue(t, stopped)
		if got := mustClientRead(t, c); got != (Result{"u", Empty{}}) {
			t.Fatal(got)
		}
		mustPing(t, c)

		started, stopped = make(chan struct{}), make(chan struct{})
		closing, _ := inspectionClient(t, s, GroupCore, GroupWorkflows)
		sendClient(t, closing, "s", WorkflowSubscribe, p)
		mustClientRead(t, closing)
		awaitValue(t, started)
		_ = closing.Close()
		awaitValue(t, stopped)

		h.next = func(context.Context) (WorkflowDelta, error) { return graphTestDelta(), nil }
		peer, done := startPeer(t, s, nil)
		slow, err := NewClient(peer, Hello{ProtocolMajor, ProtocolMinor, []string{GroupWorkflows}})
		if err != nil {
			t.Fatal(err)
		}
		sendClient(t, slow, "s", WorkflowSubscribe, p)
		mustClientRead(t, slow)
		synctest.Wait()
		time.Sleep(frameTimeout + time.Millisecond)
		if err := awaitValue(t, done); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		mustPing(t, c)
	})
}
