package codex

import (
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentrelease"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var (
	errConfigConflict     = providerapi.WithFailure(errors.New("Codex configuration conflicts with the requested policy"), providerapi.OfficialFailure(ID, "config_policy_conflict"))
	errConfigEvidence     = providerapi.WithFailure(errors.New("could not verify the Codex configuration"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	errConfigUnverified   = providerapi.WithFailure(errors.New("could not verify the effective Codex configuration"), providerapi.OfficialFailure(ID, "config_unverified"))
	optionalRouteFeatures = []string{"connectors", "memory_tool", "imagegenext", "collab", "config_tools"}
)

// These switches must be recognized by Codex, not just echoed from -c.
// plugin_hooks was removed. It may be absent, but never enabled.
func requiredFeatures(launch agentenv.Launch) map[string]bool {
	want := map[string]bool{"multi_agent_v2": false, mcpElicitation: !launch.CodexRoute, defaultUserInput: !launch.CodexRoute}
	if launch.LocalAuth || launch.CodexDiscovery || launch.CodexRoute {
		want["hooks"], want["plugins"], want["apps"], want["skip_host_skill_discovery"] = false, false, false, true
	}
	if launch.CodexRoute {
		for _, key := range routeDisabledFeatures() {
			want[key] = false
		}
	}
	return want
}

// Check the original keys before trusting a case-insensitive struct decode.
func checkConfigFields(config providerconfig.Fields, launch agentenv.Launch) error {
	agents, _ := config["agents"].(providerconfig.Fields)
	if hasConfigAlias(config, "features", "agents", "project_doc_max_bytes", "cli_auth_credentials_store", "mcp_oauth_credentials_store",
		"model_provider", "model_providers", "openai_base_url", "chatgpt_base_url", "check_for_update_on_startup") || hasConfigAlias(agents, "enabled") {
		return errConfigEvidence
	}
	if launch.CodexDiscovery || launch.CodexRoute {
		analytics, _ := config["analytics"].(providerconfig.Fields)
		if hasConfigAlias(config, "mcp_servers", "analytics", "notify", "sandbox_mode") || hasConfigAlias(analytics, "enabled") {
			return errConfigEvidence
		}
		servers, _ := config["mcp_servers"].(providerconfig.Fields)
		for _, raw := range servers {
			server, _ := raw.(providerconfig.Fields)
			if hasConfigAlias(server, "enabled") {
				return errConfigEvidence
			}
		}
		if hasConfigAlias(config, "hooks") {
			return errConfigHooks
		}
		if !launch.CodexRoute {
			if err := checkInactiveHooks(config["hooks"]); err != nil {
				return err
			}
		}
	}
	features, ok := config["features"].(providerconfig.Fields)
	if !ok {
		return errConfigEvidence
	}
	return checkConfiguredFeatures(features, launch, false)
}

func checkManagedFields(required providerconfig.Fields, launch agentenv.Launch) error {
	if hasConfigAlias(required, "allowLocal", "modelProvider", "allowedModelProviders", "modelProviders", "chatgptBaseUrl",
		"cliAuthCredentialsStore", "mcpOauthCredentialsStore", "allowedApprovalPolicies", "allowedApprovalsReviewers",
		"allowedSandboxModes", "featureRequirements", "checkForUpdateOnStartup") {
		return errConfigEvidence
	}
	if launch.CodexRoute && hasConfigAlias(required, "allowedWebSearchModes", "hooks", "sqliteHome", "logDir", "otel") {
		return errConfigEvidence
	}
	features, ok := required["featureRequirements"].(providerconfig.Fields)
	if !ok && required["featureRequirements"] != nil {
		return errConfigEvidence
	}
	return checkConfiguredFeatures(features, launch, true)
}

func checkConfiguredFeatures(features providerconfig.Fields, launch agentenv.Launch, managed bool) error {
	want := requiredFeatures(launch)
	if _, protected := want["hooks"]; protected {
		for _, key := range []string{"plugin_hooks", "codex_hooks"} {
			if hasConfigAlias(features, key) {
				return errConfigHooks
			}
			if _, present := features[key]; present {
				want[key] = false
			}
		}
	}
	if launch.CodexRoute {
		for _, key := range optionalRouteFeatures {
			if hasConfigAlias(features, key) {
				return errConfigEvidence
			}
			if _, present := features[key]; present {
				want[key] = false
			}
		}
	}
	for key, expected := range want {
		raw, present := features[key]
		if managed && !present && !hasConfigAlias(features, key) {
			continue
		}
		// A CLI boolean overlay on a feature table can leave its other
		// fields in place. Only the disabled switch is valid for codex_hooks.
		hook := key == "hooks" || key == "plugin_hooks" || key == "codex_hooks"
		if table, ok := raw.(providerconfig.Fields); ok && !managed {
			switch {
			case key == "multi_agent_v2", key == "codex_hooks" && len(table) == 1,
				launch.CodexRoute && (slices.Contains(routeDisabledFeatures(), key) || slices.Contains(optionalRouteFeatures, key)):
				if hasConfigAlias(table, "enabled") {
					return errConfigEvidence
				}
				raw = table["enabled"]
			}
		}
		value, ok := raw.(bool)
		if !ok || hasConfigAlias(features, key) {
			if hook {
				return errConfigHooks
			}
			return errConfigEvidence
		}
		if value != expected {
			return errConfigConflict
		}
	}
	return nil
}

// Without a thread this reads the non-project feature set. After binding,
// repeat against the selected thread's session and project layers, before
// sending rules or a prompt. Omitting limit requests the complete catalog.
func (t *transport) checkFeatures(ctx context.Context, launch agentenv.Launch, thread string, observe func(rpcMessage) error) error {
	params := map[string]string{}
	if thread != "" {
		params["threadId"] = thread
	}
	raw, err := t.call(ctx, "experimentalFeature/list", params, observe, nil)
	if err != nil {
		return err
	}
	var page providerconfig.Fields
	if page.UnmarshalJSON(raw) != nil || hasConfigAlias(page, "data", "nextCursor") || page["nextCursor"] != nil {
		return errConfigUnverified
	}
	want := requiredFeatures(launch)
	// This flag was added in 0.176. A complete older catalog need not list
	// it. Refuse an enabled backport as well as missing evidence on newer CLIs.
	if launch.CodexRoute {
		older := agentrelease.UpdateAvailable(agentenv.InspectionVersion(launch.CodexVersion), "0.176.0")
		if older == nil || !*older {
			want["config_tools"] = false
		}
	}
	seen := make(map[string]bool)
	_, protectHooks := want["hooks"]
	rows, _ := page["data"].([]any)
	for _, item := range rows {
		row, _ := item.(providerconfig.Fields)
		name, _ := row["name"].(string)
		if name == "" || hasConfigAlias(row, "name") {
			return errConfigUnverified
		}
		expected, required := want[name]
		if !required && !(protectHooks && name == "plugin_hooks") && !(launch.CodexRoute && name == "config_tools") {
			continue
		}
		enabled, ok := row["enabled"].(bool)
		if !ok || seen[name] || hasConfigAlias(row, "enabled", "stage") || required && row["stage"] == "removed" {
			return errConfigUnverified
		}
		if enabled != expected {
			return errConfigConflict
		}
		seen[name] = true
	}
	for key := range want {
		if !seen[key] {
			return errConfigUnverified
		}
	}
	return nil
}
