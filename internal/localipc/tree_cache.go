package localipc

import (
	"context"
	"errors"
)

// SetTreePin is installed once before Serve. The host pins the projection
// through stream retirement. Release only updates bookkeeping and must never
// wait for a tree lock. The predicate identifies this exact IPC generation.
func (s *Server) SetTreePin(pin func(context.Context, string, func() bool) func()) {
	s.pinTree = pin
}

// TrimIdleTree runs under the host's tree lock. The decision and both
// projections change together, excluding registration and send admission.
func (s *Server) TrimIdleTree(id string, head int64, decide func(snapshot, replay int64) (clearWindow, unload bool)) bool {
	value, ok := s.trees.Load(id)
	if !ok {
		return false
	}
	t := value.(*tree)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.removed.Load() || t.head != head || t.snapshot.tail == nil || len(t.subscribers) != 0 {
		return false
	}
	clearWindow, unload := decide(int64(cap(t.snapshot.tail)), t.historyCapacity+128*int64(cap(t.history)))
	if clearWindow || unload {
		t.floor = t.head
		t.history, t.historySize, t.historyCapacity = nil, 0, 0
	}
	if unload {
		t.snapshot = routedFrame{}
		t.subscribers = nil
	}
	return true
}

// RestoreTree replaces only the discarded snapshot of the original tree.
// A committed suffix observed while cold becomes part of the new boundary.
func (s *Server) RestoreTree(id string, previous int64, view TreeView) error {
	snapshot, err := committedView(id, view.Seq, view)
	if err != nil {
		return err
	}
	value, ok := s.trees.Load(id)
	if !ok {
		return errors.New("localipc: missing tree generation")
	}
	t := value.(*tree)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.removed.Load() || t.head != previous || view.Seq < previous || t.snapshot.tail != nil {
		return errors.New("localipc: invalid cold tree boundary")
	}
	t.head, t.floor, t.snapshot = view.Seq, view.Seq, snapshot
	t.subscribers = make(map[subscription]struct{})
	return nil
}
