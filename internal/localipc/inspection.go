package localipc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	DefaultInspectionTimeoutMS = 10_000
	MaxInspectionTimeoutMS     = 30_000
)

type providerProbeHost interface {
	ProviderProbe(context.Context, ProviderProbeParams) (ProviderProbeResult, error)
}

type providerModelsDiscoverHost interface {
	ProviderModelsDiscover(context.Context, ProviderModelsDiscoverParams) (ProviderModelsDiscoverResult, error)
}

type presetModelsDiscoverHost interface {
	PresetModelsDiscover(context.Context, PresetModelsDiscoverParams) (PresetModelsDiscoverResult, error)
}

type modelMetadataRefreshHost interface {
	ModelMetadataRefresh(context.Context, ModelMetadataRefreshParams) (ModelMetadataRefreshResult, error)
}

type officialCLICheckHost interface {
	OfficialCLICheck(context.Context, OfficialCLICheckParams) (OfficialCLICheckResult, error)
}

type officialSetupCheckHost interface {
	OfficialSetupCheck(context.Context, OfficialSetupCheckParams) (OfficialSetupCheckResult, error)
}

type officialModelsDiscoverHost interface {
	OfficialModelsDiscover(context.Context, OfficialModelsDiscoverParams) (OfficialModelsDiscoverResult, error)
}

func (PresetModelsDiscoverParams) String() string     { return "PresetModelsDiscoverParams{redacted}" }
func (p PresetModelsDiscoverParams) GoString() string { return p.String() }

func ValidOfficialSetupProduct(product string) bool {
	return product == providerconfig.CodexDriver || product == providerconfig.AntigravityDriver
}

func inspectionMethod(method string) bool {
	return managementInspection(method) || method == ProviderProbe || method == ProviderModelsDiscover || method == PresetModelsDiscover ||
		method == ModelMetadataRefresh || method == OfficialCLICheck || method == OfficialSetupCheck || method == OfficialModelsDiscover || method == ACPInspect
}

func allowsInspection(capabilities []string, method string) bool {
	return Methods[method].Group == GroupInspection && slices.Contains(capabilities, GroupInspection)
}

var errInspectionParams = errors.New("localipc: invalid inspection parameters")

func validInspectionProvider(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "/\x00\r\n")
}

func decodeInspectionParams(method string, raw json.RawMessage) (any, error) {
	fields, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) {
		return nil, errInspectionParams
	}
	if method == OfficialModelsDiscover {
		return decodeOfficialModelsParams(fields)
	}
	if managementInspection(method) {
		return decodeManagementParams(fields, method)
	}
	if method == ACPInspect {
		return decodeACPInspectParams(fields)
	}
	var id, revision, key string
	var upstream, fullCatalog bool
	scope, timeout := "local", DefaultInspectionTimeoutMS
	optional := map[string]any{"timeout_ms": &timeout}
	if method == OfficialSetupCheck {
		if fields.take("product", &id) != nil || !ValidOfficialSetupProduct(id) {
			return nil, errInspectionParams
		}
	} else if method == PresetModelsDiscover {
		if fields.take("preset_id", &id) != nil || fields.take("api_key", &key) != nil {
			return nil, errInspectionParams
		}
		if _, ok := providerconfig.ModelListPreset(id); !ok || !providerconfig.ValidPresetAPIKey(key) {
			return nil, errInspectionParams
		}
	} else if method != ModelMetadataRefresh {
		if fields.take("provider_id", &id) != nil || !validInspectionProvider(id) {
			return nil, errInspectionParams
		}
		optional["expected_revision"] = &revision
	}
	switch method {
	case ProviderProbe:
		optional["scope"] = &scope
	case ModelMetadataRefresh:
		optional["full_catalog"] = &fullCatalog
	case OfficialCLICheck:
		optional["check_upstream"] = &upstream
	}
	if fields.decode(nil, optional) != nil || timeout < 1 || timeout > MaxInspectionTimeoutMS ||
		scope != "local" && scope != "remote" || fields["expected_revision"] != nil && strings.TrimSpace(revision) == "" {
		return nil, errInspectionParams
	}
	switch method {
	case ProviderProbe:
		return ProviderProbeParams{ProviderID: id, ExpectedRevision: revision, Scope: scope, TimeoutMS: timeout}, nil
	case ProviderModelsDiscover:
		return ProviderModelsDiscoverParams{ProviderID: id, ExpectedRevision: revision, TimeoutMS: timeout}, nil
	case PresetModelsDiscover:
		return PresetModelsDiscoverParams{PresetID: id, APIKey: key, TimeoutMS: timeout}, nil
	case ModelMetadataRefresh:
		return ModelMetadataRefreshParams{FullCatalog: fullCatalog, TimeoutMS: timeout}, nil
	case OfficialCLICheck:
		return OfficialCLICheckParams{ProviderID: id, ExpectedRevision: revision, CheckUpstream: upstream, TimeoutMS: timeout}, nil
	case OfficialSetupCheck:
		return OfficialSetupCheckParams{Product: id, TimeoutMS: timeout}, nil
	}
	return nil, errInspectionParams
}

