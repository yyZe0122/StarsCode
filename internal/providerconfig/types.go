// Package providerconfig loads the selected model and provider from StarsCode JSON configuration.
package providerconfig

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

const (
	Filename       = "agent.json"
	LocalFilename  = "agent.local.json"
	AgentsFilename = "AGENTS.md"

	ProtocolOpenAIChat        = "openai-chat"
	ProtocolOpenAIResponses   = "openai-responses"
	ProtocolAnthropicMessages = "anthropic-messages"
	ProtocolGeminiGenerate    = "gemini-generate-content"
)

type File struct {
	Schema string `json:"$schema,omitempty"`
	Model  string `json:"model"`
	// Models maps optional model-use slots to provider/model references.
	// Allowed keys: subagent, compact, web, image. Unknown keys are rejected.
	Models   map[string]string   `json:"models,omitempty"`
	Roles    taskRoles           `json:"roles,omitempty"`
	Provider configuredProviders `json:"provider"`
	// Chat configures optional features of the local loop.
	Chat *ChatConfig `json:"chat,omitempty"`
	// MCP configures stdio and/or remote MCP servers (optional).
	MCP               *MCPConfig       `json:"mcp,omitempty"`
	Permissions       permissionConfig `json:"permissions,omitzero"`
	parsedPermissions *tools.ParsedPermissionRules
}

type permissionConfig tools.PermissionRules

// Never treat null lists, spelling variants or misspelled restrictions as empty.
func (p *permissionConfig) UnmarshalJSON(data []byte) error {
	var fields Fields
	if err := json.Unmarshal(data, &fields); err != nil {
		return atField(err, "permissions")
	}
	lists := map[string]*[]string{"deny": &p.Deny, "ask": &p.Ask, "allow": &p.Allow}
	for key, value := range fields {
		list := stringList(value)
		if lists[key] == nil || list == nil {
			return atField(ErrInvalid, "permissions", key)
		}
		*lists[key] = list
	}
	return nil
}

func (f *File) parsePermissions() error {
	rules, err := tools.ParsePermissionRules(tools.PermissionRules(f.Permissions))
	if err != nil {
		return atField(err, "permissions")
	}
	f.parsedPermissions = rules
	return nil
}

type taskRoles []string

// Model-use slot names for the optional models map.
const (
	RoleMain     = "main"
	RoleSubagent = "subagent"
	RoleCompact  = "compact"
	RoleImage    = "image"
	RoleWeb      = "web"
)

// allowedModelRoles are keys permitted under top-level "models" (excluding main).
var allowedModelRoles = map[string]struct{}{
	RoleSubagent: {},
	RoleCompact:  {},
	RoleImage:    {},
	RoleWeb:      {},
}

