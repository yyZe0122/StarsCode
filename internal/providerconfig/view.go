package providerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Only these fields may cross the management boundary. In particular neither
// Provider nor Resolved is an editable projection.
type ProviderView struct {
	DisplayName      string              `json:"display_name"`
	Enabled          bool                `json:"enabled"`
	UsageAccess      bool                `json:"usage_access"`
	ID               string              `json:"id"`
	Driver           string              `json:"driver,omitempty"`
	Executable       string              `json:"executable,omitempty"`
	ACPProfile       string              `json:"acp_profile,omitempty"`
	ACPArgs          []string            `json:"acp_args,omitzero"`
	ACPMode          string              `json:"acp_mode,omitempty"`
	AuthMode         string              `json:"auth_mode,omitempty"`
	PermissionMode   string              `json:"permission_mode,omitempty"`
	ModelIDs         []string            `json:"model_ids,omitzero"`
	ModelEfforts     map[string]string   `json:"model_efforts,omitzero"`
	SupportedEfforts map[string][]string `json:"supported_efforts,omitzero"`
	Env              map[string]string   `json:"env,omitempty"`
	Type             string              `json:"type,omitempty"`
	Protocol         string              `json:"protocol,omitempty"`
	Options          *OptionsView        `json:"options,omitempty"`
}

type OptionsView struct {
	BaseURL          string                    `json:"baseURL"`
	CompletionPath   string                    `json:"completionPath,omitempty"`
	URLRedacted      bool                      `json:"url_redacted"`
	ResponseFormat   string                    `json:"responseFormat,omitempty"`
	AnthropicVersion string                    `json:"anthropicVersion,omitempty"`
	APIKey           CredentialView            `json:"apiKey"`
	Headers          map[string]CredentialView `json:"headers,omitempty"`
}

type Diagnostic struct {
	File   string `json:"file"`
	Code   string `json:"code"`
	Offset int64  `json:"offset,omitempty"`
}

type Inspection struct {
	Failure         *providerapi.Failure         `json:"failure,omitempty"`
	State           string                       `json:"state"`
	Main            string                       `json:"main"`
	Models          map[string]string            `json:"models,omitempty"`
	Roles           taskRoles                    `json:"roles,omitzero"`
	MCP             *MCPView                     `json:"mcp,omitempty"`
	PermissionRules driver.PermissionRuleSummary `json:"permission_rules,omitzero"`
	Provider        *ProviderView                `json:"provider,omitempty"`
	Model           *Model                       `json:"model,omitempty"`
	Diagnostic      *Diagnostic                  `json:"diagnostic,omitempty"`
}

type MCPView struct {
	Enabled bool                     `json:"enabled"`
	Servers map[string]MCPServerView `json:"servers"`
}

// Process arguments can contain tokens too. They are retained unless the
// operator supplies a new array. Never project the saved arguments.
type MCPServerView struct {
	Enabled     bool                      `json:"enabled"`
	Type        string                    `json:"type"`
	AllowTools  []string                  `json:"allow_tools,omitempty"`
	DenyTools   []string                  `json:"deny_tools,omitempty"`
	Command     string                    `json:"command,omitempty"`
	ArgsSet     bool                      `json:"args_set"`
	Env         map[string]CredentialView `json:"env,omitempty"`
	URL         string                    `json:"url,omitempty"`
	URLRedacted bool                      `json:"url_redacted"`
	Headers     map[string]CredentialView `json:"headers,omitempty"`
}

