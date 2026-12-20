package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// RootTurns returns a newest-first selection in chronological display order.
func (c *Core) RootTurns(ctx context.Context, p localipc.RootTurnsParams) (localipc.RootTurnsResult, error) {
	return readConversation(ctx, c, p, func(ctx context.Context, turns []projectedTurn, more bool, budget int) (localipc.RootTurnsResult, error) {
		return c.packRootTurns(ctx, p, turns, more, budget)
	})
}

// RootTurnItems addresses the same authorized prefix as RootTurns. Private
// steering text is available only in the body section.
func (c *Core) RootTurnItems(ctx context.Context, p localipc.RootTurnItemsParams) (localipc.RootTurnItemsResult, error) {
	if p.RunID == "" || p.Section != "body" && (p.Section != "process" || p.IncludeInput) {
		return localipc.RootTurnItemsResult{}, errInvalidHistoryCursor
	}
	query := localipc.RootTurnsParams{
		Workspace: p.Workspace, TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: p.RunID, IncludeInput: p.IncludeInput,
		ModelFallbackNotice: p.ModelFallbackNotice, ProfileModelCandidates: p.ProfileModelCandidates, Steering: p.Steering,
	}
	return readConversation(ctx, c, query, func(ctx context.Context, turns []projectedTurn, _ bool, budget int) (localipc.RootTurnItemsResult, error) {
		t := turns[0]
		items := t.process
		if p.Section == "body" {
			items = t.visibleBody(query)
		}
		return c.packRootTurnItems(ctx, p, t.meta.StartSeq, items, budget)
	})
}

