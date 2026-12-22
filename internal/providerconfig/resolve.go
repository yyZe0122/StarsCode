package providerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

var roleReference = regexp.MustCompile(`\{(?:env|file):[^}]+\}`)

// A task role can be shown in prompts and history. Never accept credential
// references or quote a rejected name in configuration diagnostics.
func ValidCustomRole(role string) bool {
	return driver.ValidRole(role) && !driver.BuiltinRole(role) && !roleReference.MatchString(role)
}

func (r *taskRoles) UnmarshalJSON(data []byte) error {
	var roles []string
	if !driver.ValidJSONUnicode(data) || json.Unmarshal(data, &roles) != nil || roles == nil {
		return atField(errors.New("roles must be an array of task role names"), "roles")
	}
	seen := make(map[string]bool, len(roles))
	for _, role := range roles {
		if !ValidCustomRole(role) {
			return atField(errors.New("roles: invalid or reserved task role"), "roles")
		}
		if seen[role] {
			return atField(errors.New("roles: duplicate task role"), "roles")
		}
		seen[role] = true
	}
	*r = roles
	return nil
}

// Role names and reference syntax remain strict even for disabled capabilities.
func validateModelRoles(config File) error {
	if len(config.Models) == 0 {
		return nil
	}
	for key, ref := range config.Models {
		role := strings.TrimSpace(key)
		if role == "" {
			return atField(errors.New("models map has empty role key"), "models", key)
		}
		if role == RoleMain {
			return atField(errors.New(`models.main is not allowed; use top-level "model"`), "models", key)
		}
		if _, ok := allowedModelRoles[role]; !ok {
			return atField(fmt.Errorf("models.%s is not a supported role (allowed: %s)", role, allowedModelRoleList()), "models", key)
		}
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if _, _, ok := driver.SplitModelRef(ref); !ok {
			return atField(fmt.Errorf("models.%s must use provider/model format", role), "models", key)
		}
	}
	return nil
}

// ValidModelRef reports whether ref has a nonempty provider and model separated by the first slash.
func ValidModelRef(ref string) bool {
	providerID, modelID, ok := strings.Cut(ref, "/")
	return ok && strings.TrimSpace(providerID) != "" && strings.TrimSpace(modelID) != ""
}

// lookupModel finds a model entry under provider.models (OpenCode-style).
// Selection modelID is everything after the first '/' in "provider/model…"; catalog
// keys match that segment exactly and may themselves contain '/'.
// Also accept a mistaken key "providerID/modelID" when selection modelID is bare.
// Unlisted Native selections use modelID directly. The bool is only for
// callers requiring a declared catalog key, e.g. image output capabilities.
func lookupModel(catalog map[string]Model, providerID, modelID string) (Model, bool) {
	if len(catalog) == 0 {
		return Model{}, true
	}
	key := modelCatalogKey(catalog, providerID, modelID)
	return catalog[key], key != ""
}

func modelCatalogKey(catalog map[string]Model, providerID, modelID string) string {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ""
	}
	if _, ok := catalog[modelID]; ok {
		return modelID
	}
	// Mistaken catalog key: "provider/model" while selection model segment is bare.
	providerID = strings.TrimSpace(providerID)
	if providerID != "" {
		key := providerID + "/" + modelID
		if _, ok := catalog[key]; ok {
			return key
		}
	}
	return ""
}

