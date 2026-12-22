package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type configCatalogHost interface {
	ConfigCatalog(ConfigCatalogParams) (ConfigCatalogResult, error)
}

type configManageHost interface {
	ConfigGet(ConfigGetParams) (ConfigGetResult, error)
	ConfigApply(ConfigApplyParams) (ConfigWriteResult, error)
	ConfigInit(ConfigInitParams) (ConfigWriteResult, error)
	CredentialSet(CredentialSetParams) (ConfigWriteResult, error)
	CredentialDelete(CredentialDeleteParams) (ConfigWriteResult, error)
}

// An editable view from a peer that ignored the request must not look like
// an empty registry. Ordinary reads must not expose the registry either.
type configGetReply struct {
	roles, mcp     bool
	budgetProvider string
	candidateModel string
}

// A prefixed lookup still names the selected model segment. Only the
// declaration key changes, never the default API ID checked in the reply.
func (p ConfigGetParams) ValidBudgetQuery() bool {
	if !p.IncludeBudget {
		return !p.IncludeCandidates && !p.PrefixedKey
	}
	if p.ProviderID == "" || p.ModelKey == "" || p.Roles || p.MCP {
		return false
	}
	return !p.PrefixedKey || driver.SelectionValue(p.ProviderID) && !strings.ContainsAny(p.ProviderID, "/\x00\r\n") && driver.SelectionValue(p.ModelKey)
}

func (p ConfigGetParams) configReply() configGetReply {
	want := configGetReply{roles: p.Roles, mcp: p.MCP}
	if p.IncludeBudget {
		want.budgetProvider = p.ProviderID
		if p.IncludeCandidates {
			want.candidateModel = p.ModelKey
		}
	}
	return want
}

func (p configGetReply) matches(value any) bool {
	r, ok := value.(ConfigGetResult)
	if ok && r.Config.Candidates != nil {
		if p.candidateModel == "" || r.Config.Model == nil || r.Config.Budget == nil {
			return false
		}
		wire := strings.TrimSpace(r.Config.Model.ID)
		if wire == "" {
			wire = p.candidateModel
		}
		for _, row := range r.Config.Candidates {
			if row.ProviderID != "" && row.ModelID != wire {
				return false
			}
		}
	}
	return ok && r.Config.MCPProbe == nil && (r.Config.Budget == nil || p.budgetProvider != "" && r.Config.Provider != nil && r.Config.Provider.ID == p.budgetProvider) &&
		(!(p.roles || p.mcp) || r.Config.Provider == nil && r.Config.Model == nil) &&
		(r.Config.MCP != nil) == (p.mcp && r.Config.State == "editable") &&
		(r.Config.Roles != nil) == (p.roles && r.Config.State == "editable")
}

func (s *PermissionRuleSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*s = PermissionRuleSummary{}
	if err != nil || o.decode(map[string]any{"sha256": &s.SHA256, "restricted": &s.Restricted},
		map[string]any{"denied_tools": &s.DeniedTools}) != nil ||
		o["denied_tools"] != nil && s.DeniedTools == "" || !s.Valid() {
		return driver.InvalidSelection
	}
	return nil
}

func (s PermissionRuleSummary) Valid() bool {
	if !driver.ValidProfileRevision(s.SHA256) {
		return false
	}
	if s.DeniedTools == "" {
		return true
	}
	last := ""
	for name := range strings.SplitSeq(s.DeniedTools, ",") {
		if !s.Restricted || name <= last {
			return false
		}
		switch name {
		case "read", "write", "edit", "glob", "grep", "shell", "mcp", "task", "list_models", "ask_user",
			"skills_list", "skill_view", "web_search", "web_extract", "generate_image", "recall_context", "task_notebook":
			last = name
		default:
			return false
		}
	}
	return true
}

func modelRuleMethod(method string) bool {
	return method == ModelRuleGet || method == ModelRulePreview || method == ModelRuleSave
}

