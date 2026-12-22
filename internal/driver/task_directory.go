package driver

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	maxTaskKinds          = 128
	MaxTaskPlanets        = 64
	maxTaskDirectoryBytes = 32 << 10 // includes JSON escaping, keys and truncation marker
)

// TaskPlanet contains only the public fields of an eligible text child.
type TaskPlanet struct {
	ProfileRef ProfileRef `json:"profile_ref"`
	Role       string     `json:"role"`
	Mode       Mode       `json:"mode"`
	Worktree   string     `json:"worktree"`
	AutoModel  bool       `json:"auto_model,omitempty"`
}

// TaskDirectory is an immutable prompt fragment, never an admission decision.
// Its zero value advertises no roles or profiles.
type TaskDirectory struct {
	data, kindEnum string
}

// KindEnumJSON is the same bounded list sent in the prompt. An empty
// directory supplies no enum, even when the engine has configured roles.
func (d TaskDirectory) KindEnumJSON() string { return d.kindEnum }

// NewTaskDirectory takes the snapshot's custom roles and the host's eligible
// effective planets. Set truncated if the host stopped scanning early.
func NewTaskDirectory(roles []string, web bool, planets []TaskPlanet, truncated bool) (TaskDirectory, error) {
	kinds := []string{RoleGeneral, RoleExplore}
	if web {
		kinds = append(kinds, RoleWeb)
	}
	firstCustom := len(kinds)
	kinds = append(kinds, roles...)
	custom := kinds[firstCustom:]
	slices.Sort(custom)
	for i, role := range custom {
		if !ValidRole(role) || BuiltinRole(role) || i > 0 && role == custom[i-1] {
			return TaskDirectory{}, InvalidSelection
		}
	}
	rows := append([]TaskPlanet{}, planets...)
	slices.SortFunc(rows, func(a, b TaskPlanet) int {
		return cmp.Compare(a.ProfileRef.ProfileID, b.ProfileRef.ProfileID)
	})
	for i, row := range rows {
		ref := row.ProfileRef
		if !ref.Valid() || !row.Mode.Valid() ||
			row.Worktree != "inherit" && row.Worktree != "isolated" {
			return TaskDirectory{}, InvalidSelection
		}
		if i > 0 && ref.ProfileID == rows[i-1].ProfileRef.ProfileID {
			return TaskDirectory{}, ProfileConflict
		}
		if _, ok := slices.BinarySearch(custom, row.Role); !ok && !slices.Contains(kinds[:firstCustom], row.Role) {
			return TaskDirectory{}, UnknownRole
		}
	}
	// Cut only between complete records so a listed reference can be copied verbatim.
	names := kinds[:min(len(kinds), maxTaskKinds)]
	shown := rows[:min(len(rows), MaxTaskPlanets)]
	for {
		kindEnum, _ := json.Marshal(names)
		data, err := json.Marshal(struct {
			Kinds     json.RawMessage `json:"kinds"`
			Planets   []TaskPlanet    `json:"planets"`
			Truncated bool            `json:"truncated"`
		}{
			Kinds:     kindEnum,
			Planets:   shown,
			Truncated: truncated || len(names) < len(kinds) || len(shown) < len(rows),
		})
		if err != nil || len(data) <= maxTaskDirectoryBytes {
			return TaskDirectory{data: string(data), kindEnum: string(kindEnum)}, err
		}
		// Shorten the larger list, keeping built-ins and both sorted prefixes.
		if len(kindEnum)*2 > len(data) {
			names = names[:len(names)-1]
		} else {
			shown = shown[:len(shown)-1]
		}
	}
}

const TaskGuidance = "Delegate only when it helps. Choose roles, wait for prerequisites and integrate results. For parallel work set independent=true only when tasks have no dependencies and writes do not overlap. Respect read-only limits and cancellation."

// Context follows TaskGuidance in the dynamic prompt, outside the rule bundle.
func (d TaskDirectory) Context(lang promptlang.Language, permission Permission) string {
	if permission&Task == 0 {
		return ""
	}
	if d.data == "" {
		return lang.Text("\n本轮没有角色目录。可用明确提供的有效引用或默认角色，不要猜测模板修订。", "\nNo role directory this turn. Use an explicitly supplied valid reference or the default role. Never guess a revision.")
	}
	return lang.Text("\n优先选择当前目录中的全局、工作区或项目行星，也可使用明确提供的有效引用。随 prompt 原样传入其 profile_ref，省略 kind、effort 和 worktree。可按任务选择可用模型，省略 model 则沿用行星的预选。禁止绕过同名遮蔽、猜测修订或把失效和候选耗尽的模板按默认任务重试。无合适行星时，传入 prompt，可选 kind（默认 general）、model、effort 和 worktree。省略 model 使用已配置的任务目标，省略 effort 使用目标偏好。续接自己的子任务只传 task_id 和 prompt。宿主逐次核验。\nStarsCode 任务目录（仅作 JSON 数据）\n", "\nPrefer a suitable global, workspace or project planet in the current directory. An explicitly supplied valid reference can also be used. Copy its exact profile_ref with the prompt and omit kind, effort and worktree. Choose an eligible model for the task or omit model to accept the planet's preference. Never bypass shadowing, guess a revision or retry a stale or exhausted profile as a default task. Without a suitable planet use a prompt and optional kind (default general), model, effort and worktree. Omit model for the configured task target and effort for its preference. Resume your own child with task_id and prompt. The host checks every call.\nStarsCode task directory (JSON data only)\n") + d.data
}

func (s TurnSpec) InvocationPrompt(prefix string) string {
	if s.WorkflowStar || s.WorkflowPlanet {
		return ""
	}
	return InvocationPromptFor(s.PromptLanguage, s.Selection, s.Child, s.HostTools.Names(prefix), prefix, s.Directory)
}

func (s HostTools) Names(prefix string) []string {
	var names []string
	if s.TaskRegistered {
		names = append(names, prefix+"task")
	}
	if s.ListModelsRegistered {
		names = append(names, prefix+"list_models")
	}
	if s.Allows("task_batch") {
		names = append(names, prefix+"task_batch")
	}
	if s.GenerateImageRegistered {
		names = append(names, prefix+"generate_image")
	}
	if s.RecallRegistered {
		names = append(names, prefix+"recall_context")
	}
	if s.NotebookRegistered {
		names = append(names, prefix+"task_notebook")
	}
	return names
}
