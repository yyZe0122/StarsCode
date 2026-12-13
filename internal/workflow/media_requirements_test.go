package workflow

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestNodeMediaRequirements(t *testing.T) {
	image, video := Port{Modality: "image"}, Port{Modality: "video"}
	for _, tc := range []struct {
		node Node
		want MediaRequirements
	}{
		{Node{Kind: HumanGate, Inputs: []Port{image, video}}, MediaRequirements{}},
		{Node{Kind: Star, Outputs: []Port{image}}, MediaRequirements{}},
		{Node{Kind: Star, Outputs: []Port{video}}, MediaRequirements{}},
		{Node{Kind: Planet, Inputs: []Port{video}, Outputs: []Port{video}}, MediaRequirements{Input: "video"}},
		{Node{Kind: Planet, Inputs: []Port{image}, Outputs: []Port{image}}, MediaRequirements{Input: "image", Output: "image"}},
	} {
		if got, err := tc.node.MediaRequirements(); err != nil || got != tc.want {
			t.Fatalf("%+v: %+v, %v", tc.node, got, err)
		}
	}
	for _, n := range []Node{
		{Kind: Star, Outputs: []Port{image, video}},
		{Kind: Planet, Inputs: []Port{image, image}},
		{Kind: Planet, Inputs: []Port{image, video}},
		{Kind: Planet, Outputs: []Port{image, image}},
		{Kind: Planet, Outputs: []Port{video}},
		{Kind: Planet, Inputs: []Port{video}, Outputs: []Port{video, video}},
		{Kind: Planet, Inputs: []Port{video}, Outputs: []Port{image, video}},
	} {
		if _, err := n.MediaRequirements(); err != driver.ModalityUnsupported {
			t.Fatalf("accepted unsupported node %+v: %v", n, err)
		}
	}
}
