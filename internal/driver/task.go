package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	TaskToolTimeout    = 30 * time.Minute
	MaxTaskResultBytes = 24 << 10
)

// Hosted task calls can wait for a child. Other host tools retain their
// ordinary deadline. The invocation can always impose a shorter limit.
func HostToolTimeout(task bool, limit time.Duration) time.Duration {
	timeout := 10 * time.Minute
	if task {
		timeout = TaskToolTimeout
	}
	if limit > 0 {
		return min(timeout, limit)
	}
	return timeout
}

// ParentRef identifies one admission in an active run. The host supplies it.
type ParentRef struct {
	TreeID string
	RunID  string
	TaskID string
	Seq    int64
}

func (p ParentRef) IsRoot() bool {
	return p.TreeID != "" && p.TaskID == p.TreeID && p.RunID != "" && p.Seq > 0
}

type NodeSpec struct {
	TaskID     string // empty for a new node
	ProfileRef *ProfileRef
	Effort     *string
	Selection  Selection
	Permission *Permission
	Budget     BudgetRequest
	Worktree   *bool
}

type BudgetRequest struct {
	Steps    *int
	Duration *time.Duration
	Deadline *time.Time
}

// TaskBudget represents a ceiling or a sampled remainder. LimitedSteps
// distinguishes an exhausted finite budget from an unlimited one.
type TaskBudget struct {
	Steps        int
	LimitedSteps bool
	Duration     time.Duration
	Deadline     time.Time
}

type BudgetSample struct {
	At        time.Time
	Remaining TaskBudget
}

// BudgetMeter samples an active call. A false result means it has no separate meter.
type BudgetMeter func(ParentRef) (BudgetSample, bool)

// InteractionClock freezes or resumes one admission's effective duration at
// the time the host yields or grants its slot. Absolute deadlines still apply.
type InteractionClock func(call ParentRef, at time.Time, pause bool) error

type AdmittedNode struct {
	ParentRef
	ParentTaskID           string
	Depth                  int
	Lineage                []string
	Selection              Selection
	CompactModel           string  // admitted Native summary recipient
	Effort                 *string // same semantics as TurnSpec.Effort for hosted Native tasks
	PreviousCandidateModel string  // rejected owner of a possibly still-empty Native task session
	Budget                 TaskBudget
	Workspace              string // actual workspace at dispatch
	WorktreeKey            string // present only for a retained worktree
	BaseCommit             string
	CreateMissingSession   bool // a retained binding resumed before its first task_start
}

// TaskArguments is the task tool's input for both Native and official drivers.
type TaskArguments struct {
	Prompt      string
	ProfileRef  *ProfileRef
	Kind        *string
	Model       *string
	Effort      *string
	ID          string
	Independent bool
	Worktree    *bool
}

func taskIdentifierSchema(lang promptlang.Language) string {
	return `{"type":"string","minLength":1,"maxLength":64,"description":"` + lang.Text(
		"原样复制 Unicode 标识，保留空格和大小写。禁止控制字符和空白名称。",
		"Copy the exact Unicode identifier, including spaces and case. No control characters or blank names.") + `"}`
}

// TaskProfileRefSchema is the optional profile_ref property of hosted task tools.
var TaskProfileRefSchema = taskProfileRefSchema(promptlang.EN)

func taskProfileRefSchema(lang promptlang.Language) string {
	return `{"type":"object","description":"` + lang.Text(
		"只使用明确提供的子任务角色模板引用，禁止推测字段。",
		"Use only an explicitly supplied child profile reference. Do not infer its fields.") + `",
"required":["scope","profile_id","revision"],"additionalProperties":false,"properties":{
"scope":{"type":"string","enum":["global","workspace","project"]},
"profile_id":` + taskIdentifierSchema(lang) + `,
"revision":{"type":"string","pattern":"^[0-9a-f]{64}$"}}}`
}

func ParseTaskArguments(raw json.RawMessage) (TaskArguments, error) {
	return ParseTaskArgumentsFor(promptlang.EN, raw)
}

