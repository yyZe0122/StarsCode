package core

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type taskModel struct {
	Model       string      `json:"model"`
	Driver      string      `json:"driver"`
	Efforts     []string    `json:"efforts"`
	Mode        driver.Mode `json:"mode,omitempty"`
	Write       bool        `json:"file_write,omitempty"`
	Shell       bool        `json:"shell,omitempty"`
	MCP         bool        `json:"mcp,omitempty"`
	Delegate    bool        `json:"delegate,omitempty"`
	Approval    bool        `json:"approval_required,omitempty"`
	Preselected bool        `json:"preselected,omitempty"`
}

type taskModelPage struct {
	workflowRequirements
	Models      []taskModel           `json:"models"`
	NextOffset  int                   `json:"next_offset,omitempty"`
	StateSeq    int64                 `json:"state_seq,omitempty,string"`
	NodeID      string                `json:"node_id,omitempty"`
	NextAfterID string                `json:"next_after_id,omitempty"`
	Role        string                `json:"role,omitempty"`
	Worktree    agentprofile.Worktree `json:"worktree,omitempty"`
	Input       string                `json:"input,omitempty"`
	Output      string                `json:"output,omitempty"`
}

const taskModelPageBytes = driver.MaxTaskResultBytes

func (s candidateStep) validTaskTarget() bool { return s.valid() }

func (s candidateStep) safeTaskTarget(snapshot *providerconfig.Snapshot) bool {
	return s.validTaskTarget() && !snapshot.ContainsCredential(s.Model) && !snapshot.ContainsCredential(s.Effort)
}

// Only explicit entries in this turn's catalog are advertised.
// Do not resolve credentials, follow wire aliases or inspect the backend.
func (c *Core) catalogTaskModel(snapshot *providerconfig.Snapshot, inst providerconfig.CatalogInstance, key string) (taskModel, bool) {
	ref := inst.ID + "/" + key
	row := taskModel{Model: ref, Driver: inst.Driver, Efforts: []string{}}
	_, listed := inst.Models[key]
	step := candidateStep{Driver: inst.Driver, Model: ref}
	if !inst.Enabled || !listed || strings.Contains(inst.ID, "/") || !validDriverModelID(inst.Driver, key) ||
		snapshot.ModelUnavailable(ref) ||
		!step.safe(snapshot) || strings.ContainsAny(ref, "?#") {
		return row, false
	}
	for _, effort := range c.declaredEfforts(snapshot.SavedRevision, inst, key) {
		step.Effort = effort
		if step.safeTaskTarget(snapshot) && !strings.ContainsAny(effort, "/?#") {
			row.Efforts = append(row.Efforts, effort)
		}
	}
	// An individual choice must fit intact, including the cursor envelope.
	data, _ := json.Marshal(taskModelPage{Models: []taskModel{row}, NextOffset: math.MaxInt})
	return row, len(data) <= taskModelPageBytes
}

