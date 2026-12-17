package localipc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxHistoryFrames = 64
	maxHistoryBytes  = 4 << 20
	maxLiveFrames    = 32
	maxLiveBytes     = 2 << 20
)

// Trees retain frames before their subscription ID is known. Charge their
// final size with the longest legal ID so every legal subscriber can use them.
var largestSubscriptionID = strings.Repeat("a", maxRequestID)

// TreeView is the host's projection after committing Seq to TreeID. The
// server retains encoded copies of its contents.
type TreeView struct {
	TreeID      string
	Seq         int64
	TreeState   []TreeNode
	PartialText []PartialText
	Pending     []Pending
}

type TreeNode struct {
	TaskID       string `json:"task_id"`
	ParentTaskID string `json:"parent_task_id"`
	State        string `json:"state"`
}

type PartialText struct {
	TaskID    string `json:"task_id"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type Pending struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	TaskID string `json:"task_id"`
}

// TreeEvent is a committed event with its originating tree ID. The ID is
// carried by the outer event object on the wire.
type TreeEvent struct {
	TreeID    string
	Seq       int64
	At        string
	Type      string
	Payload   json.RawMessage
	Candidate *CandidateNotice
}

type Event struct {
	SubscriptionID string
	Event          TreeEvent
}

type Snapshot struct {
	SubscriptionID string
	View           TreeView
}

func (Event) frameKind() string    { return "event" }
func (Snapshot) frameKind() string { return "snapshot" }

func (n *TreeNode) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{
		"task_id": &n.TaskID, "parent_task_id": &n.ParentTaskID, "state": &n.State,
	}, nil)
}

func (p *PartialText) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{
		"task_id": &p.TaskID, "text": &p.Text, "truncated": &p.Truncated,
	}, nil)
}

func (p *Pending) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{"kind": &p.Kind, "id": &p.ID, "task_id": &p.TaskID}, nil)
}

func validateView(v TreeView) error {
	if err := checkTreeID(v.TreeID); err != nil {
		return err
	}
	if v.Seq < 0 {
		return errors.New("localipc: negative view sequence")
	}
	for _, n := range v.TreeState {
		if !validLabel(n.TaskID) || !utf8.ValidString(n.ParentTaskID) || !validLabel(n.State) {
			return errors.New("localipc: invalid tree node")
		}
	}
	for _, p := range v.PartialText {
		if !validLabel(p.TaskID) || !utf8.ValidString(p.Text) {
			return errors.New("localipc: invalid partial text")
		}
	}
	for _, p := range v.Pending {
		if !validLabel(p.TaskID) || !validLabel(p.Kind) || !validLabel(p.ID) {
			return errors.New("localipc: invalid pending item")
		}
	}
	return nil
}

func validLabel(s string) bool { return s != "" && utf8.ValidString(s) }

func decodeSnapshot(o object) (Frame, error) {
	var s Snapshot
	err := o.decode(map[string]any{
		"subscription_id": &s.SubscriptionID, "tree_id": &s.View.TreeID,
		"snapshot_seq": (*wireSequence)(&s.View.Seq), "tree_state": &s.View.TreeState,
		"partial_text": &s.View.PartialText, "pending": &s.View.Pending,
	}, nil)
	if err != nil {
		return nil, err
	}
	if !validRequestID(s.SubscriptionID) {
		return nil, errors.New("localipc: invalid subscription_id")
	}
	if err := validateView(s.View); err != nil {
		return nil, err
	}
	return s, nil
}

func decodeEvent(o object) (Frame, error) {
	var e Event
	var raw json.RawMessage
	if err := o.decode(map[string]any{
		"subscription_id": &e.SubscriptionID, "tree_id": &e.Event.TreeID, "event": &raw,
	}, nil); err != nil {
		return nil, err
	}
	if !validRequestID(e.SubscriptionID) {
		return nil, errors.New("localipc: invalid subscription_id")
	}
	event, err := parseObject(raw)
	if err != nil {
		return nil, err
	}
	e.Event.Payload = event["payload"] // payload is the only nullable field
	if e.Event.Payload == nil {
		return nil, errors.New("localipc: missing field \"payload\"")
	}
	delete(event, "payload")
	if err := event.decode(map[string]any{
		"seq": (*wireSequence)(&e.Event.Seq), "at": &e.Event.At, "type": &e.Event.Type,
	}, map[string]any{"candidate": &e.Event.Candidate}); err != nil {
		return nil, err
	}
	if err := validateEvent(e.Event); err != nil {
		return nil, err
	}
	return e, nil
}

// The decoder checks the complete frame. Outbound events check the raw
// payload separately before interpolating it into the envelope.
func validateEvent(e TreeEvent) error {
	if err := checkTreeID(e.TreeID); err != nil {
		return err
	}
	if e.Seq <= 0 || !validTimestamp(e.At) || !validLabel(e.Type) {
		return errors.New("localipc: invalid event sequence, timestamp or type")
	}
	switch e.Type {
	case "model.called", "model.measured", "backend.progress", "backend.baseline", "context.changed", "context.recall", "context.received", "handoff.compacted":
		o, err := parseObject(e.Payload)
		if err != nil || len(o) != 0 || e.Candidate != nil {
			return errSharedContext
		}
	}
	if e.Type == "steer.queued" || e.Type == "steer.state" {
		var run, id string
		o, err := parseObject(e.Payload)
		if err != nil || o.decode(map[string]any{"run_id": &run, "steer_id": &id}, nil) != nil || !hexIDPattern.MatchString(run) || !validRequestID(id) {
			return errSteering
		}
	}
	return e.validateCandidate()
}

// Consume only the optional sibling diagnostic. The candidate and task-start
// validators still require their own exact fields and control reasons.
func (e TreeEvent) takeFailure(payload object) error {
	var event object
	switch e.Type {
	case "task.state", "run.finished":
		if payload == nil {
			return errors.New("localipc: invalid terminal payload")
		}
	case "driver.event":
		var err error
		event, err = parseObject(payload["event"])
		if err != nil || event["failure"] != nil {
			return errors.New("localipc: invalid driver event")
		}
		var kind string
		_ = json.Unmarshal(event["type"], &kind)
		if kind == driver.EventContextUsage {
			var usage driver.ContextUsage
			var binding wireSequence
			var run string
			if e.Candidate != nil || len(payload) != 3 || len(event) != 2 ||
				payload.take("run_id", &run) != nil || !hexIDPattern.MatchString(run) ||
				payload.take("binding_seq", &binding) != nil || binding <= 0 || int64(binding) >= e.Seq ||
				event.take("context_usage", &usage) != nil {
				return errors.New("localipc: invalid context snapshot")
			}
		} else if payload["binding_seq"] != nil || event["context_usage"] != nil {
			return errors.New("localipc: unexpected context fields")
		}
	}
	if _, present := payload["failure"]; !present {
		return nil
	}
	var f providerapi.Failure
	var state string
	if payload.take("failure", &f) != nil {
		return errors.New("localipc: invalid event failure")
	}
	switch e.Type {
	case "run.finished", "task.state":
		_ = json.Unmarshal(payload["state"], &state)
	case "driver.event":
		var kind string
		if json.Unmarshal(event["type"], &kind) == nil && kind == "task_end" {
			_ = json.Unmarshal(event["state"], &state)
		}
	}
	if state != "failed" {
		return errors.New("localipc: failure requires a failed terminal")
	}
	return nil
}

// A routed frame is immutable. Its subscription ID goes between the prefix
// and tail, which allows the history and all subscribers to share the tail.
type routedFrame struct {
	prefix string
	tail   []byte
}

func (f routedFrame) size(id string) int {
	return frameHeaderSize + len(f.prefix) + len(id) + len(f.tail)
}

func (f routedFrame) bytes(id string) []byte {
	size := f.size(id)
	raw := make([]byte, frameHeaderSize, size)
	binary.BigEndian.PutUint32(raw, uint32(size-frameHeaderSize))
	raw = append(raw, f.prefix...)
	raw = append(raw, id...)
	return append(raw, f.tail...)
}

func (f routedFrame) checkedBytes(id string) ([]byte, error) {
	if !validRequestID(id) {
		return nil, errors.New("localipc: invalid subscription_id")
	}
	if f.size(id)-frameHeaderSize > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	raw := f.bytes(id)
	if err := validatePayload(raw[frameHeaderSize:]); err != nil {
		return nil, err
	}
	return raw, nil
}

func prepareEvent(event TreeEvent) (routedFrame, error) {
	if err := validatePayload(event.Payload); err != nil {
		return routedFrame{}, err
	}
	if err := validateEvent(event); err != nil {
		return routedFrame{}, err
	}
	return encodeEvent(event)
}

func encodeEvent(event TreeEvent) (routedFrame, error) {
	meta, err := json.Marshal(struct {
		Seq  int64  `json:"seq,string"`
		At   string `json:"at"`
		Type string `json:"type"`
	}{event.Seq, event.At, event.Type})
	if err != nil {
		return routedFrame{}, err
	}
	tail := []byte(`","tree_id":"` + event.TreeID + `","event":`)
	tail = append(tail, meta[:len(meta)-1]...)
	tail = append(tail, `,"payload":`...)
	tail = append(tail, event.Payload...)
	if event.Candidate != nil {
		raw, err := json.Marshal(event.Candidate)
		if err != nil {
			return routedFrame{}, err
		}
		tail = append(tail, `,"candidate":`...)
		tail = append(tail, raw...)
	}
	tail = append(tail, '}', '}')
	frame := routedFrame{prefix: `{"kind":"event","subscription_id":"`, tail: tail}
	if event.Candidate != nil && frame.size(largestSubscriptionID) > MaxPayloadBytes {
		return routedFrame{}, ErrFrameSize
	}
	return frame, nil
}

