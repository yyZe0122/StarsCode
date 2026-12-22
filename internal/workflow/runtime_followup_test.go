package workflow

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestReserveFollowupLeavesRequiredRework(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	g, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	take, reject := runtimeCheck(t)
	r := take(NewRuntime("tree", g))
	r = take(r.Start(1, "run", Attempt{NodeID: "supervisor", AttemptNo: 1}))
	reject(r.ReserveFollowup(2, r.Root)) // retained launch
	r.Supervised = true
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	child := driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: "a", Seq: 2}
	r = take(r.End(3, child, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(4, r.Root, "4", gate))
	r = take(r.AnswerGate(5, r.Root, "4", driver.Deny))
	r.maxTotalAttempts = r.TotalAttempts + 2 // draft must run again before publish
	reject(r.ReserveFollowup(6, r.Root))
	r.maxTotalAttempts++
	next := take(r.ReserveFollowup(6, r.Root))
	if next.TotalAttempts != r.TotalAttempts+1 || next.FollowupAttempts != 1 || r.FollowupAttempts != 0 ||
		next.StateSeq != 6 || next.Nodes["draft"].AttemptNo != 1 {
		t.Fatal("follow-up changed node attempts or lost its debit")
	}
	reject(next.ReserveFollowup(7, next.Root))
	take(next.Rework(7, next.Root, "revise", 5))
}