func ParseTaskArgumentsFor(lang promptlang.Language, raw json.RawMessage) (TaskArguments, error) {
	var args TaskArguments
	var invalid TaskArguments
	var id *string
	if err := decodeTaskFields(raw, map[string]any{
		"prompt": &args.Prompt, "kind": &args.Kind, "model": &args.Model,
		"profile_ref": &args.ProfileRef, "effort": &args.Effort,
		"task_id": &id, "independent": &args.Independent, "worktree": &args.Worktree,
	}); err != nil {
		return invalid, err
	}
	if strings.TrimSpace(args.Prompt) == "" {
		return invalid, errors.New(lang.Text("必须提供非空白的 prompt", "prompt is required"))
	}
	if args.Kind != nil && !ValidRole(*args.Kind) || args.Effort != nil && !SelectionValue(*args.Effort) {
		return invalid, InvalidSelection
	}
	if id != nil {
		if !SelectionValue(*id) || args.ProfileRef != nil || args.Model != nil || args.Kind != nil || args.Effort != nil {
			return invalid, BindingMismatch
		}
		if args.Worktree != nil {
			return invalid, WorktreeBindingMismatch
		}
		args.ID = *id
	}
	if args.ProfileRef != nil {
		if args.Kind != nil || args.Effort != nil || args.Worktree != nil {
			return invalid, InvalidSelection
		}
	}
	if args.Model != nil {
		if _, _, ok := SplitModelRef(*args.Model); !ok {
			return invalid, InvalidSelection
		}
	}
	return args, nil
}

// Consume each exact, non-null key at most once. The caller can check which
// optional keys were omitted, even when their zero values are meaningful.
func decodeTaskFields(raw json.RawMessage, fields map[string]any) error {
	if _, problem := consumeTaskFields(raw, fields); problem != "" {
		return InvalidSelection
	}
	return nil
}

// The offending key is untrusted. Only action decoders consult it, and only
// to select a field from their own allowlist.
func consumeTaskFields(raw json.RawMessage, fields map[string]any) (string, string) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') || !json.Valid(raw) || !ValidJSONUnicode(raw) {
		return "", "object"
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return "", "object"
		}
		name := key.(string)
		field, ok := fields[name]
		if !ok {
			return name, "unexpected"
		}
		delete(fields, name)
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, field) != nil {
			return name, "value"
		}
	}
	return "", ""
}

func (a TaskArguments) Spec() NodeSpec {
	var selected Selection
	if a.Kind != nil {
		selected.Role = *a.Kind
	}
	if a.Model != nil {
		selected.Model = *a.Model
	}
	return NodeSpec{TaskID: a.ID, ProfileRef: a.ProfileRef, Selection: selected, Worktree: a.Worktree, Effort: a.Effort}
}

// AddReceipt uses the last admitted attempt, never a child's own description.
// Empty effort explicitly means the backend received no effort parameter.
func (n AdmittedNode) AddReceipt(data map[string]string) {
	if n.TaskID == "" {
		return
	}
	data["task_id"] = n.TaskID
	if n.Selection.Model != "" {
		data["model"], data["driver"] = n.Selection.Model, n.Selection.Driver
		if n.Effort != nil {
			data["effort"] = *n.Effort
		}
	}
	if n.WorktreeKey != "" {
		data["worktree_key"], data["base_commit"] = n.WorktreeKey, n.BaseCommit
	}
}

// MCPTaskHost is scoped to one invocation. The MCP bridge checks registered
// tool names and decodes arguments before calling this surface. No process,
// Core or scheduler object is exposed to the external agent.
type MCPTaskHost interface {
	DispatchTask(context.Context, TaskWork) (TaskResult, error)
	DispatchTasks(context.Context, []TaskWork) ([]TaskResult, error)
	ModelPage(context.Context, ListModelsArguments, time.Time) TaskResult
}

func (hooks TaskHooks) DispatchTask(ctx context.Context, work TaskWork) (TaskResult, error) {
	results, err := hooks.DispatchTasks(ctx, []TaskWork{work})
	if err != nil {
		return TaskResult{}, err
	}
	return results[0], nil
}

