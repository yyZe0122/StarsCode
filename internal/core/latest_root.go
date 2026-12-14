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
	var result localipc.LatestRootResult
	err := c.scanWorkspaceRoots(ctx, params.Workspace, func(ctx context.Context, match func(session.TreeEvent) (bool, error)) error {
		rootID, partial, err := c.log.LatestTreeID(ctx, match)
		result = localipc.LatestRootResult{RootID: rootID, Partial: partial}
		return err
	})
	if err != nil {
		return localipc.LatestRootResult{}, err
	}
	return result, nil
}

func (c *Core) scanWorkspaceRoots(ctx context.Context, workspace string, scan func(context.Context, func(session.TreeEvent) (bool, error)) error) error {
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()

	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return commandError(errInvalidWorkspace, err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	err = scan(ctx, func(event session.TreeEvent) (bool, error) {
		if event.Type != runStarted {
			return false, nil
		}
		record, err := decodeFirstRoot(event, c.history)
		if err != nil {
			return false, err
		}
		return record.WorkspaceID == id && workspaceMatches(record.Workspace, info, id), nil
	})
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
		start.Media != nil || start.SeedPortID != "" || start.OutputModality != "" ||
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
