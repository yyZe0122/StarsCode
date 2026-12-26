package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// OpenInspection opens a separate connection to the same Core. Offer the
// the inspection group in Handshake.OptionalCapabilities when opening c. The
// dialer must open a fresh transport without replacing the main connection.
// As with Reconnect, ctx bounds setup only. Close the returned client when
// the check finishes or to cancel it without disturbing c's subscriptions.
func (c *Client) OpenInspection(ctx context.Context, dial Redial) (*Client, error) {
	if dial == nil {
		return nil, localipc.Error{Code: "unsupported_command"}
	}
	next, err := c.Reconnect(ctx, dial)
	if err != nil {
		return nil, inspectionError(err)
	}
	if next.Negotiated().InstanceID != c.Negotiated().InstanceID {
		_ = next.Close()
		return nil, localipc.Error{Code: "instance_changed"}
	}
	return next, nil
}

func (c *Client) OfficialQuotaRead(ctx context.Context, p localipc.OfficialQuotaReadParams) (localipc.OfficialQuotaReadResult, error) {
	result, _, err := query[localipc.OfficialQuotaReadResult](ctx, c, localipc.OfficialQuotaRead, p)
	return result, inspectionError(err)
}

func (c *Client) OfficialAccountRead(ctx context.Context, p localipc.OfficialAccountReadParams) (localipc.OfficialAccountReadResult, error) {
	result, _, err := query[localipc.OfficialAccountReadResult](ctx, c, localipc.OfficialAccountRead, p)
	r := result.OfficialAccountRead
	if err == nil && (r.ProviderID != p.ProviderID || r.SavedRevision != p.ExpectedRevision) {
		return localipc.OfficialAccountReadResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

func (c *Client) ProviderProbe(ctx context.Context, p localipc.ProviderProbeParams) (localipc.ProviderProbeResult, error) {
	result, _, err := query[localipc.ProviderProbeResult](ctx, c, localipc.ProviderProbe, p)
	return result, inspectionError(err)
}

func (c *Client) ProviderModelsDiscover(ctx context.Context, p localipc.ProviderModelsDiscoverParams) (localipc.ProviderModelsDiscoverResult, error) {
	result, _, err := query[localipc.ProviderModelsDiscoverResult](ctx, c, localipc.ProviderModelsDiscover, p)
	return result, inspectionError(err)
}

func (c *Client) PresetModelsDiscover(ctx context.Context, p localipc.PresetModelsDiscoverParams) (localipc.PresetModelsDiscoverResult, error) {
	result, _, err := query[localipc.PresetModelsDiscoverResult](ctx, c, localipc.PresetModelsDiscover, p)
	if err == nil && !result.PresetModelsDiscover.Matches(p) {
		return localipc.PresetModelsDiscoverResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

// ModelMetadataRefresh can publish a cache even if the reply is lost.
// Core does not retain a receipt for this operation, so never replay it.
func (c *Client) ModelMetadataRefresh(ctx context.Context, p localipc.ModelMetadataRefreshParams) (localipc.ModelMetadataRefreshResult, error) {
	id := newID()
	reply := c.exchange(ctx, id, localipc.ModelMetadataRefresh, p)
	if reply.unknown {
		return localipc.ModelMetadataRefreshResult{}, localipc.Error{RequestID: id, Code: "run_unresolved"}
	}
	result, err := commandResult[localipc.ModelMetadataRefreshResult](localipc.ModelMetadataRefresh, reply)
	return result, inspectionError(err)
}

func (c *Client) OfficialCLICheck(ctx context.Context, p localipc.OfficialCLICheckParams) (localipc.OfficialCLICheckResult, error) {
	result, _, err := query[localipc.OfficialCLICheckResult](ctx, c, localipc.OfficialCLICheck, p)
	return result, inspectionError(err)
}

func (c *Client) OfficialSetupCheck(ctx context.Context, p localipc.OfficialSetupCheckParams) (localipc.OfficialSetupCheckResult, error) {
	result, _, err := query[localipc.OfficialSetupCheckResult](ctx, c, localipc.OfficialSetupCheck, p)
	if err == nil && result.OfficialSetupCheck.Product != p.Product {
		return localipc.OfficialSetupCheckResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

func (c *Client) OfficialModelsDiscover(ctx context.Context, p localipc.OfficialModelsDiscoverParams) (localipc.OfficialModelsDiscoverResult, error) {
	result, _, err := query[localipc.OfficialModelsDiscoverResult](ctx, c, localipc.OfficialModelsDiscover, p)
	if err == nil && !result.OfficialModelsDiscover.Matches(p) {
		return localipc.OfficialModelsDiscoverResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

func (c *Client) ACPInspect(ctx context.Context, p localipc.ACPInspectParams) (localipc.ACPInspectResult, error) {
	result, _, err := query[localipc.ACPInspectResult](ctx, c, localipc.ACPInspect, p)
	if ctx.Err() != nil {
		return localipc.ACPInspectResult{}, ctx.Err()
	}
	if err == nil && !result.ACPInspect.Matches(p) {
		return localipc.ACPInspectResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

func (c *Client) MCPProbe(ctx context.Context, p localipc.MCPProbeParams) (localipc.ConfigGetResult, error) {
	result, _, err := query[localipc.ConfigGetResult](ctx, c, localipc.MCPProbe, p)
	if ctx.Err() != nil {
		return localipc.ConfigGetResult{}, ctx.Err()
	}
	report := result.Config.MCPProbe
	if err == nil && (report == nil || !report.Valid() || report.ServerID != p.ServerID ||
		report.Workspace != p.Workspace || result.Config.SavedRevision != p.ExpectedRevision) {
		return localipc.ConfigGetResult{}, localipc.Error{Code: "invalid_result"}
	}
	return result, inspectionError(err)
}

// Only expose stable IPC codes and local cancellation or shutdown signals.
// Transport errors and diagnostic details may contain paths or request data.
func inspectionError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed:
		return err
	}
	if problem, ok := err.(localipc.Error); ok {
		problem.Detail = ""
		problem.Diagnostic = nil
		// The generic wire decoder accepts any token as an error code.
		switch problem.Code {
		case "version_mismatch", "protocol_error", "unsupported_command", "instance_changed", "run_unresolved",
			"command_failed", "invalid_result", "receipt_too_large",
			"inspection_busy", "core_closing", "cancelled", "deadline_exceeded", "unknown_provider", "config_conflict",
			"config_io_error", "config_unsafe", "config_invalid", "credential_unavailable", "auth_required",
			"unsupported", "unsupported_profile", "unsupported_driver", "executable_missing", "executable_unsafe",
			"executable_unknown", "forbidden", "rate_limited", "remote_unavailable", "redirect_blocked",
			"response_invalid", "response_too_large", "invalid_workspace":
		default:
			problem.Code = "command_failed"
		}
		return problem
	}
	return localipc.Error{Code: "command_failed"}
}
