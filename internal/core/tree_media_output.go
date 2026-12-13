package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type workflowMediaVersion struct {
	nodeID    string
	attemptNo int
}

func (s *treeState) checkFinishMedia(row finishRecord) error {
	root := s.view.TreeID
	want := s.calls[root].generateImage && row.State == completed
	if (row.Media != nil) != want {
		return errors.New("root output does not match the admitted image request")
	}
	if ref := row.Media; ref != nil {
		_, used := s.media[ref.MediaID]
		if used || !s.rulesReady(root) || ref.Validate() != nil || ref.MIME != "image/webp" ||
			ref.TreeID != root || ref.WorkspaceKey != workspaceKey(s.workspaceID) {
			return errors.New("invalid committed root image")
		}
	}
	return nil
}

// Seed and End check all ports and the exact call. Reproduce the host's
// media port from the private reference before accepting that transition.
func (s *treeState) checkWorkflowPublication(nodeID string, outputs []workflow.Output, ref *providerapi.MediaRef) error {
	for _, out := range outputs {
		if out.Modality == agentprofile.Text {
			continue
		}
		if ref == nil {
			return errors.New("missing workflow output media")
		}
		node, _ := s.workflow.Graph.Node(nodeID)
		want, err := s.workflowMediaOutput(node, *ref)
		if err != nil || out != want {
			return errors.New("workflow output does not match the bound media")
		}
		ref = nil
	}
	if ref != nil {
		return errors.New("unexpected workflow output media")
	}
	return nil
}

// Only apply installs a binding. A seed or forwarded video already has an
// owner and does not become exportable by passing through an output port.
func (s *treeState) bindWorkflowMedia(nodeID string, ref providerapi.MediaRef) {
	version := workflowMediaVersion{nodeID, s.workflow.Nodes[nodeID].OutputAttemptNo}
	s.workflowMedia[version] = ref.MediaID
	if !ref.IsVideo() && nodeID != s.workflow.Graph.StarID() {
		s.bindGeneratedImage(ref)
	}
}

func (s *treeState) bindGeneratedImage(ref providerapi.MediaRef) {
	s.media[ref.MediaID] = ref
	s.generatedImages[ref.MediaID] = true
}

func (s *treeState) generatedImage(id string) (providerapi.MediaRef, bool) {
	if !s.generatedImages[id] {
		return providerapi.MediaRef{}, false
	}
	ref, ok := s.media[id]
	return ref, ok
}
