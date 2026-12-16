package localipc

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	ModelRules       = "model_rules"
	ModelRuleGet     = "model_rule_get"
	ModelRulePreview = "model_rule_preview"
	ModelRuleSave    = "model_rule_save"
)

type modelRulesHost interface {
	ModelRuleGet(ModelRuleTarget) (ModelRuleGetResult, error)
	ModelRulePreview(ModelRuleDraft) (ModelRulePreviewResult, error)
	ModelRuleSave(ModelRuleSaveParams) (ModelRuleSaveResult, error)
}

type ModelRuleTarget struct {
	Scope     driver.Scope `json:"scope"`
	Workspace string       `json:"workspace,omitempty"`
	Model     string       `json:"model"`
}

type ModelRuleDraft struct {
	PromptLanguage      promptlang.Language `json:"prompt_language,omitempty"`
	Target              ModelRuleTarget     `json:"target"`
	ExpectedRevision    string              `json:"expected_revision"`
	Text                string              `json:"text"`
	ProfileRef          *driver.ProfileRef  `json:"profile_ref,omitempty"`
	NoProfileCandidates bool                `json:"-"`
	NoAntigravity       bool                `json:"-"`
}

type ModelRuleSaveParams struct {
	Draft           ModelRuleDraft `json:"draft"`
	PreviewRevision string         `json:"preview_revision"`
}

type ModelRuleGetResult struct {
	Rule ModelRuleView `json:"model_rule"`
}

type ModelRuleView struct {
	Scope    driver.Scope `json:"scope"`
	Model    string       `json:"model"`
	Driver   string       `json:"driver"`
	Revision string       `json:"revision"`
	Text     string       `json:"text"`
	Mapped   bool         `json:"mapped"`
	Shared   bool         `json:"shared"`
}

type ModelRulePreviewResult struct {
	Preview ModelRuleSummary `json:"model_rule_preview"`
}

// Intentionally excludes the assembled text and any claim of actual delivery.
type ModelRuleSummary struct {
	ExpectedRevision   string                `json:"expected_revision"`
	PreviewRevision    string                `json:"preview_revision"`
	Role               string                `json:"role"`
	Sources            []driver.RuleSource   `json:"sources"`
	Overrides          []driver.RuleOverride `json:"overrides"`
	Truncated          bool                  `json:"truncated"`
	Bytes              int                   `json:"bytes"`
	SHA256             string                `json:"sha256"`
	Warning            bool                  `json:"warning"`
	EmptyRulesRequired bool                  `json:"empty_rules_required"`
	Blocked            bool                  `json:"blocked"`
}

type ModelRuleSaveResult struct {
	Receipt ModelRuleReceipt `json:"model_rule_saved"`
}

type ModelRuleReceipt struct {
	PreviewRevision string `json:"preview_revision"`
	Revision        string `json:"revision"`
}

func decodeRuleTarget(raw json.RawMessage) (ModelRuleTarget, error) {
	var p ModelRuleTarget
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"scope": &p.Scope, "model": &p.Model}, map[string]any{"workspace": &p.Workspace}) != nil ||
		p.Scope != driver.GlobalScope && p.Scope != driver.ProjectScope ||
		(p.Scope == driver.ProjectScope || o["workspace"] != nil) && strings.TrimSpace(p.Workspace) == "" ||
		strings.ContainsRune(p.Workspace, 0) {
		return p, errConfigParams
	}
	if _, _, ok := driver.SplitModelRef(p.Model); !ok {
		return p, errConfigParams
	}
	return p, nil
}

func decodeRuleDraft(raw json.RawMessage) (ModelRuleDraft, error) {
	var p ModelRuleDraft
	var target json.RawMessage
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"target": &target, "expected_revision": &p.ExpectedRevision, "text": &p.Text},
		map[string]any{"profile_ref": &p.ProfileRef, "prompt_language": &p.PromptLanguage}) != nil ||
		!driver.ValidProfileRevision(p.ExpectedRevision) || len(p.Text) > driver.MaxRuleFileBytes {
		return p, errConfigParams
	}
	p.Target, err = decodeRuleTarget(target)
	if err != nil || p.ProfileRef != nil && p.Target.Workspace == "" {
		return p, errConfigParams
	}
	return p, nil
}

func checkRuleTarget(p ModelRuleTarget) error {
	return checkFrameStrings(string(p.Scope), p.Model, p.Workspace)
}

func checkRuleDraft(p ModelRuleDraft) error {
	if err := checkRuleTarget(p.Target); err != nil {
		return err
	}
	return checkFrameStrings(p.ExpectedRevision, p.Text)
}

