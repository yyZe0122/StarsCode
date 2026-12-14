package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// ParentRef identifies one admission in an active run. The host supplies it.
type ParentRef struct {
	TreeID string
	RunID  string
	TaskID string
	Seq    int64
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

// TaskProfileRefSchema is the optional profile_ref property of hosted task tools.
const TaskProfileRefSchema = `{"type":"object","description":"Use only an explicitly supplied child profile reference. Do not infer its fields.",
"required":["scope","profile_id","revision"],"additionalProperties":false,"properties":{
"scope":{"type":"string","enum":["global","workspace"]},
"profile_id":{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,63}$"},
"revision":{"type":"string","pattern":"^[0-9a-f]{64}$"}}}`

func ParseTaskArguments(raw json.RawMessage) (TaskArguments, error) {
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
		return invalid, errors.New("prompt is required")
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
		if args.ProfileRef.Scope == ProjectScope {
			return invalid, PermissionUnsupported
		}
		if args.Kind != nil || args.Model != nil || args.Effort != nil || args.Worktree != nil {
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
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') || !utf8.Valid(raw) || !json.Valid(raw) {
		return InvalidSelection
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return InvalidSelection
		}
		field, ok := fields[key.(string)]
		if !ok {
			return InvalidSelection
		}
		delete(fields, key.(string))
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, field) != nil {
			return InvalidSelection
		}
	}
	return nil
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

// TaskWork has passed tool validation. The host selects the driver for a
// tool prompt. Run lets Native reuse its parent's meter for a Native child.
type TaskWork struct {
	Workflow *WorkflowAction // A host action instead of a free-form child request.
	Spec     NodeSpec
	Prompt   string
	Deadline time.Time
	Run      func(context.Context, AdmittedNode, TurnOptions) (string, error)
	// A Native supervisor shares its meter with a Native planet. Only the
	// host knows the prompt and session binding after checking the step.
	RunWorkflow func(ctx context.Context, node AdmittedNode, prompt string, create bool, turn TurnOptions) (string, error)
	// Settled can record a result while the parent is waiting. Dispatch
	// calls it serially as results become available, outside scheduler and tree locks.
	Settled func(TaskResult)
}

type TaskResult struct {
	Node     AdmittedNode
	Text     string
	Models   string // complete, bounded list_models JSON for an official tool reply
	Err      error
	Executed bool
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
	TreeDepthLimit          SelectionError = "tree_depth_limit"
	TreeNodeLimit           SelectionError = "tree_node_limit"
	TaskBudgetExceeded      SelectionError = "task_budget_exceeded"
	WorktreeRequiresHost    SelectionError = "worktree_requires_persistent_host"
	WorktreeNested          SelectionError = "worktree_nested_forbidden"
	WorktreeBindingMismatch SelectionError = "worktree_binding_mismatch"
	WorktreeUnresolved      SelectionError = "worktree_unresolved"
)

const WorktreeForbiddenEffects = Shell | MCP
