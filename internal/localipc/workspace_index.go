package localipc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkspaceIndexLimit = 50
)

type workspaceIndexHost interface {
	ListWorkspaces(context.Context, ListWorkspacesParams) (ListWorkspacesResult, error)
	ListSessions(context.Context, ListSessionsParams) (ListSessionsResult, error)
}

func allowsSessionAgentStatus(caps []string) bool { return slices.Contains(caps, GroupCore) }

var (
	workspaceKeyPattern = regexp.MustCompile("^[0-9a-f]{64}$")
	errIndexParams      = errors.New("localipc: invalid workspace index parameters")
	errIndexPage        = errors.New("localipc: invalid workspace index page")
)

func workspaceIndexMethod(method string) bool {
	return method == ListWorkspaces || method == ListSessions
}

func decodeListWorkspacesParams(o object) (ListWorkspacesParams, error) {
	p := ListWorkspacesParams{Limit: WorkspaceIndexLimit}
	if o.decode(nil, map[string]any{"after_key": &p.AfterKey, "limit": &p.Limit}) != nil ||
		p.Limit < 1 || p.Limit > WorkspaceIndexLimit || o["after_key"] != nil && !workspaceKeyPattern.MatchString(p.AfterKey) {
		return ListWorkspacesParams{}, errIndexParams
	}
	return p, nil
}

func decodeListSessionsParams(o object) (ListSessionsParams, error) {
	p := ListSessionsParams{Limit: WorkspaceIndexLimit}
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace)}, map[string]any{
		"after_id": &p.AfterID, "limit": &p.Limit, "archived": &p.Archived, "include_model": &p.IncludeModel,
	}) != nil || p.Workspace == "" || p.Limit < 1 || p.Limit > WorkspaceIndexLimit ||
		o["after_id"] != nil && !hexIDPattern.MatchString(p.AfterID) {
		return ListSessionsParams{}, errIndexParams
	}
	return p, nil
}

func (v ListWorkspacesResult) MarshalJSON() ([]byte, error) {
	if v.Workspaces == nil {
		v.Workspaces = []WorkspaceSummary{}
	}
	type result ListWorkspacesResult
	return json.Marshal(result(v))
}

func (v ListSessionsResult) MarshalJSON() ([]byte, error) {
	if v.Sessions == nil {
		v.Sessions = []SessionSummary{}
	}
	type result ListSessionsResult
	return json.Marshal(result(v))
}

func decodeWorkspaceIndexResult(o object) (any, error) {
	if o["workspaces"] != nil {
		var v ListWorkspacesResult
		if o.decode(map[string]any{
			"workspaces": &v.Workspaces, "truncated": &v.Truncated, "partial": &v.Partial,
		}, map[string]any{"next_after_key": &v.NextAfterKey}) != nil || (o["next_after_key"] != nil) != v.Truncated {
			return nil, errIndexPage
		}
		return v, v.validate()
	}
	var v ListSessionsResult
	if o.decode(map[string]any{
		"sessions": &v.Sessions, "truncated": &v.Truncated, "partial": &v.Partial,
	}, map[string]any{"next_after_id": &v.NextAfterID}) != nil || (o["next_after_id"] != nil) != v.Truncated {
		return nil, errIndexPage
	}
	return v, v.validate()
}

func (p *WorkspaceProject) decode(o object) error {
	for key, dst := range map[string]*string{
		"project_root": &p.ProjectRoot, "project_id": &p.ProjectID, "branch": &p.Branch,
		"worktree_id": &p.WorktreeID, "worktree_state": &p.WorktreeState, "base_ref": &p.BaseRef, "base_oid": &p.BaseOID,
	} {
		if o[key] != nil && (o.take(key, (*unicodeText)(dst)) != nil || *dst == "") {
			return errIndexPage
		}
	}
	if !p.valid() {
		return errIndexPage
	}
	return nil
}

