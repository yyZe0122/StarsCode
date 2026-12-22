package workflow

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func runtimeCheck(t *testing.T) (func(*Runtime, error) *Runtime, func(*Runtime, error)) {
	t.Helper()
	return func(r *Runtime, err error) *Runtime {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			return r
		}, func(r *Runtime, err error) {
			t.Helper()
			if err == nil || r != nil {
				t.Fatal("accepted invalid transition")
			}
		}
}

func runtimeOutput(port string) []Output {
	return []Output{{PortID: port, TypeID: "article", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 12}}
}

func TestRuntimeGateAndVersions(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	w.Limits.MaxTotalAttempts = 5
	w.Nodes[3].Outputs = []Port{{"seed", "article", "text"}}
	w.Nodes[0].Inputs = []Port{{"input", "article", "text"}}
	w.Nodes[2].Inputs = append(w.Nodes[2].Inputs, Port{"summary", "article", "text"})
	w.Nodes = append(w.Nodes, Node{NodeID: "side", Kind: Planet, ProfileRef: w.Nodes[0].ProfileRef})
	w.Edges = append(w.Edges,
		Edge{EdgeID: "seed", Kind: Artifact, From: "supervisor", To: "draft", OutputPort: "seed", InputPort: "input"},
		Edge{EdgeID: "summary", Kind: Artifact, From: "supervisor", To: "publish", OutputPort: "seed", InputPort: "summary"},
		Edge{EdgeID: "assign-side", Kind: Delegate, From: "supervisor", To: "side"},
		Edge{EdgeID: "check", Kind: Precedes, From: "side", To: "gate"},
		Edge{EdgeID: "redo", Kind: Rework, From: "gate", To: "side", On: ChangesRequested, MaxReworks: 1})
	graph, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	*w.Nodes[0].MaxRetries = 8
	raw, err := json.Marshal(graph)
	var cold ExecutionGraph
	if err != nil || json.Unmarshal(raw, &cold) != nil || !reflect.DeepEqual(graph, cold) ||
		bytes.Contains(raw, []byte("original")) || bytes.Contains(raw, []byte("layout")) || *cold.Nodes[0].MaxRetries != 1 {
		t.Fatal("graph was not independently replayable")
	}
	if json.Unmarshal(bytes.Replace(raw, []byte(`"role":`), []byte(`"initial_prompt":"secret","role":`), 1), &cold) == nil {
		t.Fatal("accepted prompt in ledger")
	}
	take, reject := runtimeCheck(t)
	r := take(NewRuntime("tree", cold))
	start, _ := r.NextAttempt("supervisor")
	r = take(r.Start(1, "first", start))
	reject(r.Advance(3))
	r = take(r.Advance(2))
	if r.StateSeq != 1 || !slices.Equal(r.Actions().Ready, []string{"side"}) {
		t.Fatal("ordinary row advanced the graph or released an unsatisfied input")
	}
	reject(r.Complete(3, r.Root))
	seed := runtimeOutput("seed")
	seed[0].Bytes = 466
	r = take(r.Seed(3, r.Root, seed))
	seed[0].Bytes++
	reject(r.Seed(4, r.Root, seed))
	draft, _ := r.NextAttempt("draft")
	if len(draft.Inputs) != 1 || draft.Inputs[0].Bytes != 466 {
		t.Fatal("seed was not pinned")
	}
	draft.Inputs[0].AttemptNo++
	reject(r.Admit(4, r.Root, "a", draft))
	draft.Inputs[0].AttemptNo--
	r = take(r.Admit(4, r.Root, "a", draft))
	reject(r.Finish(5, "first", NodeCompleted))
	child := driver.ParentRef{TreeID: "tree", RunID: "first", TaskID: "a", Seq: 4}
	reject(r.End(5, child, NodeCompleted, nil, ""))
	article := runtimeOutput("draft")
	article[0].Bytes = MaxPublicationBytes
	r = take(r.End(5, child, NodeCompleted, article, ""))
	side, _ := r.NextAttempt("side")
	reject(r.Admit(6, r.Root, "a", side))
	r = take(r.Admit(6, r.Root, "b", side))
	child.TaskID, child.Seq = "b", 6
	r = take(r.End(7, child, NodeCompleted, nil, ""))
	r = take(r.Finish(8, "first", NodeCompleted))
	start, _ = r.NextAttempt("supervisor")
	r = take(r.Start(9, "second", start))
	gate, _ := r.NextGate("gate")
	reject(r.Admit(10, r.Root, "c", Attempt{NodeID: "publish", AttemptNo: 1}))
	r = take(r.RequestGate(10, r.Root, "10", gate))
	reject(r.AnswerGate(11, r.Root, "9", driver.Allow))
	cancelled := take(r.Cancel(11, r.Root))
	reject(cancelled.AnswerGate(12, r.Root, "10", driver.Allow))
	if done := take(cancelled.Finish(12, "second", NodeCancelled)); done.NeedsDecision.Reason != RunCancelled {
		t.Fatal("cancelled run continued")
	}
	denied := take(r.AnswerGate(11, r.Root, "10", driver.Deny))
	reject(denied.AnswerGate(12, r.Root, "10", driver.Allow))
	reject(denied.Rework(12, r.Root, "revise", 10))
	revised := take(denied.Rework(12, r.Root, "revise", 11))
	reject(revised.Rework(13, r.Root, "redo", 11))
	if revised.RunStartSeq("first") != 1 || revised.RunStartSeq("second") != 9 ||
		revised.NextFeedbackSeq("draft") != 11 || revised.NextFeedbackSeq("side") != 0 || revised.NextModelFeedbackSeq("draft") != 0 ||
		denied.NextFeedbackSeq("draft") != 0 {
		t.Fatal("lost producer run or bound feedback before a unique edge was selected")
	}
	sideOnly := take(denied.Rework(12, r.Root, "redo", 11))
	if sideOnly.NextFeedbackSeq("side") != 11 || sideOnly.NextFeedbackSeq("draft") != 0 {
		t.Fatal("feedback followed a competing edge")
	}
	next, err := revised.NextAttempt("draft")
	if err != nil || next.Inputs[0].AttemptNo != 1 || !revised.Nodes["side"].Valid ||
		revised.Nodes["draft"].Valid || len(denied.Actions().Reworks) != 2 || denied.Reworks["revise"] != 0 {
		t.Fatal("rework changed an independent branch, the seed version or the old projection")
	}
	reject(revised.Admit(13, revised.Root, "wrong-task", next))
	admitted := take(revised.Admit(13, revised.Root, "a", next))
	if revised.NextFeedbackSeq("draft") != 11 || admitted.NextFeedbackSeq("draft") != 0 {
		t.Fatal("feedback must be consumed by exactly the confirmed target admission")
	}
	r = take(r.AnswerGate(11, r.Root, "10", driver.Allow))
	publish, err := r.NextAttempt("publish")
	if err != nil || len(publish.Inputs) != 2 || publish.Inputs[0].Bytes+publish.Inputs[1].Bytes != (128<<10)+466 {
		t.Fatalf("full publication plus summary blocked the next step: %v", err)
	}
	r = take(r.Admit(12, r.Root, "c", publish))
	r = take(r.End(13, driver.ParentRef{TreeID: "tree", RunID: "second", TaskID: "c", Seq: 12}, NodeCompleted, nil, ""))
	r = take(r.Complete(14, r.Root))
	reject(r.Complete(15, r.Root))
	r = take(r.Finish(15, "second", NodeCompleted))
	if !r.Completed || r.NeedsDecision != nil || r.TotalAttempts != 5 {
		t.Fatal("last attempt did not close the graph")
	}
}

