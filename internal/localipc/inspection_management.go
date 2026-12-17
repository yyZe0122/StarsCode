package localipc

import (
	"context"
	"regexp"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	OfficialAccountRead      = "official_account_read"
	OfficialCLIUpdatePreview = "official_cli_update_preview"
	OfficialCLIUpdateApply   = "official_cli_update_apply"
	UpdateTimeoutMS          = 150000
	MaxUpdateInstances       = 256
)

type officialManagementHost interface {
	OfficialAccountRead(context.Context, OfficialAccountReadParams) (OfficialAccountReadResult, error)
	OfficialCLIUpdatePreview(context.Context, OfficialCLIUpdatePreviewParams) (OfficialCLIUpdatePreviewResult, error)
	OfficialCLIUpdateApply(context.Context, OfficialCLIUpdateApplyParams) (OfficialCLIUpdateApplyResult, error)
}

func managementInspection(method string) bool {
	return method == OfficialQuotaRead || method == OfficialAccountRead || method == OfficialCLIUpdatePreview || method == OfficialCLIUpdateApply
}

type OfficialAccountReadParams struct {
	ProviderID       string `json:"provider_id"`
	ExpectedRevision string `json:"expected_revision"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}

// An omitted provider selects every enabled official declaration.
type OfficialCLIUpdatePreviewParams struct {
	ProviderID       string `json:"provider_id,omitempty"`
	ExpectedRevision string `json:"expected_revision"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}

