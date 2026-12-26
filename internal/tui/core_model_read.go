package tui

import "regexp"

// Cover credential syntax in pasted JSON, query strings and basic-auth
// URLs as well as the tokens redacted by the profile editor.
var modelCredential = regexp.MustCompile(`(?i)\bbasic\s+\S+|(?:\b|_)(?:api[_-]?key|authorization|(?:access[_-]?|refresh[_-]?|id[_-]?)?token|password|(?:client[_-]?)?secret)(?:\\?["'])?\s*[:=]\s*\S+|\b(?:sk-|ghp_)[\w-]{6,}|://[^/\s]+@`)

func modelSensitive(s string) bool {
	return starSensitive(s) || modelCredential.MatchString(s)
}

func modelSafeText(s string) string {
	if modelCredential.MatchString(s) {
		return "〔疑似凭据，已隐藏〕"
	}
	return starText(s)
}
