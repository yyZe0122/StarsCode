package acp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	maxMCPCalls = 256
	maxMCPBytes = 2 << 20
)

var (
	errMCPWrite      = errors.New("ACP task reply delivery unconfirmed")
	errMCPDispatch   = errors.New("ACP host task dispatch failed")
	errMCPUnresolved = errors.New("ACP prompt ended with pending host tasks")
)

type mcpCall struct {
	id      json.RawMessage
	key     string
	size    int
	group   uint64
	task    driver.TaskWork
	batch   *driver.TaskBatch
	models  *driver.ListModelsArguments
	invalid *rpcError
	cancel  context.CancelFunc
}

// Opening the queue requires a delivered prompt, including any handoff
// receipt. An ACP permission or form delays execution but not reception.
func (b *taskBridge) open(limit time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.openAt, b.limit = time.Now(), limit
}

func (b *taskBridge) barrier() {
	b.mu.Lock()
	b.group++
	b.mu.Unlock()
}

func (b *taskBridge) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *taskBridge) enqueue(id json.RawMessage, key string, fields map[string]json.RawMessage, received time.Time, size int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openAt.IsZero() || received.Before(b.openAt) || len(b.queue) >= maxMCPCalls || size > maxMCPBytes-b.bytes {
		b.group++
		return false
	}
	call := &mcpCall{id: id, key: key, size: size, group: b.group}
	name, _ := readString(fields["name"])
	for k := range fields {
		if k != "name" && k != "arguments" && k != "_meta" {
			name = ""
		}
	}
	var err error
	deadline := received.Add(driver.HostToolTimeout(name == "task" || name == "task_batch", b.limit))
	withdraw, cancel := context.WithCancel(context.Background())
	switch {
	case name == "task" && b.tools.TaskRegistered:
		call.task, err = driver.ParseHostedTask(fields["arguments"], false)
	case name == "task_batch" && b.tools.Allows(name):
		call.batch, err = driver.ParseTaskBatch(fields["arguments"], deadline, withdraw)
	case name == "list_models" && b.tools.ListModelsRegistered:
		raw := fields["arguments"]
		if raw == nil {
			raw = json.RawMessage("{}")
		}
		var args driver.ListModelsArguments
		args, err = driver.ParseListModelsArguments(raw)
		call.models = &args
	default:
		call.invalid = &rpcError{-32602, "Tool unavailable"}
	}
	if err != nil {
		call.invalid = &rpcError{-32602, "Invalid params"}
	}
	if !call.task.IndependentNew() {
		b.group++
	}
	call.task.Deadline = deadline
	call.task.Withdraw, call.cancel = withdraw, cancel
	b.queue = append(b.queue, call)
	b.bytes += size
	b.signal()
	return true
}

func (b *taskBridge) withdraw(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, call := range b.queue {
		if call.key == key {
			call.cancel()
			if i >= b.running {
				b.bytes -= call.size
				b.queue = slices.Delete(b.queue, i, i+1)
			}
			return
		}
	}
}

// Once a write starts, only the result of Write determines delivery. A
// concurrent EOF or end_turn cannot prove that it failed or succeeded.
func (b *taskBridge) unresolved() bool {
	for i, call := range b.queue {
		if !(i == 0 && b.writing) && call.task.Withdraw.Err() == nil {
			return true
		}
	}
	return false
}

func (b *taskBridge) disconnected(fault error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || b.fault != nil {
		return
	}
	if fault == nil && b.unresolved() {
		fault = ErrInterrupted
	}
	if fault != nil {
		b.fault = driver.Cancellation{At: time.Now(), Cause: fault}
		b.openAt = time.Time{}
		b.signal()
	}
}

func (b *taskBridge) seal() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.openAt = time.Time{}
	if b.fault != nil {
		return b.fault
	}
	if b.unresolved() {
		return errMCPUnresolved
	}
	return nil
}

// The busy prefix stays charged until each write has completed. Never
// wait to grow a batch, or extend it with calls that arrive after take.
func (b *taskBridge) take(allowed bool) ([]*mcpCall, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fault != nil || !allowed || len(b.queue) == 0 {
		return nil, b.fault
	}
	first := b.queue[0]
	b.running = 1
	if first.task.IndependentNew() {
		for _, call := range b.queue[1:] {
			if call.group != first.group || !call.task.IndependentNew() {
				break
			}
			b.running++
		}
	}
	return slices.Clone(b.queue[:b.running]), nil
}