func TestRuntimeRetryAndReview(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	w.Nodes[1].Kind, w.Nodes[1].ProfileRef = Planet, w.Nodes[0].ProfileRef
	w.Edges[4].MaxReworks = 1
	w.Edges = append(w.Edges, Edge{EdgeID: "assign-review", Kind: Delegate, From: "supervisor", To: "gate"})
	take, reject := runtimeCheck(t)
	for _, limit := range []int{5, 8} {
		w.Limits.MaxTotalAttempts = limit
		graph, err := NewExecutionGraph(w, profiles)
		if err != nil {
			t.Fatal(err)
		}
		r := take(NewRuntime("tree", graph))
		r = take(r.Start(1, "run", Attempt{NodeID: "supervisor", AttemptNo: 1}))
		if paused := take(r.Finish(2, "run", NodeCompleted)); paused.NeedsDecision.Reason != NoProgress {
			t.Fatal("empty round scheduled another supervisor")
		}
		admit := func(id string) driver.ParentRef {
			t.Helper()
			a, err := r.NextAttempt(id)
			if err != nil {
				t.Fatal(err)
			}
			r = take(r.Admit(r.HeadSeq+1, r.Root, id, a))
			return driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: id, Seq: r.HeadSeq}
		}
		a1 := admit("draft")
		r = take(r.End(3, a1, NodeFailed, nil, ""))
		a2 := admit("draft")
		reject(r.End(5, a1, NodeCompleted, runtimeOutput("draft"), ""))
		failed := take(r.End(5, a2, NodeFailed, nil, ""))
		if d := take(failed.Finish(6, "run", NodeCompleted)).NeedsDecision; d.Reason != NodeRetriesExhausted || d.NodeID != "draft" {
			t.Fatal("lost retry stop")
		}
		r = take(r.End(5, a2, NodeCompleted, runtimeOutput("draft"), ""))
		reviewer := admit("gate")
		reject(r.End(7, reviewer, NodeCompleted, nil, ""))
		r = take(r.End(7, reviewer, NodeCompleted, nil, ChangesRequested))
		r = take(r.Rework(8, r.Root, "revise", 7))
		if r.NextFeedbackSeq("draft") != 0 || r.NextModelFeedbackSeq("draft") != 7 || r.ResultSeq("gate") != 0 || r.ResultSeq("draft") != 0 {
			t.Fatal("wrong private feedback or stale results after model rework")
		}
		a3 := admit("draft")
		if r.NextModelFeedbackSeq("draft") != 0 {
			t.Fatal("admission did not consume the review")
		}
		r = take(r.End(10, a3, NodeCompleted, runtimeOutput("draft"), ""))
		if r.TotalAttempts != 5 || r.Nodes["draft"].Retries != 1 || r.Reworks["revise"] != 1 {
			t.Fatal("attempt, retry and rework accounting diverged")
		}
		if limit == 5 {
			if d := take(r.Finish(11, "run", NodeCompleted)).NeedsDecision; d.Reason != TotalAttemptsExhausted || d.NodeID != "gate" {
				t.Fatal("lost total attempt stop")
			}
			continue
		}
		reviewer = admit("gate")
		r = take(r.End(12, reviewer, NodeCompleted, nil, ChangesRequested))
		if d := take(r.Finish(13, "run", NodeCompleted)).NeedsDecision; d.Reason != ReworksExhausted || d.EdgeID != "revise" || d.ReviewSeq != 12 {
			t.Fatal("lost rework stop")
		}
	}
}