type inspectionCorrelationKey struct{}

// InspectionCorrelationID is absent for direct calls and for methods outside
// the logged read-only inspections. Never pass the original ticket to the host.
func InspectionCorrelationID(ctx context.Context) string {
	id, _ := ctx.Value(inspectionCorrelationKey{}).(string)
	return id
}

func inspectionContext(ctx context.Context, instance, method, ticket string) context.Context {
	switch method {
	case ProviderProbe, ProviderModelsDiscover, PresetModelsDiscover, OfficialCLICheck, OfficialSetupCheck,
		OfficialModelsDiscover, OfficialQuotaRead, ACPInspect:
		// The desktop bridge hashes the same NUL-separated UTF-8 fields.
		sum := sha256.Sum256([]byte("starscode/diagnostics/inspection/v1\x00" + instance + "\x00" + method + "\x00" + ticket))
		return context.WithValue(ctx, inspectionCorrelationKey{}, hex.EncodeToString(sum[:16]))
	}
	return ctx
}

func (c *serverConn) dispatchInspection(ctx context.Context, req Request) error {
	if !allowsInspection(c.capabilities, req.Method) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	params, err := decodeInspectionParams(req.Method, req.Params.(json.RawMessage))
	if err != nil {
		return err
	}
	// Even a cache refresh is connection-scoped and has no replayable receipt.
	ctx = inspectionContext(ctx, c.server.instanceID, req.Method, req.RequestID)
	c.readCommand(req.RequestID, func() (any, error) {
		switch p := params.(type) {
		case ProviderProbeParams:
			return runInspection(ctx, p.TimeoutMS, p, c.server.probe.ProviderProbe)
		case ProviderModelsDiscoverParams:
			return runInspection(ctx, p.TimeoutMS, p, c.server.discover.ProviderModelsDiscover)
		case PresetModelsDiscoverParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.preset.PresetModelsDiscover)
			if err == nil && !result.PresetModelsDiscover.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case ModelMetadataRefreshParams:
			return runInspection(ctx, p.TimeoutMS, p, c.server.refresh.ModelMetadataRefresh)
		case OfficialCLICheckParams:
			return runInspection(ctx, p.TimeoutMS, p, c.server.checkCLI.OfficialCLICheck)
		case OfficialQuotaReadParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.host.(officialQuotaHost).OfficialQuotaRead)
			if err == nil && !p.matches(result) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case OfficialAccountReadParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.cliManage.OfficialAccountRead)
			r := result.OfficialAccountRead
			if err == nil && (r.ProviderID != p.ProviderID || r.SavedRevision != p.ExpectedRevision) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case OfficialCLIUpdatePreviewParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.cliManage.OfficialCLIUpdatePreview)
			r := result.OfficialCLIUpdatePreview
			if err == nil && (r.ProviderID != p.ProviderID || r.SavedRevision != p.ExpectedRevision) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case OfficialCLIUpdateApplyParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.cliManage.OfficialCLIUpdateApply)
			r := result.OfficialCLIUpdateApply
			if err == nil && (r.PlanID != p.PlanID || r.SavedRevision != p.ExpectedRevision) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case OfficialSetupCheckParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.checkSetup.OfficialSetupCheck)
			if err == nil && result.OfficialSetupCheck.Product != p.Product {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case OfficialModelsDiscoverParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.cliModels.OfficialModelsDiscover)
			if err == nil && !result.OfficialModelsDiscover.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		case ACPInspectParams:
			result, err := runInspection(ctx, p.TimeoutMS, p, c.server.acpInspector.ACPInspect)
			if err == nil && !result.ACPInspect.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, err
		}
		panic("localipc: unregistered inspection parameters")
	})
	return nil
}

func runInspection[P, R any](ctx context.Context, timeoutMS int, p P, run func(context.Context, P) (R, error)) (R, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	result, err := run(ctx, p)
	if _, inspecting := any(p).(ACPInspectParams); inspecting && err == nil {
		err = ctx.Err()
	}
	if err == nil {
		// A completed cache publication stays successful even if cancellation races the reply.
		return result, nil
	}
	// Never forward wrapped errors or DetailedError, even with turn_rules enabled.
	var code CommandError
	switch {
	case errors.As(err, &code):
		switch code {
		case "inspection_busy", "core_closing", "cancelled", "unknown_provider", "config_conflict",
			"config_io_error", "config_unsafe", "unsupported_command", errInvalidWorkspace:
			return result, scopedError(code, err)
		}
		if inspectionReason(string(code)) {
			return result, scopedError(code, err)
		}
	case errors.Is(err, context.DeadlineExceeded):
		return result, CommandError("deadline_exceeded")
	case errors.Is(err, context.Canceled):
		return result, CommandError("cancelled")
	}
	return result, scopedError("command_failed", err)
}
