package core

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// HistoryInputRead returns a UTF-8 chunk of one committed admission's input.
func (c *Core) HistoryInputRead(ctx context.Context, p localipc.HistoryInputReadParams) (localipc.HistoryInputReadResult, error) {
	if !c.beginActivity() {
		return localipc.HistoryInputReadResult{}, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	text, err := c.readHistoryInput(ctx, p)
	if c.life.Err() != nil {
		return localipc.HistoryInputReadResult{}, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return localipc.HistoryInputReadResult{}, cause
	}
	if err != nil {
		if errors.Is(err, errStorage) {
			err = errStorage
		}
		return localipc.HistoryInputReadResult{}, err
	}
	if p.Offset < 0 || p.Offset > len(text) || p.Offset < len(text) && !utf8.RuneStart(text[p.Offset]) {
		return localipc.HistoryInputReadResult{}, errInvalidHistoryCursor
	}
	end := min(len(text), p.Offset+localipc.HistoryInputChunkBytes)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return localipc.HistoryInputReadResult{
		Text: strings.Clone(text[p.Offset:end]), NextOffset: end, EOF: end == len(text),
	}, nil
}

func (c *Core) readHistoryInput(ctx context.Context, p localipc.HistoryInputReadParams) (string, error) {
	_, info, workspaceID, err := resolveWorkspace(p.Workspace)
	if err != nil {
		return "", errInvalidWorkspace
	}
	bounds := localipc.RootHistoryParams{TreeID: p.TreeID, HeadSeq: p.HeadSeq}
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	low, high, err := c.rootHistoryBounds(ctx, t, bounds, func(path, id string) bool {
		return workspaceID == id && workspaceMatches(path, info, id)
	})
	if err != nil {
		return "", err
	}
	if p.AdmissionSeq < low || p.AdmissionSeq > high {
		return "", errNotFound
	}
	rows, err := c.log.ReadPage(ctx, p.TreeID, p.HeadSeq, p.AdmissionSeq, 1)
	if err != nil || len(rows) != 1 || rows[0].Seq != p.AdmissionSeq {
		return "", errStorage
	}
	row := rows[0]
	if row.Type != runStarted && row.Type != taskAdmitted {
		return "", errNotFound
	}
	record, err := decodeTreeRecord(row)
	if err != nil {
		return "", errStorage
	}
	actual, input, err := historyAdmission(p.TreeID, row.Seq, record)
	if err != nil {
		return "", err
	}
	want := ParentRef{TreeID: p.TreeID, RunID: p.RunID, TaskID: p.TaskID, Seq: p.AdmissionSeq}
	if actual != want {
		return "", errNotFound
	}
	text, err := c.historyInputText(ctx, input)
	if check := t.checkHistoryRead(ctx); check != nil {
		return "", check
	}
	return text, err
}

// Use the physical row's identity for the binding check. A child's input
// version was checked against its run at commit or replay, and may differ
// from the latest run's version.
func historyAdmission(treeID string, seq int64, record any) (ParentRef, *inputRecord, error) {
	ref := ParentRef{TreeID: treeID, Seq: seq}
	var input *inputRecord
	var kind string
	var version int
	switch r := record.(type) {
	case startRecord:
		ref.RunID, ref.TaskID = r.RunID, treeID
		input, kind, version = r.Input, inputUser, r.InputVersion
	case taskAdmissionRecord:
		if r.TaskID == treeID {
			return ParentRef{}, nil, errStorage
		}
		ref.RunID, ref.TaskID = r.RunID, r.TaskID
		input, kind = r.Input, inputDelegation
		if input != nil {
			version = inputVersion
		}
	default:
		return ParentRef{}, nil, errNotFound
	}
	if input.check(version, kind, ref) != nil {
		return ParentRef{}, nil, errStorage
	}
	if input == nil {
		input = &inputRecord{Kind: kind, State: inputUnrecorded}
	}
	return ref, input, nil
}

// projectHistoryInput takes a decoded, committed run.started or task.admitted
// row. Only inline text needs a private read while building a history page.
func (c *Core) projectHistoryInput(ctx context.Context, treeID string, seq int64, record any) (*localipc.HistoryInput, error) {
	_, input, err := historyAdmission(treeID, seq, record)
	if err != nil {
		return nil, err
	}
	return c.projectInput(ctx, input)
}

func (c *Core) projectInput(ctx context.Context, input *inputRecord) (*localipc.HistoryInput, error) {
	view := &localipc.HistoryInput{Kind: input.Kind, State: input.State}
	if input.Ref == nil {
		return view, nil
	}
	view.Bytes = input.Ref.Bytes
	if view.Bytes <= localipc.HistoryInputInlineBytes {
		var err error
		view.Text, err = c.historyInputText(ctx, input)
		if err != nil {
			return nil, err
		}
	}
	return view, nil
}

// historyInputText requires the descriptor from a verified admission or
// first-root scan. Never expose the private reference or a storage diagnostic.
func (c *Core) historyInputText(ctx context.Context, input *inputRecord) (string, error) {
	if input == nil || input.Ref == nil {
		return "", errNotFound
	}
	text, err := c.log.ReadTreeInput(ctx, *input.Ref)
	if err != nil {
		return "", errStorage
	}
	return text, nil
}
