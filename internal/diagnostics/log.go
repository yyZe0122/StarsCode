package diagnostics

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ingressCapacity = 256
	liveCapacity    = 1024
)

var ErrUnavailable = errors.New("diagnostics_unavailable")

// The writer owns the store and its lock. A successful append accepts the
// entire line, including its LF.
type logStore interface {
	appendLine(seq Sequence, line []byte) error
	Close() error
}

// Log belongs to one Core generation. Ingress never takes the readers' lock.
type Log struct {
	ingress sync.Mutex
	queue   chan Record
	cutoff  <-chan struct{}
	dropped atomic.Uint64
	done    chan struct{}
	store   logStore

	mu      sync.Mutex
	head    Sequence
	floor   Sequence
	entries [liveCapacity]Entry
	changed chan struct{}
	failed  bool
}

// NewMemoryLog uses the live ring as its only history.
func NewMemoryLog() *Log { return newLog(0, nil) }

// Recovered entries remain in the store. Only new publications enter the ring.
func newLog(head Sequence, store logStore) *Log {
	l := &Log{
		queue: make(chan Record, ingressCapacity), done: make(chan struct{}), store: store,
		head: head, floor: head, changed: make(chan struct{}),
	}
	go l.write(l.queue, head)
	return l
}

// TryRecord reports admission, not publication. Only a full queue counts as a drop.
func (l *Log) TryRecord(level Level, op Operation, result Result, fields Fields) bool {
	record, err := NewRecord(level, op, result, fields)
	if err != nil {
		return false
	}
	l.ingress.Lock()
	defer l.ingress.Unlock()
	if l.queue == nil {
		return false
	}
	select {
	case l.queue <- record:
		return true
	default:
		l.dropped.Add(1)
		return false
	}
}

// Close stops admission and waits for the writer only until the Core cutoff.
// An in-flight append retains its lock until the writer can close the store.
func (l *Log) Close(ctx context.Context) {
	l.stop(ctx.Done())
	select {
	case <-l.done:
	case <-ctx.Done():
	}
}

func (l *Log) stop(cutoff <-chan struct{}) {
	l.ingress.Lock()
	defer l.ingress.Unlock()
	if l.queue != nil {
		l.cutoff = cutoff
		close(l.queue)
		l.queue = nil
	}
}

func (l *Log) write(queue <-chan Record, head Sequence) {
	defer close(l.done)
	defer func() { l.finish(l.store != nil && l.store.Close() != nil) }()
	for record := range queue {
		l.ingress.Lock()
		cutoff := l.cutoff
		l.ingress.Unlock()
		select {
		case <-cutoff:
			return
		default:
		}

		entry, err := record.Entry(int64(head)+1, time.Now())
		if err != nil || !l.publish(entry) {
			l.stop(nil)
			l.finish(true) // Wake readers before potentially blocking in Close.
			return
		}
		head = entry.Seq
	}
}

func (l *Log) publish(entry Entry) bool {
	if l.store != nil {
		line, err := entry.Line()
		if err != nil || l.store.appendLine(entry.Seq, line) != nil {
			return false
		}
	}
	l.mu.Lock()
	l.entries[entry.Seq%liveCapacity] = entry
	l.head = entry.Seq
	l.floor = max(l.floor, l.head-liveCapacity)
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
	return true
}

func (l *Log) finish(failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changed != nil {
		l.failed = failed
		close(l.changed)
		l.changed = nil
	}
}

// LiveView covers (Floor, Head] in the ring. Persistent history can extend
// further back. Changed closes on publication or termination and is nil after
// a clean shutdown. Readers share the signal and keep their own cursors.
type LiveView struct {
	Head           Sequence
	Floor          Sequence
	IngressDropped uint64
	Changed        <-chan struct{}
	Entry          Entry
}

// ReadLive takes one atomic view of the head, wakeup and requested entry.
// Pass zero for just the boundary. Outside the ring Entry.Seq is zero.
func (l *Log) ReadLive(seq Sequence) (LiveView, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return LiveView{}, ErrUnavailable
	}
	v := LiveView{Head: l.head, Floor: l.floor, IngressDropped: l.dropped.Load(), Changed: l.changed}
	if seq > l.floor && seq <= l.head {
		v.Entry = l.entries[seq%liveCapacity]
		v.Entry.Fields = v.Entry.Fields.clone()
	}
	return v, nil
}