func mcpView(config *MCPConfig, env map[string]string) *MCPView {
	view := &MCPView{Enabled: true, Servers: make(map[string]MCPServerView)}
	if config == nil {
		return view
	}
	credentials := func(entries map[string]string) map[string]CredentialView {
		out := make(map[string]CredentialView, len(entries))
		for name, ref := range entries {
			out[name] = credentialView(ref, env)
		}
		return out
	}
	view.Enabled = config.IsEnabled()
	for id, s := range config.Servers {
		kind, _ := s.ResolvedType()
		v := MCPServerView{Type: kind, Enabled: s.IsEnabled(), AllowTools: s.AllowTools, DenyTools: s.DenyTools}
		if kind == MCPTypeStdio {
			v.Command, v.ArgsSet, v.Env = s.Command, len(s.Args) != 0, credentials(s.Env)
		} else {
			v.URL, v.URLRedacted = displayURL(strings.TrimSpace(s.URL))
			v.Headers = credentials(s.Headers)
		}
		view.Servers[id] = v
	}
	return view
}

func displayURL(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, "{file:") {
		return "", true
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		if parsed.Hostname() != "" && (parsed.Scheme == "http" || parsed.Scheme == "https") {
			return parsed.Scheme + "://" + parsed.Host, true
		}
		return "", true
	}
	return raw, false
}

// A settings view may report a missing reference without opening its contents.
func (in Inputs) missingReference(ref string, value CredentialView) bool {
	if value.Source == "env" {
		return !value.ProcessOverride && !value.LocalSet
	}
	if path, ok := placeholder(strings.TrimSpace(ref), "file"); ok {
		if !filepath.IsAbs(path) {
			path = filepath.Join(in.dir, path)
		}
		_, err := os.Stat(filepath.Clean(path))
		return errors.Is(err, os.ErrNotExist)
	}
	return false
}

func (in Inputs) Inspect(id, key string) Inspection {
	return in.inspect(id, key, false, false, nil)
}

type budgetPreview struct {
	provider, key, selected string
	running                 *Snapshot
	model                   *Resolved
}

// ModelDetails is a transient settings projection, never part of a binding.
type ModelDetails struct {
	Budget     ModelBudget
	Candidates []modelcatalog.Candidate
}

// InspectModelBudget uses the matching runtime snapshot or the catalog loaded
// for saved-file validation. A fallback changes only the declaration to edit.
func (in Inputs) InspectModelBudget(id, selected string, prefixed, candidates bool, running *Snapshot) (Inspection, *ModelDetails) {
	preview := budgetPreview{provider: id, key: selected, selected: selected, running: running}
	if prefixed {
		preview.key = id + "/" + selected
	}
	view := in.inspect(id, preview.key, false, false, &preview)
	if view.State != "editable" || view.Model == nil || !view.Provider.Enabled || view.Failure != nil {
		return view, nil
	}
	if running != nil {
		var err error
		preview.model, err = running.Resolve(id + "/" + selected)
		if err != nil {
			return view, nil
		}
	} else if preview.model == nil {
		return view, nil
	}
	return view, preview.model.ModelDetails(*view.Model, candidates)
}

func (m *Resolved) ModelDetails(declared Model, candidates bool) *ModelDetails {
	d := &ModelDetails{Budget: m.Budget}
	if !candidates {
		return d
	}
	for _, row := range m.Catalog.Candidates(m.BaseURL, m.ModelID) {
		b := m.Budget
		if !b.CatalogMatched {
			var err error
			b, err = resolveModelBudget(declared, m.ModelID, row.Limits, true)
			if err != nil {
				continue // Incompatible with an explicit limit on this model.
			}
		}
		row.Context, row.Output = b.ContextWindow, b.MaxTokens
		d.Candidates = append(d.Candidates, row)
	}
	return d
}

func (in Inputs) InspectRoles() Inspection {
	return in.inspect("", "", true, false, nil)
}

func (in Inputs) InspectMCP() Inspection {
	return in.inspect("", "", false, true, nil)
}

