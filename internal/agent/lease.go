package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (e *Engine) rootProgress(ctx context.Context, id, token string, s session.Session) (driver.ResumePoint, error) {
	if s.ID != id || s.ParentID != "" || s.Workspace != e.Workspace {
		return driver.ResumePoint{}, driver.BindingMismatch
	}
	last, err := e.store.TailWithLease(ctx, id, token)
	if err != nil {
		return driver.ResumePoint{}, err
	}
	if last.ID <= 0 || last.Message.Role != providerapi.RoleAssistant || len(last.Message.ToolCalls) != 0 {
		return driver.ResumePoint{}, errors.New("Native session has no final assistant message")
	}
	data, err := json.Marshal([]any{last, s.SummaryThrough, s.Summary, s.SummaryReplay})
	if err != nil {
		return driver.ResumePoint{}, err
	}
	return driver.ResumePoint{LastMessageID: last.ID, NativeSHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

func (e *Engine) acquireAndRecover(ctx context.Context, id string) (session.Session, string, func() error, error) {
	token, release, err := e.acquireSession(ctx, id)
	if err != nil {
		return session.Session{}, "", nil, err
	}
	s, err := e.store.Get(ctx, id)
	if err == nil {
		err = e.recoverToolResults(ctx, s, token)
	}
	if err != nil {
		return session.Session{}, "", nil, errors.Join(err, release())
	}
	return s, token, release, nil
}

// acquireSession holds the turn lock for the full operation, including provider requests.
func (e *Engine) acquireSession(ctx context.Context, id string) (string, func() error, error) {
	token, err := e.store.Acquire(ctx, id)
	if err != nil {
		return "", nil, err
	}
	return token, func() error {
		releaseCtx := ctx
		if run := lifetimeOf(ctx); run != nil && ctx.Err() != nil {
			releaseCtx = run.resultContext()
		}
		if err := e.store.Release(releaseCtx, id, token); err != nil {
			return fmt.Errorf("release session lease: %w", err)
		}
		return nil
	}, nil
}

// recoverToolResults runs under the turn lock before writing a new user input or summary.
func (e *Engine) recoverToolResults(ctx context.Context, s session.Session, token string) error {
	return e.recoverToolResultsFor(ctx, s, token, "")
}

func (e *Engine) recoverToolResultsFor(ctx context.Context, s session.Session, token string, lang promptlang.Language) error {
	calls, err := e.store.PendingTailToolCalls(ctx, s.ID, s.SummaryThrough)
	if err != nil {
		return fmt.Errorf("recover tool results: %w", err)
	}
	for _, call := range calls {
		if _, err := e.appendResult(ctx, s.ID, token, contextpack.UnknownToolResultFor(lang, call), providerapi.Usage{}); err != nil {
			return fmt.Errorf("recover tool result %q: %w", call.ID, err)
		}
	}
	return nil
}
