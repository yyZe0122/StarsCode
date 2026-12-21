package core

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// ACPInspect is the only inspection that starts a user-configured command.
// It has no execution session, turn, history or resumable receipt in Core.
func (c *Core) ACPInspect(ctx context.Context, p localipc.ACPInspectParams) (result localipc.ACPInspectResult, err error) {
	if !p.Valid() {
		return result, localipc.CommandError("protocol_error")
	}
	var diag inspectionDiagnostic
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	defer func() { c.finishInspection(ctx, i, diagnostics.ProviderProbe, diag, err) }()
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
	// Keep a small part of the IPC deadline for process cleanup and the
	// revision check. A caller disconnect always wins over a partial report.
	by, _ := i.ctx.Deadline()
	probeCtx, cancel := context.WithDeadline(i.ctx, by.Add(-min(time.Until(by)/5, 500*time.Millisecond)))
	defer cancel()
	launch, prepareErr := agentenv.PrepareContext(probeCtx, *instance, c.configDir, path, false)
	var probe acp.ProbeResult
	probeErr := prepareErr
	if prepareErr == nil {
		defer launch.Use.Release()
		if !workspaceMatches(launch.Dir, info, id) {
			return result, errInvalidWorkspace
		}
		if err := i.interrupted(); err != nil {
			return result, err
		}
		probe, probeErr = acp.Probe(probeCtx, launch)
		if err := i.interrupted(); err != nil {
			return result, err
		}
	}
	if probeErr != nil {
		report.Failure = knownFailure(probeErr)
		switch {
		case errors.Is(probeErr, context.DeadlineExceeded) || errors.Is(probeCtx.Err(), context.DeadlineExceeded):
			// The shared "timeout" failure is specifically an HTTP failure.
			report.Reason, report.Failure = "deadline_exceeded", providerapi.NewFailure("command_failed")
		case report.Failure != nil:
			report.Reason = report.Failure.Code
		case prepareErr != nil:
			report.Reason = "process_start"
			report.Failure = providerapi.OfficialFailure(acp.ID, report.Reason)
		default:
			report.Reason = "protocol_invalid"
			report.Failure = providerapi.OfficialFailure(acp.ID, "protocol_invalid")
		}
	}
	if probeErr == nil || report.Reason == "rpc_authentication" && probe.ProtocolVersion == 1 {
		if err := c.projectACPProbe(&report, probe); err != nil {
			return result, err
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
	diag.result, diag.failure = acpDiagnostic(report, probeErr)
	result.ACPInspect = report
	return result, nil
}

func acpDiagnostic(report localipc.ACPInspectReport, probeErr error) (diagnostics.Result, *providerapi.Failure) {
	if report.State == "ok" {
		return diagnostics.OK, nil
	}
	// The timeout report uses command_failed on the wire. An accompanying
	// driver failure can still carry more specific diagnostic evidence.
	if result := inspectionFailure(report.Reason); result == diagnostics.DeadlineExceeded {
		return result, cmp.Or(knownFailure(probeErr), report.Failure)
	}
	return diagnostics.Failed, report.Failure
}

func (c *Core) projectACPProbe(report *localipc.ACPInspectReport, probe acp.ProbeResult) error {
	if len(probe.Options) > localipc.MaxOfficialModels || len(probe.AuthMethods) > localipc.MaxOfficialModels {
		return localipc.CommandError("response_too_large")
	}
	if report.Failure == nil {
		report.State = "ok"
	}
	report.ProtocolVersion = probe.ProtocolVersion
	caps := localipc.ACPCapabilities(probe.Capabilities)
	report.Capabilities = &caps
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
	for _, m := range probe.AuthMethods {
		add(m.ID)
		add(m.Name)
		add(m.Type)
		report.AuthMethods = append(report.AuthMethods, localipc.ACPAuthMethod(m))
	}
	for _, o := range probe.Options {
		if len(o.Values) > localipc.MaxOfficialModels {
			return localipc.CommandError("response_too_large")
		}
		add(o.ID)
		add(o.Name)
		add(o.Category)
		option := localipc.ACPSelectOption{Type: o.Type, ID: o.ID, Name: o.Name, Category: o.Category, CurrentValue: o.CurrentValue}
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
