package core

import (
	"context"
	"encoding/json"
	"math"
	"sort"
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

// Once the run ends, both its dependency list and projected reply chunks
// are immutable. Copy their slice headers, never the active turn or a map.
type sharedSourceView struct {
	src  sharedSource
	run  sharedRun
	body []projectedTurnItem
}

func (s *treeState) sharedView(src sharedSource) sharedSourceView {
	v := sharedSourceView{src: src, run: s.shared.runs[src.run]}
	if src.reply.Truncated {
		turns := s.conversation.turns
		i := sort.Search(len(turns), func(i int) bool { return turns[i].meta.StartSeq >= src.admission })
		if i < len(turns) {
			t := turns[i]
			if t.meta.StartSeq == src.admission && t.meta.EndSeq == src.seq && t.meta.RunID == src.run {
				v.body = t.body
			}
		}
	}
	return v
}

func (r sharedReader) restricts(id string, run sharedRun) (bool, error) {
	if restricted, ok := r.restricted[id]; ok {
		return restricted, nil
	}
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
func (r sharedReader) safeReply(v sharedSourceView) (bool, error) {
	src := v.src
	if !src.reply.Truncated {
		return r.c.safeSharedText(src.reply.Text), nil
	}
	// The sealed conversation already contains every committed root delta,
	// including those beyond the visible prefix. Never inspect chunks in
	// isolation: a credential may straddle chunks or message boundaries.
	var body strings.Builder
	for _, item := range v.body {
		if item.Type != "delta" {
			continue
		}
		start := body.Len()
		for _, chunk := range item.chunks {
			if err := r.ctx.Err(); err != nil {
				return false, err
			}
			if body.Len()+len(chunk) > driver.MaxHandoffBytes {
				return false, nil
			}
			body.WriteString(chunk)
		}
		if int64(body.Len()-start) != item.TextBytes {
			return false, errStorage
		}
	}
	if !strings.HasPrefix(body.String(), src.reply.Text) {
		return false, errStorage
	}
	return r.c.safeSharedText(body.String()), nil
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
	if !r.readable(src) {
		return "", "", nil
	}
	return r.readView(r.s.sharedView(src))
}

func (r sharedReader) readable(src sharedSource) bool {
	return !src.withdrawn && src.requires&^r.permission == 0 && src.run != r.s.active && r.s.runEnds[src.run] != 0
}

// No live tree access below this point.
func (r sharedReader) readView(v sharedSourceView) (text, path string, err error) {
	src := v.src
	if src.kind != "input" && src.kind != "steer" {
		blocked, err := r.restricts(src.run, v.run)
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
		ok, err := r.safeReply(v)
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

// Admission can load configuration and prompt files. It only needs the
// current binding and, for an explicit target, that target's resume evidence.
func (s *treeState) sharedTargetView(t *localipc.SharedContextTarget) *treeState {
	view := &treeState{selection: s.selection}
	if t == nil {
		return view
	}
	view.workspace, view.inputVersion = s.workspace, s.inputVersion
	view.firstBinding, view.limits = s.firstBinding, s.limits
	current := identityOf(s.selection)
	view.rootBackends = map[backendIdentity]rootBackend{current: s.rootBackends[current]}
	provider, _, _ := driver.SplitModelRef(t.Model)
	key := sharedTargetKey{t.Driver, provider, t.Model}
	if prev, ok := s.shared.targets[key]; ok {
		id := identityOf(prev)
		bound := s.rootBackends[id]
		view.rootBackends[id] = bound
		view.shared.targets = map[sharedTargetKey]driver.Selection{key: prev}
		view.shared.withdrawnBackends = map[backendIdentity]bool{id: s.shared.withdrawnBackends[id]}
		view.runs = map[string]string{bound.effectiveRun: s.runs[bound.effectiveRun]}
		view.handoffs = map[string]handoffAttempt{bound.effectiveRun: {reason: s.handoffs[bound.effectiveRun].reason}}
	}
	return view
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
		MediaOutput:    p.MediaOutput, AllowRecall: p.AllowRecall, Continuity: p.Continuity}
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
		if t.Action == "resume" && s.reuseBlock(prev) != "" {
			return driver.Selection{}, errInvalidShared
		}
		// As in sharedHandoffChoice, replacing a thread still requires
		// admission against its original binding and registered tools.
		choice, err = c.checkPreviousTarget(s, snapshot, params, prev)
		if err != nil {
			return driver.Selection{}, err
		}
		if t.Action == "resume" {
			_, point := s.resumeTarget(prev, c.history[prev.Driver])
			if !choice.adapter.caps.NativeResume || p.Continuity && (!choice.adapter.caps.ProgressProof || point == (driver.ResumePoint{})) {
				return driver.Selection{}, errInvalidShared
			}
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
	if !choice.adapter.caps.AcceptsHandoff() || !p.Continuity && !choice.adapter.caps.NativeResume {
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
	// Unlike immutable history, this read must catch up even if the client
	// supplied our cached head: a later event may have withdrawn a source.
	s, err := c.historyState(ctx, t, math.MaxInt64, w.matches)
	if err != nil {
		t.mu.Unlock()
		return result, err
	}
	if s.view.Seq != p.HeadSeq {
		t.mu.Unlock()
		return result, errHeadConflict
	}
	if !s.allowsShared() {
		t.mu.Unlock()
		return result, errInvalidShared
	}
	basis := s.sharedTargetView(p.Target)
	t.mu.Unlock()
	target, err := c.sharedReadTarget(basis, p)
	if err != nil {
		return result, err
	}
	policy := c.sharedReadPolicy()
	r := sharedReader{c, ctx, s, target.Permission, make(map[string]bool), p.PromptLanguage}
	q := sharedScan{sharedReader: r, tree: t, target: target, head: p.HeadSeq}
	page, err := q.page(p)
	if err != nil {
		return result, err
	}
	if p.Target != nil {
		current, err := c.sharedReadTarget(basis, p)
		if err != nil {
			return result, err
		}
		if current != target {
			return result, errInvalidShared
		}
	}
	if !t.mu.lockUntil(ctx) {
		return result, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	if _, err := c.historyState(ctx, t, math.MaxInt64, w.matches); err != nil {
		return result, err
	}
	if !policy.matches(c.sharedReadPolicy()) {
		return result, errInvalidShared
	}
	if err := q.check(); err != nil {
		return result, err
	}
	result.SharedContext = page
	return result, nil
}

func (q sharedScan) page(p localipc.ReadSharedContextParams) (localipc.SharedContextPage, error) {
	// Even a fully escaped page (including duplicated relative paths) must
	// remain within the ordinary 1 MiB frame.
	const pageSize = 32
	var empty localipc.SharedContextPage
	cursor := p.Cursor
	p.Cursor = ""
	encoded, _ := json.Marshal(p)
	selected, _ := json.Marshal(q.target)
	key := bindingHash(q.c.instance, string(encoded), string(selected))
	if cursor != "" {
		ref, hash, _ := strings.Cut(cursor, "/")
		if ref == "" || bindingHash(key, ref) != hash {
			return empty, errInvalidHistoryCursor
		}
		cursor = ref
	}
	items, err := q.collect(driver.RecallArgs{RunID: p.RunID, Path: p.Path, Keyword: p.Keyword}, cursor, pageSize+1)
	if err != nil {
		return empty, err
	}
	page := localipc.SharedContextPage{HeadSeq: p.HeadSeq, Items: items}
	if len(items) > pageSize {
		last := items[pageSize-1].Ref
		page.Items = items[:pageSize:pageSize]
		page.NextCursor = last + "/" + bindingHash(key, last)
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
		if !r.readable(src) {
			return errInvalidShared
		}
		view := s.sharedView(src)
		t.mu.Unlock()
		policy := c.sharedReadPolicy()
		text, _, err := r.readView(view)
		var correction sharedExcerpt
		if p.Op == "correct" && len(p.Text) <= sharedPartBytes {
			correction = c.privateSharedProse(p.Text)
		}
		t.mu.Lock()
		if err != nil {
			return err
		}
		if text == "" || part > int64(sharedPartCount(len(text))) {
			return errInvalidShared
		}
		// The idle lease and the base head were only a snapshot during I/O.
		if t.lease.Load() != nil {
			return errRunBusy
		}
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, false); err != nil {
			return err
		}
		if t.state != s || s.selection.Permission != r.permission || !policy.matches(c.sharedReadPolicy()) {
			return errInvalidShared
		}
		change := contextChange{RunID: src.run, TaskID: src.task, AdmissionSeq: src.admission, Ref: p.Ref, Op: p.Op}
		if p.Op == "correct" {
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
