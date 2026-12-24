package workflow

import (
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func seedRecoveryRuntime(t *testing.T, limit int, target string) *Runtime {
	t.Helper()
	_, w, profiles := frozenGraph(t)
	w.Limits.MaxTotalAttempts = limit
	port := Port{"seed", "article", "text"}
	for i := range w.Nodes {
		n := &w.Nodes[i]
		if n.Kind == Star {
			n.Outputs = []Port{port}
		}
		if n.NodeID == target {
			n.Inputs = append(n.Inputs, port)
		}
	}
	w.Edges = append(w.Edges, Edge{EdgeID: "seed", Kind: Artifact, From: "supervisor", To: target, OutputPort: "seed", InputPort: "seed"})
	g, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	take, _ := runtimeCheck(t)
	r := take(NewRuntime("tree", g))
	r.Supervised = true
	return take(r.Start(1, "first", Attempt{NodeID: "supervisor", AttemptNo: 1}))
}

func TestSeedRecoveryControl(t *testing.T) {
	take, reject := runtimeCheck(t)
	first := seedRecoveryRuntime(t, 8, "draft")
	second := Attempt{NodeID: first.star, AttemptNo: 2}
	lost := Resolution{PendingID: first.LostPendingID("old"), ExpectedStateSeq: 1, Confirmed: true}
	reject(first.StartControlled(2, "second", second, Control{Action: "continue", PendingID: lost.PendingID, ExpectedStateSeq: 1}))
	held := take(first.HoldWrite(first.Root))
	resolved := take(held.ResolveRun(2, "old", "first", NodeFailed, lost))
	if resolved.NeedsDecision.Reason != WriteUnconfirmed || !resolved.SeedRecoveryPending() {
		t.Fatal("lost write was not held for a separate decision")
	}
	// Failure teardown may also have requested cancellation. Only the
	// terminal outcome says whether the user actually cancelled the run.
	stopping := take(first.Cancel(2, first.Root))
	reject(stopping.Seed(3, first.Root, runtimeOutput("seed")))
	held = take(stopping.HoldWrite(first.Root))
	pending := take(held.Finish(3, "first", NodeFailed))
	c := Control{Action: "continue", PendingID: pending.PendingID(), ExpectedStateSeq: 3}
	if d := pending.NeedsDecision; d.Reason != WriteUnconfirmed || d.NodeID != first.star || d.AttemptNo != 1 ||
		pending.Actions().CanSeed || pending.DecisionActions().CanSeed || pending.TotalAttempts != 1 {
		t.Fatal("pending write was cleared or received publication authority", d)
	}
	reject(pending.Start(4, "second", second))
	reject(pending.StartControlled(4, "first", second, c))
	reject(pending.StartControlled(4, "second", Attempt{NodeID: first.star, AttemptNo: 3}, c))
	pending = take(pending.Supplement(4, 3))
	reject(pending.StartControlled(5, "second", second, c))
	c.ExpectedStateSeq = 4
	r := take(pending.StartControlled(5, "second", second, c))
	if !r.Actions().CanSeed || r.PendingID() != "" || r.TotalAttempts != 2 || r.PendingRequirements() != 1 ||
		r.Nodes[first.star].CancelRequested || pending.PendingID() != c.PendingID || !reflect.DeepEqual(r.Graph, first.Graph) {
		t.Fatal("control did not admit exactly one independent supervisor")
	}
	reject(r.StartControlled(6, "again", second, c))
	reject(r.Seed(6, first.Root, runtimeOutput("seed")))
	again := take(r.Finish(6, "second", NodeFailed))
	if again.NeedsDecision.Reason != NoProgress || again.PendingID() == c.PendingID || again.RecoveringSeed {
		t.Fatal("second failure reused an old decision or authorization")
	}
	third := Attempt{NodeID: first.star, AttemptNo: 3}
	reject(again.StartControlled(7, "third", third, c))
	r = take(again.StartControlled(7, "third", third, Control{Action: "continue", PendingID: again.PendingID(), ExpectedStateSeq: 6}))
	r = take(r.Seed(8, r.Root, runtimeOutput("seed")))
	reject(r.Seed(9, r.Root, runtimeOutput("seed")))
	r = take(r.Finish(9, "third", NodeFailed))
	r = take(r.Start(10, "fourth", Attempt{NodeID: first.star, AttemptNo: 4}))
	reject(r.Seed(11, r.Root, runtimeOutput("seed")))
	child, err := r.NextAttempt("draft")
	if err != nil || len(child.Inputs) != 1 || child.Inputs[0].AttemptNo != 3 || r.Nodes[first.star].OutputAttemptNo != 3 {
		t.Fatal("automatic successor changed the actual seed version", err)
	}
	child.Inputs[0].AttemptNo = 1
	reject(r.Admit(11, r.Root, "child", child))
}

func TestSeedRecoveryBudgetAndEligibility(t *testing.T) {
	take, reject := runtimeCheck(t)
	first := seedRecoveryRuntime(t, 3, "draft")
	pending := take(first.Finish(2, "first", NodeFailed))
	c := Control{Action: "continue", PendingID: pending.PendingID(), ExpectedStateSeq: 2}
	a := Attempt{NodeID: first.star, AttemptNo: 2}
	reject(pending.StartControlled(3, "second", a, c))
	c.Action, c.MaxTotalAttempts = "amend", new(4)
	for _, change := range []func(*Control){
		func(c *Control) { c.MaxTotalAttempts = new(3) },
		func(c *Control) { c.MaxTotalAttempts = new(1025) },
		func(c *Control) { c.MaxRetries = map[string]int{"draft": 2} },
		func(c *Control) { c.NodeID, c.Model = first.star, "test/model" },
		func(c *Control) { c.Action, c.NodeID, c.MaxTotalAttempts = "redirect", "draft", nil },
	} {
		bad := c
		change(&bad)
		reject(pending.StartControlled(3, "second", a, bad))
	}
	r := take(pending.StartControlled(3, "second", a, c))
	if !r.Actions().CanSeed || r.Actions().RemainingAttempts != 2 || r.Graph.Limits.MaxTotalAttempts != 3 {
		t.Fatal("expected one new supervisor and two remaining planets, excluding the gate")
	}
	before := seedRecoveryRuntime(t, 8, "publish")
	ordinary := take(before.Finish(2, "first", NodeFailed))
	if ordinary.SeedRecoveryPending() {
		t.Fatal("ordinary ready step became a seed recovery")
	}
	next := take(ordinary.StartControlled(3, "second", a, Control{Action: "continue", PendingID: ordinary.PendingID(), ExpectedStateSeq: 2}))
	if next.Actions().CanSeed {
		t.Fatal("ordinary control granted seed")
	}
	before = take(before.Admit(2, before.Root, "child", Attempt{NodeID: "draft", AttemptNo: 1}))
	child := driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "child", Seq: 2}
	other := take(before.HoldWrite(child))
	other = take(other.End(3, child, NodeFailed, nil, ""))
	other = take(other.Finish(4, "first", NodeFailed))
	before = take(before.End(3, child, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := before.NextGate("gate")
	before = take(before.RequestGate(4, before.Root, "4", gate))
	before = take(before.AnswerGate(5, before.Root, "4", driver.Allow))
	before = take(before.Finish(6, "first", NodeFailed))
	if before.NeedsDecision.Reason != NoLegalNext || !before.SeedRecoveryPending() {
		t.Fatal("partial progress did not retain the original settlement")
	}
	recovered := take(before.StartControlled(7, "second", a, Control{Action: "continue", PendingID: before.PendingID(), ExpectedStateSeq: 6}))
	if !recovered.Actions().CanSeed || !recovered.Nodes["gate"].Valid || !recovered.Nodes["draft"].Valid {
		t.Fatal("partial progress was lost")
	}
	first = seedRecoveryRuntime(t, 8, "draft")
	legacy := *first
	legacy.Supervised = false
	asked := take(first.RequestDecision(2, first.Root, 1))
	held := take(first.HoldWrite(first.Root))
	for _, blocked := range []*Runtime{other, take(legacy.Finish(2, "first", NodeFailed)), take(first.Finish(2, "first", NodeCompleted)),
		take(held.Finish(2, "first", NodeCancelled)), take(asked.Finish(3, "first", NodeFailed))} {
		if blocked.SeedRecoveryPending() {
			t.Fatal("unrelated decision granted seed", blocked.NeedsDecision)
		}
	}
}

func TestSeedRecoverySpentBudget(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := seedRecoveryRuntime(t, 3, "publish")
	child := driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "child", Seq: 2}
	r = take(r.Admit(2, r.Root, "child", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.End(3, child, NodeFailed, nil, ""))
	child.Seq = 4
	r = take(r.Admit(4, r.Root, "child", Attempt{NodeID: "draft", AttemptNo: 2}))
	r = take(r.End(5, child, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(6, r.Root, "6", gate))
	r = take(r.AnswerGate(7, r.Root, "6", driver.Allow))
	r = take(r.Finish(8, "first", NodeFailed))
	if r.Actions().RemainingAttempts != 0 || r.NeedsDecision.Reason != NoLegalNext {
		t.Fatal("expected a missing seed at the total limit")
	}
	c := Control{Action: "continue", PendingID: r.PendingID(), ExpectedStateSeq: 8}
	a := Attempt{NodeID: r.star, AttemptNo: 2}
	reject(r.StartControlled(9, "second", a, c))
	c.Action, c.MaxTotalAttempts = "amend", new(4)
	reject(r.StartControlled(9, "second", a, c))
	c.MaxTotalAttempts = new(5)
	next := take(r.StartControlled(9, "second", a, c))
	if !next.Actions().CanSeed || next.Actions().RemainingAttempts != 1 || next.Nodes["draft"].Retries != 1 {
		t.Fatal("recovery lost prior charges or the required planet's attempt")
	}
}
