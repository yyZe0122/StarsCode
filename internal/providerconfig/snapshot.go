package providerconfig

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Snapshot is immutable for the Engine lifetime, including resolved secret values.
type Snapshot struct {
	path           string
	file           File
	catalog        modelcatalog.Catalog
	providerErrors map[string]error
	resolutions    map[string]modelResolution
	credentials    credentialValues
	references     map[string]resolvedReference
	Chat           ChatConfig `json:"-"`
	MCP            MCPConfig  `json:"-"`
	Main           string
	Roles          map[string]string
	Models         []ModelRef
}

type modelResolution struct {
	model *Resolved
	err   error
}

// PrepareSnapshot creates missing templates and reuses the prepared config path and environment.
func PrepareSnapshot(dir string) (*Snapshot, error) {
	prepared, err := EnsureConfig(dir)
	if err != nil {
		return nil, err
	}
	return loadSnapshot(prepared.Path, prepared.env)
}

// LoadSnapshot loads existing configuration without creating files or directories.
func LoadSnapshot(dir string) (*Snapshot, error) {
	path, err := findConfigPath(dir)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, fmt.Errorf("provider config not found in %s (expected %s or %s)", dir, LocalFilename, Filename)
	}
	env, err := LoadEnvFromConfigDir(dir)
	if err != nil {
		return nil, err
	}
	return loadSnapshot(path, env)
}

func loadSnapshot(path string, env map[string]string) (*Snapshot, error) {
	file, source, err := decodeConfigFile(path)
	if err != nil {
		return nil, err
	}
	snapshot, err := source.buildSnapshot(path, file, env, false)
	return snapshot, source.locate(err)
}