func (p ModelRuleDraft) ruleProfile() bool      { return p.ProfileRef != nil }
func (p ModelRuleSaveParams) ruleProfile() bool { return p.Draft.ruleProfile() }

func allowsRuleProfile(capabilities []string) bool {
	return slices.Contains(capabilities, AgentProfilesRead) && slices.Contains(capabilities, AgentProfilesUse)
}

func (c *serverConn) dispatchModelRule(req Request, params any) error {
	host := c.server.host.(modelRulesHost)
	authorize := func(p *ModelRuleDraft) bool {
		p.NoProfileCandidates = !c.profileCandidates
		p.NoAntigravity = !slices.Contains(c.capabilities, OfficialLocalAuth)
		if p.ProfileRef != nil && !allowsRuleProfile(c.capabilities) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return false
		}
		return true
	}
	switch p := params.(type) {
	case ModelRuleTarget:
		c.readCommand(req.RequestID, func() (any, error) { return host.ModelRuleGet(p) })
	case ModelRuleDraft:
		if authorize(&p) {
			c.readCommand(req.RequestID, func() (any, error) { return host.ModelRulePreview(p) })
		}
	case ModelRuleSaveParams:
		if authorize(&p.Draft) {
			req.Params = p
			if r, code := c.server.registerWrite(req); code != "" {
				c.reply(errorReply(req.RequestID, code))
			} else {
				c.waitReply(r)
			}
		}
	}
	return nil
}

func decodeModelRuleResult(o object, frameBytes int) (any, error) {
	if len(o) != 1 {
		return nil, errConfigParams
	}
	if raw, ok := o["model_rule"]; ok {
		var r ModelRuleGetResult
		p := &r.Rule
		fields, err := parseObject(raw)
		if err != nil || !pairedSurrogates(raw) || fields.decode(map[string]any{
			"scope": &p.Scope, "model": &p.Model, "driver": &p.Driver, "revision": &p.Revision, "text": &p.Text, "mapped": &p.Mapped, "shared": &p.Shared,
		}, nil) != nil || !driver.ValidProfileRevision(p.Revision) || len(p.Text) > driver.MaxRuleFileBytes ||
			!p.Mapped && (p.Shared || p.Text != "") || p.Scope != driver.GlobalScope && p.Scope != driver.ProjectScope {
			return nil, errConfigParams
		}
		return r, nil
	}
	if raw, ok := o[ModelRulePreview]; ok {
		var r ModelRulePreviewResult
		p := &r.Preview
		if strictConfigResult(raw, p) != nil || !driver.ValidProfileRevision(p.ExpectedRevision) || !driver.ValidProfileRevision(p.PreviewRevision) ||
			!driver.ValidProfileRevision(p.SHA256) || !driver.ValidRole(p.Role) || len(p.Sources) == 0 || p.Overrides == nil ||
			p.Bytes < 0 || p.Bytes > driver.MaxRuleFileBytes || p.Blocked && !p.EmptyRulesRequired {
			return nil, errConfigParams
		}
		return r, nil
	}
	var r ModelRuleSaveResult
	p := &r.Receipt
	fields, err := parseObject(o["model_rule_saved"])
	if frameBytes > maxReceiptBytes || err != nil || fields.decode(map[string]any{"preview_revision": &p.PreviewRevision, "revision": &p.Revision}, nil) != nil ||
		!driver.ValidProfileRevision(p.PreviewRevision) || !driver.ValidProfileRevision(p.Revision) {
		return nil, errConfigParams
	}
	return r, nil
}

type modelRuleReply struct {
	method, version string
	scope           driver.Scope
}

func (p ModelRuleTarget) ruleReply() modelRuleReply {
	return modelRuleReply{ModelRuleGet, p.Model, p.Scope}
}
func (p ModelRuleDraft) ruleReply() modelRuleReply {
	return modelRuleReply{method: ModelRulePreview, version: p.ExpectedRevision}
}
func (p ModelRuleSaveParams) ruleReply() modelRuleReply {
	return modelRuleReply{method: ModelRuleSave, version: p.PreviewRevision}
}

func (r modelRuleReply) matches(value any) bool {
	switch v := value.(type) {
	case ModelRuleGetResult:
		return r.method == ModelRuleGet && r.version == v.Rule.Model && r.scope == v.Rule.Scope
	case ModelRulePreviewResult:
		return r.method == ModelRulePreview && r.version == v.Preview.ExpectedRevision
	case ModelRuleSaveResult:
		return r.method == ModelRuleSave && r.version == v.Receipt.PreviewRevision
	}
	return false
}
