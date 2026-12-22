package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkflowsListLimit = WorkspaceIndexLimit
	WorkflowAbsent     = workflow.Absent
)

type workflowsReadHost interface {
	WorkflowsList(context.Context, WorkflowsListParams) (WorkflowsListResult, error)
	WorkflowGet(context.Context, WorkflowGetParams) (WorkflowGetResult, error)
}

type workflowsManageHost interface {
	WorkflowSave(context.Context, WorkflowSaveParams) (WorkflowWriteResult, error)
	WorkflowArchive(context.Context, WorkflowArchiveParams) (WorkflowWriteResult, error)
	WorkflowDelete(context.Context, WorkflowDeleteParams) (WorkflowWriteResult, error)
}

type workflowsUseHost interface {
	WorkflowPreflight(context.Context, WorkflowPreflightParams) (WorkflowPreflightResult, error)
}

func (p WorkflowPreflightParams) usesWorkflowModel() bool { return p.MainModel != "" }
func (p WorkflowStartParams) usesWorkflowModel() bool     { return p.MainModel != "" }
func (p WorkflowSaveParams) usesWorkflowModel() bool {
	return slices.ContainsFunc(p.Workflow.Nodes, func(n workflow.Node) bool { return n.Model != "" })
}

// Inspect presence only. Without the extra capability even a malformed
// selection must be rejected before decoding the command's parameters.
func hasWorkflowModelField(method string, raw json.RawMessage) bool {
	fields, _ := parseTurnFields(raw)
	if method == WorkflowPreflight {
		return fields["main_model"] != nil
	}
	graph, _ := parseTurnFields(fields["workflow"])
	var nodes []object
	_ = json.Unmarshal(graph["nodes"], &nodes)
	return slices.ContainsFunc(nodes, func(n object) bool { return n["model"] != nil })
}

func takeWorkflowMainModel(o object, model *string) bool {
	return o["main_model"] == nil ||
		o.take("main_model", (*unicodeText)(model)) == nil && workflow.ValidModel(*model)
}

func workflowMethod(method string) bool {
	switch method {
	case WorkflowsList, WorkflowGet, WorkflowPreflight, WorkflowSave, WorkflowArchive, WorkflowDelete:
		return true
	}
	return false
}

var errWorkflowParams = errors.New("localipc: invalid workflow parameters")

func checkWorkflowParams(method string, params any) error {
	switch method {
	case WorkflowsList:
		return checkTypedRequestParams(params, func(p WorkflowsListParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.AfterID)
		})
	case WorkflowGet:
		return checkTypedRequestParams(params, func(p WorkflowGetParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.WorkflowID)
		})
	case WorkflowSave:
		return checkTypedRequestParams(params, func(p WorkflowSaveParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.WorkflowID, p.ExpectedRevision)
		})
	case WorkflowArchive:
		return checkTypedRequestParams(params, func(p WorkflowArchiveParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.WorkflowID, p.ExpectedRevision)
		})
	case WorkflowDelete:
		return checkTypedRequestParams(params, func(p WorkflowDeleteParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.WorkflowID, p.ExpectedRevision)
		})
	case WorkflowPreflight:
		return checkTypedRequestParams(params, func(p WorkflowPreflightParams) error {
			if err := checkWorkflowIntentStrings(p.PermissionIntents); err != nil {
				return err
			}
			return checkFrameStrings(p.Workspace, string(p.Ref.Scope), p.Ref.WorkflowID, p.Ref.Revision, p.MainModel)
		})
	}
	return errWorkflowParams
}

