package core

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// ListWorkflowSessions filters on instance status before counting a row. The
// lookahead row never needs its first event, private input or frozen template.
func (c *Core) ListWorkflowSessions(ctx context.Context, p localipc.ListWorkflowSessionsParams) (localipc.WorkflowSessionsPage, error) {
	var page localipc.WorkflowSessionsPage
	if !p.Valid() {
		return page, localipc.CommandError("protocol_error")
	}
	if !c.beginActivity() {
		return page, errClosing
	}
	defer c.endActivity()
	ctx, cancel := c.templateListContext(ctx)
	defer cancel()

	limit := cmp.Or(p.Limit, localipc.WorkspaceIndexLimit)
	page.WorkflowSessions = make([]localipc.WorkflowSessionSummary, 0, limit)
	labels := workflowSessionLabels{names: make(map[workflowNameKey]workflowName), withhold: c.shouldWithholdInput}
	if !c.ephemeral {
		// Include saved bindings even before the first engine is started.
		labels.withhold = c.templateChecks().Withhold
	}
	db, after := c.log.Database(), p.AfterID
	const batch = 128
	for {
		rows, err := db.ListAllTrees(ctx, after, batch)
		if err := c.indexPageError(ctx, err); err != nil {
			return localipc.WorkflowSessionsPage{}, err
		}
		trees, windows, partial, err := c.workflowSessionBatch(ctx, rows, p.View == "archived")
		if err != nil {
			return localipc.WorkflowSessionsPage{}, err
		}
		page.Partial = page.Partial || partial
		var lookahead string
		for _, tree := range trees {
			if err := c.indexPageError(ctx, nil); err != nil {
				return localipc.WorkflowSessionsPage{}, err
			}
			row := localipc.WorkflowSessionSummary{
				TreeID: tree.TreeID, HeadSeq: tree.headSeq, UpdatedAt: tree.UpdatedAt.Format(indexTimeLayout), PinnedAt: tree.pinned,
			}
			if tree.LastType == rootArchived {
				row.ArchivedAt = row.UpdatedAt
			}
			row.Status = c.workflowSessionStatus(tree, windows[tree.TreeID])
			if row.View() == "" {
				page.Partial = true
				continue
			}
			if row.View() != p.View {
				continue
			}
			if len(page.WorkflowSessions) == limit {
				lookahead = tree.TreeID
				break
			}
			partial, err := c.describeWorkflowSession(ctx, tree, &row, labels)
			if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, session.ErrTreeCorrupt) {
				return localipc.WorkflowSessionsPage{}, c.indexPageError(ctx, err)
			}
			if err != nil || !row.Valid() {
				page.Partial = true
				continue
			}
			page.Partial = page.Partial || partial
			page.WorkflowSessions = append(page.WorkflowSessions, row)
			after = tree.TreeID
		}
		if lookahead == "" && len(rows) == batch {
			after = rows[len(rows)-1].TreeID
			continue
		}
		ids := make([]string, 0, limit+1)
		for _, row := range page.WorkflowSessions {
			ids = append(ids, row.TreeID)
		}
		if lookahead != "" {
			ids = append(ids, lookahead)
		}
		visible, err := db.VisibleTrees(ctx, ids)
		if err := c.indexPageError(ctx, err); err != nil {
			return localipc.WorkflowSessionsPage{}, err
		}
		if len(visible) != len(ids) {
			page.Partial = true
			page.WorkflowSessions = slices.DeleteFunc(page.WorkflowSessions, func(r localipc.WorkflowSessionSummary) bool {
				return !visible[r.TreeID]
			})
			if lookahead != "" {
				// Resume after the last inspected row, including a removed one.
				if !visible[lookahead] {
					after = lookahead
				}
				continue
			}
		}
		if page.Partial && len(page.WorkflowSessions) == 0 {
			return localipc.WorkflowSessionsPage{}, errStorage
		}
		if p.IncludeModel {
			heads := make(map[string]int64, len(page.WorkflowSessions))
			for _, row := range page.WorkflowSessions {
				heads[row.TreeID] = row.HeadSeq
			}
			models, err := c.sessionModels(ctx, heads)
			if err != nil {
				return localipc.WorkflowSessionsPage{}, err
			}
			for i, row := range page.WorkflowSessions {
				page.WorkflowSessions[i].ModelRef = models[row.TreeID]
			}
		}
		return c.packWorkflowSessions(ctx, page, lookahead != "")
	}
}