func (source Inputs) buildSnapshot(path string, file File, env map[string]string, forSelection bool) (*Snapshot, error) {
	if err := validateModelRoles(file); err != nil {
		return nil, err
	}
	var err error
	snapshot := &Snapshot{path: path, file: file, providerErrors: make(map[string]error), Main: strings.TrimSpace(file.Model), Roles: make(map[string]string)}
	if snapshot.Main == "" {
		return nil, atField(errors.New("provider config model is required"), "model")
	}
	roleKeys := make(map[string]string, len(file.Models))
	for role, ref := range file.Models {
		if ref = strings.TrimSpace(ref); ref != "" {
			roleKeys[strings.TrimSpace(role)] = role
			snapshot.Roles[strings.TrimSpace(role)] = ref
		}
	}
	if ref := snapshot.Roles[RoleImage]; ref != "" && !file.validImageTarget(ref) {
		return nil, atField(errors.New("models.image requires a Native Responses model with imageOutput enabled"), "models", roleKeys[RoleImage])
	}
	base := filepath.Dir(path)
	snapshot.references = make(map[string]resolvedReference)
	values := configValues{dir: base, env: env, references: snapshot.references}
	if len(file.Roles) != 0 && slices.ContainsFunc(file.Roles, values.profileCredentials(file).contains) {
		return nil, atField(ErrInvalid, "roles")
	}
	// Redaction covers saved bindings even when an instance cannot run.
	snapshot.credentials = values.collectCredentials(file, false)
	for name, provider := range file.Provider {
		if provider.Driver != "" || !provider.IsEnabled() {
			continue
		}
		provider.Options.APIKey, err = values.resolve(provider.Options.APIKey)
		if err != nil {
			snapshot.providerErrors[name] = providerapi.WithFailure(err, source.credentialProblem(name, "apiKey"))
			if !isMissingCredential(err) {
				continue
			}
		}
		provider.Options.Headers, err = values.resolveMap(provider.Options.Headers)
		if err != nil && (snapshot.providerErrors[name] == nil || !isMissingCredential(err)) {
			snapshot.providerErrors[name] = providerapi.WithFailure(err, source.credentialProblem(name, "headers"))
		}
		if snapshot.providerErrors[name] != nil {
			continue
		}
		file.Provider[name] = provider
	}
	snapshot.Chat = defaultChatConfig()
	if file.Chat != nil {
		snapshot.Chat = *file.Chat
	}
	if err = snapshot.Chat.resolveWeb(values); err != nil {
		return nil, err
	}
	if err = snapshot.Chat.validateWithObserver(source.observeScan); err != nil {
		return nil, err
	}
	if file.MCP != nil {
		snapshot.MCP = *file.MCP
	}
	if err = snapshot.MCP.validate(); err != nil {
		return nil, err
	}
	if snapshot.MCP.IsEnabled() {
		for name, server := range snapshot.MCP.Servers {
			server.Env, err = values.resolveMap(server.Env)
			if err != nil {
				return nil, atField(fmt.Errorf("mcp %s env: %w", name, err), "mcp", "servers", name, "env")
			}
			server.Headers, err = values.resolveMap(server.Headers)
			if err != nil {
				return nil, atField(fmt.Errorf("mcp %s headers: %w", name, err), "mcp", "servers", name, "headers")
			}
			snapshot.MCP.Servers[name] = server
		}
	}
	snapshot.catalog = modelcatalog.LoadWithObserver(base, source.observeCatalog)
	snapshot.Models = collectModelRefs(file)
	snapshot.resolutions = make(map[string]modelResolution, len(snapshot.Models))
	for i, model := range snapshot.Models {
		if id, _, ok := strings.Cut(model.ID, "/"); ok && ValidModelRef(model.ID) && file.Provider[strings.TrimSpace(id)].Driver != "" {
			if !file.Provider[strings.TrimSpace(id)].IsEnabled() {
				snapshot.resolutions[model.ID] = modelResolution{err: ErrInstanceDisabled}
				snapshot.Models[i].Unavailable = ErrInstanceDisabled.Error()
			}
			continue
		}
		resolved, resolveErr := snapshot.resolve(model.ID)
		if _, ok := errors.AsType[fieldProblem](resolveErr); ok {
			resolveErr = source.locate(resolveErr)
		}
		snapshot.resolutions[model.ID] = modelResolution{model: resolved, err: resolveErr}
		if resolveErr != nil {
			snapshot.Models[i].Unavailable = resolveErr.Error()
		}
	}
	if err := snapshot.resolutions[snapshot.Main].err; err != nil && !(forSelection && (isMissingCredential(err) || errors.Is(err, ErrInstanceDisabled))) {
		return nil, fieldFallback(fmt.Errorf("main model: %w", err), "model")
	}
	for _, role := range []struct {
		name    string
		enabled bool
	}{
		{RoleSubagent, snapshot.Chat.TaskEnabled()},
		{RoleCompact, snapshot.Chat.CompactionEnabled()},
		{RoleImage, true},
		{RoleWeb, snapshot.Chat.TaskEnabled() && snapshot.Chat.WebEnabled()},
	} {
		if ref := snapshot.Roles[role.name]; role.enabled && ref != "" {
			if err := snapshot.resolutions[ref].err; err != nil {
				// Bound sessions use their own recipients. An unavailable
				// image slot cannot silently fall back to the chat model.
				if forSelection && errors.Is(err, ErrInstanceDisabled) {
					continue
				}
				if forSelection && (role.name == RoleCompact || role.name == RoleImage) && isMissingCredential(err) {
					continue
				}
				return nil, fieldFallback(fmt.Errorf("models.%s: %w", role.name, err), "models", roleKeys[role.name])
			}
			if role.name == RoleCompact && snapshot.resolutions[ref].model == nil {
				return nil, atField(errors.New("models.compact requires a Native model"), "models", roleKeys[RoleCompact])
			}
		}
	}
	return snapshot, nil
}

func (s *Snapshot) MainCredentialsMissing() bool {
	return isMissingCredential(s.resolutions[s.Main].err)
}

func (s *Snapshot) CompactCredentialsMissing() bool {
	return s.Chat.CompactionEnabled() && isMissingCredential(s.resolutions[s.Roles[RoleCompact]].err)
}

// ModelCatalogKey distinguishes a removed declaration from a model that
// was always passed through an empty catalog.
func (s *Snapshot) ModelCatalogKey(ref string) string {
	provider, model, _ := driver.SplitModelRef(ref)
	return modelCatalogKey(s.file.Provider[provider].Models, provider, model)
}

// NativeCandidate validates the route and model even when a key or a
// credential is missing. Only these two typed absences permit a local skip.
// Never use the returned metadata for execution. Resolve still owns secrets.
func (s *Snapshot) NativeCandidate(ref string) (Resolved, error) {
	id, key, ok := driver.SplitModelRef(ref)
	p, exists := s.file.Provider[id]
	if !ok || !exists || p.Driver != "" {
		return Resolved{}, driver.InvalidSelection
	}
	if !p.IsEnabled() {
		return Resolved{}, ErrInstanceDisabled
	}
	m, found := lookupModel(p.Models, id, key)
	p.Options.APIKey, p.Options.Headers = "", nil
	resolved, err := resolveProvider("", id, key, p, m, s.catalog)
	if err != nil {
		return Resolved{}, driver.ModelUnavailable
	}
	if err := s.providerErrors[id]; err != nil && !isMissingCredential(err) {
		return Resolved{}, driver.ModelUnavailable
	}
	if !found {
		return resolved, driver.UnknownModel
	}
	if isMissingCredential(s.providerErrors[id]) {
		return resolved, ErrCredentialMissing
	}
	return resolved, nil
}

