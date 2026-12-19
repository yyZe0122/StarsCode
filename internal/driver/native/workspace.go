package native

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type SessionReader interface {
	GetSession(context.Context, string) (session.Session, error)
}

var ErrNotRoot = errors.New("not a private root session")
var ErrWorkspace = errors.New("private session belongs to a different workspace")

// Core owns the workspace identity and the tree lease. Never return private
// session contents to it, even if the requested ID identifies a child.
func ReadRoot(ctx context.Context, engine SessionReader, ref string, owns func(string) bool) error {
	root, err := engine.GetSession(ctx, ref)
	if err != nil {
		return err
	}
	if root.ID != ref || root.ParentID != "" {
		return ErrNotRoot
	}
	if !owns(root.Workspace) {
		return ErrWorkspace
	}
	return nil
}

func jsonTextBytes(text string) int {
	raw, _ := json.Marshal(text)
	return len(raw)
}

// The tree is the authorization ceiling. Only user images actually present
// in this Native backend's unsummarized history are required on continuation.
func ImageHistory(ctx context.Context, engine SessionReader, id string, authorized []providerapi.MediaRef) ([]providerapi.MediaRef, int, error) {
	reader, ok := engine.(interface {
		SessionRecords(context.Context, string) ([]session.Record, error)
	})
	if !ok {
		return nil, 0, driver.BindingMismatch
	}
	root, err := engine.GetSession(ctx, id)
	if err != nil {
		return nil, 0, driver.BindingMismatch
	}
	records, err := reader.SessionRecords(ctx, id)
	if err != nil {
		return nil, 0, driver.BindingMismatch
	}
	allowed := make(map[providerapi.MediaRef]int, len(authorized))
	for _, ref := range authorized {
		allowed[ref]++
	}
	var replay []providerapi.MediaRef
	size := jsonTextBytes(root.Summary)
	if root.SummaryReplay != nil {
		size += len(root.SummaryReplay.Data)
	}
	for _, record := range records {
		if record.ID <= root.SummaryThrough {
			continue
		}
		msg := record.Message
		// Count escaped content and opaque replay plus per-message and tool
		// framing, including protocols that repeat the tool name on results.
		raw, err := json.Marshal(msg)
		if err != nil {
			return nil, 0, driver.BindingMismatch
		}
		size += len(raw) + 256
		for _, call := range msg.ToolCalls {
			size += 256 + jsonTextBytes(call.Name) + jsonTextBytes(call.ID)
		}
		if msg.Role == providerapi.RoleUser {
			for _, ref := range msg.MediaRefs() {
				if allowed[ref] == 0 {
					return nil, 0, driver.BindingMismatch
				}
				allowed[ref]--
				replay = append(replay, ref)
			}
		}
	}
	return replay, size, nil
}

// Both snapshots observe the same registry publication. The hook cannot
// grant permission or turn an unsuccessful write into a successful one.
func WithCheckpoint(ctx context.Context, root, attempt tools.FileCheckpointHook) context.Context {
	if attempt == nil {
		return tools.WithFileCheckpoint(ctx, root)
	}
	return tools.WithFileCheckpoint(ctx, func(path string, existed bool, before, after []byte) func(bool) {
		a := root(path, existed, before, after)
		b := attempt(path, existed, before, after)
		return func(published bool) {
			if b != nil {
				b(published)
			}
			if a != nil {
				a(published)
			}
		}
	})
}
