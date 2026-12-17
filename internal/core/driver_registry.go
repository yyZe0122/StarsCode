package core

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type driverKind uint8

const (
	inProcessDriver driverKind = iota
	nativeDriver
	officialDriver
)

type driverAdapter struct {
	id, name         string
	kind             driverKind
	caps             driver.Capabilities
	reuseTaskRun     bool // The parent can execute this child with its own meter.
	interrupted      error
	interruptedUsage bool
	limitedSteps     error
	validRef         func(string) bool
	checkSelection   func(driver.Selection) error
	checkRootRef     func(previous driver.Selection, model string, provider *string) error
	checkChild       func(req driver.NodeSpec, parent driver.Selection, first taskNode, next driver.Selection) error
	prepare          func(*Core, *providerconfig.Snapshot, driver.Selection) (driverBinding, error)
}

type driverBinding struct {
	selection                     driver.Selection
	modelID                       string
	effort                        string
	permissionMode                string
	acpMode                       string
	protocol, address, authFields string
	scope                         officialScope
	profile                       *acpProfileRecord
	bind                          func(w *workspace, ref string, saved *rootBackend) (driver.Driver, error)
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
	return entry, ok
}

// Narrow a copy of the shared ACP adapter before permission admission.
// Kimi uses the same protocol but cannot host tasks or run as a child.
func (a *driverAdapter) restrictACP(snapshot *providerconfig.Snapshot, model string) error {
	if a.id != acp.ID {
		return nil
	}
	provider, _, _ := driver.SplitModelRef(model)
	instance, err := snapshot.OfficialInstance(acp.ID, provider)
	if err != nil {
		return err
	}
	profile, _ := agentenv.DescribeACPProfile(instance.ACPProfile())
	a.caps.HostTasks = a.caps.HostTasks && profile.Capabilities.HostTasks
	a.caps.CanBeChild = a.caps.CanBeChild && profile.Name == providerconfig.LocalCommandACPProfile
	return nil
}

func builtinDriverAdapters() []driverAdapter {
	return []driverAdapter{
		{
			id: driver.NativeID, name: "Native", kind: nativeDriver, caps: (native.Driver{}).Describe(),
			reuseTaskRun: true, validRef: idPattern.MatchString, prepare: prepareNative,
		},
		{
			id: codex.ID, name: "Codex", kind: officialDriver, caps: (codex.Driver{}).Describe(),
			interrupted: codex.ErrInterrupted, limitedSteps: codex.LimitedSteps, validRef: codex.ValidThreadID,
			checkSelection: codex.CheckSelection, checkRootRef: checkCodexRootRef, prepare: prepareCodex,
		},
		{
			id: claude.ID, name: "Claude Code", kind: officialDriver, caps: (claude.Driver{}).Describe(),
			interrupted: claude.ErrInterrupted, interruptedUsage: true, limitedSteps: claude.LimitedSteps, validRef: claude.ValidSessionID,
			checkSelection: claude.CheckSelection, checkRootRef: checkBoundRootRef, checkChild: checkClaudeChild, prepare: prepareClaude,
		},
		{
			id: acp.ID, name: "ACP", kind: officialDriver, caps: (acp.Driver{}).Describe(),
			interrupted: acp.ErrInterrupted, limitedSteps: acp.LimitedSteps, validRef: acp.ValidSessionID,
			checkSelection: acp.CheckSelection, checkRootRef: checkBoundRootRef, prepare: prepareACP,
		},
		{
			id: antigravity.ID, name: "Antigravity CLI", kind: officialDriver, caps: (antigravity.Driver{}).Describe(),
			limitedSteps: antigravity.LimitedSteps, validRef: idPattern.MatchString,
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
		bind: func(w *workspace, _ string, _ *rootBackend) (driver.Driver, error) {
			if err := w.engine.PrepareModel(*resolved); err != nil {
				return nil, err
			}
			return native.NewDriver(w.engine), nil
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
	if instance.AuthMode() == "local" && (instance.Driver() == codex.ID || instance.Driver() == acp.ID || instance.Driver() == antigravity.ID) {
		scope, err = agentenv.OfficialScopeContext(c.life, instance, c.configDir, c.inspectionWorkspaces())
	} else {
		scope, err = agentenv.OfficialScope(instance)
	}
	selected.Provider = provider
	return driverBinding{selection: selected, modelID: model, effort: instance.ModelEffort(model), scope: officialScope(scope),
		protocol: instance.ACPProfile(), address: instance.AuthMode(), permissionMode: instance.PermissionMode()}, instance, err
}

func prepareAntigravity(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(_ *workspace, _ string, saved *rootBackend) (driver.Driver, error) {
		var conversation string
		if saved != nil {
			conversation = saved.agyConversationID
			if conversation == "" {
				return nil, driver.BindingMismatch
			}
		}
		return antigravity.NewDriver(instance, c.configDir, !c.log.Persistent(), string(binding.scope), conversation, c.shouldWithholdInput), nil
	}
	return binding, nil
}

func prepareCodex(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(*workspace, string, *rootBackend) (driver.Driver, error) {
		return codex.NewDriver(instance, c.configDir, !c.log.Persistent(), c.codexPolicy, string(binding.scope)), nil
	}
	return binding, nil
}

func prepareClaude(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	binding.bind = func(*workspace, string, *rootBackend) (driver.Driver, error) {
		return claude.NewDriver(instance, c.configDir, !c.log.Persistent()), nil
	}
	return binding, nil
}

func prepareACP(c *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
	binding, instance, err := resolveOfficial(c, snapshot, selected)
	if err != nil {
		return driverBinding{}, err
	}
	profile, ok := agentenv.DescribeACPProfile(instance.ACPProfile())
	if !ok {
		return driverBinding{}, fmt.Errorf("%w: provider[%q].acp_profile: ACP has no verified authentication directory mapping", providerconfig.ConfigError, instance.ID())
	}
	binding.profile = &acpProfileRecord{Name: profile.Name, Version: profile.Version}
	binding.acpMode = instance.ACPMode()
	binding.bind = func(_ *workspace, ref string, saved *rootBackend) (driver.Driver, error) {
		if saved != nil && saved.acpProfile != *binding.profile {
			return nil, driver.BindingMismatch
		}
		backend := acp.NewDriver(instance, c.configDir, !c.log.Persistent(), string(binding.scope))
		if saved != nil && saved.ruleFree {
			backend = backend.WithVerifiedRuleFreeRef(ref)
		}
		return backend, nil
	}
	return binding, nil
}
