package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// A text summary may go to a different Native model. The recipient is
// fixed for the lifetime of a private session, including after a model edit.
type compactBinding struct {
	Model       string `json:"model"`
	CatalogKey  string `json:"catalog_key,omitempty"`
	Identity    string `json:"identity_sha256"`
	Unavailable string `json:"unavailable,omitempty"`
	AuthFields  string `json:"auth_fields_sha256,omitempty"`
}

func (b *compactBinding) UnmarshalJSON(raw []byte) error {
	var fields, key *string
	if err := decodeRecordFields(raw, map[string]any{
		"model": &b.Model, "identity_sha256": &b.Identity,
	}, map[string]any{"auth_fields_sha256": &fields, "catalog_key": &key, "unavailable": &b.Unavailable}); err != nil {
		return err
	}
	_, model, ok := driver.SplitModelRef(b.Model)
	if b.Unavailable != "" {
		if !ok || b.Identity != "" || fields != nil || key != nil ||
			b.Unavailable != "model_unavailable" && b.Unavailable != "credential_unavailable" {
			return errors.New("invalid unavailable recipient")
		}
		return nil
	}
	if !ok || !ruleHashPattern.MatchString(b.Identity) || fields != nil && !ruleHashPattern.MatchString(*fields) ||
		key != nil && *key != model && *key != b.Model {
		return errors.New("invalid summary recipient")
	}
	if fields != nil {
		b.AuthFields = *fields
	}
	if key != nil {
		b.CatalogKey = *key
	}
	return nil
}

// A handoff opens a new segment but preserves the original tree ceiling.
func (b driverBinding) rootEvidence(snapshot *providerconfig.Snapshot, prior sessionBinding, handoff bool) (sessionBinding, error) {
	target := prior.Compact
	if handoff {
		target = compactBinding{}
	}
	evidence, err := b.sessionEvidence(snapshot, target)
	if err != nil {
		return sessionBinding{}, err
	}
	evidence.ConfigEffects = prior.ConfigEffects
	if prior.Identity == "" {
		evidence.ConfigEffects = providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP)
	}
	return evidence, nil
}

func (b driverBinding) sessionEvidence(snapshot *providerconfig.Snapshot, prior compactBinding) (sessionBinding, error) {
	evidence := b.evidence()
	if b.selection.Driver != driver.NativeID {
		evidence.PermissionMode = b.permissionMode
		evidence.ACPModeSHA256 = b.modeDigest
		return evidence, nil
	}
	if prior.Model != "" {
		evidence.Compact = prior // Validate the frozen recipient only when sending a summary.
		return evidence, nil
	}
	// A disabled slot has no authority to receive this session's history.
	// Later enabling compaction can still use the original chat recipient.
	model, connection := b.selection.Model, evidence
	if ref := snapshot.Roles[providerconfig.RoleCompact]; snapshot.Chat.CompactionEnabled() && ref != "" && ref != b.selection.Model {
		evidence.Compact = auxiliaryBinding(snapshot, ref)
		return evidence, nil
	}
	evidence.Compact = compactBinding{
		Model: model, CatalogKey: snapshot.ModelCatalogKey(model),
		Identity: connection.Identity, AuthFields: connection.AuthFields,
	}
	return evidence, nil
}

// A missing recipient has no authority to receive history. Record only a
// public reason, without inventing an identity or falling back to another model.
func auxiliaryBinding(snapshot *providerconfig.Snapshot, ref string) compactBinding {
	target, err := prepareNative(nil, snapshot, driver.Selection{Driver: driver.NativeID, Model: ref})
	if err != nil {
		reason := "model_unavailable"
		if snapshot.CredentialsMissing(ref) {
			reason = "credential_unavailable"
		}
		return compactBinding{Model: ref, Unavailable: reason}
	}
	connection := target.evidence()
	return compactBinding{Model: ref, CatalogKey: snapshot.ModelCatalogKey(ref), Identity: connection.Identity, AuthFields: connection.AuthFields}
}

func (c *Core) verifyCompact(snapshot *providerconfig.Snapshot, target compactBinding) error {
	if target.Unavailable != "" {
		return errors.New(target.Unavailable)
	}
	if target.Model == "" {
		return errBindingMissing
	}
	if target.CatalogKey != "" && snapshot.ModelCatalogKey(target.Model) != target.CatalogKey {
		return errConnectionChanged
	}
	provider, _, _ := driver.SplitModelRef(target.Model)
	selected := driver.Selection{Driver: driver.NativeID, Provider: provider, Model: target.Model}
	return c.verifyConnection(snapshot, selected, sessionBinding{Identity: target.Identity, AuthFields: target.AuthFields})
}
