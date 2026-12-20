package providerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	CodexDriver       = "codex"
	ClaudeDriver      = "claude"
	ACPDriver         = "acp"
	AntigravityDriver = "antigravity"

	KimiCodeACPProfile     = "kimi-code"
	LocalCommandACPProfile = "local-command"
	acpDefaultModelID      = "@default"
)

var ConfigError = errors.New("config_error")

// OfficialInstance is a validated declaration from the host configuration.
type OfficialInstance struct {
	id, driver, executable, acpProfile, authMode string
	acpArgs                                      []string
	acpMode                                      string
	permissionMode                               string
	env                                          map[string]string
	modelEfforts                                 map[string]string
}

func (i OfficialInstance) ID() string         { return i.id }
func (i OfficialInstance) Driver() string     { return i.driver }
func (i OfficialInstance) Executable() string { return i.executable }
func (i OfficialInstance) ACPProfile() string { return i.acpProfile }
func (i OfficialInstance) ACPArgs() []string  { return slices.Clone(i.acpArgs) }
func (i OfficialInstance) ACPMode() string    { return i.acpMode }

// PermissionMode is the requested policy for this snapshot, independent of login identity.
func (i OfficialInstance) PermissionMode() string {
	if i.acpProfile == LocalCommandACPProfile {
		return ""
	}
	if i.permissionMode == "" {
		return "full"
	}
	return i.permissionMode
}

// ModelEffort looks up the raw model ID. An empty string leaves the official setting in effect.
func (i OfficialInstance) ModelEffort(model string) string { return i.modelEfforts[model] }

// AuthMode returns the effective mode, including product defaults.
func (i OfficialInstance) AuthMode() string {
	if i.authMode != "" {
		return i.authMode
	}
	if i.driver == AntigravityDriver {
		return "local"
	}
	return "isolated"
}

func (i OfficialInstance) Locale(key string) (string, bool) {
	value, ok := i.env[key]
	return value, ok
}

// OfficialInstance returns a copy of the requested declaration.
func (s *Snapshot) OfficialInstance(driverID, id string) (OfficialInstance, error) {
	configured, ok := s.file.Provider[id]
	if !ok || configured.Driver == "" || configured.Driver != driverID {
		return OfficialInstance{}, providerFieldError(id, "driver", "official instance is not configured for the requested driver")
	}
	if !configured.IsEnabled() {
		return OfficialInstance{}, ErrInstanceDisabled
	}
	return configured.officialInstance(id), nil
}

func (p Provider) officialInstance(id string) OfficialInstance {
	return OfficialInstance{
		id: id, driver: p.Driver, executable: p.Executable, acpProfile: p.ACPProfile, authMode: p.AuthMode,
		acpArgs: slices.Clone(p.ACPArgs), acpMode: p.ACPMode,
		permissionMode: p.PermissionMode, env: maps.Clone(p.Env), modelEfforts: maps.Clone(p.ModelEfforts),
	}
}

type configuredProviders map[string]Provider