// Keep one slot per sequence, and charge both encodings only when distinct.
// A connection queues just the immutable frame selected by its own handshake.
type treeFrames struct {
	base, candidates routedFrame
}

func (f treeFrames) size() int {
	size := f.base.size(largestSubscriptionID)
	if f.candidates.tail != nil {
		size += f.candidates.size(largestSubscriptionID)
	}
	return size
}

func (f treeFrames) forConn(c *serverConn) routedFrame {
	if f.candidates.tail != nil && c.profileCandidates && slices.Contains(c.capabilities, "tree") {
		return f.candidates
	}
	return f.base
}

func prepareSnapshot(view TreeView) (routedFrame, error) {
	if err := validateView(view); err != nil {
		return routedFrame{}, err
	}
	if view.TreeState == nil {
		view.TreeState = []TreeNode{}
	}
	if view.PartialText == nil {
		view.PartialText = []PartialText{}
	}
	if view.Pending == nil {
		view.Pending = []Pending{}
	}
	body, err := json.Marshal(struct {
		TreeID      string        `json:"tree_id"`
		Seq         int64         `json:"snapshot_seq,string"`
		TreeState   []TreeNode    `json:"tree_state"`
		PartialText []PartialText `json:"partial_text"`
		Pending     []Pending     `json:"pending"`
	}{view.TreeID, view.Seq, view.TreeState, view.PartialText, view.Pending})
	if err != nil {
		return routedFrame{}, err
	}
	tail := append([]byte{'"', ','}, body[1:]...)
	return routedFrame{prefix: `{"kind":"snapshot","subscription_id":"`, tail: tail}, nil
}

