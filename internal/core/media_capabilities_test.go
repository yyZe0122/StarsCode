package core

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func mediaSelectionCore(t *testing.T) (*Core, string) {
	t.Helper()
	config := t.TempDir()
	writeSelectionConfig(t, config, `{"model":"r/text","models":{"subagent":"r/vendor/draw"},
		"provider":{
			"r":{"protocol":"openai-responses","options":{"baseURL":"https://example.invalid"},
				"models":{"text":{},"vendor/draw":{"id":"wire","imageInput":true,"imageOutput":true}}},
			"chat":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},
				"models":{"m":{"imageInput":true,"imageOutput":true}}},
			"g":{"protocol":"gemini-generate-content","options":{"baseURL":"https://example.invalid"},
				"models":{"m":{"videoInput":true}}}},
		"chat":{"task":{"enabled":true}}}`)
	return startTestCore(t, config, newTestListener(), nil, noACPBackend(t)), config
}

func TestMediaCapabilitiesSelectionAndReplay(t *testing.T) {
	c, _ := mediaSelectionCore(t)
	snapshot, err := c.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	image, video := providerapi.MediaRef{MIME: "image/webp"}, providerapi.MediaRef{MIME: "video/mp4"}
	text := &agentprofile.ProfileV1{}
	both := &agentprofile.ProfileV1{InputModalities: []string{"text", "image"}, OutputModalities: []string{"image", "text"}}
	for _, tc := range []struct {
		model   string
		profile *agentprofile.ProfileV1
		replay  []providerapi.MediaRef
		input   *providerapi.MediaRef
		output  string
		want    error
	}{
		{"r/text", both, nil, nil, "", nil},
		{"r/vendor/draw", both, nil, &image, "image", nil},
		{"r/vendor/draw", text, nil, nil, "image", driver.ModalityUnsupported},
		{"r/vendor/draw", text, []providerapi.MediaRef{image}, nil, "", driver.ModalityUnsupported},
		{"r/text", nil, []providerapi.MediaRef{image}, nil, "", driver.ModalityUnsupported},
		{"chat/m", nil, nil, &image, "", nil},
		{"chat/m", nil, nil, nil, "image", driver.ModalityUnsupported},
		{"g/m", nil, []providerapi.MediaRef{video, video}, nil, "", nil},
		{"g/m", nil, []providerapi.MediaRef{image}, &video, "", driver.ModalityUnsupported},
		{"g/m", nil, nil, &video, "video", driver.ModalityUnsupported},
	} {
		selected := driver.Selection{Driver: driver.NativeID, Model: tc.model}
		if err := c.checkMediaCapabilities(snapshot, selected, tc.profile, tc.replay, tc.input, tc.output); err != tc.want {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	choice, err := c.admitRoot(snapshot, localipc.StartTurnParams{MediaOutput: true}, t.TempDir(), rootCandidate{}, false)
	if err != nil || choice.evidence.Drawing.Active {
		t.Fatal("text-only chat must not borrow the subagent image model", err)
	}
}

func TestMediaCapabilitiesWorkflowSelection(t *testing.T) {
	c, config := mediaSelectionCore(t)
	dir := t.TempDir()
	star, planet := treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "")
	star.OutputModalities = []string{"image"}
	planet.InputModalities, planet.OutputModalities = []string{"image"}, []string{"image"}
	save := workflowForCore(t, config, star, planet)
	port := []workflow.Port{{PortID: "pic", TypeID: "photo", Modality: "image"}}
	save.Workflow.Nodes[1].Outputs, save.Workflow.Nodes[2].Inputs, save.Workflow.Nodes[2].Outputs = port, port, port
	save.Workflow.Edges = append(save.Workflow.Edges, workflow.Edge{
		EdgeID: "photo", Kind: workflow.Artifact, From: "star", To: "planet", OutputPort: "pic", InputPort: "pic",
	})
	got, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: got.WorkflowWrite.Revision}
	check, err := c.WorkflowPreflight(t.Context(), localipc.WorkflowPreflightParams{Workspace: dir, Ref: ref})
	if err != nil || len(check.Nodes) != 3 || check.Nodes[1].Reason != "parent_call_required" || check.Nodes[2].State != "allowed" || c.snapshot != nil {
		t.Fatalf("seed required model media or preflight pinned a snapshot: %+v, %v", check, err)
	}
	wf := workflowTurn{ref: ref, mainModel: "r/text"}
	roots, err := c.chooseWorkflowRoot(dir, &wf, "zh")
	if err != nil || len(roots) != 1 || roots[0].spec.Selection.Model != "r/text" || roots[0].template == nil {
		t.Fatalf("seed did not freeze: %v", err)
	}
	if roots[0].spec.PromptLanguage != "zh" {
		t.Fatal("workflow admission lost the launch language")
	}
	if _, _, err := c.workflowSnapshots.Read(ref, wf.digest); err != nil {
		t.Fatal(err)
	}
	n, _ := wf.graph.Node("planet")
	parent := childParent{selection: roots[0].spec.Selection, adapter: roots[0].adapter, limits: roots[0].limits, workflow: true, workflowModel: "r/text"}
	override := NodeSpec{Selection: driver.Selection{Model: "chat/m"}}
	child, err := c.prepareChild(c.snapshot, parent, override, taskNode{}, "", &planet)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.checkWorkflowMedia(c.snapshot, child.binding.selection, &planet, n); err != driver.ModalityUnsupported {
		t.Fatalf("amendment inherited drawing from the default slot: %v", err)
	}
}
