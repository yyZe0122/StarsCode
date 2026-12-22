package workflow

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestSupervisedReworkBudget(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	g, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	take, reject := runtimeCheck(t)
	r := take(NewRuntime("tree", g))
	r = take(r.Start(1, "run", Attempt{NodeID: "supervisor", AttemptNo: 1}))
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	child := driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: "a", Seq: 2}
	r = take(r.End(3, child, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(4, r.Root, "4", gate))
	r = take(r.AnswerGate(5, r.Root, "4", driver.Deny))
	r.maxTotalAttempts = r.TotalAttempts + 1
	take(r.Rework(6, r.Root, "revise", 5)) // retained graph
	reject(r.RequestDecision(6, r.Root, 5))
	r.Supervised = true
	reject(r.Rework(6, r.Root, "revise", 5))
	if blocked := r.Actions().Blocked; blocked == nil || blocked.Reason != TotalAttemptsExhausted {
		t.Fatal("unfunded return", blocked)
	}
	r.maxTotalAttempts++ // draft and publish, gate does not consume an attempt
	reject(r.Rework(6, r.Root, "missing", 5))
	reject(r.Rework(6, r.Root, "revise", 4))
	reject(r.RequestDecision(6, r.Root, 4))
	paused := take(r.RequestDecision(6, r.Root, 5))
	reject(paused.Rework(7, r.Root, "revise", 5))
	reject(paused.RequestDecision(7, r.Root, 6))
	if done := take(paused.Finish(7, "run", NodeCompleted)); done.NeedsDecision.Reason != SupervisorRequest {
		t.Fatal("request lost on normal finish")
	}
	next := take(r.Rework(6, r.Root, "revise", 5))
	if next.Nodes["draft"].Valid || next.NextFeedbackSeq("draft") != 5 {
		t.Fatal("return did not invalidate the original version")
	}
}
