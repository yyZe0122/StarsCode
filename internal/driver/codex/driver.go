// Package codex binds a StarsCode turn to a managed official app-server thread.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/version"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	ID                 = providerconfig.CodexDriver
	LimitedSteps       = driver.SelectionError("step_limit_unsupported")
	startupWait        = 10 * time.Second
	approvalsReviewer  = "user"
	clientName         = "starscode"
	projectDocMaxBytes = 0
	credentialStore    = "file"
	chatGPTBaseURL     = "https://chatgpt.com/backend-api/"
	mcpElicitation     = "tool_call_mcp_elicitation"
	defaultUserInput   = "default_mode_request_user_input"
)

var officialThreadID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func ValidThreadID(id string) bool { return officialThreadID.MatchString(id) }

var ErrInterrupted = errors.New("Codex interrupted the turn")

type Binding struct {
	ModelID              string
	EffortPermit         *agentenv.EffortPermit
	RegistrationLanguage promptlang.Language
	PriorToolsSHA256     string
	PriorUsage           providerapi.Usage
	ResumeHandoff        *Progress
}

type Progress struct{ TurnID, ToolsSHA256 string }

type Driver struct {
	binding   Binding
	instance  providerconfig.OfficialInstance
	configDir string
	ephemeral bool
	policy    func(context.Context) error
	scope     string
}

func NewDriver(instance providerconfig.OfficialInstance, configDir string, ephemeral bool, policy func(context.Context) error, scope string, binding Binding) Driver {
	if binding.ResumeHandoff != nil {
		binding.ResumeHandoff = new(*binding.ResumeHandoff)
	}
	return Driver{binding: binding, instance: instance, configDir: configDir, ephemeral: ephemeral, policy: policy, scope: scope}
}

func (Driver) Describe() driver.Capabilities {
	return driver.Capabilities{
		Modes: []driver.Mode{driver.Agent}, Effects: driver.AllEffects, CanBeChild: true, HostTasks: true,
		NativeResume: true, NeedsApprovalBridge: true,
		Workflow: driver.WorkflowRequiresMutating, InheritedApproval: true, Registration: driver.RegisterTaskTools | driver.RegisterDrawing,
		TextContext: true, DeliveryReceipt: true, SupportsHandoff: true, ProgressProof: true, ContextRecall: true, ContextUsage: true, TaskNotebook: true,
		ImageInput: true, MaxImagesPerTurn: maxImagesPerTurn, MaxImageBytes: providerapi.MaxInputImageBytes,
	}
}

func CheckSelection(s driver.Selection) error {
	if err := s.CheckOfficialTier(); err != nil {
		return err
	}
	if s.PermissionRules.Restricted {
		return driver.OfficialPermissionUnavailable
	}
	if s.RequestedMode != driver.Agent {
		return driver.InvalidSelection
	}
	if s.Mode != driver.Agent || (s.Permission != driver.MutatingEffects && s.Permission != driver.AllEffects) {
		return driver.PermissionUnsupported
	}
	return nil
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.Selection.BackendRef != "" {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, "", spec)
}

func (d Driver) Resume(ctx context.Context, backendRef string, spec driver.TurnSpec) (driver.Handle, error) {
	if !ValidThreadID(backendRef) || backendRef != spec.Selection.BackendRef {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, backendRef, spec)
}

