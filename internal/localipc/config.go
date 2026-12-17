package localipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	ConfigCatalog     = "config_catalog"
	ConfigManage      = "config_manage"
	OfficialLocalAuth = "official_local_auth"
	ACPLocalCommand   = "acp_local_command"
	ConfigGet         = "config_get"
	ConfigApply       = "config_apply"
	ConfigInit        = "config_init"
	CredentialSet     = "credential_set"
	CredentialDelete  = "credential_delete"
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

type ConfigCatalogParams struct {
	View   string `json:"view"`
	Cursor string `json:"cursor,omitempty"`
}

type ConfigGetParams struct {
	ProviderID string `json:"provider_id,omitempty"`
	ModelKey   string `json:"model_key,omitempty"`
	Roles      bool   `json:"roles,omitempty"`
}

// An editable view from a peer that ignored the request must not look like
// an empty registry. Ordinary reads must not expose the registry either.
type configGetReply struct{ roles bool }

func (p ConfigGetParams) configReply() configGetReply { return configGetReply{roles: p.Roles} }

func (p configGetReply) matches(value any) bool {
	r, ok := value.(ConfigGetResult)
	return ok && (!p.roles || r.Config.Provider == nil && r.Config.Model == nil) &&
		(r.Config.Roles != nil) == (p.roles && r.Config.State == "editable")
}

type ConfigApplyParams struct {
	ExpectedRevision string                     `json:"expected_revision"`
	Ops              []providerconfig.Operation `json:"ops"`
	// Sparse edits can inherit the profile. Core checks the saved declaration
	// under its revision lock using only these connection-derived restrictions.
	NoLocalCommand   bool `json:"-"`
	NoOfficialModels bool `json:"-"`
	NoTurnEffort     bool `json:"-"`
}

type ConfigInitParams struct {
	ExpectedRevision string                     `json:"expected_revision"`
	Provider         providerconfig.NewProvider `json:"provider"`
	Main             string                     `json:"main"`
}

type CredentialSetParams struct {
	ExpectedRevision string                          `json:"expected_revision"`
	Target           providerconfig.CredentialTarget `json:"target"`
	Key              string                          `json:"key"`
	Value            string                          `json:"value"`
}

type CredentialDeleteParams struct {
	ExpectedRevision string                          `json:"expected_revision"`
	Target           providerconfig.CredentialTarget `json:"target"`
	Key              string                          `json:"key"`
}

type ConfigCatalogResult struct {
	Catalog CatalogPage `json:"catalog"`
}

