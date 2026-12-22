package workflow

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestRuntimeSupplement(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := controlRuntime(t, 6)
	planet := driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "a", Seq: 2}
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	reject(r.Supplement(3, 1))
	r = take(r.Supplement(3, 2))
	reject(r.AckRequirements(4, planet, 3))
	r = take(r.End(4, planet, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(5, r.Root, "5", gate))
	r = take(r.Supplement(6, 5))
	r = take(r.AnswerGate(7, r.Root, "5", driver.Allow))
	if a := r.Actions(); a.CanComplete || a.Blocked != nil || len(a.Unmet) != 0 || r.PendingRequirements() != 2 ||
		r.TotalAttempts != 2 || r.Nodes["gate"].Inputs[0].AttemptNo != 1 {
		t.Fatal("requirements changed pinned work or masked the notebook action")
	}
	reject(r.Complete(8, r.Root))
	r = take(r.Finish(8, "first", NodeCompleted))
	if r.NeedsDecision != nil {
		t.Fatal("pending supplement should trigger one successor")
	}
	r = take(r.Start(9, "next", Attempt{NodeID: "supervisor", AttemptNo: 2}))
	r = take(r.Finish(10, "next", NodeCompleted))
	if r.NeedsDecision == nil || r.NeedsDecision.Reason != NoProgress {
		t.Fatal("unread requests looped")
	}
	c := Control{PendingID: r.PendingID(), ExpectedStateSeq: 10, Action: "continue"}
	r = take(r.Supplement(11, 10))
	if r.PendingID() != c.PendingID {
		t.Fatal("replaced a pending decision")
	}
	a := Attempt{NodeID: "supervisor", AttemptNo: 3}
	reject(r.StartControlled(12, "end", a, c))
	c.ExpectedStateSeq = 11
	r = take(r.StartControlled(12, "end", a, c))
	reject(r.AckRequirements(13, r.Root, 5))
	old := r
	r = take(r.AckRequirements(13, r.Root, 6))
	if r.PendingRequirements() != 1 || old.PendingRequirements() != 3 || r.RequirementsSeq != 11 {
		t.Fatal("ack consumed newer requirements")
	}
	reject(r.AckRequirements(14, r.Root, 6))
	reject(r.Complete(14, r.Root))
	r = take(r.AckRequirements(14, r.Root, 11))
	r = take(r.Complete(15, r.Root))
	reject(r.Supplement(16, 15))
	r = take(r.Finish(16, "end", NodeCompleted))
	if !r.Completed || r.RequirementsSeq != 11 {
		t.Fatal("missing completion or latest version")
	}
	reject(r.Supplement(17, 16))
}

func TestRuntimeSupplementBlockedGraph(t *testing.T) {
	take, reject := runtimeCheck(t)
	r := controlRuntime(t, 2)
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.End(3, driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "a", Seq: 2}, NodeFailed, nil, ""))
	r = take(r.Finish(4, "first", NodeCompleted))
	r = take(r.Supplement(5, 4))
	c := Control{PendingID: r.PendingID(), ExpectedStateSeq: 5, Action: "continue"}
	reject(r.StartControlled(6, "bypass", Attempt{NodeID: "supervisor", AttemptNo: 2}, c))
	c.Action = "terminate"
	r = take(r.Terminate(6, c))
	if !r.Terminated || r.PendingRequirements() != 1 {
		t.Fatal("termination implied acknowledgement")
	}
	reject(r.Supplement(7, 6))
}
