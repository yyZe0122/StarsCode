package agent

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

// MemorySessions belongs to one ephemeral Core and survives Engine changes.
// The private Store is never exposed to the host.
type MemorySessions struct{ store *session.Store }

func NewMemorySessions() *MemorySessions { return &MemorySessions{session.NewMemory()} }
func (m *MemorySessions) Close() error   { return m.store.Close() }

func (m *MemorySessions) DeleteMemoryNative(ctx context.Context, refs []session.NativeDeleteRef, check session.NativeWorkspaceCheck, removeTree func() error) error {
	return m.store.DeleteMemoryNative(ctx, refs, check, removeTree)
}

// DeleteMemoryNative operates only on the existing ephemeral Engine's store.
func (e *Engine) DeleteMemoryNative(ctx context.Context, refs []session.NativeDeleteRef, check session.NativeWorkspaceCheck, removeTree func() error) error {
	return e.store.DeleteMemoryNative(ctx, refs, check, removeTree)
}
