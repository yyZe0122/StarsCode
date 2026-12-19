package core

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// This pattern also guards role names and persisted candidate fields directly.
// Keep the stricter literal checks for newly supplied text out of event replay.
var sensitiveInputFormat = regexp.MustCompile(
	`(?i)\b(?:authorization|cookie)["']?[ \t]*:[ \t]*["']?[^\s"']` +
		`|\b(?:api-?key|x-auth|(?:x|auth|access|private|api)-token)["']?[ \t]*:[ \t]*["']?([^\s"']+)` +
		`|-----BEGIN (?:[a-z0-9-]+ )*PRIVATE KEY(?: BLOCK)?-----` +
		`|\b(sk-[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9_]{8,}|github_pat_[a-z0-9_]{8,})` +
		`|data:(?:image|audio|video)/[^,\s]+,`)

// Exempt only entire example values. A second header, a real token or a
// cookie suffix on the same line must still go through the credential checks.
const sampleValue = `(?:x{4,}|(?:example|placeholder|your|changeme|dummy|test|sample)(?:[_-][a-z0-9_-]+)?)`
const variableValue = `(?:\$[\w:]+|\$\{[\w.:]+\}|<[\w. -]+>)`

var exampleHeader = regexp.MustCompile(`(?im)\b(?:authorization|cookie)["']?[ \t]*:[ \t]*["']?(?:` +
	sampleValue + `|(?:bearer[ \t]+)?` + variableValue + `)(?:["']?[ \t]*\r?$|\x60|["'][ \t,}])`)

var serviceToken = regexp.MustCompile(`\b(?:(?:AKIA|ASIA)[A-Z0-9]{16}\b|AIza[A-Za-z0-9_-]{35}` +
	`|(?:xox[baprs]-|[sr]k_live_)[A-Za-z0-9_-]{12,}|(?i:bearer[ \t]+)?eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{8,})`)

var credentialAssignment = regexp.MustCompile(
	`(?i)\b((?:[a-z0-9_-]+[_-])?(?:api[_-]?key|secret[_-]?key|private[_-]?key|api[_-]?secret|client[_-]?secret|(?:access|refresh|api|auth)[_-]?token)` +
		`|aws_(?:secret_access_key|access_key_id|session_token)|(?:github|gh|gitlab)_token|database_url)["']?[ \t]*(?::?=|:)` +
		`[ \t]*["'\x60]?([^\s"'\x60,;}\]]+)`)

var exampleCredential = regexp.MustCompile(`(?i)^(?:` + variableValue +
	`|(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|[sr]k_live_|AKIA|ASIA|AIza)?` + sampleValue + `)$`)

var credentialReference = regexp.MustCompile(`^(?:\$\{|<|\{(?:env|file):|[\w.]+[\[(]|(?:process\.env|config|settings)\.)`)

func sensitiveInput(text string) bool {
	if !sensitiveInputFormat.MatchString(text) {
		return false
	}
	for _, match := range sensitiveInputFormat.FindAllStringSubmatch(exampleHeader.ReplaceAllString(text, ""), -1) {
		if !credentialReference.MatchString(match[1]) && !exampleCredential.MatchString(match[1]) &&
			!exampleCredential.MatchString(match[2]) {
			return true
		}
	}
	return false
}

// Check complete values independently so a sample or reference never
// exempts another assignment in the same command, object or code block.
func sensitiveCredentialLiteral(text string) bool {
	for _, token := range serviceToken.FindAllString(text, -1) {
		if !exampleCredential.MatchString(token) {
			return true
		}
	}
	for _, match := range credentialAssignment.FindAllStringSubmatch(text, -1) {
		key, value := match[1], match[2]
		database := strings.EqualFold(key, "database_url")
		if database {
			u, err := url.Parse(value)
			if err != nil || u.User == nil {
				continue
			}
			value, _ = u.User.Password()
		}
		if value == "" || exampleCredential.MatchString(value) || !database && credentialReference.MatchString(value) {
			continue
		}
		if database || len(value) >= 16 || len(value) >= 12 && strings.ContainsAny(value, "0123456789") {
			return true
		}
	}
	return false
}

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
	return saved || sensitiveInput(text) || sensitiveCredentialLiteral(text)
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
