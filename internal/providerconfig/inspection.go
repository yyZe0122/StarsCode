package providerconfig

import (
	"bytes"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var ErrCredentialUnavailable = errors.New("credential_unavailable")

// ModelListPreset returns only the fixed target. Discovery before saving never
// reads configuration, resolves a reference or needs a model selection.
func ModelListPreset(id string) (Resolved, bool) {
	switch id {
	case "openai-chat", "openai-responses":
		return Resolved{Protocol: id, BaseURL: "https://api.openai.com"}, true
	case "anthropic":
		return Resolved{Protocol: ProtocolAnthropicMessages, BaseURL: "https://api.anthropic.com"}, true
	case "gemini":
		return Resolved{Protocol: ProtocolGeminiGenerate, BaseURL: "https://generativelanguage.googleapis.com"}, true
	case "deepseek":
		return Resolved{Protocol: ProtocolOpenAIChat, BaseURL: "https://api.deepseek.com/v1"}, true
	}
	return Resolved{}, false
}

func ValidPresetAPIKey(key string) bool {
	return key != "" && utf8.ValidString(key) && strings.TrimSpace(key) == key && !credentialReference(key) &&
		strings.IndexFunc(key, unicode.IsControl) < 0 && !strings.ContainsAny(key, "\u2028\u2029")
}

// InspectionTarget holds exactly one saved instance on success. Keep both
// branches inside the host, out of receipts and logs.
type InspectionTarget struct {
	UsageAccess bool              `json:"-"`
	HTTP        *Resolved         `json:"-"`
	Official    *OfficialInstance `json:"-"`
}

// InspectionTarget resolves only the selected instance from these revision
// inputs. NewModelList validates the final HTTP target and header policy.
func (in Inputs) InspectionTarget(id string) (InspectionTarget, error) {
	return in.inspectionTarget(id, true)
}

// OfficialInspectionTarget leaves Official nil for a different provider kind.
// Never resolve HTTP credentials on behalf of an official model query.
func (in Inputs) OfficialInspectionTarget(id string) (InspectionTarget, error) {
	return in.inspectionTarget(id, false)
}

func (in Inputs) inspectionTarget(id string, resolveHTTP bool) (InspectionTarget, error) {
	if in.Active == "" {
		return InspectionTarget{}, driver.UnknownProvider
	}
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	file, err := decodeConfig(in.Active, in.config)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
	}
	p, ok := file.Provider[id]
	if !ok {
		return InspectionTarget{}, driver.UnknownProvider
	}
	if !p.IsEnabled() {
		return InspectionTarget{}, ErrInstanceDisabled
	}
	providers, _ := doc["provider"].(Fields)
	entry, ok := providers[id].(Fields)
	if !ok || !validID(id) {
		return InspectionTarget{}, in.invalid("provider", id)
	}
	if p.Driver != "" {
		instance := p.officialInstance(id)
		return InspectionTarget{Official: &instance, UsageAccess: p.IsUsageAccessEnabled()}, nil
	}
	if !resolveHTTP {
		return InspectionTarget{UsageAccess: p.IsUsageAccessEnabled()}, nil
	}

	protocol, err := resolveProtocol(p.Protocol, p.Type)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(atField(err, "provider", id)))
	}
	// validateHTTPShape expects canonical protocol names. Honor the loader's aliases
	// while retaining the exact field and header checks on the decoded object.
	if _, ok := entry["protocol"].(string); ok {
		entry["protocol"] = protocol
	}
	base := strings.TrimSpace(p.Options.BaseURL)
	if !validHTTPBase(base, false) {
		return InspectionTarget{}, in.invalid("provider", id, "options", "baseURL")
	}
	if err := validateHTTPShape(entry); err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(atField(err, "provider", id)))
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrInvalid, configProblem(EnvFilename, "invalid_env", 0))
	}
	values := configValues{dir: in.dir, env: env}
	key, err := values.resolve(p.Options.APIKey)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrCredentialUnavailable, in.credentialProblem(id, "apiKey"))
	}
	headers, err := values.resolveMap(p.Options.Headers)
	if err != nil {
		return InspectionTarget{}, providerapi.WithFailure(ErrCredentialUnavailable, in.credentialProblem(id, "headers"))
	}
	return InspectionTarget{UsageAccess: p.IsUsageAccessEnabled(), HTTP: &Resolved{
		Protocol: protocol, BaseURL: base, APIKey: key, Headers: headers,
		AnthropicVersion: strings.TrimSpace(p.Options.AnthropicVersion),
	}}, nil
}
