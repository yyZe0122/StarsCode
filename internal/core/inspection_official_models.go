package core

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) OfficialModelsDiscover(ctx context.Context, p localipc.OfficialModelsDiscoverParams) (result localipc.OfficialModelsDiscoverResult, err error) {
	if !p.Valid() {
		return result, localipc.CommandError("protocol_error")
	}
	var diag inspectionDiagnostic
	i, err := c.beginScopedInspection(ctx, "setup/"+p.Product, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.OfficialModelsDiscover, diag, err) }()
	if err != nil {
		return result, err
	}

	instance, err := i.discoveryInstance(p)
	diag.provider = i.diagnosticProvider(err)
	if err != nil {
		return result, i.updateFailure(err)
	}
	workspaces := c.inspectionWorkspaces()
	programs, scanErr := agentenv.InstalledPrograms(i.ctx, instance, c.configDir, workspaces)
	if err := i.interrupted(); err != nil {
		return result, err
	}
	if len(programs) > localipc.MaxOfficialPrograms {
		return result, localipc.CommandError("response_too_large")
	}
	report := localipc.OfficialModelsDiscoverReport{
		Product: p.Product, ProviderID: p.ProviderID, ExpectedRevision: p.ExpectedRevision,
		InstallationID: p.InstallationID, CheckedAt: providerCheckedAt(), State: "failed",
		Programs: make([]localipc.OfficialProgram, len(programs)), Models: []localipc.OfficialModel{},
	}
	for n, program := range programs {
		report.Programs[n] = localipc.OfficialProgram{
			ID: program.ID, Source: program.Source, State: program.State, Version: agentenv.InspectionVersion(program.Version),
			AppVersion: program.AppVersion, Executable: program.Executable,
		}
	}
	if !report.Valid() {
		return result, localipc.CommandError("response_invalid")
	}
	if scanErr == nil {
		i.discoverOfficialModels(instance, workspaces, programs, &report)
	} else {
		report.Failure = knownFailure(scanErr)
		if report.Failure == nil {
			report.Failure = providerapi.NewFailure("verification_unknown")
		}
	}
	if err := i.interrupted(); err != nil {
		return result, err
	}

	// A failed CLI query still leaves the scanned installations available.
	report.CheckedAt = providerCheckedAt()
	if !report.Valid() {
		report.State, report.Login, report.Models = "failed", "", []localipc.OfficialModel{}
	}
	diag.result = diagnostics.Failed
	if report.State == "ok" || report.State == "empty" {
		diag.result, diag.count = diagnostics.OK, new(int64(len(report.Models)))
	}
	if diag.result == diagnostics.Failed && report.Failure == nil {
		switch report.State {
		case "missing":
			report.Failure = providerapi.NewFailure("executable_missing")
		case "signed_out":
			report.Failure = providerapi.OfficialFailure(p.Product, "not_authenticated")
		default:
			report.Failure = providerapi.OfficialFailure(p.Product, "protocol_invalid")
		}
	}
	diag.failure = report.Failure
	result.OfficialModelsDiscover = report
	return result, nil
}

func (i *inspection) discoveryInstance(p localipc.OfficialModelsDiscoverParams) (providerconfig.OfficialInstance, error) {
	if p.ProviderID == "" {
		return providerconfig.OfficialSetupInstance(p.Product)
	}
	target, _, err := i.readTarget(p.ExpectedRevision, providerconfig.Inputs.OfficialInspectionTarget)
	if err != nil {
		return providerconfig.OfficialInstance{}, err
	}
	if target.Official == nil || target.Official.Driver() != p.Product || target.Official.AuthMode() != "local" {
		return providerconfig.OfficialInstance{}, localipc.CommandError("unsupported")
	}
	return *target.Official, nil
}

func (i *inspection) discoverOfficialModels(instance providerconfig.OfficialInstance, workspaces []string, programs []agentenv.OfficialProgram, report *localipc.OfficialModelsDiscoverReport) {
	// Keep the selected installation even when no longer verified or present.
	n := 0
	if report.InstallationID != "" {
		n = slices.IndexFunc(programs, func(p agentenv.OfficialProgram) bool { return p.ID == report.InstallationID })
		if n < 0 {
			report.State = "unverified"
			report.Failure = providerapi.NewFailure("installation_changed")
			return
		}
	} else if len(programs) == 0 {
		report.State = "missing"
		return
	}
	selected := programs[n]
	switch selected.State {
	case "gui_only":
		report.State = "missing"
		return
	case "unsafe":
		report.Failure = selected.Failure
		report.State = "blocked"
		return
	case "verified":
		report.InstallationID = selected.ID
	default:
		report.State = "unverified"
		report.Failure = selected.Failure
		return
	}

	// Pin the scanned choice for re-verification. An absolute declaration is
	// already pinned and must never be replaced by another installation.
	if !filepath.IsAbs(instance.Executable()) {
		instance = instance.WithExecutable(selected.Executable)
	}
	launch, cleanup, err := agentenv.PrepareDiscovery(i.ctx, instance, i.core.configDir, workspaces)
	report.Failure = knownFailure(err)
	if err != nil {
		report.State = "blocked"
		if report.Failure == nil {
			report.Failure = providerapi.NewFailure("verification_unknown")
		}
		return
	}
	defer cleanup()
	if report.Product == providerconfig.CodexDriver && launch.CodexVersion != selected.Version ||
		report.Product == providerconfig.ClaudeDriver && launch.ClaudeVersion != selected.Version ||
		report.Product == providerconfig.AntigravityDriver && launch.AntigravityVersion != selected.Version {
		report.Failure = providerapi.OfficialFailure("agentenv", "version_mismatch")
		report.State = "blocked"
		return
	}
	if !launch.LocalAuth || launch.Path != selected.Executable {
		report.State = "blocked"
		report.Failure = providerapi.NewFailure("installation_changed")
		return
	}
	discover := codex.DiscoverModels
	switch report.Product {
	case providerconfig.ClaudeDriver:
		discover = claude.DiscoverModels
	case providerconfig.AntigravityDriver:
		discover = antigravity.DiscoverModels
	}
	models, login, err := discover(i.ctx, launch)
	report.Login = login
	report.Failure = knownFailure(err)
	switch {
	case login == "none":
		report.State = "signed_out"
	case err != nil || len(models) > localipc.MaxOfficialModels:
		report.State = "failed"
	case len(models) == 0:
		report.State = "empty"
	default:
		report.State = "ok"
		report.Models = make([]localipc.OfficialModel, len(models))
		for n, model := range models {
			report.Models[n] = localipc.OfficialModel(model)
		}
	}
}
