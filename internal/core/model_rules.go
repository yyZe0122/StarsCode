package core

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (c *Core) ruleWorkspace(p localipc.ModelRuleTarget) (string, string, error) {
	if c.ephemeral {
		return "", "", localipc.CommandError("unsupported_command")
	}
	if p.Scope != driver.GlobalScope && p.Scope != driver.ProjectScope {
		return "", "", localipc.CommandError("invalid_selection")
	}
	if p.Workspace != "" {
		path := filepath.FromSlash(p.Workspace)
		if !localDiffPath(path) || slices.Contains(strings.Split(path, string(filepath.Separator)), "..") ||
			!directDiffDirectories(filepath.Clean(path)) {
			return "", "", errInvalidWorkspace
		}
	}
	return c.templateWorkspace(c.life, p.Workspace, p.Scope, false)
}

// Read only the saved catalog. No driver preparation, Engine, or session.
func (c *Core) modelRule(p localipc.ModelRuleTarget, workspace, key string) (providerconfig.ModelRule, providerconfig.CatalogInstance, error) {
	var rule providerconfig.ModelRule
	var instance providerconfig.CatalogInstance
	in, err := c.readConfigInputs()
	if err != nil {
		return rule, instance, configFailure(err)
	}
	data, err := in.Catalog()
	if err != nil {
		return rule, instance, configFailure(err)
	}
	id, model, ok := driver.SplitModelRef(p.Model)
	if !ok || strings.ContainsAny(p.Model, "\\\x00") || strings.HasPrefix(model, "/") ||
		slices.Contains(strings.Split(p.Model, "/"), "..") || !workflowModelAvailable(data, p.Model) {
		return rule, instance, localipc.CommandError("unknown_model")
	}
	for _, item := range data.Instances {
		if item.ID == id {
			instance = item
			break
		}
	}
	if _, known := c.drivers.lookup(instance.Driver); !known || !validDriverModelID(instance.Driver, model) {
		return rule, instance, localipc.CommandError("invalid_selection")
	}
	basis := in.Revision(c.configKey[:]) + ":" + key
	rule, err = providerconfig.ReadModelRule(c.configDir, workspace, basis, p.Scope, p.Model, c.recordScan)
	if err != nil {
		return rule, instance, ruleFailure(err)
	}
	return rule, instance, nil
}

func ruleFailure(err error) error {
	if errors.Is(err, driver.RulesError) {
		return localipc.CommandError("rules_error")
	}
	if errors.Is(err, providerconfig.ErrInvalid) {
		return localipc.CommandError("invalid_input")
	}
	return configFailure(err)
}

func (c *Core) ModelRuleGet(p localipc.ModelRuleTarget) (result localipc.ModelRuleGetResult, err error) {
	workspace, key, err := c.ruleWorkspace(p)
	if err != nil {
		return result, err
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	rule, instance, err := c.modelRule(p, workspace, key)
	if err != nil {
		return result, err
	}
	result.Rule = localipc.ModelRuleView{
		Scope: p.Scope, Model: p.Model, Driver: instance.Driver, Revision: rule.Revision(),
		Text: rule.Text(), Mapped: rule.Mapped(), Shared: rule.Shared(),
	}
	return result, nil
}

func (c *Core) ModelRulePreview(p localipc.ModelRuleDraft) (result localipc.ModelRulePreviewResult, err error) {
	result.Preview, _, err = c.editModelRule(p, "")
	return result, err
}

func (c *Core) ModelRuleSave(p localipc.ModelRuleSaveParams) (result localipc.ModelRuleSaveResult, err error) {
	if !driver.ValidProfileRevision(p.PreviewRevision) {
		return result, localipc.CommandError("invalid_input")
	}
	_, revision, err := c.editModelRule(p.Draft, p.PreviewRevision)
	if err == nil {
		result.Receipt = localipc.ModelRuleReceipt{PreviewRevision: p.PreviewRevision, Revision: revision}
	}
	return result, err
}

// Preview and save resolve the same physical target and effective profile.
// A preview authorizes no execution. The next invocation performs admission
// with its own selection, execution workspace and (possibly frozen) profile.
func (c *Core) editModelRule(p localipc.ModelRuleDraft, preview string) (out localipc.ModelRuleSummary, revision string, err error) {
	workspace, key, err := c.ruleWorkspace(p.Target)
	if err != nil {
		return out, "", err
	}
	var template agentprofile.ProfileV1
	if p.ProfileRef != nil {
		if workspace == "" || !p.ProfileRef.Valid() {
			return out, "", errInvalidWorkspace
		}
		template, err = c.resolveProfile(c.life, workspace, *p.ProfileRef)
		if err != nil {
			return out, "", err
		}
		if err := localipc.CheckProfileAccess(template, p.NoProfileCandidates, p.NoAntigravity); err != nil {
			return out, "", err
		}
	}
	c.configMu.Lock()
	defer c.configMu.Unlock()
	rule, instance, err := c.modelRule(p.Target, workspace, key)
	if err != nil {
		return out, "", err
	}
	if rule.Revision() != p.ExpectedRevision {
		return out, "", localipc.CommandError("config_conflict")
	}
	selected := driver.Selection{Driver: instance.Driver, Provider: instance.ID, Model: p.Target.Model, Role: driver.RoleGeneral}
	if p.ProfileRef != nil {
		if template.Binding.Slot != agentprofile.DefaultSlot && !slices.ContainsFunc(template.Bindings(), func(b agentprofile.Binding) bool {
			return b.Driver == selected.Driver && b.Model == selected.Model
		}) {
			return out, "", localipc.CommandError("binding_mismatch")
		}
		selected.Role = template.Role
	}
	change, err := rule.Prepare(p.PromptLanguage, p.Text, selected, p.ProfileRef, template.InitialPrompt, func(result injectscan.Result) {
		out.Warning = out.Warning || result == injectscan.MarkerDetected
		c.recordScan(result)
	})
	if err != nil {
		return out, "", ruleFailure(err)
	}
	summary := change.Summary()
	out.Role, out.ExpectedRevision, out.PreviewRevision = selected.Role, p.ExpectedRevision, change.PreviewRevision()
	out.Sources, out.Overrides = summary.Sources, summary.Overrides
	out.Bytes, out.SHA256, out.Truncated = summary.Bytes, summary.SHA256, summary.Truncated
	out.EmptyRulesRequired = selected.Driver == providerconfig.AntigravityDriver
	if selected.Driver == providerconfig.ACPDriver {
		product, ok := agentenv.DescribeACPProfile(instance.Profile)
		out.EmptyRulesRequired = !ok || !product.Capabilities.SystemPromptAppend
	}
	out.Blocked = out.EmptyRulesRequired && (out.Bytes != 0 || strings.TrimSpace(p.Text) != "")
	if preview == "" {
		return out, "", nil
	}
	if preview != out.PreviewRevision {
		return out, "", localipc.CommandError("config_conflict")
	}
	if out.Blocked {
		return out, "", localipc.CommandError("permission_unsupported")
	}
	if c.life.Err() != nil {
		return out, "", errClosing
	}
	revision, err = change.Publish(c.recordScan)
	if err != nil {
		return out, "", ruleFailure(err)
	}
	return out, revision, nil
}