func configMethod(method string) bool {
	switch method {
	case ConfigCatalog, ConfigGet, ConfigApply, ConfigInit, CredentialSet, CredentialDelete, MCPProbe:
		return true
	}
	return modelRuleMethod(method)
}

var errConfigParams = errors.New("localipc: invalid configuration parameters")

// Check the actual declaration, including sparse edits and values frozen as
// json.RawMessage by coreclient for idempotent receipt recovery.
func configStringField(fields providerconfig.Fields, key string) string {
	if raw, ok := fields[key].(json.RawMessage); ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		return value
	}
	value, _ := fields[key].(string)
	return value
}

func allowsLocalCommand(capabilities []string) bool {
	return slices.Contains(capabilities, GroupProfiles)
}

func localCommandFields(fields providerconfig.Fields) bool {
	_, args := fields["acp_args"]
	_, mode := fields["acp_mode"]
	if args || mode || configStringField(fields, "acp_profile") == providerconfig.LocalCommandACPProfile {
		return true
	}
	// Only local-command supports effort settings on the ACP driver.
	_, levels := fields["supported_efforts"]
	_, prefs := fields["model_efforts"]
	return (levels || prefs) && configStringField(fields, "driver") == providerconfig.ACPDriver
}

type configGrants struct{ local, official, efforts bool }

func availableConfigGrants(capabilities []string, method string) configGrants {
	local := allowsLocalCommand(capabilities)
	field := "ops.fields.model_efforts"
	if method == ConfigInit {
		field = "provider.fields.model_efforts"
	}
	return configGrants{local: local, official: allowsField(capabilities, method, field), efforts: local}
}

// Both writes already require profiles. An explicit official declaration
// requires inspection. For sparse edits only Core can resolve the saved
// provider, so bind the receipt to the grants it was allowed to use.
func configWriteGrants(params any, available configGrants) (used configGrants) {
	check := func(fields providerconfig.Fields, patch bool) {
		if _, present := fields["model_efforts"]; !present || localCommandFields(fields) {
			return
		}
		if patch && configStringField(fields, "driver") == "" {
			used.official = used.official || available.official
			used.efforts = available.local && available.efforts
			return
		}
		used.official = true
	}
	switch p := params.(type) {
	case ConfigInitParams:
		check(p.Provider.Fields, false)
	case ConfigApplyParams:
		used.local = available.local
		for _, op := range p.Ops {
			if op.Op == "put_provider" {
				check(op.Fields, true)
			}
		}
	}
	return used
}

func (p ProfileSaveParams) usesOfficialAuth() bool {
	return usesAntigravity(p.Profile)
}

func (p PrepareHandoffParams) usesOfficialAuth() bool {
	return p.Driver == providerconfig.AntigravityDriver
}

func (p StartTurnParams) usesOfficialAuth() bool {
	return p.Driver != nil && *p.Driver == providerconfig.AntigravityDriver
}

// MayUseAntigravity includes an opaque template or a text continuation whose
// effective backend is only known to Core.
func (p StartTurnParams) MayUseAntigravity() bool {
	return p.usesOfficialAuth() || p.Driver == nil && (p.ProfileRef != nil || p.SessionID != nil && p.Handoff == nil)
}

func (h HelloAck) SupportsAntigravity() bool { return h.Mode == ModePersistent }

func lacksOfficialAuth(h HelloAck, params any) bool {
	switch p := params.(type) {
	case *ConfigInitParams:
		return lacksOfficialAuth(h, *p)
	case *ConfigApplyParams:
		return lacksOfficialAuth(h, *p)
	case ConfigInitParams, ConfigApplyParams:
		method := ConfigInit
		if _, patch := p.(ConfigApplyParams); patch {
			method = ConfigApply
		}
		available := availableConfigGrants(h.Capabilities, method)
		return !available.local || configWriteGrants(p, available).official && !available.official
	case ConfigGetResult:
		v := p.Config.Provider
		return v != nil && (v.ACPProfile == providerconfig.LocalCommandACPProfile || v.ACPArgs != nil || v.ACPMode != "") && !allowsLocalCommand(h.Capabilities)
	case ACPInspectResult:
		return !h.Supports(GroupInspection)
	case interface{ usesOfficialAuth() bool }:
		return !h.SupportsAntigravity() && p.usesOfficialAuth()
	}
	return false
}