type CatalogPage struct {
	View       string            `json:"view"`
	Basis      string            `json:"basis"`
	Main       string            `json:"main"`
	Models     map[string]string `json:"models,omitempty"`
	Items      []CatalogItem     `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type CatalogItem struct {
	DisplayName  string              `json:"display_name"`
	Enabled      bool                `json:"enabled"`
	UsageAccess  bool                `json:"usage_access"`
	ProviderID   string              `json:"provider_id"`
	Driver       string              `json:"driver"`
	Model        string              `json:"model,omitempty"`
	Name         string              `json:"name,omitempty"`
	Efforts      []string            `json:"efforts,omitempty"`
	Manual       bool                `json:"manual"`
	Capabilities CatalogCapabilities `json:"capabilities"`
}

type CatalogCapabilities struct {
	Root      Capability `json:"root"`
	Plan      Capability `json:"plan"`
	Explore   Capability `json:"explore"`
	Child     Capability `json:"child"`
	HostTasks Capability `json:"host_tasks"`
	Worktree  Capability `json:"worktree"`
	Web       Capability `json:"web"`
	Resume    Capability `json:"resume"`
	Handoff   Capability `json:"handoff"`
}

type Capability struct {
	State      string   `json:"state"`
	Reason     string   `json:"reason"`
	Conditions []string `json:"conditions,omitempty"`
}

type ConfigGetResult struct {
	Config ConfigView `json:"config"`
}

type ConfigView struct {
	providerconfig.Inspection
	ActiveFile      *string `json:"active_file"`
	SavedRevision   string  `json:"saved_revision"`
	RuntimeRevision *string `json:"runtime_revision"`
	RestartRequired bool    `json:"restart_required"`
}

type ConfigWriteResult struct {
	ConfigWrite ConfigWriteReceipt `json:"config_write"`
}

type ConfigWriteReceipt struct {
	SavedRevision   string `json:"saved_revision"`
	RestartRequired bool   `json:"restart_required"`
}

func configCapability(method string) string {
	switch method {
	case ModelRuleGet, ModelRulePreview, ModelRuleSave:
		return ModelRules
	case ConfigCatalog:
		return ConfigCatalog
	case ConfigGet, ConfigApply, ConfigInit, CredentialSet, CredentialDelete:
		return ConfigManage
	}
	return ""
}

func (h HelloAck) supportsConfig(capability string) bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, capability)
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
	return slices.Contains(capabilities, ConfigManage) && slices.Contains(capabilities, OfficialLocalAuth) &&
		slices.Contains(capabilities, ACPLocalCommand)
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

func lacksProviderAccess(capabilities []string, fields providerconfig.Fields, patch bool) bool {
	if localCommandFields(fields) {
		return !allowsLocalCommand(capabilities)
	}
	id := configStringField(fields, "driver")
	if _, present := fields["model_efforts"]; present && !allowsInspection(capabilities, OfficialModelsDiscover) {
		// An omitted profile can still refer to a local command. Resolve
		// the actual backend before merging each edit, inside Core.
		return !patch || id != "" || !allowsLocalCommand(capabilities) || !slices.Contains(capabilities, TurnEffort)
	}
	_, auth := fields["auth_mode"]
	_, permission := fields["permission_mode"]
	_, models := fields["model_ids"]
	return (auth || permission || models || id == providerconfig.AntigravityDriver) && !slices.Contains(capabilities, OfficialLocalAuth)
}

func (p ConfigInitParams) lacksProviderAccess(capabilities []string) bool {
	return lacksProviderAccess(capabilities, p.Provider.Fields, false)
}

func (p ConfigApplyParams) lacksProviderAccess(capabilities []string) bool {
	return slices.ContainsFunc(p.Ops, func(op providerconfig.Operation) bool {
		return op.Op == "put_provider" && lacksProviderAccess(capabilities, op.Fields, true)
	})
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

func (h HelloAck) SupportsAntigravity() bool {
	return h.supportsTurnSelection() && h.supportsConfig(OfficialLocalAuth)
}

func (p StartTurnParams) usesTurnEffort() bool      { return p.Effort != nil }
func (p PrepareHandoffParams) usesTurnEffort() bool { return p.Effort != nil }

func configUsesTurnEffort(fields providerconfig.Fields) bool {
	_, levels := fields["supported_efforts"]
	_, prefs := fields["model_efforts"]
	return levels || prefs && localCommandFields(fields)
}

func (p ConfigInitParams) usesTurnEffort() bool {
	return configUsesTurnEffort(p.Provider.Fields)
}

func (p ConfigApplyParams) usesTurnEffort() bool {
	return slices.ContainsFunc(p.Ops, func(op providerconfig.Operation) bool {
		return configUsesTurnEffort(op.Fields)
	})
}

// Enforce the extra capability on requests (including frozen retries) and
// reject unsolicited fields on replies. Base command capabilities still apply.
func lacksTurnEffort(capabilities []string, params any) bool {
	if slices.Contains(capabilities, TurnEffort) {
		return false
	}
	switch p := params.(type) {
	case interface{ usesTurnEffort() bool }:
		return p.usesTurnEffort()
	case ConfigCatalogResult:
		return slices.ContainsFunc(p.Catalog.Items, func(item CatalogItem) bool { return item.Efforts != nil })
	case ConfigGetResult:
		v := p.Config.Provider
		return v != nil && (v.SupportedEfforts != nil || v.ACPProfile == providerconfig.LocalCommandACPProfile && v.ModelEfforts != nil)
	case RootViewResult:
		return p.RootView.Effort != "" || p.RootView.EffortLocked != nil
	}
	return false
}

func lacksOfficialAuth(capabilities []string, params any) bool {
	switch p := params.(type) {
	case interface{ lacksProviderAccess([]string) bool }:
		return p.lacksProviderAccess(capabilities)
	case ConfigGetResult:
		v := p.Config.Provider
		return v != nil && (v.ACPProfile == providerconfig.LocalCommandACPProfile || v.ACPArgs != nil || v.ACPMode != "") && !allowsLocalCommand(capabilities)
	case ACPInspectResult:
		return !allowsInspection(capabilities, ACPInspect)
	}
	p, ok := params.(interface{ usesOfficialAuth() bool })
	return ok && !slices.Contains(capabilities, OfficialLocalAuth) && p.usesOfficialAuth()
}

func (c *serverConn) dispatchConfig(req Request, capability string) error {
	if capability == ConfigCatalog && !c.catalog || capability == ConfigManage && !c.manage ||
		capability == ModelRules && !slices.Contains(c.capabilities, ModelRules) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	params, err := decodeConfigParams(req.Method, req.Params.(json.RawMessage))
	if err != nil {
		return errConfigParams
	}
	if capability == ModelRules {
		return c.dispatchModelRule(req, params)
	}
	if lacksOfficialAuth(c.capabilities, params) || lacksTurnEffort(c.capabilities, params) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	switch p := params.(type) {
	case ConfigCatalogParams:
		c.readCommand(req.RequestID, func() (any, error) {
			r, err := c.server.catalog.ConfigCatalog(p)
			if lacksTurnEffort(c.capabilities, r) {
				r.Catalog.Items = slices.Clone(r.Catalog.Items)
				for i := range r.Catalog.Items {
					r.Catalog.Items[i].Efforts = nil
				}
			}
			return r, err
		})
	case ConfigGetParams:
		c.readCommand(req.RequestID, func() (any, error) {
			r, err := c.server.manage.ConfigGet(p)
			if err == nil && !p.configReply().matches(r) {
				return nil, CommandError("invalid_result")
			}
			if lacksOfficialAuth(c.capabilities, r) {
				return nil, CommandError("unsupported_command")
			}
			if lacksTurnEffort(c.capabilities, r) {
				provider := *r.Config.Provider
				provider.SupportedEfforts = nil
				if provider.ACPProfile == providerconfig.LocalCommandACPProfile {
					provider.ModelEfforts = nil
				}
				r.Config.Provider = &provider
			}
			return r, err
		})
	default:
		if edit, ok := params.(ConfigApplyParams); ok {
			edit.NoLocalCommand = !allowsLocalCommand(c.capabilities)
			edit.NoOfficialModels = !allowsInspection(c.capabilities, OfficialModelsDiscover)
			edit.NoTurnEffort = !slices.Contains(c.capabilities, TurnEffort)
			params = edit
		}
		req.Params = params
		r, code := c.server.registerWrite(req)
		if code != "" {
			c.reply(errorReply(req.RequestID, code))
		} else {
			c.waitReply(r)
		}
	}
	return nil
}

func decodeConfigParams(method string, raw json.RawMessage) (any, error) {
	fields, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) {
		return nil, errConfigParams
	}
	switch method {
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
		if fields["roles"] != nil {
			if fields.decode(map[string]any{"roles": &p.Roles}, nil) != nil || !p.Roles {
				return nil, errConfigParams
			}
			return p, nil
		}
		if err := fields.decode(nil, map[string]any{"provider_id": &p.ProviderID, "model_key": &p.ModelKey}); err != nil ||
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
			if o.decode(args, nil) != nil || op.Op == "add_role" && !providerconfig.ValidCustomRole(op.Role) {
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
				if err := checkFrameStrings(op.Op, op.Slot, op.ProviderID, op.ModelKey, op.Role); err != nil {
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
			if item.Model == "" || (item.Driver != driver.NativeID && item.Driver != providerconfig.CodexDriver && item.Driver != providerconfig.ClaudeDriver && item.Driver != providerconfig.ACPDriver) {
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
				case "display_name", "enabled", "usage_access":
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
