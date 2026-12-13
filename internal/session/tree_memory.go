package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"time"
)

type memoryTree struct {
	sem       chan struct{}
	head      treeHead
	lines     [][]byte
	inputs    map[TreeInputRef]string
	artifacts map[TreeArtifactRef]string
}

// NewMemoryTreeLog opens an independent tree store with no filesystem access.
func NewMemoryTreeLog() *TreeLog { return &TreeLog{lockTimeout: treeLockTimeout} }

func lockMemoryTree(ctx context.Context, tree *memoryTree, timeout time.Duration) error {
	if err := ioContextErr(ctx); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case tree.sem <- struct{}{}:
	case <-wait.Done():
		return context.Cause(wait)
	}
	if err := ioContextErr(wait); err != nil {
		<-tree.sem
		return err
	}
	return nil
}

func (l *TreeLog) appendMemory(ctx context.Context, id string, expected int64, typ string, payload json.RawMessage, in *TreeInput) (TreeEvent, error) {
	if in != nil && !in.ref.matches([]byte(in.text)) {
		return TreeEvent{}, ErrInvalidTreeInput
	}
	value, exists := l.memory.Load(id)
	if !exists {
		if expected != 0 {
			return TreeEvent{}, treeSeqConflict(id, expected, 0)
		}
		line, head, event, err := nextTreeCommit(treeHead{}, typ, payload)
		if err != nil {
			return TreeEvent{}, err
		}
		if err := ioContextErr(ctx); err != nil {
			return TreeEvent{}, err
		}
		first := &memoryTree{sem: make(chan struct{}, 1)}
		first.commit(line, head, in)
		value, exists = l.memory.LoadOrStore(id, first)
		if !exists {
			return event, nil
		}
	}

	tree := value.(*memoryTree)
	if err := lockMemoryTree(ctx, tree, l.lockTimeout); err != nil {
		return TreeEvent{}, err
	}
	defer func() { <-tree.sem }()
	// A delete may have detached this generation while the writer waited.
	if current, _ := l.memory.Load(id); current != tree {
		return TreeEvent{}, treeSeqConflict(id, expected, 0)
	}
	if expected != tree.head.Seq {
		return TreeEvent{}, treeSeqConflict(id, expected, tree.head.Seq)
	}
	line, head, event, err := nextTreeCommit(tree.head, typ, payload)
	if err != nil {
		return TreeEvent{}, err
	}
	if err := ioContextErr(ctx); err != nil {
		return TreeEvent{}, err
	}
	tree.commit(line, head, in)
	return event, nil
}

// The caller owns the unpublished tree or holds its lock. Lines and bodies
// are immutable after publication.
func (tree *memoryTree) commit(line []byte, head treeHead, in *TreeInput) {
	if in != nil {
		if tree.inputs == nil {
			tree.inputs = make(map[TreeInputRef]string)
		}
		tree.inputs[in.ref] = in.text
	}
	tree.lines = append(tree.lines, line)
	tree.head = head
}

func (l *TreeLog) readMemoryTreeInput(ctx context.Context, ref TreeInputRef) (string, error) {
	value, exists := l.memory.Load(ref.TreeID)
	if !exists {
		return "", errTreeInputRead
	}
	tree := value.(*memoryTree)
	if err := lockMemoryTree(ctx, tree, l.lockTimeout); err != nil {
		return "", err
	}
	text := tree.inputs[ref]
	<-tree.sem
	if !ref.matches([]byte(text)) {
		return "", errTreeInputRead
	}
	return text, nil
}

func (l *TreeLog) replayMemory(ctx context.Context, id string, after int64) (*TreeReplay, error) {
	value, exists := l.memory.Load(id)
	if !exists {
		return nil, fmt.Errorf("tree %q: %w", id, fs.ErrNotExist)
	}
	tree := value.(*memoryTree)
	if err := lockMemoryTree(ctx, tree, l.lockTimeout); err != nil {
		return nil, err
	}
	defer func() { <-tree.sem }()
	if err := checkTreeCursor(after, tree.head.Seq); err != nil {
		return nil, err
	}
	return &TreeReplay{id: id, head: tree.head, lines: tree.lines, after: after}, nil
}

func (l *TreeLog) scanMemoryTrees(ctx context.Context, matchFirst treeMatch, visit func(string, TreeEvent, error) error) error {
	var scanErr error
	l.memory.Range(func(key, value any) bool {
		id, tree := key.(string), value.(*memoryTree)
		if !treeIDPattern.MatchString(id) {
			return true
		}
		if err := lockMemoryTree(ctx, tree, l.lockTimeout); err != nil {
			scanErr = err
			return false
		}
		head := tree.head
		first, last := tree.lines[0], tree.lines[head.Seq-1]
		<-tree.sem

		event, matched, err := matchTreeFirst(id, first, matchFirst)
		if !matched {
			event = TreeEvent{}
		} else if err == nil && head.Seq > 1 {
			event, err = decodeTreeEvent(last, head.Seq)
			if err != nil {
				err = treeCorrupt(id, head.End-int64(len(last)), err)
			}
		}
		scanErr = visit(id, event, err)
		return scanErr == nil
	})
	return scanErr
}