func (c *serverConn) dispatchConfig(ctx context.Context, req Request) error {
	params, err := decodeConfigParams(req.Method, req.Params.(json.RawMessage))
	if err != nil {
		return errConfigParams
	}
	if modelRuleMethod(req.Method) {
		return c.dispatchModelRule(req, params)
	}
	if lacksOfficialAuth(c.ack, params) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	switch p := params.(type) {
	case MCPProbeParams:
		c.readCommand(req.RequestID, func() (any, error) {
			r, err := c.server.host.(mcpProbeHost).MCPProbe(ctx, p)
			if err == nil && !p.matches(r) {
				return nil, CommandError("invalid_result")
			}
			return r, err
		})
	case ConfigCatalogParams:
		p.Continuity = c.continuity
		c.readCommand(req.RequestID, func() (any, error) {
			r, err := c.server.catalog.ConfigCatalog(p)
			if err == nil && !r.matchesContinuity(p.Continuity) {
				return nil, CommandError(CodeInvalidResult)
			}
			return r, err
		})
	case ConfigGetParams:
		c.readCommand(req.RequestID, func() (any, error) {
			r, err := c.server.manage.ConfigGet(p)
			if err == nil && !p.configReply().matches(r) {
				return nil, CommandError("invalid_result")
			}
			return r, err
		})
	default:
		if edit, ok := params.(ConfigApplyParams); ok {
			available := availableConfigGrants(c.capabilities, req.Method)
			edit.NoLocalCommand = !available.local
			edit.NoOfficialModels = !available.official
			edit.NoTurnEffort = !available.efforts
			params = edit
		}
		req.Params = params
		c.writeCommand(req)
	}
	return nil
}

