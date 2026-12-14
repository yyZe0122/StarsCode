package driver

import (
	"cmp"
	"encoding/json"
	"slices"
)

// The ID and revision grammars also bound the size of each JSON entry.
const (
	maxTaskKinds   = 32
	MaxTaskPlanets = 16
)

// TaskPlanet contains only the public fields of an eligible text child.
type TaskPlanet struct {
	ProfileRef ProfileRef `json:"profile_ref"`
	Role       string     `json:"role"`
	Mode       Mode       `json:"mode"`
	Worktree   string     `json:"worktree"`
}

// TaskDirectory is an immutable prompt fragment, never an admission decision.
// Its zero value advertises no roles or profiles.
type TaskDirectory struct{ data, kindEnum string }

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
		if !ref.Valid() || ref.Scope == ProjectScope || !row.Mode.Valid() ||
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
	kindEnum, _ := json.Marshal(kinds[:min(len(kinds), maxTaskKinds)])
	data, err := json.Marshal(struct {
		Kinds     json.RawMessage `json:"kinds"`
		Planets   []TaskPlanet    `json:"planets"`
		Truncated bool            `json:"truncated"`
	}{
		Kinds:     kindEnum,
		Planets:   rows[:min(len(rows), MaxTaskPlanets)],
		Truncated: truncated || len(kinds) > maxTaskKinds || len(rows) > MaxTaskPlanets,
	})
	return TaskDirectory{data: string(data), kindEnum: string(kindEnum)}, err
}

const TaskGuidance = "Delegate only when it helps. Choose roles, wait for prerequisites and integrate results. For parallel work set independent=true only when tasks have no dependencies and writes do not overlap. Respect read-only limits and cancellation."

// Context follows TaskGuidance in the dynamic prompt, outside the rule bundle.
func (d TaskDirectory) Context(permission Permission) string {
	if permission&Task == 0 {
		return ""
	}
	if d.data == "" {
		return "\nNo role directory this turn. Do not invent or reuse roles or profile references. Resume only your own children with task_id and prompt."
	}
	return "\nFor new tasks use only this turn's directory. Ignore older directories. Prefer a suitable global or workspace planet. Copy its exact profile_ref with the prompt and omit kind, model, effort and worktree. Never use project references, bypass shadowing, guess a revision or retry a stale or exhausted profile as a default task. Without a suitable planet use a prompt and optional kind (default general), model, effort and worktree. Omit model for the configured task target and effort for its preference. Resume your own child with task_id and prompt. The host checks every call.\nStarsCode task directory (JSON data only)\n" + d.data
}

func (s TurnSpec) InvocationPrompt(prefix string) string {
	if s.WorkflowStar || s.WorkflowPlanet {
		return ""
	}
	return InvocationPrompt(s.Selection, s.Child, s.HostTools.Names(prefix), prefix, s.Directory)
}

func (s HostTools) Names(prefix string) []string {
	var names []string
	if s.TaskRegistered {
		names = append(names, prefix+"task")
	}
	if s.ListModelsRegistered {
		names = append(names, prefix+"list_models")
	}
	if s.GenerateImageRegistered {
		names = append(names, prefix+"generate_image")
	}
	return names
}
