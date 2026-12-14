package core

import (
	"context"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers"
)

func (c *Core) ProviderProbe(ctx context.Context, p localipc.ProviderProbeParams) (result localipc.ProviderProbeResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.ProviderProbe, diag, err) }()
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
		code, _ := failure.(localipc.CommandError)
		if revision == "" || (code != "config_invalid" && code != "credential_unavailable") {
			return result, failure
		}
		report.Config.State, report.Config.Reason = "failed", string(code)
	case target.Official != nil:
		probe, err := agentenv.ProbeExecutable(i.ctx, *target.Official, c.configDir, c.inspectionWorkspaces())
		if err != nil {
			return result, i.providerFailure(err)
		}
		report.Executable = localipc.ProbeObservation{State: probe.State, Reason: probe.Reason}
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
		report.Network = localipc.ProbeObservation{State: probe.Network.State, Reason: probe.Network.Reason, CheckedAt: &at}
		report.Auth = localipc.ProbeObservation{State: probe.Auth.State, Reason: probe.Auth.Reason}
		// Only a response from the target can be assessed for authentication.
		if probe.Network.State == "ok" {
			report.Auth.CheckedAt = new(at)
		}
		if probe.ListUnsupported {
			report.Auth.Reason = "unsupported"
		}
	}
	diag.result = probeDiagnostic(report)
	report.InspectionSource = i.providerSource(revision)
	result.ProviderProbe = report
	return result, nil
}

func (c *Core) ProviderModelsDiscover(ctx context.Context, p localipc.ProviderModelsDiscoverParams) (result localipc.ProviderModelsDiscoverResult, err error) {
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.ProviderModelsDiscover, diag, err) }()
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
		InspectionSource: i.providerSource(revision), State: models.State, IDs: models.IDs,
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
	defer func() { c.finishInspection(i, diagnostics.PresetModelsDiscover, diag, err) }()
	if err != nil {
		return result, err
	}
	target.APIKey = p.APIKey
	models, err := i.discoverModels(&target, &diag)
	if err != nil {
		return result, err
	}
	result.PresetModelsDiscover = localipc.PresetModelsDiscoverReport{
		PresetID: p.PresetID, CheckedAt: providerCheckedAt(), State: models.State, IDs: models.IDs,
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
		diag.result = "unsupported"
	}
	return models, nil
}

func providerCheckedAt() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (i *inspection) providerSource(revision string) localipc.InspectionSource {
	return localipc.InspectionSource{ProviderID: i.providerID, SavedRevision: revision, CheckedAt: providerCheckedAt()}
}

func (i *inspection) providerFailure(err error) error {
	if stopped := i.interrupted(); stopped != nil {
		return stopped
	}
	switch err {
	case providerconfig.ErrInvalid:
		return localipc.CommandError("config_invalid")
	case providerconfig.ErrCredentialUnavailable:
		return localipc.CommandError("credential_unavailable")
	}
	switch code := err.(type) {
	case localipc.CommandError:
		return code
	case providers.ModelListError:
		return localipc.CommandError(code)
	}
	return localipc.CommandError("command_failed")
}