func readConversation[R any](ctx context.Context, c *Core, p localipc.RootTurnsParams, pack func(context.Context, []projectedTurn, bool, int) (R, error)) (R, error) {
	var zero R
	if !c.beginActivity() {
		return zero, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	w, err := c.historyWorkspace(p.Workspace)
	if err != nil {
		return zero, errInvalidWorkspace
	}
	if !idPattern.MatchString(p.TreeID) {
		return zero, errNotFound
	}
	tree := c.tree(p.TreeID)
	defer c.releaseTree(tree)
	turns, more, err := c.conversationSnapshot(ctx, tree, p, w.matches)
	var result R
	if err == nil {
		if n := len(turns); n > 0 {
			turns[n-1] = turns[n-1].prefix(p.HeadSeq)
		}
		// Replace the empty value object in a real longest-ID envelope. Both
		// packers account for the actual cursors and JSON-escaped elements.
		envelope, frameErr := historyFrame(localipc.Empty{})
		if frameErr != nil {
			return zero, errStorage
		}
		result, err = pack(ctx, turns, more, localipc.RootHistoryFrameBytes-len(envelope)+len("{}"))
		if err == nil {
			_, err = historyFrame(result)
		}
		if check := tree.checkHistoryRead(ctx); check != nil {
			return zero, check
		}
		if err != nil && !errors.Is(err, errInvalidHistoryCursor) {
			err = errStorage
		}
	}
	if c.life.Err() != nil {
		return zero, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return zero, cause
	}
	if errors.Is(err, errStorage) {
		return zero, errStorage
	}
	return result, err
}

func (c *Core) conversationSnapshot(ctx context.Context, tree *turnTree, p localipc.RootTurnsParams, match func(string, string) bool) ([]projectedTurn, bool, error) {
	if !tree.mu.lockUntil(ctx) {
		return nil, false, context.Cause(ctx)
	}
	defer tree.mu.Unlock()
	// Keep the committed projection and its SQL cursor on the same tree head.
	state, err := c.historyState(ctx, tree, math.MaxInt64, match)
	if err != nil {
		return nil, false, err
	}
	if p.HeadSeq < 1 || p.HeadSeq > state.view.Seq || p.PageLimit() < 1 || p.PageLimit() > localipc.RootTurnsMaxLimit ||
		p.RunID != "" && (p.BeforeStartSeq != nil || p.Limit != nil) {
		return nil, false, errInvalidHistoryCursor
	}
	db := c.log.Database()
	projection := state.conversation
	if p.RunID != "" {
		row, err := state.visibleRun(ctx, db, p.RunID, p.HeadSeq)
		if err != nil {
			return nil, false, err
		}
		turn, err := projection.indexedTurn(ctx, db, p.TreeID, row)
		if err != nil {
			return nil, false, err
		}
		return []projectedTurn{turn}, false, nil
	}
	before := p.HeadSeq + 1
	if p.BeforeStartSeq != nil {
		before = *p.BeforeStartSeq
		if before <= 0 || before > p.HeadSeq {
			return nil, false, errInvalidHistoryCursor
		}
		cursor, err := db.ListRuns(ctx, p.TreeID, before+1, 1)
		if err != nil {
			return nil, false, errStorage
		}
		if len(cursor) == 0 || cursor[0].StartSeq != before || !projection.visible(cursor[0].RunID, p.HeadSeq) {
			return nil, false, errInvalidHistoryCursor
		}
	}
	out := make([]projectedTurn, 0, p.PageLimit())
	more := false
	for {
		count := p.PageLimit() + 1
		rows, err := db.ListRuns(ctx, p.TreeID, before, count)
		if err != nil {
			return nil, false, errStorage
		}
		for _, row := range rows {
			before = row.StartSeq
			if !projection.visible(row.RunID, p.HeadSeq) {
				continue
			}
			if len(out) == p.PageLimit() {
				more = true
				break
			}
			turn, err := projection.indexedTurn(ctx, db, p.TreeID, row)
			if err != nil {
				return nil, false, err
			}
			out = append(out, turn)
		}
		if more || len(rows) < count {
			break
		}
	}
	slices.Reverse(out)
	return out, more, nil
}

// The caller holds the tree lock and has authorized this workspace and head.
func (s *treeState) visibleRun(ctx context.Context, db *session.SQLiteStore, run string, head int64) (session.RunRow, error) {
	row, err := db.GetRun(ctx, s.view.TreeID, run)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.StartSeq > head {
		return session.RunRow{}, errNotFound
	}
	if err != nil {
		return session.RunRow{}, errStorage
	}
	if !s.conversation.visible(run, head) {
		return session.RunRow{}, errInvalidHistoryCursor
	}
	return row, nil
}

func (p ConversationProjection) indexedTurn(ctx context.Context, db *session.SQLiteStore, id string, row session.RunRow) (projectedTurn, error) {
	var summary runSummary
	if err := json.Unmarshal(row.Summary, &summary); err != nil {
		return projectedTurn{}, errStorage
	}
	m := summary.Meta
	i := sort.Search(len(p.turns), func(i int) bool { return p.turns[i].meta.StartSeq >= row.StartSeq })
	if i == len(p.turns) || p.turns[i].meta.RunID != row.RunID || m.RunID != row.RunID || m.StartSeq != row.StartSeq || m.EndSeq != row.EndSeq || m.State != row.State || m.StartedAt != row.StartedAt || m.EndedAt != row.EndedAt {
		return projectedTurn{}, errStorage
	}
	t := projectedTurn{meta: m, input: summary.Input}
	var err error
	t.body, err = indexedTurnItems(ctx, db, id, row.RunID, "body", m.BodyCount, p.turns[i].body)
	if err != nil {
		return projectedTurn{}, err
	}
	t.process, err = indexedTurnItems(ctx, db, id, row.RunID, "process", m.Process.ItemCount, p.turns[i].process)
	return t, err
}

func (t projectedTurn) visibleBody(p localipc.RootTurnsParams) []projectedTurnItem {
	hidden := func(i projectedTurnItem) bool {
		return i.Type == driver.ModelFallback && !p.ModelFallbackNotice ||
			i.Type == "candidate" && !p.ProfileModelCandidates || i.Type == localipc.SteerApplied && !p.Steering
	}
	if slices.ContainsFunc(t.body, hidden) {
		return slices.DeleteFunc(slices.Clone(t.body), hidden)
	}
	return t.body
}

func (c *Core) turnItem(ctx context.Context, i projectedTurnItem, index, offset int64, input bool) (localipc.TurnItem, error) {
	item := i.TurnItem
	item.ItemIndex, item.Offset = index, offset
	text, err := i.textWindow(offset, localipc.RootHistoryFrameBytes)
	if err != nil {
		return localipc.TurnItem{}, err
	}
	item.Text = text
	item.Issues = slices.Clone(item.Issues)
	if item.Candidate != nil {
		item.Candidate = new(*item.Candidate)
		item.Candidate.Steps = slices.Clone(item.Candidate.Steps)
	}
	if input && i.input != nil {
		item.Input, err = c.projectInput(ctx, i.input)
	}
	return item, err
}

func (c *Core) packRootTurns(ctx context.Context, p localipc.RootTurnsParams, turns []projectedTurn, more bool, budget int) (localipc.RootTurnsResult, error) {
	page := localipc.RootTurnsPage{TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: p.RunID, Turns: []localipc.ConversationTurn{}}
	for j := len(turns) - 1; j >= 0; j-- {
		if err := context.Cause(ctx); err != nil {
			return localipc.RootTurnsResult{}, err
		}
		t := turns[j]
		header := localipc.RootTurnsPage{TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: p.RunID, HasMore: more || j != 0}
		if header.HasMore {
			header.NextBeforeStartSeq = t.meta.StartSeq
		}
		raw, err := json.Marshal(localipc.RootTurnsResult{RootTurns: header})
		if err != nil {
			return localipc.RootTurnsResult{}, err
		}
		turn, size, fits, err := c.packTurn(ctx, p, t, budget-len(raw))
		if err != nil {
			return localipc.RootTurnsResult{}, err
		}
		if !fits {
			if len(page.Turns) != 0 {
				break
			}
			turn.Reply, turn.Notices = []localipc.TurnItem{}, []localipc.TurnItem{}
			turn.BodyPending = true
		}
		page.HasMore, page.NextBeforeStartSeq = header.HasMore, header.NextBeforeStartSeq
		page.Turns = append(page.Turns, turn)
		if !fits {
			break
		}
		budget -= size + 1 // plus the separator before the next turn
	}
	slices.Reverse(page.Turns)
	return localipc.RootTurnsResult{RootTurns: page}, nil
}

func (c *Core) packTurn(ctx context.Context, p localipc.RootTurnsParams, t projectedTurn, budget int) (localipc.ConversationTurn, int, bool, error) {
	turn := t.meta
	turn.Steered = p.Steering && turn.Steered
	turn.Process.Issues = slices.Clone(turn.Process.Issues)
	if turn.Media != nil && p.IncludeMedia {
		turn.Media = new(*turn.Media)
	} else {
		turn.Media = nil
	}
	turn.Failure = turnFailure(turn.Failure)
	if p.IncludeInput && turn.Source == inputUser {
		input, err := c.projectInput(ctx, t.input)
		if err != nil {
			return turn, 0, false, err
		}
		turn.Input = input
	}
	body := t.visibleBody(p)
	turn.BodyCount = len(body)
	turn.Reply, turn.Notices = []localipc.TurnItem{}, []localipc.TurnItem{}
	raw, err := json.Marshal(turn)
	if err != nil {
		return turn, 0, false, err
	}
	size := len(raw)
	for j, i := range body {
		if err := context.Cause(ctx); err != nil {
			return turn, 0, false, err
		}
		if i.TextBytes > int64(budget-size) {
			return turn, 0, false, nil
		}
		item, err := c.turnItem(ctx, i, int64(j), 0, p.IncludeInput)
		if err != nil {
			return turn, 0, false, err
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return turn, 0, false, err
		}
		section := &turn.Notices
		if item.Type == "delta" {
			section = &turn.Reply
		}
		if len(*section) > 0 {
			size++
		}
		size += len(raw)
		if size > budget {
			return turn, 0, false, nil
		}
		*section = append(*section, item)
	}
	return turn, size, size <= budget, nil
}