func decodeWorkflowParams(method string, raw json.RawMessage) (workflowParams, error) {
	o, err := parseObject(raw)
	if err != nil {
		return nil, errWorkflowParams
	}
	var workspace, id, revision string
	var scope driver.Scope
	if o["scope"] != nil && (method == WorkflowPreflight || o.take("scope", &scope) != nil || !scope.Valid()) {
		return nil, errWorkflowParams
	}
	if scope != driver.GlobalScope || o["workspace"] != nil {
		if o.take("workspace", (*unicodeText)(&workspace)) != nil || strings.TrimSpace(workspace) == "" || strings.ContainsRune(workspace, 0) {
			return nil, errWorkflowParams
		}
	}
	switch method {
	case WorkflowPreflight:
		p := WorkflowPreflightParams{Workspace: workspace}
		if !takeWorkflowMainModel(o, &p.MainModel) || !takeWorkflowPermissions(o, &p.PermissionIntents, &p.ShareTaskReports, &p.ReviewSharing) ||
			o.decode(map[string]any{"workflow_ref": &p.Ref}, map[string]any{"prompt_language": &p.PromptLanguage, "include_budget": &p.IncludeBudget}) != nil {
			return nil, errWorkflowParams
		}
		return p, nil
	case WorkflowsList:
		p := WorkflowsListParams{Workspace: workspace, Scope: scope, Limit: WorkflowsListLimit}
		if o.decode(nil, map[string]any{"after_id": (*unicodeText)(&p.AfterID), "limit": &p.Limit}) != nil ||
			o["after_id"] != nil && !driver.ValidProfileID(p.AfterID) || p.Limit < 1 || p.Limit > WorkflowsListLimit {
			return nil, errWorkflowParams
		}
		return p, nil
	}
	if o.take("workflow_id", (*unicodeText)(&id)) != nil || !driver.ValidProfileID(id) {
		return nil, errWorkflowParams
	}
	if method == WorkflowGet && len(o) == 0 {
		return WorkflowGetParams{Workspace: workspace, Scope: scope, WorkflowID: id}, nil
	}
	if scope == "" || o.take("expected_revision", &revision) != nil ||
		!driver.ValidProfileRevision(revision) && !(method == WorkflowSave && revision == WorkflowAbsent) {
		return nil, errWorkflowParams
	}
	if method == WorkflowSave {
		// Pass the original object to the strict, size-bounded template codec.
		// The host validates graph semantics and references under the write lock.
		var w workflow.WorkflowV1
		if o.take("workflow", &w) != nil || len(o) != 0 || w.WorkflowID != id {
			return nil, errWorkflowParams
		}
		return WorkflowSaveParams{Workspace: workspace, Scope: scope, WorkflowID: id, ExpectedRevision: revision, Workflow: w}, nil
	}
	if len(o) != 0 {
		return nil, errWorkflowParams
	}
	p := WorkflowArchiveParams{Workspace: workspace, Scope: scope, WorkflowID: id, ExpectedRevision: revision}
	switch method {
	case WorkflowArchive:
		return p, nil
	case WorkflowDelete:
		return WorkflowDeleteParams(p), nil
	}
	return nil, errWorkflowParams
}

func readWorkflow(ctx context.Context, host Host, id string, params workflowParams) (any, error) {
	var value any
	var err error
	switch p := params.(type) {
	case WorkflowsListParams:
		value, err = host.(workflowsReadHost).WorkflowsList(ctx, p)
	case WorkflowGetParams:
		value, err = host.(workflowsReadHost).WorkflowGet(ctx, p)
	case WorkflowPreflightParams:
		value, err = host.(workflowsUseHost).WorkflowPreflight(ctx, p)
		if errors.Is(err, CommandError("unsupported_command")) {
			return nil, CommandError("unsupported_command")
		}
	}
	if err != nil {
		return nil, workflowError(err)
	}
	if !params.reply().matches(value) {
		return nil, CommandError("invalid_result")
	}
	if page, ok := value.(WorkflowsListResult); ok {
		return page.fit(id)
	}
	return value, nil
}

func writeWorkflow(host workflowsManageHost, params workflowParams) (WorkflowWriteResult, error) {
	want := params.reply()
	ctx := context.Background()
	var result WorkflowWriteResult
	var err error
	switch p := params.(type) {
	case WorkflowSaveParams:
		result, err = host.WorkflowSave(ctx, p)
	case WorkflowArchiveParams:
		result, err = host.WorkflowArchive(ctx, p)
	case WorkflowDeleteParams:
		result, err = host.WorkflowDelete(ctx, p)
	}
	if err == nil && !want.matches(result) {
		return WorkflowWriteResult{}, CommandError("invalid_result")
	}
	return result, workflowError(err)
}
