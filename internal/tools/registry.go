// Package tools executes local tools directly. Read-only mode is enforced here,
// independently of the tool list advertised to the model.
package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Env struct {
	Workspace       string
	SessionID       string
	Ephemeral       bool // Do not persist shell overflow in memory-only sessions.
	ReadOnly        bool
	Child           bool
	Permission      *driver.Permission
	PermissionTier  driver.PermissionTier
	PermissionRules *ParsedPermissionRules
	Approve         func(context.Context, driver.ApprovalRequest) (driver.ApprovalDecision, error)
	MCPAllowed      func(server, tool string) bool
	Worktree        *os.Root
	Progress        func(string)
	BeforeEffect    func() error         // after approval and validation, before a potentially mutating operation
	Evidence        *driver.ToolEvidence // Private to this invocation, populated before output truncation.
	searchAllowed   func(path string, dir bool) bool

	// ObserveReclaim must not block. Only explicit shell teardown reports a result.
	ObserveReclaim func(scope string, cleanupFailed bool)
}

// Result carries tool text and the pre-truncation outcome used for repeat detection.
type Result struct {
	Text   string
	Failed bool
	Digest [sha256.Size]byte
	Usage  providerapi.Usage    `json:"-"` // billed host request, separate from the tool reply
	Recall *driver.RecallResult `json:"-"` // private receipt for the exact page saved under the lease
}

// JSONResult marks structured failures that still have a normal tool response body.
type JSONResult struct {
	Value  any
	Failed bool
	// digest optionally supplies a complete digest independent of display limits.
	digest [sha256.Size]byte
	// outputDigest covers full output that Value may contain only in part.
	outputDigest [sha256.Size]byte
}

type Handler func(context.Context, Env, json.RawMessage) (any, error)

// ArgumentError distinguishes rejection before the task handler from an
// authorization or dispatch failure. Its text is never a tool reply.
type ArgumentError struct{ error }

type Tool struct {
	Name         string
	Description  string
	Schema       json.RawMessage
	ReadOnly     bool
	RootOnly     bool
	WorkflowTask bool // The host registered task with the workflow action schema.
	Effects      driver.Permission
	Handler      Handler
}
type Registry struct {
	tools     map[string]Tool
	lang      promptlang.Language // Fixed when this invocation's tools are registered.
	Timeout   time.Duration
	MaxOutput int
}

const defaultToolTimeout = 10 * time.Minute

func New() *Registry {
	return NewWithFileVersions(&FileVersions{})
}

// NewWithFileVersions shares file proofs with other registries using versions.
func NewWithFileVersions(versions *FileVersions) *Registry {
	return NewFor("", versions)
}

