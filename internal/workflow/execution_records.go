package workflow

import (
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	Approved            = "approved"
	MaxPublicationBytes = 128 << 10
	MaxInputTextBytes   = 256 << 10
)

// An output is scoped by its producing node and attempt. An input pins that
// exact version, including both ends of the artifact edge.
type Output struct {
	PortID   string `json:"port_id"`
	TypeID   string `json:"type_id"`
	Modality string `json:"modality"`
	SHA256   string `json:"sha256"`
	Bytes    int    `json:"bytes"`
}

type Input struct {
	NodeID     string `json:"node_id"`
	AttemptNo  int    `json:"attempt_no"`
	OutputPort string `json:"output_port"`
	InputPort  string `json:"input_port"`
	TypeID     string `json:"type_id"`
	Modality   string `json:"modality"`
	SHA256     string `json:"sha256"`
	Bytes      int    `json:"bytes"`
}

// PortBudget counts one publication or injection. An input may combine
// several publications, but each pinned version still fits one publication.
type PortBudget struct {
	GateInputs bool // Human gates can review several media versions at once.
	textBytes  int
	media      bool
}

func (b *PortBudget) Add(modality string, size int) bool {
	return b.add(modality, size, MaxPublicationBytes)
}

func (b *PortBudget) AddInput(modality string, size int) bool {
	return b.add(modality, size, MaxInputTextBytes)
}

func (b *PortBudget) add(modality string, size, textLimit int) bool {
	switch modality {
	case agentprofile.Text:
		if size < 0 || size > MaxPublicationBytes || size > textLimit-b.textBytes {
			return false
		}
		b.textBytes += size
		return true
	case agentprofile.Image:
		if size > providerapi.MaxImageBytes {
			return false
		}
	case agentprofile.Video:
		if size > providerapi.MaxVideoBytes {
			return false
		}
	default:
		return false
	}
	if size <= 0 || b.media && !b.GateInputs {
		return false
	}
	b.media = true
	return true
}

// Attempt travels with run.started or task.admitted. Their physical sequence
// is the admission sequence, and their enclosing row owns the call identity.
type Attempt struct {
	NodeID    string  `json:"workflow_node_id"`
	AttemptNo int     `json:"attempt_no"`
	Inputs    []Input `json:"inputs,omitempty"`
}

type Gate struct {
	NodeID string  `json:"workflow_node_id"`
	Inputs []Input `json:"inputs,omitempty"`
}

type ReworkAction struct {
	EdgeID    string `json:"edge_id"`
	ReviewSeq int64  `json:"review_seq"`
}

type Decision struct {
	Reason    string `json:"reason"`
	NodeID    string `json:"node_id,omitempty"`
	EdgeID    string `json:"edge_id,omitempty"`
	AttemptNo int    `json:"attempt_no,omitempty"`
	ReviewSeq int64  `json:"review_seq,omitempty"`
}

func (o *Output) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{
		"port_id": &o.PortID, "type_id": &o.TypeID, "modality": &o.Modality, "sha256": &o.SHA256, "bytes": &o.Bytes,
	})
}

func (i *Input) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{
		"node_id": &i.NodeID, "attempt_no": &i.AttemptNo, "output_port": &i.OutputPort, "input_port": &i.InputPort,
		"type_id": &i.TypeID, "modality": &i.Modality, "sha256": &i.SHA256, "bytes": &i.Bytes,
	})
}

func (a *Attempt) UnmarshalJSON(raw []byte) error {
	var next Attempt
	if err := decodeFields(raw, map[string]any{
		"workflow_node_id": &next.NodeID, "attempt_no": &next.AttemptNo, "inputs": &next.Inputs,
	}, "inputs"); err != nil {
		return err
	}
	*a = next
	return nil
}

func (g *Gate) UnmarshalJSON(raw []byte) error {
	var next Gate
	if err := decodeFields(raw, map[string]any{"workflow_node_id": &next.NodeID, "inputs": &next.Inputs}, "inputs"); err != nil {
		return err
	}
	*g = next
	return nil
}

func (a *ReworkAction) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{"edge_id": &a.EdgeID, "review_seq": &a.ReviewSeq})
}

func (d *Decision) UnmarshalJSON(raw []byte) error {
	var next Decision
	if err := decodeFields(raw, map[string]any{
		"reason": &next.Reason, "node_id": &next.NodeID, "edge_id": &next.EdgeID,
		"attempt_no": &next.AttemptNo, "review_seq": &next.ReviewSeq,
	}, "node_id", "edge_id", "attempt_no", "review_seq"); err != nil {
		return err
	}
	*d = next
	return nil
}

// A planet can only forward the video pinned at its admission.
func (o Output) ValidVideoSource(inputs []Input) bool {
	return o.Modality != agentprofile.Video || slices.ContainsFunc(inputs, func(in Input) bool {
		return in.Modality == agentprofile.Video && in.SHA256 == o.SHA256 && in.Bytes == o.Bytes
	})
}

func (n Node) checkedOutputs(outputs []Output, inputs []Input) ([]Output, error) {
	if len(outputs) != len(n.Outputs) {
		return nil, n.invalid("outputs", "expected one output per declared port")
	}
	if len(outputs) == 0 {
		return nil, nil
	}
	out := slices.Clone(outputs)
	slices.SortFunc(out, func(a, b Output) int { return strings.Compare(a.PortID, b.PortID) })
	var budget PortBudget
	for i, o := range out {
		if n.Outputs[i] != (Port{o.PortID, o.TypeID, o.Modality}) || !driver.ValidProfileRevision(o.SHA256) ||
			!budget.Add(o.Modality, o.Bytes) {
			return nil, n.invalid("outputs", "invalid port, digest or byte count")
		}
		if n.Kind == Planet && !o.ValidVideoSource(inputs) {
			return nil, n.invalid("outputs", "video does not match the admitted input")
		}
	}
	return out, nil
}
