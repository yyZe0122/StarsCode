package core

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// The same authorization and full-content filter precedes keyword matching,
// manual edits and handoff selection. Keep decisions local to this read so
// a new configuration can withhold a previously innocuous credential.
type sharedReader struct {
	c          *Core
	ctx        context.Context
	s          *treeState
	permission driver.Permission
	restricted map[string]bool
	lang       promptlang.Language
}

func (r sharedReader) restricts(id string) (bool, error) {
	if restricted, ok := r.restricted[id]; ok {
		return restricted, nil
	}
	run := r.s.shared.runs[id]
	restricted := run.restricted
	for _, ref := range run.inputs {
		if restricted {
			break
		}
		text, err := r.c.log.ReadTreeInput(r.ctx, ref)
		if err != nil {
			return false, errStorage
		}
		restricted = r.c.shouldWithholdInput(text)
	}
	r.restricted[id] = restricted
	return restricted, nil
}

// The visible projection is bounded. A sensitive suffix (including a secret
// split over several deltas) can invalidate its prefix. Inspect the whole
// answer before using a truncated projection, or omit it if too large.
func (r sharedReader) safeReply(src sharedSource) (bool, error) {
	if !src.reply.Truncated {
		return r.c.safeSharedText(src.reply.Text), nil
	}
	var body strings.Builder
	for first := src.admission + 1; first < src.seq; {
		count := int(min(src.seq-first, localipc.RootHistoryPageEvents))
		rows, err := r.c.log.ReadPage(r.ctx, r.s.view.TreeID, r.s.view.Seq, first, count)
		if err != nil || len(rows) != count {
			return false, errStorage
		}
		for _, row := range rows {
			if row.Type != driverOutput {
				continue
			}
			record, err := decodeTreeRecord(row)
			out, ok := record.(outputRecord)
			if err != nil || !ok || out.RunID != src.run {
				return false, errStorage
			}
			if out.Event.Type == "delta" && r.s.outputTaskID(out.Event) == r.s.view.TreeID {
				if body.Len()+len(out.Event.Text) > driver.MaxHandoffBytes {
					return false, nil
				}
				body.WriteString(out.Event.Text)
			}
		}
		first += int64(count)
	}
	return strings.HasPrefix(body.String(), src.reply.Text) && r.c.safeSharedText(body.String()), nil
}

// Inputs and replies still contain their original text. Corrections and
// child results retain a bounded excerpt and the fact of an omission.
func (r sharedReader) prose(src sharedSource, text, status string) string {
	if text == "" {
		return status
	}
	var marker string
	if src.prefix {
		marker = r.lang.Text("\n[已省略部分内容]", "\n[Content omitted]")
	}
	if status != "" {
		room := sharedPartBytes - len(status) - 1 - len(marker)
		return status + "\n" + handoffExcerpt(text, room, replyCutFor(r.lang)) + marker
	}
	if marker != "" {
		return handoffExcerpt(text, sharedPartBytes-len(marker), "") + marker
	}
	return text
}

// An empty result has exactly one meaning to callers: this source is not
// available. In particular, neither search nor a guessed ref can distinguish
// a restricted item from a missing one.
func (r sharedReader) read(src sharedSource) (text, path string, err error) {
	if src.withdrawn || src.requires&^r.permission != 0 || r.s.runEnds[src.run] == 0 {
		return "", "", nil
	}
	if src.kind != "input" && src.kind != "steer" {
		blocked, err := r.restricts(src.run)
		if err != nil || blocked {
			return "", "", err
		}
	}
	if src.corrected || src.kind == "input" || src.kind == "steer" {
		text, err = r.c.log.ReadTreeInput(r.ctx, src.ref)
		if err != nil {
			return "", "", errStorage
		}
		if !r.c.safeSharedText(text) {
			return "", "", nil
		}
		return r.prose(src, text, ""), "", nil
	}
	if src.kind == "reply" {
		ok, err := r.safeReply(src)
		if !ok {
			return "", "", err
		}
		return r.prose(src, src.reply.Text, ""), "", nil
	}
	status := src.statusText(r.lang)
	if src.ref == (session.TreeInputRef{}) {
		return status, "", nil
	}
	text, err = r.c.log.ReadTreeInput(r.ctx, src.ref)
	if err != nil {
		return "", "", errStorage
	}
	if !r.c.safeSharedText(text) {
		return status, "", nil
	}
	if src.kind == "tool" {
		return r.c.sharedToolText(r.lang, src, text)
	}
	return r.prose(src, text, status), "", nil
}

