package core

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// LatestRootID queries committed v2 roots without opening a backend or
// bringing a tree into Core's live state.
func (c *Core) LatestRootID(ctx context.Context, params localipc.LatestRootParams) (localipc.LatestRootResult, error) {
	rows, partial, err := c.recentRoots(ctx, params.Workspace, false, 1)
	result := localipc.LatestRootResult{Partial: partial}
	if len(rows) != 0 {
		result.RootID = rows[0].RootID
	}
	return result, err
}

func (c *Core) recentRoots(ctx context.Context, workspace string, pinned bool, limit int) ([]localipc.RootSummary, bool, error) {
	if !c.beginActivity() {
		return nil, false, errClosing
	}
	defer c.endActivity()
	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return nil, false, commandError(errInvalidWorkspace, err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()
	var after *session.TreeRow
	rows := make([]localipc.RootSummary, 0, limit)
	partial := false
	for len(rows) < limit {
		n := max(51, limit-len(rows))
		page, err := c.log.RecentTrees(ctx, workspaceKey(id), pinned, after, n)
		if err := c.indexPageError(ctx, err); err != nil {
			return nil, false, err
		}
		for i, row := range page {
			after = &page[i]
			index, err := c.readIndex(row)
			if err != nil || row.WorkspaceID != id {
				partial = true
				continue
			}
			if len(rows) < limit && workspaceMatches(row.Workspace, info, id) {
				rows = append(rows, localipc.RootSummary{RootID: row.TreeID, TreeKind: index.kind(), UpdatedAt: row.UpdatedAt})
			}
		}
		if len(page) < n {
			break
		}
	}
	if partial && len(rows) == 0 {
		return nil, false, errStorage
	}
	return rows, partial, nil
}

// Workspace scans inspect only the first start. A present root selection
// must already identify its backend.
func decodeFirstRoot(event session.TreeEvent, history v2DriverRules) (startRecord, error) {
	value, err := decodeTreeRecord(event)
	if err != nil {
		return startRecord{}, err
	}
	start := value.(startRecord)
	if !start.validIdentity() || !filepath.IsAbs(start.Workspace) {
		return startRecord{}, errors.New("invalid root start identity")
	}
	if start.Handoff != nil || start.Selection != (selectionRecord{}) && !history[start.Selection.Driver].validReference(start.Selection.BackendRef) {
		return startRecord{}, errors.New("invalid initial root binding")
	}
	// The scan callback has no directory ID. A workflow admission also
	// identifies an official root whose user input was withheld.
	var treeID string
	if start.Selection.Driver == driver.NativeID {
		treeID = start.Selection.BackendRef
	} else if start.Input != nil && start.Input.Ref != nil {
		treeID = start.Input.Ref.TreeID
	} else if start.WorkflowAttempt != nil {
		treeID = start.WorkflowAttempt.Call.TreeID
	}
	// Check the complete binding even if the profile was removed from only
	// one side of the start. Older records keep their original scan rules.
	if start.Profile != (profileRecord{}) || start.Rules.mentionsProfile() || start.hasWorkflowHeader() || start.WorkflowAttempt != nil ||
		start.hasMedia() || start.SeedPortID != "" || start.OutputModality != "" ||
		start.OfficialScope != "" || start.Binding.Identity != "" || start.CandidateCount != 0 || start.WorkflowAmendment != nil || start.Selection.Driver == v2Antigravity {
		if _, err := emptyTree(treeID).project(event.Seq, start, history); err != nil {
			return startRecord{}, err
		}
		return start, nil
	}
	if err := start.checkRootInput(treeID, event.Seq); err != nil {
		return startRecord{}, err
	}
	return start, nil
}
