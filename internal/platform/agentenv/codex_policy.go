package agentenv

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const maxPolicyDepth = 64

type policyKind uint8

const (
	policyImplicitTable policyKind = iota
	policyDottedTable
	policyHeaderTable
	policyTableArray
	policyValue
)

type policyNode struct {
	kind   policyKind
	fields map[string]*policyNode
	text   string
	items  []string
}

// define records which names have already been defined in each table. A new
// array-table element gets a fresh set of names, even when its path repeats.
func (n *policyNode) define(path []string, kind policyKind) *policyNode {
	for _, name := range path[:len(path)-1] {
		child := n.fields[name]
		if child == nil {
			child = &policyNode{fields: make(map[string]*policyNode)}
			n.fields[name] = child
		}
		if child.kind == policyValue || kind == policyValue &&
			(child.kind == policyHeaderTable || child.kind == policyTableArray) {
			return nil
		}
		if kind == policyValue {
			child.kind = policyDottedTable
		}
		n = child
	}
	name := path[len(path)-1]
	old := n.fields[name]
	switch {
	case old == nil, kind == policyTableArray && old.kind == policyTableArray:
		next := &policyNode{kind: kind}
		if kind != policyValue {
			next.fields = make(map[string]*policyNode)
		}
		n.fields[name] = next
		return next
	case kind == policyHeaderTable && old.kind == policyImplicitTable:
		old.kind = kind
		return old
	default:
		return nil
	}
}

func parsePolicy(data []byte) (*policyNode, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("policy is not valid UTF-8")
	}
	source := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.IndexFunc(source, func(r rune) bool {
		return r < ' ' && r != '\n' && r != '\t' || r == 0x7f
	}) >= 0 {
		return nil, errors.New("invalid control character in managed TOML policy")
	}
	p := policyTOML{rest: source}
	root := &policyNode{fields: make(map[string]*policyNode)}
	if !p.document(root) {
		return nil, errors.New("cannot parse managed TOML policy")
	}
	return root, nil
}

func verifyPolicy(data []byte) error {
	return Launch{CodexAuthStore: "file"}.verifyCodexPolicy(data)
}

func (l Launch) verifyCodexPolicy(data []byte) error {
	root, err := parsePolicy(data)
	if err != nil {
		return err
	}
	if err := root.checkCodex(l.LocalAuth || l.CodexRoute || l.CodexDiscovery); err != nil {
		return err
	}
	for setting, required := range map[string]string{
		"allowed_approval_policies":   l.CodexApprovalPolicy(),
		"allowed_approvals_reviewers": "user",
		"allowed_sandbox_modes":       l.CodexSandboxMode(),
	} {
		if value := root.fields[setting]; value != nil && !slices.Contains(value.items, required) {
			return fmt.Errorf("%w: managed %s conflicts with Codex runtime policy", driver.OfficialPermissionUnavailable, setting)
		}
	}
	if l.LocalAuth || l.CodexRoute || l.CodexDiscovery {
		if err := root.checkLocalRequirements(l); err != nil {
			return err
		}
	}
	if store := root.setting("cli_auth_credentials_store"); store != "" && store != l.CodexAuthStore {
		return errors.New("managed cli_auth_credentials_store conflicts with the selected Codex login")
	}
	return nil
}

func (root *policyNode) checkCodex(local bool) error {
	if local {
		if v := root.fields["model_provider"]; v != nil && (v.text == "" || strings.TrimSpace(v.text) != v.text || strings.ContainsFunc(v.text, unicode.IsControl)) {
			return errProviderConflict
		}
		if err := root.reject("chatgpt_base_url", "oss_provider", "gateway", "config_server"); err != nil {
			return fmt.Errorf("%w: %w", errProviderConflict, err)
		}
	}
	if value := root.fields["cli_auth_credentials_store"]; value != nil && value.text != "file" {
		if !local {
			return errors.New("cli_auth_credentials_store must be file")
		}
		if value.text != "keyring" && value.text != "auto" {
			return errors.New("cli_auth_credentials_store must be file, keyring or auto")
		}
	}
	if value := root.fields["mcp_oauth_credentials_store"]; value != nil && value.text != "file" {
		return errors.New("mcp_oauth_credentials_store must be file")
	}
	if local {
		if v := root.fields["forced_login_method"]; v != nil && v.text != "chatgpt" && v.text != "api" {
			return errors.New("unsupported Codex login override")
		}
		if root.setting("approval_policy") == "untrusted" {
			return errors.New("Codex accepts untrusted approval only as a thread override")
		}
		if err := root.reject("hooks", "rules", "exec_policy", "mcp_enterprise_managed_auth",
			"js_repl_node_path", "js_repl_node_module_dirs", "mcp_oauth_callback_url", "otel",
			"experimental_realtime_ws_base_url", "experimental_realtime_webrtc_call_base_url"); err != nil {
			return fmt.Errorf("%w: %w", errIntegrationsConflict, err)
		}
		return root.reject("profile", "profiles", "model_catalog_json", "experimental_compact_prompt_file",
			"shell_environment_policy", "model_instructions_file", "developer_instructions", "instructions", "project_root_markers",
			"experimental_thread_store", "experimental_thread_store_endpoint", "sqlite_home", "log_dir")
	}
	return nil
}

