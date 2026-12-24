// Package acp binds StarsCode sessions to managed ACP v1 Agent processes.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	ID                = providerconfig.ACPDriver
	ErrAuthRequired   = driver.SelectionError("auth_required")
	ErrUnknownSession = driver.SelectionError("unknown_session")
	LimitedSteps      = driver.SelectionError("step_limit_unsupported")

	startupWait       = 10 * time.Second
	maxSessionIDBytes = 4 << 10
)

// ErrInterrupted identifies an independently cancelled ACP prompt.
var ErrInterrupted = fmt.Errorf("ACP Agent interrupted the turn: %w", context.Canceled)

// ErrResumeUnavailable is only emitted after a valid local-command
// initialize response, before creating, loading or prompting a session.
var ErrResumeUnavailable = fmt.Errorf("ACP initialize advertised neither resume nor load: %w", driver.ResumeUnsupported)

// Profile is resolved from the pinned product, never an agent's self-report.
type Profile struct {
	Name, Version string
}

func describeProfile(provider, name string) (agentenv.ACPProfile, error) {
	p, ok := agentenv.DescribeACPProfile(name)
	if !ok {
		return agentenv.ACPProfile{}, fmt.Errorf("%w: provider[%q].acp_profile: ACP has no verified authentication directory mapping", providerconfig.ConfigError, provider)
	}
	return p, nil
}

func ProfileFor(instance providerconfig.OfficialInstance) (Profile, error) {
	p, err := describeProfile(instance.ID(), instance.ACPProfile())
	return Profile{Name: p.Name, Version: p.Version}, err
}

func Restrict(caps *driver.Capabilities, provider, name string) error {
	p, err := describeProfile(provider, name)
	RestrictProfile(caps, p)
	return err
}

// RestrictProfile applies the same static ceiling at catalog and admission.
func RestrictProfile(caps *driver.Capabilities, p agentenv.ACPProfile) {
	limits := p.Capabilities
	local := p.Name == providerconfig.LocalCommandACPProfile
	caps.StrictPlan = caps.StrictPlan && limits.StrictPlan
	caps.HostTasks = caps.HostTasks && local && limits.HostTasks
	caps.CanBeChild = caps.CanBeChild && local
	caps.Workflow, caps.InheritedApproval = driver.NoWorkflow, false
	caps.Registration &= driver.RegisterTaskTools
	if !caps.HostTasks {
		caps.Effects &^= driver.Task
		caps.Registration = 0
	}
	caps.NeedsApprovalBridge = caps.NeedsApprovalBridge || limits.NeedsApprovalBridge
	caps.NativeResume = caps.NativeResume && limits.NativeResume
	caps.TextContext = caps.TextContext && limits.TextContext
	caps.DeliveryReceipt = caps.DeliveryReceipt && limits.DeliveryReceipt
	caps.SupportsHandoff = caps.SupportsHandoff && limits.SupportsHandoff && caps.AcceptsHandoff()
	caps.StructuredHistory, caps.ContextRecall, caps.ProgressProof, caps.TaskNotebook = false, false, false, false
}

// HostHooks exposes only the registered MCP operations, never a second
// route to admit or look up a child.
func HostHooks(tasks driver.TaskHooks, tools driver.HostTools) driver.TaskHooks {
	hooks := driver.TaskHooks{Parent: tasks.Parent, Cancel: tasks.Cancel}
	if tools.TaskRegistered {
		hooks.Dispatch, hooks.ListModels = tasks.Dispatch, tasks.ListModels
		hooks.Directory, hooks.ToolTimeout = tasks.Directory, tasks.ToolTimeout
	}
	return hooks
}

type Binding struct {
	ModelID, Scope string
}

type Driver struct {
	modelID             string
	instance            providerconfig.OfficialInstance
	configDir           string
	ephemeral           bool
	scope               string
	prepareLaunch       func(providerconfig.OfficialInstance, string, string, bool) (agentenv.Launch, error)
	ruleOrigins         *sync.Map
	verifiedRuleFreeRef string
	fixtureRules        ruleDelivery
}

var _ driver.Driver = Driver{}

func NewDriver(instance providerconfig.OfficialInstance, configDir string, ephemeral bool, binding Binding) Driver {
	return Driver{
		instance: instance, configDir: configDir, ephemeral: ephemeral, scope: binding.Scope, modelID: binding.ModelID,
		ruleOrigins: &sync.Map{},
	}
}

