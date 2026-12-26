package tui

import (
	"encoding/json"
	"strings"
)

func (l uiLanguage) connectPrivateNote() string {
	return l.text("疑似凭据，已拒绝。密钥只填在掩码框。", "Possible credential rejected. Enter secrets only in masked fields.")
}

func connectVariable(name string) bool {
	return connectEnvName.MatchString(name) && !privateText(name)
}

// Check both --token=value and --token followed by a separate literal.
// A flag such as --token-env does not itself supply a secret.
func connectPrivateArg(previous, value string) bool {
	return privateText(value) || strings.HasPrefix(previous, "-") && !strings.HasPrefix(value, "-") && privateText(previous+"="+value)
}

func connectPrivateArgs(args []string) bool {
	var previous string
	for _, value := range args {
		if connectPrivateArg(previous, value) {
			return true
		}
		previous = value
	}
	return false
}

func connectPrivateInput(field, text string) bool {
	switch field {
	case "password":
		return false
	case "newRef":
		// Authorization=TEAM_TOKEN is a binding, not an authorization value.
		name, variable, _ := strings.Cut(text, "=")
		return privateText(name) || privateText(variable)
	case "args", "serverArgs", "allowTools", "denyTools":
		if privateText(text) {
			return true
		}
		// Check decoded strings even while the array is incomplete. Close
		// a string in progress so escaped prefixes are caught before echo.
		d := json.NewDecoder(strings.NewReader(text + `"`))
		var previous string
		for {
			token, err := d.Token()
			if err != nil {
				return false
			}
			if value, ok := token.(string); ok {
				if connectPrivateArg(previous, value) {
					return true
				}
				if field == "args" || field == "serverArgs" {
					previous = value
				}
			}
		}
	}
	return privateText(text)
}
