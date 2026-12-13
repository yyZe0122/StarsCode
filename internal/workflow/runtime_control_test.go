package workflow

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func controlRuntime(t *testing.T, limit int) *Runtime {
	t.Helper()
	_, w, profiles := frozenGraph(t)
	w.Nodes = slices.DeleteFunc(w.Nodes, func(n Node) bool { return n.NodeID == "publish" })
	w.Edges = slices.DeleteFunc(w.Edges, func(e Edge) bool { return e.To == "publish" })
	w.TerminalIDs, w.Limits.MaxTotalAttempts = []string{"gate"}, limit
	if limit > 2 {
		w.Nodes = append(w.Nodes, Node{NodeID: "side", Kind: Planet, Required: new(false), ProfileRef: w.Nodes[0].ProfileRef})
		w.Edges = append(w.Edges, Edge{EdgeID: "assign-side", Kind: Delegate, From: "supervisor", To: "side"})
	}
	graph, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	take, _ := runtimeCheck(t)
	r := take(NewRuntime("tree", graph))
	return take(r.Start(1, "first", Attempt{NodeID: "supervisor", AttemptNo: 1}))
}

func TestRuntimeControlAttempts(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := controlRuntime(t, 2)
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.End(3, driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "a", Seq: 2}, NodeFailed, nil, ""))
	r = take(r.Finish(4, "first", NodeCompleted))
	c := Control{PendingID: r.PendingID(), ExpectedStateSeq: 4, Action: "continue"}
	r = take(r.Advance(5))
	if _, err := r.ControlAttempt(c); err == nil || r.StateSeq != 4 || r.PendingID() != c.PendingID {
		t.Fatal("exhausted budget or physical cursor allowed an extra start")
	}
	c.Action, c.NodeID, c.InputSHA256, c.InputBytes = "amend", "draft", strings.Repeat("e", 64), 8
	for _, n := range []int{2, 3, 1025} {
		c.MaxTotalAttempts = &n
		if _, err := r.ControlAttempt(c); err == nil {
			t.Fatal("accepted invalid or insufficient total")
		}
	}
	c.MaxTotalAttempts = new(4)
	c.ExpectedStateSeq = 5
	reject(r.StartControlled(6, "second", Attempt{NodeID: "supervisor", AttemptNo: 2}, c))
	c.ExpectedStateSeq = 4
	a, err := r.ControlAttempt(c)
	if err != nil || a.AttemptNo != 2 || r.TotalAttempts != 2 || r.Actions().RemainingAttempts != 0 {
		t.Fatal("checking the next supervisor spent a pending decision")
	}
	reject(r.StartControlled(6, "first", a, c))
	reject(r.Start(6, "second", a))
	started := take(r.StartControlled(6, "second", a, c))
	reject(started.StartControlled(7, "third", a, c))
	if !reflect.DeepEqual(started.Graph, r.Graph) || started.Graph.Limits.MaxTotalAttempts != 2 ||
		started.PendingID() != "" || started.TotalAttempts != 3 || started.NextOverride("draft").InputSHA256 != c.InputSHA256 {
		t.Fatal("amend changed frozen data or lost a pending input")
	}
	child, _ := started.NextAttempt("draft")
	reject(started.Admit(7, started.Root, "wrong", child))
	r = take(started.Admit(7, started.Root, "a", child))
	if r.NextOverride("draft") != (AttemptOverride{}) || started.NextOverride("draft").InputBytes != 8 {
		t.Fatal("attempt override was not consumed exactly once")
	}
	r = take(r.End(8, driver.ParentRef{TreeID: "tree", RunID: "second", TaskID: "a", Seq: 7}, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(9, r.Root, "9", gate))
	r = take(r.AnswerGate(10, r.Root, "9", driver.Allow))
	r = take(r.Complete(11, r.Root))
	r = take(r.Finish(12, "second", NodeCompleted))
	if !r.Completed || r.TotalAttempts != 4 || r.Nodes["draft"].Retries != 1 || len(r.Reworks) != 0 {
		t.Fatal("last admitted attempt did not close at 4/1/0")
	}
}

