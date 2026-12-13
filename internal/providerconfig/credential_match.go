package providerconfig

import (
	"net/http"
	"strings"
)

// ContainsCredential reports whether text contains a credential resolved by
// this snapshot. It neither retains text nor consults live configuration.
func (s *Snapshot) ContainsCredential(text string) bool {
	return s.credentials.contains(text)
}

// SavedCredentials tracks the latest successful local writes in one Core.
// The caller serializes updates and lookups with configuration changes.
type SavedCredentials struct {
	byKey map[string]credentialValues
}

// Update follows Inputs.Credential: a nil value deletes the local key.
func (s *SavedCredentials) Update(target CredentialTarget, key string, value *string) {
	key = envKey(key)
	if value == nil {
		delete(s.byKey, key)
		return
	}
	values := make(credentialValues)
	if target.Field == "headers" {
		values.header(target.Header, "", *value)
	} else {
		values.add(*value)
	}
	if s.byKey == nil {
		s.byKey = make(map[string]credentialValues)
	}
	s.byKey[key] = values
}

func (s *SavedCredentials) ContainsCredential(text string) bool {
	for _, values := range s.byKey {
		if values.contains(text) {
			return true
		}
	}
	return false
}

type credentialValues map[string]struct{}

func (c credentialValues) contains(text string) bool {
	for value := range c {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

func credentialReference(value string) bool {
	return strings.HasSuffix(value, "}") && (strings.HasPrefix(value, "{env:") || strings.HasPrefix(value, "{file:"))
}

func (c credentialValues) add(value string) {
	if strings.TrimSpace(value) != "" && !credentialReference(value) {
		c[value] = struct{}{}
	}
}

func ordinarySetting(name string) bool {
	switch name {
	case "lang", "language", "locale", "mode", "region", "debug", "log_level", "feature", "option":
		return true
	}
	return strings.HasPrefix(name, "lc_")
}

func (c credentialValues) header(name, _, value string) {
	// Custom header names are not restricted to standard authentication fields.
	name = strings.TrimPrefix(strings.ToLower(name), "x-")
	if ordinarySetting(name) || credentialReference(value) {
		return
	}
	switch name {
	case "accept", "accept-encoding", "accept-language", "content-language", "content-type", "user-agent",
		"anthropic-version", "title":
		return
	case "dnt", "sec-gpc", "save-data", "upgrade-insecure-requests":
		// Client preferences can be single digits even on authenticated requests.
		return
	case "cookie":
		req := http.Request{Header: http.Header{"Cookie": {value}}}
		for _, cookie := range req.Cookies() {
			if !ordinarySetting(strings.ToLower(cookie.Name)) {
				c.add(cookie.Value)
			}
		}
	default:
		// A pasted token may omit the authentication scheme.
		if i := strings.IndexAny(value, " \t"); i > 0 {
			c.add(strings.TrimSpace(value[i:]))
		}
	}
	c.add(value)
}

func (c credentialValues) mcpEnv(name, source, value string) {
	key := strings.ToLower(name)
	if ordinarySetting(key) {
		return
	}
	// An environment reference alone can also forward ordinary settings.
	// Either the destination or the referenced variable can identify a secret.
	source = strings.TrimSpace(source)
	if ref, ok := placeholder(source, "env"); ok {
		key += "_" + strings.ToLower(ref)
	}
	for part := range strings.SplitSeq(key, "_") {
		switch part {
		case "auth", "authorization", "token", "cookie":
			c.header(part, source, value)
			return
		case "key", "apikey", "secret", "credential", "credentials":
			c.add(value)
			return
		}
		// Some clients use a joined password name, e.g. PGPASSWORD.
		if strings.HasSuffix(part, "password") || strings.HasSuffix(part, "passwd") {
			c.add(value)
			return
		}
	}
	if _, ok := placeholder(source, "file"); ok {
		c.add(value)
	}
}
