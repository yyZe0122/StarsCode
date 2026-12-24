package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type driverKind uint8

const (
	inProcessDriver driverKind = iota
	nativeDriver
	officialDriver
)

type driverAdapter struct {
	id, name          string
	kind              driverKind
	caps              driver.Capabilities
	reuseTaskRun      bool // The parent can execute this child with its own meter.
	liveSteering      bool
	drawing           bool // Host drawing tool, independent of the model's own image output.
	route             officialRoute
	routeInclusive    bool // Official routing input tokens already include cached tokens.
	launchRejection   func(error) localipc.CommandError
	interrupted       error
	interruptedUsage  bool
	validRef          func(string) bool
	narrow            func(caps *driver.Capabilities, provider, profile string) error
	checkRoot         func(localipc.StartTurnParams, rootCandidate) error
	checkRegistration func(driver.HostTools, promptlang.Language, string) error
	taskHooks         func(driver.TaskHooks, driver.HostTools) driver.TaskHooks
	taskNeedsNode     bool // Do not register delegation on a new binding that consumes the last node.
	checkSelection    func(driver.Selection) error
	checkRootRef      func(previous driver.Selection, model string, provider *string) error
	checkChild        func(req driver.NodeSpec, parent driver.Selection, first taskNode, next driver.Selection) error
	prepare           func(*Core, *providerconfig.Snapshot, driver.Selection) (driverBinding, error)
}

type driverBinding struct {
	selection                     driver.Selection
	modelID                       string
	effort                        string
	effortPermit                  *agentenv.EffortPermit
	permissionMode                string
	modeDigest                    string
	freezeEffort                  bool
	protocol, address, authFields string
	scope                         officialScope
	profile                       *acpProfileRecord
	bind                          func(driverOpen) (driver.Driver, error)
}

// The factory consumes only admitted values and already committed evidence.
// Vendor launch parameters never cross the Driver.Open/Resume interface.
type driverOpen struct {
	effortPermit *agentenv.EffortPermit
	workspace    *workspace
	spec         driver.TurnSpec
	evidence     sessionBinding
	saved        *rootBackend
	point        *driver.ResumePoint
}

func (a driverAdapter) bind(b driverBinding, in driverOpen) (driver.Driver, error) {
	if in.point != nil && (in.saved == nil || !a.caps.ProgressProof || !in.point.ValidFor(a.id)) {
		return nil, driver.HandoffResumeUnverified
	}
	in.effortPermit = b.effortPermit
	return b.bind(in)
}

type driverRegistry map[string]driverAdapter

func newDriverRegistry(entries ...driverAdapter) (driverRegistry, error) {
	registry := make(driverRegistry, len(entries))
	for _, entry := range entries {
		if !driver.SelectionValue(entry.id) || entry.prepare == nil {
			return nil, fmt.Errorf("driver registration %q requires a valid ID and a factory", entry.id)
		}
		if _, exists := registry[entry.id]; exists {
			return nil, fmt.Errorf("duplicate driver %q", entry.id)
		}
		if entry.validRef == nil {
			entry.validRef = driver.SelectionValue
		}
		if entry.checkRootRef == nil {
			entry.checkRootRef = checkProviderRef
		}
		entry.caps.Modes = slices.Clone(entry.caps.Modes)
		registry[entry.id] = entry
	}
	return registry, nil
}

func (r driverRegistry) lookup(id string) (driverAdapter, bool) {
	entry, ok := r[id]
	entry.caps.Modes = slices.Clone(entry.caps.Modes)
	if entry.kind == officialDriver && entry.caps.Registration&driver.RegisterTask == 0 {
		entry.caps.HostTasks = false
	}
	return entry, ok
}

func (a *driverAdapter) restrict(snapshot *providerconfig.Snapshot, model string) error {
	if a.narrow != nil {
		provider, _, _ := driver.SplitModelRef(model)
		instance, err := snapshot.OfficialInstance(a.id, provider)
		if err != nil {
			return err
		}
		return a.narrow(&a.caps, provider, instance.ACPProfile())
	}
	return nil
}

