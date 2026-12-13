package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func exampleGraph(t *testing.T) WorkflowV1 {
	t.Helper()
	raw, err := os.ReadFile("../../configs/workflow.json.example")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWorkflowRevisionAndOverride(t *testing.T) {
	host, p := exampleGraph(t), exampleGraph(t)
	if err := host.Validate(); err != nil {
		t.Fatal(err)
	}
	ref, err := host.Ref(driver.GlobalScope)
	if err != nil || !ref.Valid() {
		t.Fatal(ref, err)
	}
	slices.Reverse(p.Edges)
	slices.Reverse(p.Nodes)
	p.Nodes[1].Required, p.Nodes[1].MaxRetries = nil, nil
	if other, err := p.Ref(driver.ProjectScope); err != nil || other.Revision != ref.Revision {
		t.Fatal(other, err)
	}
	p.Nodes[0].Layout.X++
	if other, err := p.Ref(driver.ProjectScope); err != nil || other.Revision == ref.Revision || CheckOverride(host, p) != nil {
		t.Fatal(other, err)
	}
	p.Limits.MaxTotalAttempts = 3
	*p.Nodes[3].MaxRetries = 0
	if err := CheckOverride(host, p); err != nil {
		t.Fatal(err)
	}
	*p.Nodes[3].MaxRetries = 2
	if CheckOverride(host, p) == nil {
		t.Fatal("increased retries")
	}
	raw, _ := host.MarshalJSON()
	for _, bad := range [][]byte{
		bytes.Replace(raw, []byte(`"x":0`), []byte(`"x":0,"\u0078":1`), 1),
		bytes.Replace(raw, []byte(`"nodes":`), []byte(`"revision":"forged","nodes":`), 1),
	} {
		if _, err := Decode(bad); err == nil {
			t.Fatal("accepted duplicate or forged field")
		}
	}
	b, _ := json.Marshal(ref)
	if json.Unmarshal(bytes.Replace(b, []byte(`"scope":`), []byte(`"scope":"global","scope":`), 1), &ref) == nil {
		t.Fatal("accepted duplicate scope")
	}
}

func TestWorkflowConstraints(t *testing.T) {
	for name, change := range map[string]func(*WorkflowV1){
		"cycle": func(w *WorkflowV1) {
			w.Edges = append(w.Edges, Edge{EdgeID: "back", Kind: Precedes, From: "gate", To: "draft"})
		},
		"backward target":    func(w *WorkflowV1) { w.Edges[4].To = "publish" },
		"duplicate producer": func(w *WorkflowV1) { w.Edges[5].To, w.Edges[5].InputPort = "gate", "review" },
		"type":               func(w *WorkflowV1) { w.Nodes[1].Inputs[0].TypeID = "other" },
		"modality":           func(w *WorkflowV1) { w.Nodes[1].Inputs[0].Modality = "image" },
		"missing profile":    func(w *WorkflowV1) { w.Nodes[0].ProfileRef = nil },
		"required closure":   func(w *WorkflowV1) { w.Nodes[0].Required = new(false); w.Limits.MaxTotalAttempts = 2 },
	} {
		w := exampleGraph(t)
		change(&w)
		raw, err := w.MarshalJSON()
		read, decodeErr := Decode(raw)
		if err != nil || decodeErr != nil || !errors.Is(read.Validate(), ErrInvalid) {
			t.Errorf("%s: expected a readable but invalid graph, got %v, %v", name, err, decodeErr)
		}
	}
	w := exampleGraph(t)
	w.Nodes[0].Outputs[0].Modality, w.Nodes[1].Inputs[0].Modality, w.Nodes[2].Inputs[0].Modality = "image", "image", "image"
	p := agentprofile.ProfileV1{Kind: Planet, State: Active, ProfileID: "writer", OutputModalities: []string{"image"}}
	if w.Validate() != nil || w.Nodes[0].ValidateProfile(p) != nil {
		t.Fatal("matching image ports must be storable")
	}
	p.Kind = Star
	if w.Nodes[0].ValidateProfile(p) == nil {
		t.Fatal("accepted reversed profile kind")
	}
}
