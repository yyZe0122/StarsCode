package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
)

type rootWorktreeHost interface {
	RootWorktreeBranches(context.Context, RootWorktreeBranchesParams) (RootWorktreeBranchesResult, error)
	RootWorktreeCreate(RootWorktreeCreateParams) (RootWorktreeCreateResult, error)
	RootWorktreeDiff(context.Context, RootWorktreeDiffParams) (RootWorktreeDiffResult, error)
	RootWorktreeClean(RootWorktreeCleanParams) (RootWorktreeCleanResult, error)
}

var (
	errRootWorktree = errors.New("localipc: invalid root worktree message")
	rootOID         = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")
)

func rootWorktreeMethod(method string) bool {
	switch method {
	case RootWorktreeBranches, RootWorktreeCreate, RootWorktreeDiff, RootWorktreeClean:
		return true
	}
	return false
}

func validLocalRef(ref string) bool {
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	return ok && ValidGitBranch(branch)
}
func validRootBranch(branch string) bool {
	return strings.HasPrefix(branch, "starscode/") && ValidGitBranch(branch)
}

func decodeRootWorktreeParams(method string, o object) (any, error) {
	switch method {
	case RootWorktreeBranches:
		var p RootWorktreeBranchesParams
		if o.decode(map[string]any{"project_root": (*unicodeText)(&p.ProjectRoot)}, nil) == nil && ValidGitWorkspace(p.ProjectRoot) {
			return p, nil
		}
	case RootWorktreeCreate:
		var p RootWorktreeCreateParams
		if o.decode(map[string]any{"project_root": (*unicodeText)(&p.ProjectRoot), "project_token": &p.ProjectToken,
			"worktree_id": &p.WorktreeID, "base_ref": (*unicodeText)(&p.BaseRef), "base_oid": &p.BaseOID},
			map[string]any{"name": (*unicodeText)(&p.Name)}) == nil &&
			ValidGitWorkspace(p.ProjectRoot) && workspaceKeyPattern.MatchString(p.ProjectToken) && hexIDPattern.MatchString(p.WorktreeID) &&
			validLocalRef(p.BaseRef) && rootOID.MatchString(p.BaseOID) && len(p.Name) <= 1024 && (o["name"] == nil || p.Name != "") {
			return p, nil
		}
	case RootWorktreeDiff:
		var p RootWorktreeDiffParams
		if o.decode(map[string]any{"worktree_id": &p.WorktreeID}, map[string]any{"offset": &p.Offset, "entry_id": &p.EntryID}) == nil &&
			hexIDPattern.MatchString(p.WorktreeID) && p.Offset >= 0 && p.Offset <= 1<<31-1 && (o["entry_id"] == nil || workspaceKeyPattern.MatchString(p.EntryID)) {
			return p, nil
		}
	case RootWorktreeClean:
		var p RootWorktreeCleanParams
		if o.decode(map[string]any{"worktree_id": &p.WorktreeID}, nil) == nil && hexIDPattern.MatchString(p.WorktreeID) {
			return p, nil
		}
	}
	return nil, errRootWorktree
}

func (b *RootWorktreeBranch) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"ref": (*unicodeText)(&b.Ref), "oid": &b.OID}, nil) != nil ||
		!validLocalRef(b.Ref) || !rootOID.MatchString(b.OID) {
		return errRootWorktree
	}
	return nil
}

