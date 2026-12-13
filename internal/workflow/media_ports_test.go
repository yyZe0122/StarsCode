package workflow

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowMediaVersions(t *testing.T) {
	_, w, profiles := frozenGraph(t)
	w.Nodes[3].Outputs = []Port{{"seed", "article", "text"}}
	w.Nodes[0].Inputs = []Port{{"input", "article", "text"}}
	w.Edges = append(w.Edges, Edge{EdgeID: "seed", Kind: Artifact, From: "supervisor", To: "draft", OutputPort: "seed", InputPort: "input"})
	g, err := NewExecutionGraph(w, profiles)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Nodes {
		for _, ports := range [][]Port{n.Inputs, n.Outputs} {
			for i := range ports {
				ports[i].Modality = "video"
			}
		}
	}
	take, reject := runtimeCheck(t)
	r := take(NewRuntime("tree", g))
	r = take(r.Start(1, "run", Attempt{NodeID: "supervisor", AttemptNo: 1}))
	seed := runtimeOutput("seed")
	seed[0].Modality, seed[0].Bytes = "video", providerapi.MaxVideoBytes
	r = take(r.Seed(2, r.Root, seed))
	seed[0].PortID = "draft"
	publish := func() {
		t.Helper()
		a, err := r.NextAttempt("draft")
		if err != nil {
			t.Fatal(err)
		}
		r = take(r.Admit(r.HeadSeq+1, r.Root, "task", a))
		child := driver.ParentRef{TreeID: "tree", RunID: "run", TaskID: "task", Seq: r.HeadSeq}
		wrong := seed[0]
		wrong.Bytes--
		reject(r.End(r.HeadSeq+1, child, NodeCompleted, []Output{wrong}, ""))
		r = take(r.End(r.HeadSeq+1, child, NodeCompleted, seed, ""))
	}
	publish()
	old, _ := r.NextGate("gate")
	r = take(r.RequestGate(5, r.Root, "5", old))
	r = take(r.AnswerGate(6, r.Root, "5", driver.Deny))
	r = take(r.Rework(7, r.Root, "revise", 6))
	publish()
	reject(r.RequestGate(10, r.Root, "10", old))
	gate, err := r.NextGate("gate")
	if err != nil || gate.Inputs[0].AttemptNo != 2 || gate.Inputs[0].SHA256 != old.Inputs[0].SHA256 {
		t.Fatal("same video did not require a fresh gate")
	}
}