// ResumeBinding checks the host's committed profile before any launch.
// Named profiles receive per-turn rules in the prompt, never as session state.
func (d Driver) ResumeBinding(ref string, prior Profile, ruleFree, child bool) (Driver, error) {
	p, err := ProfileFor(d.instance)
	if err != nil {
		return Driver{}, err
	}
	if child {
		if p.Name != providerconfig.LocalCommandACPProfile {
			return Driver{}, driver.PermissionUnsupported
		}
	} else if prior != p {
		return Driver{}, driver.BindingMismatch
	}
	if ruleFree {
		return d.WithVerifiedRuleFreeRef(ref), nil
	}
	return d, nil
}

// WithVerifiedRuleFreeRef supplies the host's proof that this continuation in
// the same instance and workspace has never received nonempty system rules.
func (d Driver) WithVerifiedRuleFreeRef(ref string) Driver {
	d.verifiedRuleFreeRef = ref
	return d
}

func (d Driver) Describe() driver.Capabilities {
	caps := driver.Capabilities{
		Modes: []driver.Mode{driver.Agent}, Effects: driver.AllEffects, HostTasks: true, CanBeChild: true,
		Registration: driver.RegisterTaskTools,
		ImageInput:   true, MaxImagesPerTurn: providerapi.MaxImagesPerTurn, MaxImageBytes: providerapi.MaxInputImageBytes,
		MaxImageRequestBytes: maxImageRequestBytes,
		ContextUsage:         true, PlanUpdates: true, CommandUpdates: true, Notifications: true,
		NeedsApprovalBridge: true, NativeResume: true, TextContext: true, DeliveryReceipt: true, SupportsHandoff: true,
	}
	if d.instance.Driver() == ID {
		p, _ := agentenv.DescribeACPProfile(d.instance.ACPProfile())
		RestrictProfile(&caps, p)
	}
	return caps
}

// CheckSelection validates the ACP mode and effective permission profile.
func CheckSelection(s driver.Selection) error {
	if s.Driver != ID {
		return driver.BindingMismatch
	}
	if err := s.CheckOfficialTier(); err != nil {
		return err
	}
	if s.PermissionRules.Restricted {
		return driver.OfficialPermissionUnavailable
	}
	if s.RequestedMode != driver.Agent || s.Mode != driver.Agent {
		return driver.InvalidSelection
	}
	if s.Permission != driver.MutatingEffects && s.Permission != driver.AllEffects {
		return driver.PermissionUnsupported
	}
	return nil
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.Selection.BackendRef != "" {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, "", spec)
}

func (d Driver) Resume(ctx context.Context, ref string, spec driver.TurnSpec) (driver.Handle, error) {
	if !ValidSessionID(ref) || ref != spec.Selection.BackendRef {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, ref, spec)
}

func (d Driver) checkBinding(spec driver.TurnSpec) error {
	if d.instance.ACPProfile() == providerconfig.LocalCommandACPProfile {
		if spec.RequireApproval {
			return driver.PermissionUnsupported
		}
		effort := spec.EffectiveEffort(d.instance.ModelEffort(d.modelID))
		if effort != "" && !providerconfig.ValidACPThoughtLevel(effort) {
			return driver.InvalidSelection
		}
	} else if spec.EffectiveEffort("") != "" {
		return driver.InvalidSelection
	}
	if d.ephemeral {
		return fmt.Errorf("%w: ACP requires persistent authentication", providerconfig.ConfigError)
	}
	s := spec.Selection
	provider, model, ok := driver.SplitModelRef(s.Model)
	if !ok || d.instance.Driver() != ID || s.Driver != ID || !driver.ValidMachineID(d.instance.ID()) ||
		provider != d.instance.ID() || provider != s.Provider || model != d.modelID ||
		strings.ContainsFunc(model, unicode.IsControl) {
		return driver.BindingMismatch
	}
	if err := CheckSelection(s); err != nil {
		return err
	}
	if err := spec.CheckHostTools(d.Describe()); err != nil {
		return err
	}
	if !filepath.IsAbs(spec.Workspace) || !utf8.ValidString(spec.Workspace) {
		return errWorkspace
	}
	return nil
}

var errWorkspace = errors.New("ACP requires a verified absolute workspace directory")

func verifyLaunch(workspace string, launch agentenv.Launch) error {
	if !filepath.IsAbs(launch.Path) || !utf8.ValidString(launch.Path) {
		return errors.New("ACP requires a prepared absolute executable path")
	}
	if launch.Env == nil {
		return errors.New("ACP requires a prepared child environment")
	}
	if !filepath.IsAbs(launch.Dir) || !utf8.ValidString(launch.Dir) {
		return errWorkspace
	}
	working, err := os.Stat(launch.Dir)
	if err != nil || !working.IsDir() {
		return errWorkspace
	}
	requested, err := os.Stat(workspace)
	if err != nil || !os.SameFile(working, requested) {
		return errWorkspace
	}
	return nil
}

