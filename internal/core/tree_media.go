package core

import (
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Only ordinary user messages follow a Native session across model changes.
// A handoff opens a different backend even though the tree ID stays the same.
func (s *treeState) rootMedia(selected driver.Selection) []providerapi.MediaRef {
	ids := s.rootMediaIDs[selected.BackendRef]
	if selected.Driver != driver.NativeID || len(ids) == 0 {
		return nil
	}
	refs := make([]providerapi.MediaRef, len(ids))
	for i, id := range ids {
		refs[i] = s.media[id]
	}
	return refs
}

func (r startRecord) hasMedia() bool {
	return r.Media != nil || r.Attachments != nil
}

func (r startRecord) inputMedia() []providerapi.MediaRef {
	if r.Media != nil {
		return []providerapi.MediaRef{*r.Media}
	}
	return r.Attachments
}

// This is the published envelope only. Replay never consults local
// credentials, current model configuration or transport discovery.
func (r v2DriverRule) acceptsMedia(refs []providerapi.MediaRef) bool {
	if len(refs) == 0 {
		return true
	}
	if refs[0].IsVideo() {
		return len(refs) == 1 && r.extensions.VideoInput
	}
	return checkImageLimits(providerconfig.DriverMedia(r.extensions), nil, refs, 0) == nil
}

func (s *treeState) checkStartMedia(row startRecord, rule v2DriverRule) error {
	refs := row.inputMedia()
	if row.Attachments != nil && (row.Media != nil || len(row.Attachments) < 2 || row.WorkflowGraph != nil) ||
		providerapi.ValidateTurnMedia(refs) != nil {
		return errors.New("invalid committed attachment list")
	}
	if d := row.Binding.Drawing; d.Allowed {
		if row.OutputModality != "" || row.WorkflowAttempt != nil || row.InputVersion != inputVersion ||
			row.InteractionVersion != interactionVersion || d.Active && (row.Media != nil && row.Media.IsVideo() ||
			slices.ContainsFunc(s.rootMedia(driver.Selection(row.Selection)), providerapi.MediaRef.IsVideo)) {
			return errors.New("invalid optional drawing authorization")
		}
	}
	if row.OutputModality != "" && (row.OutputModality != agentprofile.Image || row.Selection.Driver != driver.NativeID ||
		row.WorkflowAttempt != nil || row.InputVersion != inputVersion || row.InteractionVersion != interactionVersion) {
		return errors.New("invalid committed root image request")
	}
	for _, ref := range refs {
		if ref.Validate() != nil || ref.WorkspaceKey != workspaceKey(row.WorkspaceID) ||
			ref.TreeID != s.view.TreeID || row.Handoff != nil || row.InputVersion != inputVersion {
			return errors.New("invalid committed root media")
		}
		if prior, ok := s.media[ref.MediaID]; ok && prior != ref {
			return errors.New("conflicting committed media metadata")
		}
	}
	// Only the initial workflow start carries the graph. Its supervisor
	// may forward a seed without receiving the media as a model input.
	if row.WorkflowGraph == nil {
		if row.SeedPortID != "" || row.hasMedia() && (row.WorkflowAttempt != nil || !rule.acceptsMedia(refs)) {
			return errors.New("unexpected root media or seed port")
		}
		return nil
	}
	star, _ := row.WorkflowGraph.Node(row.WorkflowGraph.StarID())
	var portID string
	for _, p := range star.Outputs {
		if p.Modality == agentprofile.Text {
			continue
		}
		if row.Media == nil || !row.Media.IsVideo() && row.Media.Bytes > providerapi.MaxImageBytes || p.Modality != mediaInputModality(*row.Media) || portID != "" {
			return errors.New("unsupported workflow seed ports")
		}
		portID = p.PortID
	}
	if row.SeedPortID != portID || (row.Media != nil) != (portID != "") {
		return errors.New("workflow seed does not match the declared port")
	}
	return nil
}

// Each publication has at most one media port. Its ID stays private even
// when the graph retains an invalidated version with an identical digest.
func (s *treeState) workflowInputMedia(in workflow.Input) (providerapi.MediaRef, bool) {
	id, ok := s.workflowMedia[workflowMediaVersion{in.NodeID, in.AttemptNo}]
	if !ok || in.Modality == agentprofile.Text {
		return providerapi.MediaRef{}, false
	}
	producer := s.workflow.Nodes[in.NodeID]
	out := workflow.Output{PortID: in.OutputPort, TypeID: in.TypeID, Modality: in.Modality, SHA256: in.SHA256, Bytes: in.Bytes}
	if !producer.Valid || producer.OutputAttemptNo != in.AttemptNo || !slices.Contains(producer.Outputs, out) {
		return providerapi.MediaRef{}, false
	}
	ref, ok := s.media[id]
	return ref, ok
}

func (s *treeState) checkWorkflowInputMedia(inputs []workflow.Input, ref *providerapi.MediaRef) error {
	for _, in := range inputs {
		if in.Modality == agentprofile.Text {
			continue
		}
		want, ok := s.workflowInputMedia(in)
		if !ok || ref == nil || *ref != want {
			return errors.New("workflow media does not match the admitted input")
		}
		ref = nil // A second non-text input cannot reuse this authorization.
	}
	if ref != nil {
		return errors.New("unexpected workflow input media")
	}
	return nil
}