type tree struct {
	mu          sync.Mutex
	removed     atomic.Bool // set under mu, also read when reclaiming outbox space
	head        int64
	floor       int64
	snapshot    routedFrame
	history     []treeFrames
	historySize int
	subscribers map[subscription]struct{}
}

type subscription struct {
	conn *serverConn
	id   string
}

// Seed establishes the committed boundary of a new tree.
func (s *Server) Seed(treeID string, headSeq int64, view TreeView) error {
	snapshot, err := committedView(treeID, headSeq, view)
	if err != nil {
		return err
	}
	t := &tree{head: headSeq, floor: headSeq, snapshot: snapshot, subscribers: make(map[subscription]struct{})}
	if _, exists := s.trees.LoadOrStore(treeID, t); exists {
		return errors.New("localipc: tree already seeded")
	}
	return nil
}

// InvalidateTree serializes a storage move with publication, subscription and
// the start of each stream frame. The host holds its tree lock across this call
// and excludes Seed even for a cold tree, where there is no IPC state to lock.
// Once moved, the host must also discard its cached state, even on error.
func (s *Server) InvalidateTree(treeID string, move func() (moved bool, err error)) (bool, error) {
	value, ok := s.trees.Load(treeID)
	if !ok {
		return move()
	}
	t := value.(*tree)
	t.mu.Lock()
	defer t.mu.Unlock()
	moved, err := move()
	if moved {
		t.removed.Store(true)
		s.trees.CompareAndDelete(treeID, t)
		t.head, t.floor = 0, 0
		t.snapshot = routedFrame{}
		t.history, t.historySize = nil, 0
		for sub := range t.subscribers {
			sub.conn.mu.Lock()
			sub.conn.discardRemovedLocked()
			sub.conn.mu.Unlock()
		}
		t.subscribers = nil
	}
	return moved, err
}

