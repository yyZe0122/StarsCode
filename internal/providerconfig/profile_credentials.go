package providerconfig

import (
	"bytes"
	"net/url"
	"strings"
)

// ProfileCredentialMatcher checks project text against saved bindings without
// building a runtime snapshot. Only the host configuration supplies references.
func (in Inputs) ProfileCredentialMatcher() (func(string) bool, error) {
	if in.Active == "" {
		return credentialValues(nil).contains, nil
	}
	if _, _, err := decodeObject(in.config); err != nil {
		return nil, ErrInvalid
	}
	file, err := decodeConfig(in.Active, in.config)
	if err != nil {
		return nil, ErrInvalid
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return nil, ErrInvalid
	}
	values := configValues{dir: in.dir, env: env}
	return values.profileCredentials(file).contains, nil
}

// Roles and profiles share the same privacy boundary. Runtime callers reuse
// the snapshot's reference cache so validation and execution see one value.
func (values configValues) profileCredentials(file File) credentialValues {
	known := make(credentialValues)
	collect := func(source string, add func(string)) {
		// Keep the saved value even when the process overrides this key.
		if key, ok := placeholder(strings.TrimSpace(source), "env"); ok {
			add(strings.TrimSpace(values.env[envKey(key)]))
		}
		// A missing credential must not hide other bindings or require a
		// runnable main model just to edit a template.
		if value, err := values.resolve(source); err == nil {
			add(value)
		}
	}
	collectMap := func(fields map[string]string, add func(string, string, string)) {
		for name, source := range fields {
			collect(source, func(value string) { add(strings.TrimSpace(name), source, value) })
		}
	}
	for _, p := range file.Provider {
		if p.Driver == "" {
			_, query, _ := strings.Cut(p.Options.CompletionPath, "?")
			known.endpointQuery(query)
			collect(p.Options.APIKey, known.add)
			collectMap(p.Options.Headers, known.header)
		}
	}
	if file.Chat != nil && file.Chat.WebEnabled() && file.Chat.WebSearchBackend() == WebSearchTavily {
		collect(file.Chat.Web.TavilyKey, known.add)
	}
	if file.MCP != nil && file.MCP.IsEnabled() {
		for _, server := range file.MCP.Servers {
			collectMap(server.Env, known.mcpEnv)
			collectMap(server.Headers, known.header)
			if kind, err := server.ResolvedType(); err == nil && kind != MCPTypeStdio {
				known.mcpPassword(server.URL)
			}
		}
	}
	return known
}

// Match the pasted spelling as well as the decoded password, as in buildSnapshot.
func (c credentialValues) mcpPassword(address string) {
	_, host, _ := strings.Cut(address, "://")
	if end := strings.IndexAny(host, "/?#"); end >= 0 {
		host = host[:end]
	}
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		_, raw, _ := strings.Cut(host[:at], ":")
		password, _ := url.PathUnescape(raw)
		c.add(raw)
		c.add(password)
	}
}
