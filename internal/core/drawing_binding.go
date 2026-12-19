package core

import (
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Allowed is the initial ceiling. The recipient stays fixed for a session
// segment, except that self-generation follows explicit Native model changes.
// Active records actual authorization on this invocation (including its ACK).
type drawingBinding struct {
	Allowed   bool           `json:"allowed"`
	Dedicated compactBinding `json:"dedicated,omitzero"`
	Self      bool           `json:"self,omitempty"`
	Active    bool           `json:"active,omitempty"`
}

func (d *drawingBinding) UnmarshalJSON(raw []byte) error {
	if err := decodeRecordFields(raw, map[string]any{"allowed": &d.Allowed}, map[string]any{
		"dedicated": &d.Dedicated, "self": &d.Self, "active": &d.Active,
	}); err != nil || !d.Allowed {
		return driver.BindingMismatch
	}
	return nil
}

func (d drawingBinding) target(chat string) string {
	if d.Self {
		return chat
	}
	return d.Dedicated.Model
}

func (b sessionBinding) checkDrawing(selected driver.Selection, root bool) error {
	d := b.Drawing
	if !d.Allowed {
		if d != (drawingBinding{}) || b.HostTools.GenerateImageRegistered {
			return driver.BindingMismatch
		}
		return nil
	}
	rule := publishedV2DriverRules[selected.Driver]
	if !root || b.Identity == "" || !rule.drawing ||
		d.Active && d.target(selected.Model) == "" ||
		d.Self && (d.Dedicated.Model != "" || rule.official) ||
		(d.Active && rule.official) != b.HostTools.GenerateImageRegistered {
		return driver.BindingMismatch
	}
	if t := d.Dedicated; t.Model != "" && t.Unavailable == "" && (t.CatalogKey == "" ||
		t.Model == selected.Model && (rule.official || t.Identity != b.Identity || t.AuthFields != b.AuthFields) ||
		t.Model == b.Compact.Model && t != b.Compact) {
		return driver.BindingMismatch
	}
	return nil
}

func (c *Core) drawingModel(snapshot *providerconfig.Snapshot, ref string) (*providerconfig.Resolved, error) {
	id, err := snapshot.ModelDriver(ref)
	if err == providerconfig.ErrInstanceDisabled {
		return nil, err
	}
	if err != nil || id != driver.NativeID {
		return nil, driver.ModalityUnsupported
	}
	model, err := snapshot.Resolve(ref)
	if err != nil {
		return nil, err
	}
	if !model.MediaCapabilities(c.drivers[driver.NativeID].caps).ImageOutput {
		return nil, driver.ModalityUnsupported
	}
	return model, nil
}

func (c *Core) bindDrawing(choice *rootChoice, base rootCandidate, negotiated, handoff bool) error {
	snapshot, selected := choice.snapshot, choice.binding.selection
	// A resume retains its frozen ceiling even if the live adapter no longer
	// offers drawing. A registered official tool still requires an active grant.
	if base.star != nil || !choice.adapter.drawing && selected.BackendRef == "" {
		return nil
	}
	d := base.prior.Drawing
	roleAllows := base.template == nil || base.template.CheckTurnModalities(agentprofile.Text, agentprofile.Image) == nil
	if base.prior.Identity == "" {
		d.Allowed = negotiated && roleAllows
	} else if d.Allowed && !roleAllows {
		return driver.PermissionUnsupported
	}
	if !d.Allowed {
		return nil
	}
	if base.prior.Identity == "" || handoff {
		d = drawingBinding{Allowed: true}
		if ref := snapshot.Roles[providerconfig.RoleImage]; ref != "" {
			d.Dedicated = auxiliaryBinding(snapshot, ref)
			if d.Dedicated.CatalogKey == "" && d.Dedicated.Unavailable == "" {
				d.Dedicated = compactBinding{Model: ref, Unavailable: "model_unavailable"}
			}
		}
	}
	if d.Dedicated.Model == "" && (base.prior.Identity == "" || handoff || base.selection.Model != selected.Model) {
		_, err := c.drawingModel(snapshot, selected.Model)
		d.Self = choice.adapter.kind == nativeDriver && err == nil
	}
	d.Active = false
	// Registration is frozen. A dedicated recipient is checked before the
	// tool runs, so a removed key cannot prevent a text-only resume.
	if choice.adapter.drawing && negotiated {
		d.Active = d.Dedicated.Model != "" || d.Self
	}
	if choice.adapter.kind == officialDriver {
		if selected.BackendRef != "" {
			// A resumed UUID cannot add registrations, and a previously
			// registered tool cannot be resumed after losing permission.
			if choice.evidence.HostTools.GenerateImageRegistered && !d.Active {
				return driver.PermissionUnsupported
			}
			d.Active = choice.evidence.HostTools.GenerateImageRegistered
		} else {
			choice.evidence.HostTools.GenerateImageRegistered = d.Active
		}
	}
	choice.evidence.Drawing = d
	return nil
}