func decodeConfigFile(path string) (File, Inputs, error) {
	file, err := os.Open(path)
	if err != nil {
		return File{}, Inputs{}, fmt.Errorf("open provider config %s: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return File{}, Inputs{}, err
	}
	source := Inputs{Active: filepath.Base(path), dir: filepath.Dir(path), config: data}
	doc, pos, parseErr := decodeObject(data)
	config, err := decodeConfigFields(path, data, doc)
	if parseErr != nil {
		if err == nil {
			err = parseErr
		}
		return File{}, source, locatedProblem{err, source.parseProblem(parseErr, pos)}
	}
	return config, source, source.locate(err)
}

func decodeConfig(path string, data []byte) (File, error) {
	doc, _, err := decodeObject(data)
	if err != nil {
		return File{}, err
	}
	return decodeConfigFields(path, data, doc)
}

func decodeConfigFields(path string, data []byte, doc Fields) (File, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var config File
	if err := decoder.Decode(&config); err != nil {
		return File{}, fmt.Errorf("decode provider config %s: %w", path, err)
	}
	if err := requireEOF(decoder); err != nil {
		return File{}, fmt.Errorf("decode provider config %s: %w", path, err)
	}
	if err := exactConfigKeys(doc, reflect.TypeFor[File]()); err != nil {
		return File{}, fmt.Errorf("decode provider config %s: %w", path, err)
	}
	return config, nil
}

// Editing an existing redacted URL must allow unrelated fields to be
// repaired. Runtime and inspection require an address suitable for requests.
func validHTTPBase(base string, editing bool) bool {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if editing {
		return true
	}
	if u.User != nil || strings.ContainsAny(base, "?#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n != 0
	}
	return true
}

// resolveProvider consumes credentials already resolved by the config loader.
func resolveProvider(path, providerID, modelID string, provider Provider, modelConfig Model, catalog modelcatalog.Catalog) (Resolved, error) {
	protocol, err := resolveProtocol(provider.Protocol, provider.Type)
	if err != nil {
		return Resolved{}, atField(fmt.Errorf("provider %q: %w", providerID, err), "provider", providerID)
	}
	// OpenCode: selection = providerID + "/" + modelID; modelID may contain '/'.
	// Wire id = models.<key>.id if set, else modelID (never strip provider prefix).
	wireID := strings.TrimSpace(modelConfig.ID)
	if wireID == "" {
		wireID = modelID
	}
	baseURL := strings.TrimSpace(provider.Options.BaseURL)
	if baseURL == "" {
		return Resolved{}, atField(fmt.Errorf("provider %q baseURL is required", providerID), "provider", providerID, "options", "baseURL")
	}
	if path != "" && !validHTTPBase(baseURL, false) {
		return Resolved{}, atField(fmt.Errorf("provider %q requires a valid HTTP(S) baseURL", providerID), "provider", providerID, "options", "baseURL")
	}
	modelProblem := func(err error, field ...string) error {
		key := modelCatalogKey(provider.Models, providerID, modelID)
		return atField(err, append([]string{"provider", providerID, "models", key}, field...)...)
	}
	responseFormat := strings.TrimSpace(modelConfig.ResponseFormat)
	if responseFormat == "" {
		responseFormat = strings.TrimSpace(provider.Options.ResponseFormat)
	}
	if protocol != ProtocolOpenAIChat && responseFormat != "" {
		err := fmt.Errorf("provider %q responseFormat is only supported by openai-chat", providerID)
		if strings.TrimSpace(modelConfig.ResponseFormat) != "" {
			return Resolved{}, modelProblem(err, "responseFormat")
		}
		return Resolved{}, atField(err, "provider", providerID, "options", "responseFormat")
	}
	if modelConfig.Temperature != nil && (*modelConfig.Temperature < 0 || *modelConfig.Temperature > 2) {
		return Resolved{}, modelProblem(fmt.Errorf("model %q temperature must be between 0 and 2", modelID), "temperature")
	}
	limits, matched := catalog.MatchService(baseURL, wireID)
	budget, err := resolveModelBudget(modelConfig, modelID, limits, matched)
	if err != nil {
		return Resolved{}, modelProblem(err)
	}
	reasoningEffort := strings.TrimSpace(modelConfig.ReasoningEffort)
	if reasoningEffort != "" && protocol != ProtocolOpenAIChat && protocol != ProtocolOpenAIResponses {
		return Resolved{}, modelProblem(fmt.Errorf("model %q reasoningEffort is only supported by OpenAI-compatible protocols", modelID), "reasoningEffort")
	}
	if modelConfig.NativeCompaction && protocol != ProtocolOpenAIResponses {
		return Resolved{}, modelProblem(fmt.Errorf("model %q nativeCompaction requires openai-responses", modelID), "nativeCompaction")
	}
	return Resolved{
		Catalog:          catalog,
		Budget:           budget,
		NativeCompaction: modelConfig.NativeCompaction,
		ImageInput:       modelConfig.ImageInput,
		ImageOutput:      modelConfig.ImageOutput,
		VideoInput:       modelConfig.VideoInput,
		Source:           path, SelectionRef: providerID + "/" + modelID,
		ProviderID: providerID, Protocol: protocol, ModelID: wireID,
		BaseURL: baseURL, APIKey: provider.Options.APIKey,
		CompletionPath:  strings.TrimSpace(provider.Options.CompletionPath),
		ResponseFormat:  responseFormat,
		Temperature:     modelConfig.Temperature,
		MaxTokens:       budget.MaxTokens,
		ContextWindow:   budget.ContextWindow,
		ReasoningEffort: reasoningEffort,

		AnthropicVersion: strings.TrimSpace(provider.Options.AnthropicVersion),
		Headers:          provider.Options.Headers,
	}, nil
}

func resolveModelBudget(m Model, modelID string, limits modelcatalog.Limits, matched bool) (ModelBudget, error) {
	if m.MaxTokens < 0 {
		return ModelBudget{}, atField(fmt.Errorf("model %q maxTokens must not be negative", modelID), "maxTokens")
	}
	if m.ContextWindow < 0 {
		return ModelBudget{}, atField(fmt.Errorf("model %q contextWindow must not be negative", modelID), "contextWindow")
	}
	var alias ModelLimit
	if m.Limit != nil {
		alias = *m.Limit
	}
	if alias.Context < 0 {
		return ModelBudget{}, atField(fmt.Errorf("model %q limit.context must not be negative", modelID), "limit", "context")
	}
	if alias.Output < 0 {
		return ModelBudget{}, atField(fmt.Errorf("model %q limit.output must not be negative", modelID), "limit", "output")
	}

	choose := func(explicit, limit, catalog, fallback int64) (int64, string) {
		switch {
		case explicit > 0:
			return explicit, "explicit"
		case limit > 0:
			return limit, "limit"
		case matched && catalog > 0:
			return catalog, "catalog"
		default:
			return fallback, "fallback"
		}
	}
	b := ModelBudget{CatalogMatched: matched}
	b.ContextWindow, b.ContextSource = choose(m.ContextWindow, alias.Context, limits.Context, modelcatalog.DefaultContextWindow)
	b.MaxTokens, b.OutputSource = choose(m.MaxTokens, alias.Output, limits.Output, modelcatalog.DefaultMaxOutput)
	if b.OutputSource == "catalog" || b.OutputSource == "fallback" {
		if window := max(1, b.ContextWindow/4); b.MaxTokens > window {
			b.MaxTokens, b.ClippedBy = window, "window"
		}
	}
	if b.MaxTokens >= b.ContextWindow {
		err := fmt.Errorf("model %q maxTokens must be smaller than contextWindow", modelID)
		switch b.OutputSource {
		case "explicit":
			return ModelBudget{}, atField(err, "maxTokens")
		case "limit":
			return ModelBudget{}, atField(err, "limit", "output")
		}
		return ModelBudget{}, atField(err, "contextWindow")
	}
	return b, nil
}

func resolveProtocol(protocol, providerType string) (string, error) {
	protocol = strings.TrimSpace(protocol)
	providerType = strings.TrimSpace(providerType)
	if protocol == "" && providerType == "" {
		return ProtocolOpenAIChat, nil
	}
	resolvedProtocol, err := normalizeProtocol(protocol)
	if err != nil && protocol != "" {
		return "", atField(err, "protocol")
	}
	resolvedType, err := normalizeProtocol(providerType)
	if err != nil && providerType != "" {
		return "", atField(fmt.Errorf("unsupported type %q", providerType), "type")
	}
	if resolvedProtocol != "" && resolvedType != "" && resolvedProtocol != resolvedType {
		return "", atField(fmt.Errorf("protocol %q conflicts with type %q", protocol, providerType), "protocol")
	}
	if resolvedProtocol != "" {
		return resolvedProtocol, nil
	}
	return resolvedType, nil
}

func normalizeProtocol(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "", nil
	case ProtocolOpenAIChat, "openai-chat-completions", "chat-completions", "openai-compatible", "openai-compat", "ollama", "lmstudio", "llamacpp", "vllm", "litellm":
		return ProtocolOpenAIChat, nil
	case ProtocolOpenAIResponses, "openai", "responses":
		return ProtocolOpenAIResponses, nil
	case ProtocolAnthropicMessages, "anthropic", "anthropic-compatible", "claude":
		return ProtocolAnthropicMessages, nil
	case ProtocolGeminiGenerate, "gemini", "google", "google-generative-ai":
		return ProtocolGeminiGenerate, nil
	default:
		return "", fmt.Errorf("unsupported protocol %q", value)
	}
}

func requireEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("configuration contains multiple JSON values")
		}
		return err
	}
	return nil
}

type configValues struct {
	dir        string
	env        map[string]string
	references map[string]resolvedReference
}

type resolvedReference struct {
	value string
	err   error
}

// Only an absent reference can be deferred. Keep the safe diagnostic and
// underlying file error for strict configuration validation.
type missingCredential struct{ error }

func (e missingCredential) Unwrap() error { return e.error }

func isMissingCredential(err error) bool {
	_, ok := errors.AsType[missingCredential](err)
	return ok
}

func (c configValues) resolve(value string) (string, error) {
	value = strings.TrimSpace(value)
	if c.references == nil || !credentialReference(value) {
		return c.lookup(value)
	}
	ref, ok := c.references[value]
	if !ok {
		ref.value, ref.err = c.lookup(value)
		c.references[value] = ref
	}
	return ref.value, ref.err
}

func (c configValues) lookup(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if inner, ok := placeholder(value, "env"); ok {
		if value := strings.TrimSpace(os.Getenv(inner)); value != "" {
			return value, nil
		}
		if value := strings.TrimSpace(c.env[envKey(inner)]); value != "" {
			return value, nil
		}
		if !credentialKey.MatchString(inner) {
			return "", errors.New("referenced environment variable is unavailable")
		}
		return "", missingCredential{fmt.Errorf("environment variable %s is unavailable", inner)}
	}
	if inner, ok := placeholder(value, "file"); ok {
		path := inner
		if !filepath.IsAbs(path) {
			path = filepath.Join(c.dir, path)
		}
		content, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			// PathError carries the private reference into the snapshot.
			switch {
			case errors.Is(err, os.ErrNotExist):
				return "", missingCredential{fmt.Errorf("read referenced file: %w", os.ErrNotExist)}
			case errors.Is(err, os.ErrPermission):
				return "", fmt.Errorf("read referenced file: %w", os.ErrPermission)
			default:
				return "", errors.New("cannot read referenced file")
			}
		}
		resolved := strings.TrimSpace(string(content))
		if resolved == "" {
			return "", errors.New("referenced file is empty")
		}
		return resolved, nil
	}
	return value, nil
}

func (c configValues) resolveMap(values map[string]string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	resolved := make(map[string]string, len(values))
	var missing error
	for name, value := range values {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, errors.New("header name is required")
		}
		resolvedValue, err := c.resolve(value)
		if err != nil {
			err = fmt.Errorf("header %q: %w", name, err)
			if !isMissingCredential(err) {
				return nil, err
			}
			// A harder error takes precedence over a missing credential.
			missing = err
			continue
		}
		resolved[name] = resolvedValue
	}
	if missing != nil {
		return nil, missing
	}
	return resolved, nil
}

func placeholder(value, kind string) (string, bool) {
	prefix := "{" + kind + ":"
	if !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, "}") {
		return "", false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, prefix), "}"))
	return inner, inner != ""
}
