package codex

import (
	"errors"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var errConfigHooks = errors.New("Codex effective configuration conflicts with the local integration policy")

// The struct decoder accepts case-folded aliases and decodes null into a
// boolean as false. Check both paths against the original RPC fields.
func checkDiscoveryHooks(method string, result providerconfig.Fields) error {
	switch method {
	case "config/read":
		config, _ := result["config"].(providerconfig.Fields)
		if hasConfigAlias(result, "config") || hasConfigAlias(config, "features") {
			return errors.New("invalid Codex config/read response")
		}
		features, _ := config["features"].(providerconfig.Fields)
		if hasConfigAlias(config, "hooks") || !disabledHookFeatures(features, true) {
			return errConfigHooks
		}
		return checkInactiveHooks(config["hooks"])
	case "configRequirements/read":
		required, _ := result["requirements"].(providerconfig.Fields)
		features, _ := required["featureRequirements"].(providerconfig.Fields)
		if hasConfigAlias(result, "requirements") || hasConfigAlias(required, "featureRequirements") ||
			!disabledHookFeatures(features, false) {
			return errors.New("Codex managed requirements enable external integrations")
		}
	}
	return nil
}

func disabledHookFeatures(features providerconfig.Fields, allowTable bool) bool {
	for _, name := range []string{"hooks", "plugin_hooks", "codex_hooks"} {
		if hasConfigAlias(features, name) {
			return false
		}
		value, present := features[name]
		if !present || value == false {
			continue
		}
		// Only the config/read alias may be a table. A disabled flag must
		// not mask a handler or another unrecognized setting in that table.
		table, _ := value.(providerconfig.Fields)
		if !allowTable || name != "codex_hooks" || len(table) != 1 || table["enabled"] != false {
			return false
		}
	}
	return true
}

func hasConfigAlias(fields providerconfig.Fields, names ...string) bool {
	for key := range fields {
		for _, name := range names {
			if key != name && strings.EqualFold(key, name) {
				return true
			}
		}
	}
	return false
}

var hookEventName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// Match whole configuration keys so events like PreCommand can be added.
var hookSettingName = regexp.MustCompile(`(?i)^(commands?|handlers?|matchers?|polic(y|ies)|` +
	`enabled|disabled|switch(es)?|features?|hooks?|codexhooks|pluginhooks|` +
	`(windows)?managed(hooks?)?(dirs?|director(y|ies))?)$`)

func checkInactiveHooks(value any) error {
	if value == nil {
		return nil
	}
	hooks, ok := value.(providerconfig.Fields)
	if !ok || hasConfigAlias(hooks, "state",
		"PreModelRequest", "PostModelRequest", "PreToolUse", "PermissionRequest", "PostToolUse",
		"PreCompact", "PostCompact", "SessionStart", "SessionEnd", "UserPromptSubmit",
		"SubagentStart", "SubagentStop", "Stop", "Interrupt") {
		return errConfigHooks
	}
	seen := make(map[string]bool, len(hooks))
	for key, value := range hooks {
		if key == "state" {
			if !inactiveHookState(value) {
				return errConfigHooks
			}
			continue
		}
		handlers, ok := value.([]any)
		if !ok || len(handlers) != 0 || !hookEventName.MatchString(key) || hookSettingName.MatchString(key) {
			return errConfigHooks
		}
		folded := strings.ToLower(key)
		if seen[folded] {
			return errConfigHooks
		}
		seen[folded] = true
	}
	return nil
}

func inactiveHookState(value any) bool {
	states, ok := value.(providerconfig.Fields)
	if !ok {
		return false
	}
	for _, raw := range states {
		state, ok := raw.(providerconfig.Fields)
		if !ok {
			return false
		}
		for key, field := range state {
			switch key {
			case "enabled":
				if field != false {
					return false
				}
			case "trusted_hash", "trusted_content_hash":
				if _, ok := field.(string); !ok {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}
