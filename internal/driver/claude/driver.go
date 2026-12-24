// Package claude binds a StarsCode session to a managed Claude Code process.
package claude

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	ID            = providerconfig.ClaudeDriver
	PinnedVersion = agentenv.ClaudeVersion
	LimitedSteps  = driver.SelectionError("step_limit_unsupported")
	startupWait   = 10 * time.Second
)

var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func ValidSessionID(id string) bool { return sessionIDPattern.MatchString(id) }

// ValidModelID reports whether a model name can be passed to Claude Code.
func ValidModelID(model string) bool {
	return model != "" && !strings.HasPrefix(model, "-") && !strings.ContainsFunc(model, unicode.IsControl)
}

var ErrInterrupted = fmt.Errorf("Claude Code interrupted the turn: %w", context.Canceled)

type Binding struct {
	ModelID      string
	EffortPermit *agentenv.EffortPermit
	Scope        string
	PriorCost    providerapi.Cost
}

type Driver struct {
	binding   Binding
	instance  providerconfig.OfficialInstance
	configDir string
	ephemeral bool
}

var _ driver.Driver = Driver{}

func NewDriver(instance providerconfig.OfficialInstance, configDir string, ephemeral bool, binding Binding) Driver {
	return Driver{binding: binding, instance: instance, configDir: configDir, ephemeral: ephemeral}
}

func (Driver) Describe() driver.Capabilities {
	return driver.Capabilities{
		Modes: []driver.Mode{driver.Agent}, Effects: driver.MutatingEffects | driver.Task, PermissionRules: true,
		CanBeChild: true, HostTasks: true, NativeResume: true, NeedsApprovalBridge: true, ContextRecall: true, TaskNotebook: true,
		Workflow: driver.WorkflowRequiresMutating, InheritedApproval: true, Registration: driver.RegisterTaskTools | driver.RegisterDrawing,
		TextContext: true, DeliveryReceipt: true, SupportsHandoff: true,
		ImageInput: true, MaxImagesPerTurn: maxImagesPerTurn, MaxImageBytes: maxImageBytes,
		MaxImageRequestBytes: maxImageRequestBytes, ContextUsage: true, Notifications: true,
	}
}

// CheckSelection validates the two supported tool registration profiles.
func CheckSelection(s driver.Selection) error {
	_, err := selectionDenials(s)
	return err
}

func selectionDenials(s driver.Selection) ([]string, error) {
	if s.Driver != ID {
		return nil, driver.BindingMismatch
	}
	if err := s.CheckOfficialTier(); err != nil {
		return nil, err
	}
	if s.RequestedMode != driver.Agent || s.Mode != driver.Agent {
		return nil, driver.InvalidSelection
	}
	if s.Permission != driver.MutatingEffects && s.Permission != driver.MutatingEffects|driver.Task {
		return nil, driver.PermissionUnsupported
	}
	return nativeDenials(s.PermissionRules)
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.Selection.BackendRef != "" {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, "", spec)
}

func (d Driver) Resume(ctx context.Context, backendRef string, spec driver.TurnSpec) (driver.Handle, error) {
	if !ValidSessionID(backendRef) || backendRef != spec.Selection.BackendRef {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, backendRef, spec)
}

func (d Driver) bind(ctx context.Context, ref string, spec driver.TurnSpec) (_ driver.Handle, err error) {
	if d.ephemeral {
		return nil, fmt.Errorf("%w: Claude Code requires persistent authentication", providerconfig.ConfigError)
	}
	names, err := selectionDenials(spec.Selection)
	if err != nil {
		return nil, err
	}
	if err := spec.CheckHostTools(d.Describe()); err != nil {
		return nil, err
	}
	provider, model, ok := driver.SplitModelRef(spec.Selection.Model)
	if !ok || d.instance.Driver() != ID || !driver.ValidMachineID(d.instance.ID()) ||
		provider != d.instance.ID() || provider != spec.Selection.Provider || model != d.binding.ModelID || !ValidModelID(model) {
		return nil, driver.BindingMismatch
	}
	effort := spec.EffectiveEffort(d.instance.ModelEffort(model))
	if !d.binding.EffortPermit.Matches(ID, model, effort) {
		return nil, driver.InvalidSelection
	}

	startup, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	if err := workError(startup); err != nil {
		return nil, err
	}
	launch, err := agentenv.PrepareContext(startup, d.instance, d.configDir, spec.Workspace, d.ephemeral)
	if err != nil {
		return nil, err
	}
	defer launch.Use.ReleaseOnError(&err)
	if !d.binding.EffortPermit.Allows(launch, ID, model, effort) {
		return nil, driver.InvalidSelection
	}
	if launch.OfficialScope != d.binding.Scope {
		return nil, driver.BindingMismatch
	}
	if err := probeVersion(startup, launch); err != nil {
		return nil, fmt.Errorf("%w: Claude Code version probe: %w", providerconfig.ConfigError, err)
	}
	if err := workError(startup); err != nil {
		return nil, err
	}

	source, sessionFlag := "resume", "--resume="
	if ref == "" {
		ref = newSessionID()
		source, sessionFlag = "startup", "--session-id="
	}
	denied := disallowedTools
	permissionMode := "default"
	if spec.FullAccess(d.instance.PermissionMode() == "full") {
		permissionMode = "bypassPermissions"
	}
	args := launch.ArgsPrefix
	if spec.HostTools != (driver.HostTools{}) {
		denied = disallowedDelegation
		args = append(args, "--mcp-config", taskMCPConfig)
		launch.Env = append(launch.Env, "MCP_CONNECTION_NONBLOCKING=0")
	}
	if len(names) != 0 {
		denied += "," + strings.Join(names, ",")
		startup = context.WithValue(startup, requiredDenialsKey{}, names)
	}
	args = append(args,
		"-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--include-partial-messages", "--replay-user-messages",
		"--setting-sources=", "--strict-mcp-config",
		"--permission-mode", permissionMode, "--permission-prompt-tool", "stdio",
		"--tools", launchTools(), "--disallowedTools", denied,
		"--model", model, sessionFlag+ref,
	)
	args = withEffort(args, effort)
	if !d.binding.EffortPermit.Current(agentenv.Account{}) {
		return nil, driver.InvalidSelection
	}
	h, err := bindSession(ctx, startup, launchCommand(launch, args...), ref, launch.ClaudeVersion, source, permissionMode, spec, d.binding)
	if err != nil {
		return nil, err
	}
	h.use = launch.Use
	h.effortPermit = d.binding.EffortPermit
	return h, nil
}

func withEffort(args []string, effort string) []string {
	if effort == "" {
		return args
	}
	return append(args, "--effort", effort)
}

func newSessionID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
