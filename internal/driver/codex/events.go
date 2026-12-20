package codex

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/evidence"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const rateLimitsUpdated = "account/rateLimits/updated"

// Account notices may arrive before turn/start or outside a thread. Only
// retain typed fields on this transport, never forward the raw notification.
func (t *transport) observeRateLimits(raw json.RawMessage) {
	var notice struct {
		RateLimits *RateLimitSnapshot `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &notice) == nil && notice.RateLimits != nil {
		t.rateLimits.Merge(*notice.RateLimits)
	}
}

// RateLimitUpdates returns sparse observations for this handle's account.
// Read after RunTurn returns, while the RPC reader is no longer projecting.
func (h *Handle) RateLimitUpdates() AccountRateLimits { return h.rpc.rateLimits }

type itemNotice struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	Text      string            `json:"text"`
	Phase     json.RawMessage   `json:"phase"`
	Summary   []string          `json:"summary"`
	Status    string            `json:"status"`
	ExitCode  *int              `json:"exitCode"`
	Source    string            `json:"source"`
	Cwd       string            `json:"cwd"`
	Process   string            `json:"processId"`
	Changes   []fileChange      `json:"changes"`
	Questions []json.RawMessage `json:"questions"`
	mcpTarget
	Namespace json.RawMessage `json:"namespace"`
}

type turnNotice struct {
	turnRef
	ItemID       string      `json:"itemId"`
	Delta        string      `json:"delta"`
	SummaryIndex int         `json:"summaryIndex"`
	Item         itemNotice  `json:"item"`
	TokenUsage   *tokenUsage `json:"tokenUsage"`
	Turn         turnState   `json:"turn"`
}

type projectedItem struct {
	kind     string
	started  bool
	finished bool
	silent   bool
	terminal commandTarget
	changes  []fileChange
	mcp      mcpTarget
	parts    map[int]*strings.Builder
	recall   func(string) error
}

type commandTarget struct{ cwd, processID string }

func (p *turnProjection) project(message rpcMessage) (bool, error) {
	if !projectedMethod(message.Method) {
		return false, nil
	}
	// Route before decoding item contents so another thread's output
	// cannot influence the active turn.
	var owner struct {
		turnRef
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(message.Params, &owner) != nil {
		return false, providerapi.WithFailure(errors.New("invalid Codex turn notification"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	id := owner.TurnID
	if message.Method == "turn/completed" {
		id = owner.Turn.ID
	}
	if owner.ThreadID != p.threadID || id != p.turnID {
		return false, nil
	}
	var n turnNotice
	if json.Unmarshal(message.Params, &n) != nil {
		return false, providerapi.WithFailure(errors.New("invalid Codex notification payload"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	switch message.Method {
	case "turn/completed":
		switch n.Turn.Status {
		case "completed":
			if p.workflowPlanet && p.final == "" {
				return true, providerapi.WithFailure(errors.New("Codex turn lacks a complete final answer"), providerapi.OfficialFailure(ID, "protocol_invalid"))
			}
			return true, nil
		case "failed":
			return true, providerapi.WithFailure(errors.New("Codex turn failed"), providerapi.OfficialFailure(ID, "turn_failed"))
		case "interrupted":
			return true, ErrInterrupted
		default:
			return false, providerapi.WithFailure(errors.New("invalid Codex turn completion status"), providerapi.OfficialFailure(ID, "protocol_invalid"))
		}
	case "item/started", "item/completed":
		done := message.Method == "item/completed"
		if err := p.lifecycle(n.Item, done); err != nil {
			return false, err
		}
		if done && n.Item.Type == dynamicToolItem && n.Item.Tool == "recall_context" {
			item := p.items[n.Item.ID]
			if receive := item.recall; receive != nil {
				item.recall = nil
				return false, receive(p.recallEcho(message.Params, n.Item.ID))
			}
		}
		return false, nil
	case "item/agentMessage/delta":
		return false, p.delta(n.ItemID, "agentMessage", 0, n.Delta)
	case "item/reasoning/summaryTextDelta":
		return false, p.delta(n.ItemID, "reasoning", n.SummaryIndex, n.Delta)
	case "item/commandExecution/outputDelta":
		return false, p.progress(n.ItemID, "commandExecution")
	case "item/fileChange/outputDelta":
		return false, p.progress(n.ItemID, "fileChange")
	case "item/mcpToolCall/progress":
		return false, p.progress(n.ItemID, "mcpToolCall")
	case "thread/tokenUsage/updated":
		return false, p.usage(n.TokenUsage)
	}
	return false, nil
}

// A completion without an unambiguous, successful full echo is not a receipt.
func (p *turnProjection) recallEcho(raw json.RawMessage, id string) string {
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(raw) != nil || fields["threadId"] != p.threadID || fields["turnId"] != p.turnID {
		return ""
	}
	item, _ := fields["item"].(providerconfig.Fields)
	content, _ := item["contentItems"].([]any)
	if item["type"] != dynamicToolItem || item["id"] != id || item["tool"] != "recall_context" ||
		item["namespace"] != nil || item["status"] != "completed" || item["success"] != true || len(content) != 1 {
		return ""
	}
	block, _ := content[0].(providerconfig.Fields)
	if len(block) != 2 || block["type"] != "inputText" {
		return ""
	}
	text, _ := block["text"].(string)
	return text
}

func toolName(kind string) string {
	switch kind {
	case "commandExecution":
		return "shell"
	case "fileChange":
		return "write"
	case "mcpToolCall":
		return "mcp"
	case "webSearch":
		return "web"
	case "imageView":
		return "view_image"
	}
	return ""
}

func (p *turnProjection) item(id, kind string) (*projectedItem, error) {
	if !validItemID(id) {
		return nil, errors.New("invalid Codex item ID")
	}
	item, exists := p.items[id]
	if !exists {
		item = &projectedItem{kind: kind}
		p.items[id] = item
		if p.workflowPlanet || p.childFinal {
			// Later work invalidates an earlier answer, even if the new message never completes.
			p.final = ""
			if p.childFinal {
				p.finalItem = nil
			}
			if kind == "agentMessage" {
				p.finalItem = item
			}
		}
		if name := toolName(kind); name != "" {
			p.emit(driver.Event{Type: "tool_start", Tool: name})
		}
	} else if item.kind != kind {
		return nil, errors.New("Codex item changed type within the turn")
	}
	return item, nil
}

func (p *turnProjection) lifecycle(n itemNotice, done bool) error {
	name := toolName(n.Type)
	if n.Type != "agentMessage" && n.Type != "reasoning" && n.Type != dynamicToolItem && name == "" {
		return nil
	}
	item, err := p.item(n.ID, n.Type)
	if err != nil || item.finished {
		return err
	}
	if n.Type == "agentMessage" && len(n.Questions) != 0 {
		item.silent = true
	}
	if item == p.finalItem {
		// An explicit non-final phase at either boundary disqualifies this message.
		switch string(n.Phase) {
		case "", "null", `"final_answer"`:
		default:
			p.finalItem = nil
		}
	}
	if !done {
		return item.bindTargets(n)
	}
	switch n.Type {
	case dynamicToolItem:
		if n.Tool != item.mcp.Tool || len(n.Namespace) != 0 && string(n.Namespace) != "null" {
			return errors.New("Codex dynamic tool item changed its target")
		}
		// Dynamic arguments and response contents belong only to the RPC.
	case "agentMessage":
		if !item.silent {
			err = p.finishText(item, 0, n.Text)
			if err == nil && item == p.finalItem && (!p.childFinal || string(n.Phase) == `"final_answer"`) {
				p.final = n.Text
			}
		}
	case "reasoning":
		for index, text := range n.Summary {
			if err := p.finishText(item, index, text); err != nil {
				return err
			}
		}
	default:
		status := ""
		switch n.Status {
		case "completed", "failed", "declined", "interrupted":
			status = n.Status
		}
		proof := &driver.ToolEvidence{Kind: name}
		if name == "shell" && (status == "completed" || status == "failed") {
			proof.ExitCode = n.ExitCode
			if n.ExitCode != nil && *n.ExitCode != 0 {
				status, proof.Reason = "failed", "nonzero_exit"
			}
		} else if name == "write" && status == "completed" && len(n.Changes) == 1 &&
			(!item.started || reflect.DeepEqual(item.changes, n.Changes)) {
			change := n.Changes[0]
			if (change.Kind.Type == "add" || change.Kind.Type == "update") && change.Kind.Move == nil {
				proof.Path = evidence.RelativeFile(p.workspace, change.Path)
			}
		}
		proof.State = status
		if status == "" {
			proof.State = "unknown"
		}
		p.emit(driver.Event{Type: "tool_end", Tool: name, Text: status, ToolEvidence: proof})
	}
	item.finished, item.parts = true, nil
	return err
}

func (item *projectedItem) bindTargets(n itemNotice) error {
	switch n.Type {
	case dynamicToolItem:
		if n.Tool == "" || item.started || len(n.Namespace) != 0 && string(n.Namespace) != "null" {
			return errors.New("invalid Codex dynamic tool item")
		}
		item.mcp = n.mcpTarget
	case "commandExecution":
		target := commandTarget{cwd: n.Cwd}
		if n.Source == "unifiedExecStartup" {
			target.processID = n.Process
		}
		if item.started && item.terminal != target &&
			(item.terminal.cwd != target.cwd || item.terminal.processID != "" || target.processID == "") {
			return errors.New("Codex command item changed its terminal target")
		}
		item.terminal = target
	case "fileChange":
		if item.started && !reflect.DeepEqual(item.changes, n.Changes) {
			return errors.New("Codex file item changed its approval targets")
		}
		item.changes = n.Changes
	case "mcpToolCall":
		if item.started && item.mcp != n.mcpTarget {
			return errors.New("Codex MCP item changed its approval target")
		}
		item.mcp = n.mcpTarget
	}
	item.started = true
	return nil
}

func (p *turnProjection) progress(id, kind string) error {
	item, err := p.item(id, kind)
	if err == nil && !item.finished {
		// Tool output may echo command arguments, patches or credentials.
		p.emit(driver.Event{Type: "tool_progress", Tool: toolName(kind)})
	}
	return err
}

func (p *turnProjection) delta(id, kind string, index int, delta string) error {
	if index < 0 {
		return errors.New("invalid Codex reasoning summary index")
	}
	item, err := p.item(id, kind)
	if err != nil || item.finished || item.silent || delta == "" {
		return err
	}
	if item.parts == nil {
		item.parts = make(map[int]*strings.Builder)
	}
	part := item.parts[index]
	if part == nil {
		part = new(strings.Builder)
		item.parts[index] = part
	}
	part.WriteString(delta)
	p.emitItemText(kind, delta)
	return nil
}

func (p *turnProjection) finishText(item *projectedItem, index int, full string) error {
	if part := item.parts[index]; part != nil {
		var ok bool
		full, ok = strings.CutPrefix(full, part.String())
		if !ok {
			return errors.New("Codex completed text disagrees with its streamed prefix")
		}
	}
	p.emitItemText(item.kind, full)
	return nil
}

func (p *turnProjection) emitItemText(kind, text string) {
	if kind == "agentMessage" {
		if !p.workflowPlanet {
			p.text.WriteString(text)
		}
		p.emitText("delta", "", text)
	} else {
		p.emitText("thinking", "", text)
	}
}

func (p *turnProjection) emitText(kind, tool, text string) {
	// Each UTF-8 byte can grow to at most six JSON bytes. The remaining
	// space in a 256 KiB line covers driver, log and CRC metadata.
	const chunkBytes = 32 << 10
	for len(text) > 0 {
		end := min(len(text), chunkBytes)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		p.emit(driver.Event{Type: kind, Tool: tool, Text: text[:end]})
		text = text[end:]
	}
}

type tokenCounts struct {
	Total, Input, Cached, Write, Output, Reasoning providerapi.TokenCount
}

type tokenBreakdown struct {
	Total     *providerapi.TokenCount `json:"totalTokens"`
	Input     *providerapi.TokenCount `json:"inputTokens"`
	Cached    *providerapi.TokenCount `json:"cachedInputTokens"`
	Write     *providerapi.TokenCount `json:"cacheWriteInputTokens"`
	Output    *providerapi.TokenCount `json:"outputTokens"`
	Reasoning *providerapi.TokenCount `json:"reasoningOutputTokens"`
}

type tokenUsage struct {
	Total              *tokenBreakdown        `json:"total"`
	Last               *tokenBreakdown        `json:"last"`
	ModelContextWindow providerapi.TokenCount `json:"modelContextWindow"`
}

// Omitted counters retain their baseline without becoming reported zeroes.
func (b tokenBreakdown) counts(base tokenCounts) (tokenCounts, providerapi.UsageFields) {
	var fields providerapi.UsageFields
	set := func(dst, src *providerapi.TokenCount, field providerapi.UsageFields) {
		if src != nil {
			*dst = *src
			fields |= field
		}
	}
	set(&base.Total, b.Total, providerapi.UsageTotal)
	set(&base.Input, b.Input, providerapi.UsageInput)
	set(&base.Cached, b.Cached, providerapi.UsageCacheRead)
	set(&base.Write, b.Write, providerapi.UsageCacheWrite)
	set(&base.Output, b.Output, providerapi.UsageOutput)
	set(&base.Reasoning, b.Reasoning, providerapi.UsageReasoning)
	return base, fields
}

func (a tokenCounts) subtract(b tokenCounts) tokenCounts {
	return tokenCounts{
		Total: a.Total - b.Total, Input: a.Input - b.Input, Cached: a.Cached - b.Cached,
		Write: a.Write - b.Write, Output: a.Output - b.Output, Reasoning: a.Reasoning - b.Reasoning,
	}
}

func (u tokenCounts) valid() bool {
	return u.Total >= 0 && u.Input >= 0 && u.Cached >= 0 && u.Write >= 0 && u.Output >= 0 && u.Reasoning >= 0
}

func (u tokenCounts) cacheFits() bool {
	return u.Cached <= u.Input && u.Write <= u.Input-u.Cached
}

func (u tokenCounts) usage(reported providerapi.UsageFields) providerapi.Usage {
	return providerapi.Usage{
		Reported: reported, TotalTokens: u.Total, ReasoningTokens: u.Reasoning,
		InputTokens: u.Input - u.Cached - u.Write, OutputTokens: u.Output,
		CacheReadTokens: u.Cached, CacheWriteTokens: u.Write,
	}
}

func (a *tokenCounts) advance(notice *tokenUsage) (*providerapi.Usage, tokenCounts, error) {
	if notice == nil || notice.Total == nil {
		return nil, tokenCounts{}, invalidUsage()
	}
	next, reported := notice.Total.counts(*a)
	if !next.valid() {
		return nil, tokenCounts{}, invalidUsage()
	}
	delta := next.subtract(*a)
	if !delta.valid() {
		return nil, tokenCounts{}, nil // stale per-thread snapshot
	}
	// The cache must fit both the cumulative input and this increment.
	// Keep the preceding cache baseline if the new split is impossible.
	if !delta.cacheFits() {
		next.Cached, next.Write = a.Cached, a.Write
		delta.Cached, delta.Write = 0, 0
		reported &^= providerapi.UsageCacheRead | providerapi.UsageCacheWrite
	}
	if delta == (tokenCounts{}) {
		return nil, tokenCounts{}, nil // A repeated total cannot date the last sample.
	}
	*a = next
	var last tokenCounts
	if notice.Last != nil {
		sample, _ := notice.Last.counts(tokenCounts{})
		if sample.valid() && sample.cacheFits() {
			last = sample
		}
	}
	return new(delta.usage(reported)), last, nil
}

// A fresh thread may explicitly report zero. A restored thread's
// unchanged cumulative total is not evidence of new activity.
func (a *tokenCounts) turnUsage(notice *tokenUsage, fresh bool) (*providerapi.Usage, tokenCounts, error) {
	u, last, err := a.advance(notice)
	if err == nil && u == nil && fresh && *a == (tokenCounts{}) && notice.Last != nil {
		latest, _ := notice.Last.counts(tokenCounts{})
		total, fields := notice.Total.counts(tokenCounts{})
		if latest == (tokenCounts{}) && total == (tokenCounts{}) && fields != 0 {
			u = &providerapi.Usage{Reported: fields}
		}
	}
	return u, last, err
}

func invalidUsage() error {
	return providerapi.WithFailure(errors.New("invalid Codex token usage"), providerapi.OfficialFailure(ID, "protocol_invalid"))
}

// A bound thread can replay a historical snapshot before accepting any new
// input. Consume it during resume or rule injection without emitting usage.
func (h *Handle) observeResumeUsage(message rpcMessage) error {
	if !h.resuming || message.Method != "thread/tokenUsage/updated" {
		return nil
	}
	var owner turnRef
	if json.Unmarshal(message.Params, &owner) != nil {
		return providerapi.WithFailure(errors.New("invalid Codex token usage notification"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	if owner.ThreadID != h.ref {
		return nil
	}
	var notice turnNotice
	if !validItemID(owner.TurnID) || json.Unmarshal(message.Params, &notice) != nil {
		return invalidUsage()
	}
	delta, _, err := h.usageBase.advance(notice.TokenUsage)
	if delta != nil && h.commitBaseline != nil {
		return h.commitBaseline(h.ref, h.usageBase.usage(0))
	}
	return err
}

func (p *turnProjection) usage(notice *tokenUsage) error {
	// A new turn ID can still carry the previous request's last sample.
	// Only a cumulative advance contributes to billable usage.
	usage, last, err := p.total.turnUsage(notice, p.freshUsage)
	p.freshUsage = false
	if err != nil {
		return err
	}
	if usage == nil {
		return nil
	}
	p.emit(driver.Event{Type: "usage", Usage: usage})
	// Codex measures the context window with the last request's total.
	// Its input count already includes the cached part of the prompt.
	used := last.Total
	if used > 0 && used <= usage.TotalTokens && notice.ModelContextWindow > 0 {
		p.hasContext = true
		p.emit(driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{
			UsedTokens: used, WindowTokens: notice.ModelContextWindow,
		}})
	} else if p.hasContext {
		p.hasContext = false
		p.emit(driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{Cleared: true}})
	}
	return nil
}
