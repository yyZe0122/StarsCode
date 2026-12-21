package localipc

import (
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// Keep neither the search text nor the new question or its digest in the
// outstanding request table.
type sharedContextReply struct {
	method, tree, run, driver, model, mode string
	head                                   int64
	fresh, edited, filtered, resume        bool
	basic, continuity                      bool
	include, exclude                       []string
}

func (p PrepareHandoffParams) previewReply() sharedContextReply {
	w := sharedContextReply{method: PrepareHandoff, driver: p.Driver, model: p.Model, continuity: p.Continuity}
	if p.Mode != nil {
		w.mode = *p.Mode
	}
	w.fresh = p.Context.Fresh
	w.edited = p.Body != nil
	w.include, w.exclude = slices.Clone(p.Context.Include), slices.Clone(p.Context.Exclude)
	return w
}

func (p ReadSharedContextParams) sharedReply() sharedContextReply {
	return sharedContextReply{method: ReadSharedContext, head: p.HeadSeq, tree: p.TreeID, run: p.RunID,
		filtered: p.Path != "" || p.Keyword != "", resume: p.Target != nil && p.Target.Action == "resume"}
}

func (v ReadSharedContextResult) Matches(p ReadSharedContextParams) bool {
	return p.sharedReply().matches(v) && (p.Cursor == "" || p.Cursor != v.SharedContext.NextCursor) &&
		(p.Path == "" || !slices.ContainsFunc(v.SharedContext.Items, func(i SharedContextItem) bool { return i.Path != p.Path }))
}

func (w sharedContextReply) matches(value any) bool {
	switch v := value.(type) {
	case ReadSharedContextResult:
		return w.method == ReadSharedContext && w.head == v.SharedContext.HeadSeq &&
			!slices.ContainsFunc(v.SharedContext.Items, func(i SharedContextItem) bool {
				return w.filtered && i.State == "excluded" || !w.resume && i.State == "known" ||
					w.run != "" && i.RunID != w.run ||
					(i.Kind == "child") == (i.TaskID == w.tree)
			})
	case Empty:
		return w.method == UpdateSharedContext
	case PrepareHandoffResult:
		if w.method != PrepareHandoff || (v.Continuity != nil) != w.continuity || v.checkContinuity() != nil {
			return false
		}
		if w.basic {
			return v.Plan == nil && (!w.continuity || v.Target.Driver == w.driver && v.Target.Model == w.model)
		}
		if v.Target.Driver != w.driver || v.Target.Model != w.model ||
			v.Target.Role != v.Source.Selection.Role || w.mode != "" && v.Target.RequestedMode != w.mode {
			return false
		}
		// A frozen role can answer a plain probe with a restricted preview.
		if v.Plan == nil {
			return !w.fresh && len(w.include)+len(w.exclude) == 0
		}
		if w.fresh != (v.Plan.Reason == "handoff_resume_unverified") {
			return false
		}
		for _, ref := range w.exclude {
			if !slices.Contains(v.Plan.Skipped, ref) {
				return false
			}
		}
		for _, ref := range w.include {
			if !slices.Contains(v.Plan.selected(), ref) && !(w.edited && slices.Contains(v.Plan.Skipped, ref)) {
				return false
			}
		}
		return true
	case TurnHandoffResult:
		return w.method == GetTurnHandoff
	}
	return false
}

func sharedContextError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	var selection driver.SelectionError
	if !errors.As(err, &code) && errors.As(err, &selection) {
		code = CommandError(selection)
	}
	return scopedError(CommandError(SafeSharedContextError(Error{Code: string(code)}).Code), err)
}

func SafeSharedContextError(e Error) Error {
	switch e.Code {
	case "not_found", "head_conflict", "invalid_cursor", "invalid_workspace", "invalid_path", "core_closing", "storage_error", "invalid_result", "receipt_too_large",
		"request_id_conflict", "idempotency_full", "instance_changed", "protocol_error", "permission_denied":
		return Error{Failure: e.Failure, RequestID: e.RequestID, Code: e.Code}
	}
	return SafeProfileUseError(e)
}

func hasSharedHandoffFields(raw []byte) bool {
	if raw == nil {
		return false
	}
	o, _ := parseTurnFields(raw)
	return o["context"] != nil || o["action"] != nil || o["confirm_new"] != nil
}

func (c *serverConn) readSharedContext(ctx context.Context, id string, p ReadSharedContextParams) {
	p.Continuity = c.continuity
	p.MediaOutput = c.mediaOutput
	p.AllowRecall = c.allowRecall
	c.readHistory(ctx, id, p.TreeID, func(ctx context.Context) (any, error) {
		v, err := c.server.host.(sharedContextHost).ReadSharedContext(ctx, p)
		if err == nil && !v.Matches(p) {
			return nil, CommandError("invalid_result")
		}
		return v, sharedContextError(err)
	})
}

func (c *serverConn) readHandoffPreview(id string, p PrepareHandoffParams) {
	h := &historyReply{id: id, removedCode: "invalid_handoff"}
	p.history = h
	c.readReply(id, h, true, func() (any, error) {
		// Pin a pre-seeded tree before reading. A cold host must bind its
		// own generation before unlocking, never by ID after returning.
		c.server.BindHandoffTree(p)
		v, err := c.server.handoffs.PrepareHandoff(p)
		if err != nil {
			if p.Context != nil {
				err = sharedContextError(err)
			}
			return nil, err
		}
		if v.BaseSeq < 1 || (v.Continuity != nil) != p.Continuity || p.Context == nil && v.Plan != nil || p.Context != nil && !p.previewReply().matches(v) {
			return nil, CommandError("invalid_result")
		}
		if h.tree == nil && slices.Contains(c.server.capabilities, GroupCore) {
			return nil, CommandError("invalid_handoff")
		}
		h.head = v.BaseSeq
		return v, nil
	})
}