func (in Inputs) inspect(id, key string, roles, mcp bool, preview *budgetPreview) (result Inspection) {
	defer func() {
		if d := result.Diagnostic; d != nil {
			result.Failure = configProblem(d.File, d.Code, d.Offset)
		}
	}()
	if in.Active == "" {
		return Inspection{State: "missing"}
	}
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		code := "invalid_json"
		if errors.Is(err, errDuplicate) {
			code = "duplicate_key"
		}
		return Inspection{State: "invalid", Diagnostic: &Diagnostic{in.Active, code, pos}}
	}
	env, envErr := parseEnv(bytes.NewReader(in.env), EnvFilename)
	f, err := in.checkFile(doc, nil, preview)
	view := Inspection{State: "editable"}
	if err != nil {
		view.State = "invalid"
		view.Diagnostic = &Diagnostic{File: in.Active, Code: "invalid_fields"}
		if f := providerapi.FailureOf(err); f != nil {
			view.Diagnostic.Offset = f.Offset
		}
		// Keep uniquely addressable fields available while repairing a bad
		// entry. Only a successfully decoded declaration can be projected.
		f.Model, _ = doc["model"].(string)
		f.Models = map[string]string{}
		slots, _ := doc["models"].(Fields)
		for role := range allowedModelRoles {
			if ref, ok := slots[role].(string); ok {
				f.Models[role] = ref
			}
		}
		providers, _ := doc["provider"].(Fields)
		if entry, ok := providers[id]; ok {
			raw, _ := json.Marshal(Fields{id: entry})
			_ = json.Unmarshal(raw, &f.Provider)
		}
	} else if envErr != nil {
		view.State = "invalid"
		view.Diagnostic = &Diagnostic{File: EnvFilename, Code: "invalid_env"}
	} else if mcp {
		view.MCP = mcpView(f.MCP, env)
	} else if roles {
		if f.MCP != nil {
			f.MCP = f.MCP.active()
		}
		values := configValues{dir: in.dir, env: env}
		if len(f.Roles) != 0 && slices.ContainsFunc(f.Roles, values.profileCredentials(f).contains) {
			return Inspection{State: "invalid", Diagnostic: &Diagnostic{File: in.Active, Code: "invalid_fields", Offset: fieldPosition(in.config, "roles")}}
		}
		view.Roles = append(taskRoles{}, f.Roles...)
		slices.Sort(view.Roles)
	}
	if view.State == "editable" {
		view.PermissionRules = f.parsedPermissions.Summary()
	}
	view.Main, view.Models = f.Model, f.Models
	p, ok := f.Provider[id]
	if !ok || id == "" {
		return view
	}
	provider := &ProviderView{DisplayName: p.displayName(id), Enabled: p.IsEnabled(), UsageAccess: p.IsUsageAccessEnabled(), ID: id, Driver: p.Driver, Executable: p.Executable, ACPProfile: p.ACPProfile, AuthMode: p.AuthMode, Env: p.Env, Type: p.Type, Protocol: p.Protocol}
	view.Provider = provider
	provider.SupportedEfforts = p.SupportedEfforts
	if p.Driver != "" {
		provider.ACPArgs = p.ACPArgs
		provider.ACPMode = p.ACPMode
		provider.PermissionMode = p.PermissionMode
		provider.ModelIDs = p.ModelIDs
		provider.ModelEfforts = p.ModelEfforts
		return view
	}
	opts := p.Options
	base, redacted := displayURL(opts.BaseURL)
	path, masked := displayURL(opts.CompletionPath)
	provider.Options = &OptionsView{BaseURL: base, CompletionPath: path, URLRedacted: redacted || masked,
		ResponseFormat: opts.ResponseFormat, AnthropicVersion: opts.AnthropicVersion,
		APIKey: credentialView(opts.APIKey, env), Headers: map[string]CredentialView{}}
	for name, ref := range opts.Headers {
		if headerName.MatchString(name) {
			provider.Options.Headers[name] = credentialView(ref, env)
		}
	}
	if view.State == "editable" && p.IsEnabled() {
		if in.missingReference(opts.APIKey, provider.Options.APIKey) {
			view.Failure = in.credentialProblem(id, "apiKey")
		} else {
			for name, v := range provider.Options.Headers {
				if in.missingReference(opts.Headers[name], v) {
					view.Failure = in.credentialProblem(id, "headers")
					break
				}
			}
		}
	}
	if m, ok := p.Models[key]; ok && key != "" {
		// A short key may have appeared since the original selection. Do not
		// project a shadowed declaration or rebase its draft onto another key.
		if preview != nil && modelCatalogKey(p.Models, id, preview.selected) != key {
			return view
		}
		view.Model = &m
	}
	return view
}

