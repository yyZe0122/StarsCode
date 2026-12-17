package localipc

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	MaxOfficialPrograms = 32
	MaxOfficialModels   = 1024
)

var (
	officialDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	appVersion     = regexp.MustCompile(`^[0-9]+(\.[0-9]+){2,3}$`)
)

// A saved target pins the declaration and cannot override its executable.
type OfficialModelsDiscoverParams struct {
	Product          string `json:"product"`
	InstallationID   string `json:"installation_id,omitempty"`
	ProviderID       string `json:"provider_id,omitempty"`
	ExpectedRevision string `json:"expected_revision,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}

func validDiscoveryTarget(product, id, revision string) bool {
	return (ValidOfficialSetupProduct(product) || product == providerconfig.ClaudeDriver) &&
		(id == "" && revision == "" || driver.ValidMachineID(id) && officialDigest.MatchString(revision))
}

func (p OfficialModelsDiscoverParams) Valid() bool {
	return validDiscoveryTarget(p.Product, p.ProviderID, p.ExpectedRevision) &&
		(p.InstallationID == "" || p.ProviderID == "" && officialDigest.MatchString(p.InstallationID)) &&
		p.TimeoutMS >= 0 && p.TimeoutMS <= 10000
}

func decodeOfficialModelsParams(o object) (any, error) {
	p := OfficialModelsDiscoverParams{TimeoutMS: 5000}
	if o.decode(map[string]any{"product": &p.Product}, map[string]any{
		"installation_id": &p.InstallationID, "provider_id": &p.ProviderID,
		"expected_revision": &p.ExpectedRevision, "timeout_ms": &p.TimeoutMS,
	}) != nil || !p.Valid() || p.TimeoutMS == 0 || o["installation_id"] != nil && p.InstallationID == "" ||
		o["provider_id"] != nil && p.ProviderID == "" || o["expected_revision"] != nil && p.ExpectedRevision == "" {
		return nil, errInspectionParams
	}
	return p, nil
}

type OfficialModelsDiscoverResult struct {
	OfficialModelsDiscover OfficialModelsDiscoverReport `json:"official_models_discover"`
}

type OfficialModelsDiscoverReport struct {
	Failure          *providerapi.Failure `json:"failure,omitempty"`
	Product          string               `json:"product"`
	CheckedAt        string               `json:"checked_at"`
	ProviderID       string               `json:"provider_id,omitempty"`
	ExpectedRevision string               `json:"expected_revision,omitempty"`
	InstallationID   string               `json:"installation_id,omitempty"`
	Programs         []OfficialProgram    `json:"programs"`
	Models           []OfficialModel      `json:"models"`
	State            string               `json:"state"`
	Login            string               `json:"login,omitempty"`
}

func (OfficialModelsDiscoverReport) String() string     { return "OfficialModelsDiscoverReport{redacted}" }
func (r OfficialModelsDiscoverReport) GoString() string { return r.String() }

type OfficialProgram struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	State      string `json:"state"`
	Version    string `json:"version,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	Executable string `json:"executable,omitempty"`
}

type OfficialModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Hidden        bool     `json:"hidden,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
}

func (r OfficialModelsDiscoverReport) Matches(p OfficialModelsDiscoverParams) bool {
	if r.Product != p.Product || r.ProviderID != p.ProviderID || r.ExpectedRevision != p.ExpectedRevision {
		return false
	}
	if p.InstallationID != "" {
		return r.InstallationID == p.InstallationID
	}
	// Without an explicit choice, never accept a fallback installation.
	return r.InstallationID == "" || len(r.Programs) > 0 && r.Programs[0].ID == r.InstallationID
}

func decodeOfficialModelsReport(o object, at string) (any, error) {
	r := OfficialModelsDiscoverReport{CheckedAt: at}
	if o.decode(map[string]any{
		"product": &r.Product, "programs": &r.Programs, "models": &r.Models, "state": &r.State,
	}, map[string]any{
		"provider_id": &r.ProviderID, "expected_revision": &r.ExpectedRevision,
		"installation_id": &r.InstallationID, "login": &r.Login, "failure": &r.Failure,
	}) != nil || o["installation_id"] != nil && r.InstallationID == "" || o["login"] != nil && r.Login == "" ||
		o["provider_id"] != nil && r.ProviderID == "" || o["expected_revision"] != nil && r.ExpectedRevision == "" || !r.Valid() {
		return nil, errInspectionResult
	}
	return OfficialModelsDiscoverResult{r}, nil
}

func (p *OfficialProgram) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"id": &p.ID, "source": &p.Source, "state": &p.State},
		map[string]any{"version": &p.Version, "app_version": &p.AppVersion, "executable": &p.Executable}) != nil ||
		o["version"] != nil && p.Version == "" || o["app_version"] != nil && p.AppVersion == "" ||
		o["executable"] != nil && p.Executable == "" {
		return errInspectionResult
	}
	return nil
}

func (m *OfficialModel) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"id": &m.ID}, map[string]any{
		"name": &m.Name, "hidden": &m.Hidden, "efforts": &m.Efforts, "default_effort": &m.DefaultEffort,
	}) != nil || o["name"] != nil && m.Name == "" || o["default_effort"] != nil && m.DefaultEffort == "" {
		return errInspectionResult
	}
	return nil
}

func (p OfficialProgram) valid() bool {
	if !officialDigest.MatchString(p.ID) || !slices.Contains([]string{"path", "npm", "desktop", "standalone", "configured"}, p.Source) ||
		p.Version != "" && (len(p.Version) > 64 || !cliVersion.MatchString(p.Version)) ||
		p.AppVersion != "" && (len(p.AppVersion) > 64 || !appVersion.MatchString(p.AppVersion)) {
		return false
	}
	switch p.State {
	case "verified":
		return p.Version != "" && filepath.IsAbs(p.Executable) && utf8.ValidString(p.Executable) &&
			!strings.ContainsFunc(p.Executable, unicode.IsControl) && !slices.Contains(strings.Split(filepath.ToSlash(p.Executable), "/"), "..")
	case "gui_only", "unverified", "unsafe":
		return p.Executable == ""
	}
	return false
}

func validOfficialText(s string) bool {
	return len(s) <= 256 && driver.SelectionValue(s) && !strings.ContainsAny(s, "\\{}") &&
		!strings.HasPrefix(s, "/") && !strings.Contains(s, ":/") && !strings.Contains("/"+s+"/", "/../") &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func (m OfficialModel) valid(product string) bool {
	if !validOfficialText(m.ID) || !validModelIDs([]string{m.ID}) || m.Name != "" && !validOfficialText(m.Name) ||
		m.DefaultEffort != "" && !slices.Contains(m.Efforts, m.DefaultEffort) {
		return false
	}
	var allowed []string
	switch product {
	case providerconfig.CodexDriver:
		allowed = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	case providerconfig.ClaudeDriver:
		allowed = []string{"low", "medium", "high", "xhigh", "max"}
	}
	for n, effort := range m.Efforts {
		if !slices.Contains(allowed, effort) || slices.Contains(m.Efforts[:n], effort) {
			return false
		}
	}
	return true
}

// Valid checks both host output before encoding and untrusted peer receipts.
func (r OfficialModelsDiscoverReport) Valid() bool {
	if r.Failure != nil && (!r.Failure.Valid() || r.State == "ok" || r.State == "empty") {
		return false
	}
	if !validDiscoveryTarget(r.Product, r.ProviderID, r.ExpectedRevision) || !validTimestamp(r.CheckedAt) ||
		r.InstallationID != "" && !officialDigest.MatchString(r.InstallationID) ||
		!slices.Contains([]string{"", "chatgpt", "api_key", "none", "unknown"}, r.Login) ||
		r.Programs == nil || len(r.Programs) > MaxOfficialPrograms || r.Models == nil || len(r.Models) > MaxOfficialModels ||
		(r.State == "ok") != (len(r.Models) > 0) || r.Login != "" && (r.Login == "none") != (r.State == "signed_out") {
		return false
	}
	programs := make(map[string]string, len(r.Programs))
	for _, p := range r.Programs {
		if !p.valid() || programs[p.ID] != "" {
			return false
		}
		programs[p.ID] = p.State
	}
	seen := make(map[string]bool, len(r.Models))
	for _, m := range r.Models {
		if !m.valid(r.Product) || seen[m.ID] {
			return false
		}
		seen[m.ID] = true
	}
	switch r.State {
	case "ok", "empty", "signed_out":
		return programs[r.InstallationID] == "verified"
	case "failed":
		return r.Login == "" || programs[r.InstallationID] == "verified"
	case "missing", "unverified", "blocked":
		return r.Login == ""
	}
	return false
}
