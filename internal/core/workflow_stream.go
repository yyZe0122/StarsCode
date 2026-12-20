package core

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	errWorkflowAhead   = localipc.CommandError("cursor_ahead")
	errWorkflowExpired = localipc.CommandError("cursor_expired")
)

// The tree lock protects this bounded window of immutable graph revisions.
// No subscriber registration, network write or JSON encoding on the writer.
type workflowHistory struct {
	versions []workflowSnapshot
	changed  chan struct{}
}

// Called only after the corresponding tree publication succeeded. A cold seed
// keeps its last graph revision even if it ends with ordinary output.
func (c *Core) publishWorkflow(t *turnTree) {
	r := t.state.workflow
	if r == nil || t.graph != nil && r.HeadSeq != r.StateSeq {
		return
	}
	if t.graph == nil {
		t.graph = &workflowHistory{}
	} else {
		close(t.graph.changed)
	}
	h := t.graph
	h.changed = make(chan struct{})
	// Keep both ends of up to 64 consecutive graph transitions.
	if len(h.versions) == 65 {
		h.versions = slices.Delete(h.versions, 0, 1)
	}
	h.versions = append(h.versions, c.workflowSnapshot(t, t.state))
}

func (t *turnTree) dropWorkflowHistory() {
	if t.graph != nil {
		close(t.graph.changed)
		t.graph.versions = nil
		t.graph = nil
	}
}

// A physical sequence in a gap is not a graph cursor. Only the exact
// predecessor can advance, including zero before the initial admission.
func (h *workflowHistory) next(after int64) (workflowSnapshot, workflowSnapshot, error) {
	var before, next workflowSnapshot
	if after > h.versions[len(h.versions)-1].StateSeq {
		return before, next, errWorkflowAhead
	}
	if after == 0 && len(h.versions) <= 64 && h.versions[0].StateSeq == 1 {
		return before, h.versions[0], nil
	}
	for i, v := range slices.Backward(h.versions) {
		if v.StateSeq == after {
			if i+1 < len(h.versions) {
				next = h.versions[i+1]
			}
			return v, next, nil
		}
	}
	return before, next, errWorkflowExpired
}

type workflowStream struct {
	tree    *turnTree
	history *workflowHistory
	closed  <-chan struct{}
	cancel  context.CancelFunc
	after   int64
}

func (c *Core) WorkflowSubscribe(ctx context.Context, p localipc.WorkflowSubscribeParams) (localipc.WorkflowStream, error) {
	var stream localipc.WorkflowStream
	err := c.withWorkflowTree(ctx, p.Workspace, p.TreeID, func(_ context.Context, t *turnTree) error {
		if _, _, err := t.graph.next(p.AfterStateSeq); err != nil {
			return err
		}
		// The query context ends when withWorkflowTree returns. Pin separately
		// for the original subscription, including ACK waits and quiet periods.
		c.mu.Lock()
		c.acquireTreeLocked(t)
		c.mu.Unlock()
		lifetime, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(c.life, cancel)
		context.AfterFunc(lifetime, func() {
			stop()
			c.releaseTree(t)
		})
		stream = &workflowStream{tree: t, history: t.graph, closed: lifetime.Done(), cancel: cancel, after: p.AfterStateSeq}
		return nil
	})
	return stream, err
}

func (s *workflowStream) Next(ctx context.Context) (localipc.WorkflowDelta, error) {
	t := s.tree
	var empty localipc.WorkflowDelta
	for {
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-s.closed:
			return empty, errClosing
		case t.mu <- struct{}{}:
		}
		if t.graph != s.history {
			err := t.problem
			t.mu.Unlock()
			s.cancel()
			if err != nil {
				return empty, err
			}
			return empty, errNotFound
		}
		before, next, err := s.history.next(s.after)
		changed := s.history.changed
		t.mu.Unlock()
		if err != nil {
			s.cancel()
			return empty, err
		}
		if next.Runtime != nil {
			d := localipc.WorkflowDelta{TreeID: t.id, PrevStateSeq: s.after, StateSeq: next.StateSeq,
				Changes: workflowChanges(before, next)}
			if _, err := localipc.WorkflowDeltaSize(d); err != nil {
				s.cancel()
				return empty, errWorkflowExpired
			}
			select {
			case <-ctx.Done():
				return empty, ctx.Err()
			case <-s.closed:
				return empty, errClosing
			default:
			}
			s.after = d.StateSeq
			return d, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-s.closed:
			return empty, errClosing
		}
	}
}

func workflowChanges(before, next workflowSnapshot) []localipc.WorkflowItem {
	items := next.items()
	if before.Runtime == nil {
		return items
	}
	old := make(map[string]localipc.WorkflowItem)
	for _, item := range before.items() {
		old[item.Key] = item
	}
	changes := items[:0]
	for _, item := range items {
		if !reflect.DeepEqual(old[item.Key], item) {
			changes = append(changes, item)
		}
		delete(old, item.Key)
	}
	for key := range old {
		changes = append(changes, localipc.WorkflowItem{Key: key, Deleted: true})
	}
	if len(old) != 0 {
		slices.SortFunc(changes, func(a, b localipc.WorkflowItem) int { return strings.Compare(a.Key, b.Key) })
	}
	return changes
}