func (s *treeState) sharedState(src sharedSource, part int64, target driver.Selection) string {
	h := &s.shared
	if src.excluded || h.excluded[sharedExclusion{sharedKey(target), src.seq, part}] {
		return "excluded"
	}
	if target.BackendRef != "" {
		run := h.runs[src.run]
		id := identityOf(target)
		own := run.owner == id && src.version == src.seq && (src.kind == "steer" || src.kind == "reply" || src.kind == "input" && run.received)
		if own || h.known[sharedReceipt{id, src.reference(part)}] {
			return "known"
		}
	}
	return "eligible"
}

func (c *Core) sharedReadTarget(s *treeState, p localipc.ReadSharedContextParams) (driver.Selection, error) {
	t := p.Target
	if t == nil {
		// Exclusions follow the current model. Only an explicit resume
		// can use a thread's receipts to mark material as known.
		target := s.selection
		target.BackendRef = ""
		return target, nil
	}
	params := localipc.StartTurnParams{Workspace: s.workspace, Driver: &t.Driver, Model: &t.Model, Mode: &t.Mode,
		SystemPrompt: p.SystemPrompt, SubagentModel: p.SubagentModel, SkipHistoryMedia: p.SkipHistoryMedia,
		PromptLanguage: p.PromptLanguage,
		MediaOutput:    p.MediaOutput, AllowRecall: p.AllowRecall}
	if checkRootSelection(params) != nil || t.Action != "open" && t.Action != "replace" && t.Action != "resume" {
		return driver.Selection{}, errInvalidShared
	}
	snapshot, err := c.acquireBoundSnapshot(s, params, nil, true)
	if err != nil {
		return driver.Selection{}, err
	}
	defer c.releaseSnapshot(snapshot)
	provider, _, _ := driver.SplitModelRef(t.Model)
	prev, ok := s.sharedTarget(driver.Selection{Driver: t.Driver, Provider: provider, Model: t.Model})
	if (t.Action == "open") == ok {
		return driver.Selection{}, errInvalidShared
	}
	var choice rootChoice
	if ok {
		bound := s.rootBackends[identityOf(prev)]
		if err := c.verifyConnection(snapshot, prev, bound.binding); err != nil {
			return driver.Selection{}, err
		}
		if t.Action == "resume" && s.reuseBlock(prev) != "" {
			return driver.Selection{}, errInvalidShared
		}
		// As in sharedHandoffChoice, replacing a thread still requires
		// admission against its original binding and registered tools.
		choice, err = c.admitRoot(snapshot, params, s.workspace, s.handoffCandidate(prev, bound.binding), false)
		if err != nil {
			return driver.Selection{}, err
		}
		if bound.binding.PermissionMode == "approval" && choice.evidence.PermissionMode != "approval" {
			return driver.Selection{}, selectionFailure(driver.PermissionUnsupported)
		}
	}
	if t.Action != "resume" {
		choice, err = c.chooseExistingRoot(snapshot, s, params, s.selection, s.limits, true)
		if err != nil {
			return driver.Selection{}, err
		}
		if ok && prev.Driver != driver.NativeID && choice.spec.Selection.Permission != s.rootBackends[identityOf(prev)].permission {
			return driver.Selection{}, selectionFailure(driver.PermissionUnsupported)
		}
	}
	if !supportsHandoff(choice.adapter) {
		return driver.Selection{}, errInvalidShared
	}
	if err := c.applyTurnPrompt(&choice, params.SystemPrompt); err != nil {
		return driver.Selection{}, err
	}
	return choice.spec.Selection, nil
}

