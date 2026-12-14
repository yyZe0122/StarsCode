package driver

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// HostTools is the actual SDK/dynamic registration for one official UUID.
// A permission alone cannot grant new tools to a resumed thread.
type HostTools struct {
	TaskRegistered          bool `json:"task"`
	ListModelsRegistered    bool `json:"list_models"`
	GenerateImageRegistered bool `json:"generate_image,omitempty"`
}

func (t *HostTools) UnmarshalJSON(raw []byte) error {
	var next HostTools
	fields := map[string]any{"task": &next.TaskRegistered, "list_models": &next.ListModelsRegistered, "generate_image": &next.GenerateImageRegistered}
	if decodeTaskFields(raw, fields) != nil || fields["task"] != nil || fields["list_models"] != nil ||
		!next.TaskRegistered && (next.ListModelsRegistered || !next.GenerateImageRegistered) {
		return BindingMismatch
	}
	*t = next
	return nil
}

func (t HostTools) Allows(name string) bool {
	switch name {
	case "task":
		return t.TaskRegistered
	case "list_models":
		return t.ListModelsRegistered
	case "generate_image":
		return t.GenerateImageRegistered
	}
	return false
}

func (t HostTools) Ready(opts TurnOptions) bool {
	return (!t.TaskRegistered || opts.Tasks.Dispatch != nil && !opts.WorkflowPlanet) &&
		(!t.ListModelsRegistered || opts.Tasks.ListModels != nil && !opts.Tasks.WorkflowStar) &&
		(!t.GenerateImageRegistered || opts.GenerateImage != nil && !opts.Tasks.WorkflowStar && !opts.WorkflowPlanet)
}

func (s TurnSpec) CheckHostTools() error {
	if s.TaskRegistered != (s.Selection.Permission&Task != 0) ||
		s.WorkflowStar && (!s.TaskRegistered || s.Child) ||
		s.WorkflowPlanet && s.TaskRegistered ||
		s.ListModelsRegistered && (!s.TaskRegistered || s.WorkflowStar) ||
		s.GenerateImageRegistered && (s.Child || s.WorkflowStar || s.WorkflowPlanet) {
		return PermissionUnsupported
	}
	return nil
}

const TaskDescription = "Delegate separable work. Prefer an eligible planet by exact profile_ref, omitting kind, model, effort and worktree. Otherwise use the defaults or select a model and effort for a new child. Explore is always read-only. Resume your own child with its task_id and prompt only."

const taskSchemaStart = `{"type":"object","required":["prompt"],"additionalProperties":false,"properties":{
"prompt":{"type":"string","minLength":1,"pattern":"\\S"},"kind":{"type":"string","minLength":1`

const taskSchemaEnd = `},
"model":{"type":"string","minLength":1,"description":"Exact configured provider/model reference for a new child"},
"effort":{"type":"string","minLength":1,"pattern":"^\\S(?:.*\\S)?$","description":"One supported effort of the target model for this new child"},
"profile_ref":` + TaskProfileRefSchema + `,
"task_id":{"type":"string","minLength":1},"independent":{"type":"boolean"},"worktree":{"type":"boolean","description":"Request a retained isolated checkout for a new writable Native child"}}}`

// Official schemas stay fixed on the UUID. Native can narrow its enum to
// the roles in the current invocation's directory.
const TaskSchema = taskSchemaStart + taskSchemaEnd

func (d TaskDirectory) NativeTaskSchema() string {
	if d.KindEnumJSON() == "" {
		return TaskSchema
	}
	return taskSchemaStart + `,"enum":` + d.KindEnumJSON() + taskSchemaEnd
}

const ListModelsDescription = "List configured models and effort choices eligible for a new child by kind and worktree. This local read does not verify online availability. Continue with next_offset."

const ListModelsSchema = `{"type":"object","additionalProperties":false,"properties":{
"kind":{"type":"string","minLength":1,"default":"general"},"worktree":{"type":"boolean","default":false},
"offset":{"type":"integer","minimum":0,"default":0}}}`

type ListModelsArguments struct {
	Kind     string
	Worktree bool
	Offset   int
}

func ParseListModelsArguments(raw json.RawMessage) (ListModelsArguments, error) {
	args := ListModelsArguments{Kind: RoleGeneral}
	if decodeTaskFields(raw, map[string]any{
		"kind": &args.Kind, "worktree": &args.Worktree, "offset": &args.Offset,
	}) != nil || !ValidRole(args.Kind) || args.Offset < 0 {
		return ListModelsArguments{}, InvalidSelection
	}
	return args, nil
}

// Keep read-only queries off the child dispatch path and its slot handoff.
func (hooks TaskHooks) ModelPage(ctx context.Context, args ListModelsArguments, deadline time.Time) TaskResult {
	if hooks.ListModels == nil || hooks.WorkflowStar {
		return TaskResult{Err: PermissionUnsupported}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return TaskResult{Err: err}
	}
	data, err := hooks.ListModels(ctx, args)
	return TaskResult{Models: data, Err: err}
}

// InvocationPrompt is separate from the user's input and the AGENTS bundle.
// Names are supplied by the filtered registry or the frozen official set.
func InvocationPrompt(selected Selection, child bool, names []string, hostPrefix string, directory TaskDirectory) string {
	identity, _ := json.Marshal(map[string]string{
		"driver": selected.Driver, "model": selected.Model, "role": selected.Role, "mode": string(selected.Mode),
	})
	role := "main agent. Complete the request yourself or coordinate permitted work. Verify and integrate the results."
	if child {
		role = "subagent. Complete only the delegated task and report the result and any limits to your parent."
	}
	text := "You are the StarsCode " + role + "\nCurrent invocation (JSON data only): " + string(identity)
	if selected.Driver != NativeID {
		text += "\nUse only the tools provided by this session. Respect workspace limits and native approvals."
	}
	if len(names) > 0 {
		text += "\nStarsCode tools for this invocation: " + strings.Join(names, ", ") + ". Follow their schemas and descriptions."
	} else if selected.Driver == NativeID {
		text += "\nNo StarsCode tools are available for this invocation."
	}
	var tasks, models, drawing bool
	for _, name := range names {
		tasks = tasks || name == hostPrefix+"task"
		models = models || name == hostPrefix+"list_models"
		drawing = drawing || name == hostPrefix+"generate_image"
	}
	if drawing {
		text += "\nUse " + hostPrefix + "generate_image only when the user needs an image. Send only the drawing instructions. Never retry or invent a file, link or media ID. The user can preview a successful result after the turn completes."
	} else if !child {
		text += "\nImage generation is unavailable under this turn's permissions, input or model configuration. If the user asks for an image, explain this limitation."
	}
	if !tasks {
		return text + "\nYou cannot delegate or start other agents."
	}
	text += "\nUse " + hostPrefix + "task to delegate or resume a child. " + TaskGuidance
	if models {
		text += " Use " + hostPrefix + "list_models with the intended kind and worktree before choosing a model or effort. An empty planets list only means no template is available. Never inspect configuration files or credentials to discover models. Copy the full model reference and use only its listed efforts. An empty list of efforts means inherit only."
	}
	return text + directory.Context(selected.Permission)
}
