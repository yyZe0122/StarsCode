package core

import "regexp"

var sensitiveInputFormat = regexp.MustCompile(
	`(?i)\b(?:authorization|cookie|api-?key|x-auth|(?:x|auth|access|private|api)-token)["']?[ \t]*:[ \t]*["']?[^\s"']` +
		`|-----BEGIN (?:[a-z0-9-]+ )*PRIVATE KEY(?: BLOCK)?-----` +
		`|data:(?:image|audio|video)/[^,\s]+,`)

// shouldWithholdInput checks the complete input or title before any shortening.
// Call without Core.mu or configMu: loadSnapshot takes configMu before Core.mu.
func (c *Core) shouldWithholdInput(text string) bool {
	c.configMu.Lock()
	snapshot := c.snapshot
	saved := c.savedCreds.ContainsCredential(text)
	c.configMu.Unlock()
	return saved || snapshot != nil && snapshot.ContainsCredential(text) || sensitiveInputFormat.MatchString(text)
}