func decodeRootWorktreeResult(value object, size int) (any, error) {
	if size > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	if len(value) != 1 {
		return nil, errRootWorktree
	}
	for method, raw := range value {
		if (method == RootWorktreeCreate || method == RootWorktreeClean) && size > maxReceiptBytes {
			return nil, ErrFrameSize
		}
		o, err := parseObject(raw)
		if err != nil || !pairedSurrogates(raw) {
			return nil, errRootWorktree
		}
		switch method {
		case RootWorktreeBranches:
			var p RootWorktreeListing
			if o.decode(map[string]any{"project_root": &p.ProjectRoot, "project_id": &p.ProjectID, "project_token": &p.ProjectToken,
				"default_ref": &p.DefaultRef, "head_ref": &p.HeadRef, "head_oid": &p.HeadOID, "branches": &p.Branches}, nil) != nil ||
				!ValidGitWorkspace(p.ProjectRoot) || !workspaceKeyPattern.MatchString(p.ProjectID) || !workspaceKeyPattern.MatchString(p.ProjectToken) ||
				p.HeadOID != "" && !rootOID.MatchString(p.HeadOID) {
				return nil, errRootWorktree
			}
			var last string
			found, head := false, p.HeadRef == ""
			for _, b := range p.Branches {
				if b.Ref <= last {
					return nil, errRootWorktree
				}
				last = b.Ref
				found = found || b.Ref == p.DefaultRef
				head = head || b.Ref == p.HeadRef && b.OID == p.HeadOID
			}
			if found && head {
				return RootWorktreeBranchesResult{p}, nil
			}
		case RootWorktreeCreate:
			var p RootWorktreeCreated
			if o.decode(map[string]any{"worktree_id": &p.WorktreeID, "workspace": &p.Workspace, "branch": &p.Branch}, nil) == nil &&
				hexIDPattern.MatchString(p.WorktreeID) && validRootBranch(p.Branch) && validRootPath(p.Workspace, p.WorktreeID) {
				return RootWorktreeCreateResult{p}, nil
			}
		case RootWorktreeDiff:
			var p RootWorktreeDiffPage
			if o.decode(map[string]any{"worktree_id": &p.WorktreeID, "base_oid": &p.BaseOID, "offset": &p.Offset,
				"next_offset": &p.NextOffset, "entries": &p.Entries}, map[string]any{"preview": &p.Preview}) != nil ||
				!hexIDPattern.MatchString(p.WorktreeID) || !rootOID.MatchString(p.BaseOID) || p.Offset < 0 || p.Offset > 1<<31-1 ||
				p.NextOffset != 0 && (len(p.Entries) == 0 || p.NextOffset != p.Offset+len(p.Entries) || p.NextOffset > 1<<31-1) {
				return nil, errRootWorktree
			}
			check := WorkspaceDiffPage{Staged: p.Entries, Unstaged: []DiffEntry{}, Untracked: []string{}, Preview: p.Preview}
			return RootWorktreeDiffResult{p}, check.validate()
		case RootWorktreeClean:
			var p RootWorktreeCleaned
			if o.decode(map[string]any{"worktree_id": &p.WorktreeID, "worktree_state": &p.WorktreeState}, nil) == nil &&
				hexIDPattern.MatchString(p.WorktreeID) && p.WorktreeState == "cleaned" {
				return RootWorktreeCleanResult{p}, nil
			}
		}
	}
	return nil, errRootWorktree
}

func validRootPath(path, id string) bool {
	return ValidGitWorkspace(path) && filepath.Base(path) == "root-"+id
}

func (p RootWorktreeBranchesParams) matches(value any) bool {
	v, ok := value.(RootWorktreeBranchesResult)
	rel, err := filepath.Rel(p.ProjectRoot, v.Listing.ProjectRoot)
	return ok && err == nil && rel == "."
}
func (p RootWorktreeCreateParams) matches(value any) bool {
	v, ok := value.(RootWorktreeCreateResult)
	return ok && v.Created.WorktreeID == p.WorktreeID
}
func (p RootWorktreeCleanParams) matches(value any) bool {
	v, ok := value.(RootWorktreeCleanResult)
	return ok && v.Cleaned.WorktreeID == p.WorktreeID
}
func (p RootWorktreeDiffParams) matches(value any) bool {
	v, ok := value.(RootWorktreeDiffResult)
	return ok && v.Diff.WorktreeID == p.WorktreeID && v.Diff.Offset == p.Offset &&
		(v.Diff.Preview == nil && p.EntryID == "" || v.Diff.Preview != nil && v.Diff.Preview.EntryID == p.EntryID)
}

func (c *serverConn) dispatchRootWorktree(ctx context.Context, req Request) error {
	if req.Params == ErrFrameSize {
		return ErrFrameSize
	}
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return errRootWorktree
	}
	req.Params, err = decodeRootWorktreeParams(req.Method, o)
	if err != nil {
		return err
	}
	h := c.server.host.(rootWorktreeHost)
	switch p := req.Params.(type) {
	case RootWorktreeBranchesParams:
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := h.RootWorktreeBranches(ctx, p)
			return v, rootWorktreeError(err, p.matches(v))
		})
	case RootWorktreeDiffParams:
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := h.RootWorktreeDiff(ctx, p)
			return v, rootWorktreeError(err, p.matches(v))
		})
	default:
		c.writeCommand(req)
	}
	return nil
}

func rootWorktreeError(err error, matches bool) error {
	if err == nil {
		if !matches {
			return CommandError("invalid_result")
		}
		return nil
	}
	var code CommandError
	errors.As(err, &code)
	switch code {
	case "worktree_cleaned", "worktree_busy", "worktree_dirty", "worktree_changed", "worktree_base_changed", "worktree_no_branches",
		"request_id_conflict", "idempotency_full", "storage_error":
		return code
	}
	return CommandError(SafeWorkspaceDiffError(Error{Code: string(code)}).Code)
}