// In-process tools may ask when a bridge is available. External drivers
// with a host interaction protocol require the bridge before admission.
func (a driverAdapter) usesInteractions() bool {
	return a.kind != officialDriver || a.caps.NeedsApprovalBridge
}

func (a driverAdapter) rootPermissions(requested driver.Permission, depth, nodes int) driver.Permission {
	if !a.caps.HostTasks || depth == 0 || a.taskNeedsNode && nodes <= 1 {
		requested &^= driver.Task
	}
	return requested
}

// Run the driver's exact mask and rule checks after the common intersection,
// including for catalog hints and preflight without a live parent.
func (a driverAdapter) admit(s driver.Selection, limits driver.Admission) (driver.Selection, error) {
	selected, err := s.Admit(a.caps, limits)
	if err == nil && a.checkSelection != nil {
		err = a.checkSelection(selected)
	}
	if err != nil {
		return driver.Selection{}, err
	}
	return selected, nil
}

func checkAntigravityRoot(params localipc.StartTurnParams, base rootCandidate) error {
	if params.NoAntigravity {
		return localipc.CommandError("unsupported_command")
	}
	if base.star != nil {
		return selectionFailure(driver.PermissionUnsupported)
	}
	return nil
}

func builtinDriverAdapters() []driverAdapter {
	return []driverAdapter{
		{
			id: driver.NativeID, name: "Native", kind: nativeDriver, caps: (native.Driver{}).Describe(),
			liveSteering: true, drawing: true,
			reuseTaskRun: true, validRef: idPattern.MatchString, prepare: prepareNative,
		},
		{
			id: codex.ID, name: "Codex", kind: officialDriver, caps: (codex.Driver{}).Describe(),
			liveSteering: true, drawing: true, route: codex.Route, routeInclusive: true, launchRejection: launchFailureCode,
			interrupted: codex.ErrInterrupted, validRef: codex.ValidThreadID,
			checkRegistration: codex.CheckRegistration, checkSelection: codex.CheckSelection, checkRootRef: checkCodexRootRef, prepare: prepareCodex,
		},
		{
			id: claude.ID, name: "Claude Code", kind: officialDriver, caps: (claude.Driver{}).Describe(),
			drawing: true, route: claude.Route, launchRejection: launchFailureCode,
			interrupted: claude.ErrInterrupted, interruptedUsage: true, validRef: claude.ValidSessionID,
			checkSelection: claude.CheckSelection, checkRootRef: checkBoundRootRef, checkChild: checkClaudeChild, prepare: prepareClaude,
		},
		{
			id: acp.ID, name: "ACP", kind: officialDriver, caps: (acp.Driver{}).Describe(),
			interrupted: acp.ErrInterrupted, validRef: acp.ValidSessionID,
			narrow: acp.Restrict, taskNeedsNode: true, taskHooks: acp.HostHooks,
			checkSelection: acp.CheckSelection, checkRootRef: checkBoundRootRef, prepare: prepareACP,
		},
		{
			id: antigravity.ID, name: "Antigravity CLI", kind: officialDriver, caps: (antigravity.Driver{}).Describe(),
			validRef:       idPattern.MatchString,
			checkRoot:      checkAntigravityRoot,
			checkSelection: antigravity.CheckSelection, checkRootRef: checkBoundRootRef, prepare: prepareAntigravity,
		},
	}
}

func checkProviderRef(_ driver.Selection, model string, provider *string) error {
	prefix, _, _ := strings.Cut(model, "/")
	if provider != nil && *provider != strings.TrimSpace(prefix) {
		return driver.InvalidSelection
	}
	return nil
}

func checkCodexRootRef(previous driver.Selection, model string, provider *string) error {
	if err := checkProviderRef(previous, model, provider); err != nil {
		return err
	}
	if previous.Driver != "" && model != previous.Model {
		return driver.BindingMismatch
	}
	return nil
}

