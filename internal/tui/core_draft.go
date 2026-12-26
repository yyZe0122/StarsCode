package tui

import "regexp"

// Check the complete text, including pasted JSON, URLs and multiline secrets.
// The TUI must not read credentials or load a provider snapshot to do this.
var draftCredential = regexp.MustCompile(`(?i)(?:\b|_)(?:sk-|gh[pousr]_|github_pat_|glpat-|[sr]k_live_|ASIA[A-Z0-9]{16}|eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{8,})|(?:\b|_)(?:api[ _-]?key|(?:private|secret|access)[ _-]?key|aws_(?:secret_access_key|access_key_id|session_token)|(?:access|auth|api|refresh|private|id|x)[ _-]?token|x-auth|cookie|authorization|password|passwd|token|secret|client[ _-]?secret)["']?\s*(?::?=|:)\s*\S|(?:密码|密钥|令牌)\s*[:：=]\s*\S`)

func privateText(s string) bool {
	return modelSensitive(s) || draftCredential.MatchString(s)
}
