package providerconfig

import (
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type NewProvider struct {
	ID     string `json:"id"`
	Fields Fields `json:"fields"`
}

type Operation struct {
	Op         string  `json:"op"`
	ServerID   string  `json:"server_id,omitempty"`
	ProviderID string  `json:"provider_id,omitempty"`
	ModelKey   string  `json:"model_key,omitempty"`
	Fields     Fields  `json:"fields,omitzero"`
	Slot       string  `json:"slot,omitempty"`
	Ref        *string `json:"ref,omitempty"`
	Role       string  `json:"role,omitempty"`
}

// LocalCommandProviders indexes the original document, including entries
// that cannot be projected as a validated settings view during repair.
func (in Inputs) LocalCommandProviders() map[string]bool {
	doc, _, _ := decodeObject(in.config)
	providers, _ := doc["provider"].(Fields)
	ids := make(map[string]bool)
	for id, raw := range providers {
		if entry, ok := raw.(Fields); ok && entry.hasLocalCommandSettings() {
			ids[id] = true
		}
	}
	return ids
}

func (in Inputs) Init(provider NewProvider, main string) (Inputs, error) {
	if in.Active != "" {
		return in, ErrExists
	}
	id, _, ok := driver.SplitModelRef(main)
	if !ok || id != provider.ID || !validPatch(provider.Fields, "provider") {
		return in, ErrInvalid
	}
	entry := Fields{}
	mergeFields(entry, provider.Fields, "provider")
	if entry["enabled"] == false {
		return in, ErrInstanceDisabled
	}
	return in.save(Fields{"model": main, "provider": Fields{id: entry}}, true, nil)
}

func (in Inputs) Apply(ops []Operation) (Inputs, error) {
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return in, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	if len(ops) == 0 {
		return in, ErrInvalid
	}
	if op := ops[0]; len(ops) == 1 && op.Op == "add_role" {
		if !ValidCustomRole(op.Role) || op.ServerID != "" || op.ProviderID != "" || op.ModelKey != "" || op.Fields != nil || op.Slot != "" || op.Ref != nil {
			return in, ErrInvalid
		}
		roles := stringList(doc["roles"])
		if _, present := doc["roles"]; present && roles == nil {
			return in, in.invalid("roles")
		}
		roles = append(roles, op.Role)
		match, err := in.ProfileCredentialMatcher()
		if err != nil {
			return in, err
		}
		if slices.ContainsFunc(roles, match) {
			return in, ErrInvalid
		}
		// The final serialized file also checks exact duplicates before publish.
		doc["roles"] = roles
		return in.save(doc, false, nil)
	}
	providers := doc.object("provider")
	refs := originalReferences(doc, providers)
	for _, op := range ops {
		if op.Op == "set_permissions" {
			if !op.ValidPermissionPatch() {
				return in, ErrInvalid
			}
			if raw, present := doc["permissions"]; present {
				if _, ok := raw.(Fields); !ok {
					return in, in.invalid("permissions")
				}
			}
			maps.Copy(doc.object("permissions"), op.Fields)
			continue
		}
		if op.IsMCP() {
			if err := applyMCP(doc, op); err != nil {
				return in, err
			}
			continue
		}
		id, key := op.ProviderID, op.ModelKey
		if op.ServerID != "" || op.Role != "" || op.Op != "set_binding" && !validID(id) {
			return in, ErrInvalid
		}
		switch op.Op {
		case "put_provider":
			if !validPatch(op.Fields, "provider") {
				return in, ErrInvalid
			}
			provider := providers.object(id)
			mergeFields(provider, op.Fields, "provider")
			// Check inherited driver and model constraints before a later
			// operation can hide an invalid edit.
			if (op.Fields["permission_mode"] != nil || op.Fields["model_efforts"] != nil || op.Fields["supported_efforts"] != nil ||
				provider.hasLocalCommandSettings()) &&
				!provider.ValidProviderSettings(false) {
				return in, ErrInvalid
			}
		case "delete_provider":
			if _, ok := providers[id]; !ok {
				return in, ErrInvalid
			}
			delete(providers, id)
			refs.deleted[id] = true
		case "put_model", "delete_model":
			provider, ok := providers[id].(Fields)
			if !ok || !driver.SelectionValue(key) {
				return in, ErrInvalid
			}
			models := provider.object("models")
			if op.Op == "put_model" {
				if !validPatch(op.Fields, "model") {
					return in, ErrInvalid
				}
				mergeFields(models.object(key), op.Fields, "model")
			} else {
				if _, ok := models[key]; !ok {
					return in, ErrInvalid
				}
				delete(models, key)
				if efforts, ok := provider["supported_efforts"].(Fields); ok {
					delete(efforts, key)
					if len(efforts) == 0 {
						delete(provider, "supported_efforts")
					}
				}
				refs.deleted[id+"/"+key] = true
			}
		case "set_binding":
			if op.Ref == nil {
				return in, ErrInvalid
			}
			if op.Slot == RoleMain {
				if *op.Ref == "" {
					return in, ErrInvalid
				}
				doc["model"] = *op.Ref
			} else if _, ok := allowedModelRoles[op.Slot]; !ok {
				return in, ErrInvalid
			} else if *op.Ref == "" {
				delete(doc.object("models"), op.Slot)
			} else {
				doc.object("models")[op.Slot] = *op.Ref
			}
		default:
			return in, ErrInvalid
		}
	}
	for _, op := range ops {
		if op.Op == "set_binding" && *op.Ref != "" {
			id, _, _ := driver.SplitModelRef(*op.Ref)
			if entry, _ := providers[id].(Fields); entry["enabled"] == false {
				return in, ErrInstanceDisabled
			}
		}
	}
	return in.save(doc, false, refs)
}

func (op Operation) ValidPermissionPatch() bool {
	if len(op.Fields) == 0 || op.ServerID != "" || op.ProviderID != "" || op.ModelKey != "" || op.Role != "" || op.Slot != "" || op.Ref != nil {
		return false
	}
	for name, value := range op.Fields {
		if (name != "deny" && name != "ask" && name != "allow") || stringList(value) == nil {
			return false
		}
	}
	return true
}

func (op Operation) IsMCP() bool {
	return op.Op == "set_mcp" || op.Op == "put_mcp_server" || op.Op == "delete_mcp_server"
}

// Existing literals and file references stay private. The management API
// accepts only environment references or an explicit per-key removal.
func validateMCPFields(fields Fields, patch bool) error {
	for key, value := range fields {
		bad := atField(ErrInvalid, key)
		switch key {
		case "initialization_timeout_ms":
			n, ok := value.(json.Number)
			ms, err := n.Int64()
			if !ok || err != nil || ms <= 0 || ms > 600000 {
				return bad
			}
		case "enabled":
			if _, ok := value.(bool); !ok {
				return bad
			}
		case "type", "command", "url":
			s, ok := value.(string)
			if !ok || strings.ContainsRune(s, 0) {
				return bad
			}
			if patch {
				switch key {
				case "type":
					if !slices.Contains([]string{MCPTypeStdio, MCPTypeRemote, MCPTypeHTTP, MCPTypeSSE}, s) {
						return bad
					}
				case "url":
					if !validHTTPBase(s, false) {
						return bad
					}
				case "command":
					if strings.TrimSpace(s) == "" {
						return bad
					}
				}
			}
		case "args", "allow_tools", "deny_tools":
			items := stringList(value)
			if items == nil {
				return bad
			}
			for _, item := range items {
				if strings.ContainsRune(item, 0) {
					return bad
				}
				if key != "args" {
					if _, err := path.Match(item, ""); err != nil || strings.TrimSpace(item) == "" {
						return bad
					}
				}
			}
		case "env", "headers":
			entries, ok := value.(Fields)
			if !ok || key == "headers" && !validHeaders(entries, patch) {
				return bad
			}
			if key == "env" {
				for name, raw := range entries {
					v, ok := raw.(string)
					if !credentialKey.MatchString(name) || !ok || patch && !validReference(v) {
						return bad
					}
				}
			}
		default:
			return bad
		}
	}
	return nil
}

func applyMCP(doc Fields, op Operation) error {
	if op.Role != "" || op.ProviderID != "" || op.ModelKey != "" || op.Ref != nil || op.Slot != "" {
		return ErrInvalid
	}
	if _, ok := doc["mcp"].(Fields); doc["mcp"] != nil && !ok {
		return ErrInvalid
	}
	section := doc.object("mcp")
	if op.Op == "set_mcp" {
		enabled, ok := op.Fields["enabled"].(bool)
		if !ok || len(op.Fields) != 1 || op.ServerID != "" {
			return ErrInvalid
		}
		section["enabled"] = enabled
		return nil
	}
	if !ValidMCPServerName(op.ServerID) {
		return ErrInvalid
	}
	if _, ok := section["servers"].(Fields); section["servers"] != nil && !ok {
		return ErrInvalid
	}
	servers := section.object("servers")
	if op.Op == "delete_mcp_server" {
		if _, ok := servers[op.ServerID]; !ok || op.Fields != nil {
			return ErrInvalid
		}
		delete(servers, op.ServerID)
		return nil
	}
	if len(op.Fields) == 0 || validateMCPFields(op.Fields, true) != nil {
		return ErrInvalid
	}
	entry := servers.object(op.ServerID)
	// Treat the entire address as the recipient, including its path. An
	// explicit replacement map (even {}) cannot inherit any old keys.
	if address, supplied := op.Fields["url"]; supplied && entry["url"] != address {
		headers, _ := entry["headers"].(Fields)
		if len(headers) != 0 && op.Fields["headers"] == nil {
			return ErrInvalid
		}
		delete(entry, "headers")
	}
	// A different executable is a new recipient too. Discard the old map
	// before applying replacements, including an explicit empty env.
	if command, supplied := op.Fields["command"]; supplied && entry["command"] != command {
		env, _ := entry["env"].(Fields)
		if len(stringList(entry["args"])) != 0 && op.Fields["args"] == nil ||
			len(env) != 0 && op.Fields["env"] == nil {
			return ErrInvalid
		}
		delete(entry, "args")
		delete(entry, "env")
	}
	for key, value := range op.Fields {
		if key != "headers" && key != "env" {
			entry[key] = value
			continue
		}
		entries := entry.object(key)
		for name, ref := range value.(Fields) {
			if ref == "" {
				delete(entries, name)
			} else {
				entries[name] = ref
			}
		}
		if len(entries) == 0 {
			delete(entry, key)
		}
	}
	// Do not let a dormant field become an alternate destination. Switching
	// between process and URL requires a fresh declaration in the same batch.
	if (entry["url"] != nil || entry["headers"] != nil) && (entry["command"] != nil || entry["args"] != nil || entry["env"] != nil) {
		return ErrInvalid
	}
	data, err := json.Marshal(entry)
	var server MCPServer
	if err != nil || json.Unmarshal(data, &server) != nil || server.validate(op.ServerID) != nil {
		return ErrInvalid
	}
	return nil
}

type catalogBinding struct {
	ref, key string
}

type editReferences struct {
	bound   map[string]catalogBinding
	deleted map[string]bool
}

// Capture the explicit key each slot selects before any edits. Match
// lookupModel's exact-first order without requiring a valid whole file.
// A bad field elsewhere in the original document must remain repairable.
func originalReferences(doc, providers Fields) *editReferences {
	refs := &editReferences{bound: map[string]catalogBinding{}, deleted: map[string]bool{}}
	record := func(role string, value any) {
		ref, _ := value.(string)
		id, key, ok := driver.SplitModelRef(ref)
		if !ok {
			return
		}
		p, _ := providers[id].(Fields)
		models, _ := p["models"].(Fields)
		if _, exact := models[key]; exact {
			refs.bound[role] = catalogBinding{ref, key}
		} else if _, alias := models[ref]; alias {
			refs.bound[role] = catalogBinding{ref, ref}
		}
	}
	record(RoleMain, doc["model"])
	slots, _ := doc["models"].(Fields)
	for role := range allowedModelRoles {
		record(role, slots[role])
	}
	return refs
}

func (o Fields) object(key string) Fields {
	child, ok := o[key].(Fields)
	if !ok {
		child = Fields{}
		o[key] = child
	}
	return child
}

// Only change supplied fields, including individual headers and model limits.
// An empty credential removes the reference, never the corresponding env entry.
func mergeFields(dst, patch Fields, kind string) {
	if kind == "provider" {
		local := dst["acp_profile"] == LocalCommandACPProfile || patch["acp_profile"] == LocalCommandACPProfile
		// A replacement source can publish its own choices in the same edit.
		// Local commands also bind their preferences to those exact choices.
		if effortSourceChanged(dst, patch) {
			delete(dst, "supported_efforts")
			if local {
				delete(dst, "model_efforts")
			}
		}
		if patch["model_efforts"] == nil && (patch["model_ids"] != nil || patch["driver"] != nil || local && patch["supported_efforts"] != nil) {
			retainModelEfforts(dst, patch)
		}
	}
	if kind == "provider" && patch["supported_efforts"] == nil && dst["supported_efforts"] != nil {
		if ids := stringList(patch["model_ids"]); ids != nil {
			efforts, _ := dst["supported_efforts"].(Fields)
			for key := range efforts {
				if !slices.Contains(ids, key) {
					delete(efforts, key)
				}
			}
			if len(efforts) == 0 {
				delete(dst, "supported_efforts")
			}
		}
	}
	for k, v := range patch {
		if kind == "provider" && k == "supported_efforts" {
			dst[k] = supportedEffortFields(v)
		} else if kind == "provider" && k == "model_efforts" {
			dst[k] = v
		} else if sub, ok := v.(Fields); ok {
			child := k
			if kind == "models" {
				child = "model"
			}
			mergeFields(dst.object(k), sub, child)
		} else if v == "" && (kind == "headers" || kind == "options" && k == "apiKey" ||
			kind == "model" && k == "responseFormat" ||
			kind == "provider" && (k == "protocol" || k == "type" || k == "acp_profile")) {
			delete(dst, k)
		} else {
			dst[k] = v
		}
	}
	if kind == "provider" && patch["acp_mode"] == "" && dst["acp_profile"] == LocalCommandACPProfile {
		delete(dst, "acp_mode")
	}
}

func effortSourceChanged(dst, patch Fields) bool {
	for _, key := range []string{"driver", "acp_profile", "executable", "auth_mode"} {
		before, _ := dst[key].(string)
		if key == "auth_mode" && before == "" {
			before = "isolated" // default for both Codex and Claude
		}
		if value, changed := patch[key]; changed && value != before {
			return true
		}
	}
	// Different arguments may select different adapters under one interpreter.
	return patch["acp_args"] != nil && !slices.Equal(stringList(dst["acp_args"]), stringList(patch["acp_args"]))
}

func supportedEffortFields(value any) Fields {
	data, err := json.Marshal(value)
	var fields Fields
	if err != nil || json.Unmarshal(data, &fields) != nil {
		return nil
	}
	return fields
}

// Only prune inherited preferences. An explicit replacement is checked as supplied.
func retainModelEfforts(dst, patch Fields) {
	efforts := modelEfforts(dst["model_efforts"])
	if efforts == nil {
		return
	}
	if ids := stringList(patch["model_ids"]); ids != nil {
		previous := stringList(dst["model_ids"])
		if _, listed := dst["model_ids"]; !listed && dst["acp_profile"] == LocalCommandACPProfile {
			previous = []string{acpDefaultModelID}
		}
		for _, id := range previous {
			if !slices.Contains(ids, id) {
				delete(efforts, id)
			}
		}
	}
	if dst["acp_profile"] == LocalCommandACPProfile && patch["supported_efforts"] != nil {
		levels := supportedEffortFields(patch["supported_efforts"])
		for key, level := range efforts {
			if !slices.Contains(stringList(levels[key]), level) {
				delete(efforts, key)
			}
		}
	}
	// A cleared preference map must not prevent switching to a driver
	// that cannot declare this field. Nonempty preferences still fail.
	if len(efforts) == 0 && (patch["driver"] == ACPDriver || patch["driver"] == AntigravityDriver) {
		delete(dst, "model_efforts")
		return
	}
	dst["model_efforts"] = efforts
}

func (in Inputs) save(doc Fields, init bool, refs *editReferences) (Inputs, error) {
	data, err := json.Marshal(doc)
	if err != nil || len(data) > maxConfigBytes {
		return in, ErrInvalid
	}
	name := in.Active
	if init {
		name = Filename
	}
	candidate := in
	candidate.Active, candidate.config = name, data
	if _, err = candidate.checkedFile(doc, refs); err != nil {
		return in, err
	}
	return in.publish(name, data, init)
}

func validID(id string) bool {
	return driver.SelectionValue(id) && !strings.ContainsAny(id, "/\x00\r\n")
}

var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// HTTP names are case-insensitive. Keep their original spelling for targeted
// edits, and ignore exact-key removals only while validating a patch.
func validHeaders(headers Fields, patch bool) bool {
	seen := make(map[string]bool, len(headers))
	for name, value := range headers {
		s, ok := value.(string)
		if !headerName.MatchString(name) || !ok || patch && !validReference(s) {
			return false
		}
		if patch && s == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// JSON edits contain []any and Fields. Direct callers may supply typed values.
// Reject null entries, which []string decoding would coerce to empty arguments.
func stringList(value any) []string {
	if ids, ok := value.([]string); ok {
		return ids
	}
	raw, _ := value.([]any)
	if raw == nil {
		return nil
	}
	ids := make([]string, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil
		}
		ids[i] = s
	}
	return ids
}

func modelEfforts(value any) map[string]string {
	if efforts, ok := value.(map[string]string); ok {
		return maps.Clone(efforts)
	}
	raw, _ := value.(Fields)
	if raw == nil || len(raw) > 128 {
		return nil
	}
	efforts := make(map[string]string, len(raw))
	for id, item := range raw {
		efforts[id], _ = item.(string)
	}
	return efforts
}

func (fields Fields) hasLocalCommandSettings() bool {
	_, args := fields["acp_args"]
	_, mode := fields["acp_mode"]
	return args || mode || fields["acp_profile"] == LocalCommandACPProfile
}

// A sparse edit may inherit the driver, profile, program and login. Never
// inherit permission_mode or HTTP settings into a local command.
func (fields Fields) validLocalCommandSettings(patch bool) bool {
	for key, want := range map[string]string{"driver": ACPDriver, "acp_profile": LocalCommandACPProfile, "auth_mode": "local"} {
		if value, present := fields[key]; (present || !patch) && value != want {
			return false
		}
	}
	if value, present := fields["executable"]; present || !patch {
		program, _ := value.(string)
		if !validOfficialExecutable(ACPDriver, program) {
			return false
		}
	}
	for _, key := range []string{"permission_mode", "type", "protocol", "options", "models"} {
		if _, present := fields[key]; present {
			return false
		}
	}
	if value, present := fields["acp_args"]; present && acpArgs(value) == nil {
		return false
	}
	if value, present := fields["acp_mode"]; present {
		mode, ok := value.(string)
		return ok && (patch && mode == "" || validACPMode(mode))
	}
	return true
}

// ValidProviderSettings checks launch and model settings in a declaration, view or sparse edit.
func (fields Fields) ValidProviderSettings(patch bool) bool {
	if v, set := fields["display_name"]; set {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	for _, key := range []string{"enabled", "usage_access"} {
		if v, set := fields[key]; set {
			if _, ok := v.(bool); !ok {
				return false
			}
		}
	}
	if fields.hasLocalCommandSettings() && !fields.validLocalCommandSettings(patch) {
		return false
	}
	value, listed := fields["model_ids"]
	efforts, configured := fields["model_efforts"]
	permission, requested := fields["permission_mode"]
	if requested {
		mode, _ := permission.(string)
		if !validPermissionMode(mode) {
			return false
		}
	}
	raw, set := fields["driver"]
	id, _ := raw.(string)
	p := Provider{Driver: id, ModelIDs: stringList(value)}
	p.ACPProfile, _ = fields["acp_profile"].(string)
	if !patch && !listed && p.ACPProfile == LocalCommandACPProfile {
		p.ModelIDs = []string{acpDefaultModelID}
	}
	if patch {
		if !set && (fields.hasLocalCommandSettings() || p.ACPProfile != "") {
			p.Driver = ACPDriver
		}
		// Only local-command can inherit model efforts on the ACP driver.
		if _, specified := fields["acp_profile"]; !specified && p.Driver == ACPDriver {
			p.ACPProfile = LocalCommandACPProfile
		}
	}
	if levels, present := fields["supported_efforts"]; present {
		values := supportedEffortFields(levels)
		if values == nil {
			return false
		}
		// A sparse edit or a management view need not include the Native
		// catalog. The decoder checks exact keys against the merged file.
		p.Protocol, _ = fields["protocol"].(string)
		p.Type, _ = fields["type"].(string)
		if !p.setSupportedEfforts(values, p.Driver != "" && (!patch || listed)) {
			return false
		}
	}
	if !listed && !configured && !requested {
		return true
	}
	if (set || !patch) && !officialDriver(id) {
		return false
	}
	for _, key := range []string{"type", "protocol", "options", "models"} {
		if _, http := fields[key]; http {
			return false
		}
	}
	p.ModelEfforts = modelEfforts(efforts)
	return (!listed || validOfficialModelIDs(p.ModelIDs)) && (!configured || p.validModelEfforts(patch))
}

func validPatch(fields Fields, kind string) bool {
	if fields == nil {
		return false
	}
	if kind == "headers" {
		return validHeaders(fields, true)
	}
	if kind == "provider" && !fields.ValidProviderSettings(true) {
		return false
	}
	for k, v := range fields {
		if kind == "provider" && (k == "display_name" || k == "enabled" || k == "usage_access" || k == "permission_mode" || k == "model_ids" || k == "model_efforts" || k == "supported_efforts" ||
			k == "acp_args" || k == "acp_mode") {
			continue
		}
		child, object := v.(Fields)
		if object {
			switch {
			case kind == "provider" && (k == "env" || k == "options" || k == "models"),
				kind == "options" && k == "headers", kind == "model" && k == "limit":
				if !validPatch(child, k) {
					return false
				}
			case kind == "models":
				if !driver.SelectionValue(k) || !validPatch(child, "model") {
					return false
				}
			default:
				return false
			}
			continue
		}
		s, isString := v.(string)
		if v == nil || isString && strings.Contains(s, "{file:") {
			return false
		}
		switch kind {
		case "provider":
			if !isString || !slices.Contains([]string{"driver", "executable", "acp_profile", "auth_mode", "protocol", "type"}, k) {
				return false
			}
			if k == "auth_mode" && s != "isolated" && s != "local" {
				return false
			}
		case "options":
			if !isString {
				return false
			}
			switch k {
			case "apiKey":
				if !validReference(s) {
					return false
				}
			case "baseURL", "completionPath":
				if _, redacted := displayURL(s); redacted {
					return false
				}
			case "responseFormat", "anthropicVersion":
			default:
				return false
			}
		case "env":
			if !isString || k != "LANG" && k != "LC_ALL" {
				return false
			}
		case "model":
			if !slices.Contains([]string{"name", "id", "temperature", "responseFormat", "maxTokens", "contextWindow",
				"nativeCompaction", "reasoningEffort", "imageInput", "imageOutput", "videoInput"}, k) {
				return false
			}
		case "limit":
			if k != "output" && k != "context" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Validate the final object, including every optional slot, without resolving
// credentials. This also allows a malformed field to be replaced in one edit.
func (in Inputs) checkedFile(doc Fields, refs *editReferences) (File, error) {
	return in.checkFile(doc, refs, nil)
}

func (in Inputs) checkFile(doc Fields, refs *editReferences, preview *budgetPreview) (File, error) {
	invalid := in.invalid
	f, err := decodeConfigFields("", in.config, doc)
	if err != nil {
		return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
	}
	if err := validateModelRoles(f); err != nil {
		return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
	}
	if err := f.parsePermissions(); err != nil {
		return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
	}
	for key, value := range doc {
		if value == nil && key != "chat" {
			return File{}, invalid(key)
		}
	}
	providers, _ := doc["provider"].(Fields)
	catalog := modelcatalog.LoadWithObserver(in.dir, in.observeCatalog)
	for id, p := range f.Provider {
		if !validID(id) {
			return File{}, invalid("provider", id)
		}
		// decodeOfficial enforces the disjoint official schema.
		if p.Driver != "" {
			continue
		}
		entry, _ := providers[id].(Fields)
		if err := validateHTTPShape(entry); err != nil {
			return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(atField(err, "provider", id)))
		}
		if err := validateHTTP(p, id, catalog, preview); err != nil {
			return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
		}
	}
	check := func(role, ref string) error {
		id, key, ok := driver.SplitModelRef(ref)
		if !ok {
			return ErrInvalid
		}
		p, found := f.Provider[id]
		if !found {
			if refs != nil && refs.deleted[id] {
				return ErrInUse
			}
			return ErrInvalid
		}
		if refs != nil {
			// Neither an alias nor an empty pass-through catalog can take
			// the place of a deleted entry still selected by a binding.
			original := refs.bound[role]
			if _, kept := p.Models[original.key]; original.ref == ref && !kept {
				return ErrInUse
			}
			// A new binding cannot revive a removed key via pass-through.
			_, exact := p.Models[key]
			_, alias := p.Models[ref]
			if !exact && !alias && (refs.deleted[ref] || refs.deleted[id+"/"+ref]) {
				return ErrInUse
			}
		}
		if role == RoleImage && !f.validImageTarget(ref) ||
			role == RoleCompact && p.Driver != "" || role != RoleMain && (p.Driver == ACPDriver || p.Driver == AntigravityDriver) {
			return ErrInvalid
		}
		if _, ok := lookupModel(p.Models, id, key); !ok {
			return ErrInvalid
		}
		return nil
	}
	if err := check(RoleMain, f.Model); err != nil {
		if err == ErrInvalid {
			return File{}, invalid("model")
		}
		return File{}, err
	}
	for role, ref := range f.Models {
		if _, ok := allowedModelRoles[role]; !ok {
			return File{}, invalid("models", role)
		}
		if ref == "" {
			continue
		}
		if err := check(role, ref); err != nil {
			if err == ErrInvalid {
				return File{}, invalid("models", role)
			}
			return File{}, err
		}
	}
	if f.Chat != nil {
		// An unexpanded search URL is checked on first successful load.
		deferredURL := false
		if f.Chat.WebSearchBackend() == WebSearchSearxNG {
			raw := strings.TrimSpace(f.Chat.Web.SearxNGURL)
			_, env := placeholder(raw, "env")
			_, file := placeholder(raw, "file")
			deferredURL = env || file
		}
		err := validateChatCommands(f.Chat.Commands, in.observeScan)
		if err == nil && !deferredURL {
			err = f.Chat.validateWeb()
		}
		if err != nil {
			return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
		}
	}
	if f.MCP != nil {
		if err := f.MCP.validate(); err != nil {
			return File{}, providerapi.WithFailure(ErrInvalid, in.invalidFields(err))
		}
	}
	return f, nil
}

func validateHTTPShape(entry Fields) error {
	// Go's JSON decoder accepts case aliases and null scalar fields. Neither
	// may bypass the exact-case credential and model boundaries.
	for k, v := range entry {
		switch k {
		case "display_name", "enabled", "usage_access", "supported_efforts": // Already validated against the exact model keys by decodeConfig.
		case "options":
			opts, ok := v.(Fields)
			if !ok {
				return atField(ErrInvalid, k)
			}
			for k, v := range opts {
				switch k {
				case "headers":
					headers, ok := v.(Fields)
					if !ok || !validHeaders(headers, false) {
						return atField(ErrInvalid, "options", k)
					}
				case "apiKey", "completionPath", "responseFormat", "anthropicVersion", "baseURL":
					if v == nil {
						return atField(ErrInvalid, "options", k)
					}
				default:
					return atField(ErrInvalid, "options", k)
				}
			}
		case "models":
			models, ok := v.(Fields)
			if !ok || !validPatch(models, "models") {
				return atField(ErrInvalid, k)
			}
			for key, raw := range models {
				if format, set := raw.(Fields)["responseFormat"]; set && format != "auto" && format != "json_object" && format != "json_schema" {
					return atField(ErrInvalid, k, key, "responseFormat")
				}
			}
		case "protocol":
			if v != ProtocolOpenAIChat && v != ProtocolOpenAIResponses && v != ProtocolAnthropicMessages && v != ProtocolGeminiGenerate {
				return atField(ErrInvalid, k)
			}
		case "type":
			if v == nil {
				return atField(ErrInvalid, k)
			}
		default:
			return atField(ErrInvalid, k)
		}
	}
	return nil
}

func validateHTTP(p Provider, id string, catalog modelcatalog.Catalog, preview *budgetPreview) error {
	if !validHTTPBase(p.Options.BaseURL, true) {
		return atField(ErrInvalid, "provider", id, "options", "baseURL")
	}
	if _, err := resolveProvider("", id, "default", p, Model{}, catalog); err != nil {
		return err
	}
	for key, m := range p.Models {
		resolved, err := resolveProvider("", id, key, p, m, catalog)
		if err != nil {
			return err
		}
		if preview != nil && preview.running == nil && preview.provider == id && preview.key == key {
			// Keep validating the literal declaration above. The same entry
			// can also be selected by a different, shorter API model ID.
			if preview.selected != key {
				resolved, err = resolveProvider("", id, preview.selected, p, m, catalog)
				if err != nil {
					continue
				}
			}
			preview.model = &resolved
		}
	}
	return nil
}
