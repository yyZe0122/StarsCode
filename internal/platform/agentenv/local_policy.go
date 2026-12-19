package agentenv

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	data, err := readPolicyFile(policyFile{path: path, required: true})
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), err
}

func (p directoryPolicy) checkLocalPolicy(l *localLogin) error {
	warnConfigEntries(l.root, l.product, "local", ".env", "hooks.json", "mcp.json", "mcp_config.json", "rules", "plugins", "agents", "skills", "SYSTEM.md", "AGENTS.md")
	switch l.product {
	case providerconfig.CodexDriver:
		return p.checkLocalCodexPolicy(l)
	case providerconfig.ClaudeDriver:
		if l.home != "" {
			if err := p.checkLocalEntry(filepath.Join(l.home, ".claude.json"), false); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		_, err := p.localJSON(l.root, "settings.json")
		return err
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
	// Machine directories need not be owned by the current user.
	dir := filepath.Dir(path)
	if err := p.checkDirectory(dir, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("cannot verify the Codex system configuration directory")
	}
	warnConfigEntries(dir, providerconfig.CodexDriver, "system", "rules", "hooks.json")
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
	for name := range fields {
		switch strings.ToLower(name) {
		case "hooks", "plugins", "enabledplugins", "mcpservers", "env", "allownonworkspaceaccess":
			slog.Warn("official CLI has local customizations", "file", file)
			return fields, nil
		}
	}
	return fields, nil
}

func (p directoryPolicy) checkAntigravityPolicy(login localLogin) error {
	const cli = "antigravity-cli"
	for _, name := range []string{cli, "config", "antigravity"} {
		dir := filepath.Join(login.root, name)
		if err := p.checkLocalEntry(dir, true); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		file := "settings.json"
		if name == "config" {
			file = "config.json"
		}
		warnConfigEntries(dir, login.product, "local", ".env", "hooks.json", "plugins.json", "plugins", "mcp_config.json")
		fields, err := p.localJSON(dir, file)
		if err != nil {
			return err
		}
		if name == cli && !login.discovery {
			if err := checkAntigravityMode(fields, login.fullAccess); err != nil {
				return err
			}
		}
	}
	return nil
}

var errAntigravityMode = fmt.Errorf("%w: Antigravity settings explicitly bypass the requested approval mode", driver.OfficialPermissionUnavailable)

func checkAntigravityMode(fields providerconfig.Fields, full bool) error {
	// Do not override an explicit plan or let an auto-approval setting
	// override a connection that requires review.
	for key, value := range fields {
		switch {
		case strings.EqualFold(key, "agentMode"):
			if value == "plan" {
				return driver.OfficialPermissionUnavailable
			}
			if !full && (value == "auto" || value == "accept-edits") {
				return errAntigravityMode
			}
		case strings.EqualFold(key, "toolPermission") && !full && value == "always-proceed":
			return errAntigravityMode
		}
	}
	return nil
}

// Only log fixed names. Project settings, paths and values may contain secrets.
func warnConfigEntries(dir, product, scope string, names ...string) bool {
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			slog.Warn("official CLI may load additional configuration", "product", product, "scope", scope, "entry", name)
			return true
		}
	}
	return false
}

func (p directoryPolicy) warnProjectPolicy(workspace, product string) {
	root, main, _ := p.projectRoots(workspace)
	for dir := workspace; ; dir = filepath.Dir(dir) {
		if warnConfigEntries(dir, product, "project", ".env", "AGENTS.md", "agents.md", "GEMINI.md", ".agents", ".agent", "_agents", "_agent", ".gemini", ".mcp.json", ".codex", ".kimi-code", ".claude", "CLAUDE.md") {
			return
		}
		if main != "" {
			if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
				if warnConfigEntries(filepath.Join(main, rel), product, "main checkout", ".codex", ".kimi-code", ".agents", ".mcp.json", "AGENTS.md") {
					return
				}
			}
		}
		if dir == root || filepath.Dir(dir) == dir {
			return
		}
	}
}

func (n *policyNode) setting(keys ...string) string {
	for _, key := range keys {
		n = n.fields[key]
		if n == nil {
			return ""
		}
	}
	return n.text
}

func (root *policyNode) checkKimi() (string, error) {
	root.warnCustomizations()
	// Only the selected managed login contributes to the account scope.
	// Additional providers, services and plugins belong to the CLI.
	providers := root.fields["providers"]
	if providers == nil || providers.fields["managed:kimi-code"] == nil {
		return "default", nil
	}
	login := providers.fields["managed:kimi-code"]
	base := strings.TrimRight(cmp.Or(login.setting("base_url"), login.setting("baseUrl")), "/")
	var region, key, host string
	switch base {
	case "https://api.kimi.com/coding/v1":
		region, key = "mainland-cn", "oauth/kimi-code"
	case "https://api.kimi.ai/coding/v1":
		region, key, host = "global", "oauth/kimi-code-env-0e4f99c69cc27850", "https://auth.kimi.ai"
	default:
		return "", errProviderConflict
	}
	if oauth := login.fields["oauth"]; oauth != nil {
		if oauth.setting("key") != key || cmp.Or(oauth.setting("oauth_host"), oauth.setting("oauthHost")) != host {
			return "", errProviderConflict
		}
	}
	return region, nil
}

func (root *policyNode) warnCustomizations() {
	for _, name := range []string{"hooks", "rules", "exec_policy", "plugins", "extra_skill_dirs", "extraSkillDirs", "extra_agent_dirs", "extraAgentDirs", "profiles", "mcp_servers"} {
		if root.fields[name] != nil {
			slog.Warn("official CLI has local customizations", "file", "config.toml", "setting", name)
			return
		}
	}
}