func TestRuntimeFinalGate(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	w.Nodes = slices.DeleteFunc(w.Nodes, func(n Node) bool { return n.NodeID == "publish" })
	w.Edges = slices.DeleteFunc(w.Edges, func(e Edge) bool { return e.To == "publish" || e.Kind == Rework })
	w.TerminalIDs, w.Limits.MaxTotalAttempts = []string{"gate"}, 2
	g, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	take, reject := runtimeCheck(t)
	r := take(NewRuntime("tree", g))
	g.Nodes[0].Outputs[0].PortID = "changed"
	r = take(r.Start(1, "run", Attempt{NodeID: "supervisor", AttemptNo: 1}))
	r = take(r.Admit(2, r.Root, "a", Attempt{NodeID: "draft", AttemptNo: 1}))
	r = take(r.End(3, driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: "a", Seq: 2}, NodeCompleted, runtimeOutput("draft"), ""))
	gate, _ := r.NextGate("gate")
	r = take(r.RequestGate(4, r.Root, "4", gate))
	reject(r.Finish(5, "run", NodeCompleted))
	denied := take(r.AnswerGate(5, r.Root, "4", driver.Deny))
	if d := take(denied.Finish(6, "run", NodeCompleted)).NeedsDecision; d.Reason != NoLegalNext || d.NodeID != "gate" {
		t.Fatal("denied gate without a return edge must stop at that gate")
	}
	r = take(r.AnswerGate(5, r.Root, "4", driver.Allow))
	r = take(r.Complete(6, r.Root))
	if r.Completed || !take(r.Finish(7, "run", NodeCompleted)).Completed {
		t.Fatal("completion requires the successful root finish")
	}
}
