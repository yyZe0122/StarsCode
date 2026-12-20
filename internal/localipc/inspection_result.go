package localipc

import (
	"encoding/json"
	"errors"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Matches checks the request-specific constraints that a frame alone cannot establish.
func (r PresetModelsDiscoverReport) Matches(p PresetModelsDiscoverParams) bool {
	return r.PresetID == p.PresetID && !slices.ContainsFunc(r.IDs, func(id string) bool {
		return strings.Contains(id, p.APIKey)
	})
}

var errInspectionResult = errors.New("localipc: invalid inspection result")

func decodeInspectionResult(value object, method string) (any, error) {
	raw := value[method]
	o, err := parseObject(raw)
	var source InspectionSource
	if len(value) != 1 || err != nil || !pairedSurrogates(raw) {
		return nil, errInspectionResult
	}
	if method == ACPInspect {
		return decodeACPInspectReport(o)
	}
	if o.take("checked_at", &source.CheckedAt) != nil || !validTimestamp(source.CheckedAt) {
		return nil, errInspectionResult
	}
	if managementInspection(method) {
		return decodeManagementReport(o, method, source.CheckedAt)
	}
	if method == ModelMetadataRefresh {
		r := ModelMetadataRefreshReport{CheckedAt: source.CheckedAt}
		if o.decode(map[string]any{"model_count": &r.ModelCount, "cache": &r.Cache, "effective_for": &r.EffectiveFor},
			map[string]any{"reason": &r.Reason}) != nil || r.ModelCount < 1 {
			return nil, errInspectionResult
		}
		stored := r.Cache == "stored" && r.EffectiveFor == "next_snapshot" && o["reason"] == nil
		unchanged := r.Cache == "unchanged" && r.EffectiveFor == "none" && (r.Reason == "catalog_too_small" || r.Reason == "cache_write_failed")
		if !stored && !unchanged {
			return nil, errInspectionResult
		}
		return ModelMetadataRefreshResult{r}, nil
	}
	if method == PresetModelsDiscover {
		r := PresetModelsDiscoverReport{CheckedAt: source.CheckedAt}
		if o.take("preset_id", &r.PresetID) != nil {
			return nil, errInspectionResult
		}
		if _, ok := providerconfig.ModelListPreset(r.PresetID); !ok || !decodeDiscovery(o, &r.State, &r.IDs, &r.Reason, &r.Failure) {
			return nil, errInspectionResult
		}
		return PresetModelsDiscoverResult{r}, nil
	}
	if method == OfficialModelsDiscover {
		return decodeOfficialModelsReport(o, source.CheckedAt)
	}
	if method == OfficialSetupCheck {
		r := OfficialSetupCheckReport{CheckedAt: source.CheckedAt}
		if o.decode(map[string]any{
			"product": &r.Product, "local": &r.Local, "verified_version": &r.VerifiedVersion, "policy": &r.Policy,
		}, map[string]any{"failure": &r.Failure}) != nil || !r.valid() {
			return nil, errInspectionResult
		}
		return OfficialSetupCheckResult{r}, nil
	}
	if o.take("provider_id", &source.ProviderID) != nil || !validInspectionProvider(source.ProviderID) ||
		o.take("saved_revision", &source.SavedRevision) != nil || strings.TrimSpace(source.SavedRevision) == "" {
		return nil, errInspectionResult
	}
	switch method {
	case ProviderProbe:
		r := ProviderProbeReport{InspectionSource: source}
		if o.decode(map[string]any{"config": &r.Config, "executable": &r.Executable, "network": &r.Network, "auth": &r.Auth}, nil) != nil {
			return nil, errInspectionResult
		}
		return ProviderProbeResult{r}, nil
	case ProviderModelsDiscover:
		r := ProviderModelsDiscoverReport{InspectionSource: source}
		if !decodeDiscovery(o, &r.State, &r.IDs, &r.Reason, &r.Failure) {
			return nil, errInspectionResult
		}
		return ProviderModelsDiscoverResult{r}, nil
	case OfficialCLICheck:
		r := OfficialCLICheckReport{InspectionSource: source}
		if !takeNullable(o, "update_available", &r.UpdateAvailable) || o.decode(map[string]any{
			"product": &r.Product, "local": &r.Local, "verified_version": &r.VerifiedVersion,
			"compatibility": &r.Compatibility, "upstream": &r.Upstream,
		}, map[string]any{"failure": &r.Failure}) != nil || r.Failure != nil && r.Local.State == "detected" && r.Compatibility != "unverified" && r.Upstream.Reason == "" ||
			!validCLIProduct(r) || (r.UpdateAvailable != nil) != (r.Local.Version != "" && r.Upstream.Version != "") {
			return nil, errInspectionResult
		}
		return OfficialCLICheckResult{r}, nil
	}
	return nil, errInspectionResult
}

// These fields must be present even when no observation is available.
func takeNullable(o object, key string, dst any) bool {
	raw := o[key]
	delete(o, key)
	return json.Unmarshal(raw, dst) == nil
}

func takeObservationTime(o object, dst **string) bool {
	return takeNullable(o, "checked_at", dst) && (*dst == nil || validTimestamp(**dst))
}

func inspectionReason(code string) bool {
	switch code {
	case "config_invalid", "credential_unavailable", "auth_required", "unsupported", "unsupported_profile", "unsupported_driver",
		"executable_missing", "executable_unsafe", "executable_unknown", "forbidden", "rate_limited", "remote_unavailable",
		"redirect_blocked", "response_invalid", "response_too_large", "deadline_exceeded":
		return true
	}
	return false
}

func (r *ProbeObservation) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || !takeObservationTime(o, &r.CheckedAt) ||
		o.decode(map[string]any{"state": &r.State}, map[string]any{"reason": &r.Reason, "failure": &r.Failure}) != nil || r.Failure != nil && (r.State == "ok" || r.State == "unsupported" || r.Reason == "") ||
		!slices.Contains([]string{"ok", "failed", "unknown", "unsupported"}, r.State) ||
		(r.State == "ok" || r.State == "failed") && r.CheckedAt == nil ||
		o["reason"] != nil && !inspectionReason(r.Reason) {
		return errInspectionResult
	}
	return nil
}

