package acp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/evidence"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	eventTextBytes  = 32 << 10
	eventQueueSize  = 128
	maxStagedOutput = 2 << 20
)

var (
	errToolUpdate   = errors.New("invalid ACP tool call state")
	errUsageUpdate  = errors.New("invalid ACP context window usage")
	errEventBacklog = errors.New("ACP event callback backlog exceeded its limit")
	errEventTimeout = errors.New("ACP event callback did not finish")
	errStagedOutput = errors.New("ACP output exceeded the staging buffer limit")
)

type toolProjection struct {
	marker        *driver.ToolCallMarker
	label, status string
	evidence      toolEvidence
	owned         bool
}

type turnProjection struct {
	tools                  map[string]toolProjection
	out                    *turnOutput
	workspace              string
	kimi                   bool
	instance               string // non-empty instance denotes local-command
	caps                   Capabilities
	images                 []providerapi.MediaRef
	taskKey                *string
	replyTail, thoughtTail string
	echoed                 bool
	lastUsage              *driver.ContextUsage
	lastCost               string
	priorTools, idleTurns  map[string]struct{}
	turnID                 string
	staging                bool
	staged                 []driver.Event
	stagedBytes            int
}

// The boolean identifies nonblank assistant text in this frame only.
func (p *turnProjection) update(fields map[string]json.RawMessage) (bool, error) {
	kind, ok := readString(fields["sessionUpdate"])
	if !ok || kind == "" {
		return false, errInvalidUpdate
	}
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		return p.content(kind, fields["content"])
	case "tool_call", "tool_call_update":
		return false, p.tool(fields, kind == "tool_call")
	case "usage_update":
		// These are window snapshots, without a turn-scoped billing total.
		return false, p.contextSnapshot(fields)
	case "available_commands_update", "plan", "current_mode_update", "config_option_update", "session_info_update", "notice":
		return false, p.snapshot(kind, fields)
	}
	return false, nil
}

func (p *turnProjection) contextSnapshot(fields map[string]json.RawMessage) error {
	var usage driver.ContextUsage
	valid := unsignedCount(fields["used"]) && unsignedCount(fields["size"])
	if !valid || json.Unmarshal(fields["used"], &usage.UsedTokens) != nil || json.Unmarshal(fields["size"], &usage.WindowTokens) != nil || usage.WindowTokens == 0 {
		// ACP allows uint64 and an unknown (zero) window. Neither is
		// necessarily representable as an exact Core context snapshot.
		if p.lastUsage != nil {
			p.lastUsage = nil
			if err := p.publish(driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{Cleared: true}}); err != nil {
				return err
			}
		}
		if !valid {
			return errUsageUpdate
		}
	} else if p.lastUsage == nil || *p.lastUsage != usage {
		p.lastUsage = &usage
		if err := p.publish(driver.Event{Type: driver.EventContextUsage, ContextUsage: &usage}); err != nil {
			return err
		}
	}
	if cost, ok := decodeObject(fields["cost"]); ok {
		currency, _ := readString(cost["currency"])
		var amount float64
		if len(currency) == 3 && strings.IndexFunc(currency, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0 &&
			!absentOrNull(cost["amount"]) && json.Unmarshal(cost["amount"], &amount) == nil && amount >= 0 {
			text := "ACP session cost " + strconv.FormatFloat(amount, 'g', -1, 64) + " " + currency
			if text != p.lastCost {
				p.lastCost = text
				return p.notify("info", text)
			}
		}
	}
	return nil
}

func unsignedCount(raw json.RawMessage) bool {
	if len(raw) == 0 || raw[0] < '0' || raw[0] > '9' {
		return false
	}
	_, err := strconv.ParseUint(string(raw), 10, 64)
	return err == nil
}

