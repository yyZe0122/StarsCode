package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strconv"
	"sync"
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
	wake   chan struct{}

	// A single relay reader admits and withdraws requests. The prompt
	// receiver alone takes a prefix. Its writer releases one slot per reply.
	mu      sync.Mutex
	openAt  time.Time
	limit   time.Duration
	group   uint64     // separates independent calls across barriers
	queue   []*mcpCall // running prefix, then calls still waiting to dispatch
	bytes   int
	running int
	writing bool
	fault   error
	writeMu sync.Mutex // serialize tool replies with control frames
	conn    net.Conn
}

func (b *taskBridge) ready(opts driver.TurnOptions) bool {
	parent := opts.Tasks.Parent
	return b.tools.Ready(opts) && parent.TreeID != "" && parent.TaskID != "" && parent.RunID != "" && parent.Seq > 0 &&
		!opts.Tasks.WorkflowStar && !opts.WorkflowPlanet
}

func (b *taskBridge) close() {
	b.cancel()
	<-b.done
	b.key.Store(nil)
}

type mcpReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func writeMCP(conn net.Conn, reply mcpReply) bool {
	line, err := encodeFrame(reply, maxProtocolLine)
	if err != nil || conn.SetWriteDeadline(time.Now().Add(replyWait)) != nil {
		return false
	}
	n, err := conn.Write(line)
	return err == nil && n == len(line)
}

func (b *taskBridge) definitions() []map[string]any {
	var tools []map[string]any
	for _, name := range []string{"task", "list_models", "task_batch"} {
		if b.tools.Allows(name) {
			desc, schema := driver.HostToolText(b.lang, name, false)
			tools = append(tools, map[string]any{"name": name, "description": desc, "inputSchema": json.RawMessage(schema)})
		}
	}
	return tools
}

func cancelledKey(raw json.RawMessage) (string, bool) {
	request := rpcMessage{id: raw}
	if !hasToken(raw, '"') {
		var err error
		request.numberID, err = strconv.ParseInt(string(raw), 10, 64)
		if err != nil {
			return "", false
		}
	}
	return inboundRPCKey(request)
}

// The relay reader never waits for the scheduler, an approval, or a child.
// Only control messages bypass the bounded tools/call FIFO.
func (b *taskBridge) serve(conn net.Conn) {
	b.conn = conn
	fault := errInvalidFrame
	defer func() { b.disconnected(fault) }()
	seen := make(inboundRPCIDs)
	var initialized, ready bool
	r := bufio.NewReaderSize(conn, maxProtocolLine)
	for {
		line, err := r.ReadSlice('\n')
		received := time.Now()
		if err != nil {
			if len(line) == 0 {
				fault = nil
			}
			return
		}
		m, ok := decodePeerMessage(line, b.key.Load())
		if !ok || m.method == "" || m.badParams || b.ctx.Err() != nil {
			return
		}
		fields, valid := decodeObject(m.params)
		if m.id == nil {
			switch m.method {
			case "notifications/initialized":
				ready = initialized
			case "notifications/cancelled":
				if key, ok := cancelledKey(fields["requestId"]); valid && ok {
					b.withdraw(key)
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
			if ready && b.enqueue(m.id, key, fields, received, len(line)) {
				continue
			}
			reply.Error = &rpcError{-32602, "Tool unavailable"}
		default:
			reply.Error = &rpcError{methodNotFound, "Method not found"}
		}
		b.writeMu.Lock()
		written := writeMCP(conn, reply)
		if !written {
			// A partial line must never be followed by another response.
			conn.Close()
		}
		b.writeMu.Unlock()
		if !written {
			fault = errMCPWrite
			return
		}
	}
}

func (b *taskBridge) response(result driver.TaskResult, id json.RawMessage) any {
	if result.Batch != nil {
		return map[string]any{"content": []map[string]string{{"type": "text", "text": result.Batch.Text(b.lang, id)}}, "isError": false}
	}
	out := result.ForToolIn(b.lang)
	text := out.Models
	if text == "" || out.Err != nil {
		s := out.Text
		if len(s) > driver.MaxTaskResultBytes {
			end := driver.MaxTaskResultBytes
			for !utf8.RuneStart(s[end]) {
				end--
			}
			s = s[:end]
		}
		data := map[string]string{"result": s}
		out.Node.AddReceipt(data)
		out.AddToolError(data, "task_failed")
		raw, _ := json.Marshal(data)
		text = string(raw)
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": out.Err != nil}
}