var ErrCredentialMissing = errors.New("missing credential reference")

// TaskRoles are the configured additions to the built-in task roles.
func (s *Snapshot) TaskRoles() []string { return slices.Clone([]string(s.file.Roles)) }

func (s *Snapshot) HasRole(role string) bool {
	return driver.BuiltinRole(role) || slices.Contains(s.file.Roles, role)
}

func (s *Snapshot) TaskModel(parentModel, role string) string {
	if role == driver.RoleWeb && s.Roles[RoleWeb] != "" {
		return s.Roles[RoleWeb]
	}
	if subagent := s.Roles[RoleSubagent]; subagent != "" {
		return subagent
	}
	return parentModel
}

// ProviderInstance identifies a declared provider without its configuration.
type ProviderInstance struct {
	ID     string
	Driver string
}

// ProviderInstances returns the declared instances in ID order.
func (s *Snapshot) ProviderInstances() []ProviderInstance {
	instances := make([]ProviderInstance, 0, len(s.file.Provider))
	for id, provider := range s.file.Provider {
		if !provider.IsEnabled() {
			continue
		}
		driverID := provider.Driver
		if driverID == "" {
			driverID = driver.NativeID
		}
		instances = append(instances, ProviderInstance{ID: id, Driver: driverID})
	}
	slices.SortFunc(instances, func(a, b ProviderInstance) int { return strings.Compare(a.ID, b.ID) })
	return instances
}

// ModelDriver selects the backend declared for a full model reference.
func (s *Snapshot) ModelDriver(ref string) (string, error) {
	provider, _, ok := driver.SplitModelRef(ref)
	if !ok {
		return "", driver.InvalidSelection
	}
	configured, ok := s.file.Provider[provider]
	if !ok {
		return "", driver.UnknownProvider
	}
	if !configured.IsEnabled() {
		return "", ErrInstanceDisabled
	}
	if configured.Driver == "" {
		return driver.NativeID, nil
	}
	return configured.Driver, nil
}

func (s *Snapshot) Resolve(ref string) (*Resolved, error) {
	ref = strings.TrimSpace(ref)
	if result, ok := s.resolutions[ref]; ok {
		if result.model == nil {
			return nil, result.err
		}
		resolved := *result.model
		return &resolved, result.err
	}
	return s.resolve(ref)
}

func (s *Snapshot) resolve(ref string) (*Resolved, error) {
	provider, model, ok := strings.Cut(ref, "/")
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if !ok || provider == "" || model == "" {
		return nil, fmt.Errorf("%w: model must use provider/model format", driver.InvalidSelection)
	}
	configured, exists := s.file.Provider[provider]
	if !exists {
		return nil, fmt.Errorf("%w: selected provider %q is not configured", driver.UnknownProvider, provider)
	}
	if !configured.IsEnabled() {
		return nil, ErrInstanceDisabled
	}
	if configured.Driver != "" {
		return nil, providerFieldError(provider, "driver", "official instance cannot be selected by Native")
	}
	modelConfig, exists := lookupModel(configured.Models, provider, model)
	if !exists {
		return nil, fmt.Errorf("%w: %w", driver.UnknownModel, errModelNotInCatalog(provider, model, configured.Models))
	}
	// A missing credential must not mask invalid protocol or model settings.
	resolved, err := resolveProvider(s.path, provider, model, configured, modelConfig, s.catalog)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", driver.ModelUnavailable, err)
	}
	if err := s.providerErrors[provider]; err != nil {
		return nil, fmt.Errorf("%w: %w", driver.ModelUnavailable, err)
	}
	return &resolved, nil
}

// EffectPermissions narrows the available effects to the enabled features.
func EffectPermissions(chat ChatConfig, mcp MCPConfig) driver.Permission {
	permission := driver.AllEffects
	if !chat.TaskEnabled() {
		permission &^= driver.Task
	}
	if !mcp.IsEnabled() {
		permission &^= driver.MCP
	}
	return permission
}