func (p *turnProjection) text(event, text string) error {
	// A single displayed credential can span multiple decoded ACP chunks.
	if p.taskKey != nil {
		tail := &p.replyTail
		if event == "thinking" {
			tail = &p.thoughtTail
		}
		joined := *tail + text
		if strings.Contains(joined, *p.taskKey) {
			return errInvalidUpdate
		}
		*tail = strings.Clone(joined[max(0, len(joined)-len(*p.taskKey)+1):])
	}
	for len(text) > eventTextBytes {
		// Keep worst-case JSON-escaped events below the Core log frame limit.
		end := eventTextBytes
		for !utf8.RuneStart(text[end]) {
			end--
		}
		if err := p.publish(driver.Event{Type: event, Text: strings.Clone(text[:end])}); err != nil {
			return err
		}
		text = text[end:]
	}
	if text != "" {
		return p.publish(driver.Event{Type: event, Text: strings.Clone(text)})
	}
	return nil
}

func (p *turnProjection) publish(event driver.Event) error {
	if event.IsSnapshot() && !event.ValidSnapshot((Driver{}).Describe()) {
		return errInvalidUpdate
	}
	size := len(event.Text) + len(event.Tool) + len(event.Type) + 64
	// Check the composed projection too. Streaming text was checked across
	// chunk boundaries in text() before splitting it into public deltas.
	if p.staging && event.IsSnapshot() || p.taskKey != nil && event.Type != "delta" && event.Type != "thinking" {
		raw, err := json.Marshal(event)
		if err != nil || p.taskKey != nil && bytes.Contains(raw, []byte(*p.taskKey)) {
			return errInvalidUpdate
		}
		size = len(raw)
	}
	if !p.staging {
		return p.out.push(event)
	}
	if size > maxStagedOutput-p.stagedBytes {
		return errStagedOutput
	}
	p.stagedBytes += size
	p.staged = append(p.staged, event)
	return nil
}

func (p *turnProjection) publishStaged() error {
	err := p.out.pushBatch(p.staged)
	p.staged, p.stagedBytes, p.staging = nil, 0, false
	return err
}

func toolUpdateID(fields map[string]json.RawMessage) string {
	kind, _ := readString(fields["sessionUpdate"])
	if kind == "tool_call" || kind == "tool_call_update" {
		id, _ := readString(fields["toolCallId"])
		return id
	}
	return ""
}

func (h *Handle) notePrePromptTool(update map[string]json.RawMessage, live bool) {
	id := toolUpdateID(update)
	if id == "" {
		return
	}
	h.priorTools[id] = struct{}{}
	// Load replays tools with synthetic turn IDs. Only live updates can
	// establish that the whole turn falls outside this prompt.
	if turn := kimiTurnID(id); live && h.kimi && turn != "" {
		h.idleTurns[turn] = struct{}{}
	}
}

func (p *turnProjection) knownOutsidePrompt(id string) bool {
	if _, prior := p.priorTools[id]; prior {
		return true
	}
	if !p.kimi {
		return false
	}
	turn := kimiTurnID(id)
	_, idle := p.idleTurns[turn]
	return turn == "" || idle || (p.turnID != "" && p.turnID != turn)
}

