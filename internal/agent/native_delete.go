package agent

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

// DeleteMemoryNative operates only on the existing ephemeral Engine's store.
func (e *Engine) DeleteMemoryNative(ctx context.Context, refs []session.NativeDeleteRef, check session.NativeWorkspaceCheck, removeTree func() error) error {
	return e.store.DeleteMemoryNative(ctx, refs, check, removeTree)
}
