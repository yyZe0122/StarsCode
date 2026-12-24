package core

import (
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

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
	planets    []workflowPlanetModel
	grants     *workflowPermissions
}

func checkRootSelection(p localipc.StartTurnParams) error {
	for _, value := range []*string{p.Driver, p.Provider, p.Model, p.Mode, p.Effort} {
		if value != nil && !driver.SelectionValue(*value) {
			return driver.InvalidSelection
		}
	}
	if p.Role != nil && !driver.ValidRole(*p.Role) {
		return driver.InvalidSelection
	}
	if p.ProfileRef != nil && p.PermissionTier != nil {
		return driver.BindingMismatch
	}
	if p.SubagentModel != nil && !workflow.ValidModel(*p.SubagentModel) {
		return driver.InvalidSelection
	}
	if p.Model != nil {
		if _, _, ok := driver.SplitModelRef(*p.Model); !ok {
			return driver.InvalidSelection
		}
	}
	if p.Mode != nil && !driver.Mode(*p.Mode).Valid() {
		return driver.InvalidSelection
	}
	return p.ValidatePermissionTier()
}

func (c *Core) chooseRoot(params localipc.StartTurnParams, workspace string, previous driver.Selection, limit *driver.Permission, limits treeLimits, handoff bool) (_ []rootChoice, resultErr error) {
	base := rootCandidate{selection: previous, limit: limit, limits: limits}
	var p agentprofile.ProfileV1
	var err error
	if params.ProfileRef != nil {
		if previous.Driver != "" {
			return nil, selectionFailure(driver.BindingMismatch)
		}
		p, err = c.resolveProfile(c.life, workspace, *params.ProfileRef)
		if err != nil {
			return nil, err
		}
		if err := turnProfileAccess(params).check(p); err != nil {
			return nil, err
		}
	}
	snapshot, err := c.acquireSnapshot(func(snapshot *providerconfig.Snapshot) error {
		if params.ProfileRef != nil {
			return c.checkProfileRootModel(snapshot, workspace, *params.ProfileRef, p, params, nil)
		}
		return c.checkRootModel(snapshot, params, base, handoff)
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			c.releaseSnapshot(snapshot)
		}
	}()
	if params.ProfileRef == nil {
		choice, err := c.admitRoot(snapshot, params, workspace, base, handoff)
		return []rootChoice{choice}, err
	}
	ref := *params.ProfileRef
	roots, _, err := c.profileRoots(c.life, snapshot, workspace, ref, p, params, nil)
	if err != nil {
		return nil, err
	}
	if err := c.frozenProfiles.Freeze(ref, p); err != nil {
		return nil, errStorage
	}
	return roots, nil
}

// Called under configMu only when the main model is unavailable. A usable
// candidate can still run without a main-model request.
func (c *Core) checkProfileRootModel(snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, params localipc.StartTurnParams, w *resolvedWorkflow) error {
	override := rootOverride(params, w)
	var problem error
	for _, model := range profileTargets(snapshot, p, "", override) {
		base, err := c.profileRootCandidate(snapshot, workspace, ref, p, w, model, params.Model != nil)
		if err == nil {
			err = c.checkRootModel(snapshot, params, base, false)
		}
		if err == nil {
			return nil
		}
		if problem == nil {
			problem = err
		}
	}
	if problem == nil {
		return localipc.CommandError("config_error")
	}
	return problem
}

type rootCandidate struct {
	selection        driver.Selection
	checkBindingOnly bool              // Validate an old handoff target without requiring an actual Resume.
	ceiling          *driver.Selection // A replacement candidate has no backend ref yet.
	prior            sessionBinding
	limit            *driver.Permission
	limits           treeLimits
	profile          profileRecord
	template         *agentprofile.ProfileV1
	star             *workflow.Node
	candidate        *profileCandidate
	candidates       *profileCandidates
}