func decodeConfigParams(method string, raw json.RawMessage) (any, error) {
	fields, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) {
		return nil, errConfigParams
	}
	switch method {
	case MCPProbe:
		var p MCPProbeParams
		if fields.decode(map[string]any{"server_id": &p.ServerID, "expected_revision": &p.ExpectedRevision, "workspace": &p.Workspace}, nil) != nil || !p.Valid() {
			return nil, errConfigParams
		}
		return p, nil
	case ModelRuleGet:
		return decodeRuleTarget(raw)
	case ModelRulePreview:
		return decodeRuleDraft(raw)
	case ModelRuleSave:
		var p ModelRuleSaveParams
		var draft json.RawMessage
		if fields.decode(map[string]any{"draft": &draft, "preview_revision": &p.PreviewRevision}, nil) != nil || !driver.ValidProfileRevision(p.PreviewRevision) {
			return nil, errConfigParams
		}
		p.Draft, err = decodeRuleDraft(draft)
		return p, err
	case ConfigCatalog:
		var p ConfigCatalogParams
		if err := fields.decode(map[string]any{"view": &p.View}, map[string]any{"cursor": &p.Cursor}); err != nil ||
			p.View != "saved" && p.View != "running" || fields["cursor"] != nil && p.Cursor == "" {
			return nil, errConfigParams
		}
		return p, nil
	case ConfigGet:
		var p ConfigGetParams
		if fields["mcp"] != nil {
			if fields.decode(map[string]any{"mcp": &p.MCP}, nil) != nil || !p.MCP {
				return nil, errConfigParams
			}
			return p, nil
		}
		if fields["roles"] != nil {
			if fields.decode(map[string]any{"roles": &p.Roles}, nil) != nil || !p.Roles {
				return nil, errConfigParams
			}
			return p, nil
		}
		if err := fields.decode(nil, map[string]any{"provider_id": &p.ProviderID, "model_key": &p.ModelKey,
			"include_budget": &p.IncludeBudget, "include_candidates": &p.IncludeCandidates, "prefixed_key": &p.PrefixedKey}); err != nil ||
			!p.ValidBudgetQuery() || fields["prefixed_key"] != nil && !p.PrefixedKey ||
			fields["include_candidates"] != nil && !p.IncludeBudget ||
			fields["include_budget"] != nil && p.ModelKey == "" ||
			fields["provider_id"] != nil && p.ProviderID == "" || fields["model_key"] != nil && (p.ModelKey == "" || p.ProviderID == "") {
			return nil, errConfigParams
		}
		return p, nil
	}
	var rev string
	if err := fields.take("expected_revision", &rev); err != nil || rev == "" {
		return nil, errConfigParams
	}
	switch method {
	case ConfigInit:
		var raw json.RawMessage
		p := ConfigInitParams{ExpectedRevision: rev}
		if err := fields.decode(map[string]any{"provider": &raw, "main": &p.Main}, nil); err != nil {
			return nil, errConfigParams
		}
		provider, err := parseObject(raw)
		if err != nil || provider.decode(map[string]any{"id": &p.Provider.ID, "fields": &p.Provider.Fields}, nil) != nil ||
			!p.Provider.Fields.ValidProviderSettings(false) {
			return nil, errConfigParams
		}
		return p, nil
	case ConfigApply:
		var raw []json.RawMessage
		if fields.decode(map[string]any{"ops": &raw}, nil) != nil || len(raw) == 0 {
			return nil, errConfigParams
		}
		p := ConfigApplyParams{ExpectedRevision: rev, Ops: make([]providerconfig.Operation, len(raw))}
		for i, b := range raw {
			o, err := parseObject(b)
			op := &p.Ops[i]
			if err != nil || o.take("op", &op.Op) != nil {
				return nil, errConfigParams
			}
			args := map[string]any{}
			switch op.Op {
			case "set_mcp", "set_permissions":
				args["fields"] = &op.Fields
			case "put_mcp_server", "delete_mcp_server":
				args["server_id"] = &op.ServerID
				if op.Op == "put_mcp_server" {
					args["fields"] = &op.Fields
				}
			case "add_role":
				if len(raw) != 1 {
					return nil, errConfigParams
				}
				args["role"] = &op.Role
			case "put_provider", "delete_provider", "put_model", "delete_model":
				args["provider_id"] = &op.ProviderID
				if strings.HasSuffix(op.Op, "_model") {
					args["model_key"] = &op.ModelKey
				}
				if strings.HasPrefix(op.Op, "put_") {
					args["fields"] = &op.Fields
				}
			case "set_binding":
				args["slot"], args["ref"] = &op.Slot, &op.Ref
			default:
				return nil, errConfigParams
			}
			if o.decode(args, nil) != nil || op.Op == "add_role" && !providerconfig.ValidCustomRole(op.Role) ||
				op.Op == "set_permissions" && !op.ValidPermissionPatch() {
				return nil, errConfigParams
			}
			_, listed := op.Fields["model_ids"]
			_, efforts := op.Fields["model_efforts"]
			_, supported := op.Fields["supported_efforts"]
			_, permission := op.Fields["permission_mode"]
			if (op.Op == "put_provider" || listed || efforts || supported || permission || localCommandFields(op.Fields)) && (op.Op != "put_provider" || !op.Fields.ValidProviderSettings(true)) {
				return nil, errConfigParams
			}
		}
		return p, nil
	case CredentialSet, CredentialDelete:
		var raw json.RawMessage
		var target providerconfig.CredentialTarget
		var key, value string
		args := map[string]any{"target": &raw, "key": &key}
		if method == CredentialSet {
			args["value"] = &value
		}
		if fields.decode(args, nil) != nil {
			return nil, errConfigParams
		}
		o, err := parseObject(raw)
		if err != nil || o.decode(map[string]any{"provider_id": &target.ProviderID, "field": &target.Field}, map[string]any{"header": &target.Header}) != nil ||
			(target.Field == "headers") != (o["header"] != nil) {
			return nil, errConfigParams
		}
		if method == CredentialSet {
			return CredentialSetParams{rev, target, key, value}, nil
		}
		return CredentialDeleteParams{rev, target, key}, nil
	}
	return nil, errConfigParams
}

