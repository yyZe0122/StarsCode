package core

import (
	"context"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// ACPInspect is the only inspection that starts a user-configured command.
// It has no execution session, turn, history or resumable receipt in Core.
func (c *Core) ACPInspect(ctx context.Context, p localipc.ACPInspectParams) (result localipc.ACPInspectResult, err error) {
	if !p.Valid() {
		return result, localipc.CommandError("protocol_error")
	}
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(i, diagnostics.ProviderProbe, diag, err) }()
	if err != nil {
		return result, err
	}
	path, info, id, err := resolveWorkspace(p.Workspace)
	if err != nil {
		return result, errInvalidWorkspace
	}
	target, _, err := i.readTarget(p.ExpectedRevision, providerconfig.Inputs.OfficialInspectionTarget)
	if err != nil {
		return result, i.updateFailure(err)
	}
	instance := target.Official
	if instance == nil || instance.Driver() != acp.ID || instance.ACPProfile() != providerconfig.LocalCommandACPProfile || instance.AuthMode() != "local" {
		return result, localipc.CommandError("unsupported")
	}
	diag.provider = i.diagnosticProvider(nil)
	report := localipc.ACPInspectReport{
		ProviderID: p.ProviderID, ExpectedRevision: p.ExpectedRevision,
		State: "failed", Options: []localipc.ACPSelectOption{},
	}
	launch, prepareErr := agentenv.PrepareContext(i.ctx, *instance, c.configDir, path, false)
	if prepareErr == nil {
		if !workspaceMatches(launch.Dir, info, id) {
			return result, errInvalidWorkspace
		}
		if err := i.interrupted(); err != nil {
			return result, err
		}
		probe, probeErr := acp.Probe(i.ctx, launch)
		if err := i.interrupted(); err != nil {
			return result, err
		}
		if probeErr == nil {
			if err := c.projectACPProbe(&report, probe); err != nil {
				return result, err
			}
		}
	}
	// Discard observations after an edit, workspace switch or disconnect,
	// including failed probes. Never retry against a replacement command.
	if !workspaceMatches(p.Workspace, info, id) {
		return result, errInvalidWorkspace
	}
	if _, _, err := i.readTarget(p.ExpectedRevision, providerconfig.Inputs.OfficialInspectionTarget); err != nil {
		return result, i.updateFailure(err)
	}
	diag.result = diagnostics.Failed
	if report.State == "ok" {
		diag.result = diagnostics.OK
	}
	result.ACPInspect = report
	return result, nil
}

func (c *Core) projectACPProbe(report *localipc.ACPInspectReport, probe acp.ProbeResult) error {
	if len(probe.Options) > localipc.MaxOfficialModels {
		return localipc.CommandError("response_too_large")
	}
	report.State, report.ProtocolVersion = "ok", probe.ProtocolVersion
	report.AgentName, report.AgentVersion, report.ResumeMethod = probe.AgentName, probe.AgentVersion, probe.ResumeMethod
	// Scan the original text together, before JSON escaping, without putting
	// private configuration, paths or raw protocol errors on the wire.
	var text strings.Builder
	add := func(s string) {
		text.WriteString(s)
		text.WriteByte(0)
	}
	add(probe.AgentName)
	add(probe.AgentVersion)
	for _, o := range probe.Options {
		if len(o.Values) > localipc.MaxOfficialModels {
			return localipc.CommandError("response_too_large")
		}
		add(o.ID)
		add(o.Name)
		add(o.Category)
		option := localipc.ACPSelectOption{ID: o.ID, Name: o.Name, Category: o.Category, CurrentValue: o.CurrentValue}
		for _, v := range o.Values {
			add(v.Value)
			add(v.Name)
			option.Values = append(option.Values, localipc.ACPSelectValue(v))
		}
		report.Options = append(report.Options, option)
	}
	if !report.Valid() || c.shouldWithholdInput(text.String()) {
		return localipc.CommandError("response_invalid")
	}
	return nil
}