func (p WorkspaceProject) valid() bool {
	if p.ProjectRoot == "" {
		return p == (WorkspaceProject{})
	}
	if checkFrameStrings(p.ProjectRoot) != nil || strings.ContainsRune(p.ProjectRoot, 0) || !workspaceKeyPattern.MatchString(p.ProjectID) {
		return false
	}
	if p.WorktreeID == "" {
		return p.WorktreeState == "" && p.BaseRef == "" && p.BaseOID == "" && (p.Branch == "" || ValidGitBranch(p.Branch))
	}
	return hexIDPattern.MatchString(p.WorktreeID) && (p.WorktreeState == "active" || p.WorktreeState == "cleaned") &&
		validRootBranch(p.Branch) && validLocalRef(p.BaseRef) && rootOID.MatchString(p.BaseOID) && ValidGitWorkspace(p.ProjectRoot)
}

func (w *WorkspaceSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if err := w.WorkspaceProject.decode(o); err != nil {
		return err
	}
	return o.decode(map[string]any{
		"workspace_key": &w.WorkspaceKey, "workspace": (*unicodeText)(&w.Workspace),
		"updated_at": &w.UpdatedAt, "tree_count": &w.TreeCount,
	}, nil)
}

func (s *SessionSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if err := s.WorkspaceProject.decode(o); err != nil {
		return err
	}
	if err := o.takeTreeKind(&s.TreeKind); err != nil {
		return err
	}
	if err := o.decode(map[string]any{
		"tree_id": &s.TreeID, "title": (*unicodeText)(&s.Title),
		"updated_at": &s.UpdatedAt, "head_seq": (*wireSequence)(&s.HeadSeq),
	}, map[string]any{"agent": &s.Agent, "state": &s.State, "archived_at": &s.ArchivedAt, "pinned_at": &s.PinnedAt,
		"model_ref": (*unicodeText)(&s.ModelRef)}); err != nil {
		return err
	}
	if (o["archived_at"] != nil) != (s.ArchivedAt != "") || (o["pinned_at"] != nil) != (s.PinnedAt != "") ||
		(o["agent"] != nil) != (s.Agent != "") || (o["state"] != nil) != (s.State != "") ||
		(o["model_ref"] != nil) != (s.ModelRef != "") || !s.validStatus() {
		return errIndexPage
	}
	return nil
}

func validSessionTimes(archived, pinned string) bool {
	if archived != "" {
		return pinned == "" && validTimestamp(archived)
	}
	return pinned == "" || validTimestamp(pinned)
}

// ValidSessionModel permits nested model keys but excludes paths and credentials.
func ValidSessionModel(ref string) bool {
	return workflow.ValidModel(ref) && !sensitiveCandidate.MatchString(ref)
}

func (s SessionSummary) validStatus() bool {
	if !validSessionTimes(s.ArchivedAt, s.PinnedAt) || s.ModelRef != "" && !ValidSessionModel(s.ModelRef) {
		return false
	}
	switch s.Agent {
	case "":
		return s.State == ""
	case "native", "codex", "claude", "antigravity", "kimi-code", "local-command", "unknown":
	default:
		return false
	}
	switch s.State {
	case "running", "waiting", "completed", "failed", "cancelled", "unresolved", "unknown":
		return true
	}
	return false
}

func (v ListSessionsResult) matchesStatus(h HelloAck, archived bool) bool {
	caps := h.Capabilities
	granted := allowsSessionAgentStatus(caps)
	pin := slices.Contains(caps, GroupCore)
	if archived && !slices.Contains(caps, GroupCore) {
		return false
	}
	for _, row := range v.Sessions {
		if (row.ProjectID != "") != h.Allows(RootWorktreeBranches) || (row.Agent != "") != granted || (row.State != "") != granted ||
			(row.ArchivedAt != "") != archived || row.PinnedAt != "" && !pin {
			return false
		}
	}
	return true
}

func (v ListWorkspacesResult) matchesProjects(granted bool) bool {
	for _, w := range v.Workspaces {
		if (w.ProjectID != "") != granted {
			return false
		}
	}
	return true
}