func committedView(treeID string, seq int64, view TreeView) (routedFrame, error) {
	if view.TreeID != treeID || view.Seq != seq {
		return routedFrame{}, errors.New("localipc: view does not match the published tree and sequence")
	}
	snapshot, err := prepareSnapshot(view)
	if err != nil {
		return routedFrame{}, err
	}
	if _, err := snapshot.checkedBytes(largestSubscriptionID); err != nil {
		return routedFrame{}, err
	}
	return snapshot, nil
}

// Publish accepts a committed event and its matching projection. A rejected
// publication leaves the previous boundary and all subscriptions intact.
func (s *Server) Publish(treeID string, event TreeEvent, view TreeView) error {
	if event.TreeID != treeID {
		return errors.New("localipc: event does not belong to the published tree")
	}
	if event.Type == CandidateSwitched && event.Candidate == nil {
		return errCandidate
	}
	value, ok := s.trees.Load(treeID)
	if !ok {
		return errors.New("localipc: tree not seeded")
	}
	snapshot, err := committedView(treeID, event.Seq, view)
	if err != nil {
		return err
	}
	frame, err := prepareEvent(event)
	if err != nil {
		return err
	}
	if _, err := frame.checkedBytes(largestSubscriptionID); err != nil {
		return err
	}
	frames := treeFrames{base: frame}
	if event.Candidate != nil {
		frames.candidates = frame
		event.Candidate = nil
		// Both encodings use the same validated public payload.
		frames.base, err = encodeEvent(event)
		if err != nil {
			return err
		}
	}

	t := value.(*tree)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.removed.Load() {
		return errors.New("localipc: tree not seeded")
	}
	if t.head == math.MaxInt64 || event.Seq != t.head+1 {
		return errors.New("localipc: event is not the next tree sequence")
	}
	t.head = event.Seq
	t.snapshot = snapshot
	t.history = append(t.history, frames)
	t.historySize += frames.size()
	for len(t.history) > maxHistoryFrames || t.historySize > maxHistoryBytes {
		t.historySize -= t.history[0].size()
		t.history[0] = treeFrames{}
		t.history = t.history[1:]
		t.floor++
	}
	for sub := range t.subscribers {
		if !sub.conn.enqueueLive(t, sub.id, frames.forConn(sub.conn)) {
			delete(t.subscribers, sub)
		}
	}
	return nil
}

func (c *serverConn) subscribe(id string, params SubscribeParams) []byte {
	value, ok := c.server.trees.Load(params.TreeID)
	if !ok {
		return c.reply(errorReply(id, "tree_not_found"))
	}
	t := value.(*tree)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.removed.Load() {
		return c.reply(errorReply(id, "tree_not_found"))
	}
	if params.AfterSeq > t.head {
		return c.reply(errorReply(id, "cursor_ahead"))
	}

	mode := "replay"
	var prefix []routedFrame
	if params.AfterSeq < t.floor {
		mode = "snapshot"
		prefix = []routedFrame{t.snapshot}
	} else {
		for _, frames := range t.history[params.AfterSeq-t.floor:] {
			prefix = append(prefix, frames.forConn(c))
		}
	}
	result := fixedFrame(Result{RequestID: id, Value: SubscribeResult{Mode: mode, HeadSeq: t.head}})
	if c.enqueueControl(outbound{reply: result, tree: t, id: id, prefix: prefix}) {
		t.subscribers[subscription{conn: c, id: id}] = struct{}{}
		c.subscriptions[id] = t
	}
	return result
}

func (c *serverConn) unsubscribe(id string) {
	t, ok := c.subscriptions[id]
	if !ok {
		return
	}
	t.mu.Lock()
	delete(t.subscribers, subscription{conn: c, id: id})
	t.mu.Unlock()
	delete(c.subscriptions, id)
}

// Cursor tracks the last sequence the caller successfully applied. Reconnect
// with a fresh subscription ID and LastApplied as after_seq.
type Cursor struct {
	id               string
	treeID           string
	applied          int64
	eventFloor       int64 // exclusive start of the contiguous event stream
	runStart         int64 // when the current run's admission was observed
	candidates       map[string]candidateChain
	boundary         SubscribeResult
	ready            bool
	awaitingSnapshot bool
}