func (p *configuredProviders) UnmarshalJSON(raw []byte) error {
	if *p != nil {
		return fmt.Errorf("%w: duplicate provider field", ConfigError)
	}
	fields, err := configObject(raw, "provider")
	if err != nil {
		return atField(err, "provider")
	}
	next := make(configuredProviders, len(fields))
	for id, entry := range fields {
		entryPath := fmt.Sprintf("provider[%q]", id)
		fields, err := configObject(entry, entryPath)
		if err != nil {
			return atField(err, "provider", id)
		}
		_, hasDriver := fields["driver"]
		_, hasExecutable := fields["executable"]
		_, hasEnv := fields["env"]
		_, hasACPProfile := fields["acp_profile"]
		_, hasAuthMode := fields["auth_mode"]
		_, hasPermissionMode := fields["permission_mode"]
		_, hasModelIDs := fields["model_ids"]
		_, hasModelEfforts := fields["model_efforts"]
		var provider, settings Provider
		for key, dst := range map[string]any{"display_name": &settings.DisplayName, "enabled": &settings.Enabled, "usage_access": &settings.UsageAccess} {
			if value, exists := fields[key]; exists && (bytes.Equal(value, []byte("null")) || json.Unmarshal(value, dst) != nil) {
				return providerFieldError(id, key, "invalid instance setting")
			}
		}
		if hasDriver || hasExecutable || hasEnv || hasACPProfile || hasAuthMode || hasPermissionMode || hasModelIDs || hasModelEfforts {
			provider, err = decodeOfficial(id, entryPath, fields)
			provider.DisplayName, provider.Enabled, provider.UsageAccess = settings.DisplayName, settings.Enabled, settings.UsageAccess
		} else {
			hasOptions := false
			for key, value := range fields {
				switch strings.ToLower(key) {
				case "options":
					if !bytes.HasPrefix(value, []byte("{")) {
						return providerFieldError(id, key, "must be an object")
					}
					hasOptions = true
				case "type", "protocol", "models":
				case "display_name", "enabled", "usage_access":
					if key != strings.ToLower(key) {
						return providerFieldError(id, key, "unsupported field")
					}
				case "supported_efforts":
					if key != "supported_efforts" {
						return providerFieldError(id, key, "unsupported field")
					}
				default:
					return providerFieldError(id, key, "unsupported field")
				}
			}
			if !hasOptions {
				return providerFieldError(id, "options", "required object is missing")
			}
			decoder := json.NewDecoder(bytes.NewReader(entry))
			decoder.DisallowUnknownFields()
			if err = decoder.Decode(&provider); err != nil {
				if problem, ok := err.(*json.UnmarshalTypeError); ok && problem.Field != "" {
					key, field, _ := strings.Cut(problem.Field, ".")
					if key == "options" && field != "" {
						return atField(fmt.Errorf("%w: %s.options.%s: invalid field type", ConfigError, entryPath, field), "provider", id, key, field)
					}
					return providerFieldError(id, key, "invalid field type")
				}
				return atField(fmt.Errorf("%w: %s: %w", ConfigError, entryPath, err), "provider", id)
			}
		}
		if err != nil {
			return err
		}
		if raw, exists := fields["supported_efforts"]; exists {
			var values Fields
			if json.Unmarshal(raw, &values) != nil || !provider.setSupportedEfforts(values, true) {
				return providerFieldError(id, "supported_efforts", "requires unique supported levels for exact configured OpenAI-compatible, Codex, Claude or local-command model keys")
			}
		}
		if hasModelEfforts && !provider.validModelEfforts(false) {
			return providerFieldError(id, "model_efforts", "requires supported levels for IDs in model_ids and, for local-command, a match in supported_efforts")
		}
		next[id] = provider
	}
	*p = next
	return nil
}

func officialDriver(id string) bool {
	return id == CodexDriver || id == ClaudeDriver || id == ACPDriver || id == AntigravityDriver
}

func validPermissionMode(mode string) bool {
	return mode == "full" || mode == "approval"
}