func checkBoundRootRef(previous driver.Selection, model string, provider *string) error {
	if previous.Driver != "" && (model != previous.Model || provider != nil && *provider != previous.Provider) {
		return driver.BindingMismatch
	}
	return checkProviderRef(previous, model, provider)
}

func checkClaudeChild(req driver.NodeSpec, parent driver.Selection, first taskNode, next driver.Selection) error {
	if parent.Permission&driver.Task == 0 && first.started && first.selection.Permission&driver.Task != 0 {
		return driver.PermissionUnsupported
	}
	_, model, _ := driver.SplitModelRef(next.Model)
	if !claude.ValidModelID(model) {
		return driver.InvalidSelection
	}
	if req.TaskID != "" && req.Selection.Provider != "" && req.Selection.Provider != next.Provider {
		return driver.BindingMismatch
	}
	if req.Selection.RequestedMode == driver.Plan {
		return driver.StrictPlanUnsupported
	}
	return nil
}

// Acquire the workspace engine outside the tree lock. The caller releases
// a non-nil workspace even when validation fails. Handoff targets verify
// their last message under the Engine session lease.
func (c *Core) prepareRootWorkspace(a driverAdapter, path string, info os.FileInfo, id string, snapshot *providerconfig.Snapshot, ref string, fresh bool) (*workspace, error) {
	if a.kind != nativeDriver {
		return nil, nil
	}
	w, err := c.workspace(path, info, id, snapshot)
	if !fresh && errors.Is(err, errInvalidWorkspace) {
		return w, errWorkspaceMismatch
	}
	if err != nil || ref == "" {
		return w, err
	}
	err = native.ReadRoot(c.life, w.engine, ref, func(path string) bool { return workspaceMatches(path, info, id) })
	switch {
	case err == nil:
		return w, nil
	case errors.Is(err, fs.ErrNotExist):
		return w, errNotFound
	case errors.Is(err, native.ErrNotRoot):
		return w, errUnsupportedTree
	case errors.Is(err, native.ErrWorkspace):
		return w, errWorkspaceMismatch
	default:
		return w, commandError(errStorage, err)
	}
}

func prepareNative(_ *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	resolved, err := snapshot.Resolve(selected.Model)
	if err != nil {
		return driverBinding{}, err
	}
	selected.Model, selected.Provider = resolved.SelectionRef, resolved.ProviderID
	address, auth, err := nativeConnection(resolved)
	if err != nil {
		return driverBinding{}, err
	}
	return driverBinding{
		selection: selected, modelID: resolved.ModelID, effort: resolved.ReasoningEffort,
		protocol: resolved.Protocol, address: address, authFields: auth,
		bind: func(in driverOpen) (driver.Driver, error) {
			b := native.Binding{CompactModel: in.evidence.Compact.Model}
			if point := in.point; point != nil {
				if !point.NativeEvidence() {
					return nil, driver.HandoffResumeUnverified
				}
				b.ResumeHandoff = &native.Progress{LastMessageID: point.LastMessageID, SHA256: point.NativeSHA256}
			}
			if err := in.workspace.engine.PrepareModel(*resolved); err != nil {
				return nil, err
			}
			return native.NewDriver(in.workspace.engine, b), nil
		},
	}, nil
}

// Use the same model syntax for catalog hints, snapshot admission and launch.
func validDriverModelID(driverID, model string) bool {
	switch driverID {
	case claude.ID:
		return claude.ValidModelID(model)
	case antigravity.ID:
		return antigravity.ValidModelID(model)
	}
	return true
}