func (r ProviderModelsDiscoverReport) MarshalJSON() ([]byte, error) {
	if r.IDs == nil {
		r.IDs = []string{}
	}
	type report ProviderModelsDiscoverReport
	return json.Marshal(report(r))
}

func (r PresetModelsDiscoverReport) MarshalJSON() ([]byte, error) {
	if r.IDs == nil {
		r.IDs = []string{}
	}
	type report PresetModelsDiscoverReport
	return json.Marshal(report(r))
}

func decodeDiscovery(o object, state *string, ids *[]string, reason *string, failure **providerapi.Failure) bool {
	return o.decode(map[string]any{"state": state, "ids": ids}, map[string]any{"reason": reason, "failure": failure}) == nil &&
		(*failure == nil || *state == "unsupported" && slices.Contains([]int{404, 405, 501}, (*failure).HTTPStatus)) &&
		slices.Contains([]string{"complete", "truncated", "unsupported"}, *state) &&
		(*state != "unsupported" || len(*ids) == 0) && validModelIDs(*ids) &&
		(o["reason"] == nil || inspectionReason(*reason))
}

func validModelIDs(ids []string) bool {
	if len(ids) > 1024 {
		return false
	}
	for i, id := range ids {
		if id == "" || len(id) > 256 || i > 0 && id <= ids[i-1] || strings.Contains(id, "://") || strings.HasPrefix(id, "//") {
			return false
		}
		// Opaque URLs can lack "//". A model tag such as name:latest is valid.
		if scheme, _, ok := strings.Cut(id, ":"); ok {
			switch strings.ToLower(scheme) {
			case "http", "https", "file", "ftp", "mailto", "data", "javascript":
				return false
			}
		}
		for _, r := range id {
			if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return false
			}
		}
	}
	return true
}

var cliVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// A package declaring the protocol baseline cannot verify the native image.
func (r LocalCLI) Compatibility(reference string) string {
	switch {
	case r.State != "detected":
		return "unknown"
	case r.Version != reference:
		return "unverified"
	case r.SHA256 == "match":
		return "verified"
	default:
		return "unknown"
	}
}

func validCLIProduct(r OfficialCLICheckReport) bool {
	if r.Compatibility != r.Local.Compatibility(r.VerifiedVersion) {
		return false
	}
	switch r.Product {
	case "codex", "claude":
		if r.Local.SHA256 == "not_applicable" {
			return r.Local.State != "unsupported" && cliVersion.MatchString(r.VerifiedVersion)
		}
		fallthrough
	case "kimi-code", "antigravity":
		return r.Local.SHA256 != "not_applicable" && cliVersion.MatchString(r.VerifiedVersion) &&
			(r.Product != "kimi-code" || r.Local.Verification != "windows_signature") && r.Compatibility != "unverified"
	case "", "acp":
		// An ACP instance without a named product has no version evidence.
		return r.Local.State == "unsupported" && r.Local.SHA256 == "not_applicable" && r.VerifiedVersion == "" && r.Upstream.State == "unsupported"
	}
	return false
}

func (r OfficialSetupCheckReport) valid() bool {
	if r.Failure != nil && r.Policy == "compatible" || !ValidOfficialSetupProduct(r.Product) || !cliVersion.MatchString(r.VerifiedVersion) {
		return false
	}
	// Only a verified native binary can have a policy observation.
	switch r.Local.State {
	case "detected":
		if r.Local.SHA256 != "match" || r.Local.Version != r.VerifiedVersion {
			return false
		}
		switch r.Policy {
		case "compatible", "profile_missing", "provider_conflict", "integrations_conflict", "policy_conflict":
			return true
		case "default_mode_required":
			return r.Product == providerconfig.AntigravityDriver
		}
	case "missing", "unsafe":
		return r.Policy == "unchecked" && r.Local.SHA256 == "unknown"
	case "unknown":
		return r.Policy == "unchecked" && (r.Local.SHA256 == "unknown" || r.Local.SHA256 == "mismatch")
	case "unsupported":
		return r.Policy == "unchecked" && r.Local.SHA256 == "unsupported_platform"
	}
	return false
}

func (r *LocalCLI) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*r = LocalCLI{}
	if err != nil || o.decode(map[string]any{"state": &r.State, "sha256": &r.SHA256},
		map[string]any{"version": &r.Version, "verification": &r.Verification}) != nil ||
		(r.State == "detected") != (o["version"] != nil) || o["version"] != nil && !cliVersion.MatchString(r.Version) {
		return errInspectionResult
	}
	switch {
	case r.State == "detected" && r.SHA256 == "match":
		if r.Verification == "known_sha256" || r.Verification == "windows_signature" && runtime.GOOS == "windows" {
			return nil
		}
	case o["verification"] != nil:
		if r.State == "unknown" && r.SHA256 == "unknown" && r.Verification == "read_failed" {
			return nil
		}
	case r.SHA256 == "not_applicable" && slices.Contains([]string{"detected", "missing", "unsafe", "unknown", "unsupported"}, r.State),
		r.SHA256 == "unknown" && (r.State == "missing" || r.State == "unsafe" || r.State == "unknown"),
		r.SHA256 == "mismatch" && r.State == "unknown",
		r.SHA256 == "unsupported_platform" && r.State == "unsupported":
		return nil
	}
	return errInspectionResult
}

func (r *UpstreamCLI) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || !takeObservationTime(o, &r.CheckedAt) ||
		o.decode(map[string]any{"state": &r.State}, map[string]any{"version": &r.Version, "reason": &r.Reason}) != nil ||
		!slices.Contains([]string{"not_checked", "available", "unknown", "unsupported"}, r.State) ||
		(r.State == "available" || r.State == "unknown") != (r.CheckedAt != nil) ||
		(r.State == "available") != (o["version"] != nil) || o["version"] != nil && !cliVersion.MatchString(r.Version) ||
		o["reason"] != nil && !inspectionReason(r.Reason) {
		return errInspectionResult
	}
	return nil
}
