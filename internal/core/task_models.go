package core

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type taskModel struct {
	Model   string   `json:"model"`
	Driver  string   `json:"driver"`
	Efforts []string `json:"efforts"`
}

type taskModelPage struct {
	Models     []taskModel `json:"models"`
	NextOffset int         `json:"next_offset,omitempty"`
}

const taskModelPageBytes = 10000 // smaller of the Native and official tool limits

// Only explicit entries in this turn's catalog can be selected by name.
// Do not resolve credentials, follow wire aliases or inspect the backend.
func catalogTaskModel(snapshot *providerconfig.Snapshot, inst providerconfig.CatalogInstance, key string) (taskModel, bool) {
	ref := inst.ID + "/" + key
	row := taskModel{Model: ref, Driver: inst.Driver, Efforts: []string{}}
	_, listed := inst.Models[key]
	step := candidateStep{Driver: inst.Driver, Model: ref}
	if !listed || strings.Contains(inst.ID, "/") || !validDriverModelID(inst.Driver, key) ||
		snapshot.ModelUnavailable(ref) || inst.Driver == driver.NativeID && snapshot.CompactCredentialsMissing() ||
		!step.safe(snapshot) || strings.ContainsAny(ref, "?#") {
		return row, false
	}
	for _, effort := range inst.Efforts[key] {
		step.Effort = effort
		if step.safe(snapshot) && !strings.ContainsAny(effort, "/?#") {
			row.Efforts = append(row.Efforts, effort)
		}
	}
	// An individual choice must fit intact, including the cursor envelope.
	data, _ := json.Marshal(taskModelPage{Models: []taskModel{row}, NextOffset: math.MaxInt})
	return row, len(data) <= taskModelPageBytes
}

func checkTaskTarget(snapshot *providerconfig.Snapshot, selected driver.Selection, effort *string) error {
	provider, key, _ := driver.SplitModelRef(selected.Model)
	for _, inst := range snapshot.Catalog().Instances {
		if inst.ID != provider || inst.Driver != selected.Driver {
			continue
		}
		row, ok := catalogTaskModel(snapshot, inst, key)
		if !ok {
			return driver.UnknownModel
		}
		if effort != nil && !slices.Contains(row.Efforts, *effort) {
			return driver.InvalidSelection
		}
		return nil
	}
	return driver.UnknownModel
}

func (s *treeState) taskTools(id string) driver.HostTools {
	selected := s.calls[id].selection
	if selected.Driver == driver.NativeID && selected.Permission&driver.Task != 0 {
		return driver.HostTools{TaskRegistered: true, ListModelsRegistered: s.workflow == nil}
	}
	binding := s.nodes[id].binding
	if id == s.view.TreeID {
		binding = s.rootBackends[identityOf(selected)].binding
	}
	return binding.registeredTools(selected)
}

func (c *Core) listTaskModels(ctx context.Context, call *scheduledCall, attempt int, args driver.ListModelsArguments) (string, error) {
	r, ref := call.run, call.ref
	t := r.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	path, err := s.parentPath(ref)
	if err != nil || t.problem != nil || t.lease.Load() != r ||
		len(s.calls[ref.TaskID].rejectedTargets) != attempt || !c.canExecute(call) || !s.rulesReady(ref.TaskID) {
		return "", driver.TaskParentMismatch
	}
	parent := s.childParent(ref.TaskID, call.adapter)
	if parent.workflow || !parent.adapter.caps.HostTasks || parent.selection.Permission&driver.Task == 0 ||
		!s.taskTools(ref.TaskID).ListModelsRegistered {
		return "", driver.PermissionUnsupported
	}
	if args.Kind == "" {
		args.Kind = driver.RoleGeneral
	}
	if args.Offset < 0 || !driver.ValidRole(args.Kind) || !r.snapshot.HasRole(args.Kind) {
		return "", driver.InvalidSelection
	}
	at, budget := c.sampleBudget(r, s, path)
	if !budget.available(at) {
		return "", driver.TaskBudgetExceeded
	}
	parent.limitedSteps = budget.LimitedSteps
	rows := []taskModel{}
	for _, inst := range r.snapshot.Catalog().Instances {
		for key := range inst.Models {
			if ctx.Err() != nil || call.ctx.Err() != nil {
				return "", context.Canceled
			}
			row, ok := catalogTaskModel(r.snapshot, inst, key)
			if !ok {
				continue
			}
			req := NodeSpec{Selection: driver.Selection{Role: args.Kind, Model: row.Model}, Worktree: &args.Worktree}
			if _, err := c.childPolicy(r.snapshot, parent, req, taskNode{}, "", nil, args.Worktree); err == nil {
				rows = append(rows, row)
			}
		}
	}
	slices.SortFunc(rows, func(a, b taskModel) int { return strings.Compare(a.Model, b.Model) })
	start := min(args.Offset, len(rows))
	end := min(start+32, len(rows))
	for {
		page := taskModelPage{Models: rows[start:end]}
		if end < len(rows) {
			page.NextOffset = end
		}
		data, _ := json.Marshal(page)
		if len(data) <= taskModelPageBytes {
			return string(data), nil
		}
		end--
	}
}
