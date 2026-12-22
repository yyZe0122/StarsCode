// Package antigravity runs one text turn per managed Antigravity CLI process.
package antigravity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	ID           = providerconfig.AntigravityDriver
	LimitedSteps = driver.SelectionError("step_limit_unsupported")
)

var (
	refPattern          = regexp.MustCompile(`^[0-9a-f]{32}$`)
	conversationPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	errInput            = errors.New("could not deliver Antigravity user input")
	errExit             = errors.New("Antigravity CLI failed; check the official login, model and permissions")
)

type Binding struct {
	ModelID, Scope, ConversationID string
	PriorStep                      int64
	ResumeHandoff                  driver.ResumePoint
}

type Driver struct {
	modelID      string
	instance     providerconfig.OfficialInstance
	configDir    string
	ephemeral    bool
	scope        string
	conversation string
	priorStep    int64
	point        driver.ResumePoint
	withhold     func(string) bool
}

func NewDriver(instance providerconfig.OfficialInstance, configDir string, ephemeral bool, binding Binding, withhold func(string) bool) Driver {
	return Driver{instance: instance, configDir: configDir, ephemeral: ephemeral, modelID: binding.ModelID, scope: binding.Scope,
		conversation: binding.ConversationID, priorStep: binding.PriorStep, point: binding.ResumeHandoff, withhold: withhold}
}

func (Driver) Describe() driver.Capabilities {
	return driver.Capabilities{Modes: []driver.Mode{driver.Agent}, Effects: driver.MutatingEffects, NativeResume: true,
		TextContext: true, DeliveryReceipt: true, ProgressProof: true, SupportsHandoff: true}
}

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
	if s.Mode != driver.Agent || s.RequestedMode != driver.Agent || s.Role == driver.RoleExplore {
		return driver.StrictPlanUnsupported
	}
	if s.Permission != driver.MutatingEffects {
		return driver.PermissionUnsupported
	}
	return nil
}

func permissionArgs(args []string, spec driver.TurnSpec, instanceFull bool) ([]string, string) {
	if spec.FullAccess(instanceFull) {
		return append(args, "--dangerously-skip-permissions"), "always-proceed"
	}
	return args, "request-review"
}

func ValidModelID(model string) bool {
	return driver.SelectionValue(model) && !strings.HasPrefix(model, "-") && !strings.ContainsFunc(model, unicode.IsControl)
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.Selection.BackendRef != "" || d.conversation != "" || d.point != (driver.ResumePoint{}) || d.priorStep != 0 {
		return nil, driver.BindingMismatch
	}
	// The CLI does not promise a conversation ID before receiving input.
	var id [16]byte
	rand.Read(id[:])
	return d.bind(ctx, hex.EncodeToString(id[:]), spec)
}

func (d Driver) Resume(ctx context.Context, ref string, spec driver.TurnSpec) (driver.Handle, error) {
	if d.point != (driver.ResumePoint{}) && (!d.point.AntigravityEvidence() || d.point.AgyStep != d.priorStep) {
		return nil, driver.HandoffResumeUnverified
	}
	if !refPattern.MatchString(ref) || ref != spec.Selection.BackendRef || !conversationPattern.MatchString(d.conversation) {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, ref, spec)
}