// NewFor renders tool definitions for one invocation. Only file proofs are shared.
func NewFor(lang promptlang.Language, versions *FileVersions) *Registry {
	r := &Registry{tools: map[string]Tool{}, lang: lang, Timeout: defaultToolTimeout, MaxOutput: 160 << 10}
	r.registerRead(versions)
	r.files(versions)
	r.search()
	r.Register(Tool{
		Name:        "shell",
		Description: lang.Text("在工作区执行 shell 命令，返回合并输出和退出码。截断时可用 read 分页读取 output_file。", "Run a shell command in the workspace. Returns combined output and exit code. When truncated, use read on output_file if present."),
		Schema:      Schema(fmt.Sprintf(`{"command":{"type":"string"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":%d,"default":%d}}`, maxShellTimeoutSeconds, defaultShellTimeoutSeconds), "command"),
		Effects:     driver.Shell,
		Handler: func(ctx context.Context, env Env, raw json.RawMessage) (any, error) {
			return runShell(ctx, env, raw, r.MaxOutput)
		},
	})
	return r
}
func Schema(properties string, required ...string) json.RawMessage {
	r, _ := json.Marshal(required)
	if len(required) == 0 {
		r = []byte("[]")
	}
	return json.RawMessage(`{"type":"object","properties":` + properties + `,"required":` + string(r) + `,"additionalProperties":false}`)
}
func (r *Registry) Register(t Tool) {
	if t.Name == "" || t.Handler == nil || !json.Valid(t.Schema) {
		panic("invalid tool registration")
	}
	if _, ok := r.tools[t.Name]; ok {
		panic("duplicate tool: " + t.Name)
	}
	r.tools[t.Name] = t
}
func (r *Registry) Definitions(env Env) []providerapi.ToolDefinition {
	var out []providerapi.ToolDefinition
	for _, t := range r.tools {
		if t.denied(r.lang, env) != "" {
			continue
		}
		out = append(out, providerapi.ToolDefinition{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (t Tool) denied(lang promptlang.Language, env Env) string {
	if t.Name == "task_notebook" && env.PermissionRules.decide(env.PermissionTier, permissionTarget{tool: t.Name}) == deny {
		return lang.Text(" 已被权限规则禁用", " is disabled by permission rules")
	}
	if env.Worktree != nil && t.Effects&driver.WorktreeForbiddenEffects != 0 {
		return lang.Text(" 在独立工作树中不可用", " is unavailable in an isolated worktree")
	}
	if (env.ReadOnly || env.PermissionTier == driver.TierPlan) && (!t.ReadOnly || t.Effects&driver.MutatingEffects != 0) {
		return lang.Text(" 在 plan 模式下不可用", " is unavailable in plan mode")
	}
	if env.Child && t.RootOnly {
		return lang.Text(" 在子会话中不可用", " is unavailable in child sessions")
	}
	if env.Permission != nil && t.Effects&^*env.Permission != 0 {
		return lang.Text(" 在本轮权限下不可用", " is unavailable under the turn's permissions")
	}
	return ""
}

func (r *Registry) Execute(ctx context.Context, env Env, name string, args json.RawMessage) (Result, error) {
	t, ok := r.tools[name]
	if !ok {
		return Result{}, fmt.Errorf(r.lang.Text("未知工具 %q", "unknown tool %q"), name)
	}
	if env.Evidence != nil {
		// Only registered names classify a tool. Never copy a model-supplied
		// name or a configured MCP server identifier into shared evidence.
		switch t.Name {
		case "read", "write", "edit", "shell", "generate_image", "list_models":
			env.Evidence.Kind = t.Name
		case "grep", "glob":
			env.Evidence.Kind = "search"
		case "web_search", "web_extract":
			env.Evidence.Kind = "web"
		default:
			if t.Effects&driver.MCP != 0 {
				env.Evidence.Kind = "mcp"
			}
		}
	}
	if reason := t.denied(r.lang, env); reason != "" {
		return Result{}, errors.New(name + reason)
	}
	if err := validateArguments(r.lang, args, t.Schema); err != nil {
		if name == "recall_context" || name == "task_notebook" {
			return Result{}, driver.InvalidSelection
		}
		if name == "task" {
			return Result{}, ArgumentError{err}
		}
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := t.authorize(ctx, &env, args); err != nil {
		return Result{}, err
	}
	// Shell has its own per-command timer. Preserve caller deadlines and
	// explicit registry overrides without imposing the shorter default.
	if name != "ask_user" && (name != "shell" || r.Timeout != defaultToolTimeout) {
		timeout := r.Timeout
		if name == "task" && timeout == defaultToolTimeout {
			timeout = driver.TaskToolTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	value, err := t.Handler(ctx, env, args)
	if err != nil {
		return Result{}, err
	}
	if result, ok := value.(Result); ok {
		if name == "recall_context" && (len(result.Text) > r.MaxOutput || ctx.Err() != nil) {
			return Result{}, driver.RecallFailed
		}
		if name == "task_notebook" && (len(result.Text) > r.MaxOutput || ctx.Err() != nil) {
			return Result{}, driver.NotebookFailed
		}
		if result.Digest == ([sha256.Size]byte{}) {
			result.Digest = sha256.Sum256([]byte(result.Text))
		}
		result.Text = BoundTextFor(r.lang, result.Text, r.MaxOutput)
		return result, nil
	}
	structured, ok := value.(JSONResult)
	if ok {
		value = structured.Value
	}
	b, err := json.Marshal(value)
	if err != nil {
		return Result{}, err
	}
	digest := structured.digest
	if digest == ([sha256.Size]byte{}) {
		digest = sha256.Sum256(b)
		if structured.outputDigest != ([sha256.Size]byte{}) {
			digest = sha256.Sum256(append(digest[:], structured.outputDigest[:]...))
		}
	}
	if len(b) > r.MaxOutput {
		b, _ = json.Marshal(map[string]any{"truncated": true, "output": BoundTextFor(r.lang, string(b), r.MaxOutput/2-128)})
		if len(b) > r.MaxOutput {
			return Result{}, errors.New(r.lang.Text("工具输出额度不足以容纳截断结果的 JSON 结构", "tool output budget cannot fit the truncation envelope"))
		}
	}

	return Result{Text: string(b), Failed: structured.Failed, Digest: digest}, nil
}

// Validate the top-level contract before any effect. Concrete handlers validate
// field types and semantics; this is deliberately not a JSON Schema interpreter.
func validateArguments(lang promptlang.Language, raw, schema json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New(lang.Text("工具参数必须是 JSON 对象", "tool arguments must be a JSON object"))
	}
	var contract struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &contract); err != nil {
		return err
	}
	for _, name := range contract.Required {
		v, ok := fields[name]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return fmt.Errorf(lang.Text("%s 为必填参数，不能是 null", "%s is required and cannot be null"), name)
		}
	}
	for name, value := range fields {
		if _, ok := contract.Properties[name]; !ok {
			return fmt.Errorf(lang.Text("未知参数 %q", "unknown argument %q"), name)
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf(lang.Text("%s 不能是 null，不需要的可选参数请省略", "%s cannot be null; omit optional arguments"), name)
		}
	}
	return nil
}

func BoundText(text string, limit int) string {
	return BoundTextFor("", text, limit)
}

// BoundTextFor limits the final UTF-8 bytes, including the omission marker.
func BoundTextFor(lang promptlang.Language, text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	marker := lang.Text("\n... 输出已截断 ...\n", "\n... output truncated ...\n")
	if limit < len(marker) {
		for limit > 0 && !utf8.RuneStart(text[limit]) {
			limit--
		}
		return text[:limit]
	}
	n := (limit - len(marker)) / 2
	head, tail := n, len(text)-n
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return text[:head] + marker + text[tail:]
}
func Decode(raw json.RawMessage, v any) error {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