func (c *Core) workflowSessionBatch(ctx context.Context, rows []session.TreeRow, archived bool) ([]indexedSession, map[string]session.WorkflowRunWindow, bool, error) {
	var trees []indexedSession
	var heads []session.WorkflowRunHead
	partial := false
	for _, row := range rows {
		if (row.ArchivedAt != "") != archived {
			continue
		}
		if err := c.indexPageError(ctx, nil); err != nil {
			return nil, nil, false, err
		}
		tree, err := c.indexedTree(row)
		if err != nil {
			partial = partial || !errors.Is(err, os.ErrNotExist)
			continue
		}
		w := tree.readScope
		if !tree.index.Workflow || w.worktree.ID == "" && (c.rootIDForWorkspace(row.Workspace) != "" || c.rootIDForWorkspace(w.path) != "") {
			continue
		}
		if archived && row.ArchivedAt != row.UpdatedAt || c.treeProblem(ctx, tree.TreeID) != nil {
			partial = true
			continue
		}
		trees = append(trees, tree)
		heads = append(heads, session.WorkflowRunHead{TreeID: tree.TreeID, RunID: tree.index.Run, HeadSeq: tree.headSeq})
	}
	windows, err := c.log.Database().WorkflowRunWindows(ctx, heads)
	return trees, windows, partial, c.indexPageError(ctx, err)
}

// A failed append may have left a physically readable but unconfirmed head.
// Consult the writer without loading a cold tree into the replay cache.
func (c *Core) treeProblem(ctx context.Context, id string) error {
	t := c.tree(id)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(ctx) {
		return context.Cause(ctx)
	}
	defer t.mu.Unlock()
	return t.problem
}

func (c *Core) packWorkflowSessions(ctx context.Context, page localipc.WorkflowSessionsPage, more bool) (localipc.WorkflowSessionsPage, error) {
	for {
		n := len(page.WorkflowSessions)
		if more {
			page.NextAfterID = page.WorkflowSessions[n-1].TreeID
		}
		_, err := localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: page})
		if !errors.Is(err, localipc.ErrFrameSize) {
			if err := c.indexPageError(ctx, err); err != nil {
				return localipc.WorkflowSessionsPage{}, err
			}
			return page, nil
		}
		if n <= 1 {
			return localipc.WorkflowSessionsPage{}, localipc.CommandError(localipc.CodeReceiptTooLarge)
		}
		more = true
		page.WorkflowSessions = page.WorkflowSessions[:n-1]
	}
}

type workflowNameKey struct {
	ref    workflow.Ref
	digest string
}

type workflowName struct {
	text    string
	partial bool
}

type workflowSessionLabels struct {
	names    map[workflowNameKey]workflowName
	withhold func(string) bool
}

func (c *Core) describeWorkflowSession(ctx context.Context, tree indexedSession, row *localipc.WorkflowSessionSummary, labels workflowSessionLabels) (bool, error) {
	first, err := c.log.FirstEvent(ctx, tree.TreeID)
	if err != nil {
		return false, err
	}
	if first.Seq != 1 || first.Type != runStarted {
		return false, session.ErrTreeCorrupt
	}
	start, err := decodeFirstRoot(first, c.history)
	x, w := tree.index, tree.readScope
	if err != nil || start.WorkflowVersion != workflowVersion || start.RunID != x.FirstRun ||
		x.Run == x.FirstRun && start.InstanceID != x.Instance ||
		start.Selection.Driver != x.FirstDriver || start.Selection.BackendRef != x.FirstRef ||
		!w.matches(start.Workspace, start.WorkspaceID) || start.checkRootInput(tree.TreeID, 1) != nil ||
		(start.Input.Ref == nil) != (x.Input == nil) || x.Input != nil && *start.Input.Ref != *x.Input {
		return false, session.ErrTreeCorrupt
	}
	row.Workspace, row.WorkspaceKey = w.path, w.indexKey()
	if !c.ephemeral {
		if w.worktree.ID != "" {
			row.WorkspaceProject = worktreeProject(w.worktree)
		} else {
			row.WorkspaceProject = mainProject(w.path, row.WorkspaceKey)
		}
	}
	row.Title, err = c.sessionLabelWith(ctx, tree, tree.title, labels.withhold)
	partial := err != nil || !localipc.ValidSessionTitle(row.Title)
	if partial || tree.title != "" && labels.withhold(shortSessionText(row.Title)) {
		row.Title = "会话 " + tree.TreeID[:8]
	}
	if err := c.indexPageError(ctx, nil); err != nil {
		return false, err
	}
	key := workflowNameKey{start.WorkflowRef, start.WorkflowDigest}
	name, found := labels.names[key]
	if !found {
		frozen, _, err := c.workflowSnapshots.Read(key.ref, key.digest)
		name.partial = err != nil
		if err == nil {
			name.text = labels.safeWorkflowName(frozen.DisplayName)
		}
		labels.names[key] = name
	}
	id := labels.safeWorkflowName(key.ref.WorkflowID)
	if id != "" {
		row.WorkflowRef = &key.ref
	}
	row.WorkflowName = cmp.Or(name.text, id, "工作流")
	return partial || name.partial, nil
}

func (labels workflowSessionLabels) safeWorkflowName(text string) string {
	if templatestore.PrivateName(text, labels.withhold) {
		return ""
	}
	name := shortSessionText(text)
	if templatestore.PrivateName(name, labels.withhold) {
		return ""
	}
	return name
}
