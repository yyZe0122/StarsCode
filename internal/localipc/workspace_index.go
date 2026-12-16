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
)

const (
	WorkspaceIndex     = "workspace_index"
	SessionAgentStatus = "session_agent_status"
	ListWorkspaces     = "list_workspaces"
	ListSessions       = "list_sessions"

	WorkspaceIndexLimit = 50
)

type workspaceIndexHost interface {
	ListWorkspaces(context.Context, ListWorkspacesParams) (ListWorkspacesResult, error)
	ListSessions(context.Context, ListSessionsParams) (ListSessionsResult, error)
}

// Zero-valued optional fields are omitted on send. The host receives the
// effective limit, including when the caller used the default.
type ListWorkspacesParams struct {
	AfterKey string `json:"after_key,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type ListSessionsParams struct {
	Workspace string `json:"workspace"`
	AfterID   string `json:"after_id,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	// Granted by the connection, never supplied in query parameters.
	AgentStatus bool `json:"-"`
}

type ListWorkspacesResult struct {
	Workspaces   []WorkspaceSummary `json:"workspaces"`
	Truncated    bool               `json:"truncated"`
	Partial      bool               `json:"partial"`
	NextAfterKey string             `json:"next_after_key,omitempty"`
}

type WorkspaceSummary struct {
	WorkspaceKey string `json:"workspace_key"`
	Workspace    string `json:"workspace"`
	UpdatedAt    string `json:"updated_at"`
	TreeCount    int    `json:"tree_count"`
}

type ListSessionsResult struct {
	Sessions    []SessionSummary `json:"sessions"`
	Truncated   bool             `json:"truncated"`
	Partial     bool             `json:"partial"`
	NextAfterID string           `json:"next_after_id,omitempty"`
}

type SessionSummary struct {
	TreeID    string `json:"tree_id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
	HeadSeq   int64  `json:"head_seq,string"`
	Agent     string `json:"agent,omitempty"`
	State     string `json:"state,omitempty"`
}

func allowsSessionAgentStatus(caps []string) bool {
	return slices.Contains(caps, SessionAgentStatus) && slices.Contains(caps, WorkspaceIndex) && slices.Contains(caps, RootView)
}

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
		"after_id": &p.AfterID, "limit": &p.Limit,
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

func (w *WorkspaceSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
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
	if err := o.decode(map[string]any{
		"tree_id": &s.TreeID, "title": (*unicodeText)(&s.Title),
		"updated_at": &s.UpdatedAt, "head_seq": (*wireSequence)(&s.HeadSeq),
	}, map[string]any{"agent": &s.Agent, "state": &s.State}); err != nil {
		return err
	}
	if (o["agent"] != nil) != (s.Agent != "") || (o["state"] != nil) != (s.State != "") || !s.validStatus() {
		return errIndexPage
	}
	return nil
}

func (s SessionSummary) validStatus() bool {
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

func (v ListSessionsResult) matchesStatus(granted bool) bool {
	for _, row := range v.Sessions {
		if (row.Agent != "") != granted || (row.State != "") != granted {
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
			w.Workspace == "" || !validTimestamp(w.UpdatedAt) || w.TreeCount < 1 {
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
		if !s.validStatus() || !hexIDPattern.MatchString(s.TreeID) || s.TreeID <= last || !validTimestamp(s.UpdatedAt) || s.HeadSeq < 1 ||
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
		(len(v.Sessions) == 0 || v.Sessions[0].TreeID > p.AfterID)
}

func (c *serverConn) dispatchWorkspaceIndex(ctx context.Context, req Request) error {
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return errIndexParams
	}
	params, err := decodeParams(req.Method, o, nil)
	if err != nil {
		return err
	}
	c.readCommand(req.RequestID, func() (any, error) {
		if p, ok := params.(ListWorkspacesParams); ok {
			result, err := c.server.index.ListWorkspaces(ctx, p)
			if err == nil && !result.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, workspaceIndexError(err)
		}
		p := params.(ListSessionsParams)
		p.AgentStatus = allowsSessionAgentStatus(c.capabilities)
		result, err := c.server.index.ListSessions(ctx, p)
		if err == nil && (!result.Matches(p) || !result.matchesStatus(p.AgentStatus)) {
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