// DispatchTasks yields the parent once. Never deliver partial results if
// the host could not resume the parent or lost the positional mapping.
func (hooks TaskHooks) DispatchTasks(ctx context.Context, work []TaskWork) ([]TaskResult, error) {
	if hooks.Dispatch == nil {
		return nil, PermissionUnsupported
	}
	results, err := hooks.Dispatch(ctx, work)
	if err != nil {
		return nil, err
	}
	if len(results) != len(work) {
		return nil, InvalidSelection
	}
	return results, nil
}

// TaskWork has passed tool validation. The host selects the driver for a
// tool prompt. Run lets Native reuse its parent's meter for a Native child.
type TaskWork struct {
	Workflow    *WorkflowAction // A host action instead of a free-form child request.
	Spec        NodeSpec
	Prompt      string
	Deadline    time.Time
	Independent bool
	Withdraw    context.Context // Optional per-request cancellation, independent of the parent context.
	Run         func(context.Context, AdmittedNode, TurnOptions) (string, error)
	// A Native supervisor shares its meter with a Native planet. Only the
	// host knows the prompt and session binding after checking the step.
	RunWorkflow func(ctx context.Context, node AdmittedNode, prompt string, create bool, turn TurnOptions) (string, error)
	// Active driver policy, never supplied by the model. Approving a task
	// cannot also approve a report.
	TaskApprovalRequired     bool `json:"-"`
	NotebookApprovalRequired bool `json:"-"`
	// A known remaining context allowance for this entire workflow reply.
	WorkflowResultTokens *int64 `json:"-"`
	// Settled can record a result while the parent is waiting. Dispatch
	// calls it serially as results become available, outside scheduler and tree locks.
	Settled func(TaskResult)
}

func (w TaskWork) IndependentNew() bool {
	return w.Independent && w.Workflow == nil && w.Spec.TaskID == ""
}

type TaskResult struct {
	Batch       *TaskBatch `json:"-"` // aggregate for one explicit host tool reply only
	Node        AdmittedNode
	Text        string
	Models      string        // complete, bounded list_models JSON for an official tool reply
	Recall      *RecallResult `json:"-"` // exact private tool page, never a child result
	Err         error
	Executed    bool   // entered the executor, not proof of a committed task_start
	StartReason string // safe pre-start failure code, independent of the internal error chain
}

// Workflow tools wrap the state page once. Only a byte-exact echo of
// that envelope can credit the private artifacts selected for this step.
func (r *TaskResult) TrackWorkflowDelivery(received func() error) {
	raw, _ := json.Marshal(map[string]string{"result": r.Text})
	r.Recall = &RecallResult{JSON: string(raw), Received: received, receiptError: NotebookFailed}
}

// ValidTaskStartReason is shared by the tree log, subscriptions and task history.
func ValidTaskStartReason(reason string) bool {
	switch reason {
	case "runtime_directory_error", string(OfficialPermissionUnavailable), "config_error",
		string(RulesError), "deadline_exceeded", string(TaskBudgetExceeded), string(BindingMismatch), "task_start_failed",
		string(WorktreeUnresolved), "worktree_checkout_failed", "worktree_unavailable", "worktree_invalid_root":
		return true
	}
	return false
}

// ForTool keeps startup diagnostics out of model input. An official admission
// has no backend reference until task_start. A resume keeps its original one.
func (r TaskResult) ForTool() TaskResult {
	return r.ForToolIn(promptlang.EN)
}