func TestRuntimeControlRedirect(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := take(controlRuntime(t, 8).Finish(2, "first", NodeCompleted))
	c := Control{PendingID: r.PendingID(), ExpectedStateSeq: 2, Action: "redirect", NodeID: "gate"}
	a := Attempt{NodeID: "supervisor", AttemptNo: 2}
	reject(r.StartControlled(3, "second", a, c))
	c.NodeID = "draft"
	r = take(r.StartControlled(3, "second", a, c))
	reject(r.Admit(4, r.Root, "b", Attempt{NodeID: "side", AttemptNo: 1}))
	r = take(r.Admit(4, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.End(5, driver.ParentRef{TreeID: "tree", RunID: "second", TaskID: "a", Seq: 4}, NodeCompleted, runtimeOutput("draft"), ""))
	if !slices.Contains(r.Actions().Ready, "side") {
		t.Fatal("direction survived its admission")
	}
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(6, r.Root, "6", gate))
	r = take(r.AnswerGate(7, r.Root, "6", driver.Deny))
	r = take(r.Finish(8, "second", NodeCancelled))
	c = Control{PendingID: r.PendingID(), ExpectedStateSeq: 8, Action: "redirect", EdgeID: "revise", ReviewSeq: 6}
	a.AttemptNo++
	reject(r.StartControlled(9, "third", a, c))
	c.ReviewSeq++
	r = take(r.StartControlled(9, "third", a, c))
	if !r.Nodes["draft"].Valid || r.Reworks["revise"] != 0 || len(r.Actions().Ready) != 0 {
		t.Fatal("redirect spent a review or permitted a different action")
	}
	reject(r.Rework(10, r.Root, "revise", 6))
	r = take(r.Rework(10, r.Root, "revise", 7))
	reject(r.Rework(11, r.Root, "revise", 7))
	if r.Nodes["draft"].Valid || r.Reworks["revise"] != 1 || !slices.Contains(r.Actions().Ready, "side") {
		t.Fatal("rework did not consume exactly one direction and review")
	}
}

func TestRuntimeControlLostRun(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := take(controlRuntime(t, 8).Finish(2, "first", NodeCompleted))
	c := Control{PendingID: r.PendingID(), ExpectedStateSeq: 2, Action: "amend", NodeID: "draft",
		Model: "provider/vendor/model", MaxRetries: map[string]int{"draft": 2}}
	raw, err := json.Marshal(c)
	var cold Control
	if err != nil || json.Unmarshal(raw, &cold) != nil || !reflect.DeepEqual(c, cold) {
		t.Fatal("control could not be replayed")
	}
	duplicate := strings.Replace(string(raw), `"draft":2`, `"draft":1,"draft":2`, 1)
	if json.Unmarshal([]byte(duplicate), new(Control)) == nil {
		t.Fatal("accepted ambiguous limits")
	}
	r = take(r.StartControlled(3, "second", Attempt{NodeID: "supervisor", AttemptNo: 2}, cold))
	lost := r.LostPendingID("old")
	cold.MaxRetries["draft"] = 8
	if r.NextOverride("draft").Model != c.Model || r.Actions().RemainingRetries["draft"] != 2 {
		t.Fatal("lost model or retained caller's mutable limits")
	}
	r = take(r.Admit(4, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.Advance(5))
	res := Resolution{PendingID: lost, ExpectedStateSeq: 4}
	reject(r.ResolveRun(6, "old", "second", NodeFailed, res))
	res.Confirmed = true
	reject(r.ResolveRun(6, "new", "second", NodeFailed, res))
	reject(r.ResolveRun(6, "old", "first", NodeFailed, res))
	reject(r.ResolveRun(6, "old", "second", NodeCompleted, res))
	closed := take(r.ResolveRun(6, "old", "second", NodeFailed, res))
	if closed.InFlight != "" || closed.PendingID() == "" || closed.PendingID() == lost || closed.TotalAttempts != 3 ||
		closed.Nodes["draft"].Status != NodeFailed || closed.NextOverride("draft") != (AttemptOverride{}) {
		t.Fatal("lost invocation was left active, retried or refunded")
	}
	reject(closed.ResolveRun(7, "old", "second", NodeFailed, res))
	term := Control{PendingID: closed.PendingID(), ExpectedStateSeq: 6, Action: "terminate"}
	stopped := take(closed.Terminate(7, term))
	reject(stopped.Terminate(8, term))
	reject(stopped.Start(8, "third", Attempt{NodeID: "supervisor", AttemptNo: 3}))

	r = take(r.End(6, driver.ParentRef{TreeID: "tree", RunID: "second", TaskID: "a", Seq: 4}, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(7, r.Root, "7", gate))
	reject(r.ResolveRun(8, "old", "second", NodeCancelled, res))
	res.ExpectedStateSeq, res.Terminate = 7, true
	stopped = take(r.ResolveRun(8, "old", "second", NodeCancelled, res))
	reject(stopped.AnswerGate(9, r.Root, "7", driver.Allow))
	if !stopped.Terminated || stopped.PendingID() != "" || stopped.InFlight != "" || !stopped.Nodes["draft"].Valid ||
		stopped.Nodes["gate"].Status != NodeCancelled || stopped.TotalAttempts != 3 {
		t.Fatal("resolution lost a confirmed result or left a gate waiting")
	}
}