func decodeOfficial(id, path string, fields map[string]json.RawMessage) (Provider, error) {
	invalid := func(field, reason string) error { return providerFieldError(id, field, reason) }
	driverID, _ := configString(fields["driver"])
	var profile string
	if raw, present := fields["acp_profile"]; present {
		if driverID != ACPDriver {
			return Provider{}, invalid("acp_profile", "requires driver acp")
		}
		var ok bool
		profile, ok = configString(raw)
		if !ok || profile != KimiCodeACPProfile && profile != LocalCommandACPProfile {
			return Provider{}, invalid("acp_profile", "requires a supported ACP profile")
		}
	}
	if !driver.ValidMachineID(id) || reservedInstanceID(id) {
		return Provider{}, atField(fmt.Errorf("%w: %s: invalid official instance ID", ConfigError, path), "provider", id)
	}
	for key := range fields {
		switch key {
		case "display_name", "enabled", "usage_access", "driver", "executable", "env", "acp_profile", "auth_mode", "permission_mode", "model_ids", "model_efforts", "supported_efforts":
		case "acp_args", "acp_mode":
			if profile != LocalCommandACPProfile {
				return Provider{}, invalid(key, "requires the local-command ACP profile")
			}
		default:
			return Provider{}, invalid(key, "unsupported field for an official instance")
		}
	}
	if !officialDriver(driverID) {
		return Provider{}, invalid("driver", "required string must be codex, claude, acp or antigravity")
	}
	program, ok := configString(fields["executable"])
	if !ok || !validOfficialExecutable(driverID, program) {
		return Provider{}, invalid("executable", "requires an absolute path without '..' or the driver's supported bare name")
	}
	provider := Provider{Driver: driverID, Executable: program, ACPProfile: profile}
	if raw, present := fields["auth_mode"]; present {
		mode, _ := configString(raw)
		if mode != "local" && mode != "isolated" {
			return Provider{}, invalid("auth_mode", "requires local or isolated")
		}
		if driverID == AntigravityDriver && mode != "local" {
			return Provider{}, invalid("auth_mode", "antigravity requires local authentication")
		}
		provider.AuthMode = mode
	}
	if profile == LocalCommandACPProfile {
		if provider.AuthMode != "local" {
			return Provider{}, invalid("auth_mode", "local-command requires explicit local authentication")
		}
		if _, present := fields["permission_mode"]; present {
			return Provider{}, invalid("permission_mode", "local-command uses the program's own ACP mode")
		}
		if raw, present := fields["acp_args"]; present {
			var args any
			if json.Unmarshal(raw, &args) == nil {
				provider.ACPArgs = acpArgs(args)
			}
			if provider.ACPArgs == nil {
				return Provider{}, invalid("acp_args", "requires an array of literal strings without NUL")
			}
		}
		if raw, present := fields["acp_mode"]; present {
			provider.ACPMode, _ = configString(raw)
			if !validACPMode(provider.ACPMode) {
				return Provider{}, invalid("acp_mode", "requires a nonempty native mode ID without padding or control characters")
			}
		}
	}
	if raw, present := fields["permission_mode"]; present {
		mode, _ := configString(raw)
		if !validPermissionMode(mode) {
			return Provider{}, invalid("permission_mode", "requires full or approval")
		}
		provider.PermissionMode = mode
	}
	if raw, present := fields["model_ids"]; present {
		if json.Unmarshal(raw, &provider.ModelIDs) != nil || !validOfficialModelIDs(provider.ModelIDs) {
			return Provider{}, invalid("model_ids", "requires an array of at most 128 unique, nonempty model IDs without paths or references")
		}
	} else if profile == LocalCommandACPProfile {
		provider.ModelIDs = []string{acpDefaultModelID}
	}
	if raw, present := fields["model_efforts"]; present {
		var efforts Fields
		if json.Unmarshal(raw, &efforts) != nil {
			return Provider{}, invalid("model_efforts", "requires an object with unique model IDs")
		}
		provider.ModelEfforts = modelEfforts(efforts)
	}
	if raw, ok := fields["env"]; ok {
		locale, err := configObject(raw, path+".env")
		if err != nil {
			return Provider{}, atField(err, "provider", id, "env")
		}
		provider.Env = make(map[string]string, len(locale))
		for name, raw := range locale {
			value, ok := configString(raw)
			if (name != "LANG" && name != "LC_ALL") || !ok || strings.ContainsRune(value, 0) ||
				(value != "{env:"+name+"}" && (strings.Contains(value, "{env:") || strings.Contains(value, "{file:"))) {
				return Provider{}, atField(fmt.Errorf("%w: %s.env[%q]: requires a supported locale literal or same-name environment reference", ConfigError, path, name), "provider", id, "env", name)
			}
			provider.Env[name] = value
		}
	}
	return provider, nil
}

func acpArgs(value any) []string {
	args := stringList(value)
	for _, arg := range args {
		if !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return nil
		}
	}
	return args
}

func validACPMode(mode string) bool {
	return driver.SelectionValue(mode) && !strings.ContainsFunc(mode, unicode.IsControl)
}

// Keep each product's complete ID, including namespaces such as kimi-code/.
// These are local suggestions only. Driver selection still accepts manual IDs.
func validOfficialModelID(id string) bool {
	return driver.SelectionValue(id) && !strings.ContainsFunc(id, unicode.IsControl) &&
		!strings.ContainsAny(id, "\\{}") && !strings.Contains(id, ":/") &&
		!strings.HasPrefix(id, "/") && !strings.Contains("/"+id+"/", "/../")
}