func (base rootCandidate) requested(snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, handoff bool) (driver.Selection, error) {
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
	// A frozen ceiling supplies the default tier before admission checks it.
	selected.RequestedMode, selected.PermissionTier = driver.Agent, driver.TierFull
	if base.profile != (profileRecord{}) {
		selected.RequestedMode = base.profile.Mode
	}
	if base.ceiling != nil {
		selected.PermissionTier = base.ceiling.EffectiveTier()
	}
	if params.Mode != nil {
		selected.RequestedMode = driver.Mode(*params.Mode)
	}
	if params.PermissionTier != nil {
		selected.PermissionTier = driver.PermissionTier(*params.PermissionTier)
		selected.RequestedMode = selected.PermissionTier.Mode()
	}
	if params.Model != nil {
		selected.Model = *params.Model
	}
	if selected.Model == "" {
		selected.Model = snapshot.Main
	}
	if previous.Driver == "" && params.Driver == nil {
		// A declared official default must use its own launcher.
		if id, err := snapshot.ModelDriver(selected.Model); err == nil {
			selected.Driver = id
		}
	}
	if resuming && selected.Driver != previous.Driver {
		return driver.Selection{}, selectionFailure(driver.BindingMismatch)
	}
	if base.profile != (profileRecord{}) && (selected.RequestedMode != base.profile.Mode ||
		base.star != nil && selected.Role != previous.Role ||
		(base.star != nil || previous.BackendRef == "") &&
			(selected.Driver != previous.Driver || selected.Model != previous.Model)) {
		return driver.Selection{}, selectionFailure(driver.BindingMismatch)
	}
	return selected, nil
}

func (base rootCandidate) checkRef(snapshot *providerconfig.Snapshot, selected driver.Selection, adapter driverAdapter, provider *string) error {
	if _, err := snapshot.ModelDriver(selected.Model); errors.Is(err, providerconfig.ErrInstanceDisabled) {
		return selectionFailure(err)
	}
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
	selected, err := base.requested(snapshot, params, handoff)
	if err != nil {
		return err
	}
	// An explicit selection gets the same model-specific diagnostics even
	// when it names the default. Implicit defaults remain a config error.
	if selected.Model == "" || (selected.Model == snapshot.Main && params.Model == nil) {
		_, problem := snapshot.Resolve(snapshot.Main)
		return publicFailure("config_error", problem)
	}
	adapter, known := c.drivers.lookup(selected.Driver)
	if !known {
		return selectionFailure(driver.UnknownDriver)
	}
	if err := base.checkRef(snapshot, selected, adapter, params.Provider); err != nil {
		return err
	}
	return adapter.checkLocalModel(snapshot, selected)
}

func (a driverAdapter) checkLocalModel(snapshot *providerconfig.Snapshot, selected driver.Selection) error {
	provider, model, ok := driver.SplitModelRef(selected.Model)
	if !ok || !validDriverModelID(selected.Driver, model) {
		return selectionFailure(driver.InvalidSelection)
	}
	if a.kind == nativeDriver {
		if _, err := snapshot.Resolve(selected.Model); err != nil {
			if code, ok := errors.AsType[driver.SelectionError](err); ok {
				return publicFailure(localipc.CommandError(code), err)
			}
			return publicFailure("config_error", err)
		}
	} else if _, err := snapshot.OfficialInstance(selected.Driver, provider); err != nil {
		return publicFailure("config_error", err)
	}
	return nil
}

