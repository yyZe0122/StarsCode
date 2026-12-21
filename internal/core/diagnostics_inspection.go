package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type inspectionDiagnostic struct {
	failure    *providerapi.Failure
	provider   diagnostics.ProviderID
	result     diagnostics.Result
	count      *int64
	durationMS *int64
}

// A credential lookup follows a successful declaration lookup. A revision
// alone is insufficient: even an undecodable config can have one.
func (i *inspection) diagnosticProvider(targetErr error) diagnostics.ProviderID {
	if i.providerID != "" && (targetErr == nil || errors.Is(targetErr, providerconfig.ErrCredentialUnavailable)) {
		return i.core.hashProvider(i.providerID)
	}
	return diagnostics.ProviderID{}
}

// Record the final host outcome before releasing the worker to shutdown.
// Rechecking the context here could downgrade a completed cache publication.
func (c *Core) finishInspection(ctx context.Context, i *inspection, op diagnostics.Operation, d inspectionDiagnostic, err error) {
	if i != nil {
		defer i.end()
	}
	if err != nil {
		code, _ := errors.AsType[localipc.CommandError](err)
		d.failure = localipc.CommandFailure(code, err)
		d.result = inspectionFailure(string(code))
	}
	// A generic command fallback adds no evidence to a specific outcome.
	if d.failure != nil && d.failure.Code == "command_failed" && d.result != diagnostics.Failed {
		d.failure = nil
	}
	level := diagnostics.Warn
	if d.result == diagnostics.OK {
		level = diagnostics.Info
	}
	c.recordDiagnostic(level, op, d.result, diagnostics.Fields{
		CorrelationID: localipc.InspectionCorrelationID(ctx), DurationMS: d.durationMS,
		Failure: d.failure, ProviderID: d.provider, Attrs: diagnostics.Attrs{Count: d.count},
	})
}

func inspectionFailure(code string) diagnostics.Result {
	switch code {
	case "cancelled", "deadline_exceeded", "core_closing", "inspection_busy", "unknown_provider", "invalid_workspace",
		"config_conflict", "config_invalid", "config_unsafe", "config_io_error", "credential_unavailable",
		"unsupported", "unsupported_profile", "unsupported_driver", "executable_missing", "executable_unsafe",
		"executable_unknown", "auth_required", "forbidden", "rate_limited", "remote_unavailable",
		"redirect_blocked", "response_invalid", "response_too_large", "catalog_too_small", "cache_write_failed":
		return diagnostics.Result(code)
	}
	return diagnostics.Failed
}

func probeDiagnostic(report localipc.ProviderProbeReport) diagnostics.Result {
	for _, obs := range [...]localipc.ProbeObservation{report.Config, report.Executable, report.Network, report.Auth} {
		// An unobserved check has no reason. A real response can supply one
		// even when it leaves authentication unknown (for example, HTTP 429).
		if obs.State == "failed" || obs.Reason != "" {
			return inspectionFailure(obs.Reason)
		}
	}
	return diagnostics.OK
}