func validOfficialModelIDs(ids []string) bool {
	if ids == nil || len(ids) > 128 {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validOfficialModelID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

const MaxOfficialEfforts = 32

var effortToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func OfficialEffortDriver(id string) bool { return id == CodexDriver || id == ClaudeDriver }

// ValidEffortToken checks syntax only. New official levels require a live
// report for the exact instance, installation and model at execution.
func ValidEffortToken(level string) bool { return effortToken.MatchString(level) }

// ValidACPThoughtLevel checks only the public option ID. A command must
// also offer the selected value for this model at runtime.
func ValidACPThoughtLevel(level string) bool { return ValidEffortToken(level) }

func (p Provider) supportsModelEfforts() bool {
	return OfficialEffortDriver(p.Driver) ||
		p.Driver == ACPDriver && p.ACPProfile == LocalCommandACPProfile
}

// A sparse edit can inherit the driver, list and reported levels. Recheck
// all three on the merged declaration.
func (p Provider) validModelEfforts(patch bool) bool {
	if p.ModelEfforts == nil || len(p.ModelEfforts) > 128 || !p.supportsModelEfforts() && !(patch && p.Driver == "") {
		return false
	}
	for id, effort := range p.ModelEfforts {
		if !validOfficialModelID(id) || (p.ModelIDs != nil || !patch) && !slices.Contains(p.ModelIDs, id) {
			return false
		}
		if !ValidEffortToken(effort) ||
			p.Driver == ACPDriver && (p.SupportedEfforts != nil || !patch) && !slices.Contains(p.SupportedEfforts[id], effort) {
			return false
		}
	}
	return true
}

// OfflineOfficialEffort preserves the previously supported offline range.
// Explicit ordinary turns still need a matching per-model declaration.
func OfflineOfficialEffort(driverID, effort string) bool {
	switch effort {
	case "low", "medium", "high", "xhigh", "max":
		return OfficialEffortDriver(driverID)
	case "none", "minimal", "ultra", "persistent":
		return driverID == CodexDriver
	}
	return false
}

func (p *Provider) setSupportedEfforts(fields Fields, checkKeys bool) bool {
	if p.Driver == "" {
		protocol, err := resolveProtocol(p.Protocol, p.Type)
		if err != nil || protocol != ProtocolOpenAIChat && protocol != ProtocolOpenAIResponses {
			return false
		}
	} else if !p.supportsModelEfforts() {
		return false
	}
	p.SupportedEfforts = make(map[string][]string, len(fields))
	for key, value := range fields {
		_, native := p.Models[key]
		if !validOfficialModelID(key) || checkKeys && !native && !slices.Contains(p.ModelIDs, key) {
			return false
		}
		items, ok := value.([]any)
		if !ok || OfficialEffortDriver(p.Driver) && len(items) > MaxOfficialEfforts {
			return false
		}
		p.SupportedEfforts[key] = make([]string, 0, len(items))
		seen := make(map[string]bool, len(items))
		for _, item := range items {
			level, _ := item.(string)
			if !driver.SelectionValue(level) || strings.ContainsAny(level, "\\{}") || strings.Contains(level, ":/") ||
				strings.ContainsFunc(level, unicode.IsControl) || seen[level] || p.Driver != "" && !ValidEffortToken(level) {
				return false
			}
			seen[level] = true
			p.SupportedEfforts[key] = append(p.SupportedEfforts[key], level)
		}
	}
	return true
}

func providerFieldError(id, field, reason string) error {
	display := field
	if !driver.ValidMachineID(field) {
		display = fmt.Sprintf("%q", field)
	}
	return atField(fmt.Errorf("%w: provider[%q].%s: %s", ConfigError, id, display, reason), "provider", id, field)
}

func configObject(raw json.RawMessage, path string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return nil, fmt.Errorf("%w: %s must be an object", ConfigError, path)
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: invalid field name", ConfigError, path)
		}
		name := key.(string)
		if _, exists := fields[name]; exists {
			return nil, fmt.Errorf("%w: %s: duplicate field %q", ConfigError, path, name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("%w: %s: invalid field %q", ConfigError, path, name)
		}
		fields[name] = value
	}
	return fields, nil
}

func configString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	err := json.Unmarshal(raw, &value)
	return value, err == nil
}

func validOfficialExecutable(driverID, path string) bool {
	if !filepath.IsAbs(path) {
		if driverID == AntigravityDriver {
			return path == "agy"
		}
		return driverID != ACPDriver && path == driverID
	}
	for _, component := range strings.Split(filepath.ToSlash(path), "/") {
		if component == ".." {
			return false
		}
	}
	return !strings.ContainsRune(path, 0)
}

func reservedInstanceID(id string) bool {
	switch id {
	case "con", "prn", "aux", "nul":
		return true
	}
	return len(id) == 4 && (strings.HasPrefix(id, "com") || strings.HasPrefix(id, "lpt")) && id[3] >= '1' && id[3] <= '9'
}
