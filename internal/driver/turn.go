package driver

import (
	"context"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Event struct {
	TaskID       string             `json:"task_id,omitempty"`
	Purpose      string             `json:"purpose,omitempty"`
	Type         string             `json:"type"`
	Text         string             `json:"text,omitempty"`
	Tool         string             `json:"tool,omitempty"`
	Usage        *providerapi.Usage `json:"usage,omitempty"`
	ContextUsage *ContextUsage      `json:"context_usage,omitempty"`
	Plan         *PlanSnapshot      `json:"plan,omitempty"`
	Commands     *CommandsSnapshot  `json:"commands,omitempty"`
	Notification *Notification      `json:"notification,omitempty"`
	State        TaskTerminal       `json:"state,omitempty"`
	// Only the live host sees this settlement. The event and its replay
	// never carry the proof or the original tool result through this field.
	ToolEvidence *ToolEvidence `json:"-"`
}

type ToolEvidence struct {
	Kind, State, Path, SHA256, Reason string
	ExitCode                          *int
}

const ModelFallback = "model_fallback"

// IsModelFallback recognizes only the public scope marker, never a provider message.
func (e Event) IsModelFallback() bool {
	return e.Type == ModelFallback && (e.Text == "session" || e.Text == "local") &&
		e.Purpose == "" && e.Tool == "" && e.Usage == nil && !e.IsSnapshot() && e.State == "" && e.ToolEvidence == nil
}

type TurnRequest struct {
	SessionID string
	Input     string
}

// A claim is durable before the driver sees its text. Once claimed it must
// be settled exactly once, even if the transport disappears.
type SteerOutcome string

const (
	SteerApplied  SteerOutcome = "applied"
	SteerDeferred SteerOutcome = "deferred" // definitely not delivered
	SteerUnknown  SteerOutcome = "unknown"
)

type Steer struct {
	Text   string
	Settle func(SteerOutcome) error
}
type Steering struct {
	Ready <-chan struct{}
	Claim func() (*Steer, error)
}

// ModelCall runs once at dispatch, after local preparation and validation.
// Official handles use the admitted reference and may supply a resolved alias.
type ModelCall func(ref, modelID, purpose string, inclusivePrompt bool) error

func (f ModelCall) Start(ref, modelID, purpose string, inclusive bool) error {
	if f == nil {
		return nil
	}
	return f(ref, modelID, purpose, inclusive)
}

type RouteUsage struct {
	Started time.Time
	ModelID string
	Usage   providerapi.Usage
}

type TurnOptions struct {
	ModelCall      ModelCall
	PromptLanguage promptlang.Language

	Steering *Steering
	Steered  bool // Already accepted literal follow-up, never a slash command.
	Emit     func(Event)
	// Candidate is set only for a new node's initial candidate attempts.
	// Native disables replay for the entire attempt, including after tools.
	Candidate bool
	// Pass the remaining ceiling on each Native root attempt. A confirmed
	// rejection consumed one step. Children use AdmittedNode.Budget. The
	// host context retains the absolute deadline.
	CandidateRootBudget *TaskBudget
	// Attachments contains every ordinary input in user order. Media is the
	// single-item view, also used for a workflow planet. ReadMedia grants
	// this invocation access only to admitted references and Native replay.
	Attachments []providerapi.MediaRef
	Media       *providerapi.MediaRef
	ReadMedia   func(context.Context, providerapi.MediaRef) ([]byte, error)
	// WriteImage requests one generated image and stages it for this invocation.
	WriteImage func(context.Context, []byte) (providerapi.MediaRef, error)
	// GenerateImage is an optional tool for the current ordinary root only.
	GenerateImage ImageGenerator
	RecallContext RecallContext
	// Approve returns the decision for the operation that made this request.
	Approve func(context.Context, ApprovalRequest) (ApprovalDecision, error)
	// Ask returns the response to this invocation's question.
	Ask            func(context.Context, Question) (string, error)
	Tasks          TaskHooks
	WorkflowPlanet bool // The host requires this invocation's complete final answer.
	RulesApplied   RuleReceipt
	TaskRules      *RuleBundle // Final Native child rules from the host, including an explicit empty bundle.
	TaskStarted    func(RuleSummary) (RuleReceipt, error)
	Handoff        *Handoff
	ResolveImport  ResolveImport // New Native root only, mutually exclusive with Handoff.
	HandoffApplied HandoffReceipt
	CommitProgress func(ResumePoint) error
	// Only for a resumed thread, before dispatch. This absolute baseline
	// includes recovered history and must never be billed as turn usage.
	CommitUsageBaseline func(backendRef string, total providerapi.Usage) error
	ChildFinal          func(string) // Complete terminal answer, independent of streamed text.
}

type ApprovalRequest struct {
	Effects Permission
	Summary string
}

type ApprovalDecision string

const (
	Allow ApprovalDecision = "allow"
	Deny  ApprovalDecision = "deny"
)

type Question struct {
	Question string
	Options  []string
	Multiple bool
}

type TurnRunner interface {
	RunTurn(ctx context.Context, req TurnRequest, opts TurnOptions) (string, error)
}

// Driver opens or resumes a backend session with a binding for one turn.
type Driver interface {
	Describe() Capabilities
	Open(ctx context.Context, spec TurnSpec) (Handle, error)
	Resume(ctx context.Context, backendRef string, spec TurnSpec) (Handle, error)
}

type TurnSpec struct {
	PromptLanguage       promptlang.Language
	RegistrationLanguage promptlang.Language // Frozen when an official thread registered its tools.

	Workspace    string
	Selection    Selection
	ModelID      string // provider wire ID, independent of Selection.Model
	CompactModel string // admitted Native summary recipient, as a full model reference
	// RequireApproval includes any narrower limit inherited from the parent.
	RequireApproval bool
	// Effort is the resolved per-call choice. nil inherits the current
	// preference. A pointer to "" freezes omission of the wire parameter.
	Effort           *string
	Rules            RuleBundle
	PriorUsage       providerapi.Usage // confirmed cumulative baseline of the bound thread
	ResumeHandoff    *ResumePoint      // Only a handoff to an existing root.
	PriorToolsSHA256 string            // Frozen Codex registration evidence for ordinary continuation.
	HostTools                          // frozen registration on this backend reference
	Child            bool
	WorkflowPlanet   bool
	WorkflowStar     bool          // host-selected task schema for the workflow root
	Directory        TaskDirectory // current invocation only, before official Open or Resume
}

func (s TurnSpec) EffectiveEffort(preference string) string {
	if s.Effort != nil {
		return *s.Effort
	}
	return preference
}

type candidateRejection string

func (r candidateRejection) Error() string { return string(r) }

const (
	CandidateRateLimited       candidateRejection = "rate_limited"
	CandidateInsufficientQuota candidateRejection = "insufficient_quota"
)

// CandidateRejection preserves diagnostics only for the exact clean refusal
// already admitted by the agent. Wrapped or joined errors remain ineligible.
type candidateFailure struct {
	reason  candidateRejection
	failure *providerapi.Failure
}

func (e candidateFailure) Error() string                              { return e.reason.Error() }
func (e candidateFailure) StructuredFailure() *providerapi.Failure    { return e.failure }
func (e candidateRejection) WithFailure(f *providerapi.Failure) error { return candidateFailure{e, f} }

// CandidateRejectionReason accepts only an unambiguous first-request
// refusal. A cancellation, cleanup error or other joined failure vetoes it.
func CandidateRejectionReason(err error) string {
	if rejected, ok := err.(candidateFailure); ok {
		err = rejected.reason
	}
	switch err {
	case CandidateRateLimited, CandidateInsufficientQuota:
		return err.Error()
	}
	return ""
}

// Handle is owned by the caller. Ref is a non-sensitive continuation ID.
type Handle interface {
	Ref() string
	RunTurn(ctx context.Context, input string, opts TurnOptions) (string, error)
	Close(ctx context.Context) error
}

// ReclaimReporter reports the scope of process reclamation after Close.
type ReclaimReporter interface{ ReclaimScope() string }

// InterruptedUsageReporter reports usage from a confirmed backend interruption.
type InterruptedUsageReporter interface{ InterruptedUsage() *providerapi.Usage }

// TaskHooks are bound to one invocation, including each resumed child.
type TaskHooks struct {
	Parent               ParentRef
	WorkflowStar         bool
	Directory            TaskDirectory // current Native invocation, including hosted children
	BindMeter            func(BudgetMeter)
	BindInteractionClock func(InteractionClock)
	// Lookup verifies ownership for the active parent. An owned legacy Native
	// child may have a zero Selection if its history predates selections.
	Lookup func(taskID string) (Selection, bool)
	Admit  func(context.Context, NodeSpec) (AdmittedNode, error)
	// Dispatch reports a parent handoff error separately from the child results.
	Dispatch func(context.Context, []TaskWork) ([]TaskResult, error)
	// ListModels returns a bounded JSON page, without creating a child.
	ListModels func(context.Context, ListModelsArguments) (string, error)
	// ToolTimeout optionally shortens the hosted dynamic task call's wall-clock limit.
	ToolTimeout time.Duration
	Cancel      func(Cancellation)
}
