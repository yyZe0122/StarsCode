package core

import (
	"cmp"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Only user media in the pending replay belongs here. Assistant outputs and
// inputs injected for an earlier workflow attempt are not replay inputs.
func (c *Core) checkMediaCapabilities(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, replay []providerapi.MediaRef, input *providerapi.MediaRef, output string) error {
	in := agentprofile.Text
	if input != nil {
		in = mediaInputModality(*input)
	}
	return c.checkTurnModalities(snapshot, selected, profile, replay, in, cmp.Or(output, agentprofile.Text))
}

// The store has already validated the reference's MIME. A staged upload
// need not have a tree ID until the new backend has opened.
func mediaInputModality(ref providerapi.MediaRef) string {
	if ref.IsVideo() {
		return agentprofile.Video
	}
	return agentprofile.Image
}

func (c *Core) checkWorkflowMedia(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, n workflow.Node) error {
	if n.Kind == workflow.HumanGate {
		return nil
	}
	need, err := n.MediaRequirements()
	if err != nil {
		return err
	}
	// ValidateProfile already matched all explicit ports, including host
	// transfers. A node without ports still needs an ordinary text turn.
	if len(n.Inputs) == 0 {
		need.Input = agentprofile.Text
	}
	if len(n.Outputs) == 0 {
		need.Output = agentprofile.Text
	}
	return c.checkTurnModalities(snapshot, selected, profile, nil, need.Input, need.Output)
}

func (c *Core) checkTurnModalities(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, replay []providerapi.MediaRef, input, output string) error {
	if profile != nil {
		if err := profile.CheckTurnModalities(input, output); err != nil {
			return err
		}
	}
	// Multiple turns can contribute media of the same kind. No supported
	// protocol accepts both image and video in one request.
	for _, ref := range replay {
		kind := mediaInputModality(ref)
		if input == kind {
			continue
		}
		if input != agentprofile.Text || profile != nil && profile.CheckTurnModalities(kind, "") != nil {
			return driver.ModalityUnsupported
		}
		input = kind
	}
	if (input == "" || input == agentprofile.Text) && (output == "" || output == agentprofile.Text) {
		return nil
	}
	adapter := c.drivers[selected.Driver]
	if adapter.kind == officialDriver {
		return driver.ModalityUnsupported
	}
	// Resolve the admitted reference, never the profile's slot, first model
	// or wire ID. An amendment can select a different model for one attempt.
	model, err := snapshot.Resolve(selected.Model)
	if err != nil {
		return err
	}
	caps := model.MediaCapabilities(adapter.caps)
	if input == agentprofile.Image && !caps.ImageInput || input == agentprofile.Video && !caps.VideoInput ||
		output != "" && output != agentprofile.Text && (output != agentprofile.Image || !caps.ImageOutput) {
		return driver.ModalityUnsupported
	}
	return nil
}
