package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	WorkspaceDiff    = "workspace_diff"
	MaxDiffEntries   = 256
	MaxDiffPathBytes = 64 << 10
	MaxDiffTextBytes = 64 << 10
)

type workspaceDiffHost interface {
	WorkspaceDiff(context.Context, WorkspaceDiffParams) (WorkspaceDiffResult, error)
}

type WorkspaceDiffParams struct {
	Workspace string `json:"workspace"`
	EntryID   string `json:"entry_id,omitempty"`
}

type WorkspaceDiffResult struct {
	WorkspaceDiff WorkspaceDiffPage `json:"workspace_diff"`
}

type WorkspaceDiffPage struct {
	Staged    []DiffEntry  `json:"staged"`
	Unstaged  []DiffEntry  `json:"unstaged"`
	Untracked []string     `json:"untracked"`
	Truncated bool         `json:"truncated"`
	Preview   *DiffPreview `json:"preview,omitempty"`
}

type DiffEntry struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	EntryID string `json:"entry_id,omitempty"`
}

type DiffPreview struct {
	EntryID string `json:"entry_id"`
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
}

var (
	errDiffParams = errors.New("localipc: invalid workspace diff parameters")
	errDiffResult = errors.New("localipc: invalid workspace diff result")
)

func decodeWorkspaceDiffParams(o object) (WorkspaceDiffParams, error) {
	var p WorkspaceDiffParams
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace)}, map[string]any{"entry_id": &p.EntryID}) != nil ||
		p.Workspace == "" || o["entry_id"] != nil && !workspaceKeyPattern.MatchString(p.EntryID) {
		return WorkspaceDiffParams{}, errDiffParams
	}
	return p, nil
}

func (e *DiffEntry) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"path": &e.Path, "status": &e.Status}, map[string]any{"entry_id": &e.EntryID}) != nil ||
		o["entry_id"] != nil && e.EntryID == "" {
		return errDiffResult
	}
	return nil
}

func (p *DiffPreview) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"entry_id": &p.EntryID, "kind": &p.Kind}, map[string]any{"text": &p.Text}) != nil ||
		(o["text"] != nil) != (p.Kind == "text") {
		return errDiffResult
	}
	return nil
}

func (v *WorkspaceDiffPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) || o.decode(map[string]any{
		"staged": &v.Staged, "unstaged": &v.Unstaged, "untracked": &v.Untracked, "truncated": &v.Truncated,
	}, map[string]any{"preview": &v.Preview}) != nil {
		return errDiffResult
	}
	return v.validate()
}

// ValidDiffPath accepts only a repository-relative Git spelling. Never clean
// the name sent to Git: a pathspec must match the original bytes exactly.
func ValidDiffPath(name string) bool {
	if !utf8.ValidString(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\x00") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, "git~1") ||
			filepath.Separator == '\\' && strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	return true
}

func (v WorkspaceDiffPage) validate() error {
	if v.Staged == nil || v.Unstaged == nil || v.Untracked == nil ||
		len(v.Staged)+len(v.Unstaged)+len(v.Untracked) > MaxDiffEntries {
		return errDiffResult
	}
	ids := make(map[string]bool)
	paths := make(map[string]bool)
	total := 0
	for group, entries := range [][]DiffEntry{v.Staged, v.Unstaged} {
		clear(paths)
		for _, e := range entries {
			total += len(e.Path)
			if total > MaxDiffPathBytes || !ValidDiffPath(e.Path) || paths[e.Path] {
				return errDiffResult
			}
			paths[e.Path] = true
			switch e.Status {
			case "U":
				if group == 0 || e.EntryID != "" {
					return errDiffResult
				}
			case "T":
				if e.EntryID != "" {
					return errDiffResult
				}
			case "A", "M", "D":
				if e.EntryID != "" {
					if !workspaceKeyPattern.MatchString(e.EntryID) || ids[e.EntryID] {
						return errDiffResult
					}
					ids[e.EntryID] = true
				}
			default:
				return errDiffResult
			}
		}
	}
	clear(paths)
	for _, name := range v.Untracked {
		total += len(name)
		if total > MaxDiffPathBytes || !ValidDiffPath(name) || paths[name] {
			return errDiffResult
		}
		paths[name] = true
	}
	if p := v.Preview; p != nil {
		if !ids[p.EntryID] {
			return errDiffResult
		}
		switch p.Kind {
		case "text":
			if p.Text == "" || len(p.Text) > MaxDiffTextBytes || !utf8.ValidString(p.Text) || strings.ContainsRune(p.Text, 0) {
				return errDiffResult
			}
		case "binary", "too_large", "metadata":
			if p.Text != "" {
				return errDiffResult
			}
		default:
			return errDiffResult
		}
	}
	return nil
}

// Retain just the requested digest while the query is outstanding.
type workspaceDiffReply string

func (p WorkspaceDiffParams) diffReply() workspaceDiffReply { return workspaceDiffReply(p.EntryID) }

func (id workspaceDiffReply) matches(value any) bool {
	v, ok := value.(WorkspaceDiffResult)
	preview := v.WorkspaceDiff.Preview
	return ok && (id == "" && preview == nil || id != "" && preview != nil && preview.EntryID == string(id))
}

func (c *serverConn) dispatchWorkspaceGit(ctx context.Context, req Request) error {
	if req.Params == ErrFrameSize {
		return ErrFrameSize
	}
	raw := req.Params.(json.RawMessage)
	o, err := parseObject(raw)
	if err != nil {
		return errDiffParams
	}
	params, err := decodeParams(req.Method, o, raw)
	if err != nil {
		return err
	}
	c.readCommand(req.RequestID, func() (any, error) {
		var value any
		var err error
		switch p := params.(type) {
		case WorkspaceGitSummaryParams:
			value, err = c.server.host.(workspaceGitSummaryHost).WorkspaceGitSummary(ctx, p)
		case WorkspaceDiffParams:
			value, err = c.server.host.(workspaceDiffHost).WorkspaceDiff(ctx, p)
			if err == nil && !p.diffReply().matches(value) {
				return nil, CommandError("invalid_result")
			}
		}
		if err != nil {
			var code CommandError
			errors.As(err, &code)
			return nil, CommandError(SafeWorkspaceDiffError(Error{Code: string(code)}).Code)
		}
		return value, nil
	})
	return nil
}

// SafeWorkspaceDiffError strips host, Git and transport diagnostics.
func SafeWorkspaceDiffError(problem Error) Error {
	switch problem.Code {
	case "protocol_error", "unsupported_command", "instance_changed", "invalid_workspace", "core_closing",
		"not_git_root", "unsafe_repository", "diff_stale", "git_unavailable", "deadline_exceeded", "git_failed",
		"invalid_result", "receipt_too_large":
	default:
		problem.Code = "command_failed"
	}
	return Error{RequestID: problem.RequestID, Code: problem.Code}
}
