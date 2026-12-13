package localipc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowMediaPortLimits(t *testing.T) {
	d := graphTestDelta()
	n := d.Changes[0].Node
	n.OutputAttemptNo = n.AttemptNo
	text := workflow.Output{PortID: "notes", TypeID: "document", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: workflow.MaxPublicationBytes}
	n.Outputs = []workflow.Output{text, {PortID: "picture", TypeID: "photo", Modality: "image", SHA256: text.SHA256, Bytes: providerapi.MaxImageBytes}}
	video := workflow.Input{NodeID: "source", OutputPort: "out", InputPort: "in", TypeID: "clip", AttemptNo: 1, Modality: "video", SHA256: text.SHA256, Bytes: providerapi.MaxVideoBytes}
	n.Inputs = []workflow.Input{video}
	check := func(want bool) {
		t.Helper()
		raw, err := json.Marshal(n)
		if err != nil || (json.Unmarshal(raw, new(WorkflowNode)) == nil) != want {
			t.Fatalf("expected valid=%t for %s", want, raw)
		}
	}
	check(true)
	n.Outputs[1].Bytes++
	check(false)
	n.Outputs[1].Bytes = 0
	check(false)
	n.Outputs[1] = text
	n.Outputs[1].PortID, n.Outputs[1].Bytes = "more", 1
	check(false)
	n.Outputs = n.Outputs[:1]
	n.Inputs[0].Bytes++
	check(false)
	n.Inputs[0].Bytes--
	n.Outputs[0].Modality, n.Outputs[0].Bytes = "video", video.Bytes
	if !validWorkflowItems(d.Changes, d.TreeID, d.StateSeq, true) {
		t.Fatal("rejected forwarded video")
	}
	n.Outputs[0].Bytes--
	if validWorkflowItems(d.Changes, d.TreeID, d.StateSeq, true) {
		t.Fatal("accepted substituted video")
	}
	n.Outputs, n.OutputAttemptNo = nil, 0
	video.InputPort = "second"
	n.Inputs = []workflow.Input{video, n.Inputs[0]}
	check(false)
	n.AttemptNo = 0
	n.Status, n.InteractionID = workflow.NodeWaiting, "7"
	check(true)
}