// CatalogData contains only identifiers, display names and static admission
// inputs. It can be derived without loading an Engine or opening secret files.
type CatalogData struct {
	Main            string
	Bindings        map[string]string
	Instances       []CatalogInstance
	Permissions     driver.Permission
	PermissionRules driver.PermissionRuleSummary
	Depth, Nodes    int
	LimitedSteps    bool
	Web             bool
}

type CatalogInstance struct {
	DisplayName                   string
	Enabled, UsageAccess          bool
	ID, Driver, Profile, Protocol string
	Models                        map[string]string
	Efforts                       map[string][]string
	Manual                        bool
}

func (in Inputs) Catalog() (CatalogData, error) {
	if in.Active == "" {
		return CatalogData{}, nil
	}
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return CatalogData{}, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	file, err := in.checkedFile(doc, nil)
	if err != nil {
		return CatalogData{}, err
	}
	return catalogData(file), nil
}

func (s *Snapshot) Catalog() CatalogData { return catalogData(s.file) }

// SupportedEfforts is the exact per-instance allowlist. Neither a preference
// nor a wire ID alias is evidence of alternatives for a model key.
func (s *Snapshot) SupportedEfforts(ref string) []string {
	id, key, ok := driver.SplitModelRef(ref)
	if !ok {
		return nil
	}
	return slices.Clone(s.file.Provider[id].SupportedEfforts[key])
}

// ModelUnavailable uses only errors already recorded at snapshot creation.
func (s *Snapshot) ModelUnavailable(ref string) bool {
	return s.resolutions[ref].err != nil
}

func catalogData(f File) CatalogData {
	var chat ChatConfig
	var mcp MCPConfig
	if f.Chat != nil {
		chat = *f.Chat
	}
	if f.MCP != nil {
		mcp = *f.MCP
	}
	depth, nodes := chat.TaskLimits()
	data := CatalogData{Main: f.Model, Bindings: f.Models, Permissions: EffectPermissions(chat, mcp),
		PermissionRules: f.parsedPermissions.Summary(),
		Depth:           depth, Nodes: nodes, LimitedSteps: chat.MaxIterations > 0, Web: chat.WebEnabled()}
	for id, p := range f.Provider {
		inst := CatalogInstance{DisplayName: p.displayName(id), Enabled: p.IsEnabled(), UsageAccess: p.IsUsageAccessEnabled(), ID: id, Driver: p.Driver, Profile: p.ACPProfile, Manual: len(p.Models) == 0, Models: map[string]string{}}
		inst.Efforts = make(map[string][]string, len(p.SupportedEfforts))
		for key, efforts := range p.SupportedEfforts {
			inst.Efforts[key] = slices.Clone(efforts)
		}
		if inst.Driver == "" {
			inst.Driver = driver.NativeID
			inst.Protocol, _ = resolveProtocol(p.Protocol, p.Type)
		}
		add := func(ref string) {
			if model, ok := strings.CutPrefix(ref, id+"/"); ok {
				inst.Models[model] = ""
			}
		}
		add(f.Model)
		for _, ref := range f.Models {
			add(ref)
		}
		for _, key := range p.ModelIDs {
			inst.Models[key] = ""
		}
		for k, m := range p.Models {
			inst.Models[k] = m.Name
		}
		data.Instances = append(data.Instances, inst)
	}
	return data
}