func (d Driver) bind(ctx context.Context, ref string, spec driver.TurnSpec) (_ driver.Handle, err error) {
	if spec.EffectiveEffort("") != "" {
		return nil, driver.InvalidSelection
	}
	if err := CheckSelection(spec.Selection); err != nil {
		return nil, err
	}
	if spec.Child || spec.WorkflowPlanet || spec.WorkflowStar || spec.HostTools != (driver.HostTools{}) {
		return nil, driver.PermissionUnsupported
	}
	provider, model, ok := driver.SplitModelRef(spec.Selection.Model)
	if !ok || d.instance.Driver() != ID || d.instance.AuthMode() != "local" || provider != d.instance.ID() ||
		provider != spec.Selection.Provider || model != d.modelID || !ValidModelID(model) {
		return nil, driver.BindingMismatch
	}
	launch, err := agentenv.PrepareContext(ctx, d.instance, d.configDir, spec.Workspace, d.ephemeral)
	if err != nil {
		return nil, err
	}
	defer launch.Use.ReleaseOnError(&err)
	if launch.OfficialScope != d.scope {
		return nil, driver.BindingMismatch
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--model", model}
	args, mode := permissionArgs(args, spec, d.instance.PermissionMode() == "full")
	if d.conversation != "" {
		args = append(args, "--conversation", d.conversation)
	}
	cmd := exec.Command(launch.Path, args...)
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	h := &Handle{rules: spec.Rules, use: launch.Use, ref: ref, model: model, workspace: launch.Dir, resume: d.conversation,
		permissionMode: mode, withhold: d.withhold, priorStep: d.priorStep, point: d.point}
	if d.point != (driver.ResumePoint{}) {
		// Queue only the verified launch. The read-only replay and headless
		// dispatch share its installation lease and the running turn's slot.
		h.pending = cmd
		h.cleanup.Scope = proctree.Tree
	} else if err := h.start(cmd); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *Handle) start(cmd *exec.Cmd) error {
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return providerapi.WithFailure(errors.New("could not start managed Antigravity CLI"), providerapi.OfficialFailure(ID, "process_start"))
	}
	go io.Copy(io.Discard, p.Stderr)
	h.process = p
	return nil
}

type Handle struct {
	rules                         driver.RuleBundle
	use                           agentenv.InstallationUse
	ref, model, workspace, resume string
	permissionMode                string
	priorStep                     int64
	point                         driver.ResumePoint
	pending                       *exec.Cmd
	process                       *proctree.InteractiveProcess
	withhold                      func(string) bool
	ran                           atomic.Bool
	reading                       bool
	confirmed                     string
	cleanup                       proctree.Termination
}

func (h *Handle) Ref() string          { return h.ref }
func (h *Handle) ReclaimScope() string { return h.cleanup.Scope }

// ConversationID is private host state, available at handoff or completion.
func (h *Handle) ConversationID() string { return h.confirmed }