func (d Driver) bind(work context.Context, ref string, spec driver.TurnSpec) (_ driver.Handle, err error) {
	if err := d.checkBinding(spec); err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(work, startupWait)
	defer cancel()
	if err := contextError(startup); err != nil {
		return nil, err
	}
	var launch agentenv.Launch
	if d.prepareLaunch == nil {
		launch, err = agentenv.PrepareContext(startup, d.instance, d.configDir, spec.Workspace, d.ephemeral)
	} else {
		launch, err = d.prepareLaunch(d.instance, d.configDir, spec.Workspace, d.ephemeral)
	}
	if err != nil {
		return nil, err
	}
	defer launch.Use.ReleaseOnError(&err)
	if launch.OfficialScope != d.scope {
		return nil, driver.BindingMismatch
	}
	if err := verifyLaunch(spec.Workspace, launch); err != nil {
		return nil, err
	}
	if err := contextError(startup); err != nil {
		return nil, err
	}
	t, err := startTransport(work, launch)
	if err != nil {
		return nil, err
	}
	type binding struct {
		handle *Handle
		err    error
	}
	bound := make(chan binding, 1)
	go func() {
		h, err := d.bindSession(startup, t, launch, ref, spec)
		if err == nil {
			h.use = launch.Use
		}
		bound <- binding{h, err}
		if err == nil {
			h.serve()
		}
	}()
	outcome := <-bound
	if outcome.err != nil {
		return nil, outcome.err
	}
	return outcome.handle, nil
}

func (d Driver) bindSession(startup context.Context, t *transport, launch agentenv.Launch, ref string, spec driver.TurnSpec) (_ *Handle, err error) {
	method := "initialize"
	defer func() {
		if err != nil {
			cleanup := t.reclaimAfter(startup, err)
			if err == ErrResumeUnavailable && cleanup == nil && startup.Err() == nil {
				// Only this exact, fully reclaimed failure proves no prompt
				// was sent. Mixed failures follow ordinary error handling.
				return
			}
			failure := fmt.Errorf("ACP instance %q %s: %w", d.instance.ID(), method, err)
			if errors.Is(err, ErrAuthRequired) {
				if diagnostic, ok := agentenv.ACPLoginDiagnostic(d.instance); ok {
					failure = fmt.Errorf("%w: %w", err, diagnostic)
				}
			}
			err = errors.Join(failure, cleanup)
		}
	}()

	local := d.instance.ACPProfile() == providerconfig.LocalCommandACPProfile
	caps, err := t.initialize(startup, local)
	if err != nil {
		return nil, err
	}
	if caps.resumeMethod == "" && (ref != "" || !local) {
		if local {
			return nil, ErrResumeUnavailable
		}
		return nil, driver.ResumeUnsupported
	}

	method = "session/new"
	params := sessionParams{Cwd: launch.Dir, SessionID: ref}
	if ref != "" {
		method = caps.resumeMethod
	}
	inline := d.instance.ACPProfile() != "" && !d.ruleDelivery().appendNew
	if !inline {
		params.SystemPrompt, err = d.planRules(launch, ref, caps.SystemPrompt, spec.Rules)
	}
	h := &Handle{
		caps: caps.Capabilities, child: spec.Child,
		transport: t, turns: make(chan turnRequest), modelID: d.modelID, resuming: ref != "",
		rules: spec.Rules, ruleErr: err, inlineRules: inline,
		workspace: launch.Dir, kimi: d.instance.ACPProfile() == providerconfig.KimiCodeACPProfile,
		priorTools: make(map[string]struct{}), idleTurns: make(map[string]struct{}),
	}
	if h.kimi {
		h.modeID = "yolo"
		if !spec.FullAccess(d.instance.PermissionMode() == "full") {
			h.modeID = kimiDefaultMode
		}
	}
	if local {
		h.local = &localSelection{instance: d.instance.ID(), mode: d.instance.ACPMode(),
			effort: spec.EffectiveEffort(d.instance.ModelEffort(d.modelID))}
	}
	if spec.TaskRegistered {
		var server mcpServer
		h.bridge, server, err = t.newTaskBridge(spec)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err != nil {
				h.bridge.close()
			}
		}()
		params.MCPServers = []mcpServer{server}
	}
	fields, err := h.openSession(startup, method, params)
	if err != nil {
		return nil, err
	}
	if h.kimi {
		if err := h.checkKimiMode(fields); err != nil {
			return nil, err
		}
	}
	if ref == "" {
		d.rememberRules(launch, h.ref, params.SystemPrompt == nil)
	}
	if local {
		h.modelErr = h.local.bindOptions(fields)
		bound := h.local.options
		for _, update := range h.initial {
			if h.modelErr != nil {
				break
			}
			h.modelErr = h.checkSelectionUpdate(update)
		}
		// Earlier notifications cannot override the binding's offered choices.
		h.local.options = bound
		if errors.Is(h.modelErr, errModelDrift) {
			return nil, h.modelErr
		}
	} else {
		h.model, h.modelErr = readModel(fields["configOptions"], d.modelID)
	}
	return h, nil
}

