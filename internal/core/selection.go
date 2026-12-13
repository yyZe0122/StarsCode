package core

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type rootChoice struct {
	spec     driver.TurnSpec
	adapter  driverAdapter
	binding  driverBinding
	limits   treeLimits
	budget   budgetRecord
	profile  profileRecord
	template *agentprofile.ProfileV1
}

func checkRootSelection(p localipc.StartTurnParams) error {
	for _, value := range []*string{p.Driver, p.Provider, p.Model, p.Mode, p.Role} {
		if value != nil && !driver.SelectionValue(*value) {
			return driver.InvalidSelection
		}
	}
	if p.Model != nil {
		if _, _, ok := driver.SplitModelRef(*p.Model); !ok {
			return driver.InvalidSelection
		}
	}
	if p.Mode != nil && !driver.Mode(*p.Mode).Valid() {
		return driver.InvalidSelection
	}
	return nil
}

func (c *Core) chooseRoot(params localipc.StartTurnParams, workspace string, previous driver.Selection, limit *driver.Permission, limits treeLimits, handoff bool) (rootChoice, error) {
	if params.ProfileRef != nil {
		if previous.Driver != "" {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		ref := *params.ProfileRef
		p, err := c.resolveProfile(c.life, workspace, ref)
		if err != nil {
			return rootChoice{}, err
		}
		snapshot, err := c.loadSnapshot()
		if err != nil {
			return rootChoice{}, err
		}
		choice, err := c.chooseProfileRoot(snapshot, workspace, ref, p, params, nil)
		if err != nil {
			return rootChoice{}, err
		}
		if err := c.frozenProfiles.Freeze(ref, p); err != nil {
			return rootChoice{}, errStorage
		}
		return choice, nil
	}
	return c.admitRoot(nil, params, workspace, rootCandidate{selection: previous, limit: limit, limits: limits}, handoff)
}

type rootCandidate struct {
	selection driver.Selection
	limit     *driver.Permission
	limits    treeLimits
	profile   profileRecord
	template  *agentprofile.ProfileV1
	star      *workflow.Node
}

func (c *Core) admitRoot(snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, workspace string, base rootCandidate, handoff bool) (rootChoice, error) {
	previous := base.selection
	resuming := previous.BackendRef != "" && !handoff
	selected := previous
	if selected.Driver == "" {
		selected = driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, RequestedMode: driver.Agent}
	}
	if handoff {
		selected.BackendRef = ""
	}
	if params.Driver != nil {
		selected.Driver = *params.Driver
	}
	if params.Role != nil {
		selected.Role = *params.Role
	}
	if params.Mode != nil {
		selected.RequestedMode = driver.Mode(*params.Mode)
	}
	if params.Model != nil {
		selected.Model = *params.Model
	}
	if base.profile != (profileRecord{}) && (selected.RequestedMode != base.profile.Mode ||
		!handoff && (selected.Driver != previous.Driver || selected.Model != previous.Model ||
			params.Provider != nil && *params.Provider != previous.Provider)) {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	if (resuming && selected.Driver != previous.Driver) || (previous.Driver != "" && selected.Role != previous.Role) {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	adapter, known := c.drivers.lookup(selected.Driver)
	if !known {
		return rootChoice{}, selectionFailure(driver.UnknownDriver)
	}
	if c.ephemeral && adapter.kind == officialDriver {
		return rootChoice{}, selectionFailure(fmt.Errorf("%w: %s requires a persistent Core", providerconfig.ConfigError, adapter.name))
	}
	if snapshot == nil {
		var err error
		snapshot, err = c.loadSnapshot()
		if err != nil {
			return rootChoice{}, err
		}
	}
	if !snapshot.HasRole(selected.Role) {
		return rootChoice{}, selectionFailure(driver.UnknownRole)
	}
	if selected.Role == driver.RoleWeb {
		return rootChoice{}, selectionFailure(driver.InvalidSelection)
	}
	if selected.Model == "" {
		selected.Model = snapshot.Main
	}
	var bound driver.Selection
	if resuming {
		bound = previous
	}
	if err := adapter.checkRootRef(bound, selected.Model, params.Provider); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	limits := base.limits
	if limits == (treeLimits{}) {
		limits.MaxDepth, limits.MaxTreeNodes = snapshot.Chat.TaskLimits()
	}
	requested := providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP)
	if limits.MaxDepth == 0 || !adapter.caps.HostTasks {
		requested &^= driver.Task
	}
	if resuming && adapter.kind == officialDriver && previous.Permission&driver.Task == 0 {
		requested &^= driver.Task
	}
	ancestor := driver.AllEffects
	if base.profile != (profileRecord{}) {
		ancestor = base.profile.PermissionCeiling
	}
	selected, err := selected.Admit(adapter.caps, driver.Admission{
		Ancestor: ancestor, Requested: requested,
		NodeLimit: base.limit, Resume: resuming, ApprovalBridge: c.bindInteractions != nil,
	})
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	choice := rootChoice{adapter: adapter, limits: limits, profile: base.profile, template: base.template, budget: budgetRecord{
		Steps: snapshot.Chat.MaxIterations, LimitedSteps: snapshot.Chat.MaxIterations > 0, Duration: snapshot.Chat.MaxDuration,
	}}
	if adapter.checkSelection != nil {
		if err := adapter.checkSelection(selected); err != nil {
			return rootChoice{}, selectionFailure(err)
		}
	}
	if resuming && adapter.kind == officialDriver && selected.Permission != previous.Permission {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if choice.budget.LimitedSteps && adapter.limitedSteps != nil {
		return rootChoice{}, selectionFailure(adapter.limitedSteps)
	}
	if adapter.kind == officialDriver && !c.log.Persistent() {
		return rootChoice{}, selectionFailure(persistentDriverError(adapter.name))
	}
	choice.binding, err = adapter.prepare(c, snapshot, selected)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	selected = choice.binding.selection
	if resuming && (adapter.kind == inProcessDriver || base.profile != (profileRecord{})) && selected.Model != previous.Model {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	if base.star != nil {
		err = c.checkWorkflowMedia(snapshot, selected, base.template, *base.star)
	} else {
		input := agentprofile.Text
		if params.Attachments != nil {
			// Only the owner of the staged reference can supply its modality.
			// Admission rechecks it together with the pending Native replay.
			input = ""
		}
		err = c.checkTurnModalities(snapshot, selected, base.template, nil, input, cmp.Or(params.OutputModality, agentprofile.Text))
	}
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	var prompt string
	if base.template != nil {
		prompt = base.template.InitialPrompt
	}
	rules, err := c.resolveProfileRules(workspace, selected, adapter.kind, base.profile.Ref, prompt)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if p := choice.binding.profile; p != nil && rules.Text != "" {
		product, _ := agentenv.DescribeACPProfile(p.Name)
		if !product.Capabilities.SystemPromptAppend {
			return rootChoice{}, selectionFailure(driver.RulesError)
		}
	}
	choice.spec = driver.TurnSpec{Workspace: workspace, Selection: selected, ModelID: choice.binding.modelID, Rules: rules,
		TaskRegistered: adapter.kind == officialDriver && selected.Permission&driver.Task != 0}
	return choice, nil
}

func persistentDriverError(name string) error {
	return fmt.Errorf("%w: %s requires persistent authentication; ephemeral turns are unsupported", providerconfig.ConfigError, name)
}

func (c *Core) resolveTurnRules(workspace string, selected driver.Selection, kind driverKind) (driver.RuleBundle, error) {
	return c.resolveProfileRules(workspace, selected, kind, driver.ProfileRef{}, "")
}

func selectionFailure(err error) error {
	if errors.Is(err, providerconfig.ConfigError) {
		return commandError("config_error", err)
	}
	var code driver.SelectionError
	if errors.As(err, &code) {
		failure := commandError(localipc.CommandError(code), err)
		if code == driver.RulesError {
			return rulesCommandError{failure, strings.TrimPrefix(err.Error(), string(code)+": ")}
		}
		return failure
	}
	return commandError("engine_error", err)
}

type rulesCommandError struct {
	error
	detail string
}

func (e rulesCommandError) Unwrap() error         { return e.error }
func (e rulesCommandError) CommandDetail() string { return e.detail }