func (c *Core) ReadSharedContext(ctx context.Context, p localipc.ReadSharedContextParams) (localipc.ReadSharedContextResult, error) {
	var result localipc.ReadSharedContextResult
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()
	w, err := c.historyWorkspace(p.Workspace)
	if err != nil {
		return result, errInvalidWorkspace
	}
	if !idPattern.MatchString(p.TreeID) {
		return result, errNotFound
	}
	if p.Path != "" && !validSharedPath(p.Path) {
		return result, localipc.CommandError("invalid_path")
	}
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(ctx) {
		return result, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	// Unlike immutable history, this read must catch up even if the client
	// supplied our cached head: a later event may have withdrawn a source.
	s, err := c.historyState(ctx, t, math.MaxInt64, w.matches)
	if err != nil {
		return result, err
	}
	if s.view.Seq != p.HeadSeq {
		return result, errHeadConflict
	}
	if !s.allowsShared() {
		return result, errInvalidShared
	}
	target, err := c.sharedReadTarget(s, p)
	if err != nil {
		return result, err
	}
	r := sharedReader{c, ctx, s, target.Permission, make(map[string]bool), p.PromptLanguage}
	page, err := r.page(p, target)
	if err != nil {
		return result, err
	}
	result.SharedContext = page
	return result, context.Cause(ctx)
}

func (r sharedReader) page(p localipc.ReadSharedContextParams, target driver.Selection) (localipc.SharedContextPage, error) {
	// Even a fully escaped page (including duplicated relative paths) must
	// remain within the ordinary 1 MiB frame.
	const pageSize = 32
	var empty localipc.SharedContextPage
	cursor := p.Cursor
	p.Cursor = ""
	encoded, _ := json.Marshal(p)
	selected, _ := json.Marshal(target)
	key := bindingHash(r.c.instance, string(encoded), string(selected))
	if cursor != "" {
		ref, hash, _ := strings.Cut(cursor, "/")
		if bindingHash(key, ref) != hash {
			return empty, errInvalidHistoryCursor
		}
		cursor = ref
	}
	page := localipc.SharedContextPage{HeadSeq: p.HeadSeq, Items: make([]localipc.SharedContextItem, 0, pageSize)}
	keyword := strings.ToLower(p.Keyword)
	search := keyword != "" || p.Path != ""
	for _, id := range r.s.shared.order {
		src := r.s.shared.sources[id]
		if p.RunID != "" && p.RunID != src.run || p.Path != "" && src.kind != "tool" ||
			search && (src.excluded || src.partCount() == 1 && r.s.sharedState(src, 1, target) == "excluded") {
			continue
		}
		text, path, err := r.read(src)
		if err != nil {
			return empty, err
		}
		if text == "" {
			continue
		}
		for i, excerpt := range sharedParts(text) {
			part := int64(i + 1)
			state := r.s.sharedState(src, part, target)
			// A management marker permits restoration by ref. Its payload
			// participates in neither the path nor the keyword predicate.
			if state == "excluded" && search || p.Path != "" && p.Path != path ||
				keyword != "" && !strings.Contains(strings.ToLower(excerpt), keyword) {
				continue
			}
			ref := src.reference(part)
			if cursor != "" {
				if cursor == ref {
					cursor = ""
				}
				continue
			}
			if len(page.Items) == pageSize {
				last := page.Items[pageSize-1].Ref
				page.NextCursor = last + "/" + bindingHash(key, last)
				return page, nil
			}
			item := localipc.SharedContextItem{Ref: ref, RunID: src.run, TaskID: src.task, AdmissionSeq: src.admission, Kind: src.kind, State: state}
			if state != "excluded" {
				item.Pinned, item.Confirmed, item.Path, item.Excerpt = src.pinned, src.confirmed, path, excerpt
			}
			page.Items = append(page.Items, item)
		}
	}
	if cursor != "" {
		return empty, errInvalidHistoryCursor
	}
	return page, nil
}

func (c *Core) UpdateSharedContext(command context.Context, p localipc.UpdateSharedContextParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, false); err != nil {
			return err
		}
		s := t.state
		src, part, ok := s.shared.resolve(p.Ref)
		if !ok || !s.allowsShared() {
			return errInvalidShared
		}
		r := sharedReader{c, c.life, s, s.selection.Permission, make(map[string]bool), ""}
		text, _, err := r.read(src)
		if err != nil {
			return err
		}
		if text == "" || part > int64(sharedPartCount(len(text))) {
			return errInvalidShared
		}
		change := contextChange{RunID: src.run, TaskID: src.task, AdmissionSeq: src.admission, Ref: p.Ref, Op: p.Op}
		if p.Op == "correct" {
			if len(p.Text) > sharedPartBytes {
				return localipc.CommandError("invalid_input")
			}
			correction := c.privateSharedProse(p.Text)
			if correction.text == "" {
				return localipc.CommandError("invalid_input")
			}
			change.Input, err = s.sharedInput(src.run, src.task, "correct", correction)
			if err != nil {
				return errInvalidShared
			}
		} else if p.Text != "" {
			return errInvalidShared
		}
		if err := s.checkContextChange(s.view.Seq+1, change); err != nil {
			return err
		}
		if err := c.commit(localipc.WithCommand(c.life, command), t, contextChanged, change); err != nil {
			if err == context.Canceled {
				return errClosing
			}
			return err
		}
		return nil
	})
}
