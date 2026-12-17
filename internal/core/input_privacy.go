package core

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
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

// Inspect unescaped display text before either the journal or a subscriber
// sees it. A snapshot is replaced as a unit, never partially redacted.
func (c *Core) withholdSnapshot(e driver.Event, inputs []providerapi.MediaRef) bool {
	if e.ContextUsage != nil {
		return false
	}
	var text strings.Builder
	switch {
	case e.Plan != nil:
		for _, entry := range e.Plan.Entries {
			text.WriteString(entry.Content)
			text.WriteByte(0)
		}
	case e.Commands != nil:
		for _, cmd := range e.Commands.Commands {
			text.WriteString(cmd.Name)
			text.WriteByte(0)
			text.WriteString(cmd.Description)
			text.WriteByte(0)
			text.WriteString(cmd.InputHint)
			text.WriteByte(0)
		}
	case e.Notification != nil:
		text.WriteString(e.Notification.Message)
	}
	for _, ref := range inputs {
		if strings.Contains(text.String(), ref.MediaID) || strings.Contains(text.String(), ref.SHA256) {
			return true
		}
	}
	if c.shouldWithholdInput(text.String()) {
		return true
	}
	// JSON escaping can expand a 64 KiB list beyond a 256 KiB tree line.
	// Leave space for the tree, run and child admission envelopes.
	raw, err := json.Marshal(e)
	return err != nil || len(raw) > 240<<10
}
