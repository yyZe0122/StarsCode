package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/evidence"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type wireMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   json.RawMessage `json:"is_error"`
}

type turnProjection struct {
	publish        func(driver.Event)
	text           strings.Builder
	workflowPlanet bool
	final          string
	streamed       map[int][]byte // emitted text prefixes by content block index
	tools          map[string]*toolCall
	partialTools   map[int]*toolCall
	lastStop       int
	stoppedBlock   bool
	hostTools      driver.HostTools
	workspace      string
	lastLimit      driver.Notification
	lastCall       contextReading
}

type toolCall struct {
	marker          *driver.ToolCallMarker
	name            string
	file            string
	index           int
	initialInput    json.RawMessage
	inputDeltas     []byte
	fingerprint     [sha256.Size]byte
	complete, ended bool
	taskCalled      bool
	approvalBatch   *driver.TaskBatch // consumed only by this exact tool_use
	recall          func(string) error
}

func (p *turnProjection) emit(event driver.Event) {
	if p.publish != nil {
		p.publish(event)
	}
}

func (p *turnProjection) delta(text string) {
	if text != "" {
		p.emit(driver.Event{Type: "delta", Text: text})
	}
}

func (p *turnProjection) partial(raw json.RawMessage) error {
	var event struct {
		Type         string          `json:"type"`
		Index        int             `json:"index"`
		Message      json.RawMessage `json:"message"`
		Usage        json.RawMessage `json:"usage"`
		ContentBlock contentBlock    `json:"content_block"`
		Delta        struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &event) != nil || event.Type == "" {
		return providerapi.WithFailure(errors.New("invalid Claude Code streaming event"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	var text string
	switch event.Type {
	case "message_start":
		if len(p.partialTools) != 0 {
			return errToolOwnership
		}
		clear(p.streamed)
		p.stoppedBlock = false
		p.lastCall.start(event.Message)
	case "message_delta":
		p.lastCall.update(event.Usage)
	case "message_stop":
		p.lastCall.complete = true
	case "content_block_start":
		if event.ContentBlock.Type == "text" {
			text = event.ContentBlock.Text
		}
		if block := event.ContentBlock; block.Type == "tool_use" {
			if !controlID.MatchString(block.ID) || !allowedTool(block.Name, p.hostTools) ||
				p.tools[block.ID] != nil || p.partialTools[event.Index] != nil {
				return errToolOwnership
			}
			tool := &toolCall{name: block.Name, index: event.Index, initialInput: block.Input}
			p.tools[block.ID], p.partialTools[event.Index] = tool, tool
		}
	case "content_block_delta":
		if event.Delta.Type == "text_delta" {
			text = event.Delta.Text
		}
		if tool := p.partialTools[event.Index]; tool != nil && event.Delta.Type == "input_json_delta" {
			if len(event.Delta.PartialJSON) > maxProtocolLine-len(tool.inputDeltas) {
				return errors.New("Claude Code streamed tool input exceeds 1 MiB")
			}
			tool.inputDeltas = append(tool.inputDeltas, event.Delta.PartialJSON...)
		}
	case "content_block_stop":
		p.lastStop, p.stoppedBlock = event.Index, true
	}
	if text != "" {
		p.streamed[event.Index] = append(p.streamed[event.Index], text...)
		p.delta(text)
	}
	return nil
}

func (p *turnProjection) assistant(frame streamFrame) error {
	var message struct {
		ID      string         `json:"id"`
		Model   string         `json:"model"`
		Role    string         `json:"role"`
		Content []contentBlock `json:"content"`
	}
	if json.Unmarshal(frame.Message, &message) != nil || message.Role != "assistant" || message.Content == nil {
		return providerapi.WithFailure(errors.New("invalid Claude Code assistant message"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	p.lastCall.observeAssistant(message.ID, message.Model, frame.ContextUsage)
	firstIndex := 0
	fragment := len(message.Content) == 1 && p.stoppedBlock
	if fragment {
		// Claude can emit an assistant message with just the block that stopped.
		firstIndex = p.lastStop
	}
	p.stoppedBlock = false
	for i, block := range message.Content {
		index := firstIndex + i
		if block.Type != "tool_use" {
			if p.partialTools[index] != nil {
				return errToolOwnership
			}
			continue
		}
		if err := p.completeTool(index, block); err != nil {
			return err
		}
	}
	for i, block := range message.Content {
		index := firstIndex + i
		switch block.Type {
		case "text":
			prefix := p.streamed[index]
			if !strings.HasPrefix(block.Text, string(prefix)) {
				return errors.New("Claude Code assistant text disagrees with streamed text")
			}
			delete(p.streamed, index)
			p.delta(block.Text[len(prefix):])
		case "tool_use":
			p.emit(driver.Event{Type: "tool_start", Tool: block.Name, ToolCall: p.tools[block.ID].marker})
		}
	}
	if !fragment && len(p.streamed) != 0 {
		return errors.New("Claude Code assistant message omitted a streamed text block")
	}
	return nil
}

func (p *turnProjection) completeTool(index int, block contentBlock) error {
	fingerprint, ok := toolFingerprint(block.Name, block.Input)
	if !ok || !controlID.MatchString(block.ID) || !allowedTool(block.Name, p.hostTools) {
		return errToolOwnership
	}
	tool := p.tools[block.ID]
	if partial := p.partialTools[index]; partial != nil && partial != tool {
		return errToolOwnership
	}
	if tool == nil {
		tool = &toolCall{name: block.Name}
		p.tools[block.ID] = tool
	} else {
		if tool.complete || tool.ended || tool.name != block.Name || tool.index != index ||
			!consistentToolInput(block.Name, tool.initialInput, fingerprint, true) ||
			!consistentToolInput(block.Name, tool.inputDeltas, fingerprint, false) {
			return errToolOwnership
		}
		tool.initialInput, tool.inputDeltas = nil, nil
		delete(p.partialTools, index)
	}
	tool.complete, tool.fingerprint = true, fingerprint
	tool.marker = new(driver.ToolCallMarker)
	switch block.Name {
	case "Read", "Write", "Edit", "NotebookEdit":
		var args map[string]json.RawMessage
		if json.Unmarshal(block.Input, &args) == nil {
			key := "file_path"
			if block.Name == "NotebookEdit" {
				key = "notebook_path"
			}
			if path, ok := inputString(args[key]); ok && len(path) <= 4096 {
				tool.file = path
			}
		}
	}
	return nil
}

func consistentToolInput(name string, raw []byte, want [sha256.Size]byte, allowPlaceholder bool) bool {
	if len(raw) == 0 {
		return true
	}
	fingerprint, ok := toolFingerprint(name, raw)
	if allowPlaceholder && fingerprint == sha256.Sum256([]byte("{}")) {
		return ok
	}
	return ok && fingerprint == want
}

func (p *turnProjection) checkOwner(request toolRequest) (bool, error) {
	tool := p.tools[request.toolID]
	if tool == nil {
		return false, nil
	}
	if tool.ended || tool.name != request.name || (tool.complete && tool.fingerprint != request.fingerprint) {
		return false, errToolOwnership
	}
	return tool.complete, nil
}

func (p *turnProjection) toolResults(raw json.RawMessage) error {
	var message wireMessage
	if json.Unmarshal(raw, &message) != nil || message.Role != "user" {
		return errors.New("invalid Claude Code user message")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(message.Content), []byte("[")) {
		return nil
	}
	var blocks []contentBlock
	if json.Unmarshal(message.Content, &blocks) != nil {
		return errors.New("invalid Claude Code user content blocks")
	}
	for _, block := range blocks {
		if block.Type != "tool_result" || !controlID.MatchString(block.ToolUseID) {
			continue
		}
		tool := p.tools[block.ToolUseID]
		if tool == nil {
			p.tools[block.ToolUseID] = &toolCall{ended: true}
			continue
		}
		if tool.complete && !tool.ended {
			if receive := tool.recall; receive != nil {
				tool.recall = nil
				if err := receive(recallEcho(raw, block.ToolUseID)); err != nil {
					return err
				}
			}
			proof := tool.settlement(p.workspace, block.IsError)
			event := driver.Event{Type: "tool_end", Tool: tool.name, ToolCall: tool.marker, ToolEvidence: proof}
			if proof != nil && (proof.State == "completed" || proof.State == "failed") {
				event.Text = proof.State
			}
			p.emit(event)
		}
		tool.ended = true
	}
	return nil
}

func recallEcho(raw json.RawMessage, id string) string {
	var message providerconfig.Fields
	if message.UnmarshalJSON(raw) != nil || message["role"] != "user" {
		return ""
	}
	blocks, _ := message["content"].([]any)
	var text string
	for _, entry := range blocks {
		block, _ := entry.(providerconfig.Fields)
		if block["type"] != "tool_result" || block["tool_use_id"] != id {
			continue
		}
		if text != "" || block["is_error"] != false {
			return ""
		}
		switch content := block["content"].(type) {
		case string:
			text = content
		case []any:
			if len(content) != 1 {
				return ""
			}
			part, _ := content[0].(providerconfig.Fields)
			if len(part) != 2 || part["type"] != "text" {
				return ""
			}
			text, _ = part["text"].(string)
		}
		if text == "" {
			return ""
		}
	}
	return text
}

func (t *toolCall) settlement(workspace string, failed json.RawMessage) *driver.ToolEvidence {
	var kind string
	switch t.name {
	case "Read":
		kind = "read"
	case "Write":
		kind = "write"
	case "Edit", "NotebookEdit":
		kind = "edit"
	case "Bash", "PowerShell":
		kind = "shell"
	case "Glob", "Grep":
		kind = "search"
	case hostListModelsTool:
		kind = "list_models"
	case hostGenerateImageTool:
		kind = "generate_image"
	default:
		return nil // Questions and task results use their own channels.
	}
	proof := &driver.ToolEvidence{Kind: kind}
	switch string(failed) {
	case "true":
		proof.State = "failed"
	case "false":
		proof.State = "completed"
		proof.Path = evidence.RelativeFile(workspace, t.file)
	default:
		proof.State = "unknown"
	}
	return proof
}

func (h *Handle) finish(p *turnProjection, frame streamFrame) error {
	if frame.IsError == nil {
		return providerapi.WithFailure(errors.New("Claude Code result lacks an explicit is_error flag"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	usage, err := h.resultUsage(frame)
	if err != nil {
		return err
	}
	if usage != nil {
		p.emit(driver.Event{Type: "usage", Usage: usage})
	}
	var deferred any
	if raw := frame.DeferredToolUse; raw != nil && string(raw) != "null" && frame.StopReason != "tool_deferred" {
		var tool providerconfig.Fields
		if tool.UnmarshalJSON(raw) != nil {
			return errUnexpectedFrame
		}
		deferred = tool
	}
	if err := deferredResult(frame.StopReason, deferred); err != nil {
		return err
	}
	switch frame.TerminalReason {
	case "", "completed", "end_turn":
		if frame.Subtype == "success" && !*frame.IsError {
			if reading := p.lastCall.snapshot(h.model, h.usageSnapshot.Models); reading != nil {
				p.emit(driver.Event{Type: driver.EventContextUsage, ContextUsage: reading})
			}
			// An assistant frame can contain just one stopped block. Only the
			// successful result carries the invocation's complete answer.
			if json.Unmarshal(frame.Result, &p.final) != nil || p.final == "" {
				p.final = ""
				if p.workflowPlanet {
					return providerapi.WithFailure(errors.New("Claude Code result lacks a complete final answer"), providerapi.OfficialFailure(ID, "protocol_invalid"))
				}
			}
			return nil
		}
	}
	return providerapi.WithFailure(errors.New("Claude Code reported an unsuccessful turn result"), providerapi.OfficialFailure(ID, "turn_failed"))
}

func (f streamFrame) interrupted() bool {
	switch f.TerminalReason {
	case "interrupt", "interrupted", "canceled", "cancelled":
		return true
	default:
		return false
	}
}
