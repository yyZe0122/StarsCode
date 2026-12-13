package core

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ListWorkspaces groups all verified roots before applying the exclusive cursor.
func (c *Core) ListWorkspaces(ctx context.Context, p localipc.ListWorkspacesParams) (localipc.ListWorkspacesResult, error) {
	if p.Limit < 0 || p.Limit > localipc.WorkspaceIndexLimit {
		return localipc.ListWorkspacesResult{}, localipc.CommandError("protocol_error")
	}
	groups, partial, err := c.indexWorkspaces(ctx)
	if err != nil {
		return localipc.ListWorkspacesResult{}, err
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
		if key > p.AfterKey {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	n := min(len(keys), cmp.Or(p.Limit, localipc.WorkspaceIndexLimit))
	page := localipc.ListWorkspacesResult{Workspaces: make([]localipc.WorkspaceSummary, n), Partial: partial}
	for i, key := range keys[:n] {
		w := groups[key]
		page.Workspaces[i] = localipc.WorkspaceSummary{
			WorkspaceKey: key, Workspace: w.path, TreeCount: w.treeCount, UpdatedAt: w.updatedAt.Format(time.RFC3339Nano),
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
	trees, partial, err := c.indexSessions(ctx, p.Workspace)
	if err != nil {
		return localipc.ListSessionsResult{}, err
	}
	// The scan has released its activity. Keep title reads interruptible
	// during shutdown as well as on cancellation of this connection.
	if !c.beginActivity() {
		return localipc.ListSessionsResult{}, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	slices.SortFunc(trees, func(a, b indexedSession) int { return cmp.Compare(a.TreeID, b.TreeID) })
	limit := cmp.Or(p.Limit, localipc.WorkspaceIndexLimit)
	page := localipc.ListSessionsResult{Sessions: make([]localipc.SessionSummary, 0, min(len(trees), limit)), Partial: partial}
	for _, tree := range trees {
		if tree.TreeID <= p.AfterID {
			continue
		}
		if len(page.Sessions) == limit {
			page.Truncated, page.NextAfterID = true, page.Sessions[limit-1].TreeID
			break
		}
		title, err := c.sessionTitle(ctx, tree)
		if err := c.indexPageError(ctx, err); err != nil {
			return localipc.ListSessionsResult{}, err
		}
		page.Sessions = append(page.Sessions, localipc.SessionSummary{
			TreeID: tree.TreeID, Title: title, UpdatedAt: tree.UpdatedAt.Format(time.RFC3339Nano), HeadSeq: tree.headSeq,
		})
	}
	// Even 50 maximally escaped 64-rune titles fit in one frame.
	_, err = localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: page})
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

func (c *Core) sessionTitle(ctx context.Context, tree indexedSession) (string, error) {
	fallback := "会话 " + tree.TreeID[:8]
	renamed, err := c.renamedTitle(ctx, tree)
	if err != nil {
		return "", err
	}
	if renamed != "" {
		if c.shouldWithholdInput(renamed) {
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
	if c.shouldWithholdInput(text) {
		return fallback, nil
	}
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
	// Folding whitespace can itself form a recognizable credential header.
	name := string(title)
	if name == "" || c.shouldWithholdInput(name) {
		return fallback, nil
	}
	return name, nil
}
