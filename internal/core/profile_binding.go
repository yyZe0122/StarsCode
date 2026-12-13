package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Only new nodes consult the effective definition across all three scopes.
func (c *Core) resolveProfile(ctx context.Context, workspace string, ref driver.ProfileRef) (agentprofile.ProfileV1, error) {
	store, err := c.profileStore(ctx, workspace, "", false)
	if err != nil {
		return agentprofile.ProfileV1{}, err
	}
	p, err := store.Resolve(ref)
	return p, profileFailure(err)
}

func (c *Core) frozenProfile(record profileRecord) (agentprofile.ProfileV1, error) {
	p, err := c.frozenProfiles.Read(record.Ref)
	if err != nil || recordProfile(record.Ref, p) != record {
		return agentprofile.ProfileV1{}, errStorage
	}
	return p, nil
}

// Resolve a slot only at first admission. The effective binding, including
// any confirmed handoff, is the source of subsequent selections.
func profileSelection(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parentModel string) (driver.Selection, error) {
	if !snapshot.HasRole(p.Role) {
		return driver.Selection{}, driver.UnknownRole
	}
	model := p.Binding.Model
	if p.Binding.Slot == agentprofile.DefaultSlot {
		model = snapshot.Main
		if p.Kind == agentprofile.Planet {
			model = snapshot.TaskModel(parentModel, p.Role)
		}
	}
	id, err := snapshot.ModelDriver(model)
	if err != nil {
		return driver.Selection{}, err
	}
	if p.Binding.Driver != "" && p.Binding.Driver != id {
		return driver.Selection{}, driver.BindingMismatch
	}
	provider, _, _ := driver.SplitModelRef(model)
	return driver.Selection{Driver: id, Provider: provider, Model: model, Role: p.Role, RequestedMode: p.Mode}, nil
}

func (c *Core) resolveProfileRules(workspace string, selected driver.Selection, kind driverKind, ref driver.ProfileRef, prompt string) (driver.RuleBundle, error) {
	var rules driver.RuleBundle
	var err error
	if ref == (driver.ProfileRef{}) {
		rules, err = providerconfig.ResolveRulesWithObserver(c.configDir, workspace, selected, c.recordScan)
	} else {
		rules, err = providerconfig.ResolveRulesWithProfile(c.configDir, workspace, selected, ref, prompt, c.recordScan)
	}
	if err != nil {
		if ref != (driver.ProfileRef{}) {
			// Parser details can include names taken from the frozen prompt.
			return driver.RuleBundle{}, driver.RulesError
		}
		return driver.RuleBundle{}, err
	}
	if kind == officialDriver && rules.Text == "" {
		summary := rules.Summary()
		summary.Delivery.State = driver.RulesEmpty
		rules = driver.NewRuleBundle("", summary)
	}
	return rules, nil
}
