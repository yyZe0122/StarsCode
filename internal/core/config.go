package core

import (
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Never attach paths, parsed values or system errors to management receipts.
func configFailure(err error) error {
	if err == localipc.CommandError("unsupported_command") {
		return err
	}
	for _, code := range []error{providerconfig.ErrConflict, providerconfig.ErrUnsafe, providerconfig.ErrExists,
		providerconfig.ErrInvalid, providerconfig.ErrInUse, providerconfig.ErrCredential, providerconfig.ErrShared} {
		if errors.Is(err, code) {
			return publicFailure(localipc.CommandError(code.Error()), err)
		}
	}
	return localipc.CommandError("config_io_error")
}

func (c *Core) readConfigInputs() (providerconfig.Inputs, error) {
	in, err := providerconfig.ReadInputsWithObservers(c.configDir, c.recordCatalogInit, c.recordScan)
	// Also withdraw reports after an externally edited configuration is
	// observed, even if it later returns to the previous bytes.
	if c.inspectionRevision != "" && (err != nil || in.Revision(c.configKey[:]) != c.inspectionRevision) {
		c.invalidateQuotasLocked()
	}
	return in, err
}

func (c *Core) configReceipt(in providerconfig.Inputs) localipc.ConfigWriteReceipt {
	saved := in.Revision(c.configKey[:])
	return localipc.ConfigWriteReceipt{SavedRevision: saved}
}

// In addition to the saved file, guard credentials still in use by older
// turns. The caller already holds configMu, as it does for publication.
func (c *Core) privateSelectionLocked(text string) bool {
	if sensitiveInputFormat.MatchString(text) || c.savedCreds.ContainsCredential(text) ||
		c.snapshot != nil && c.snapshot.ContainsCredential(text) {
		return true
	}
	for live := range c.inUse {
		if live != c.snapshot && live.ContainsCredential(text) {
			return true
		}
	}
	return false
}

func (c *Core) recordConfig(op diagnostics.Operation, err error, id diagnostics.ProviderID) {
	if err == nil {
		c.recordDiagnostic(diagnostics.Info, op, diagnostics.OK, diagnostics.Fields{ProviderID: id})
		return
	}
	result := diagnostics.Failed
	code, _ := errors.AsType[localipc.CommandError](err)
	switch code {
	case "config_invalid", "config_unsafe", "config_io_error", "config_conflict", "receipt_too_large",
		"config_exists", "config_in_use", "credential_invalid", "credential_in_use", errClosing:
		result = diagnostics.Result(code)
	}
	c.recordDiagnostic(diagnostics.Warn, op, result, diagnostics.Fields{Failure: knownFailure(err)})
}

func (c *Core) ConfigGet(p localipc.ConfigGetParams) (result localipc.ConfigGetResult, err error) {
	defer func() {
		var id diagnostics.ProviderID
		if provider := result.Config.Provider; provider != nil && result.Config.State == "editable" {
			id = c.hashProvider(provider.ID)
		}
		if f := result.Config.Failure; f != nil {
			c.recordDiagnostic(diagnostics.Warn, diagnostics.ConfigGet, diagnostics.Failed, diagnostics.Fields{Failure: f})
			return
		}
		c.recordConfig(diagnostics.ConfigGet, err, id)
	}()
	if c.ephemeral {
		return result, localipc.CommandError("unsupported_command")
	}
	if !p.ValidBudgetQuery() {
		return result, localipc.CommandError("config_invalid")
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return result, configFailure(err)
	}
	receipt := c.configReceipt(in)
	result.Config = localipc.ConfigView{SavedRevision: receipt.SavedRevision, RestartRequired: receipt.RestartRequired}
	if c.runtimeRevision == receipt.SavedRevision && in.ReferencesCurrent(c.snapshot) {
		result.Config.RuntimeRevision = new(c.runtimeRevision)
	}
	if p.MCP {
		if p.ProviderID != "" || p.ModelKey != "" || p.Roles {
			return result, localipc.CommandError("config_invalid")
		}
		result.Config.Inspection = in.InspectMCP()
	} else if p.Roles {
		if p.ProviderID != "" || p.ModelKey != "" {
			return result, localipc.CommandError("config_invalid")
		}
		view := in.InspectRoles()
		if slices.ContainsFunc(view.Roles, c.privateSelectionLocked) {
			return result, localipc.CommandError("config_invalid")
		}
		result.Config.Inspection = view
	} else {
		var details *providerconfig.ModelDetails
		if p.IncludeBudget {
			var running *providerconfig.Snapshot
			if result.Config.RuntimeRevision != nil {
				running = c.snapshot
			}
			result.Config.Inspection, details = in.InspectModelBudget(p.ProviderID, p.ModelKey, p.PrefixedKey, p.IncludeCandidates, running)
		} else {
			result.Config.Inspection = in.Inspect(p.ProviderID, p.ModelKey)
		}
		if details != nil {
			result.Config.Budget = new(localipc.ModelBudget(details.Budget))
			for _, row := range details.Candidates {
				candidate := localipc.ModelLimitCandidate{Basis: row.Basis, ProviderID: row.ProviderID, ModelID: row.ModelID,
					CanonicalID: row.CanonicalID, ContextWindow: row.Context, MaxTokens: row.Output}
				text := strings.Join([]string{row.ProviderID, row.ModelID, row.CanonicalID}, "\x00")
				if candidate.Valid() && !c.privateSelectionLocked(text) && !sensitiveCredentialLiteral(text) && !in.ContainsDeclaredCredential(text) {
					result.Config.Candidates = append(result.Config.Candidates, candidate)
				}
			}
		}
		if v := result.Config.Provider; v != nil && providerconfig.OfficialEffortDriver(v.Driver) {
			var levels []string
			for _, level := range v.ModelEfforts {
				levels = append(levels, level)
			}
			for _, list := range v.SupportedEfforts {
				levels = append(levels, list...)
			}
			if text := strings.Join(levels, "\x00"); text != "" && (c.privateSelectionLocked(text) || sensitiveCredentialLiteral(text) || in.ContainsDeclaredCredential(text)) {
				return localipc.ConfigGetResult{}, localipc.CommandError("config_invalid")
			}
		}
	}
	if in.Active != "" {
		result.Config.ActiveFile = new(in.Active)
	}
	return result, nil
}

// Resolve consults only this snapshot, including for pass-through Native IDs.
func nativeBudget(snapshot *providerconfig.Snapshot, ref string) *localipc.ModelBudget {
	m, err := snapshot.Resolve(ref)
	if err != nil {
		return nil
	}
	return new(localipc.ModelBudget(m.Budget))
}

func (c *Core) saveConfig(expected string, init bool, edit func(providerconfig.Inputs) (providerconfig.Inputs, error)) (localipc.ConfigWriteResult, error) {
	var result localipc.ConfigWriteResult
	if c.ephemeral {
		return result, localipc.CommandError("unsupported_command")
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	if c.life.Err() != nil {
		return result, errClosing
	}
	if c.installing != "" {
		return result, providerapi.WithFailure(localipc.CommandError("config_in_use"), providerapi.NewFailure("installation_busy"))
	}
	in, err := c.readConfigInputs()
	if err != nil {
		return result, configFailure(err)
	}
	if init && in.Active != "" {
		return result, localipc.CommandError("config_exists")
	}
	if in.Revision(c.configKey[:]) != expected {
		return result, localipc.CommandError("config_conflict")
	}
	next, err := edit(in)
	if err != nil {
		return result, configFailure(err)
	}
	c.invalidateQuotasLocked()
	result.ConfigWrite = c.configReceipt(next)
	if c.snapshot != nil && c.runtimeRevision != result.ConfigWrite.SavedRevision {
		c.publishSnapshotLocked(nil, "")
	}
	return result, nil
}

// A sparse patch, deletion or binding can name a saved command without
// repeating its profile. Follow profile changes in the same atomic batch.
func authorizeConfigApply(in providerconfig.Inputs, p localipc.ConfigApplyParams) error {
	if !p.NoLocalCommand && !p.NoOfficialModels && !p.NoTurnEffort {
		return nil
	}
	local := in.LocalCommandProviders()
	for _, op := range p.Ops {
		id := op.ProviderID
		if op.Op == "set_binding" && op.Ref != nil {
			id, _, _ = driver.SplitModelRef(*op.Ref)
		}
		if local[id] && p.NoLocalCommand {
			return localipc.CommandError("unsupported_command")
		}
		switch op.Op {
		case "delete_provider":
			delete(local, id)
		case "put_provider":
			if profile, supplied := op.Fields["acp_profile"]; supplied {
				local[id] = profile == providerconfig.LocalCommandACPProfile
			}
			_, efforts := op.Fields["model_efforts"]
			if local[id] {
				if p.NoLocalCommand || efforts && p.NoTurnEffort {
					return localipc.CommandError("unsupported_command")
				}
			} else if efforts && p.NoOfficialModels {
				return localipc.CommandError("unsupported_command")
			}
		}
	}
	return nil
}

func (c *Core) ConfigApply(p localipc.ConfigApplyParams) (localipc.ConfigWriteResult, error) {
	result, err := c.saveConfig(p.ExpectedRevision, false, func(in providerconfig.Inputs) (providerconfig.Inputs, error) {
		if len(p.Ops) == 1 && p.Ops[0].Op == "add_role" && c.privateSelectionLocked(p.Ops[0].Role) {
			return in, providerconfig.ErrInvalid
		}
		if err := authorizeConfigApply(in, p); err != nil {
			return in, err
		}
		return in.Apply(p.Ops)
	})
	var id diagnostics.ProviderID
	if err == nil && len(p.Ops) == 1 {
		switch p.Ops[0].Op {
		case "put_provider", "delete_provider", "put_model", "delete_model":
			id = c.hashProvider(p.Ops[0].ProviderID)
		}
	}
	c.recordConfig(diagnostics.ConfigApply, err, id)
	return result, err
}

// Initialization and credential writes validate the exact instance on success.
func (c *Core) savedProvider(id string, err error) diagnostics.ProviderID {
	if err != nil {
		return diagnostics.ProviderID{}
	}
	return c.hashProvider(id)
}

func (c *Core) ConfigInit(p localipc.ConfigInitParams) (localipc.ConfigWriteResult, error) {
	result, err := c.saveConfig(p.ExpectedRevision, true, func(in providerconfig.Inputs) (providerconfig.Inputs, error) {
		return in.Init(p.Provider, p.Main)
	})
	c.recordConfig(diagnostics.ConfigInit, err, c.savedProvider(p.Provider.ID, err))
	return result, err
}

func (c *Core) saveCredential(expected string, target providerconfig.CredentialTarget, key string, value *string) (localipc.ConfigWriteResult, error) {
	return c.saveConfig(expected, false, func(in providerconfig.Inputs) (providerconfig.Inputs, error) {
		next, err := in.Credential(target, key, value)
		if err == nil {
			c.savedCreds.Update(target, key, value)
		}
		return next, err
	})
}

func (c *Core) CredentialSet(p localipc.CredentialSetParams) (localipc.ConfigWriteResult, error) {
	result, err := c.saveCredential(p.ExpectedRevision, p.Target, p.Key, &p.Value)
	c.recordConfig(diagnostics.CredentialSet, err, c.savedProvider(p.Target.ProviderID, err))
	return result, err
}

func (c *Core) CredentialDelete(p localipc.CredentialDeleteParams) (localipc.ConfigWriteResult, error) {
	result, err := c.saveCredential(p.ExpectedRevision, p.Target, p.Key, nil)
	c.recordConfig(diagnostics.CredentialDelete, err, c.savedProvider(p.Target.ProviderID, err))
	return result, err
}
