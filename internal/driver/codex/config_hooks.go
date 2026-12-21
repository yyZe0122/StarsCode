package codex

import (
	"errors"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errConfigHooks = providerapi.WithFailure(errors.New("could not verify the Codex hook configuration"), providerapi.OfficialFailure(ID, "protocol_invalid"))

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