func (r TaskResult) ForToolIn(lang promptlang.Language) TaskResult {
	unbound := lang.Text("未能确认官方会话。此 task_id 只能用于查询历史。禁止用它续接、编造 UUID 或自动重新提交任务。",
		"No official session was confirmed. This task_id is for history only. Do not resume it, invent a UUID, or automatically resubmit the task.")
	if r.StartReason == "" {
		if hint := ActionHint(r.Err, lang); hint != "" {
			r.Text = hint
		}
		f := providerapi.FailureOf(r.Err)
		switch {
		case r.Node.TaskID == "" && r.Text == "" && errors.Is(r.Err, TaskNotResumable):
			r.Text, r.Err = unbound, TaskNotResumable
		case errors.Is(r.Err, context.Canceled):
			r.Err = context.Canceled
		case f != nil:
			r.Err = providerapi.WithFailure(r.Err, f)
		case errors.Is(r.Err, context.DeadlineExceeded):
			r.Err = context.DeadlineExceeded
		case r.Err != nil:
			if code, ok := errors.AsType[SelectionError](r.Err); ok {
				r.Err = code
			} else {
				r.Err = providerapi.WithFailure(r.Err, providerapi.NewFailure("turn_unknown"))
			}
		}
		return r
	}
	if !ValidTaskStartReason(r.StartReason) {
		r.StartReason = "task_start_failed"
	}
	r.Text, r.Err = "", SelectionError(r.StartReason)
	if r.Node.Selection.Driver != NativeID {
		if r.Node.Selection.BackendRef == "" {
			r.Text = unbound
		} else {
			r.Text = lang.Text("无法续接官方会话。请保留原 task_id，禁止自动重新提交任务。",
				"The official session could not be resumed. Keep the original task_id. Do not automatically resubmit the task.")
		}
	}
	return r
}

// AddToolError projects only safe classifications. Never quote a provider
// body, a process error or the underlying cause in a tool response.
func (r TaskResult) AddToolError(data map[string]string, fallback string) {
	if r.Err == nil {
		return
	}
	if f := providerapi.FailureOf(r.Err); f != nil && f.Code != "turn_unknown" {
		data["error"] = f.Code
	} else if code, ok := errors.AsType[SelectionError](r.Err); ok {
		data["error"] = string(code)
	} else if errors.Is(r.Err, context.Canceled) {
		data["error"] = "cancelled"
	} else if errors.Is(r.Err, context.DeadlineExceeded) {
		data["error"] = "deadline_exceeded"
	} else {
		data["error"] = fallback
	}
	if errors.Is(r.Err, ContextOverflow) {
		data["reason"] = string(ContextOverflow)
	}
}

type TaskTerminal string

const (
	TaskCompleted TaskTerminal = "completed"
	TaskFailed    TaskTerminal = "failed"
	TaskCancelled TaskTerminal = "cancelled"
)

func (s TaskTerminal) Valid() bool {
	return s == TaskCompleted || s == TaskFailed || s == TaskCancelled
}

// Cancellation carries the triggering time through asynchronous context wakeups.
type Cancellation struct {
	At    time.Time
	Cause error
}

func (c Cancellation) Error() string { return c.Cause.Error() }
func (c Cancellation) Unwrap() error { return c.Cause }

const (
	TaskParentMismatch      SelectionError = "task_parent_mismatch"
	TaskNotResumable        SelectionError = "task_not_resumable"
	TreeDepthLimit          SelectionError = "tree_depth_limit"
	TreeNodeLimit           SelectionError = "tree_node_limit"
	TaskBudgetExceeded      SelectionError = "task_budget_exceeded"
	ContextOverflow         SelectionError = "context_overflow"
	OutputTruncated         SelectionError = "output_truncated"
	WorktreeRequiresHost    SelectionError = "worktree_requires_persistent_host"
	WorktreeNested          SelectionError = "worktree_nested_forbidden"
	WorktreeBindingMismatch SelectionError = "worktree_binding_mismatch"
	WorktreeUnresolved      SelectionError = "worktree_unresolved"
)

const WorktreeForbiddenEffects = Shell | MCP

// PlanetTruncation describes only the last Native request. A nil counter
// was not reported. Keep the error text identical to the safe tool code.
type PlanetTruncation struct {
	MaxOutputTokens int64
	OutputTokens    *providerapi.TokenCount
	ReasoningTokens *providerapi.TokenCount
}

func (*PlanetTruncation) Error() string { return OutputTruncated.Error() }
func (*PlanetTruncation) Unwrap() error { return OutputTruncated }
