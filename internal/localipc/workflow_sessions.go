package localipc

import (
	"cmp"
	"strings"
)

func (p ListWorkflowSessionsParams) Valid() bool {
	return (p.View == "active" || p.View == "ended" || p.View == "archived") &&
		(p.AfterID == "" || hexIDPattern.MatchString(p.AfterID)) && p.Limit >= 0 && p.Limit <= WorkspaceIndexLimit
}

func decodeListWorkflowSessionsParams(o object) (ListWorkflowSessionsParams, error) {
	p := ListWorkflowSessionsParams{Limit: WorkspaceIndexLimit}
	if o.decode(map[string]any{"view": &p.View}, map[string]any{"after_id": &p.AfterID, "limit": &p.Limit, "include_model": &p.IncludeModel}) != nil ||
		!p.Valid() || p.Limit == 0 || o["after_id"] != nil && p.AfterID == "" {
		return ListWorkflowSessionsParams{}, errIndexParams
	}
	return p, nil
}

func (p ListWorkflowSessionsParams) indexReply() executionIndexReply {
	return executionIndexReply{method: ListWorkflowSessions, after: p.AfterID, view: p.View, limit: cmp.Or(p.Limit, WorkspaceIndexLimit), includeModel: p.IncludeModel}
}

// View classifies an instance, not its most recent supervisor turn.
func (r WorkflowSessionSummary) View() string {
	switch r.Status {
	case "completed", "terminated":
		if r.ArchivedAt != "" {
			return "archived"
		}
		return "ended"
	case "running", "waiting", "lost_run", "unknown", "needs_decision", "between_turns":
		if r.ArchivedAt == "" {
			return "active"
		}
	}
	return ""
}

func (r *WorkflowSessionSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || r.WorkspaceProject.decode(o) != nil || o.decode(map[string]any{
		"workspace": (*unicodeText)(&r.Workspace), "workspace_key": &r.WorkspaceKey,
		"tree_id": &r.TreeID, "head_seq": (*wireSequence)(&r.HeadSeq), "updated_at": &r.UpdatedAt,
		"title": (*unicodeText)(&r.Title), "workflow_name": (*unicodeText)(&r.WorkflowName), "status": &r.Status,
	}, map[string]any{"workflow_ref": &r.WorkflowRef, "archived_at": &r.ArchivedAt, "pinned_at": &r.PinnedAt,
		"model_ref": (*unicodeText)(&r.ModelRef)}) != nil || o["model_ref"] != nil && r.ModelRef == "" ||
		o["pinned_at"] != nil && r.PinnedAt == "" || o["archived_at"] != nil && r.ArchivedAt == "" {
		return errIndexPage
	}
	return nil
}

func (r WorkflowSessionSummary) Valid() bool {
	if !hexIDPattern.MatchString(r.TreeID) || r.HeadSeq < 1 || r.View() == "" ||
		!validTimestamp(r.UpdatedAt) || !validSessionTimes(r.ArchivedAt, r.PinnedAt) || r.ModelRef != "" && !ValidSessionModel(r.ModelRef) ||
		!ValidSessionTitle(r.Title) || !ValidSessionTitle(r.WorkflowName) || r.WorkflowRef != nil && !r.WorkflowRef.Valid() ||
		!workspaceKeyPattern.MatchString(r.WorkspaceKey) || r.Workspace == "" || strings.ContainsRune(r.Workspace, 0) ||
		checkFrameStrings(r.Workspace) != nil || !r.WorkspaceProject.valid() {
		return false
	}
	if r.WorktreeID != "" {
		return validRootPath(r.Workspace, r.WorktreeID) && r.WorkspaceKey != r.ProjectID
	}
	return r.ProjectID == "" || r.ProjectRoot == r.Workspace && r.ProjectID == r.WorkspaceKey
}

func (p WorkflowSessionsPage) validate() error {
	rows := p.WorkflowSessions
	if rows == nil || p.Partial && len(rows) == 0 {
		return errIndexPage
	}
	var last string
	for _, r := range rows {
		if !r.Valid() || r.TreeID <= last || r.View() != rows[0].View() || (r.ProjectID == "") != (rows[0].ProjectID == "") {
			return errIndexPage
		}
		last = r.TreeID
	}
	return checkIndexPage(len(rows), p.NextAfterID != "", last, p.NextAfterID)
}

func (p WorkflowSessionsPage) matchesConnection(ack HelloAck) bool {
	return ack.Allows(ListWorkflowSessions) && (len(p.WorkflowSessions) == 0 ||
		(p.WorkflowSessions[0].ProjectID != "") == (ack.Mode == ModePersistent))
}