func (p *turnProjection) tool(fields map[string]json.RawMessage, create bool) error {
	id, valid := readString(fields["toolCallId"])
	if !valid || id == "" {
		return errToolUpdate
	}
	status, _ := readString(fields["status"])
	switch status {
	case "":
		if !absentOrNull(fields["status"]) {
			return errToolUpdate
		}
	case "pending", "in_progress", "completed", "failed":
	default:
		return errToolUpdate
	}
	tool, exists := p.tools[id]
	if p.instance != "" {
		if !permissionToken(id) || create && exists {
			return errToolUpdate
		}
		if p.knownOutsidePrompt(id) {
			return nil
		}
		evidence := tool.evidence.localUpdate(fields)
		if evidence.invalid || create && evidence.title == "" {
			return errToolUpdate
		}
		// Input and display fields can be populated incrementally. The
		// receiver compares every update with an outstanding decision.
		tool.evidence = evidence
	}
	if !exists {
		if !create {
			return errToolUpdate
		}
		kind, _ := readString(fields["kind"])
		tool.label, tool.status, tool.owned = toolLabel(kind), "pending", !p.knownOutsidePrompt(id)
		if p.kimi && tool.owned && p.turnID == "" {
			p.turnID = kimiTurnID(id)
		}
		if tool.owned {
			tool.marker = new(driver.ToolCallMarker)
		}
		if err := p.publish(driver.Event{Type: "tool_start", Tool: tool.label, ToolCall: tool.marker}); err != nil {
			return err
		}
	}
	if p.instance == "" && !terminalToolStatus(tool.status) && !terminalToolStatus(status) &&
		(create || fields["rawInput"] != nil || fields["locations"] != nil || fields["kind"] != nil || fields["content"] != nil || fields["title"] != nil) {
		evidence := readToolEvidence(fields, p.workspace, false)
		// A lazily created call can acquire its actual kind on start.
		if tool.evidence.kind == "other" && tool.evidence.input == ([sha256.Size]byte{}) && evidence.kind != "" {
			tool.evidence.kind = ""
		}
		tool.evidence.merge(evidence)
	}
	switch {
	case status == "":
	case terminalToolStatus(tool.status):
		if status != tool.status {
			return errToolUpdate
		}
	case terminalToolStatus(status):
		event := driver.Event{Type: "tool_end", Tool: tool.label, ToolCall: tool.marker}
		if tool.owned && tool.label != "think" {
			kind := tool.label
			switch kind {
			case "execute":
				kind = "shell"
			case "fetch":
				kind = "web"
			case "delete", "move":
				kind = "write"
			case "read", "edit", "search":
			default:
				kind = "other"
			}
			proof := &driver.ToolEvidence{Kind: kind, State: status}
			if p.instance == "" && status == "completed" && (kind == "read" || kind == "edit") {
				target := tool.evidence
				target.merge(readToolEvidence(fields, p.workspace, false))
				if !target.invalid && target.kind == tool.label {
					proof.Path = evidence.RelativeFile(p.workspace, target.path)
				}
			}
			event.ToolEvidence = proof
		}
		if p.instance != "" || p.kimi && event.ToolEvidence != nil {
			event.Text = status
		}
		if err := p.publish(event); err != nil {
			return err
		}
		tool.status = status
	case tool.status == "in_progress" && status == "pending":
		return errToolUpdate
	default:
		if status != tool.status {
			if err := p.publish(driver.Event{Type: "tool_progress", Tool: tool.label, Text: status, ToolCall: tool.marker}); err != nil {
				return err
			}
		}
		tool.status = status
	}
	p.tools[id] = tool
	return nil
}

func toolLabel(kind string) string {
	switch kind {
	case "read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode":
		return kind
	default:
		return "other"
	}
}

func terminalToolStatus(status string) bool {
	return status == "completed" || status == "failed"
}

// One worker owns callback invocation. The receiver can seal the queue and
// reclaim the process even if an invocation already in progress is blocked.
type turnOutput struct {
	queue   chan []driver.Event
	done    chan struct{}
	idle    chan struct{}
	pending atomic.Int32

	mu     sync.Mutex
	sealed bool
	text   strings.Builder
}

func startOutput(emit func(driver.Event)) *turnOutput {
	out := &turnOutput{done: make(chan struct{}), idle: make(chan struct{}, 1)}
	if emit == nil {
		close(out.done)
		return out
	}
	out.queue = make(chan []driver.Event, eventQueueSize)
	go func() {
		defer close(out.done)
		for batch := range out.queue {
			for _, event := range batch {
				if !out.take(event) {
					return
				}
				emit(event)
			}
			if out.pending.Add(-1) == 0 {
				select {
				case out.idle <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

func (o *turnOutput) push(event driver.Event) error {
	return o.pushBatch([]driver.Event{event})
}

func (o *turnOutput) pushBatch(events []driver.Event) error {
	if len(events) == 0 {
		return nil
	}
	if o.queue == nil {
		for _, event := range events {
			o.take(event)
		}
		return nil
	}
	o.pending.Add(1)
	select {
	case o.queue <- events:
		return nil
	default:
		o.pending.Add(-1)
		return errEventBacklog
	}
}

func (o *turnOutput) take(event driver.Event) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sealed {
		return false
	}
	if event.Type == "delta" {
		o.text.WriteString(event.Text)
	}
	return true
}

func (o *turnOutput) finish() {
	if o.queue != nil {
		close(o.queue)
	}
}

func (o *turnOutput) seal() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sealed = true
	return o.text.String()
}
