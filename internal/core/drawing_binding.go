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
	if !root || b.Identity == "" || !drawingDriver(selected.Driver) ||
		d.Active && d.target(selected.Model) == "" ||
		d.Self && (d.Dedicated.Model != "" || selected.Driver != driver.NativeID) ||
		(d.Active && selected.Driver != driver.NativeID) != b.HostTools.GenerateImageRegistered {
		return driver.BindingMismatch
	}
	if t := d.Dedicated; t.Model != "" && (t.CatalogKey == "" ||
		t.Model == selected.Model && (selected.Driver != driver.NativeID || t.Identity != b.Identity || t.AuthFields != b.AuthFields) ||
		t.Model == b.Compact.Model && t != b.Compact) {
		return driver.BindingMismatch
	}
	return nil
}

func drawingDriver(id string) bool {
	return id == driver.NativeID || id == providerconfig.CodexDriver || id == providerconfig.ClaudeDriver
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
	if base.star != nil || !drawingDriver(selected.Driver) {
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
			target, err := prepareNative(nil, snapshot, driver.Selection{Driver: driver.NativeID, Model: ref})
			if err == providerconfig.ErrInstanceDisabled {
				return err
			}
			if err != nil {
				// A missing key on a new segment disables drawing, including
				// self-generation. Ordinary text does not require this key.
				return nil
			}
			connection := target.evidence()
			d.Dedicated = compactBinding{Model: ref, CatalogKey: snapshot.ModelCatalogKey(ref),
				Identity: connection.Identity, AuthFields: connection.AuthFields}
		}
	}
	if d.Dedicated.Model == "" && (base.prior.Identity == "" || handoff || base.selection.Model != selected.Model) {
		_, err := c.drawingModel(snapshot, selected.Model)
		d.Self = selected.Driver == driver.NativeID && err == nil
	}
	d.Active = false
	if ref := d.target(selected.Model); negotiated && ref != "" {
		_, err := c.drawingModel(snapshot, ref)
		if err == providerconfig.ErrInstanceDisabled {
			return err
		}
		d.Active = err == nil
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