func NewCursor(subscriptionID, treeID string, afterSeq int64) (*Cursor, error) {
	if !validRequestID(subscriptionID) || !hexIDPattern.MatchString(treeID) || afterSeq < 0 {
		return nil, errors.New("localipc: invalid subscription cursor")
	}
	return &Cursor{id: subscriptionID, treeID: treeID, applied: afterSeq, eventFloor: afterSeq}, nil
}

func (c *Cursor) LastApplied() int64 { return c.applied }

// Apply accepts a frame returned by Client.Read. Only snapshot and event
// frames invoke apply, and only a successful call advances the cursor.
func (c *Cursor) Apply(frame Frame, apply func(Frame) error) error {
	var seq int64
	var task string
	var chain candidateChain
	switch f := frame.(type) {
	case Error:
		if f.RequestID == c.id {
			return f
		}
		return errors.New("localipc: reply belongs to a different subscription")
	case Result:
		return c.acceptBoundary(f)
	case Snapshot:
		if !c.ready || !c.awaitingSnapshot || f.SubscriptionID != c.id ||
			f.View.TreeID != c.treeID || f.View.Seq != c.boundary.HeadSeq {
			return errors.New("localipc: snapshot does not match subscription boundary")
		}
		seq = f.View.Seq
	case Event:
		if !c.ready || c.awaitingSnapshot || f.SubscriptionID != c.id || f.Event.TreeID != c.treeID ||
			f.Event.Seq <= 0 || c.boundary.Mode == "snapshot" && f.Event.Seq <= c.eventFloor {
			return errors.New("localipc: event does not match the next subscription sequence")
		}
		seq = f.Event.Seq
		if seq <= c.applied {
			return nil // Acknowledge retransmission without repeating its effects.
		}
		if c.applied == math.MaxInt64 || seq != c.applied+1 {
			return errors.New("localipc: event does not match the next subscription sequence")
		}
		if n := f.Event.Candidate; n != nil || f.Event.Type == "task.admitted" {
			var owner struct {
				Run   string `json:"run_id"`
				Task  string `json:"task_id"`
				Event struct {
					Task string `json:"task_id"`
				} `json:"event"`
			}
			if json.Unmarshal(f.Event.Payload, &owner) != nil {
				return errCandidate
			}
			task = c.treeID
			switch f.Event.Type {
			case "driver.event":
				task = owner.Event.Task
			case CandidateSwitched, "task.admitted":
				task = owner.Task
			}
			prior, known := c.candidates[task]
			if task != c.treeID && !known && len(c.candidates) >= maxRootViewNodes {
				return errCandidate
			}
			// An admission without the extension also supersedes this task's
			// previous invocation. Its old prefix cannot be resumed.
			if n != nil {
				chain = prior
				if n.AdmissionSeq < c.runStart || known && prior.last == nil && n.AdmissionSeq != seq ||
					!chain.accept(owner.Run, seq, n, c.eventFloor+1) {
					return errCandidate
				}
			}
		}
	default:
		return errors.New("localipc: expected a subscription frame")
	}
	if err := apply(frame); err != nil {
		return err
	}
	if c.awaitingSnapshot {
		c.eventFloor = seq
	}
	if f, ok := frame.(Event); ok && f.Event.Type == "run.started" {
		clear(c.candidates)
		c.runStart = seq
	}
	if task != "" {
		if c.candidates == nil {
			c.candidates = make(map[string]candidateChain)
		}
		c.candidates[task] = chain
	}
	c.applied = seq
	c.awaitingSnapshot = false
	return nil
}

func (c *Cursor) acceptBoundary(f Result) error {
	value, ok := f.Value.(SubscribeResult)
	if !ok || f.RequestID != c.id {
		return errors.New("localipc: expected a subscription result")
	}
	if c.ready {
		if value != c.boundary {
			return errors.New("localipc: subscription boundary changed")
		}
		return nil
	}
	if value.HeadSeq < c.applied || (value.Mode == "snapshot" && value.HeadSeq == c.applied) ||
		(value.Mode != "replay" && value.Mode != "snapshot") {
		return errors.New("localipc: invalid subscription boundary")
	}
	c.boundary = value
	c.ready = true
	c.awaitingSnapshot = value.Mode == "snapshot"
	return nil
}
