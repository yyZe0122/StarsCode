package core

import (
	"context"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentrelease"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) ModelMetadataRefresh(ctx context.Context, p localipc.ModelMetadataRefreshParams) (result localipc.ModelMetadataRefreshResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, "", p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.ModelMetadataRefresh, diag, err) }()
	if err != nil {
		return result, err
	}

	refresh := modelcatalog.Refresh
	if p.FullCatalog {
		refresh = modelcatalog.RefreshFull
	}
	refreshed, err := refresh(i.ctx, c.configDir, c.anonymousHTTP)
	if err != nil {
		return result, i.updateFailure(err)
	}
	// A completed atomic replacement stays successful even if the caller disconnects.
	diag.result, diag.count = diagnostics.OK, new(int64(refreshed.ModelCount))
	if refreshed.Reason != "" {
		diag.result = inspectionFailure(refreshed.Reason)
	}
	result.ModelMetadataRefresh = localipc.ModelMetadataRefreshReport{
		CheckedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		ModelCount:   refreshed.ModelCount,
		Cache:        refreshed.Cache,
		EffectiveFor: refreshed.EffectiveFor,
		Reason:       refreshed.Reason,
	}
	return result, nil
}

func localCLIReport(local agentenv.LocalCLI) localipc.LocalCLI {
	return localipc.LocalCLI{State: local.State, Version: local.Version, SHA256: local.SHA256, Verification: local.Verification}
}

func (c *Core) OfficialCLICheck(ctx context.Context, p localipc.OfficialCLICheckParams) (result localipc.OfficialCLICheckResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.OfficialCLICheck, diag, err) }()
	if err != nil {
		return result, err
	}

	target, revision, err := i.target(p.ExpectedRevision)
	diag.provider = i.diagnosticProvider(err)
	if err != nil {
		return result, i.updateFailure(err)
	}
	local := agentenv.LocalCLI{State: "unsupported", SHA256: "not_applicable"}
	if target.Official != nil {
		local, err = agentenv.CheckLocalCLI(i.ctx, *target.Official, c.configDir, c.inspectionWorkspaces())
		if err != nil {
			return result, i.updateFailure(err)
		}
		c.configMu.Lock()
		c.observeQuotaSourceLocked(p.ProviderID, revision, local.InstallationID, "")
		if saved := c.officialModels[p.ProviderID]; saved != nil && saved.revision == revision &&
			local.InstallationID != saved.installation {
			delete(c.officialModels, p.ProviderID)
		}
		c.configMu.Unlock()
	}
	pin := local.VerifiedVersion(claude.PinnedVersion)
	report := localCLIReport(local)
	compatibility := report.Compatibility(pin)
	upstream, err := agentrelease.Check(i.ctx, local.Product, p.CheckUpstream, c.anonymousHTTP)
	if err != nil {
		return result, i.updateFailure(err)
	}
	switch {
	case upstream.Reason != "":
		diag.result = inspectionFailure(upstream.Reason)
	case local.State == "unsupported" && (local.Reason == "" || local.Reason == "unsupported_platform"):
		diag.result = "unsupported"
	case local.State == "detected":
		diag.result = diagnostics.OK
	default:
		diag.result = inspectionFailure(local.Reason)
	}
	diag.failure = executableFailure(local.Reason)
	if compatibility == "unverified" {
		diag.failure = providerapi.OfficialFailure("agentenv", "version_mismatch")
	}
	if diag.failure == nil && upstream.Reason != "" {
		diag.failure = providerapi.NewFailure("command_failed")
	}
	if diag.failure != nil && diag.result == diagnostics.OK {
		diag.result = diagnostics.Failed
	}
	result.OfficialCLICheck = localipc.OfficialCLICheckReport{Failure: diag.failure,
		InspectionSource: localipc.InspectionSource{
			ProviderID:    p.ProviderID,
			SavedRevision: revision,
			CheckedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		},
		Product:         local.Product,
		Local:           report,
		VerifiedVersion: pin,
		Compatibility:   compatibility,
		Upstream:        localipc.UpstreamCLI(upstream),
		UpdateAvailable: agentrelease.UpdateAvailable(local.Version, upstream.Version),
	}
	return result, nil
}

// OfficialSetupCheck requires neither a saved provider nor a running snapshot.
func (c *Core) OfficialSetupCheck(ctx context.Context, p localipc.OfficialSetupCheckParams) (result localipc.OfficialSetupCheckResult, err error) {
	if !localipc.ValidOfficialSetupProduct(p.Product) {
		return result, localipc.CommandError("protocol_error")
	}
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, "setup/"+p.Product, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.OfficialSetupCheck, diag, err) }()
	if err != nil {
		return result, err
	}
	local, policy, err := agentenv.CheckOfficialSetup(i.ctx, p.Product, c.configDir, c.inspectionWorkspaces())
	if err != nil {
		return result, i.updateFailure(err)
	}
	if err := i.interrupted(); err != nil {
		return result, err
	}
	switch {
	case policy == "compatible":
		diag.result = diagnostics.OK
	case local.State == "unsupported":
		diag.result = "unsupported"
	default:
		diag.result = inspectionFailure(local.Reason)
	}
	diag.failure = executableFailure(local.Reason)
	if diag.failure == nil && policy != "compatible" && policy != "unchecked" {
		diag.failure = providerapi.NewFailure("config_invalid")
	}
	result.OfficialSetupCheck = localipc.OfficialSetupCheckReport{Failure: diag.failure,
		Product:         local.Product,
		CheckedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		Local:           localCLIReport(local),
		VerifiedVersion: local.VerifiedVersion(claude.PinnedVersion),
		Policy:          policy,
	}
	return result, nil
}

func (i *inspection) updateFailure(err error) error {
	if stopped := i.interrupted(); stopped != nil {
		return stopped
	}
	if code, ok := errors.AsType[localipc.CommandError](err); ok {
		return publicFailure(code, err)
	}
	switch code := err.(type) {
	case modelcatalog.RefreshError:
		return localipc.CommandError(code)
	}
	switch {
	case errors.Is(err, providerconfig.ErrInvalid):
		return publicFailure("config_invalid", err)
	case errors.Is(err, providerconfig.ErrCredentialUnavailable):
		return publicFailure("credential_unavailable", err)
	}
	return publicFailure("command_failed", err)
}
