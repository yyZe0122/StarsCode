// Package mcp implements on-demand stdio and remote MCP clients.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

const maxRPCMessageBytes = 8 << 20

// DefaultInitializationTimeout covers startup and the initial MCP handshake.
const DefaultInitializationTimeout = 30 * time.Second

func initializationContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = DefaultInitializationTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

// ToolDesc is a tool advertised by tools/list.
type ToolDesc struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// Session is one connected MCP server. Both clients also expose CloseContext.
type Session interface {
	ListTools(ctx context.Context) ([]ToolDesc, error)
	CallTool(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error)
	Close() error
}

type closeState struct {
	started atomic.Bool

	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	cancel   context.CancelCauseFunc
	done     chan struct{}
	finished time.Time
	err      error
}

func (c *closeState) cleanupDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deadline
}

func (c *closeState) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished.IsZero() {
		c.timer.Stop()
		c.cancel(context.DeadlineExceeded)
	}
}

func (c *closeState) run(ctx context.Context, name string, cleanup func(context.Context) error) error {
	calledAt := time.Now()
	callerErr := ctx.Err()
	deadline := proctree.TeardownDeadline(ctx)
	if waitUntil, ok := ctx.Deadline(); ok && waitUntil.Before(deadline) {
		deadline = waitUntil
	}

	c.mu.Lock()
	if c.done == nil {
		c.deadline = deadline
		c.done = make(chan struct{})
		cleanupCtx, cancel := context.WithCancelCause(context.Background())
		c.cancel = cancel
		expire := func() { cancel(context.DeadlineExceeded) }
		remaining := time.Until(deadline)
		c.timer = time.AfterFunc(remaining, expire)
		if remaining <= 0 {
			expire()
		}
		c.started.Store(true)
		go func() {
			err := cleanup(cleanupCtx)
			finished := time.Now()
			c.mu.Lock()
			c.err, c.finished = err, finished
			c.timer.Stop()
			cancel(nil)
			close(c.done)
			c.mu.Unlock()
		}()
	} else if deadline.Before(c.deadline) && c.finished.IsZero() {
		c.deadline = deadline
		if remaining := time.Until(deadline); remaining > 0 {
			c.timer.Reset(remaining)
		} else {
			c.timer.Stop()
			c.cancel(context.DeadlineExceeded)
		}
	}
	c.mu.Unlock()

	// Callers keep their own wait budget so a later Close can collect the
	// result even when the shared cleanup deadline has already expired.
	select {
	case <-c.done:
		if callerErr != nil {
			return c.err
		}
	default:
		if callerErr != nil {
			return fmt.Errorf("mcp %s teardown incomplete: %w", name, callerErr)
		}
		limit, cancel := proctree.TeardownContext(ctx, deadline)
		defer cancel()
		stop := context.AfterFunc(ctx, func() {
			if ctx.Err() == context.DeadlineExceeded {
				c.expire()
			}
		})
		defer stop()
		var waitErr error
		select {
		case <-c.done:
		case <-ctx.Done():
			waitErr = ctx.Err()
		case <-limit.Done():
			waitErr = limit.Err()
		}
		if waitErr != nil {
			// The waiter can resume before its deadline callback runs.
			if waitErr == context.DeadlineExceeded {
				c.expire()
			}
			select {
			case <-c.done:
			default:
				return fmt.Errorf("mcp %s teardown incomplete: %w", name, waitErr)
			}
		}
	}
	// A deadline that expired during this call still applies if the cleanup
	// and the timer both became ready before this goroutine resumed.
	if waitUntil, ok := ctx.Deadline(); ok && waitUntil.Before(deadline) {
		deadline = waitUntil
	}
	if c.err == nil && c.finished.After(calledAt) && c.finished.After(deadline) {
		return fmt.Errorf("mcp %s teardown incomplete: %w", name, context.DeadlineExceeded)
	}
	return c.err
}

// parseToolList decodes a tools/list result into ToolDesc values.
func parseToolList(result struct {
	Tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
	} `json:"tools"`
}) []ToolDesc {
	out := make([]ToolDesc, 0, len(result.Tools))
	for _, tool := range result.Tools {
		schema := tool.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, ToolDesc{
			Name: tool.Name, Description: tool.Description, InputSchema: schema,
		})
	}
	return out
}

func callTool(ctx context.Context, call func(context.Context, string, any, any) error, name string, arguments json.RawMessage) (json.RawMessage, error) {
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	} else if !json.Valid(arguments) {
		return nil, errors.New("invalid tool arguments")
	}
	var result json.RawMessage
	if err := call(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func marshalRPCMessage(msg any) ([]byte, error) {
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(body) > maxRPCMessageBytes {
		return nil, errors.New("mcp message exceeds 8 MiB")
	}
	return body, nil
}

// Keep the envelope raw until the method's result type is known. In
// particular, tool arguments, results and schemas can contain arbitrary numbers.
type rpcMessage map[string]json.RawMessage

func validateNoDuplicateKeys(raw json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := walkNoDuplicateKeys(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data in mcp JSON value")
	}
	return nil
}

func walkNoDuplicateKeys(dec *json.Decoder, depth int) error {
	if depth > 1024 {
		return errors.New("mcp JSON nesting exceeds limit")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("invalid mcp JSON object key")
			}
			if _, exists := seen[key]; exists {
				return errors.New("duplicate mcp response field")
			}
			seen[key] = struct{}{}
			if err := walkNoDuplicateKeys(dec, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	case '[':
		for dec.More() {
			if err := walkNoDuplicateKeys(dec, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	return nil
}

func decodeRPCMessage(body []byte) (rpcMessage, error) {
	// Read only the envelope keys so a second ID or result cannot silently
	// replace the first. Each value remains a single untouched JSON payload,
	// while nested objects are checked for duplicate keys without altering numbers.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("mcp message must be a JSON object")
	}
	msg := make(rpcMessage)
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name := key.(string)
		if _, exists := msg[name]; exists {
			return nil, errors.New("duplicate mcp response field")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if err := validateNoDuplicateKeys(value); err != nil {
			return nil, err
		}
		msg[name] = value
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after mcp message")
	}
	return msg, nil
}

func (msg rpcMessage) id() (int64, bool) {
	raw := msg["id"]
	text := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return id, err == nil
}

func readRPCBody(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxRPCMessageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxRPCMessageBytes {
		return nil, errors.New("mcp response exceeds 8 MiB")
	}
	return body, nil
}

func decodeRPCResult(server, method string, msg rpcMessage, result any) error {
	value, hasResult := msg["result"]
	errObj, hasError := msg["error"]
	if hasResult == hasError || hasError && string(errObj) == "null" {
		return fmt.Errorf("mcp %s %s: response must contain either result or error", server, method)
	}
	if hasError {
		return fmt.Errorf("mcp %s %s: %s", server, method, errObj)
	}
	if string(value) == "null" {
		return fmt.Errorf("mcp %s %s: null result", server, method)
	}
	if value[0] != '{' {
		return fmt.Errorf("mcp %s %s: result must be a JSON object", server, method)
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(value, result)
}
