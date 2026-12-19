package core

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Only user media in the pending replay belongs here. Assistant outputs and
// inputs injected for an earlier workflow attempt are not replay inputs.
func (c *Core) checkMediaCapabilities(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, replay []providerapi.MediaRef, input *providerapi.MediaRef, output string) error {
	if input == nil {
		return c.checkTurnModalities(snapshot, selected, profile, replay, agentprofile.Text, cmp.Or(output, agentprofile.Text))
	}
	return c.checkTurnModalities(snapshot, selected, profile, replay, mediaInputModality(*input), cmp.Or(output, agentprofile.Text), *input)
}

func (c *Core) checkMediaInputs(choice rootChoice, replay, refs []providerapi.MediaRef, skeleton int) error {
	snapshot, selected, profile := choice.snapshot, choice.spec.Selection, choice.template
	if len(refs) == 0 && len(replay) == 0 {
		return c.checkMediaCapabilities(snapshot, selected, profile, replay, nil, "")
	}
	if providerapi.ValidateTurnMedia(refs) != nil {
		return driver.ModalityUnsupported
	}
	in := agentprofile.Text
	if len(refs) != 0 {
		in = mediaInputModality(refs[0])
	}
	// The largest inline block is Anthropic's nested base64 source. Include
	// its punctuation, array separator and MIME even for image-only inputs.
	for _, group := range [][]providerapi.MediaRef{replay, refs} {
		for _, ref := range group {
			skeleton += 128 + len(ref.MIME)
		}
	}
	if choice.adapter.kind == nativeDriver {
		skeleton += choice.nativeEnvelopeBytes()
	} else {
		// Official agents own their history. Reserve the JSONL framing,
		// escaped session ID, and any client-composed instructions.
		skeleton += (32 << 10) + jsonTextBytes(choice.spec.Rules.Text)
	}
	return c.checkMediaRequest(snapshot, selected, profile, replay, in, agentprofile.Text, refs, skeleton)
}

func jsonTextBytes(text string) int {
	raw, _ := json.Marshal(text)
	return len(raw)
}

func (choice rootChoice) nativeEnvelopeBytes() int {
	spec := choice.spec
	// Reserve 128 KiB for built-in tool schemas, the task directory (32 KiB
	// before escaping), skill catalog and fixed system/stream fields. Rules,
	// configured tools and command arguments vary independently of that cap.
	size := (128 << 10) + jsonTextBytes(spec.Rules.Text) + jsonTextBytes(spec.Workspace) +
		jsonTextBytes(choice.binding.modelID) + 3*jsonTextBytes(spec.Selection.Model) + jsonTextBytes(choice.evidence.TurnEffort)
	if mcp := choice.snapshot.MCP; mcp.IsEnabled() && spec.Selection.Permission&driver.MCP != 0 {
		for name := range mcp.Servers {
			size += 1024 + 3*jsonTextBytes(name)
		}
	}
	return size
}

func imageInputBytes(snapshot *providerconfig.Snapshot, input string, native bool) int {
	size := jsonTextBytes(input)
	if command, ok := strings.CutPrefix(input, "/"); native && ok {
		id, args, _ := strings.Cut(command, " ")
		if cmd, ok := snapshot.Chat.LookupCommand(id); ok {
			// Count template expansion without allocating repeated arguments.
			copies := strings.Count(cmd.Template, "$ARGUMENTS")
			if copies == 0 {
				copies = strings.Count(cmd.Template, "$0")
			}
			size += jsonTextBytes(cmd.Template) + max(0, copies-1)*jsonTextBytes(args)
		} else if snapshot.Chat.SkillsEnabled() {
			size += 6 << 20 // a 1 MiB skill body with worst-case JSON escaping
		}
	}
	return size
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
	// Workflow media ports still use the single Native planet contract.
	if selected.Driver != driver.NativeID && (need.Input == agentprofile.Image || need.Input == agentprofile.Video || need.Output == agentprofile.Image) {
		return driver.ModalityUnsupported
	}
	return c.checkTurnModalities(snapshot, selected, profile, nil, need.Input, need.Output)
}

func (c *Core) checkTurnModalities(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, replay []providerapi.MediaRef, input, output string, refs ...providerapi.MediaRef) error {
	return c.checkMediaRequest(snapshot, selected, profile, replay, input, output, refs, 0)
}

func (c *Core) checkMediaRequest(snapshot *providerconfig.Snapshot, selected driver.Selection, profile *agentprofile.ProfileV1, replay []providerapi.MediaRef, input, output string, refs []providerapi.MediaRef, skeleton int) error {
	if profile != nil {
		if err := profile.CheckTurnModalities(input, output); err != nil {
			return err
		}
	}
	// Preserve the single media kind across a Native replay.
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
	caps := providerconfig.DriverMedia(adapter.caps)
	if adapter.kind != officialDriver {
		// Resolve the admitted reference, never the profile slot or wire ID.
		model, err := snapshot.Resolve(selected.Model)
		if err != nil {
			return err
		}
		caps = model.MediaCapabilities(adapter.caps)
	}
	if input == agentprofile.Image {
		if err := checkImageLimits(caps, replay, refs, skeleton); err != nil {
			return err
		}
	}
	if input == agentprofile.Video && !caps.VideoInput ||
		output != "" && output != agentprofile.Text && (output != agentprofile.Image || !caps.ImageOutput) {
		return driver.ModalityUnsupported
	}
	return nil
}

// Count is per turn. The byte budget includes all images replayed in the
// request. Historical tree validation supplies zero for the live skeleton.
func checkImageLimits(caps providerconfig.MediaCapabilities, replay, refs []providerapi.MediaRef, skeleton int) error {
	if !caps.ImageInput || len(refs) > caps.MaxImagesPerTurn {
		return driver.ModalityUnsupported
	}
	remaining := caps.MaxImageRequestBytes - skeleton
	for _, group := range [][]providerapi.MediaRef{replay, refs} {
		for _, ref := range group {
			if ref.IsVideo() || ref.Bytes > caps.MaxImageBytes {
				return driver.ModalityUnsupported
			}
			if caps.MaxImageRequestBytes != 0 {
				remaining -= base64.StdEncoding.EncodedLen(ref.Bytes)
				if remaining < 0 {
					return providerapi.WithFailure(localipc.CommandError("invalid_input"), providerapi.NewFailure("invalid_request"))
				}
			}
		}
	}
	return nil
}
