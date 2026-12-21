package core

import (
	"context"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) ProviderProbe(ctx context.Context, p localipc.ProviderProbeParams) (result localipc.ProviderProbeResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.ProviderProbe, diag, err) }()
	if err != nil {
		return result, err
	}

	target, revision, err := i.target(p.ExpectedRevision)
	diag.provider = i.diagnosticProvider(err)
	var list *providers.ModelList
	if err == nil && target.HTTP != nil {
		// Validate the final URL and headers even for a local probe.
		list, err = providers.NewModelList(*target.HTTP, nil)
	}
	report := localipc.ProviderProbeReport{
		Config:     localipc.ProbeObservation{State: "ok", CheckedAt: new(providerCheckedAt())},
		Executable: localipc.ProbeObservation{State: "unsupported"},
		Network:    localipc.ProbeObservation{State: "unknown"},
		Auth:       localipc.ProbeObservation{State: "unknown"},
	}
	switch {
	case err != nil:
		failure := i.providerFailure(err)
		// A failed read without a revision cannot describe a saved instance.
		code, _ := errors.AsType[localipc.CommandError](failure)
		if revision == "" || (code != "config_invalid" && code != "credential_unavailable") {
			return result, failure
		}
		report.Config.Failure = localipc.CommandFailure(code, failure)
		report.Config.State, report.Config.Reason = "failed", string(code)
	case target.Official != nil:
		probe, err := agentenv.ProbeExecutable(i.ctx, *target.Official, c.configDir, c.inspectionWorkspaces())
		if err != nil {
			return result, i.providerFailure(err)
		}
		report.Executable = localipc.ProbeObservation{State: probe.State, Reason: probe.Reason, Failure: executableFailure(probe.Reason)}
		if probe.State != "unsupported" {
			report.Executable.CheckedAt = new(providerCheckedAt())
		}
		report.Network.State, report.Auth.State = "unsupported", "unsupported"
	case p.Scope == "remote":
		probe, err := list.Probe(i.ctx)
		if err != nil {
			return result, i.providerFailure(err)
		}
		at := providerCheckedAt()
		report.Network = localipc.ProbeObservation{State: probe.Network.State, Failure: probe.Network.Failure, Reason: probe.Network.Reason, CheckedAt: &at}
		report.Auth = localipc.ProbeObservation{State: probe.Auth.State, Failure: probe.Auth.Failure, Reason: probe.Auth.Reason}
		// Only a response from the target can be assessed for authentication.
		if probe.Network.State == "ok" {
			report.Auth.CheckedAt = new(at)
		}
		if probe.ListUnsupported {
			report.Auth.Reason = "unsupported"
		}
	}
	diag.result = probeDiagnostic(report)
	for _, obs := range []localipc.ProbeObservation{report.Config, report.Executable, report.Network, report.Auth} {
		if obs.Failure != nil {
			diag.failure = obs.Failure
			break
		}
	}
	report.InspectionSource = i.providerSource(revision)
	result.ProviderProbe = report
	return result, nil
}

func (c *Core) ProviderModelsDiscover(ctx context.Context, p localipc.ProviderModelsDiscoverParams) (result localipc.ProviderModelsDiscoverResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.ProviderModelsDiscover, diag, err) }()
	if err != nil {
		return result, err
	}

	target, revision, err := i.target(p.ExpectedRevision)
	diag.provider = i.diagnosticProvider(err)
	if err != nil {
		return result, i.providerFailure(err)
	}
	models, err := i.discoverModels(target.HTTP, &diag)
	if err != nil {
		return result, err
	}
	result.ProviderModelsDiscover = localipc.ProviderModelsDiscoverReport{
		InspectionSource: i.providerSource(revision), State: models.State, IDs: models.IDs, Failure: models.Failure,
	}
	return result, nil
}

func (c *Core) PresetModelsDiscover(ctx context.Context, p localipc.PresetModelsDiscoverParams) (result localipc.PresetModelsDiscoverResult, err error) {
	target, ok := providerconfig.ModelListPreset(p.PresetID)
	if !ok || !providerconfig.ValidPresetAPIKey(p.APIKey) {
		return result, localipc.CommandError("protocol_error")
	}
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, "preset/"+p.PresetID, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.PresetModelsDiscover, diag, err) }()
	if err != nil {
		return result, err
	}
	target.APIKey = p.APIKey
	models, err := i.discoverModels(&target, &diag)
	if err != nil {
		return result, err
	}
	result.PresetModelsDiscover = localipc.PresetModelsDiscoverReport{
		PresetID: p.PresetID, CheckedAt: providerCheckedAt(), State: models.State, IDs: models.IDs, Failure: models.Failure,
	}
	return result, nil
}

func (i *inspection) discoverModels(target *providerconfig.Resolved, diag *inspectionDiagnostic) (providers.ModelDiscovery, error) {
	models := providers.ModelDiscovery{State: "unsupported", IDs: []string{}}
	if target != nil {
		list, err := providers.NewModelList(*target, nil)
		if err != nil {
			return providers.ModelDiscovery{}, i.providerFailure(err)
		}
		models, err = list.Discover(i.ctx)
		if err != nil {
			return providers.ModelDiscovery{}, i.providerFailure(err)
		}
	}
	diag.result, diag.count = diagnostics.OK, new(int64(len(models.IDs)))
	if models.State == "unsupported" {
		diag.result, diag.failure = "unsupported", models.Failure
	}
	return models, nil
}

func providerCheckedAt() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (i *inspection) providerSource(revision string) localipc.InspectionSource {
	return localipc.InspectionSource{ProviderID: i.providerID, SavedRevision: revision, CheckedAt: providerCheckedAt()}
}

func (i *inspection) providerFailure(err error) error {
	if stopped := i.interrupted(); stopped != nil {
		if stopped == localipc.CommandError("deadline_exceeded") {
			return publicFailure("deadline_exceeded", err)
		}
		return stopped
	}
	switch {
	case errors.Is(err, providerconfig.ErrInvalid):
		return publicFailure("config_invalid", err)
	case errors.Is(err, providerconfig.ErrCredentialUnavailable):
		return publicFailure("credential_unavailable", err)
	}
	if code, ok := errors.AsType[localipc.CommandError](err); ok {
		return publicFailure(code, err)
	}
	if code, ok := errors.AsType[providers.ModelListError](err); ok {
		return publicFailure(localipc.CommandError(code), err)
	}
	return publicFailure("command_failed", err)
}

func executableFailure(reason string) *providerapi.Failure {
	switch reason {
	case "executable_missing", "executable_unsafe":
		return providerapi.NewFailure(reason)
	case "sha256_mismatch":
		return providerapi.OfficialFailure("agentenv", "digest_mismatch")
	case "executable_unknown", "version_unknown", "sha256_unknown":
		return providerapi.NewFailure("verification_unknown")
	}
	return nil
}