func (c *Core) admitRoot(snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, workspace string, base rootCandidate, handoff bool) (rootChoice, error) {
	previous := base.selection
	resuming := previous.BackendRef != "" && !handoff
	resumingStar := resuming && base.star != nil
	if resumingStar && (previous.EffectiveTier() == driver.TierPlan || base.prior.PermissionMode == "approval") {
		base.ceiling = &previous
	}
	selected, err := base.requested(snapshot, params, handoff)
	if err != nil {
		return rootChoice{}, err
	}
	adapter, known := c.drivers.lookup(selected.Driver)
	if !known {
		return rootChoice{}, selectionFailure(driver.UnknownDriver)
	}
	if adapter.checkRoot != nil {
		if err := adapter.checkRoot(params, base); err != nil {
			return rootChoice{}, err
		}
	}
	if c.ephemeral && adapter.kind == officialDriver {
		return rootChoice{}, selectionFailure(fmt.Errorf("%w: %s requires a persistent Core", providerconfig.ConfigError, adapter.name))
	}
	if err := base.checkRef(snapshot, selected, adapter, params.Provider); err != nil {
		return rootChoice{}, err
	}
	if err := adapter.restrict(snapshot, selected.Model); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if params.HasAttachments() && !adapter.caps.ImageInput && !adapter.caps.VideoInput {
		return rootChoice{}, selectionFailure(driver.ModalityUnsupported)
	}
	// A task bridge limited to ordinary delegation cannot take the star
	// schema. Hosts without Task are diagnosed with the other graph limits.
	if base.star != nil && adapter.caps.HostTasks && !adapter.caps.CanSupervise() {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if params.Effort != nil {
		if base.star != nil {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		if !providerconfig.OfficialEffortDriver(selected.Driver) && !slices.Contains(snapshot.SupportedEfforts(selected.Model), *params.Effort) {
			return rootChoice{}, selectionFailure(driver.InvalidSelection)
		}
	}
	limits := base.limits
	if limits == (treeLimits{}) {
		limits.MaxDepth, limits.MaxTreeNodes = snapshot.Chat.TaskLimits()
	}
	requested := adapter.rootPermissions(providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP), limits.MaxDepth, limits.MaxTreeNodes)
	if resuming && adapter.kind == officialDriver && previous.Permission&driver.Task == 0 {
		requested &^= driver.Task
	}
	ancestor := driver.AllEffects
	if base.profile != (profileRecord{}) {
		ancestor = base.profile.PermissionCeiling
	}
	selected.PermissionRules = snapshot.PermissionRules.Summary()
	selected, err = adapter.admit(selected, driver.Admission{
		Ancestor: ancestor, Requested: requested, Ceiling: base.ceiling,
		NodeLimit: base.limit, Resume: resuming && !base.checkBindingOnly, ApprovalBridge: c.bindInteractions != nil,
	})
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	choice := rootChoice{snapshot: snapshot, adapter: adapter, limits: limits, profile: base.profile, template: base.template, budget: budgetRecord{
		Steps: snapshot.Chat.MaxIterations, LimitedSteps: snapshot.Chat.MaxIterations > 0, Duration: snapshot.Chat.MaxDuration,
	}}
	if resuming && adapter.kind == officialDriver && selected.Permission != previous.Permission {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if adapter.kind != nativeDriver {
		choice.budget.Steps, choice.budget.LimitedSteps = 0, false
	}
	if adapter.kind == officialDriver && !c.log.Persistent() {
		return rootChoice{}, selectionFailure(persistentDriverError(adapter.name))
	}
	choice.binding, err = adapter.prepare(c, snapshot, selected)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if resumingStar && base.prior.PermissionMode == "approval" {
		// The frozen approval policy also governs future child admissions.
		choice.binding.permissionMode = "approval"
	}
	selected = choice.binding.selection
	if resuming && adapter.kind == inProcessDriver && selected.Model != previous.Model {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	choice.evidence, err = choice.binding.rootEvidence(snapshot, base.prior, handoff)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if base.template == nil || params.Effort != nil {
		effort := choice.binding.effort
		if params.Effort != nil {
			effort = *params.Effort
			choice.evidence.ExplicitEffort = true
		}
		step := candidateStep{Driver: selected.Driver, Model: selected.Model, Effort: effort}
		if effort != "" && (!step.validTurnEffort() || snapshot.ContainsCredential(effort)) {
			return rootChoice{}, selectionFailure(driver.InvalidSelection)
		}
		choice.evidence.TurnEffort = effort
	}
	if base.template != nil {
		pick := base.candidate
		if handoff || pick == nil || resuming && previous.Model != selected.Model || !resuming && params.Effort != nil {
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
		if !resuming && !handoff && base.star == nil && params.Effort == nil && len(base.template.Fallbacks) != 0 {
			choice.candidates = base.candidates
		}
	}
	if base.star != nil {
		err = c.checkWorkflowMedia(snapshot, selected, base.template, *base.star)
	} else {
		input := agentprofile.Text
		if params.HasAttachments() {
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
	ruleTarget := selected
	if base.star != nil {
		ruleTarget.Role = base.template.Role
	}
	rules, err := c.resolveProfileRules(params.PromptLanguage, workspace, ruleTarget, adapter.kind, base.profile.Ref, prompt)
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	allowRecall := params.AllowRecall && adapter.caps.ContextRecall && choice.evidence.Identity != "" &&
		base.star == nil && base.template == nil && base.profile == (profileRecord{})
	allowNotebook := adapter.caps.TaskNotebook && choice.evidence.Identity != ""
	if resuming {
		choice.evidence.HostTools = base.prior.HostTools
		if choice.evidence.HostTools.RecallRegistered && !allowRecall || choice.evidence.HostTools.NotebookRegistered && !allowNotebook {
			return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
		}
	} else {
		choice.evidence.HostTools = adapter.caps.NewTaskTools(selected.Permission, base.star != nil)
		choice.evidence.HostTools.RecallRegistered = allowRecall
		choice.evidence.HostTools.NotebookRegistered = allowNotebook
	}
	if err := c.bindDrawing(&choice, base, params.MediaOutput, handoff); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	choice.spec = driver.TurnSpec{Workspace: workspace, Selection: selected, Rules: rules,
		PromptLanguage:  params.PromptLanguage,
		RequireApproval: choice.evidence.PermissionMode == "approval",
		Effort:          choice.evidence.Candidate.effort(),
		HostTools:       choice.evidence.registeredTools(selected)}
	if base.star == nil {
		if err := choice.spec.CheckHostTools(adapter.caps); err != nil {
			return rootChoice{}, selectionFailure(err)
		}
	}
	if choice.evidence.ExplicitEffort || choice.binding.freezeEffort && choice.evidence.TurnEffort != "" {
		choice.spec.Effort = new(choice.evidence.TurnEffort)
	}
	if err := c.bindOfficialEffort(snapshot, &choice.binding, choice.spec.Effort, choice.evidence.ExplicitEffort); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	return choice, nil
}

func (c *Core) applyTurnPrompt(choice *rootChoice, prompt *string) error {
	if prompt == nil {
		return nil
	}
	if !utf8.ValidString(*prompt) || len(*prompt) > driver.MaxRuleFileBytes || c.shouldWithholdInput(*prompt) {
		return selectionFailure(driver.RulesError)
	}
	spec := &choice.spec
	rules, err := providerconfig.ResolveTurnRules(spec.PromptLanguage, c.configDir, spec.Workspace, spec.Selection, choice.profile.Ref, *prompt, c.recordScan)
	if err != nil {
		return selectionFailure(driver.RulesError)
	}
	if choice.adapter.kind == officialDriver && rules.Text == "" {
		summary := rules.Summary()
		summary.Delivery.State = driver.RulesEmpty
		rules = driver.NewRuleBundle("", summary)
	}
	spec.Rules = rules
	return nil
}

func persistentDriverError(name string) error {
	return fmt.Errorf("%w: %s requires persistent authentication; ephemeral turns are unsupported", providerconfig.ConfigError, name)
}

func (c *Core) resolveTurnRules(workspace string, selected driver.Selection, kind driverKind) (driver.RuleBundle, error) {
	return c.resolveProfileRules("", workspace, selected, kind, driver.ProfileRef{}, "")
}

// Candidate preparation strips private diagnostics and keeps only the IPC code.
func officialPermissionUnavailable(err error) bool {
	return errors.Is(err, driver.OfficialPermissionUnavailable) ||
		errors.Is(err, localipc.CommandError(driver.OfficialPermissionUnavailable))
}

// Specific launch failures can also wrap the generic configuration error.
func launchFailureCode(err error) localipc.CommandError {
	switch {
	case errors.Is(err, agentenv.ErrRuntimeDirectory):
		return "runtime_directory_error"
	case officialPermissionUnavailable(err):
		return localipc.CommandError(driver.OfficialPermissionUnavailable)
	case errors.Is(err, providerconfig.ConfigError):
		return "config_error"
	}
	return ""
}

func selectionFailure(err error) error {
	if errors.Is(err, providerconfig.ErrInstanceDisabled) {
		return publicFailure("config_error", err)
	}
	if _, ok := errors.AsType[localipc.CommandError](err); ok && knownFailure(err) != nil {
		return err
	}
	if code, ok := err.(localipc.CommandError); ok {
		return code
	}
	if code := launchFailureCode(err); code != "" {
		return commandError(code, err)
	}
	var code driver.SelectionError
	if errors.As(err, &code) {
		return commandError(localipc.CommandError(code), err)
	}
	return commandError("engine_error", err)
}