func (c *Core) checkTaskTarget(snapshot *providerconfig.Snapshot, selected driver.Selection, effort *string) error {
	provider, key, _ := driver.SplitModelRef(selected.Model)
	for _, inst := range snapshot.Catalog().Instances {
		if inst.ID != provider || inst.Driver != selected.Driver {
			continue
		}
		if !inst.Enabled {
			return providerconfig.ErrInstanceDisabled
		}
		if _, listed := inst.Models[key]; !listed && inst.Driver == driver.NativeID && effort == nil {
			if strings.ContainsAny(selected.Model, "?#") || !(candidateStep{Driver: selected.Driver, Model: selected.Model}).safe(snapshot) {
				return driver.InvalidSelection
			}
			_, err := snapshot.Resolve(selected.Model)
			return err
		}
		row, ok := c.catalogTaskModel(snapshot, inst, key)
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

// Keep the existing model ceiling and allow for a maximally escaped node ID
// plus the actual role. The remaining 512 bytes cover flags, enums and cursor.
func validPlanetModelRef(ref, role string) bool {
	raw, _ := json.Marshal(ref)
	encodedRole, _ := json.Marshal(role)
	reserve := max(1024, 512+64*6+len(encodedRole))
	return len(raw) <= taskModelPageBytes-reserve && !strings.ContainsAny(ref, "?#")
}

func (c *Core) checkPlanetTarget(ctx context.Context, snapshot *providerconfig.Snapshot, workspace string, selected driver.Selection) error {
	if err := c.checkTaskTarget(snapshot, selected, nil); err != nil {
		return err
	}
	if !validPlanetModelRef(selected.Model, selected.Role) || c.shouldWithholdInput(selected.Model) {
		return driver.UnknownModel
	}
	return c.checkAutomaticTarget(ctx, snapshot, workspace, selected)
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
	if args.ProfileRef != nil {
		if args.Kind != "" || args.Worktree {
			return "", driver.InvalidSelection
		}
	} else if args.Kind == "" {
		args.Kind = driver.RoleGeneral
	}
	if args.Offset < 0 || args.ProfileRef == nil && (!driver.ValidRole(args.Kind) || !r.snapshot.HasRole(args.Kind)) {
		return "", driver.InvalidSelection
	}
	at, budget := c.sampleBudget(r, s, path)
	if !budget.available(at) {
		return "", driver.TaskBudgetExceeded
	}
	if args.ProfileRef != nil {
		return c.listPlanetModels(ctx, call, parent, *args.ProfileRef, nil, args.Offset)
	}
	rows := []taskModel{}
	for _, inst := range r.snapshot.Catalog().Instances {
		for key := range inst.Models {
			if ctx.Err() != nil || call.ctx.Err() != nil {
				return "", context.Canceled
			}
			row, ok := c.catalogTaskModel(r.snapshot, inst, key)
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
	return taskModelPage{Models: rows}.encode(args.Offset)
}

// Both tools list only exact entries in the current snapshot. Derive the
// effective effects from admission, never from a model's advertised name.
func (c *Core) listPlanetModels(ctx context.Context, call *scheduledCall, parent childParent, ref driver.ProfileRef, node *workflow.Node, offset int) (string, error) {
	r, s := call.run, call.run.tree.state
	req := NodeSpec{ProfileRef: &ref}
	p, _, err := c.childProfile(ctx, r, call.ref.TaskID, req, taskNode{})
	if err != nil {
		return "", err
	}
	if p.Kind != agentprofile.Planet || node != nil && p.Binding.Slot != agentprofile.DefaultSlot || c.shouldWithholdInput(p.Role) {
		return "", driver.BindingMismatch
	}
	page := taskModelPage{Models: []taskModel{}, Role: p.Role, Worktree: p.Worktree, Input: agentprofile.Text, Output: agentprofile.Text}
	var preferred string
	if node != nil {
		page.StateSeq, page.NodeID = s.workflow.StateSeq, node.NodeID
		page.workflowRequirements = s.requirementStatus()
		preferred = s.workflowPlanetSpec(*node, "").Selection.Model
		need, err := node.MediaRequirements()
		if err != nil {
			return "", err
		}
		if need.Input != "" {
			page.Input = need.Input
		}
		if need.Output != "" {
			page.Output = need.Output
		}
	}
	// Snapshot.Models is sorted and deduplicated. One extra match suffices
	// to know whether another page exists.
	for _, model := range r.snapshot.Models {
		if ctx.Err() != nil || call.ctx.Err() != nil {
			return "", context.Canceled
		}
		req.Selection.Model = model.ID
		var choice childChoice
		if node == nil {
			choice, err = c.planChild(ctx, r.snapshot, parent, req, taskNode{}, "", p)
		} else {
			choice, err = c.preparePlanetStep(ctx, r, parent, req, "", p, *node, model.ID)
		}
		if err != nil {
			continue
		}
		x := choice.binding.selection
		page.Models = append(page.Models, taskModel{
			Model: x.Model, Driver: x.Driver, Efforts: []string{}, Mode: x.Mode,
			Write: x.Permission&driver.FileWrite != 0, Shell: x.Permission&driver.Shell != 0,
			MCP: x.Permission&driver.MCP != 0, Delegate: x.Permission&driver.Task != 0,
			Approval: choice.evidence.PermissionMode == "approval", Preselected: x.Model == preferred,
		})
		if len(page.Models)-offset > 64 {
			break
		}
	}
	if !c.canExecute(call) || ctx.Err() != nil {
		return "", driver.TaskParentMismatch
	}
	return page.encode(offset)
}

func (p taskModelPage) encode(offset int) (string, error) {
	rows := p.Models
	if p.NodeID != "" && offset > 0 && offset >= len(rows) {
		return "", driver.InvalidSelection
	}
	start := min(offset, len(rows))
	end := min(start+64, len(rows))
	for {
		page := p
		page.Models = rows[start:end]
		if end < len(rows) {
			if p.NodeID == "" {
				page.NextOffset = end
			} else {
				page.NextAfterID = strconv.Itoa(end)
			}
		}
		data, err := json.Marshal(page)
		if err != nil {
			return "", err
		}
		if len(data) <= taskModelPageBytes {
			return string(data), nil
		}
		// An empty page with the same cursor would strand the caller.
		if end <= start+1 {
			return "", driver.InvalidSelection
		}
		end--
	}
}
