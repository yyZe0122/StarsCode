package core

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const indexTimeLayout = "2006-01-02T15:04:05.000000000Z"

// ListWorkspaces groups all verified roots before applying the exclusive cursor.
func (c *Core) ListWorkspaces(ctx context.Context, p localipc.ListWorkspacesParams) (localipc.ListWorkspacesResult, error) {
	if p.Limit < 0 || p.Limit > localipc.WorkspaceIndexLimit {
		return localipc.ListWorkspacesResult{}, localipc.CommandError("protocol_error")
	}
	groups, partial, err := c.indexWorkspaces(ctx)
	if err != nil {
		return localipc.ListWorkspacesResult{}, err
	}
	if p.Worktrees && !c.ephemeral {
		// Also expose a created checkout before its first successful start.
		records, err := c.RootWorktrees().ListAll()
		if err != nil {
			return localipc.ListWorkspacesResult{}, commandError(errStorage, err)
		}
		for _, m := range records {
			key := workspaceKey(m.DirectoryID)
			if _, found := groups[key]; !found && m.Status == session.RootWorktreeActive {
				groups[key] = indexedWorkspace{path: m.Directory, project: worktreeProject(m), updatedAt: m.CreatedAt}
			}
		}
	}
	page, err := packWorkspacePage(groups, partial, p)
	if err := c.indexPageError(ctx, err); err != nil {
		return localipc.ListWorkspacesResult{}, err
	}
	return page, nil
}

func packWorkspacePage(groups map[string]indexedWorkspace, partial bool, p localipc.ListWorkspacesParams) (localipc.ListWorkspacesResult, error) {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		if key > p.AfterKey && (p.Worktrees || groups[key].project.WorktreeState != session.RootWorktreeCleaned) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	n := min(len(keys), cmp.Or(p.Limit, localipc.WorkspaceIndexLimit))
	page := localipc.ListWorkspacesResult{Workspaces: make([]localipc.WorkspaceSummary, n), Partial: partial}
	for i, key := range keys[:n] {
		w := groups[key]
		var project localipc.WorkspaceProject
		if p.Worktrees {
			project = w.project
			if project.ProjectID == "" {
				project = mainProject(w.path, key)
			}
		}
		page.Workspaces[i] = localipc.WorkspaceSummary{
			WorkspaceProject: project,
			WorkspaceKey:     key, Workspace: w.path, TreeCount: w.treeCount, UpdatedAt: w.updatedAt.Format(indexTimeLayout),
		}
	}
	// Escaped paths can fill the frame before the item limit. EncodeFrame
	// counts the length header and the actual cursor at each page boundary.
	for {
		n = len(page.Workspaces)
		if n < len(keys) {
			page.Truncated, page.NextAfterKey = true, keys[n-1]
		}
		_, err := localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: page})
		if !errors.Is(err, localipc.ErrFrameSize) || n <= 1 {
			return page, err
		}
		page.Workspaces = page.Workspaces[:n-1]
	}
}

