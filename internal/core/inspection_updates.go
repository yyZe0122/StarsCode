package core

import (
	"context"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentrelease"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (c *Core) ModelMetadataRefresh(ctx context.Context, p localipc.ModelMetadataRefreshParams) (result localipc.ModelMetadataRefreshResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, "", p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.ModelMetadataRefresh, diag, err) }()
	if err != nil {
		return result, err
	}

	refreshed, err := modelcatalog.Refresh(i.ctx, c.configDir, c.anonymousHTTP)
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

func (c *Core) OfficialCLICheck(ctx context.Context, p localipc.OfficialCLICheckParams) (result localipc.OfficialCLICheckResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.OfficialCLICheck, diag, err) }()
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
	}
	pin := local.VerifiedVersion(claude.PinnedVersion)
	var compatibility string
	switch local.Version {
	case "":
		compatibility = "unknown"
	case pin:
		compatibility = "verified"
	default:
		compatibility = "unverified"
	}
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
	result.OfficialCLICheck = localipc.OfficialCLICheckReport{
		InspectionSource: localipc.InspectionSource{
			ProviderID:    p.ProviderID,
			SavedRevision: revision,
			CheckedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		},
		Product:         local.Product,
		Local:           localipc.LocalCLI{State: local.State, Version: local.Version, SHA256: local.SHA256},
		VerifiedVersion: pin,
		Compatibility:   compatibility,
		Upstream:        localipc.UpstreamCLI(upstream),
		UpdateAvailable: agentrelease.UpdateAvailable(local.Version, upstream.Version),
	}
	return result, nil
}

func (i *inspection) updateFailure(err error) error {
	if stopped := i.interrupted(); stopped != nil {
		return stopped
	}
	switch code := err.(type) {
	case localipc.CommandError:
		return code
	case modelcatalog.RefreshError:
		return localipc.CommandError(code)
	}
	switch err {
	case providerconfig.ErrInvalid:
		return localipc.CommandError("config_invalid")
	case providerconfig.ErrCredentialUnavailable:
		return localipc.CommandError("credential_unavailable")
	}
	return localipc.CommandError("command_failed")
}
