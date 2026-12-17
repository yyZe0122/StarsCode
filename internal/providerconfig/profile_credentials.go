package providerconfig

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// ProfileCredentialMatcher checks project text against saved bindings without
// building a runtime snapshot. Only the host configuration supplies references.
func (in Inputs) ProfileCredentialMatcher() (func(string) bool, error) {
	if in.Active == "" {
		return credentialValues(nil).contains, nil
	}
	if _, pos, err := decodeObject(in.config); err != nil {
		return nil, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	file, err := decodeConfig(in.Active, in.config)
	if err != nil {
		return nil, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return nil, providerapi.WithFailure(ErrInvalid, configProblem(EnvFilename, "invalid_env", 0))
	}
	values := configValues{dir: in.dir, env: env}
	return values.profileCredentials(file).contains, nil
}

// Roles and profiles share the same privacy boundary. Runtime callers reuse
// the snapshot's reference cache so validation and execution see one value.
func (values configValues) profileCredentials(file File) credentialValues {
	return values.collectCredentials(file, true)
}

func (values configValues) collectCredentials(file File, forProfile bool) credentialValues {
	known := make(credentialValues)
	collect := func(source string, saved bool, add func(string)) {
		if key, ok := placeholder(strings.TrimSpace(source), "env"); saved && ok {
			add(strings.TrimSpace(values.env[envKey(key)]))
		}
		// A missing credential must not hide other bindings or require a
		// runnable main model just to edit a template.
		if value, err := values.resolve(source); err == nil {
			add(value)
		}
	}
	collectMap := func(fields map[string]string, saved bool, add func(string, string, string)) {
		for name, source := range fields {
			collect(source, saved, func(value string) { add(strings.TrimSpace(name), source, value) })
		}
	}
	for _, p := range file.Provider {
		if p.Driver == "" {
			for _, endpoint := range []string{p.Options.BaseURL, p.Options.CompletionPath} {
				_, query, _ := strings.Cut(endpoint, "?")
				known.endpointQuery(query)
			}
			// Active runtime bindings use the current override. Profiles and
			// disabled instances also protect the underlying saved value.
			saved := forProfile || !p.IsEnabled()
			collect(p.Options.APIKey, saved, known.add)
			collectMap(p.Options.Headers, saved, known.header)
		}
	}
	if file.Chat != nil && file.Chat.WebEnabled() && file.Chat.WebSearchBackend() == WebSearchTavily {
		collect(file.Chat.Web.TavilyKey, forProfile, known.add)
	}
	if file.MCP != nil && file.MCP.IsEnabled() {
		for _, server := range file.MCP.Servers {
			collectMap(server.Env, forProfile, known.mcpEnv)
			collectMap(server.Headers, forProfile, known.header)
			if kind, err := server.ResolvedType(); err == nil && kind != MCPTypeStdio {
				known.mcpPassword(server.URL)
			}
		}
	}
	return known
}

// Match the pasted spelling as well as the decoded password.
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