func (d Driver) bind(ctx context.Context, ref string, spec driver.TurnSpec) (_ driver.Handle, err error) {
	if err := CheckSelection(spec.Selection); err != nil {
		return nil, err
	}
	if err := spec.CheckHostTools(d.Describe()); err != nil {
		return nil, err
	}
	registration := spec.PromptLanguage
	if ref != "" {
		registration = d.binding.RegistrationLanguage
	}
	tools := dynamicToolsFor(spec.HostTools, spec.WorkflowStar, spec.RetainedWorkflowTools, registration)
	digest, err := d.binding.registrationDigest(ref, spec, tools)
	if err != nil {
		return nil, err
	}
	provider, model, ok := driver.SplitModelRef(spec.Selection.Model)
	if !ok || d.instance.Driver() != ID || provider != d.instance.ID() || provider != spec.Selection.Provider ||
		model != d.binding.ModelID || spec.Selection.Driver != ID {
		return nil, driver.BindingMismatch
	}
	effort := spec.EffectiveEffort(d.instance.ModelEffort(model))
	if !d.binding.EffortPermit.Matches(ID, model, effort) {
		return nil, driver.InvalidSelection
	}
	startup, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	if err := workError(startup); err != nil {
		return nil, err
	}
	launch, err := agentenv.PrepareContext(startup, d.instance, d.configDir, spec.Workspace, d.ephemeral)
	if err != nil {
		return nil, err
	}
	defer launch.Use.ReleaseOnError(&err)
	if !d.binding.EffortPermit.Allows(launch, ID, model, effort) {
		return nil, driver.InvalidSelection
	}
	if launch.OfficialScope != d.scope {
		return nil, driver.BindingMismatch
	}
	launch.EffortPermit = d.binding.EffortPermit
	launch.ApplyCodexPermission(spec)
	rpc, err := startAppServer(startup, launch, d.policy)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
			defer cancel()
			err = errors.Join(err, reclaimError(rpc.shutdown(cleanup)))
		}
	}()
	h := &Handle{use: launch.Use, rpc: rpc, ref: ref, workspace: launch.Dir, permission: spec.Selection.Permission, rules: spec.Rules,
		promptLanguage: spec.PromptLanguage, delegation: spec.InvocationPrompt(""), toolsSHA256: digest,
		resuming: ref != "", taskRegistered: spec.TaskRegistered, listModelsRegistered: spec.ListModelsRegistered,
		taskBatchRegistered: spec.TaskBatchRegistered, approveBatch: !launch.CodexFullAccess,
		generateImageRegistered: spec.GenerateImageRegistered, recallRegistered: spec.RecallRegistered,
		notebookRegistered: spec.NotebookRegistered, workflowStar: spec.WorkflowStar, retainedWorkflowTools: spec.RetainedWorkflowTools, effort: effort}
	if h.resuming {
		h.usageBase = tokenCounts{
			Total: d.binding.PriorUsage.TotalTokens, Input: d.binding.PriorUsage.PromptTokens(), Output: d.binding.PriorUsage.OutputTokens,
			Cached: d.binding.PriorUsage.CacheReadTokens, Write: d.binding.PriorUsage.CacheWriteTokens, Reasoning: d.binding.PriorUsage.ReasoningTokens,
		}
	}
	if d.binding.ResumeHandoff != nil {
		h.resumeTurn = d.binding.ResumeHandoff.TurnID
		// Apply the requested policy to notifications even before resume replies.
		rpc.policy = newThreadPolicy(ref, launch, model)
		if err := h.verifyTurns(startup, ""); err != nil {
			return nil, err
		}
	}
	if err := rpc.checkEffort(); err != nil {
		return nil, err
	}
	thread, err := rpc.bindThread(startup, ref, launch, model, tools, h.observeBeforeTurn, spec.PromptLanguage)
	if err != nil {
		return nil, err
	}
	if err := rpc.checkFeatures(startup, launch, thread, h.observeBeforeTurn); err != nil {
		return nil, err
	}
	if err := startup.Err(); err != nil {
		return nil, err
	}
	h.ref = thread
	return h, nil
}

func startAppServer(ctx context.Context, launch agentenv.Launch, policy func(context.Context) error) (*transport, error) {
	rpc, _, err := startAppServerWithCheck(ctx, launch, policy)
	return rpc, err
}

