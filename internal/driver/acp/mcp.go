package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/version"
)

type taskBridge struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	tools  driver.HostTools
	key    *atomic.Pointer[string]
	lang   promptlang.Language
	calls  chan *mcpCall
	live   atomic.Bool
}

func (b *taskBridge) ready(opts driver.TurnOptions) bool {
	parent := opts.Tasks.Parent
	return b.tools.Ready(opts) && parent.TreeID != "" && parent.TaskID != "" && parent.RunID != "" && parent.Seq > 0 &&
		!opts.Tasks.WorkflowStar && !opts.WorkflowPlanet
}

func (b *taskBridge) close() {
	b.live.Store(false)
	b.cancel()
	<-b.done
	b.key.Store(nil)
}

type mcpCall struct {
	id     json.RawMessage
	key    string
	ctx    context.Context
	cancel context.CancelFunc
	task   driver.TaskWork
	models *driver.ListModelsArguments
	done   chan driver.TaskResult
}

type mcpReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func writeMCP(conn net.Conn, reply mcpReply) bool {
	line, err := encodeFrame(reply, maxProtocolLine)
	if err != nil {
		return false
	}
	n, err := conn.Write(line)
	return err == nil && n == len(line)
}

func (b *taskBridge) definitions() []map[string]any {
	var tools []map[string]any
	for _, name := range []string{"task", "list_models"} {
		if b.tools.Allows(name) {
			desc, schema := driver.HostToolText(b.lang, name, false)
			tools = append(tools, map[string]any{"name": name, "description": desc, "inputSchema": json.RawMessage(schema)})
		}
	}
	return tools
}

