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

type Driver struct {
	instance     providerconfig.OfficialInstance
	configDir    string
	ephemeral    bool
	conversation string
	withhold     func(string) bool
}

func NewDriver(instance providerconfig.OfficialInstance, configDir string, ephemeral bool, conversation string, withhold func(string) bool) Driver {
	return Driver{instance: instance, configDir: configDir, ephemeral: ephemeral, conversation: conversation, withhold: withhold}
}

func (Driver) Describe() driver.Capabilities {
	return driver.Capabilities{Modes: []driver.Mode{driver.Agent}, Effects: driver.MutatingEffects, NativeResume: true}
}

func CheckSelection(s driver.Selection) error {
	if s.Driver != ID {
		return driver.BindingMismatch
	}
	if s.Mode != driver.Agent || s.RequestedMode != driver.Agent || s.Role == driver.RoleExplore {
		return driver.StrictPlanUnsupported
	}
	if s.Permission != driver.MutatingEffects {
		return driver.PermissionUnsupported
	}
	return nil
}

func ValidModelID(model string) bool {
	return driver.SelectionValue(model) && !strings.HasPrefix(model, "-") && !strings.ContainsFunc(model, unicode.IsControl)
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.Selection.BackendRef != "" || d.conversation != "" {
		return nil, driver.BindingMismatch
	}
	// The CLI does not promise a conversation ID before receiving input.
	var id [16]byte
	rand.Read(id[:])
	return d.bind(ctx, hex.EncodeToString(id[:]), spec)
}

func (d Driver) Resume(ctx context.Context, ref string, spec driver.TurnSpec) (driver.Handle, error) {
	if !refPattern.MatchString(ref) || ref != spec.Selection.BackendRef || !conversationPattern.MatchString(d.conversation) {
		return nil, driver.BindingMismatch
	}
	return d.bind(ctx, ref, spec)
}

func (d Driver) bind(ctx context.Context, ref string, spec driver.TurnSpec) (driver.Handle, error) {
	if spec.EffectiveEffort("") != "" {
		return nil, driver.InvalidSelection
	}
	if err := CheckSelection(spec.Selection); err != nil {
		return nil, err
	}
	if spec.HostTools != (driver.HostTools{}) || spec.WorkflowStar {
		return nil, driver.PermissionUnsupported
	}
	if spec.Rules.Text != "" {
		return nil, driver.RulesError
	}
	provider, model, ok := driver.SplitModelRef(spec.Selection.Model)
	if !ok || d.instance.Driver() != ID || d.instance.AuthMode() != "local" || provider != d.instance.ID() ||
		provider != spec.Selection.Provider || model != spec.ModelID || !ValidModelID(model) {
		return nil, driver.BindingMismatch
	}
	launch, err := agentenv.Prepare(d.instance, d.configDir, spec.Workspace, d.ephemeral)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--model", model}
	if d.conversation != "" {
		args = append(args, "--conversation", d.conversation)
	}
	cmd := exec.Command(launch.Path, args...)
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return nil, errors.New("could not start managed Antigravity CLI")
	}
	go io.Copy(io.Discard, p.Stderr)
	return &Handle{ref: ref, model: model, workspace: launch.Dir, resume: d.conversation, process: p, withhold: d.withhold}, nil
}

type Handle struct {
	ref, model, workspace, resume string
	process                       *proctree.InteractiveProcess
	withhold                      func(string) bool
	ran                           atomic.Bool
	confirmed                     string
	scope                         string
}

func (h *Handle) Ref() string          { return h.ref }
func (h *Handle) ReclaimScope() string { return h.scope }

// ConversationID is private host state. Only a completed turn can commit it.
func (h *Handle) ConversationID() string { return h.confirmed }

func (h *Handle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	if opts.Media != nil || opts.WriteImage != nil || opts.Handoff != nil ||
		opts.WorkflowPlanet || opts.Tasks.WorkflowStar || opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID {
		return "", driver.PermissionUnsupported
	}
	if !utf8.ValidString(input) || strings.TrimSpace(input) == "" || len(input) > maxFrame {
		return "", errInput
	}
	line, err := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": input}})
	if err != nil || len(line)+1 > maxFrame || !h.ran.CompareAndSwap(false, true) {
		return "", errInput
	}
	p := h.process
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
	output := make(chan reply, 1)
	go func() {
		output <- readStream(p.Stdout, h.workspace, h.model, h.resume)
		_, _ = io.Copy(io.Discard, p.Stdout)
	}()
	var answer reply
	for written != nil || output != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case err := <-written:
			if err != nil {
				return "", err
			}
			written = nil
		case answer = <-output:
			if answer.err != nil {
				return "", answer.err
			}
			output = nil
		}
	}
	state, err := p.WaitContext(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !state.Success() {
		return "", errExit
	}
	if strings.Contains(answer.text, answer.id) || h.withhold(answer.text) {
		return "", errors.New("Antigravity reply withheld because it contains private data")
	}
	h.confirmed = answer.id
	if opts.Emit != nil {
		opts.Emit(driver.Event{Type: "delta", Text: answer.text})
	}
	return answer.text, nil
}

func (h *Handle) Close(ctx context.Context) error {
	if !h.ran.Load() {
		// The host may cancel a queued root or reject its start record.
		go io.Copy(io.Discard, h.process.Stdout)
	}
	result := h.process.ShutdownContext(ctx)
	h.scope = result.Scope
	if result.Err != nil {
		return &proctree.CleanupError{Process: "Antigravity CLI", Result: result}
	}
	return nil
}
