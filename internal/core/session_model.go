package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// A root binding becomes effective at an ordinary admission, a candidate
// switch, or a handoff receipt. A receipt identifies its target by the
// original start, even when a previous backend identity was reused.
func rootBindingAt(tree string, event session.TreeEvent, start func(int64) (session.TreeEvent, error)) (startRecord, int64, error) {
	record, err := decodeTreeRecord(event)
	if err != nil {
		return startRecord{}, 0, err
	}
	switch r := record.(type) {
	case startRecord:
		if r.Handoff == nil {
			return r, event.Seq, nil
		}
	case candidateSwitchRecord:
		if r.TaskID == tree && r.AdmissionSeq > 0 && r.AdmissionSeq < event.Seq {
			return startRecord{RunID: r.RunID, Selection: r.Selection, Binding: r.Binding}, r.AdmissionSeq, nil
		}
	case handoffReceiptRecord:
		if r.TaskID != tree || r.StartSeq < 1 || r.StartSeq >= event.Seq {
			break
		}
		first, err := start(r.StartSeq)
		if err != nil || first.Seq != r.StartSeq {
			break
		}
		record, err := decodeTreeRecord(first)
		if admission, ok := record.(startRecord); err == nil && ok && admission.Handoff != nil &&
			admission.RunID == r.RunID && admission.Selection.BackendRef == r.BackendRef {
			return admission, r.StartSeq, nil
		}
	}
	return startRecord{}, 0, errStorage
}

func (c *Core) sessionModels(ctx context.Context, heads map[string]int64) (map[string]string, error) {
	events, err := c.log.Database().RootBindingEvents(ctx, heads)
	if err := c.indexPageError(ctx, err); err != nil {
		return nil, err
	}
	models := make(map[string]string, len(events))
	for id, row := range events {
		r, start, err := rootBindingAt(id, row.Event, func(int64) (session.TreeEvent, error) { return row.Start, nil })
		b := row.Binding
		selection := driver.Selection(r.Selection)
		if err != nil || start != row.Start.Seq || r.RunID != row.RunID || !idPattern.MatchString(r.RunID) ||
			identityOf(selection) != (backendIdentity{b.Driver, b.Provider, b.BackendRef}) ||
			validateRecordedSelection(selection) != nil || !localipc.ValidSessionModel(selection.Model) {
			continue
		}
		models[id] = selection.Model
	}
	return models, nil
}
