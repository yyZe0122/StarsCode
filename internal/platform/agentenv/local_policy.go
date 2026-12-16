package agentenv

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var (
	errProviderConflict     = errors.New("provider conflicts with the selected local login")
	errIntegrationsConflict = errors.New("unsupported integration in the local login configuration")
)

// Only policy documents are parsed. Credential files and session directories
// are checked by metadata and left entirely to the verified official client.
func (p directoryPolicy) localSettings(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	if err := p.checkLocalEntry(path, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return readPolicyFile(policyFile{path: path, required: true})
}

func (p directoryPolicy) checkLocalPolicy(l *localLogin) error {
	if l.product == providerconfig.CodexDriver {
		if err := p.rejectEntries(l.root, ".env", "hooks.json"); err != nil {
			return fmt.Errorf("%w: %w", errIntegrationsConflict, err)
		}
		return p.checkLocalCodexPolicy(l)
	}
	if err := p.rejectEntries(l.root, ".env", "hooks.json", "mcp.json", "mcp_config.json"); err != nil {
		return fmt.Errorf("%w: %w", errIntegrationsConflict, err)
	}
	switch l.product {
	case providerconfig.ClaudeDriver:
		if l.home != "" {
			if err := p.checkLocalEntry(filepath.Join(l.home, ".claude.json"), false); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		// The driver excludes all user/project settings and uses strict MCP.
		return p.checkLocalJSON(l.root, "settings.json", "apiKeyHelper", "awsAuthRefresh", "awsCredentialExport", "gcpAuthRefresh",
			"hooks", "enabledPlugins", "extraKnownMarketplaces", "mcpServers", "env")
	case providerconfig.AntigravityDriver:
		return p.checkAntigravityPolicy(*l)
	}

	data, err := p.localSettings(l.root, "config.toml")
	if err != nil {
		return err
	}
	root, err := parsePolicy(data)
	if err != nil {
		return err
	}
	if err := p.rejectEntries(l.root, "SYSTEM.md", "AGENTS.md"); err != nil {
		return err
	}
	for _, name := range []string{"agents", "skills"} {
		if err := p.rejectPolicyFiles(filepath.Join(l.root, name), ""); err != nil {
			return err
		}
	}
	if err := p.rejectEntries(filepath.Join(l.root, "plugins"), "installed.json"); err != nil {
		return err
	}
	l.kimiRegion, err = root.checkKimi()
	return err
}

func (p directoryPolicy) checkLocalCodexPolicy(l *localLogin) error {
	data, err := p.localSettings(l.root, "config.toml")
	if err != nil {
		return err
	}
	root, err := parsePolicy(data)
	if err != nil {
		return err
	}
	if err := root.checkCodex(true); err != nil {
		return err
	}
	if err := p.rejectPolicyFiles(filepath.Join(l.root, "rules"), ".rules"); err != nil {
		return fmt.Errorf("%w: Codex execution rules: %w", errIntegrationsConflict, err)
	}
	path, err := codexSystemConfig()
	if err != nil || !filepath.IsAbs(path) {
		return errors.New("cannot determine the Codex system configuration")
	}
	system, err := p.systemCodexPolicy(path)
	if err != nil {
		return err
	}
	// Packaged defaults, system, user. Leave the setting untouched so
	// config/read can detect drift before a thread or catalog request.
	l.codexStore = cmp.Or(root.setting("cli_auth_credentials_store"), system.setting("cli_auth_credentials_store"), "file")
	l.codexProvider, err = localCodexProvider(system, root)
	if err != nil {
		return err
	}
	if l.discovery {
		l.codexDiscoveryArgs, err = codexDiscoveryOverrides(system, root)
	}
	return err
}

func (p directoryPolicy) systemCodexPolicy(path string) (*policyNode, error) {
	// The system layer has an exec-policy folder even without config.toml.
	// Machine directories need not be owned by the current user.
	dir := filepath.Dir(path)
	if err := p.checkDirectory(dir, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("cannot verify the Codex system configuration directory")
	}
	if err := p.rejectPolicyFiles(filepath.Join(dir, "rules"), ".rules"); err != nil {
		return nil, fmt.Errorf("%w: Codex system execution rules: %w", errIntegrationsConflict, err)
	}
	if err := p.rejectEntries(dir, "hooks.json"); err != nil {
		return nil, fmt.Errorf("%w: %w", errIntegrationsConflict, err)
	}
	data, err := readPolicyFile(policyFile{path: path})
	if err != nil {
		return nil, fmt.Errorf("Codex system configuration: %w", err)
	}
	root, err := parsePolicy(data)
	if err == nil {
		err = root.checkCodex(true)
	}
	if err != nil {
		return nil, fmt.Errorf("Codex system configuration: %w", err)
	}
	return root, nil
}

func (p directoryPolicy) localJSON(dir, file string) (providerconfig.Fields, error) {
	data, err := p.localSettings(dir, file)
	if err != nil || data == nil {
		return nil, err
	}
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(data) != nil {
		return nil, fmt.Errorf("cannot verify local %s", file)
	}
	return fields, nil
}

func (p directoryPolicy) checkLocalJSON(dir, file string, blocked ...string) error {
	fields, err := p.localJSON(dir, file)
	if err != nil {
		return err
	}
	return rejectSettings(fields, file, blocked...)
}

func rejectSettings(fields providerconfig.Fields, file string, blocked ...string) error {
	var conflict error
	for name, raw := range fields {
		if !slices.ContainsFunc(blocked, func(key string) bool { return strings.EqualFold(key, name) }) {
			continue
		}
		switch value := raw.(type) {
		case nil, bool, string:
			if value == nil || value == false || value == "" {
				continue
			}
		case providerconfig.Fields:
			if len(value) == 0 {
				continue
			}
		case []any:
			if len(value) == 0 {
				continue
			}
		}
		if strings.EqualFold(name, "modelProvider") || strings.EqualFold(name, "customModelsConfig") {
			return errProviderConflict
		}
		conflict = fmt.Errorf("%w: unsupported local %s setting %s", errIntegrationsConflict, file, name)
	}
	return conflict
}

func (p directoryPolicy) checkAntigravityPolicy(login localLogin) error {
	const cli = "antigravity-cli"
	for _, name := range []string{cli, "config", "antigravity"} {
		dir := filepath.Join(login.root, name)
		if err := p.checkLocalEntry(dir, true); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if name == cli && !login.discovery && !login.fullAccess {
				return errAntigravityMode
			}
			continue
		}
		file := "settings.json"
		if name == "config" {
			file = "config.json"
		}
		if login.keychainOnly() {
			// The user profile will not be loaded. Still reject alternate
			// identity sources instead of silently changing accounts.
			if err := p.rejectEntries(dir, ".env"); err != nil {
				return err
			}
			if err := p.checkLocalJSON(dir, file, "enableAdc", "modelProvider", "customModelsConfig", "env"); err != nil {
				return err
			}
			continue
		}
		if err := p.rejectEntries(dir, ".env", "hooks.json", "plugins.json"); err != nil {
			return fmt.Errorf("%w: %w", errIntegrationsConflict, err)
		}
		if name == "config" {
			if err := p.rejectPolicyFiles(filepath.Join(dir, "plugins"), ""); err != nil {
				return fmt.Errorf("%w: %w", errIntegrationsConflict, err)
			}
		}
		if err := p.checkLocalJSON(dir, "mcp_config.json", "mcpServers"); err != nil {
			return err
		}
		fields, err := p.localJSON(dir, file)
		if err != nil {
			return err
		}
		if name == cli && !login.discovery {
			if err := checkAntigravityMode(fields, login.fullAccess); err != nil {
				return err
			}
		}
		if err := rejectSettings(fields, file, "enableAdc", "modelProvider", "hooks", "mcpServers", "plugins", "env",
			"statusLine", "title", "sandboxProxy", "customModelsConfig"); err != nil {
			return err
		}
	}
	return nil
}

var errAntigravityMode = fmt.Errorf("%w: select default Agent Mode in Antigravity /config (agentMode must be an explicit empty string)", driver.OfficialPermissionUnavailable)

// https://antigravity.google/docs/cli/modes/ and /cli/headless/: since
// 1.5.7 an omitted agentMode can implicitly enable auto even with the
// default toolPermission. Explicit per-action allow/ask/deny rules still apply.
func checkAntigravityMode(fields providerconfig.Fields, full bool) error {
	for key := range fields {
		for _, name := range []string{"agentMode", "toolPermission", "artifactReviewPolicy", "allowNonWorkspaceAccess"} {
			if key != name && strings.EqualFold(key, name) {
				return errors.New("ambiguous Antigravity permission setting")
			}
		}
	}
	mode, present := fields["agentMode"]
	if full {
		// The run flag overrides ordinary defaults. Never override a plan.
		if present && mode != "" && mode != "auto" && mode != "accept-edits" {
			return driver.OfficialPermissionUnavailable
		}
	} else if mode != "" {
		return errAntigravityMode
	}
	if value, ok := fields["toolPermission"]; ok && value != "request-review" && !(full && value == "always-proceed") {
		return driver.OfficialPermissionUnavailable
	}
	if value, ok := fields["artifactReviewPolicy"]; ok && value != "asks-for-review" && value != "agent-decides" {
		return fmt.Errorf("%w: Antigravity must retain artifact review", driver.OfficialPermissionUnavailable)
	}
	if value, ok := fields["allowNonWorkspaceAccess"]; ok && value != false {
		return fmt.Errorf("%w: Antigravity must retain workspace boundaries", driver.OfficialPermissionUnavailable)
	}
	return nil
}

func (p directoryPolicy) checkProjectPolicy(workspace, product string) error {
	root, main, err := p.projectRoots(workspace)
	if err != nil {
		return err
	}
	check := func(dir string) error {
		if product == providerconfig.AntigravityDriver {
			return p.rejectEntries(dir, ".agents", ".agent", "_agents", "_agent", ".gemini", "AGENTS.md", "GEMINI.md", ".mcp.json", ".env")
		}
		return p.rejectEntries(filepath.Join(dir, ".codex"), "config.toml", "hooks.json", "rules", ".env")
	}
	for dir := workspace; ; dir = filepath.Dir(dir) {
		if err := check(dir); err != nil {
			return fmt.Errorf("project configuration: %w", err)
		}
		// Codex also loads hooks from the corresponding main checkout layer.
		if main != "" {
			rel, err := filepath.Rel(root, dir)
			if err != nil {
				return err
			}
			if err := check(filepath.Join(main, rel)); err != nil {
				return fmt.Errorf("main checkout configuration: %w", err)
			}
		}
		if dir == root {
			return nil
		}
	}
}

func (n *policyNode) setting(keys ...string) string {
	for _, key := range keys {
		if n.kind == policyValue {
			return ""
		}
		n = n.fields[key]
		if n == nil {
			return ""
		}
	}
	return n.text
}

func (root *policyNode) checkKimi() (string, error) {
	// The SDK converts snake_case into camelCase before applying settings.
	// Accept its persisted spelling only, so aliases cannot replace a check.
	for key := range root.fields {
		if key != strings.ToLower(key) {
			return "", errors.New("Kimi Code local settings require canonical snake_case keys")
		}
	}
	if err := root.reject("hooks", "permission", "plugins", "extra_skill_dirs", "extra_agent_dirs", "environments", "workspace"); err != nil {
		return "", err
	}
	for _, name := range []string{"yolo", "default_yolo"} {
		if flag := root.fields[name]; flag != nil && flag.text != "false" {
			return "", driver.OfficialPermissionUnavailable
		}
	}
	// A user default is only the initial ACP selection. Machine and project
	// policy exclusions still apply before the process starts.
	if mode := root.fields["default_permission_mode"]; mode != nil && mode.text != "manual" && mode.text != "auto" && mode.text != "yolo" {
		return "", driver.OfficialPermissionUnavailable
	}
	// Only the managed login and its two built-in service endpoints may use
	// the official credential reference. No key, environment or OAuth override.
	// Kimi Code 2.9.1 packages/oauth/src/{region,managed-kimi-code}.ts.
	// The global OAuth key uses the first 16 hex digits of SHA-256 of
	// JSON.stringify({oauthHost, baseUrl}) for the global region.
	base := strings.TrimRight(root.setting("providers", "managed:kimi-code", "base_url"), "/")
	var region, oauthKey, host string
	switch base {
	case "https://api.kimi.com/coding/v1":
		region, oauthKey = "mainland-cn", "oauth/kimi-code"
	case "https://api.kimi.ai/coding/v1":
		region, oauthKey, host = "global", "oauth/kimi-code-env-0e4f99c69cc27850", "https://auth.kimi.ai"
	default:
		return "", errors.New("cannot verify the Kimi Code login region from the managed provider")
	}
	for group, endpoints := range map[string]map[string]string{
		"providers": {"managed:kimi-code": base},
		"services":  {"moonshot_search": base + "/search", "moonshot_fetch": base + "/fetch"},
	} {
		table := root.fields[group]
		if table == nil {
			continue
		}
		if table.kind == policyValue || table.kind == policyTableArray {
			return "", errors.New("cannot verify Kimi Code provider settings")
		}
		for name, entry := range table.fields {
			endpoint, ok := endpoints[name]
			if !ok || entry.kind == policyTableArray || strings.TrimRight(entry.setting("base_url"), "/") != endpoint ||
				entry.setting("api_key") != "" || group == "providers" && entry.setting("type") != "kimi" {
				return "", errors.New("Kimi Code requires the official login provider")
			}
			for key := range entry.fields {
				switch key {
				case "type", "display_name", "base_url", "api_key", "oauth":
				default:
					return "", errors.New("unsupported Kimi Code credential setting")
				}
			}
			oauth := entry.fields["oauth"]
			if oauth == nil || oauth.kind == policyTableArray || oauth.setting("key") != oauthKey || oauth.setting("storage") != "file" {
				return "", errors.New("Kimi Code requires the official OAuth file reference")
			}
			// The default mainland host is omitted in the managed file.
			if oauth.fields["oauthHost"] != nil || oauth.setting("oauth_host") != host ||
				host == "" && oauth.fields["oauth_host"] != nil {
				return "", errors.New("unsupported Kimi Code OAuth host")
			}
		}
	}
	return region, nil
}
