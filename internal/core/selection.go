package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type rootChoice struct {
	snapshot   *providerconfig.Snapshot
	spec       driver.TurnSpec
	adapter    driverAdapter
	binding    driverBinding
	evidence   sessionBinding
	limits     treeLimits
	budget     budgetRecord
	profile    profileRecord
	template   *agentprofile.ProfileV1
	candidates *profileCandidates
}

func checkRootSelection(p localipc.StartTurnParams) error {
	for _, value := range []*string{p.Driver, p.Provider, p.Model, p.Mode, p.Role, p.Effort} {
		if value != nil && !driver.SelectionValue(*value) {
			return driver.InvalidSelection
		}
	}
	if p.ProfileRef != nil && p.Effort != nil {
		return driver.BindingMismatch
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

func (c *Core) chooseRoot(params localipc.StartTurnParams, workspace string, previous driver.Selection, limit *driver.Permission, limits treeLimits, handoff bool) (_ rootChoice, resultErr error) {
	base := rootCandidate{selection: previous, limit: limit, limits: limits}
	var p agentprofile.ProfileV1
	var err error
	if params.ProfileRef != nil {
		if previous.Driver != "" {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		p, err = c.resolveProfile(c.life, workspace, *params.ProfileRef)
		if err != nil {
			return rootChoice{}, err
		}
		if err := turnProfileAccess(params).check(p); err != nil {
			return rootChoice{}, err
		}
	}
	snapshot, err := c.acquireSnapshot(func(snapshot *providerconfig.Snapshot) error {
		if params.ProfileRef != nil {
			base, err = c.profileRootCandidate(snapshot, workspace, *params.ProfileRef, p, nil)
			if err != nil {
				return err
			}
		}
		return c.checkRootModel(snapshot, params, base, handoff)
	})
	if err != nil {
		return rootChoice{}, err
	}
	defer func() {
		if resultErr != nil {
			c.releaseSnapshot(snapshot)
		}
	}()
	if params.ProfileRef == nil {
		return c.admitRoot(snapshot, params, workspace, base, handoff)
	}
	ref := *params.ProfileRef
	if base.candidate == nil {
		base, err = c.profileRootCandidate(snapshot, workspace, ref, p, nil)
		if err != nil {
			return rootChoice{}, err
		}
	}
	choice, err := c.admitRoot(snapshot, params, workspace, base, false)
	if err != nil {
		return rootChoice{}, err
	}
	if err := c.frozenProfiles.Freeze(ref, p); err != nil {
		return rootChoice{}, errStorage
	}
	return choice, nil
}

type rootCandidate struct {
	selection  driver.Selection
	prior      sessionBinding
	limit      *driver.Permission
	limits     treeLimits
	profile    profileRecord
	template   *agentprofile.ProfileV1
	star       *workflow.Node
	candidate  *profileCandidate
	candidates *profileCandidates
}

func (base rootCandidate) requested(params localipc.StartTurnParams, handoff bool) (driver.Selection, error) {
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
		return driver.Selection{}, selectionFailure(driver.BindingMismatch)
	}
	if (resuming && selected.Driver != previous.Driver) || (previous.Driver != "" && selected.Role != previous.Role) {
		return driver.Selection{}, selectionFailure(driver.BindingMismatch)
	}
	return selected, nil
}

func (base rootCandidate) checkRef(snapshot *providerconfig.Snapshot, selected driver.Selection, adapter driverAdapter, provider *string) error {
	if !snapshot.HasRole(selected.Role) {
		return selectionFailure(driver.UnknownRole)
	}
	if selected.Role == driver.RoleWeb {
		return selectionFailure(driver.InvalidSelection)
	}
	var bound driver.Selection
	if selected.BackendRef != "" {
		bound = base.selection
	}
	if err := adapter.checkRootRef(bound, selected.Model, provider); err != nil {
		return selectionFailure(err)
	}
	return nil
}

// Check only the binding before publishing a snapshot with an unavailable
// default. Backend preparation, permissions and rules remain in admitRoot.
func (c *Core) checkRootModel(snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, base rootCandidate, handoff bool) error {
	selected, err := base.requested(params, handoff)
	if err != nil {
		return err
	}
	// An explicit selection gets the same model-specific diagnostics even
	// when it names the default. Implicit defaults remain a config error.
	if selected.Model == "" || (selected.Model == snapshot.Main && params.Model == nil) {
		return localipc.CommandError("config_error")
	}
	adapter, known := c.drivers.lookup(selected.Driver)
	if !known {
		return selectionFailure(driver.UnknownDriver)
	}
	if err := base.checkRef(snapshot, selected, adapter, params.Provider); err != nil {
		return err
	}
	return checkLocalModel(snapshot, selected)
}

func checkLocalModel(snapshot *providerconfig.Snapshot, selected driver.Selection) error {
	provider, model, ok := driver.SplitModelRef(selected.Model)
	if !ok || !validDriverModelID(selected.Driver, model) {
		return selectionFailure(driver.InvalidSelection)
	}
	if selected.Driver == driver.NativeID {
		if _, err := snapshot.Resolve(selected.Model); err != nil {
			if code, ok := errors.AsType[driver.SelectionError](err); ok {
				return localipc.CommandError(code)
			}
			return localipc.CommandError("config_error")
		}
	} else if _, err := snapshot.OfficialInstance(selected.Driver, provider); err != nil {
		return localipc.CommandError("config_error")
	}
	return nil
}

func (c *Core) admitRoot(snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, workspace string, base rootCandidate, handoff bool) (rootChoice, error) {
	previous := base.selection
	resuming := previous.BackendRef != "" && !handoff
	selected, err := base.requested(params, handoff)
	if err != nil {
		return rootChoice{}, err
	}
	adapter, known := c.drivers.lookup(selected.Driver)
	if !known {
		return rootChoice{}, selectionFailure(driver.UnknownDriver)
	}
	if selected.Driver == providerconfig.AntigravityDriver {
		if params.NoAntigravity {
			return rootChoice{}, localipc.CommandError("unsupported_command")
		}
		if base.star != nil {
			return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
		}
		if params.Attachments != nil {
			return rootChoice{}, selectionFailure(driver.ModalityUnsupported)
		}
	}
	if c.ephemeral && adapter.kind == officialDriver {
		return rootChoice{}, selectionFailure(fmt.Errorf("%w: %s requires a persistent Core", providerconfig.ConfigError, adapter.name))
	}
	if selected.Model == "" {
		selected.Model = snapshot.Main
	}
	if err := base.checkRef(snapshot, selected, adapter, params.Provider); err != nil {
		return rootChoice{}, err
	}
	if params.Effort != nil {
		if base.template != nil || base.star != nil {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		if !slices.Contains(snapshot.SupportedEfforts(selected.Model), *params.Effort) {
			return rootChoice{}, selectionFailure(driver.InvalidSelection)
		}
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
	selected, err = selected.Admit(adapter.caps, driver.Admission{
		Ancestor: ancestor, Requested: requested,
		NodeLimit: base.limit, Resume: resuming, ApprovalBridge: c.bindInteractions != nil,
	})
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	choice := rootChoice{snapshot: snapshot, adapter: adapter, limits: limits, profile: base.profile, template: base.template, budget: budgetRecord{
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
	choice.evidence, err = choice.binding.rootEvidence(snapshot, base.prior, handoff)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if base.template == nil {
		effort := choice.binding.effort
		if params.Effort != nil {
			effort = *params.Effort
			choice.evidence.ExplicitEffort = true
		}
		step := candidateStep{Driver: selected.Driver, Model: selected.Model, Effort: effort}
		if effort != "" && (!step.validEffort() || snapshot.ContainsCredential(effort)) {
			return rootChoice{}, selectionFailure(driver.InvalidSelection)
		}
		choice.evidence.TurnEffort = effort
	} else {
		pick := base.candidate
		if handoff || pick == nil {
			source := "amend"
			if handoff {
				source = "handoff"
			}
			pick, err = choice.binding.manualCandidate(snapshot, source)
			if err != nil {
				return rootChoice{}, selectionFailure(err)
			}
		}
		if actual := pick.selected(); actual.Driver != selected.Driver || actual.Model != selected.Model {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		choice.evidence.Candidate = pick
		if !resuming && !handoff && base.star == nil && len(base.template.Fallbacks) != 0 {
			choice.candidates = base.candidates
		}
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
		err = c.checkTurnModalities(snapshot, selected, base.template, nil, input, agentprofile.Text)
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
	if selected.Driver == providerconfig.AntigravityDriver && rules.Text != "" {
		return rootChoice{}, selectionFailure(driver.RulesError)
	}
	if p := choice.binding.profile; p != nil && rules.Text != "" {
		product, _ := agentenv.DescribeACPProfile(p.Name)
		if !product.Capabilities.SystemPromptAppend {
			return rootChoice{}, selectionFailure(driver.RulesError)
		}
	}
	choice.evidence.HostTools = newHostTools(adapter, selected, base.star != nil)
	if resuming {
		choice.evidence.HostTools = base.prior.HostTools
	}
	if err := c.bindDrawing(&choice, base, params.MediaOutput, handoff); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	choice.spec = driver.TurnSpec{Workspace: workspace, Selection: selected, ModelID: choice.binding.modelID, Rules: rules,
		CompactModel: choice.evidence.Compact.Model, Effort: choice.evidence.Candidate.effort(),
		HostTools: choice.evidence.registeredTools(selected)}
	if choice.evidence.ExplicitEffort {
		choice.spec.Effort = new(choice.evidence.TurnEffort)
	}
	return choice, nil
}

func persistentDriverError(name string) error {
	return fmt.Errorf("%w: %s requires persistent authentication; ephemeral turns are unsupported", providerconfig.ConfigError, name)
}

func (c *Core) resolveTurnRules(workspace string, selected driver.Selection, kind driverKind) (driver.RuleBundle, error) {
	return c.resolveProfileRules(workspace, selected, kind, driver.ProfileRef{}, "")
}

func selectionFailure(err error) error {
	if code, ok := err.(localipc.CommandError); ok {
		return code
	}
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