func checkConfigParams(method string, params any) error {
	switch method {
	case MCPProbe:
		return checkTypedRequestParams(params, func(p MCPProbeParams) error { return checkFrameStrings(p.ServerID, p.ExpectedRevision, p.Workspace) })
	case ModelRuleGet:
		return checkTypedRequestParams(params, checkRuleTarget)
	case ModelRulePreview:
		return checkTypedRequestParams(params, checkRuleDraft)
	case ModelRuleSave:
		return checkTypedRequestParams(params, func(p ModelRuleSaveParams) error {
			if err := checkRuleDraft(p.Draft); err != nil {
				return err
			}
			return checkFrameStrings(p.PreviewRevision)
		})
	case ConfigCatalog:
		return checkTypedRequestParams(params, func(p ConfigCatalogParams) error { return checkFrameStrings(p.View, p.Cursor) })
	case ConfigGet:
		return checkTypedRequestParams(params, func(p ConfigGetParams) error { return checkFrameStrings(p.ProviderID, p.ModelKey) })
	case ConfigInit:
		return checkTypedRequestParams(params, func(p ConfigInitParams) error { return checkFrameStrings(p.ExpectedRevision, p.Main, p.Provider.ID) })
	case ConfigApply:
		return checkTypedRequestParams(params, func(p ConfigApplyParams) error {
			for _, op := range p.Ops {
				if err := checkFrameStrings(op.Op, op.Slot, op.ProviderID, op.ModelKey, op.Role, op.ServerID); err != nil {
					return err
				}
				if op.Ref != nil && checkFrameStrings(*op.Ref) != nil {
					return errFrameUTF8
				}
			}
			return checkFrameStrings(p.ExpectedRevision)
		})
	case CredentialSet:
		return checkTypedRequestParams(params, func(p CredentialSetParams) error {
			return checkFrameStrings(p.ExpectedRevision, p.Target.ProviderID, p.Target.Field, p.Target.Header, p.Key, p.Value)
		})
	case CredentialDelete:
		return checkTypedRequestParams(params, func(p CredentialDeleteParams) error {
			return checkFrameStrings(p.ExpectedRevision, p.Target.ProviderID, p.Target.Field, p.Target.Header, p.Key)
		})
	}
	return errConfigParams
}