func (v ListWorkspacesResult) validate() error {
	var last string
	for _, w := range v.Workspaces {
		if err := checkFrameStrings(w.Workspace); err != nil {
			return err
		}
		if !workspaceKeyPattern.MatchString(w.WorkspaceKey) || w.WorkspaceKey <= last ||
			w.Workspace == "" || !validTimestamp(w.UpdatedAt) || !w.WorkspaceProject.valid() ||
			w.WorktreeID != "" && (!validRootPath(w.Workspace, w.WorktreeID) || w.WorkspaceKey == w.ProjectID) ||
			w.WorktreeID == "" && w.ProjectID != "" && (w.ProjectRoot != w.Workspace || w.ProjectID != w.WorkspaceKey) ||
			w.TreeCount < 0 || w.TreeCount == 0 && w.WorktreeState != "active" {
			return errIndexPage
		}
		last = w.WorkspaceKey
	}
	return checkIndexPage(len(v.Workspaces), v.Truncated, last, v.NextAfterKey)
}

func (v ListSessionsResult) validate() error {
	var last string
	for _, s := range v.Sessions {
		if err := checkFrameStrings(s.Title); err != nil {
			return err
		}
		if !s.WorkspaceProject.valid() || !s.validStatus() || !hexIDPattern.MatchString(s.TreeID) || s.TreeID <= last || !validTimestamp(s.UpdatedAt) || s.HeadSeq < 1 ||
			strings.TrimSpace(s.Title) == "" || utf8.RuneCountInString(s.Title) > 64 ||
			strings.IndexFunc(s.Title, unicode.IsControl) >= 0 || strings.ContainsAny(s.Title, "\u2028\u2029") {
			return errIndexPage
		}
		last = s.TreeID
	}
	return checkIndexPage(len(v.Sessions), v.Truncated, last, v.NextAfterID)
}

func checkIndexPage(count int, truncated bool, last, next string) error {
	if count > WorkspaceIndexLimit || truncated != (next != "") || truncated && next != last {
		return errIndexPage
	}
	return nil
}

// Matches checks the requested window after decoding. A page can reach
// the frame budget before the item limit.
func (v ListWorkspacesResult) Matches(p ListWorkspacesParams) bool {
	return len(v.Workspaces) <= cmp.Or(p.Limit, WorkspaceIndexLimit) &&
		(!v.Partial || len(v.Workspaces) != 0 || p.AfterKey != "") &&
		(len(v.Workspaces) == 0 || v.Workspaces[0].WorkspaceKey > p.AfterKey)
}

// Matches checks the page size and exclusive lower bound for this query.
func (v ListSessionsResult) Matches(p ListSessionsParams) bool {
	// A partial scan may have healthy roots only in other workspaces.
	return len(v.Sessions) <= cmp.Or(p.Limit, WorkspaceIndexLimit) &&
		(p.IncludeModel || !slices.ContainsFunc(v.Sessions, func(r SessionSummary) bool { return r.ModelRef != "" })) &&
		(len(v.Sessions) == 0 || v.Sessions[0].TreeID > p.AfterID)
}

func (c *serverConn) dispatchWorkspaceIndex(ctx context.Context, req Request) error {
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return errIndexParams
	}
	if req.Method == ListSessions && o["archived"] != nil && !slices.Contains(c.capabilities, GroupCore) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	params, err := decodeParams(req.Method, o, nil)
	if err != nil {
		return err
	}
	c.readCommand(req.RequestID, func() (any, error) {
		if p, ok := params.(ListWorkspacesParams); ok {
			p.Worktrees = c.server.mode == ModePersistent
			result, err := c.server.index.ListWorkspaces(ctx, p)
			if err == nil && (!result.Matches(p) || !result.matchesProjects(p.Worktrees)) {
				return nil, CommandError("invalid_result")
			}
			return result, workspaceIndexError(err)
		}
		p := params.(ListSessionsParams)
		p.Worktrees = c.server.mode == ModePersistent
		p.AgentStatus = allowsSessionAgentStatus(c.capabilities)
		p.OmitPin = !slices.Contains(c.capabilities, GroupCore)
		result, err := c.server.index.ListSessions(ctx, p)
		if err == nil && (!result.Matches(p) || !result.matchesStatus(c.ack, p.Archived)) {
			return nil, CommandError("invalid_result")
		}
		return result, workspaceIndexError(err)
	})
	return nil
}

// Never forward paths, titles or host diagnostics, even with turn_rules.
func workspaceIndexError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	if errors.As(err, &code) {
		switch code {
		case errInvalidWorkspace, "storage_error", "core_closing":
			return code
		}
	}
	return CommandError("command_failed")
}