// CodexSandboxMode is shared by the managed policy check and app-server.
func (l Launch) CodexSandboxMode() string {
	if l.CodexDiscovery || l.CodexRoute {
		return "read-only"
	}
	if l.CodexFullAccess {
		return "danger-full-access"
	}
	return "workspace-write"
}

func (l Launch) CodexApprovalPolicy() string {
	if l.CodexFullAccess && !l.CodexDiscovery && !l.CodexRoute {
		return "never"
	}
	return "untrusted"
}

func (root *policyNode) checkLocalRequirements(launch Launch) error {
	provider := launch.CodexProvider.ID
	if value := root.fields["allowed_model_providers"]; value != nil && !slices.Contains(value.items, provider) {
		return errProviderConflict
	}
	if id := root.setting("model_provider"); id != "" && id != provider {
		return errProviderConflict
	}
	// A managed definition replaces the complete provider, including its
	// endpoint and authentication. It cannot silently replace our local route.
	if providers := root.fields["model_providers"]; providers != nil && providers.fields[provider] != nil ||
		root.fields["openai_base_url"] != nil {
		return errProviderConflict
	}
	if allow := root.fields["allow_local"]; allow != nil && allow.text != "true" {
		return errors.New("managed requirements forbid local Codex sessions")
	}
	for _, name := range []string{"features", "feature_requirements"} {
		features := root.fields[name]
		if features == nil {
			continue
		}
		if features.fields == nil {
			return errors.New("cannot verify managed Codex features")
		}
		for _, key := range []string{"hooks", "plugin_hooks", "plugins", "apps"} {
			if value := features.fields[key]; value != nil && value.text != "false" {
				return errIntegrationsConflict
			}
		}
		interactive := strconv.FormatBool(!launch.CodexRoute)
		for key, want := range map[string]string{"multi_agent_v2": "false", "skip_host_skill_discovery": "true",
			"tool_call_mcp_elicitation": interactive, "default_mode_request_user_input": interactive} {
			if value := features.fields[key]; value != nil && value.text != want {
				return errors.New("managed features conflict with Codex runtime policy")
			}
		}
	}
	return nil
}

// CodexProvider identifies the selected local route without retaining any
// provider credentials. An omitted URL uses Codex's built-in login routing.
type CodexProvider struct {
	ID      string
	BaseURL string
}

var conflictingProviderFields = []string{
	"auth", "aws", "gateway_oauth", "env_key", "experimental_bearer_token", "credential_file",
	"model_catalog_url", "usage_url", "query_params", "http_headers", "env_http_headers",
}

// MatchesConfig rechecks the selected provider after Codex merges all layers.
// The implicit built-in is reported as null and uses a top-level endpoint.
func (p CodexProvider) MatchesConfig(id, openAIBaseURL *string, providers map[string]json.RawMessage) bool {
	selected := "openai"
	if id != nil {
		selected = *id
	}
	if selected != p.ID {
		return false
	}
	if selected == "openai" {
		return providers[selected] == nil && (openAIBaseURL == nil && p.BaseURL == "" || openAIBaseURL != nil && *openAIBaseURL == p.BaseURL)
	}
	var fields map[string]*json.RawMessage
	if json.Unmarshal(providers[selected], &fields) != nil {
		return false
	}
	for _, name := range conflictingProviderFields {
		if fields[name] != nil {
			return false
		}
	}
	var base string
	if raw := fields["base_url"]; raw != nil && json.Unmarshal(*raw, &base) != nil {
		return false
	}
	auth := fields["requires_openai_auth"]
	return auth != nil && string(*auth) == "true" && base == p.BaseURL
}

