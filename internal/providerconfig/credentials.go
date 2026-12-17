package providerconfig

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type CredentialTarget struct {
	ProviderID string `json:"provider_id"`
	Field      string `json:"field"`
	Header     string `json:"header,omitempty"`
}

var credentialKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validReference(ref string) bool {
	if ref == "" {
		return true
	}
	key, ok := placeholder(ref, "env")
	return ok && credentialKey.MatchString(key) && ref == "{env:"+key+"}"
}

type CredentialView struct {
	Source          string `json:"source"`
	Key             string `json:"key,omitempty"`
	LocalSet        bool   `json:"local_set"`
	ProcessOverride bool   `json:"process_override"`
}

func credentialView(ref string, env map[string]string) CredentialView {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return CredentialView{Source: "none"}
	}
	if key, ok := placeholder(ref, "env"); ok {
		v := CredentialView{Source: "env"}
		if credentialKey.MatchString(key) {
			v.Key = key
			v.LocalSet = strings.TrimSpace(env[envKey(key)]) != ""
			v.ProcessOverride = strings.TrimSpace(os.Getenv(key)) != ""
		}
		return v
	}
	if _, ok := placeholder(ref, "file"); ok {
		return CredentialView{Source: "file"}
	}
	return CredentialView{Source: "literal"}
}

func (t CredentialTarget) check(f File, key string) error {
	p, ok := f.Provider[t.ProviderID]
	if !ok || p.Driver != "" || !credentialKey.MatchString(key) {
		return ErrCredential
	}
	var ref string
	switch {
	case t.Field == "apiKey" && t.Header == "":
		ref = p.Options.APIKey
	case t.Field == "headers" && headerName.MatchString(t.Header):
		ref = p.Options.Headers[t.Header]
	default:
		return ErrCredential
	}
	if ref != "{env:"+key+"}" {
		return ErrCredential
	}
	uses := 0
	count := func(ref string) {
		if other, ok := placeholder(strings.TrimSpace(ref), "env"); ok && envKey(other) == envKey(key) {
			uses++
		}
	}
	for _, p := range f.Provider {
		count(p.Options.APIKey)
		for _, value := range p.Options.Headers {
			count(value)
		}
		for _, value := range p.Env {
			count(value)
		}
	}
	if f.MCP != nil {
		for _, server := range f.MCP.Servers {
			for _, value := range server.Env {
				count(value)
			}
			for _, value := range server.Headers {
				count(value)
			}
		}
	}
	if f.Chat != nil && f.Chat.Web != nil {
		count(f.Chat.Web.TavilyKey)
		count(f.Chat.Web.SearxNGURL)
	}
	if uses > 1 {
		return ErrShared
	}
	return nil
}

// Credential modifies only the bound local key. nil deletes all matching
// entries. Keep the original bytes of every other line, even with mixed EOLs.
func (in Inputs) Credential(target CredentialTarget, key string, value *string) (Inputs, error) {
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return in, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	f, err := in.checkedFile(doc, nil)
	if err != nil {
		return in, err
	}
	if err := target.check(f, key); err != nil {
		return in, err
	}
	if value != nil && (*value == "" || !utf8.ValidString(*value) || strings.ContainsAny(*value, "\x00\r\n") || strings.TrimSpace(*value) != *value) {
		return in, ErrCredential
	}
	data := editEnv(string(in.env), key, value)
	env, err := parseEnv(bytes.NewReader(data), EnvFilename)
	loaded, found := env[envKey(key)]
	if err != nil || value == nil && found || value != nil && loaded != *value {
		return in, ErrCredential
	}
	if value == nil && bytes.Equal(data, in.env) {
		return in, nil
	}
	return in.publish(EnvFilename, data, false)
}

func editEnv(data, key string, value *string) []byte {
	var out bytes.Buffer
	eol := "\n"
	if pos := strings.IndexByte(data, '\n'); pos > 0 && data[pos-1] == '\r' {
		eol = "\r\n"
	}
	write := func(end string) {
		// The loader removes one outer pair, without interpreting escapes.
		out.WriteString(key + `="` + *value + `"` + end)
	}
	found := false
	for line := range strings.SplitAfterSeq(data, "\n") {
		name, _ := envEntry(line)
		if name != envKey(key) {
			out.WriteString(line)
			continue
		}
		if !found && value != nil {
			end := ""
			if strings.HasSuffix(line, "\r\n") {
				end = "\r\n"
			} else if strings.HasSuffix(line, "\n") {
				end = "\n"
			}
			write(end)
		}
		found = true
	}
	if !found && value != nil {
		if data != "" && !strings.HasSuffix(data, "\n") {
			out.WriteString(eol)
		}
		write(eol)
	}
	if out.Len() == 0 {
		return []byte{}
	}
	return out.Bytes()
}
