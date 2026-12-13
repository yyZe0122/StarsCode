package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowStatePageVersions(t *testing.T) {
	id := session.NewID()
	first, _, _ := workflowTreeFixture(t, id)
	g := first.WorkflowGraph
	i := slices.IndexFunc(g.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.Star })
	for n := range 100 {
		g.Nodes[i].Outputs = append(g.Nodes[i].Outputs, workflow.Port{PortID: fmt.Sprintf("port%03d", n), TypeID: "draft", Modality: "text"})
	}
	r, err := workflow.NewRuntime(id, *g)
	if err != nil {
		t.Fatal(err)
	}
	r, err = r.Start(1, first.RunID, first.WorkflowAttempt.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	var outputs []workflow.Output
	for _, port := range g.Nodes[i].Outputs {
		outputs = append(outputs, workflow.Output{PortID: port.PortID, TypeID: port.TypeID, Modality: port.Modality, SHA256: strings.Repeat("a", 64)})
	}
	r, err = r.Seed(2, r.Root, outputs)
	if err != nil {
		t.Fatal(err)
	}
	const seq = 9007199254740993
	r.StateSeq = seq
	r.Nodes["gate"] = workflow.NodeState{Status: workflow.ChangesRequested, ReviewSeq: seq}
	cursor, seen := "", 0
	for {
		text, err := workflowStatePage(r, cursor)
		var p workflowPage
		if err != nil || len(text) > 10_000 || json.Unmarshal([]byte(text), &p) != nil || p.StateSeq != seq {
			t.Fatalf("invalid page at %q: %d bytes, %v", cursor, len(text), err)
		}
		if cursor == "" && (len(p.Reworks) != 1 || p.Reworks[0].ReviewSeq != seq || !slices.Equal(p.Ready, []string{"write"})) {
			t.Fatal("missing review sequence or available actions")
		}
		for _, item := range p.Artifacts {
			if seen >= len(outputs) || item.NodeID != "star" || item.AttemptNo != 1 || !item.Valid || workflow.Output(item.workflowPublishedOutput) != outputs[seen] {
				t.Fatalf("missing or repeated artifact at position %d", seen)
			}
			seen++
		}
		if p.NextAfterID == "" {
			break
		}
		if p.NextAfterID <= cursor {
			t.Fatal("cursor did not advance")
		}
		cursor = p.NextAfterID
	}
	if cursor == "" || seen != len(outputs) {
		t.Fatalf("incomplete pagination: %d of %d", seen, len(outputs))
	}
	if _, err := workflowStatePage(r, "missing"); err == nil {
		t.Fatal("unknown cursor accepted")
	}
}