func localCodexProvider(system, user *policyNode) (CodexProvider, error) {
	provider := CodexProvider{ID: cmp.Or(user.setting("model_provider"), system.setting("model_provider"), "openai")}
	var base, auth *policyNode
	for _, layer := range []*policyNode{system, user} {
		if provider.ID == "openai" && layer.fields["openai_base_url"] != nil {
			base = layer.fields["openai_base_url"]
		}
		providers := layer.fields["model_providers"]
		if providers == nil {
			continue
		}
		entry := providers.fields[provider.ID]
		if entry == nil {
			continue
		}
		// A local alias may use the official login, never a helper command,
		// another credential source or an alternate catalog.
		if provider.ID == "openai" || entry.fields == nil || entry.reject(conflictingProviderFields...) != nil {
			return CodexProvider{}, errProviderConflict
		}
		if value := entry.fields["requires_openai_auth"]; value != nil {
			auth = value
		}
		if value := entry.fields["base_url"]; value != nil {
			base = value
		}
	}
	if provider.ID != "openai" && (auth == nil || auth.text != "true") {
		return CodexProvider{}, errProviderConflict
	}
	if base != nil {
		// modelProvider/list only exposes unambiguous HTTP(S) endpoints.
		endpoint, err := url.Parse(base.text)
		if err != nil || endpoint.Scheme != "https" && endpoint.Scheme != "http" || endpoint.Hostname() == "" ||
			endpoint.User != nil || strings.ContainsAny(base.text, "?#") {
			return CodexProvider{}, errProviderConflict
		}
		provider.BaseURL = base.text
	}
	return provider, nil
}

func codexDiscoveryOverrides(layers ...*policyNode) ([]string, error) {
	// Codex recursively merges CLI tables. An empty table leaves every
	// configured server enabled. Quote each key inside a single TOML value
	// so a dotted server name cannot create another override path.
	var servers []string
	for _, layer := range layers {
		if table := layer.fields["mcp_servers"]; table != nil {
			for name := range table.fields {
				if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
					return nil, errIntegrationsConflict
				}
				servers = append(servers, strconv.Quote(name)+"={enabled=false}")
			}
		}
	}
	if len(servers) == 0 {
		return nil, nil
	}
	slices.Sort(servers)
	return []string{"-c", "mcp_servers={" + strings.Join(slices.Compact(servers), ",") + "}"}, nil
}

func (n *policyNode) reject(names ...string) error {
	for _, name := range names {
		if n.fields[name] != nil {
			return fmt.Errorf("unsupported local policy setting %s", name)
		}
	}
	return nil
}

type policyTOML struct{ rest string }

func (p *policyTOML) take(token string) bool {
	tail, ok := strings.CutPrefix(p.rest, token)
	if ok {
		p.rest = tail
	}
	return ok
}

func (p *policyTOML) spaces() { p.rest = strings.TrimLeft(p.rest, " \t") }

func (p *policyTOML) comment() {
	if strings.HasPrefix(p.rest, "#") {
		if end := strings.IndexByte(p.rest, '\n'); end >= 0 {
			p.rest = p.rest[end:]
		} else {
			p.rest = ""
		}
	}
}

func (p *policyTOML) lines() {
	for {
		p.spaces()
		p.comment()
		if !p.take("\n") {
			return
		}
	}
}

func (p *policyTOML) document(root *policyNode) bool {
	table := root
	for {
		p.lines()
		if p.rest == "" {
			return true
		}
		if p.take("[") {
			kind, closing := policyHeaderTable, "]"
			if p.take("[") {
				kind, closing = policyTableArray, "]]"
			}
			path, ok := p.key()
			if !ok || !p.take(closing) {
				return false
			}
			table = root.define(path, kind)
			if table == nil {
				return false
			}
		} else if !p.assignment(table, 0) {
			return false
		}
		p.spaces()
		p.comment()
		if p.rest != "" && !p.take("\n") {
			return false
		}
	}
}

var policyBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+`)

func (p *policyTOML) key() ([]string, bool) {
	var path []string
	for len(path) < maxPolicyDepth {
		p.spaces()
		var name string
		if strings.HasPrefix(p.rest, "\"") || strings.HasPrefix(p.rest, "'") {
			var ok bool
			name, ok = p.quoted(false)
			if !ok {
				return nil, false
			}
		} else {
			name = policyBareKey.FindString(p.rest)
			if name == "" {
				return nil, false
			}
			p.rest = p.rest[len(name):]
		}
		path = append(path, name)
		p.spaces()
		if !p.take(".") {
			return path, true
		}
	}
	return nil, false
}

func (p *policyTOML) assignment(table *policyNode, depth int) bool {
	path, ok := p.key()
	if !ok || !p.take("=") {
		return false
	}
	node := table.define(path, policyValue)
	return node != nil && p.value(depth, node)
}

func (p *policyTOML) value(depth int, node *policyNode) bool {
	p.spaces()
	if p.rest == "" || depth == maxPolicyDepth {
		return false
	}
	switch p.rest[0] {
	case '"', '\'':
		var ok bool
		node.text, ok = p.quoted(true)
		return ok
	case '[':
		p.rest = p.rest[1:]
		return p.array(depth+1, node)
	case '{':
		p.rest = p.rest[1:]
		node.fields = make(map[string]*policyNode)
		return p.inlineTable(depth+1, node)
	default:
		end := strings.IndexAny(p.rest, ",]}#\n")
		if end < 0 {
			end = len(p.rest)
		}
		token := strings.TrimRight(p.rest[:end], " \t")
		p.rest = p.rest[end:]
		node.text = token
		return validPolicyScalar(token)
	}
}

func (p *policyTOML) array(depth int, node *policyNode) bool {
	for {
		p.lines()
		if p.take("]") {
			return true
		}
		var item policyNode
		if !p.value(depth, &item) {
			return false
		}
		node.items = append(node.items, item.text)
		p.lines()
		if p.take("]") {
			return true
		}
		if !p.take(",") {
			return false
		}
	}
}

func (p *policyTOML) inlineTable(depth int, table *policyNode) bool {
	for {
		p.lines()
		if p.take("}") {
			return true
		}
		if !p.assignment(table, depth) {
			return false
		}
		p.lines()
		if p.take("}") {
			return true
		}
		if !p.take(",") {
			return false
		}
	}
}

func (p *policyTOML) quoted(allowMultiline bool) (string, bool) {
	quote := p.rest[0]
	triple := strings.Repeat(string(quote), 3)
	multiline := allowMultiline && p.take(triple)
	if multiline {
		p.take("\n")
	} else {
		p.rest = p.rest[1:]
	}
	var text strings.Builder
	for p.rest != "" {
		c := p.rest[0]
		if multiline && p.take(triple) {
			for i := 0; i < 2 && p.take(string(quote)); i++ {
				text.WriteByte(quote)
			}
			return text.String(), true
		}
		p.rest = p.rest[1:]
		switch {
		case !multiline && c == quote:
			return text.String(), true
		case !multiline && c == '\n':
			return "", false
		case quote == '"' && c == '\\':
			if multiline {
				tail := strings.TrimLeft(p.rest, " \t")
				if strings.HasPrefix(tail, "\n") {
					p.rest = strings.TrimLeft(tail, " \t\n")
					continue
				}
			}
			r, ok := p.escape()
			if !ok {
				return "", false
			}
			text.WriteRune(r)
		default:
			text.WriteByte(c)
		}
	}
	return "", false
}

func (p *policyTOML) escape() (rune, bool) {
	if p.rest == "" {
		return 0, false
	}
	c := p.rest[0]
	p.rest = p.rest[1:]
	if index := strings.IndexByte(`btnfre"\`, c); index >= 0 {
		return rune("\b\t\n\f\r\x1b\"\\"[index]), true
	}
	width := 0
	switch c {
	case 'x':
		width = 2
	case 'u':
		width = 4
	case 'U':
		width = 8
	default:
		return 0, false
	}
	if len(p.rest) < width {
		return 0, false
	}
	value, err := strconv.ParseUint(p.rest[:width], 16, 32)
	p.rest = p.rest[width:]
	return rune(value), err == nil && utf8.ValidRune(rune(value))
}

const (
	policyDigits  = `[0-9](?:_?[0-9])*`
	policyDecimal = `(?:0|[1-9](?:_?[0-9])*)`
	policyDate    = `[0-9]{4}-[0-9]{2}-[0-9]{2}`
	policyClock   = `[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?`
)

var (
	policyInteger = regexp.MustCompile(`^(?:[+-]?` + policyDecimal + `|0x[0-9A-Fa-f](?:_?[0-9A-Fa-f])*|0o[0-7](?:_?[0-7])*|0b[01](?:_?[01])*)$`)
	policyFloat   = regexp.MustCompile(`^[+-]?` + policyDecimal + `(?:\.` + policyDigits + `(?:[eE][+-]?` + policyDigits + `)?|[eE][+-]?` + policyDigits + `)$`)
	policyTime    = regexp.MustCompile(`^(?:` + policyDate + `(?:[Tt ]` + policyClock + `(?:[Zz]|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])?)?|` + policyClock + `)$`)
)

func validPolicyScalar(token string) bool {
	switch token {
	case "true", "false", "inf", "+inf", "-inf", "nan", "+nan", "-nan":
		return true
	}
	switch {
	case policyInteger.MatchString(token):
		_, err := strconv.ParseInt(token, 0, 64)
		return err == nil
	case policyFloat.MatchString(token):
		_, err := strconv.ParseFloat(strings.ReplaceAll(token, "_", ""), 64)
		return err == nil
	case policyTime.MatchString(token):
		normalized := strings.ToUpper(strings.ReplaceAll(token, " ", "T"))
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02", "15:04:05"} {
			if _, err := time.Parse(layout, normalized); err == nil {
				return true
			}
		}
	}
	return false
}