// Only model discovery publishes the failed check. Other callers keep the
// same startup error, including its identity and any structured failure.
func startAppServerWithCheck(ctx context.Context, launch agentenv.Launch, policy func(context.Context) error) (*transport, string, error) {
	if err := agentenv.ProbeCodex(ctx, launch); err != nil {
		return nil, "version_probe", err
	}
	if policy == nil {
		policy = launch.CheckCodexCredentialPolicy
	}
	if err := policy(ctx); err != nil {
		if errors.Is(err, driver.OfficialPermissionUnavailable) {
			return nil, "", providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
		}
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	args := launch.ArgsPrefix
	if launch.LocalAuth || launch.CodexRoute || launch.CodexDiscovery {
		// Keep a persisted remote-control preference from attaching other
		// clients to the host's dedicated stdio app-server.
		launch.Env = append(launch.Env, "CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1")
		args = append(args,
			"-c", "check_for_update_on_startup=false",
			"-c", "features.hooks=false", "-c", "features.plugin_hooks=false",
			"-c", "features.plugins=false", "-c", "features.apps=false",
			"-c", "features.skip_host_skill_discovery=true",
		)
	}
	args = append(args,
		"-c", `mcp_oauth_credentials_store="file"`,
		"-c", "project_doc_max_bytes=0",
		"-c", "agents.enabled=false",
		"-c", "features.multi_agent_v2=false",
		"-c", fmt.Sprintf("features.%s=%t", mcpElicitation, !launch.CodexRoute),
		"-c", fmt.Sprintf("features.%s=%t", defaultUserInput, !launch.CodexRoute),
	)
	if launch.CodexDiscovery || launch.CodexRoute {
		args = append(args, "-c", fmt.Sprintf("sandbox_mode=%q", launch.CodexSandboxMode()), "-c", "notify=[]", "-c", "analytics.enabled=false")
	} else if !launch.CodexFullAccess {
		args = append(args,
			"-c", "sandbox_workspace_write.network_access=false",
			"-c", "sandbox_workspace_write.writable_roots=[]",
			"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
			"-c", "sandbox_workspace_write.exclude_slash_tmp=true",
		)
	}
	// Use the verified CLI's normal parser in one process. Check both
	// merged settings and resolved features before using this process.
	args = append(args, "app-server", "--listen", "stdio://")
	if !launch.EffortPermit.Current(agentenv.Account{}) {
		return nil, "", driver.InvalidSelection
	}
	cmd := exec.Command(launch.Path, args...)
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	rpc, err := openTransport(cmd, launch)
	if err != nil {
		return nil, "", err
	}
	rpc.effortPermit = launch.EffortPermit
	if check, err := rpc.initialize(ctx, launch); err != nil {
		cleanup, cancel := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer cancel()
		return nil, check, errors.Join(err, reclaimError(rpc.shutdown(cleanup)))
	}
	return rpc, "", nil
}

type initResponse struct {
	UserAgent string `json:"userAgent"`
	CodexHome string `json:"codexHome"`
}

func userAgentVersion(agent string) string {
	// A product name may contain spaces. Never look for a version in the
	// platform description or after another slash.
	name, rest, _ := strings.Cut(agent, "/")
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsFunc(name, func(r rune) bool {
		return r == '(' || r == ')' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r != ' ' && unicode.IsSpace(r)
	}) {
		return ""
	}
	build, _, _ := strings.Cut(rest, " ")
	return build
}

func (t *transport) handshake(ctx context.Context, launch agentenv.Launch) (string, error) {
	capabilities := map[string]bool{"experimentalApi": true}
	if launch.LocalAuth || launch.CodexRoute || launch.CodexDiscovery {
		// Never let initialization trigger automatic gateway browser login.
		capabilities["explicitGatewayOauth"] = true
	}
	result, err := t.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": clientName, "title": "StarsCode", "version": version.Version},
		"capabilities": capabilities,
	}, nil, nil)
	if err != nil {
		// Only frame errors already carry protocol_invalid at this point.
		// Discovery classifies unstructured exchange failures after teardown.
		if f := providerapi.FailureOf(err); f != nil && f.Code == "protocol_invalid" {
			return "initialize_rpc", err
		}
		return "initialize_exchange", err
	}
	invalid := func(check string) (string, error) {
		// Retain the typed decoder's distinction between a decoding error
		// and a missing, null or invalid value (ConfigError).
		cause := providerconfig.ConfigError
		if json.Unmarshal(result, &initResponse{}) != nil {
			cause = errors.New("invalid Codex initialize response")
		}
		return check, providerapi.WithFailure(cause, providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(result) != nil || hasConfigAlias(fields, "userAgent", "codexHome") {
		return invalid("initialize_response")
	}
	var info initResponse
	info.UserAgent, _ = fields["userAgent"].(string)
	build := userAgentVersion(info.UserAgent)
	if build == "" {
		return invalid("initialize_user_agent")
	}
	if build != launch.CodexVersion || !agentenv.CompatibleVersion(ID, build) {
		return "", providerapi.WithFailure(providerconfig.ConfigError, providerapi.OfficialFailure(ID, "version_mismatch"))
	}
	info.CodexHome, _ = fields["codexHome"].(string)
	if !samePath(info.CodexHome, launch.AuthDir) {
		return invalid("initialize_codex_home")
	}
	if err := t.send(ctx, rpcRequest{Method: "initialized"}, false); err != nil {
		return "initialize_exchange", fmt.Errorf("Codex initialized: %w", err)
	}
	return "", nil
}

func (t *transport) initialize(ctx context.Context, launch agentenv.Launch) (string, error) {
	if check, err := t.handshake(ctx, launch); err != nil {
		return check, err
	}
	if err := t.checkConfig(ctx, launch); err != nil {
		if errors.Is(err, errConfigHooks) {
			return "config_hooks", err
		}
		return "config_read", err
	}
	if err := t.checkRequirements(ctx, launch); err != nil {
		return "config_requirements", err
	}
	if launch.LocalAuth || launch.CodexRoute || launch.CodexDiscovery {
		if err := t.checkProvider(ctx, launch.CodexProvider); err != nil {
			return "model_provider", err
		}
	}
	if err := t.checkFeatures(ctx, launch, "", nil); err != nil {
		return "", err
	}
	if launch.LocalAuth && launch.CodexSandboxMode() == "workspace-write" && runtime.GOOS == "windows" {
		data, err := t.call(ctx, "windowsSandbox/readiness", nil, nil, nil)
		if err != nil {
			return "", err
		}
		var readiness struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(data, &readiness) != nil || readiness.Status != "ready" {
			return "", providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
		}
	}
	return "", nil
}

type configResponse struct {
	Config struct {
		ModelProvider  *string                    `json:"model_provider"`
		ModelProviders map[string]json.RawMessage `json:"model_providers"`
		OpenAIBaseURL  *string                    `json:"openai_base_url"`
		ChatGPTBaseURL *string                    `json:"chatgpt_base_url"`
		AuthStore      string                     `json:"cli_auth_credentials_store"`
		MCPStore       string                     `json:"mcp_oauth_credentials_store"`
		MCPServers     map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"mcp_servers"`
		CheckForUpdate *bool  `json:"check_for_update_on_startup"`
		SandboxMode    string `json:"sandbox_mode"`
		Analytics      struct {
			Enabled *bool `json:"enabled"`
		} `json:"analytics"`
		Hooks     map[string]json.RawMessage `json:"hooks"`
		Notify    []string                   `json:"notify"`
		DocsBytes *int                       `json:"project_doc_max_bytes"`
		Agents    struct {
			Enabled *bool `json:"enabled"`
		} `json:"agents"`
	} `json:"config"`
}

func (t *transport) checkConfig(ctx context.Context, launch agentenv.Launch) error {
	result, err := t.call(ctx, "config/read", map[string]any{"cwd": launch.Dir, "includeLayers": launch.CodexRoute}, nil, nil)
	if err != nil {
		return err
	}
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(result) != nil || hasConfigAlias(fields, "config") {
		return errConfigEvidence
	}
	config, _ := fields["config"].(providerconfig.Fields)
	if err := checkConfigFields(config, launch); err != nil {
		return err
	}
	var response configResponse
	if json.Unmarshal(result, &response) != nil {
		return errConfigEvidence
	}
	cfg := response.Config
	if launch.LocalAuth || launch.CodexRoute || launch.CodexDiscovery {
		if !launch.CodexProvider.MatchesConfig(cfg.ModelProvider, cfg.OpenAIBaseURL, cfg.ModelProviders) ||
			cfg.ChatGPTBaseURL != nil && *cfg.ChatGPTBaseURL != chatGPTBaseURL {
			return errConfigConflict
		}
		if cfg.CheckForUpdate == nil {
			return errConfigEvidence
		}
		if *cfg.CheckForUpdate {
			return errConfigConflict
		}
		if launch.CodexDiscovery || launch.CodexRoute {
			if cfg.SandboxMode == "" || cfg.Analytics.Enabled == nil {
				return errConfigEvidence
			}
			if cfg.SandboxMode != launch.CodexSandboxMode() || len(cfg.Notify) > 0 || *cfg.Analytics.Enabled ||
				launch.CodexRoute && len(cfg.Hooks) > 0 {
				return errConfigConflict
			}
			for _, server := range cfg.MCPServers {
				if server.Enabled == nil {
					return errConfigEvidence
				}
				if *server.Enabled {
					return errConfigConflict
				}
			}
		}
	}
	if cfg.AuthStore == "" || cfg.MCPStore == "" || cfg.DocsBytes == nil || cfg.Agents.Enabled == nil {
		return errConfigEvidence
	}
	if cfg.AuthStore != launch.CodexAuthStore || cfg.MCPStore != credentialStore ||
		*cfg.DocsBytes != projectDocMaxBytes || *cfg.Agents.Enabled {
		return errConfigConflict
	}
	if launch.CodexRoute {
		return checkRouteConfig(fields, launch)
	}
	return nil
}

func (t *transport) checkProvider(ctx context.Context, provider agentenv.CodexProvider) error {
	data, err := t.call(ctx, "modelProvider/list", struct{}{}, nil, nil)
	if err != nil {
		return err
	}
	var result providerconfig.Fields
	if result.UnmarshalJSON(data) != nil || hasConfigAlias(result, "defaultProviderId", "data") {
		return errConfigEvidence
	}
	if id, ok := result["defaultProviderId"].(string); !ok || id == "" {
		return errConfigEvidence
	} else if id != provider.ID {
		return errConfigConflict
	}
	rows, _ := result["data"].([]any)
	found := false
	for _, row := range rows {
		entry, _ := row.(providerconfig.Fields)
		id, _ := entry["id"].(string)
		if !driver.SelectionValue(id) || hasConfigAlias(entry, "id") {
			return errConfigEvidence
		}
		// Only isolated routing requires every row's endpoint to be well typed.
		if id != provider.ID && !t.routing {
			continue
		}
		base, ok := entry["baseUrl"].(string)
		if hasConfigAlias(entry, "baseUrl") || !ok && entry["baseUrl"] != nil {
			return errConfigEvidence
		}
		if id != provider.ID {
			continue
		}
		if found {
			return errConfigEvidence
		}
		if base != provider.BaseURL {
			return errConfigConflict
		}
		found = true
	}
	if !found {
		return errConfigEvidence
	}
	return nil
}

func requiredFlag(got *bool, want bool) bool {
	return got != nil && *got == want
}

type managedRequirements struct {
	AllowLocal        *bool                      `json:"allowLocal"`
	ModelProvider     *string                    `json:"modelProvider"`
	AllowedProviders  []string                   `json:"allowedModelProviders"`
	ModelProviders    map[string]json.RawMessage `json:"modelProviders"`
	ChatGPTBaseURL    *string                    `json:"chatgptBaseUrl"`
	AuthStore         *string                    `json:"cliAuthCredentialsStore"`
	MCPStore          *string                    `json:"mcpOauthCredentialsStore"`
	ApprovalPolicies  []json.RawMessage          `json:"allowedApprovalPolicies"`
	ApprovalsReviewer []string                   `json:"allowedApprovalsReviewers"`
	Sandboxes         []string                   `json:"allowedSandboxModes"`
	CheckForUpdate    *bool                      `json:"checkForUpdateOnStartup"`
}

func (t *transport) checkRequirements(ctx context.Context, launch agentenv.Launch) error {
	const method = "configRequirements/read"
	data, err := t.call(ctx, method, nil, nil, nil)
	if err != nil {
		return err
	}
	var response struct {
		Requirements json.RawMessage `json:"requirements"`
	}
	var required managedRequirements
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(data) != nil || hasConfigAlias(fields, "requirements") ||
		json.Unmarshal(data, &response) != nil || json.Unmarshal(response.Requirements, &required) != nil {
		return errConfigEvidence
	}
	approvalAllowed, err := allowsApproval(required.ApprovalPolicies, launch.CodexApprovalPolicy())
	if err != nil {
		return fmt.Errorf("invalid Codex %s response: %w", method, err)
	}
	if !approvalAllowed || !allowed(required.ApprovalsReviewer, approvalsReviewer) ||
		!allowed(required.Sandboxes, launch.CodexSandboxMode()) {
		return providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
	}
	requirements, _ := fields["requirements"].(providerconfig.Fields)
	if err := checkManagedFields(requirements, launch); err != nil {
		return err
	}
	if launch.LocalAuth || launch.CodexRoute || launch.CodexDiscovery {
		provider := launch.CodexProvider.ID
		if required.AllowLocal != nil && !*required.AllowLocal ||
			required.ModelProvider != nil && *required.ModelProvider != provider ||
			!allowed(required.AllowedProviders, provider) || required.ModelProviders[provider] != nil ||
			required.ChatGPTBaseURL != nil && *required.ChatGPTBaseURL != chatGPTBaseURL ||
			required.CheckForUpdate != nil && *required.CheckForUpdate {
			return errConfigConflict
		}
	}
	if (required.AuthStore != nil && *required.AuthStore != launch.CodexAuthStore) ||
		(required.MCPStore != nil && *required.MCPStore != credentialStore) {
		return errConfigConflict
	}
	if launch.CodexRoute {
		return checkRouteRequirements(response.Requirements)
	}
	return nil
}

func allowsUntrusted(policies []json.RawMessage) (bool, error) {
	return allowsApproval(policies, "untrusted")
}

func allowsApproval(policies []json.RawMessage, want string) (bool, error) {
	allowed := len(policies) == 0
	for _, policy := range policies {
		var name string
		if err := json.Unmarshal(policy, &name); err == nil {
			switch name {
			case "untrusted", "on-request", "never":
				allowed = allowed || name == want
			default:
				return false, errors.New("unknown Codex approval policy")
			}
			continue
		}
		var object map[string]map[string]*bool
		if json.Unmarshal(policy, &object) != nil || len(object) != 1 {
			return false, errors.New("invalid Codex granular approval policy")
		}
		fields := object["granular"]
		if len(fields) != 5 || fields["sandbox_approval"] == nil || fields["rules"] == nil ||
			fields["skill_approval"] == nil || fields["request_permissions"] == nil || fields["mcp_elicitations"] == nil {
			return false, errors.New("invalid Codex granular approval policy")
		}
	}
	return allowed, nil
}

func allowed(values []string, want string) bool {
	return values == nil || slices.Contains(values, want)
}

type threadBinding struct {
	ModelProvider string `json:"modelProvider"`
	CLIVersion    string `json:"cliVersion"`
	ID            string `json:"id"`
	Cwd           string `json:"cwd"`
	Model         string `json:"model"`
	Parent        string `json:"parentThreadId"`
	Ephemeral     *bool  `json:"ephemeral"`
	Status        struct {
		Type string `json:"type"`
	} `json:"status"`
}

type bindingResponse struct {
	ModelProvider     string        `json:"modelProvider"`
	Thread            threadBinding `json:"thread"`
	Cwd               string        `json:"cwd"`
	WorkspaceRoots    []string      `json:"runtimeWorkspaceRoots"`
	Model             string        `json:"model"`
	ApprovalPolicy    any           `json:"approvalPolicy"` // a granular object never matches a requested string
	ApprovalsReviewer string        `json:"approvalsReviewer"`
	Sandbox           sandboxPolicy `json:"sandbox"`
}

type sandboxPolicy struct {
	Type                string   `json:"type"`
	WritableRoots       []string `json:"writableRoots"`
	NetworkAccess       *bool    `json:"networkAccess"`
	ExcludeTmpdirEnvVar *bool    `json:"excludeTmpdirEnvVar"`
	ExcludeSlashTmp     *bool    `json:"excludeSlashTmp"`
}

func (s sandboxPolicy) workspaceOnly(cwd string) bool {
	if s.Type != "workspaceWrite" || s.NetworkAccess == nil || *s.NetworkAccess ||
		!requiredFlag(s.ExcludeTmpdirEnvVar, true) || !requiredFlag(s.ExcludeSlashTmp, true) ||
		s.WritableRoots == nil || len(s.WritableRoots) > 1 {
		return false
	}
	// workspaceWrite grants the thread cwd implicitly. The wire list contains
	// explicit roots, so an empty list already denotes the verified workspace.
	if len(s.WritableRoots) == 0 {
		return true
	}
	root := s.WritableRoots[0]
	resolved, err := pathsecurity.ResolveExisting(root)
	return err == nil && samePath(root, cwd) && samePath(resolved, cwd)
}

func (t *transport) bindThread(ctx context.Context, ref string, launch agentenv.Launch, model string, tools []json.RawMessage, onNotification func(rpcMessage) error, lang promptlang.Language) (string, error) {
	cwd := launch.Dir
	method := "thread/start"
	// 0.177.4 can default to auto_review. Keep the typed RPC overrides on
	// start and resume. "untrusted" is invalid as a public TOML setting.
	params := map[string]any{
		"sandbox":        launch.CodexSandboxMode(),
		"approvalPolicy": launch.CodexApprovalPolicy(), "approvalsReviewer": approvalsReviewer,
	}
	if launch.LocalAuth || launch.CodexRoute {
		// A provider override alone can reset a resumed thread to its default model.
		params["modelProvider"] = launch.CodexProvider.ID
	}
	if launch.LocalAuth || ref == "" {
		params["model"] = model
	}
	if ref == "" {
		params["cwd"] = cwd
		if launch.CodexRoute {
			params["ephemeral"] = true
			params["environments"] = []any{}
			params["experimentalRawEvents"] = true
			params["baseInstructions"] = driver.ModelSelectionPrompt(lang)
		}
		if len(tools) != 0 {
			params["dynamicTools"] = tools
		}
	} else {
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = ref, true
	}
	// A handoff already checks settings while proving the previous turn.
	resumeHandoff := t.policy.id != ""
	if !resumeHandoff {
		t.policy = newThreadPolicy(ref, launch, model)
	}
	// A new thread's ID is only known after the reply. Recheck any earlier
	// settings against that ID before allowing the first turn.
	var earlySettings []json.RawMessage
	if ref == "" && !launch.CodexRoute {
		observe := onNotification
		size := 0
		onNotification = func(m rpcMessage) error {
			if m.Method == "thread/settings/updated" {
				size += m.size()
				if len(earlySettings) == maxQueuedMessages || size > maxQueuedBytes {
					return providerapi.WithFailure(errors.New("too many Codex settings before thread/start response"), providerapi.OfficialFailure(ID, "protocol_invalid"))
				}
				earlySettings = append(earlySettings, m.Params)
			} else if observe != nil {
				return observe(m)
			}
			return nil
		}
	}
	raw, err := t.call(ctx, method, params, onNotification, nil)
	if err != nil {
		return "", err
	}
	var reply bindingResponse
	if json.Unmarshal(raw, &reply) != nil {
		return "", providerapi.WithFailure(fmt.Errorf("invalid Codex %s response", method), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	thread := reply.Thread
	if thread.CLIVersion != launch.CodexVersion {
		return "", providerapi.WithFailure(providerconfig.ConfigError, providerapi.OfficialFailure(ID, "version_mismatch"))
	}
	policy := t.policy
	policy.id = thread.ID
	if (launch.LocalAuth || launch.CodexRoute) &&
		(reply.ModelProvider != launch.CodexProvider.ID || thread.ModelProvider != launch.CodexProvider.ID) ||
		!policy.acceptProvider(reply.ModelProvider) || !policy.acceptProvider(thread.ModelProvider) {
		return "", providerapi.WithFailure(fmt.Errorf("Codex %s returned an unexpected provider", method), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	for _, root := range reply.WorkspaceRoots {
		if !samePath(root, cwd) {
			return "", providerapi.WithFailure(fmt.Errorf("Codex %s returned an unexpected workspace root", method), providerapi.OfficialFailure(ID, "protocol_invalid"))
		}
	}
	if !ValidThreadID(thread.ID) || (ref != "" && thread.ID != ref) || thread.Parent != "" ||
		!requiredFlag(thread.Ephemeral, launch.CodexRoute) || !samePath(reply.Cwd, cwd) || !samePath(thread.Cwd, cwd) ||
		reply.Model != model || (thread.Model != "" && thread.Model != model) {
		return "", providerapi.WithFailure(fmt.Errorf("Codex %s returned an incompatible thread binding", method), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	if launch.CodexRoute && (!isolatedThread(raw) || thread.Model != model) {
		return "", errRoute
	}
	if !policy.matches(reply.ApprovalPolicy, reply.ApprovalsReviewer, reply.Sandbox) {
		return "", providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
	}
	if thread.Status.Type != "idle" {
		if resumeHandoff {
			return "", driver.HandoffResumeUnverified
		}
		return "", fmt.Errorf("Codex %s did not return an idle thread", method)
	}
	for _, settings := range earlySettings {
		if err := policy.checkUpdate(settings); err != nil {
			return "", err
		}
	}
	t.policy = policy
	return thread.ID, nil
}

type threadPolicy struct {
	id, cwd, approval string
	full, routing     bool
	model, provider   string
}

func newThreadPolicy(id string, launch agentenv.Launch, model string) threadPolicy {
	return threadPolicy{
		id: id, cwd: launch.Dir, approval: launch.CodexApprovalPolicy(), full: launch.CodexFullAccess,
		routing: launch.CodexRoute, model: model, provider: launch.CodexProvider.ID,
	}
}

// Isolated logins may omit the provider. Once reported it cannot change.
func (p *threadPolicy) acceptProvider(provider string) bool {
	if p.provider == "" {
		p.provider = provider
	}
	return provider == "" || provider == p.provider
}

func (p threadPolicy) matches(approval any, reviewer string, s sandboxPolicy) bool {
	if approval != p.approval || reviewer != approvalsReviewer {
		return false
	}
	if p.routing {
		return s.Type == "readOnly" && requiredFlag(s.NetworkAccess, false) && len(s.WritableRoots) == 0
	}
	if p.full {
		return s.Type == "dangerFullAccess" && s.WritableRoots == nil && s.NetworkAccess == nil &&
			s.ExcludeTmpdirEnvVar == nil && s.ExcludeSlashTmp == nil
	}
	return s.workspaceOnly(p.cwd)
}

// The settings notification uses sandboxPolicy instead of the thread
// binding's sandbox field. Check it before dispatching any further calls.
func (p *threadPolicy) checkUpdate(raw json.RawMessage) error {
	var update struct {
		ThreadID string `json:"threadId"`
		Settings struct {
			Cwd          string            `json:"cwd"`
			Model        string            `json:"model"`
			Provider     string            `json:"modelProvider"`
			Environments []json.RawMessage `json:"environments"`
			Approval     any               `json:"approvalPolicy"`
			Reviewer     string            `json:"approvalsReviewer"`
			Sandbox      sandboxPolicy     `json:"sandboxPolicy"`
		} `json:"threadSettings"`
	}
	if json.Unmarshal(raw, &update) != nil || update.ThreadID == "" {
		return providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
	}
	s := update.Settings
	if p.routing && (update.ThreadID != p.id || s.Model != p.model || s.Provider != p.provider ||
		s.Environments == nil || len(s.Environments) != 0) {
		return errRoute
	}
	if update.ThreadID == p.id && (!samePath(s.Cwd, p.cwd) || !p.matches(s.Approval, s.Reviewer, s.Sandbox)) {
		return providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
	}
	if update.ThreadID == p.id && (s.Model != "" && s.Model != p.model || !p.acceptProvider(s.Provider)) {
		return providerapi.WithFailure(driver.BindingMismatch, providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	return nil
}

func samePath(reported, expected string) bool {
	return filepath.IsAbs(reported) && pathsecurity.Contains(reported, expected) && pathsecurity.Contains(expected, reported)
}

type Handle struct {
	use                     agentenv.InstallationUse
	promptLanguage          promptlang.Language
	rpc                     *transport
	ref                     string
	workspace               string
	effort                  string
	permission              driver.Permission
	rules                   driver.RuleBundle
	delegation              string
	resuming                bool
	resumeTurn              string
	toolsSHA256             string
	taskRegistered          bool
	taskBatchRegistered     bool
	approveBatch            bool
	listModelsRegistered    bool
	generateImageRegistered bool
	recallRegistered        bool
	notebookRegistered      bool
	workflowStar            bool
	retainedWorkflowTools   bool
	usageBase               tokenCounts
	commitBaseline          func(string, providerapi.Usage) error
	ran                     atomic.Bool
	active                  atomic.Pointer[string]
	stop                    sync.Once
	reclaimed               atomic.Pointer[proctree.Termination]
}

func (h *Handle) Ref() string { return h.ref }

func (h *Handle) Close(cleanup context.Context) error {
	defer h.use.Release()
	h.stop.Do(func() {
		if turnID := h.active.Load(); turnID != nil {
			write, cancel := context.WithTimeout(cleanup, replyWait)
			defer cancel()
			_ = h.rpc.send(write, rpcRequest{
				ID: h.rpc.nextID.Add(1), Method: "turn/interrupt", Params: turnRef{h.ref, *turnID},
			}, true)
		}
	})
	result := h.rpc.shutdown(cleanup)
	h.reclaimed.Store(&result)
	return reclaimError(result)
}

// ReclaimScope is available after Close has returned.
func (h *Handle) ReclaimScope() string { return h.reclaimed.Load().Scope }

func reclaimError(result proctree.Termination) error {
	if result.Err == nil {
		return nil
	}
	return &proctree.CleanupError{Process: "Codex app-server", Result: result}
}