func (h *Handle) openSession(startup context.Context, method string, params sessionParams) (map[string]json.RawMessage, error) {
	ref := params.SessionID
	var earlyRef string
	raw, err := h.transport.call(startup, method, params, func(m rpcMessage) error {
		if m.method != "session/update" {
			return nil
		}
		id, update, err := readUpdate(m)
		if err != nil {
			return err
		}
		if (ref != "" && ref != id) || (earlyRef != "" && earlyRef != id) {
			return errSessionUpdateID
		}
		earlyRef = id
		live := method != "session/load"
		h.notePrePromptTool(update, live)
		if live {
			return h.beforePrompt(update)
		}
		if kind, _ := readString(update["sessionUpdate"]); kind == "user_message_chunk" {
			block, _ := decodeObject(update["content"])
			if format, _ := readString(block["type"]); format == "image" && !validHistoryImage(block) {
				return errInvalidUpdate
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	boundRef, err := sessionResult(raw, ref)
	if err != nil {
		return nil, err
	}
	if earlyRef != "" && earlyRef != boundRef {
		return nil, errSessionUpdateID
	}
	if err := h.transport.checkLive(startup); err != nil {
		return nil, err
	}
	h.ref = boundRef
	fields, _ := decodeObject(raw)
	// Some adapters announce the initial selector snapshot before replying.
	// Never source it from replayed history or override an explicit snapshot.
	if absentOrNull(fields["configOptions"]) && method != "session/load" && !h.kimi {
		for _, update := range h.initial {
			if kind, _ := readString(update["sessionUpdate"]); kind == "config_option_update" {
				fields["configOptions"] = update["configOptions"]
			}
		}
	}
	return fields, nil
}

type sessionParams struct {
	Cwd          string        `json:"cwd"`
	MCPServers   mcpServers    `json:"mcpServers"`
	SessionID    string        `json:"sessionId,omitempty"`
	SystemPrompt *systemPrompt `json:"systemPrompt,omitempty"`
}

// ValidSessionID validates an opaque ACP session ID without normalizing it.
func ValidSessionID(id string) bool {
	return id != "" && len(id) <= maxSessionIDBytes && utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl)
}

func sessionResult(raw json.RawMessage, ref string) (string, error) {
	fields, ok := decodeObject(raw)
	if ok {
		value := fields["sessionId"]
		if ref != "" && value == nil {
			return ref, nil
		}
		if id, valid := readSessionID(value); valid && (ref == "" || id == ref) {
			return id, nil
		}
	}
	return "", providerapi.WithFailure(errors.New("invalid session binding result"), providerapi.OfficialFailure(ID, "protocol_invalid"))
}

type Handle struct {
	caps         Capabilities
	child        bool
	bridge       *taskBridge
	initial      []map[string]json.RawMessage
	initialBytes int
	use          agentenv.InstallationUse
	transport    *transport
	ref          string
	resuming     bool
	turns        chan turnRequest
	ran          atomic.Bool

	// After binding, only the receiver accesses the model and mode snapshots.
	modelID               string
	model                 modelSelector
	modelErr              error
	modeID, mode          string // requested and currently expected ACP mode
	rules                 driver.RuleBundle
	inlineRules           bool
	ruleErr               error
	workspace             string
	kimi                  bool
	local                 *localSelection
	priorTools, idleTurns map[string]struct{}
}

var _ driver.Handle = (*Handle)(nil)

func (h *Handle) Ref() string { return h.ref }

func (h *Handle) Close(cleanup context.Context) error {
	defer h.use.Release()
	t := h.transport
	if cleanup == nil {
		cleanup = context.Background()
	}
	at := cleanupStart(context.Background(), context.Cause(cleanup))
	t.budget.closeAt(cleanup, at)
	t.closeNow(driver.Cancellation{At: at, Cause: context.Canceled})
	<-t.cleaned
	if err := reclaimError(*t.reclaimed.Load()); err != nil {
		return errors.Join(t.idleFault, err)
	}
	return t.idleFault
}
