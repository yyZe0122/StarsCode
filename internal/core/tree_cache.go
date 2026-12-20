package core

import (
	"container/list"
	"context"
	"crypto/sha256"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

const (
	maxIdleTrees  = 32
	maxIdleBytes  = 10 << 20
	maxIdleReplay = 2 << 20
)

// Chain the unfiltered records in sequence order. This covers the original
// workspace, starts and confirmed boundary without keeping their contents.
type treeHistory struct {
	bytes int64
	proof [sha256.Size]byte
}

func (h *treeHistory) add(row session.TreeEvent) {
	h.bytes += 128 + int64(len(row.Payload))
	sum := sha256.New()
	sum.Write(h.proof[:])
	sum.Write([]byte(row.At))
	sum.Write([]byte(row.Type))
	sum.Write(row.Payload)
	sum.Sum(h.proof[:0])
}

type coldTree struct {
	head  int64
	proof [sha256.Size]byte
}

// A release gets a new list element. Reacquisition invalidates even a
// candidate already selected by the trimmer, without waiting for its lock.
type idleSlot struct {
	entry        *list.Element
	base, replay int64 // base == 0 while awaiting inspection
}

type idleTreeCache struct {
	pending, ready list.List
	bytes, replay  int64
	running        bool
}

func (c *Core) acquireTreeLocked(t *turnTree) {
	if t.idle.entry != nil {
		c.treeCache.remove(t)
	}
	t.refs++
}

func (q *idleTreeCache) remove(t *turnTree) {
	if t.idle.base == 0 {
		q.pending.Remove(t.idle.entry)
	} else {
		q.ready.Remove(t.idle.entry)
		q.bytes -= t.idle.base + t.idle.replay
		q.replay -= t.idle.replay
	}
	t.idle = idleSlot{}
}

// Only IPC can supply the generation check. A deleted or merely indexed ID
// cannot cause a disk read here. Hot subscribers need no host writer lock.
func (c *Core) pinSubscription(ctx context.Context, id string, removed func() bool) func() {
	c.mu.Lock()
	t := c.trees[id]
	if t == nil || c.closing || removed() {
		c.mu.Unlock()
		return nil
	}
	c.acquireTreeLocked(t)
	cold := t.cold != nil
	c.mu.Unlock()
	release := func() { c.releaseTree(t) }
	if cold {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(c.life, cancel)
		defer stop()
		if !t.mu.lockUntil(ctx) {
			release()
			return nil
		}
		defer t.mu.Unlock()
		if t.cold != nil && !removed() {
			_, err := c.syncTreeChecked(ctx, t, nil, func(s *treeState) error {
				w, err := c.historyWorkspace(s.workspace)
				if err != nil || !w.matches(s.workspace, s.workspaceID) {
					return errNotFound
				}
				return nil
			})
			if err != nil {
				release()
				return nil
			}
		}
	}
	return release
}

// A single short-lived worker processes final releases in order. Neither
// releasing a pin nor selecting a candidate waits for a tree or a reader.
func (c *Core) queueIdleLocked(t *turnTree) {
	q := c.treeCache
	t.idle.entry = q.pending.PushBack(t)
	if !q.running {
		q.running = true
		c.workers.Add(1)
		go c.trimIdleTrees()
	}
}

func (q *idleTreeCache) overBytes() bool {
	return q.bytes > maxIdleBytes || q.replay > maxIdleReplay
}

func (q *idleTreeCache) next() *list.Element {
	if q.overBytes() {
		for e := q.ready.Front(); e != nil; e = e.Next() {
			if e.Value.(*turnTree).idle.replay != 0 {
				return e
			}
		}
	}
	if q.bytes > maxIdleBytes || q.ready.Len() > maxIdleTrees {
		return q.ready.Front()
	}
	return q.pending.Front()
}

func (c *Core) trimIdleTrees() {
	defer c.workers.Done()
	q := c.treeCache
	for {
		c.mu.Lock()
		entry := q.next()
		if entry == nil || c.closing || c.life.Err() != nil {
			q.running = false
			c.mu.Unlock()
			return
		}
		t := entry.Value.(*turnTree)
		c.mu.Unlock()
		if !t.mu.lockUntil(c.life) {
			continue
		}
		if !t.recoverable() || !c.server.TrimIdleTree(t.id, t.state.view.Seq, func(snapshot, frames int64) (bool, bool) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if t.idle.entry != entry || q.next() != entry || c.trees[t.id] != t || t.refs != 0 || t.lease.Load() != nil {
				return false, false
			}
			return q.trim(t, snapshot, frames)
		}) {
			c.mu.Lock()
			if t.idle.entry == entry {
				q.remove(t)
			}
			c.mu.Unlock()
		}
		t.mu.Unlock()
	}
}

func (t *turnTree) recoverable() bool {
	s := t.state
	return t.seeded && t.problem == nil && t.lease.Load() == nil && s != nil && s.view.Seq > 0 &&
		s.active == "" && len(s.view.Pending) == 0 && len(s.pendingSteers) == 0 && !s.workflowBusy() &&
		(t.rewind == nil || t.rewind.head != s.view.Seq) &&
		(t.unverified == nil || t.unverified.BaseSeq != s.view.Seq)
}

// Called under the host tree, IPC tree and finally Core.mu. A single
// projection larger than the entire budget cannot displace other trees.
func (q *idleTreeCache) trim(t *turnTree, snapshot, frames int64) (clearWindow, unload bool) {
	s := t.state
	if t.idle.base == 0 {
		q.remove(t)
		t.rewind, t.unverified = nil, nil // recoverable excludes current authorizations
		base := s.history.bytes + snapshot
		if base <= maxIdleBytes {
			if t.graph != nil {
				frames += int64(len(t.graph.versions)-1) * s.history.bytes
			}
			t.idle = idleSlot{entry: q.ready.PushBack(t), base: base, replay: frames}
			q.bytes += base + frames
			q.replay += frames
			return false, false
		}
	} else if q.overBytes() && t.idle.replay != 0 {
		q.bytes -= t.idle.replay
		q.replay -= t.idle.replay
		t.idle.replay = 0
		if h := t.graph; h != nil && len(h.versions) > 1 {
			h.versions = []workflowSnapshot{h.versions[len(h.versions)-1]}
		}
		return true, false
	} else {
		q.remove(t)
	}
	t.cold = &coldTree{head: s.view.Seq, proof: s.history.proof}
	t.dropWorkflowHistory()
	t.state = nil
	return true, true
}
