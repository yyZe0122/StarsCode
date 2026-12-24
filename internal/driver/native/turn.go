package native

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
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
	if opts.Candidate || opts.RecallContext != nil || opts.Notebook != nil || opts.NotebookContext != nil || opts.ResolveImport != nil {
		return "", driver.InvalidSelection // No new-session proof on this entry point.
	}
	return r.run(ctx, req.SessionID, req.Input, agent.RunOptions{
		ModelCall: opts.ModelCall, NativeCall: opts.NativeCall,
		PromptLanguage: opts.PromptLanguage,
		Steering:       opts.Steering, Steered: opts.Steered,
		Emit: opts.Emit, Ask: nativeAsk(opts.Ask), Approve: opts.Approve,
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

type Progress struct {
	LastMessageID int64
	SHA256        string
}

func (p Progress) record() driver.ResumePoint {
	return driver.ResumePoint{LastMessageID: p.LastMessageID, NativeSHA256: p.SHA256}
}

type Binding struct {
	CompactModel  string
	ResumeHandoff *Progress
}

type Driver struct {
	engine  Engine
	binding Binding
}

func NewDriver(engine Engine, binding Binding) Driver {
	if binding.ResumeHandoff != nil {
		binding.ResumeHandoff = new(*binding.ResumeHandoff)
	}
	return Driver{engine: engine, binding: binding}
}

func (Driver) Describe() driver.Capabilities {
	caps := agent.NativeCapabilities()
	caps.CanBeChild = true
	caps.HostTasks = true
	caps.Workflow = driver.WorkflowScoped
	caps.InheritedApproval = true
	caps.TextContext, caps.DeliveryReceipt = true, true
	caps.SupportsHandoff = caps.AcceptsHandoff()
	caps.ProgressProof = true
	return caps
}

func (d Driver) Open(ctx context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	if err := spec.CheckHostTools(d.Describe()); err != nil {
		return nil, err
	}
	if d.binding.ResumeHandoff != nil {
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
	if err := spec.CheckHostTools(d.Describe()); err != nil {
		return nil, err
	}
	if point := d.binding.ResumeHandoff; point != nil {
		if spec.Child || spec.WorkflowPlanet || spec.WorkflowStar || ref == "" || ref != spec.Selection.BackendRef {
			return nil, driver.BindingMismatch
		}
		if !point.record().NativeEvidence() {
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

func (d Driver) handle(ref string, spec driver.TurnSpec) Handle {
	spec.Selection.BackendRef = ref
	if spec.RequireApproval && spec.Selection.EffectiveTier() == driver.TierFull {
		spec.Selection.PermissionTier = driver.TierWork
	}
	h := Handle{engine: d.engine, selection: spec.Selection, compactModel: d.binding.CompactModel, rules: spec.Rules, tools: spec.HostTools,
		workflowStar: spec.WorkflowStar, retainedWorkflowTools: spec.RetainedWorkflowTools}
	if d.binding.ResumeHandoff != nil {
		h.resumeHandoff = new(d.binding.ResumeHandoff.record())
	}
	if spec.Effort != nil {
		h.effort = new(*spec.Effort)
	}
	return h
}

// The scheduler supplies these only once the invocation owns its slot.
// The budget is the remaining ceiling, including previous candidate attempts.
type RootOptions struct {
	CandidateBudget *driver.TaskBudget
	ResolveImport   driver.ResolveImport
	BeforeWrite     tools.FileCheckpointHook
}

type Handle struct {
	root                  RootOptions
	engine                Engine
	tools                 driver.HostTools
	workflowStar          bool
	retainedWorkflowTools bool
	selection             driver.Selection
	compactModel          string
	effort                *string
	rules                 driver.RuleBundle
	opened                bool
	canImport             bool
	resumeHandoff         *driver.ResumePoint
}

func (h Handle) WithRoot(options RootOptions) Handle {
	h.root = options
	return h
}

func (h Handle) Ref() string { return h.selection.BackendRef }

func (h Handle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	if opts.ResolveImport != nil || opts.Candidate {
		return "", driver.InvalidSelection
	}
	if !h.tools.Ready(opts) || h.workflowStar != opts.Tasks.WorkflowStar || h.retainedWorkflowTools != opts.Tasks.RetainedWorkflowTools {
		return "", driver.PermissionUnsupported
	}
	// A newly admitted profile root runs the actual turn under its remaining
	// budget. The candidate flag below preserves first-request refusal handling.
	if h.root.CandidateBudget != nil {
		if h.tools.RecallRegistered || h.tools.NotebookRegistered && (h.workflowStar || !h.rules.HasProfile()) {
			return "", driver.PermissionUnsupported
		}
		if !h.opened {
			return "", driver.InvalidSelection
		}
		opts.Candidate = true
	}
	hasMedia := len(opts.Attachments) != 0 || opts.Media != nil
	if h.root.ResolveImport != nil && (!h.canImport || opts.Handoff != nil || hasMedia || opts.WriteImage != nil ||
		opts.HandoffApplied == nil || opts.Candidate || opts.Steered || opts.WorkflowPlanet || opts.Tasks.WorkflowStar ||
		opts.Tasks.Parent.TaskID != opts.Tasks.Parent.TreeID) {
		return "", driver.InvalidHandoff
	}
	if h.resumeHandoff != nil && opts.Handoff == nil || opts.Handoff != nil && (!h.opened && h.resumeHandoff == nil || hasMedia) {
		return "", driver.InvalidHandoff
	}
	if h.root.BeforeWrite != nil {
		ctx = WithCheckpoint(ctx, h.root.BeforeWrite, nil)
	}
	if !opts.Candidate && len(opts.Attachments) != 0 && !opts.Attachments[0].IsVideo() {
		// Delay private replay until the provider accepts the full image request.
		ctx = providers.WithImageReady(session.WithPendingImage(ctx, h.Ref()))
	}
	return h.engine.Run(ctx, h.Ref(), input, agent.RunOptions{
		ModelCall:      opts.ModelCall,
		NativeCall:     opts.NativeCall,
		PromptLanguage: opts.PromptLanguage,
		Steering:       opts.Steering, Steered: opts.Steered,
		Emit: opts.Emit, Ask: nativeAsk(opts.Ask), Approve: opts.Approve, Selection: &h.selection, Tasks: opts.Tasks, Rules: &h.rules,
		CompactModel: h.compactModel, CheckCompact: opts.CheckCompact, SkipHistoryMedia: opts.SkipHistoryMedia, RecallContext: opts.RecallContext,
		Notebook: opts.Notebook, NotebookContext: opts.NotebookContext,
		Effort: h.effort, Candidate: opts.Candidate, CandidateRootBudget: h.root.CandidateBudget,
		Attachments: opts.Attachments, Media: opts.Media, ReadMedia: opts.ReadMedia,
		WriteImage: opts.WriteImage, GenerateImage: opts.GenerateImage, WorkflowPlanet: opts.WorkflowPlanet,
		RulesApplied: opts.RulesApplied, Handoff: opts.Handoff, ResolveImport: h.root.ResolveImport, HandoffApplied: opts.HandoffApplied,
		ResumeHandoff: h.resumeHandoff, CommitProgress: opts.CommitProgress, ChildFinal: opts.ChildFinal,
	})
}

// Close releases the turn handle. Core owns the shared workspace Engine.
func (Handle) Close(context.Context) error { return nil }

// Unprofiled tasks use the Engine's workspace rules. A profile always
// supplies its final bundle, even when that bundle is explicitly empty.
func TaskRules(lang promptlang.Language, configDir string, node driver.AdmittedNode, profile driver.ProfileRef, prompt string, observe injectscan.Observer) (*driver.RuleBundle, error) {
	if profile == (driver.ProfileRef{}) {
		return nil, nil
	}
	rules, err := providerconfig.ResolveRulesFor(lang, configDir, node.Workspace, node.Selection, &profile, prompt, observe)
	if err != nil {
		// Parser details can include names from the frozen prompt.
		return nil, driver.RulesError
	}
	return &rules, nil
}
