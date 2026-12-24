package driver

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Event struct {
	TaskID       string             `json:"task_id,omitempty"`
	Purpose      string             `json:"purpose,omitempty"`
	Type         string             `json:"type"`
	Text         string             `json:"text,omitempty"`
	Tool         string             `json:"tool,omitempty"`
	ToolCallSeq  int64              `json:"tool_call_seq,string,omitempty"`
	ToolCall     *ToolCallMarker    `json:"-"`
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

// ToolCallMarker is shared only by the events of one live invocation. Drivers
// allocate a fresh marker and never set StartSeq. Core owns the binding.
type ToolCallMarker struct {
	StartSeq atomic.Int64
}

type ToolEvidence struct {
	Kind, State, Path, SHA256, Reason string
	ExitCode                          *int
}

const ModelFallback = "model_fallback"

// EventMessagePreview appends provisional text to the live root display.
// An empty fragment clears it. Only delta events contribute to the reply.
const EventMessagePreview = "message_preview"

// IsModelFallback recognizes only the public scope marker, never a provider message.
func (e Event) IsModelFallback() bool {
	return e.Type == ModelFallback && (e.Text == "session" || e.Text == "local") &&
		e.Purpose == "" && e.Tool == "" && e.ToolCall == nil && e.ToolCallSeq == 0 && e.Usage == nil && !e.IsSnapshot() && e.State == "" && e.ToolEvidence == nil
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

// NativeCall binds the final accounting callback to this HTTP dispatch.
// It cannot publish output, confirm delivery or settle a subsequent attempt.
type NativeCall func(ref, modelID, purpose string, inclusivePrompt bool) (func(providerapi.Usage) error, error)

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
	NativeCall     NativeCall
	PromptLanguage promptlang.Language

	Steering *Steering
	Steered  bool // Already accepted literal follow-up, never a slash command.
	Emit     func(Event)
	// Candidate is set only for a new node's initial candidate attempts.
	// Native disables replay for the entire attempt, including after tools.
	Candidate bool
	// Attachments contains every ordinary input in user order. Media is the
	// single-item view, also used for a workflow planet. ReadMedia grants
	// this invocation access only to admitted references and Native replay.
	Attachments      []providerapi.MediaRef
	Media            *providerapi.MediaRef
	ReadMedia        func(context.Context, providerapi.MediaRef) ([]byte, error)
	SkipHistoryMedia bool
	CheckCompact     func() error
	// WriteImage requests one generated image and stages it for this invocation.
	WriteImage func(context.Context, []byte) (providerapi.MediaRef, error)
	// GenerateImage is an optional tool for the current ordinary root only.
	GenerateImage   ImageGenerator
	RecallContext   RecallContext
	Notebook        Notebook
	NotebookContext NotebookContext
	// Approve returns the decision for the operation that made this request.
	Approve func(context.Context, ApprovalRequest) (ApprovalDecision, error)
	// Ask returns the response to this invocation's question.
	Ask func(context.Context, Question) (string, error)
	// AskGroup publishes one native request. Answers retain the question order.
	AskGroup       func(context.Context, []Question) ([]string, error)
	Tasks          TaskHooks
	WorkflowPlanet bool // The host requires this invocation's complete final answer.
	RulesApplied   RuleReceipt
	TaskRules      *RuleBundle // Final Native child rules from the host, including an explicit empty bundle.
	TaskStarted    func(RuleSummary) (RuleReceipt, error)
	Handoff        *Handoff
	ResolveImport  ResolveImport // Rejected on shared task callbacks. Only a Native root binding can authorize import.
	HandoffApplied HandoffReceipt
	CommitProgress func(ResumePoint) error
	// Only for a resumed thread, before dispatch. This absolute baseline
	// includes recovered history and must never be billed as turn usage.
	CommitUsageBaseline func(backendRef string, total providerapi.Usage) error
	ChildFinal          func(string) // Complete terminal answer, independent of streamed text.
}

type ApprovalRequest struct {
	Effects      Permission
	Summary      string
	TaskDeadline time.Time // A batch item may expire without cancelling its parent.
}

type ApprovalDecision string

const (
	Allow ApprovalDecision = "allow"
	Deny  ApprovalDecision = "deny"
)

type Question struct {
	Question     string
	Options      []string
	Descriptions []string
	ChoiceOnly   bool
	Multiple     bool
}

const MaxQuestionAnswerBytes = 8 << 10

func ValidQuestionAnswer(answer string) bool {
	return answer != "" && len(answer) <= MaxQuestionAnswerBytes && utf8.ValidString(answer)
}

// AskQuestions keeps native keys inside the requesting driver. A missing
// group bridge cannot be replaced by a sequence of independent questions.
func (o TurnOptions) AskQuestions(ctx context.Context, questions []Question) ([]string, error) {
	var answers []string
	var err error
	switch {
	case len(questions) == 1 && o.Ask != nil:
		answers = make([]string, 1)
		answers[0], err = o.Ask(ctx, questions[0])
	case len(questions) > 1 && o.AskGroup != nil:
		answers, err = o.AskGroup(ctx, questions)
	default:
		return nil, ApprovalUnavailable
	}
	if err != nil {
		return nil, err
	}
	if len(answers) != len(questions) {
		return nil, errors.New("question bridge returned an invalid answer count")
	}
	for i, answer := range answers {
		if !ValidQuestionAnswer(answer) || questions[i].ChoiceOnly && !slices.Contains(questions[i].Options, answer) {
			return nil, errors.New("question bridge returned an invalid answer")
		}
	}
	return answers, nil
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

// TurnSpec contains the admitted turn, never a provider's launch or resume state.
type TurnSpec struct {
	PromptLanguage promptlang.Language
	Workspace      string
	Selection      Selection
	// RequireApproval includes any narrower limit inherited from the parent.
	RequireApproval bool
	// Effort is the resolved per-call choice. nil inherits the current
	// preference. A pointer to "" freezes omission of the wire parameter.
	Effort                *string
	Rules                 RuleBundle
	HostTools             // frozen registration on this backend reference
	Child                 bool
	WorkflowPlanet        bool
	WorkflowStar          bool          // host-selected task schema for the workflow root
	RetainedWorkflowTools bool          // resume the original workflow task grammar
	Directory             TaskDirectory // current invocation only, before official Open or Resume
}

func (s TurnSpec) EffectiveEffort(preference string) string {
	if s.Effort != nil {
		return *s.Effort
	}
	return preference
}

// RuntimeIssue identifies a failed interaction without changing the local
// cause. Core uses the reason only when no more specific failure survived.
type RuntimeIssue struct {
	Reason string
	Cause  error
}

func (e RuntimeIssue) Error() string { return e.Cause.Error() }
func (e RuntimeIssue) Unwrap() error { return e.Cause }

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

// RegistrationReporter returns evidence from the handle that actually
// opened the thread. A later turn cannot manufacture a missing registration.
type RegistrationReporter interface{ RegistrationSHA256() string }

// ReclaimReporter reports the scope of process reclamation after Close.
type ReclaimReporter interface{ ReclaimScope() string }

// InterruptedUsageReporter reports usage from a confirmed backend interruption.
type InterruptedUsageReporter interface{ InterruptedUsage() *providerapi.Usage }

// TaskHooks are bound to one invocation, including each resumed child.
type TaskHooks struct {
	Parent                ParentRef
	WorkflowStar          bool
	RetainedWorkflowTools bool
	Directory             TaskDirectory // current Native invocation, including hosted children
	BindMeter             func(BudgetMeter)
	BindInteractionClock  func(InteractionClock)
	// A Native planet records an authorized, potentially mutating tool
	// immediately before execution. A failed recording stops the call.
	BeforeWorkflowEffect func(toolStartSeq int64) error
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