// ListSessions reads rename records and private inputs only for the selected page.
func (c *Core) ListSessions(ctx context.Context, p localipc.ListSessionsParams) (localipc.ListSessionsResult, error) {
	if p.Limit < 0 || p.Limit > localipc.WorkspaceIndexLimit {
		return localipc.ListSessionsResult{}, localipc.CommandError("protocol_error")
	}
	if !c.beginActivity() {
		return localipc.ListSessionsResult{}, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	limit := cmp.Or(p.Limit, localipc.WorkspaceIndexLimit)
	trees, partial, err := c.sessionPage(ctx, p, limit+1)
	if err != nil {
		return localipc.ListSessionsResult{}, err
	}
	page := localipc.ListSessionsResult{Sessions: make([]localipc.SessionSummary, 0, min(len(trees), limit)), Partial: partial}
	var project localipc.WorkspaceProject
	if p.Worktrees && len(trees) > 0 {
		w := trees[0].readScope
		if w.worktree.ID != "" {
			project = worktreeProject(w.worktree)
		} else {
			project = mainProject(w.path, workspaceKey(w.id))
		}
	}
	for _, tree := range trees {
		if tree.TreeID <= p.AfterID {
			continue
		}
		if len(page.Sessions) == limit {
			page.Truncated, page.NextAfterID = true, page.Sessions[limit-1].TreeID
			break
		}
		row := localipc.SessionSummary{WorkspaceProject: project,
			TreeID: tree.TreeID, TreeKind: tree.index.kind(), UpdatedAt: tree.UpdatedAt.Format(indexTimeLayout), HeadSeq: tree.headSeq,
		}
		if p.Archived {
			row.ArchivedAt = row.UpdatedAt
		}
		// A stopped tree may have an unconfirmed head in SQLite.
		if problem := c.treeProblem(ctx, tree.TreeID); problem != nil {
			return localipc.ListSessionsResult{}, problem
		}
		row.Title, err = c.sessionLabel(ctx, tree, tree.title)
		if !p.OmitPin {
			row.PinnedAt = tree.pinned
		}
		if p.AgentStatus {
			c.sessionStatus(tree, &row)
		}
		if err := c.indexPageError(ctx, err); err != nil {
			return localipc.ListSessionsResult{}, err
		}
		page.Sessions = append(page.Sessions, row)
	}
	if p.IncludeModel {
		heads := make(map[string]int64, len(page.Sessions))
		for _, row := range page.Sessions {
			heads[row.TreeID] = row.HeadSeq
		}
		models, err := c.sessionModels(ctx, heads)
		if err != nil {
			return localipc.ListSessionsResult{}, err
		}
		for i, row := range page.Sessions {
			page.Sessions[i].ModelRef = models[row.TreeID]
		}
	}
	// Escaped project paths and branch names also count toward this frame.
	for {
		_, err = localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: page})
		n := len(page.Sessions)
		if !errors.Is(err, localipc.ErrFrameSize) || n <= 1 {
			break
		}
		page.Sessions = page.Sessions[:n-1]
		page.Truncated, page.NextAfterID = true, page.Sessions[n-2].TreeID
	}
	if err := c.indexPageError(ctx, err); err != nil {
		return localipc.ListSessionsResult{}, err
	}
	return page, nil
}

func (c *Core) indexPageError(ctx context.Context, err error) error {
	if c.life.Err() != nil {
		return errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return commandError(errStorage, err)
	}
	return nil
}

func (c *Core) sessionStatus(tree indexedSession, row *localipc.SessionSummary) {
	x := tree.index
	row.Agent, row.State = x.Agent, x.State
	if row.State == running {
		t := c.tree(tree.TreeID)
		lease := t.lease.Load()
		c.releaseTree(t)
		switch {
		case x.Instance != c.instance && lease == nil:
			row.State = "unresolved"
		case x.Instance != c.instance || lease == nil || lease.id != x.Run:
			// The live tree may already have advanced beyond this prefix.
			row.State = "unknown"
		case x.Waiting:
			row.State = waiting
		}
	}
}

func (c *Core) sessionLabel(ctx context.Context, tree indexedSession, renamed string) (string, error) {
	return c.sessionLabelWith(ctx, tree, renamed, c.shouldWithholdInput)
}

func (c *Core) sessionLabelWith(ctx context.Context, tree indexedSession, renamed string, withhold func(string) bool) (string, error) {
	fallback := "会话 " + tree.TreeID[:8]
	if renamed != "" {
		if withhold(renamed) {
			return fallback, nil
		}
		return renamed, nil
	}
	if tree.input == nil || tree.input.Ref == nil {
		return fallback, nil
	}
	text, err := c.log.ReadTreeInput(ctx, *tree.input.Ref)
	if err != nil {
		return "", err
	}
	if withhold(text) {
		return fallback, nil
	}
	// Folding whitespace can itself form a recognizable credential header.
	name := shortSessionText(text)
	if name == "" || withhold(name) {
		return fallback, nil
	}
	return name, nil
}

func shortSessionText(text string) string {
	title := make([]rune, 0, 64)
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			space = len(title) != 0
			continue
		}
		if space {
			title = append(title, ' ')
			space = false
			if len(title) == 64 {
				break
			}
		}
		title = append(title, r)
		if len(title) == 64 {
			break
		}
	}
	return string(title)
}