// Only the Core's one-use plan can select an installation or a target.
type OfficialCLIUpdateApplyParams struct {
	PlanID           string `json:"plan_id"`
	ExpectedRevision string `json:"expected_revision"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}

func decodeManagementParams(o object, method string) (any, error) {
	var id, revision, plan string
	if o.take("expected_revision", &revision) != nil || !officialDigest.MatchString(revision) {
		return nil, errInspectionParams
	}
	timeout, limit := 10000, 10000
	if method == OfficialCLIUpdateApply {
		if o.take("plan_id", &plan) != nil || !officialDigest.MatchString(plan) {
			return nil, errInspectionParams
		}
		timeout, limit = UpdateTimeoutMS, 180000
	} else if method == OfficialQuotaRead || method == OfficialAccountRead || o["provider_id"] != nil {
		if o.take("provider_id", &id) != nil || !driver.ValidMachineID(id) {
			return nil, errInspectionParams
		}
	}
	var refresh bool
	if method == OfficialQuotaRead && o.take("refresh", &refresh) != nil {
		return nil, errInspectionParams
	}
	if o.decode(nil, map[string]any{"timeout_ms": &timeout}) != nil || timeout < 1 || timeout > limit {
		return nil, errInspectionParams
	}
	switch method {
	case OfficialQuotaRead:
		return OfficialQuotaReadParams{id, revision, refresh, timeout}, nil
	case OfficialAccountRead:
		return OfficialAccountReadParams{id, revision, timeout}, nil
	case OfficialCLIUpdatePreview:
		return OfficialCLIUpdatePreviewParams{id, revision, timeout}, nil
	default:
		return OfficialCLIUpdateApplyParams{plan, revision, timeout}, nil
	}
}

type OfficialAccountReadResult struct {
	OfficialAccountRead OfficialAccountReport `json:"official_account_read"`
}

type OfficialAccountReport struct {
	InspectionSource
	Product     string               `json:"product"`
	State       string               `json:"state"`
	AuthType    string               `json:"auth_type"`
	Plan        string               `json:"plan"`
	MaskedEmail string               `json:"masked_email,omitempty"`
	Failure     *providerapi.Failure `json:"failure,omitempty"`
}

func (OfficialAccountReport) String() string     { return "OfficialAccountReport{redacted}" }
func (r OfficialAccountReport) GoString() string { return r.String() }

var maskedEmail = regexp.MustCompile(`^[a-zA-Z0-9]?\*\*\*@[A-Za-z0-9.-]{1,253}$`)

func (r OfficialAccountReport) Valid() bool {
	if !validTimestamp(r.CheckedAt) || !driver.ValidMachineID(r.ProviderID) || !officialDigest.MatchString(r.SavedRevision) ||
		!managementProduct(r.Product) || r.Failure != nil && !r.Failure.Valid() {
		return false
	}
	if r.State != "ok" {
		return slices.Contains([]string{"unknown", "unsupported", "signed_out"}, r.State) && r.MaskedEmail == "" && r.AuthType == "unknown" && r.Plan == "unknown"
	}
	if r.Failure != nil || r.MaskedEmail != "" && !maskedEmail.MatchString(r.MaskedEmail) {
		return false
	}
	switch r.Product {
	case "codex":
		return slices.Contains([]string{"chatgpt", "apiKey", "amazonBedrock", "gcp"}, r.AuthType) &&
			slices.Contains([]string{"unknown", "free", "go", "plus", "pro", "prolite", "promax", "team", "business", "enterprise", "edu", "k12", "plus_student", "enterprise_cbp", "business_cbp"}, r.Plan)
	case "claude":
		return slices.Contains([]string{"unknown", "claude.ai", "api_key", "oauth_token", "bedrock", "vertex", "foundry", "console"}, r.AuthType) &&
			slices.Contains([]string{"unknown", "free", "pro", "max", "team", "enterprise"}, r.Plan)
	}
	return false
}

func managementProduct(product string) bool {
	return slices.Contains([]string{"codex", "claude", "antigravity", "kimi-code", "acp"}, product)
}

type OfficialCLIUpdatePreviewResult struct {
	OfficialCLIUpdatePreview OfficialCLIUpdateReport `json:"official_cli_update_preview"`
}
type OfficialCLIUpdateApplyResult struct {
	OfficialCLIUpdateApply OfficialCLIUpdateReport `json:"official_cli_update_apply"`
}

type OfficialCLIUpdateReport struct {
	PlanID        string          `json:"plan_id"`
	ProviderID    string          `json:"provider_id,omitempty"`
	SavedRevision string          `json:"saved_revision"`
	Platform      string          `json:"platform"`
	CheckedAt     string          `json:"checked_at"`
	Items         []CLIUpdateItem `json:"items"`
}
type CLIUpdateItem struct {
	InstallationKey string               `json:"installation_key"`
	ProviderIDs     []string             `json:"provider_ids"`
	Product         string               `json:"product"`
	Source          string               `json:"source"`
	Version         string               `json:"version"`
	SHA256          string               `json:"sha256"`
	TargetVersion   string               `json:"target_version"`
	State           string               `json:"state"`
	Reason          string               `json:"reason"`
	Guidance        string               `json:"guidance"`
	AfterVersion    string               `json:"after_version,omitempty"`
	AfterSHA256     string               `json:"after_sha256,omitempty"`
	Failure         *providerapi.Failure `json:"failure,omitempty"`
}

func (p *CLIUpdateItem) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"installation_key": &p.InstallationKey, "provider_ids": &p.ProviderIDs, "product": &p.Product, "source": &p.Source,
		"version": &p.Version, "sha256": &p.SHA256, "target_version": &p.TargetVersion, "state": &p.State,
		"reason": &p.Reason, "guidance": &p.Guidance,
	}, map[string]any{"after_version": &p.AfterVersion, "after_sha256": &p.AfterSHA256, "failure": &p.Failure}) != nil ||
		o["after_version"] != nil && p.AfterVersion == "" || o["after_sha256"] != nil && p.AfterSHA256 == "" {
		return errInspectionResult
	}
	return nil
}

var updatePlatform = regexp.MustCompile(`^[a-z0-9]{1,16}/[a-z0-9]{1,16}$`)

func (r OfficialCLIUpdateReport) Valid(apply bool) bool {
	if !validTimestamp(r.CheckedAt) || !officialDigest.MatchString(r.PlanID) || !officialDigest.MatchString(r.SavedRevision) ||
		!updatePlatform.MatchString(r.Platform) || r.Items == nil || len(r.Items) > MaxUpdateInstances ||
		r.ProviderID != "" && (len(r.Items) != 1 || !slices.Contains(r.Items[0].ProviderIDs, r.ProviderID)) {
		return false
	}
	keys, ids := map[string]bool{}, map[string]bool{}
	for _, v := range r.Items {
		if !officialDigest.MatchString(v.InstallationKey) || keys[v.InstallationKey] || len(v.ProviderIDs) == 0 ||
			!v.valid(apply, r.Platform) {
			return false
		}
		keys[v.InstallationKey] = true
		for _, id := range v.ProviderIDs {
			if ids[id] || !driver.ValidMachineID(id) {
				return false
			}
			ids[id] = true
		}
	}
	return len(ids) <= MaxUpdateInstances
}

func (v CLIUpdateItem) valid(apply bool, platform string) bool {
	if !managementProduct(v.Product) || !slices.Contains([]string{"npm", "desktop", "configured", "path", "unknown"}, v.Source) ||
		!slices.Contains([]string{"match", "mismatch", "unknown", "not_applicable", "unsupported_platform"}, v.SHA256) ||
		!slices.Contains([]string{"", "match", "mismatch", "unknown", "unsupported_platform"}, v.AfterSHA256) ||
		!slices.Contains([]string{"none", "confirm_npm", "official_installer", "desktop_updater", "review_settings", "check_again", "wait_until_idle"}, v.Guidance) ||
		!slices.Contains([]string{"supported_target", "current", "disabled", "unsupported", "missing", "unsafe", "digest_mismatch", "unverified", "desktop_bundle", "unconfirmed_source", "fixed_version", "npm_unavailable", "installation_busy", "installation_changed", "process_start", "process_exit", "deadline_exceeded", "cancelled", "verified"}, v.Reason) ||
		v.Failure != nil && !v.Failure.Valid() {
		return false
	}
	for _, s := range []string{v.Version, v.TargetVersion, v.AfterVersion} {
		if s != "" && (len(s) > 64 || !cliVersion.MatchString(s)) {
			return false
		}
	}
	if (v.Version != "") != (v.SHA256 == "match") || (v.AfterVersion != "") != (v.AfterSHA256 == "match") {
		return false
	}
	if v.State == "updatable" || v.State == "updated" {
		if v.Failure != nil || platform != "windows/amd64" || v.Product != "codex" || v.Source != "npm" ||
			v.Version == "" || v.TargetVersion == "" || v.Version == v.TargetVersion {
			return false
		}
	}
	if !apply {
		return v.AfterSHA256 == "" && slices.Contains([]string{"updatable", "manual_only", "up_to_date", "unsupported", "disabled"}, v.State)
	}
	switch v.State {
	case "updated":
		return v.AfterVersion == v.TargetVersion && v.Reason == "verified"
	case "failed", "unverified", "cancelled":
		return v.Failure != nil
	case "skipped":
		return true
	}
	return false
}

func decodeManagementReport(o object, method, at string) (any, error) {
	if method == OfficialQuotaRead {
		var r OfficialQuotaReport
		r.CheckedAt = at
		if o.decode(map[string]any{"provider_id": &r.ProviderID, "saved_revision": &r.SavedRevision, "state": &r.State, "product": &r.Product, "groups": &r.Groups}, nil) != nil || !r.Valid() {
			return nil, errInspectionResult
		}
		return OfficialQuotaReadResult{r}, nil
	}
	if method == OfficialAccountRead {
		r := OfficialAccountReport{}
		r.CheckedAt = at
		if o.decode(map[string]any{"provider_id": &r.ProviderID, "saved_revision": &r.SavedRevision,
			"product": &r.Product, "state": &r.State, "auth_type": &r.AuthType, "plan": &r.Plan},
			map[string]any{"masked_email": &r.MaskedEmail, "failure": &r.Failure}) != nil ||
			o["masked_email"] != nil && r.MaskedEmail == "" || !r.Valid() {
			return nil, errInspectionResult
		}
		return OfficialAccountReadResult{r}, nil
	}
	r := OfficialCLIUpdateReport{CheckedAt: at}
	if o.decode(map[string]any{"plan_id": &r.PlanID, "saved_revision": &r.SavedRevision,
		"platform": &r.Platform, "items": &r.Items}, map[string]any{"provider_id": &r.ProviderID}) != nil ||
		o["provider_id"] != nil && r.ProviderID == "" || !r.Valid(method == OfficialCLIUpdateApply) {
		return nil, errInspectionResult
	}
	if method == OfficialCLIUpdateApply {
		return OfficialCLIUpdateApplyResult{r}, nil
	}
	return OfficialCLIUpdatePreviewResult{r}, nil
}