// The reader never calls the host. It keeps ping and cancellation responsive
// while a child owns the scheduler slot. Only one dispatch can own it at once.
func (b *taskBridge) serve(conn net.Conn) {
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	messages := make(chan rpcMessage)
	go func() {
		defer close(messages)
		r := bufio.NewReaderSize(conn, maxProtocolLine)
		for {
			line, err := r.ReadSlice('\n')
			if err != nil {
				return
			}
			msg, ok := decodePeerMessage(line, b.key.Load())
			if !ok || msg.method == "" || msg.badParams {
				return
			}
			select {
			case messages <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	seen := make(inboundRPCIDs)
	var initialized, ready bool
	var call *mcpCall
	var offer chan *mcpCall
	var done <-chan driver.TaskResult
	for {
		select {
		case <-ctx.Done():
			return
		case offer <- call:
			offer = nil
			done = call.done
		case result := <-done:
			call.cancel()
			if !writeMCP(conn, mcpReply{Version: rpcVersion, ID: call.id, Result: b.response(result)}) {
				return
			}
			call, done = nil, nil
		case m, ok := <-messages:
			if !ok {
				return
			}
			fields, valid := decodeObject(m.params)
			if m.id == nil {
				switch m.method {
				case "notifications/initialized":
					ready = initialized
				case "notifications/cancelled":
					if call != nil && valid {
						request := rpcMessage{id: fields["requestId"]}
						if !hasToken(request.id, '"') {
							var err error
							request.numberID, err = strconv.ParseInt(string(request.id), 10, 64)
							if err != nil {
								continue
							}
						}
						key, ok := inboundRPCKey(request)
						if ok && key == call.key {
							call.cancel()
							if offer != nil {
								offer, call = nil, nil
							}
						}
					}
				}
				continue
			}
			key, validID := inboundRPCKey(m)
			if !validID || len(key) > 256 || string(m.id) == "null" || len(seen) >= 4096 || !seen.claim(m) {
				return
			}
			reply := mcpReply{Version: rpcVersion, ID: m.id}
			switch m.method {
			case "initialize":
				protocol, ok := readString(fields["protocolVersion"])
				if !ok || protocol == "" || initialized {
					return
				}
				switch protocol {
				case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				default:
					protocol = "2025-11-25"
				}
				initialized = true
				reply.Result = map[string]any{"protocolVersion": protocol, "serverInfo": map[string]string{"name": "starscode", "version": version.Version},
					"capabilities": map[string]any{"tools": struct{}{}}}
			case "ping":
				reply.Result = struct{}{}
			case "tools/list":
				if !ready {
					return
				}
				reply.Result = map[string]any{"tools": b.definitions()}
			case "tools/call":
				name, _ := readString(fields["name"])
				for key := range fields {
					if key != "name" && key != "arguments" && key != "_meta" {
						name = ""
					}
				}
				if !ready || !b.live.Load() || call != nil || !b.tools.Allows(name) || (name != "task" && name != "list_models") {
					reply.Error = &rpcError{-32602, "Tool unavailable"}
					break
				}
				next := &mcpCall{id: m.id, key: key, done: make(chan driver.TaskResult, 1)}
				var err error
				if name == "task" {
					next.task, err = driver.ParseHostedTask(fields["arguments"], false)
				} else {
					var args driver.ListModelsArguments
					if fields["arguments"] == nil {
						fields["arguments"] = json.RawMessage("{}")
					}
					args, err = driver.ParseListModelsArguments(fields["arguments"])
					next.models = &args
				}
				if err != nil {
					reply.Error = &rpcError{-32602, "Invalid params"}
					break
				}
				next.ctx, next.cancel = context.WithCancel(ctx)
				call, offer = next, b.calls
				continue
			default:
				reply.Error = &rpcError{methodNotFound, "Method not found"}
			}
			if !writeMCP(conn, reply) {
				return
			}
		}
	}
}

// The prompt receiver admits calls only after delivery and outside a pending
// approval. Parent identity, permission intersection, depth, node count,
// child approvals and scheduler slot ownership stay in Core's TaskHooks.
func (b *taskBridge) start(ctx context.Context, call *mcpCall, hooks driver.TaskHooks) <-chan driver.TaskResult {
	timeout := 10 * time.Minute
	if hooks.ToolTimeout > 0 {
		timeout = min(timeout, hooks.ToolTimeout)
	}
	call.task.Deadline = time.Now().Add(timeout)
	settled := make(chan driver.TaskResult, 1)
	go func(host driver.MCPTaskHost) {
		stop := context.AfterFunc(ctx, call.cancel)
		defer stop()
		var result driver.TaskResult
		switch {
		case ctx.Err() != nil || call.ctx.Err() != nil:
			result.Err = context.Canceled
		case call.models != nil:
			result = host.ModelPage(call.ctx, *call.models, call.task.Deadline)
		default:
			// Once Core admits a child, its lifetime belongs to the parent
			// call. On relay loss or peer cancellation, revoke that parent
			// too, so a pending child approval cannot outlive its caller.
			stopCancel := context.AfterFunc(call.ctx, func() {
				if b.ctx.Err() == nil && ctx.Err() == nil && hooks.Cancel != nil {
					hooks.Cancel(driver.Cancellation{At: time.Now(), Cause: ErrInterrupted})
				}
			})
			var err error
			result, err = host.DispatchTask(call.ctx, call.task)
			stopCancel()
			if err != nil {
				result.Err = err
				if call.ctx.Err() == nil && hooks.Cancel != nil {
					hooks.Cancel(driver.Cancellation{At: time.Now(), Cause: err})
				}
			}
		}
		settled <- result
	}(hooks)
	return settled
}

func (b *taskBridge) response(result driver.TaskResult) any {
	out := result.ForToolIn(b.lang)
	text := out.Models
	if text == "" || out.Err != nil {
		s := out.Text
		if len(s) > 10000 {
			end := 10000
			for !utf8.RuneStart(s[end]) {
				end--
			}
			s = s[:end]
		}
		data := map[string]string{"result": s}
		out.Node.AddReceipt(data)
		if out.Err != nil {
			var code driver.SelectionError
			switch {
			case errors.As(out.Err, &code):
				data["error"] = string(code)
			case errors.Is(out.Err, context.Canceled):
				data["error"] = "cancelled"
			case errors.Is(out.Err, context.DeadlineExceeded):
				data["error"] = "deadline_exceeded"
			default:
				data["error"] = "task_failed"
			}
		}
		raw, _ := json.Marshal(data)
		text = string(raw)
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": out.Err != nil}
}
