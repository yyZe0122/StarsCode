package native

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type turnRunner struct {
	run func(context.Context, string, string, agent.RunOptions) (string, error)
}

// NewTurnRunner binds an Engine opened by the caller.
func NewTurnRunner(engine *agent.Engine) (driver.TurnRunner, error) {
	if engine == nil {
		return nil, errors.New("engine is required")
	}
	return turnRunner{run: engine.Run}, nil
}

func (r turnRunner) RunTurn(ctx context.Context, req driver.TurnRequest, opts driver.TurnOptions) (string, error) {
	if opts.Candidate || opts.RecallContext != nil || opts.ResolveImport != nil {
		return "", driver.InvalidSelection // No new-session proof on this entry point.
	}
	return r.run(ctx, req.SessionID, req.Input, agent.RunOptions{
		PromptLanguage: opts.PromptLanguage,
		Steering:       opts.Steering, Steered: opts.Steered,
		Emit: opts.Emit, Ask: nativeAsk(opts.Ask),
		Attachments: opts.Attachments, Media: opts.Media, ReadMedia: opts.ReadMedia,
		WriteImage: opts.WriteImage, GenerateImage: opts.GenerateImage, WorkflowPlanet: opts.WorkflowPlanet,
	})
}

func nativeAsk(ask func(context.Context, driver.Question) (string, error)) func(context.Context, agent.Question) (string, error) {
	if ask == nil {
		return nil
	}
	return func(ctx context.Context, q agent.Question) (string, error) {
		return ask(ctx, driver.Question{Question: q.Question, Options: q.Options, Multiple: q.Multiple})
	}
}

// Engine is the workspace-owned Native session and turn API.
type Engine interface {
	NewSelectedSession(context.Context, driver.Selection) (string, error)
	Run(context.Context, string, string, agent.RunOptions) (string, error)
}

type Driver struct{ engine Engine }

func NewDriver(engine Engine) Driver { return Driver{engine: engine} }

func (Driver) Describe() driver.Capabilities {
	caps := agent.NativeCapabilities()
	caps.CanBeChild = true
	caps.HostTasks = true
	caps.SupportsHandoff = true
	return caps
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if err := spec.CheckHostTools(); err != nil {
		return nil, err
	}
	if spec.ResumeHandoff != nil {
		return nil, driver.InvalidHandoff
	}
	if spec.Selection.BackendRef != "" {
		return nil, driver.BindingMismatch
	}
	ref, err := d.engine.NewSelectedSession(ctx, spec.Selection)
	if err != nil {
		return nil, err
	}
	handle := d.handle(ref, spec)
	handle.opened = true
	handle.canImport = !spec.Child && !spec.WorkflowPlanet && !spec.WorkflowStar && !spec.Rules.HasProfile()
	return handle, nil
}

func (d Driver) Resume(ctx context.Context, ref string, spec driver.TurnSpec) (driver.Handle, error) {
	if err := spec.CheckHostTools(); err != nil {
		return nil, err
	}
	if point := spec.ResumeHandoff; point != nil {
		if spec.Child || spec.WorkflowPlanet || spec.WorkflowStar || ref == "" || ref != spec.Selection.BackendRef {
			return nil, driver.BindingMismatch
		}
		if !point.ValidFor(driver.NativeID) {
			return nil, driver.HandoffResumeUnverified
		}
	}
	// Core has checked ownership of this private root. The run will acquire
	// its Engine session lease before it uses the new selection.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d.handle(ref, spec), nil
}

func (d Driver) handle(ref string, spec driver.TurnSpec) turnHandle {
	spec.Selection.BackendRef = ref
	h := turnHandle{engine: d.engine, selection: spec.Selection, compactModel: spec.CompactModel, rules: spec.Rules, tools: spec.HostTools}
	if spec.ResumeHandoff != nil {
		h.resumeHandoff = new(*spec.ResumeHandoff)
	}
	if spec.Effort != nil {
		h.effort = new(*spec.Effort)
	}
	return h
}

type turnHandle struct {
	engine        Engine
	tools         driver.HostTools
	selection     driver.Selection
	compactModel  string
	effort        *string
	rules         driver.RuleBundle
	opened        bool
	canImport     bool
	resumeHandoff *driver.ResumePoint
}

func (h turnHandle) Ref() string { return h.selection.BackendRef }

func (h turnHandle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	if !h.tools.Ready(opts) {
		return "", driver.PermissionUnsupported
	}
	if opts.Candidate && !h.opened {
		return "", driver.InvalidSelection
	}
	hasMedia := len(opts.Attachments) != 0 || opts.Media != nil
	if opts.ResolveImport != nil && (!h.canImport || opts.Handoff != nil || hasMedia || opts.WriteImage != nil ||
		opts.HandoffApplied == nil || opts.Candidate || opts.Steered || opts.WorkflowPlanet || opts.Tasks.WorkflowStar ||
		opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID) {
		return "", driver.InvalidHandoff
	}
	if h.resumeHandoff != nil && opts.Handoff == nil || opts.Handoff != nil && (!h.opened && h.resumeHandoff == nil || hasMedia) {
		return "", driver.InvalidHandoff
	}
	return h.engine.Run(ctx, h.Ref(), input, agent.RunOptions{
		ModelCall:      opts.ModelCall,
		PromptLanguage: opts.PromptLanguage,
		Steering:       opts.Steering, Steered: opts.Steered,
		Emit: opts.Emit, Ask: nativeAsk(opts.Ask), Selection: &h.selection, Tasks: opts.Tasks, Rules: &h.rules,
		CompactModel: h.compactModel, RecallContext: opts.RecallContext,
		Effort: h.effort, Candidate: opts.Candidate, CandidateRootBudget: opts.CandidateRootBudget,
		Attachments: opts.Attachments, Media: opts.Media, ReadMedia: opts.ReadMedia,
		WriteImage: opts.WriteImage, GenerateImage: opts.GenerateImage, WorkflowPlanet: opts.WorkflowPlanet,
		RulesApplied: opts.RulesApplied, Handoff: opts.Handoff, ResolveImport: opts.ResolveImport, HandoffApplied: opts.HandoffApplied,
		ResumeHandoff: h.resumeHandoff, CommitProgress: opts.CommitProgress, ChildFinal: opts.ChildFinal,
	})
}

// Close releases the turn handle. Core owns the shared workspace Engine.
func (turnHandle) Close(context.Context) error { return nil }
