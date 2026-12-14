package core

import (
	"regexp"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var sensitiveInputFormat = regexp.MustCompile(
	`(?i)\b(?:authorization|cookie|api-?key|x-auth|(?:x|auth|access|private|api)-token)["']?[ \t]*:[ \t]*["']?[^\s"']` +
		`|-----BEGIN (?:[a-z0-9-]+ )*PRIVATE KEY(?: BLOCK)?-----` +
		`|data:(?:image|audio|video)/[^,\s]+,`)

// shouldWithholdInput checks the complete input or title before any shortening.
// A superseded version may still be preparing a root or serving its children.
// Call without Core.mu or configMu: publication takes configMu before Core.mu.
func (c *Core) shouldWithholdInput(text string) bool {
	c.configMu.Lock()
	snapshots := make([]*providerconfig.Snapshot, 0, len(c.inUse)+1)
	for live := range c.inUse {
		snapshots = append(snapshots, live)
	}
	if c.snapshot != nil && c.inUse[c.snapshot].users == 0 {
		snapshots = append(snapshots, c.snapshot)
	}
	saved := c.savedCreds.ContainsCredential(text)
	c.configMu.Unlock()
	for _, snapshot := range snapshots {
		if snapshot.ContainsCredential(text) {
			return true
		}
	}
	return saved || sensitiveInputFormat.MatchString(text)
}
