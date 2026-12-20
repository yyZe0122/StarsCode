package providerconfig

import (
	"bytes"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// ProfileCredentialMatcher checks project text against saved bindings without
// building a runtime snapshot. Only the host configuration supplies references.
func (in Inputs) ProfileCredentialMatcher() (func(string) bool, error) {
	if in.Active == "" {
		return credentialValues(nil).contains, nil
	}
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return nil, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	file, err := decodeConfigFields(in.Active, in.config, doc)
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
	return values.collectCredentials(file, true, true)
}

// ContainsDeclaredCredential covers a cold saved inspection. Check inline
// and environment bindings without opening other providers' secret files.
func (in Inputs) ContainsDeclaredCredential(text string) bool {
	if in.Active == "" {
		return false
	}
	file, err := decodeConfig(in.Active, in.config)
	if err != nil {
		return true
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return true
	}
	return (configValues{env: env}).collectCredentials(file, true, false).contains(text)
}

func (values configValues) collectCredentials(file File, forProfile, readFiles bool) credentialValues {
	known := make(credentialValues)
	collect := func(source string, saved bool, add func(string)) {
		if key, ok := placeholder(strings.TrimSpace(source), "env"); saved && ok {
			add(strings.TrimSpace(values.env[envKey(key)]))
		}
		if _, file := placeholder(strings.TrimSpace(source), "file"); !readFiles && file {
			return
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
			if !server.IsEnabled() {
				continue
			}
			collectMap(server.Env, forProfile, known.mcpEnv)
			collectMap(server.Headers, forProfile, known.header)
			known.mcpTransport(server)
		}
	}
	return known
}

// Arguments have no credential metadata. Match positional values and the
// value after a flag's first '=' from six runes up. For 3–5 runes require a
// credential-bearing flag (e.g. --token=val). Never match standalone flags,
// one- or two-rune settings, booleans or common transport names.
func (c credentialValues) mcpTransport(server MCPServer) {
	kind, err := server.ResolvedType()
	if err != nil {
		return
	}
	if kind != MCPTypeStdio {
		c.mcpPassword(server.URL)
		_, query, _ := strings.Cut(server.URL, "?")
		c.endpointQuery(query)
		return
	}
	var flag string
	for _, arg := range server.Args {
		value := strings.TrimSpace(arg)
		if strings.HasPrefix(value, "-") {
			var inline bool
			flag, value, inline = strings.Cut(strings.TrimLeft(value, "-"), "=")
			if !inline {
				continue
			}
			value = strings.TrimSpace(value)
		}
		switch strings.ToLower(value) {
		case "true", "false", "null", "stdio", "http", "sse", "remote":
		default:
			if n := utf8.RuneCountInString(value); n >= 6 {
				c.add(value)
			} else if n >= 3 && flag != "" {
				c.mcpEnv(strings.ReplaceAll(flag, "-", "_"), "", value)
			}
		}
		flag = ""
	}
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
