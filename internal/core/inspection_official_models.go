package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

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
	defer func() { c.finishInspection(ctx, i, diagnostics.OfficialModelsDiscover, diag, err) }()
	if err != nil {
		return result, err
	}

	if p.ProviderID != "" {
		// The inspection slot serializes reports for this instance. A failed
		// or cancelled refresh must also withdraw the previous report.
		defer func() {
			if err != nil {
				c.configMu.Lock()
				if old := c.officialModels[p.ProviderID]; old != nil && old.revision == p.ExpectedRevision && old.product == p.Product {
					delete(c.officialModels, p.ProviderID)
				}
				c.configMu.Unlock()
			}
		}()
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
	if errors.Is(scanErr, agentenv.ErrInstallationLimit) || len(programs) > localipc.MaxOfficialPrograms {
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
	var source officialModelReport
	if scanErr == nil {
		source = i.discoverOfficialModels(instance, workspaces, programs, &report)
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
		if p.Product == codex.ID && report.State == "ok" && report.Failure == nil {
			report.Failure = codexModelResultFailure()
		}
		report.State, report.Login, report.Models = "failed", "", []localipc.OfficialModel{}
	}
	success := report.State == "ok" || report.State == "empty"
	if !success && report.Failure == nil {
		switch report.State {
		case "missing":
			report.Failure = providerapi.NewFailure("executable_missing")
		case "signed_out":
			report.Failure = providerapi.OfficialFailure(p.Product, "not_authenticated")
		default:
			report.Failure = providerapi.OfficialFailure(p.Product, "protocol_invalid")
		}
	}
	if err := i.finishOfficialModels(p, report, &source); err != nil {
		return result, err
	}
	diag.result, diag.failure = diagnostics.Failed, report.Failure
	if success {
		diag.result, diag.count = diagnostics.OK, new(int64(len(report.Models)))
	}
	return localipc.OfficialModelsDiscoverResult{OfficialModelsDiscover: report}, nil
}

func codexModelResultFailure() *providerapi.Failure {
	f := providerapi.OfficialFailure(codex.ID, "protocol_invalid")
	f.Check = "result_validation"
	return f
}

func (i *inspection) finishOfficialModels(p localipc.OfficialModelsDiscoverParams, report localipc.OfficialModelsDiscoverReport, source *officialModelReport) error {
	c := i.core
	if !report.Matches(p) || !report.Valid() {
		return localipc.CommandError("response_invalid")
	}
	codexModels := p.Product == codex.ID && report.State == "ok"
	resultError := func(code localipc.CommandError, rejectedModels bool) error {
		if p.Product != codex.ID {
			return code
		}
		if err := i.interrupted(); err != nil {
			return err
		}
		if report.Failure != nil {
			return providerapi.WithFailure(code, report.Failure)
		}
		if rejectedModels {
			return providerapi.WithFailure(code, codexModelResultFailure())
		}
		return code
	}
	// Check the actual escaped result with the largest request ID before
	// publishing a report that would be impossible to deliver.
	_, err := localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: localipc.OfficialModelsDiscoverResult{OfficialModelsDiscover: report}})
	if errors.Is(err, localipc.ErrFrameSize) {
		return resultError("response_too_large", codexModels)
	}
	if err != nil {
		return resultError("response_invalid", codexModels)
	}
	var text strings.Builder
	add := func(value string) { text.WriteString(value); text.WriteByte(0) }
	for _, program := range report.Programs {
		add(program.Executable)
		add(program.Version)
		add(program.AppVersion)
	}
	programs := text.String()
	for _, model := range report.Models {
		add(model.ID)
		add(model.Name)
		add(model.DefaultEffort)
		for _, level := range model.Efforts {
			add(level)
		}
	}
	if sensitiveCredentialLiteral(text.String()) {
		return resultError("response_invalid", codexModels && !sensitiveCredentialLiteral(programs))
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return configFailure(err)
	}
	if p.ProviderID != "" && (i.generation != c.quotaGeneration || in.Revision(c.configKey[:]) != p.ExpectedRevision) {
		return localipc.CommandError("config_conflict")
	}
	if c.privateSelectionLocked(text.String()) || in.ContainsDeclaredCredential(text.String()) {
		// The same guard also covers installation metadata and a saved
		// configuration that could not be decoded. Neither implicates a model.
		return resultError("response_invalid", codexModels && !c.privateSelectionLocked(programs) && !in.ContainsDeclaredCredential(programs))
	}
	if err := i.interrupted(); err != nil {
		return err
	}
	c.publishModelReportLocked(report, source)
	return nil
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

func (i *inspection) discoverOfficialModels(instance providerconfig.OfficialInstance, workspaces []string, programs []agentenv.OfficialProgram, report *localipc.OfficialModelsDiscoverReport) (source officialModelReport) {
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
	if !launch.LocalAuth || agentenv.ProgramID(report.Product, launch.Path, selected.Version) != selected.ID {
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
	source.scope = launch.OfficialScope
	launch.DiscoveryAccount = &source.account
	models, login, err := discover(i.ctx, launch)
	if errors.Is(err, codex.ErrAccountChanged) {
		source.account = agentenv.Account{State: "changed"}
	}
	if source.account.State == "signed_out" {
		login = "none"
	}
	report.Login = login
	report.Failure = knownFailure(err)
	switch {
	case login == "none":
		report.State = "signed_out"
	case err != nil:
		report.State = "failed"
	case len(models) > localipc.MaxOfficialModels:
		report.State = "failed"
		if report.Product == codex.ID {
			report.Failure = codexModelResultFailure()
		}
	case len(models) == 0:
		report.State = "empty"
	default:
		report.State = "ok"
		report.Models = make([]localipc.OfficialModel, len(models))
		for n, model := range models {
			report.Models[n] = localipc.OfficialModel(model)
		}
	}
	return source
}