func resolveOfficial(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, providerconfig.OfficialInstance, error) {
	provider, model, ok := driver.SplitModelRef(selected.Model)
	if !ok || !validDriverModelID(selected.Driver, model) {
		return driverBinding{}, providerconfig.OfficialInstance{}, driver.InvalidSelection
	}
	instance, err := snapshot.OfficialInstance(selected.Driver, provider)
	if err != nil {
		return driverBinding{}, instance, err
	}
	var scope string
	if instance.AuthMode() == "local" {
		scope, err = agentenv.OfficialScopeContext(c.life, instance, c.configDir, c.inspectionWorkspaces())
	} else {
		scope, err = agentenv.OfficialScope(instance)
	}
	selected.Provider = provider
	// A provider configured for approvals can narrow Full. Record the
	// effective tier so switching models or delegating cannot regain it.
	if instance.PermissionMode() == "approval" && selected.PermissionTier == driver.TierFull {
		selected.PermissionTier = driver.TierWork
	}
	return driverBinding{selection: selected, modelID: model, effort: instance.ModelEffort(model), scope: officialScope(scope),
		protocol: instance.ACPProfile(), address: instance.AuthMode(), permissionMode: instance.PermissionMode()}, instance, err
}

func prepareAntigravity(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(in driverOpen) (driver.Driver, error) {
		b := antigravity.Binding{ModelID: binding.modelID, Scope: string(binding.scope)}
		if in.saved != nil {
			b.ConversationID = in.saved.agyConversationID
			b.PriorStep = in.saved.point.AgyStep
		}
		if in.point != nil {
			if *in.point != in.saved.point || in.saved.progressRun != in.saved.effectiveRun ||
				in.saved.scope != binding.scope || !v2OfficialRef.MatchString(b.ConversationID) {
				return nil, driver.HandoffResumeUnverified
			}
			b.ResumeHandoff = *in.point
		}
		return antigravity.NewDriver(instance, c.configDir, !c.log.Persistent(), b, c.shouldWithholdInput), nil
	}
	return binding, nil
}

func prepareCodex(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(in driverOpen) (driver.Driver, error) {
		b := codex.Binding{ModelID: binding.modelID, EffortPermit: in.effortPermit}
		if prior := in.saved; prior != nil {
			b.PriorUsage = prior.usage
			b.RegistrationLanguage, b.PriorToolsSHA256 = prior.registrationLanguage, prior.toolsSHA256
		}
		if point := in.point; point != nil {
			if !point.CodexEvidence() {
				return nil, driver.HandoffResumeUnverified
			}
			b.ResumeHandoff = &codex.Progress{TurnID: point.TurnID, ToolsSHA256: point.ToolsSHA256}
		}
		return codex.NewDriver(instance, c.configDir, !c.log.Persistent(), c.codexPolicy, string(binding.scope), b), nil
	}
	return binding, nil
}

func prepareClaude(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(in driverOpen) (driver.Driver, error) {
		b := claude.Binding{ModelID: binding.modelID, Scope: string(binding.scope), EffortPermit: in.effortPermit}
		if in.saved != nil {
			b.PriorCost = in.saved.usage.Cost
		}
		return claude.NewDriver(instance, c.configDir, !c.log.Persistent(), b), nil
	}
	return binding, nil
}

func prepareACP(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	profile, err := acp.ProfileFor(instance)
	if err != nil {
		return driverBinding{}, err
	}
	binding.profile = new(acpProfileRecord(profile))
	binding.freezeEffort = profile.Name == providerconfig.LocalCommandACPProfile
	if mode := instance.ACPMode(); mode != "" {
		binding.modeDigest = bindingHash(mode)
	}
	binding.bind = func(in driverOpen) (driver.Driver, error) {
		backend := acp.NewDriver(instance, c.configDir, !c.log.Persistent(), acp.Binding{ModelID: binding.modelID, Scope: string(binding.scope)})
		if prior := in.saved; prior != nil {
			return backend.ResumeBinding(in.spec.Selection.BackendRef, acp.Profile(prior.acpProfile), prior.ruleFree, in.spec.Child)
		}
		return backend, nil
	}
	return binding, nil
}