func (h *Handle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	if opts.ResolveImport != nil {
		return "", driver.InvalidHandoff
	}
	if len(opts.Attachments) != 0 || opts.Media != nil || opts.WriteImage != nil || opts.RecallContext != nil ||
		opts.Notebook != nil || opts.NotebookContext != nil ||
		opts.WorkflowPlanet || opts.Tasks.WorkflowStar || opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID {
		return "", driver.PermissionUnsupported
	}
	if opts.Handoff != nil && (opts.HandoffApplied == nil || opts.Handoff.Bytes() == 0) {
		return "", driver.InvalidHandoff
	}
	if (h.resume != "" && opts.Handoff != nil) != (h.pending != nil) {
		return "", driver.HandoffResumeUnverified
	}
	line, message, err := encodeUser(h.rules.WithInput(input), opts.Handoff)
	if err != nil || !h.ran.CompareAndSwap(false, true) {
		return "", errInput
	}
	if h.pending != nil {
		if !h.verifyResume(ctx) || ctx.Err() != nil {
			return "", driver.HandoffResumeUnverified
		}
		if err := h.start(h.pending); err != nil {
			return "", err
		}
	}
	if h.rules.Text != "" {
		if opts.RulesApplied == nil {
			return "", driver.RulesError
		}
		if err := opts.RulesApplied(h.rules.SHA256()); err != nil {
			return "", err
		}
	}
	// A handoff needs a confirmed conversation and a committed receipt before
	// the host accepts any output. Publish its answer only after that receipt.
	emit := opts.Emit
	if opts.Handoff != nil {
		emit = nil
	}
	if err := opts.ModelCall.Start("", h.model, "", false); err != nil {
		return "", err
	}
	answer, err := h.exchange(ctx, line, message, emit)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if opts.Handoff != nil {
			return "", errors.Join(driver.HandoffUnconfirmed, err)
		}
		return "", err
	}
	h.confirmed = answer.id
	if opts.Handoff != nil {
		if err := opts.HandoffApplied(opts.Handoff.SHA256()); err != nil {
			h.confirmed = ""
			return "", errors.Join(driver.HandoffUnconfirmed, err)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if opts.Emit != nil && answer.sent < len(answer.text) {
		opts.Emit(driver.Event{Type: "delta", Text: answer.text[answer.sent:]})
	}
	if opts.Emit != nil && answer.usage != nil {
		opts.Emit(driver.Event{Type: "usage", Usage: answer.usage})
	}
	if opts.CommitProgress != nil && answer.point.AntigravityEvidence() {
		if err := opts.CommitProgress(answer.point); err != nil {
			return "", err
		}
	}
	return answer.text, nil
}

func encodeUser(input string, handoff *driver.Handoff) ([]byte, string, error) {
	if !utf8.ValidString(input) || strings.TrimSpace(input) == "" || len(input) > maxFrame {
		return nil, "", errInput
	}
	limit := maxFrame
	if handoff != nil {
		input = handoff.UserMessage(input)
		limit = driver.MaxHandoffLineBytes
	}
	line, err := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": input}})
	if err != nil || len(line)+1 > limit {
		return nil, "", errInput
	}
	return line, input, nil
}

func (h *Handle) exchange(ctx context.Context, line []byte, message string, emit func(driver.Event)) (reply, error) {
	p := h.process
	h.reading = true
	p.ShutdownOnCancel(ctx)
	// Both pipes may fill before the peer has consumed the whole prompt.
	// Never retry a short or unconfirmed write.
	written := make(chan error, 1)
	go func() {
		err := ctx.Err()
		if err == nil {
			_, err = p.Stdin.Write(append(line, '\n'))
		}
		if closeErr := p.Stdin.Close(); err != nil || closeErr != nil {
			written <- errInput
			return
		}
		written <- nil
	}()
	// Keep host callbacks on the turn goroutine. No callback may outlive a
	// cancellation or a failed input write while stdout is still draining.
	steps := make(chan stepUpdate)
	stopped := make(chan struct{})
	defer close(stopped)
	output := make(chan reply, 1)
	go func() {
		output <- h.readStream(p.Stdout, func(step stepUpdate) bool {
			select {
			case steps <- step:
				return true
			case <-stopped:
				return false
			}
		})
		_, _ = io.Copy(io.Discard, p.Stdout)
	}()
	var answer reply
	projection := streamProjection{emit: emit, withhold: h.withhold, steps: make(map[int64]stepState),
		resumed: h.resume != "", priorStep: h.priorStep}
	for written != nil || output != nil {
		select {
		case <-ctx.Done():
			return reply{}, ctx.Err()
		case err := <-written:
			if err != nil {
				return reply{}, providerapi.WithFailure(err, providerapi.OfficialFailure(ID, "process_exit"))
			}
			written = nil
		case step := <-steps:
			if err := projection.update(step); err != nil {
				return reply{}, err
			}
		case answer = <-output:
			if answer.err != nil && answer.err != io.EOF {
				return reply{}, answer.err
			}
			output = nil
		}
	}
	if err := waitForExit(ctx, p); err != nil {
		return reply{}, err
	}
	if answer.err == io.EOF {
		return reply{}, errStream
	}
	return projection.finish(answer, message)
}

func waitForExit(ctx context.Context, p *proctree.InteractiveProcess) error {
	state, err := p.WaitContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || !state.Success() {
		f := providerapi.OfficialFailure(ID, "process_exit")
		if state != nil {
			f.ExitCode = new(int32(state.ExitCode()))
		}
		return providerapi.WithFailure(errExit, f)
	}
	return nil
}

func (h *Handle) Close(ctx context.Context) error {
	defer h.use.Release()
	if h.process != nil {
		if !h.reading {
			// The host may cancel a queued root or reject a pre-send record.
			go io.Copy(io.Discard, h.process.Stdout)
		}
		h.cleanup = h.process.ShutdownContext(ctx)
	}
	if h.cleanup.Err != nil {
		return &proctree.CleanupError{Process: "Antigravity CLI", Result: h.cleanup}
	}
	return nil
}