type mcpResults struct {
	items []driver.TaskResult
	err   error
}

type mcpBatch struct {
	calls   []*mcpCall
	settled <-chan mcpResults
	items   []driver.TaskResult
	written <-chan error
}

func (batch *mcpBatch) start(ctx context.Context, calls []*mcpCall, host driver.MCPTaskHost) {
	done := make(chan mcpResults, 1)
	batch.calls, batch.settled = calls, done
	go func() {
		items, err := dispatchMCP(ctx, calls, host)
		done <- mcpResults{items, err}
	}()
}

func dispatchMCP(ctx context.Context, calls []*mcpCall, host driver.MCPTaskHost) ([]driver.TaskResult, error) {
	items := make([]driver.TaskResult, len(calls))
	var work []driver.TaskWork
	var indices []int
	for i, call := range calls {
		if call.invalid != nil || call.task.Withdraw.Err() != nil {
			continue
		}
		if call.batch != nil {
			out, err := call.batch.Dispatch(ctx, host)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errMCPDispatch
			}
			items[i] = out
			return items, nil
		}
		if !time.Now().Before(call.task.Deadline) {
			items[i].Err = context.DeadlineExceeded
			continue
		}
		if call.models != nil {
			query, cancel := context.WithCancel(ctx)
			stop := context.AfterFunc(call.task.Withdraw, cancel)
			items[i] = host.ModelPage(query, *call.models, call.task.Deadline)
			stop()
			cancel()
			return items, nil
		}
		work = append(work, call.task)
		indices = append(indices, i)
	}
	if len(work) == 0 || ctx.Err() != nil {
		return items, ctx.Err()
	}
	// Core owns admission and the single parent yield/resume. Each item's
	// deadline and withdrawal belong to its branch, never the shared ctx.
	results, err := host.DispatchTasks(ctx, work)
	if err != nil || len(results) != len(indices) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errMCPDispatch
	}
	for j, i := range indices {
		items[i] = results[j]
	}
	return items, nil
}

func (batch *mcpBatch) write(ctx context.Context, b *taskBridge) {
	done := make(chan error, 1)
	batch.written = done
	go func() {
		for i, call := range batch.calls {
			if err := b.writeCall(ctx, call, batch.items[i]); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
}

// At a prompt terminal, harvest a completion that is already known even
// if the common cleanup deadline has just elapsed.
func (batch *mcpBatch) wait(ctx context.Context) error {
	switch {
	case batch.settled != nil:
		select {
		case result := <-batch.settled:
			batch.settled = nil
			return result.err
		case <-ctx.Done():
			return ctx.Err()
		}
	case batch.written != nil:
		select {
		case err := <-batch.written:
			batch.written = nil
			return err
		case <-ctx.Done():
			select {
			case err := <-batch.written:
				batch.written = nil
				return err
			default:
				return errMCPWrite
			}
		}
	}
	return nil
}

func (b *taskBridge) writeCall(ctx context.Context, call *mcpCall, result driver.TaskResult) error {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	reply := mcpReply{Version: rpcVersion, ID: call.id, Error: call.invalid}
	if reply.Error == nil {
		reply.Result = b.response(result, call.id)
	}
	b.mu.Lock()
	if call.task.Withdraw.Err() == nil {
		if ctx.Err() != nil || b.fault != nil || b.openAt.IsZero() {
			b.mu.Unlock()
			return errMCPWrite
		}
		if reply.Error == nil && result.Batch == nil && !time.Now().Before(call.task.Deadline) {
			reply.Result = b.response(driver.TaskResult{Node: result.Node, Err: context.DeadlineExceeded}, call.id)
		}
		b.writing = true
		b.mu.Unlock()
		written := writeMCP(b.conn, reply)
		b.mu.Lock()
		b.writing = false
		if !written {
			b.mu.Unlock()
			b.disconnected(errMCPWrite)
			b.conn.Close()
			return errMCPWrite
		}
	}
	b.running--
	b.bytes -= call.size
	b.queue[0] = nil
	b.queue = b.queue[1:]
	b.mu.Unlock()
	return nil
}