func decodeConfigResult(o object, frameBytes int) (any, error) {
	if len(o) != 1 {
		return nil, errConfigParams
	}
	if raw, ok := o["config_write"]; ok {
		if frameBytes > maxReceiptBytes {
			return nil, ErrFrameSize
		}
		fields, err := parseObject(raw)
		var r ConfigWriteResult
		if err != nil || fields.decode(map[string]any{"saved_revision": &r.ConfigWrite.SavedRevision, "restart_required": &r.ConfigWrite.RestartRequired}, nil) != nil ||
			r.ConfigWrite.SavedRevision == "" {
			return nil, errConfigParams
		}
		return r, nil
	}
	if raw, ok := o["catalog"]; ok {
		var r ConfigCatalogResult
		if err := strictConfigResult(raw, &r.Catalog); err != nil {
			return nil, err
		}
		p := r.Catalog
		if (p.View != "saved" || p.Basis != "saved") && (p.View != "running" || p.Basis != "running" && p.Basis != "prospective") || p.Items == nil {
			return nil, errConfigParams
		}
		for _, item := range p.Items {
			if item.Efforts == nil {
				continue
			}
			if item.Model == "" || (item.Driver != driver.NativeID && !providerconfig.OfficialEffortDriver(item.Driver) && item.Driver != providerconfig.ACPDriver) ||
				providerconfig.OfficialEffortDriver(item.Driver) && len(item.Efforts) > providerconfig.MaxOfficialEfforts {
				return nil, errConfigParams
			}
			seen := make(map[string]bool, len(item.Efforts))
			for _, level := range item.Efforts {
				if level == "" || seen[level] || !strings.HasPrefix(item.Model, item.ProviderID+"/") ||
					!(CandidateStep{Driver: item.Driver, Model: item.Model, Effort: level}).ValidTurnTarget() {
					return nil, errConfigParams
				}
				seen[level] = true
			}
		}
		return r, nil
	}
	var r ConfigGetResult
	if err := strictConfigResult(o["config"], &r.Config); err != nil {
		return nil, err
	}
	if r.Config.SavedRevision == "" || !slices.Contains([]string{"missing", "editable", "invalid"}, r.Config.State) {
		return nil, errConfigParams
	}
	if v := r.Config; v.Budget != nil && (v.State != "editable" || v.Failure != nil || v.Diagnostic != nil || v.RestartRequired || v.Model == nil ||
		v.Provider == nil || !v.Provider.Enabled || v.Provider.Driver != "" || v.Provider.Options == nil ||
		v.RuntimeRevision != nil && *v.RuntimeRevision != v.SavedRevision) {
		return nil, errConfigParams
	}
	if f := r.Config.Failure; f != nil {
		d := r.Config.Diagnostic
		switch r.Config.State {
		case "invalid":
			if d == nil || f.File != d.File || f.Offset != d.Offset || f.Code != d.Code || f.Stage != "parse" ||
				r.Config.ActiveFile == nil || f.File != "env" && f.File != *r.Config.ActiveFile {
				return nil, errConfigParams
			}
		case "editable":
			if d != nil || f.Code != "credential_missing" || r.Config.ActiveFile == nil || f.File != *r.Config.ActiveFile {
				return nil, errConfigParams
			}
		default:
			return nil, errConfigParams
		}
	}
	if r.Config.Roles != nil && (r.Config.State != "editable" || r.Config.Provider != nil || r.Config.Model != nil || !slices.IsSorted(r.Config.Roles)) {
		return nil, errConfigParams
	}
	if !r.Config.validMCP() || !r.Config.validCandidates() {
		return nil, errConfigParams
	}
	return r, nil
}

func strictConfigResult(raw []byte, value any) error {
	var fields providerconfig.Fields
	if json.Unmarshal(raw, &fields) != nil || !pairedSurrogates(raw) {
		return errConfigParams
	}
	if _, ok := value.(*CatalogPage); ok {
		items, _ := fields["items"].([]any)
		for _, item := range items {
			row, _ := item.(providerconfig.Fields)
			for name, levels := range row {
				switch strings.ToLower(name) {
				case "display_name", "enabled", "usage_access", "capabilities":
					if levels == nil || name != strings.ToLower(name) {
						return errConfigParams
					}
				}
				if strings.EqualFold(name, "efforts") && (name != "efforts" || levels == nil) {
					return errConfigParams
				}
			}
		}
	}
	if _, ok := value.(*ConfigView); ok {
		if _, err := parseObject(raw); err != nil {
			return errConfigParams
		}
		if b, present := fields["budget"]; present && b == nil {
			return errConfigParams
		}
		if rows, present := fields["candidates"]; present && rows == nil {
			return errConfigParams
		}
		if v, present := fields["permission_rules"]; present {
			encoded, _ := json.Marshal(v)
			if fields["state"] != "editable" || new(PermissionRuleSummary).UnmarshalJSON(encoded) != nil {
				return errConfigParams
			}
		}
		if f, present := fields["failure"]; present && f == nil {
			return errConfigParams
		}
		provider, _ := fields["provider"].(providerconfig.Fields)
		// The typed decoder accepts case aliases. Keep the view and provider
		// fields exact without folding the user-defined IDs inside them.
		for _, object := range []providerconfig.Fields{fields, provider} {
			for name := range object {
				if strings.ToLower(name) != name {
					return errConfigParams
				}
			}
		}
		_, listed := provider["model_ids"]
		_, efforts := provider["model_efforts"]
		_, permission := provider["permission_mode"]
		if !provider.ValidProviderSettings(false) || (listed || efforts || permission || localCommandFields(provider)) && fields["model"] != nil {
			return errConfigParams
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil {
		return errConfigParams
	}
	return nil
}