func allowedModelRoleList() string {
	names := make([]string, 0, len(allowedModelRoles))
	for role := range allowedModelRoles {
		names = append(names, role)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// MCPConfig is the optional MCP servers section of agent.json.
type MCPConfig struct {
	Enabled *bool                `json:"enabled,omitempty"`
	Servers map[string]MCPServer `json:"servers,omitempty"`
}

func (c MCPConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// MCP transport types. Empty + command → stdio; empty + url → remote.
const (
	MCPTypeStdio  = "stdio"
	MCPTypeHTTP   = "http"   // Streamable HTTP
	MCPTypeSSE    = "sse"    // legacy HTTP+SSE or Streamable with SSE bodies
	MCPTypeRemote = "remote" // auto: Streamable HTTP, fallback legacy SSE
)

// MCPServer is one MCP server: stdio process and/or remote URL.
type MCPServer struct {
	InitializationTimeoutMS int      `json:"initialization_timeout_ms,omitempty"`
	CredentialError         error    `json:"-"`
	Enabled                 *bool    `json:"enabled,omitempty"`
	AllowTools              []string `json:"allow_tools,omitempty"`
	DenyTools               []string `json:"deny_tools,omitempty"`
	// Type is stdio | http | sse | remote. Empty infers from command/url.
	Type string `json:"type,omitempty"`
	// Command/Args/Env are for stdio transport.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// URL/Headers are for remote transports. Header values may use {env:}/{file:}.
	// Never expose resolved headers in user-facing status.
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (s MCPServer) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// Validate even dormant rules. A null or misspelled allowlist must never
// silently become unrestricted when the server is enabled later.
func (c *MCPConfig) UnmarshalJSON(data []byte) error {
	var fields Fields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, value := range fields {
		switch key {
		case "enabled":
			if _, ok := value.(bool); !ok {
				return atField(ErrInvalid, "mcp", key)
			}
		case "servers":
			servers, ok := value.(Fields)
			if !ok {
				return atField(ErrInvalid, "mcp", key)
			}
			for id, entry := range servers {
				server, ok := entry.(Fields)
				if !ok || !ValidMCPServerName(id) {
					return atField(ErrInvalid, "mcp", key, id)
				}
				if err := validateMCPFields(server, false); err != nil {
					return atField(err, "mcp", key, id)
				}
			}
		default:
			return atField(ErrInvalid, "mcp", key)
		}
	}
	type config MCPConfig
	return json.Unmarshal(data, (*config)(c))
}

func (s MCPServer) AllowsTool(name string) bool {
	if !s.IsEnabled() {
		return false
	}
	matches := func(pattern string) bool {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	return !slices.ContainsFunc(s.DenyTools, matches) && (len(s.AllowTools) == 0 || slices.ContainsFunc(s.AllowTools, matches))
}

func (p Provider) IsEnabled() bool            { return p.Enabled == nil || *p.Enabled }
func (p Provider) IsUsageAccessEnabled() bool { return p.UsageAccess == nil || *p.UsageAccess }

func (p Provider) displayName(id string) string {
	if p.DisplayName == "" {
		return id
	}
	return p.DisplayName
}

type Provider struct {
	DisplayName      string              `json:"display_name,omitempty"`
	Enabled          *bool               `json:"enabled,omitempty"`
	UsageAccess      *bool               `json:"usage_access,omitempty"`
	Protocol         string              `json:"protocol,omitempty"`
	Type             string              `json:"type,omitempty"`
	Options          ProviderOptions     `json:"options,omitzero"`
	Models           map[string]Model    `json:"models,omitempty"`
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
}

type ProviderOptions struct {
	BaseURL          string            `json:"baseURL"`
	APIKey           string            `json:"apiKey,omitempty"`
	CompletionPath   string            `json:"completionPath,omitempty"`
	ResponseFormat   string            `json:"responseFormat,omitempty"`
	AnthropicVersion string            `json:"anthropicVersion,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
}

type Model struct {
	NativeCompaction bool   `json:"nativeCompaction,omitempty"`
	ImageInput       bool   `json:"imageInput,omitempty"`
	ImageOutput      bool   `json:"imageOutput,omitempty"`
	VideoInput       bool   `json:"videoInput,omitempty"`
	Name             string `json:"name,omitempty"`
	// ID is the wire/API model id sent to the provider (OpenCode model.id).
	// When empty, the catalog key / selection model segment is used as the wire id.
	ID             string   `json:"id,omitempty"`
	ResponseFormat string   `json:"responseFormat,omitempty"`
	Temperature    *float64 `json:"temperature,omitempty"`
	MaxTokens      int64    `json:"maxTokens,omitempty"`
	// ContextWindow is the model context length in tokens (not maxTokens output cap).
	// Omit or 0 to fill from models.dev or the conservative 32K fallback.
	ContextWindow int64 `json:"contextWindow,omitempty"`
	// Limit is the OpenCode-style alias for context/output; explicit fields win when set.
	Limit           *ModelLimit `json:"limit,omitempty"`
	ReasoningEffort string      `json:"reasoningEffort,omitempty"`
}

// ModelLimit is OpenCode provider.models.*.limit.
type ModelLimit struct {
	Context int64 `json:"context,omitempty"`
	Output  int64 `json:"output,omitempty"`
}

// ModelBudget describes the ordinary Native request, before any auxiliary
// request chooses its own smaller allowance. It contains no model or account IDs.
type ModelBudget struct {
	ContextWindow  int64
	MaxTokens      int64
	ContextSource  string
	OutputSource   string
	CatalogMatched bool
	ClippedBy      string
}

type Resolved struct {
	Catalog          modelcatalog.Catalog `json:"-"`
	Budget           ModelBudget          `json:"-"`
	NativeCompaction bool
	ImageInput       bool
	ImageOutput      bool
	VideoInput       bool
	Source           string
	// SelectionRef is the full selection string providerID/modelID (modelID may contain '/').
	SelectionRef string
	ProviderID   string
	Protocol     string
	// ModelID is the wire/API model id (OpenCode api.id): models.<key>.id or the model segment.
	ModelID          string
	BaseURL          string
	APIKey           string
	CompletionPath   string
	ResponseFormat   string
	Temperature      *float64
	MaxTokens        int64
	ContextWindow    int64
	ReasoningEffort  string
	AnthropicVersion string
	Headers          map[string]string
}

// ModelRef is a configured model identifier in provider/model form (no secrets).
type ModelRef struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Unavailable string `json:"unavailable,omitempty"`
}
