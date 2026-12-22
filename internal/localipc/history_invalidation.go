package localipc

import (
	"context"
	"slices"
)

type historyReply struct {
	head        int64 // Private excerpts must also be current at send admission.
	id          string
	tree        *tree
	removedCode string
}

type historyReplyKey struct{}

// BindHistoryTree pins the generation used by this IPC read. Core calls it
// under its tree lock after any cold Seed, before releasing the lock for I/O.
// Direct host calls have no pending IPC reply.
func (s *Server) BindHistoryTree(ctx context.Context, treeID string) bool {
	h, ok := ctx.Value(historyReplyKey{}).(*historyReply)
	if !ok {
		return true
	}
	value, ok := s.trees.Load(treeID)
	if ok && h.tree == nil {
		h.tree = value.(*tree)
	}
	return ok && h.tree == value
}

func (c *serverConn) readHistory(ctx context.Context, id, treeID string, run func(context.Context) (any, error)) {
	c.readTreeReply(ctx, id, treeID, "not_found", run)
}

func (c *serverConn) readTreeReply(ctx context.Context, id, treeID, removedCode string, run func(context.Context) (any, error)) {
	c.readProjection(ctx, id, treeID, removedCode, func(ctx context.Context, h *historyReply) (any, error) {
		value, err := run(ctx)
		switch page := value.(type) {
		case ReadSharedContextResult:
			h.head = page.SharedContext.HeadSeq
			h.removedCode = "head_conflict"
		case ReadTaskNotebookResult:
			h.head = page.TaskNotebook.HeadSeq
			h.removedCode = "head_conflict"
		}
		// Standalone history hosts may have no trees. A server that can
		// delete must have a binding even on a read-only connection.
		if err == nil && h.tree == nil && slices.Contains(c.server.capabilities, GroupCore) {
			return nil, CommandError(removedCode)
		}
		return value, err
	})
}

func (c *serverConn) readProjection(ctx context.Context, id, treeID, removedCode string, run func(context.Context, *historyReply) (any, error)) {
	h := &historyReply{id: id, removedCode: removedCode}
	ctx = context.WithValue(ctx, historyReplyKey{}, h)
	c.readReply(id, h, false, func() (any, error) {
		// A host with pre-seeded trees can use the original generation
		// directly. Never look up a replacement after the host returns.
		c.server.BindHistoryTree(ctx, treeID)
		return run(ctx, h)
	})
}
