package codex

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
	if decodeRateLimits(raw, &notice, "rateLimits") && notice.RateLimits != nil {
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
	Arguments json.RawMessage `json:"arguments"`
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
	marker     *driver.ToolCallMarker
	kind       string
	started    bool
	finished   bool
	silent     bool
	channel    string
	sent       int
	terminal   commandTarget
	changes    []fileChange
	mcp        mcpTarget
	inputProof *[sha256.Size]byte // nil only when no tracked arguments were announced
	inputBound bool
	parts      map[int]*strings.Builder
	recall     func(string) error
}

type commandTarget struct{ cwd, processID string }

func (p *turnProjection) project(message rpcMessage) (bool, error) {
	if p.ended || !projectedMethod(message.Method) {
		return false, nil
	}
	if message.Method == "item/started" || message.Method == "item/completed" {
		return false, p.projectItem(message)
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
	if message.Method == "thread/tokenUsage/updated" {
		return false, p.usage(readTokenUsage(message.Params))
	}
	var n turnNotice
	if json.Unmarshal(message.Params, &n) != nil {
		return false, providerapi.WithFailure(errors.New("invalid Codex notification payload"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	switch message.Method {
	case "turn/completed":
		validFinal := !p.workflowPlanet || p.final != ""
		p.finishMessages(n.Turn.Status == "completed" && validFinal)
		switch n.Turn.Status {
		case "completed":
			if !validFinal {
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
	}
	return false, nil
}

func (p *turnProjection) projectItem(message rpcMessage) error {
	notice := readRPCObject(message.Params, "threadId", "turnId", "item", "agentId")
	threadID, turnID := notice.text("threadId"), notice.text("turnId")
	if threadID == "" || turnID == "" || message.ID != nil {
		return protocolFailure(errors.New("invalid Codex item notification"))
	}
	if threadID != p.threadID || turnID != p.turnID || notice["item"] == nil {
		// A compacted handoff echo retains only the turn identifiers.
		return nil
	}
	done := message.Method == "item/completed"
	fields := readRPCObject(notice["item"], "type", "id", "tool", "namespace", "agentId", "arguments", "status", "success", "contentItems")
	if fields == nil {
		return protocolFailure(errors.New("invalid Codex item payload"))
	}
	id := fields.text("id")
	item := p.items[id]
	if kind := fields.text("type"); kind != dynamicToolItem {
		if item != nil && item.kind == dynamicToolItem {
			return runtimeProtocolFailure(errors.New("Codex dynamic tool item changed type"), "tool_identity")
		}
		n := itemNotice{ID: id, Type: kind}
		switch kind {
		case "commandExecution", "fileChange", "mcpToolCall":
			if !validItemID(id) || !notice.absentOrNull("agentId") || !fields.absentOrNull("agentId") || !n.readApprovalItem(fields) {
				return protocolFailure(errors.New("invalid Codex approval item"))
			}
		default:
			if json.Unmarshal(notice["item"], &n) != nil {
				return protocolFailure(errors.New("invalid Codex item type or payload"))
			}
		}
		return p.lifecycle(n, done)
	}
	if !notice.absentOrNull("agentId") || !fields.absentOrNull("agentId") ||
		done && (item == nil || !item.started) || !done && item != nil {
		return runtimeProtocolFailure(errors.New("invalid Codex dynamic tool owner"), "tool_identity")
	}
	n := itemNotice{ID: id, Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: fields.text("tool")},
		Namespace: fields["namespace"], Arguments: fields["arguments"]}
	if err := p.lifecycle(n, done); err != nil {
		if done {
			return runtimeProtocolFailure(err, "tool_completion")
		}
		return runtimeProtocolFailure(err, "tool_interface")
	}
	if done && item.recall != nil {
		receive := item.recall
		item.recall = nil
		if err := receive(privateEcho(fields)); err != nil {
			return driver.RuntimeIssue{Reason: "receipt", Cause: err}
		}
	}
	return nil
}

// Read only the fields that bind this operation or describe its completion.
// A field used by another item type can be unrelated metadata here.
func (n *itemNotice) readApprovalItem(fields rpcObject) bool {
	if !fields.optional("status", &n.Status) {
		return false
	}
	switch n.Type {
	case "commandExecution":
		return !fields.hasAlias("cwd", "source", "processId", "exitCode") &&
			fields.optional("cwd", &n.Cwd) && fields.optional("source", &n.Source) &&
			fields.optional("processId", &n.Process) && fields.optional("exitCode", &n.ExitCode)
	case "mcpToolCall":
		return !fields.hasAlias("server", "environmentId") && fields.optional("server", &n.Server) &&
			fields.optional("tool", &n.Tool) && fields.optional("environmentId", &n.Environment)
	case "fileChange":
		var changes []json.RawMessage
		if fields.hasAlias("changes") || !fields.optional("changes", &changes) {
			return false
		}
		for _, raw := range changes {
			entry := readRPCObject(raw, "path", "kind")
			kind := readRPCObject(entry["kind"], "type", "move_path")
			var change fileChange
			if kind == nil || !entry.optional("path", &change.Path) || !kind.optional("type", &change.Kind.Type) ||
				!kind.optional("move_path", &change.Kind.Move) {
				return false
			}
			n.Changes = append(n.Changes, change)
		}
		return true
	}
	return false
}

// A completion without an unambiguous, successful full echo is not a receipt.
func privateEcho(item rpcObject) string {
	var content []json.RawMessage
	if item.text("status") != "completed" || string(item["success"]) != "true" ||
		json.Unmarshal(item["contentItems"], &content) != nil || len(content) != 1 {
		return ""
	}
	var block providerconfig.Fields
	if block.UnmarshalJSON(content[0]) != nil || len(block) != 2 || block["type"] != "inputText" {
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
		if kind == "agentMessage" {
			p.messages = append(p.messages, item)
		}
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
			item.marker = new(driver.ToolCallMarker)
			p.emit(driver.Event{Type: "tool_start", Tool: name, ToolCall: item.marker})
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
	if n.Type == "agentMessage" {
		return p.message(item, n, done)
	}
	if !done {
		return item.bindTargets(n)
	}
	switch n.Type {
	case dynamicToolItem:
		if n.Tool != item.mcp.Tool || len(n.Namespace) != 0 && string(n.Namespace) != "null" ||
			item.inputBound && n.Arguments != nil && !item.matchesInput(n.Arguments) {
			return errors.New("Codex dynamic tool item changed its target")
		}
		// Dynamic arguments and response contents belong only to the RPC.
	case "reasoning":
		for index, text := range n.Summary {
			suffix, err := item.suffix(index, text)
			if err != nil {
				return err
			}
			p.emitText("thinking", suffix)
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
		p.emit(driver.Event{Type: "tool_end", Tool: name, Text: status, ToolCall: item.marker, ToolEvidence: proof})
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
		if n.Arguments != nil && (n.Tool == "task_batch" || n.Tool == "task_notebook" || n.Tool == "task") {
			item.inputProof = new(dynamicInputFingerprint(n.Arguments))
		}
	case "commandExecution":
		target := commandTarget{cwd: n.Cwd}
		if n.Source == "unifiedExecStartup" {
			target.processID = n.Process
		}
		if item.started && item.terminal != target &&
			(item.terminal.cwd != target.cwd || item.terminal.processID != "" || target.processID == "") {
			return driver.RuntimeIssue{Reason: "approval", Cause: errors.New("Codex command item changed its terminal target")}
		}
		item.terminal = target
	case "fileChange":
		if item.started && !reflect.DeepEqual(item.changes, n.Changes) {
			return driver.RuntimeIssue{Reason: "approval", Cause: errors.New("Codex file item changed its approval targets")}
		}
		item.changes = n.Changes
	case "mcpToolCall":
		if item.started && item.mcp != n.mcpTarget {
			return driver.RuntimeIssue{Reason: "approval", Cause: errors.New("Codex MCP item changed its approval target")}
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
		p.emit(driver.Event{Type: "tool_progress", Tool: toolName(kind), ToolCall: item.marker})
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
	item.part(index).WriteString(delta)
	if kind == "reasoning" || item.channel == "thinking" {
		p.emitText("thinking", delta)
		item.sent += len(delta)
	} else if item.channel == "" {
		if p.preview != item {
			p.clearPreview()
			p.preview = item
		}
		p.emitText(driver.EventMessagePreview, delta)
	} else {
		p.publishMessages()
	}
	return nil
}

func (item *projectedItem) part(index int) *strings.Builder {
	if item.parts == nil {
		item.parts = make(map[int]*strings.Builder)
	}
	part := item.parts[index]
	if part == nil {
		part = new(strings.Builder)
		item.parts[index] = part
	}
	return part
}

func (item *projectedItem) suffix(index int, full string) (string, error) {
	if part := item.parts[index]; part != nil {
		var ok bool
		full, ok = strings.CutPrefix(full, part.String())
		if !ok {
			return "", errors.New("Codex completed text disagrees with its streamed prefix")
		}
	}
	return full, nil
}

func (p *turnProjection) message(item *projectedItem, n itemNotice, done bool) error {
	item.silent = item.silent || len(n.Questions) != 0
	phase := string(n.Phase)
	if phase != "" && phase != "null" && phase != `"final_answer"` {
		// An explicit non-final phase at either boundary rules out final evidence.
		if item == p.finalItem {
			p.finalItem = nil
		}
		if item.channel == "delta" && item.sent != 0 {
			return errors.New("Codex changed the phase of a streamed answer")
		}
		item.channel = "thinking"
	}
	if done && !item.silent {
		suffix, err := item.suffix(0, n.Text)
		if err != nil {
			return err
		}
		item.part(0).WriteString(suffix)
		if item == p.finalItem && (!p.childFinal || phase == `"final_answer"`) {
			p.final = n.Text
		}
	}
	// A late phase can promote a preview only after its prefix is verified.
	if phase == `"final_answer"` && item.channel == "" {
		item.channel = "delta"
	}
	if p.preview == item && (item.channel != "" || item.silent || done) {
		p.clearPreview()
	}
	item.started, item.finished = true, done
	// Process updates can overlap a reply without delaying or splitting it.
	if item.channel == "thinking" && !item.silent {
		if part := item.parts[0]; part != nil {
			p.emitText("thinking", part.String()[item.sent:])
			item.sent = part.Len()
		}
		if done {
			item.parts = nil
		}
	}
	p.publishMessages()
	return nil
}

func (p *turnProjection) clearPreview() {
	if p.preview != nil {
		p.emit(driver.Event{Type: driver.EventMessagePreview})
		p.preview = nil
	}
}

func (p *turnProjection) finishMessages(completed bool) {
	if p.ended {
		return
	}
	p.ended = true
	p.clearPreview()
	if !completed {
		// Unfinished previews can no longer be classified. Keep later answers.
		p.messages = slices.DeleteFunc(p.messages, func(item *projectedItem) bool {
			return !item.finished && item.channel == ""
		})
	}
	p.publishMessages()
}

// Keep each answer contiguous even if a later item finishes first. An
// unphased stream becomes an ordinary reply only on item completion or a
// successful turn end. Neither fallback provides ChildFinal evidence.
func (p *turnProjection) publishMessages() {
	for len(p.messages) != 0 {
		item := p.messages[0]
		if item.silent || item.channel == "thinking" {
			p.messages = p.messages[1:]
			continue
		}
		if item.channel == "" && !item.finished && !p.ended {
			return
		}
		if part := item.parts[0]; part != nil && part.Len() > item.sent {
			text := part.String()[item.sent:]
			if item.sent == 0 && p.hasAnswer {
				text = "\n\n" + text
			}
			p.hasAnswer = true
			if !p.workflowPlanet {
				p.text.WriteString(text)
			}
			p.emitText("delta", text)
			item.sent = part.Len()
		}
		if !item.finished && !p.ended {
			return
		}
		item.parts = nil
		p.messages = p.messages[1:]
	}
}

func (p *turnProjection) emitText(kind, text string) {
	// Each UTF-8 byte can grow to at most six JSON bytes. The remaining
	// space in a 256 KiB line covers driver, log and CRC metadata.
	const chunkBytes = 32 << 10
	for len(text) > 0 {
		end := min(len(text), chunkBytes)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		p.emit(driver.Event{Type: kind, Text: text[:end]})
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

// Ordinary turns and resume use the window only for display. Isolated
// routing decodes turnNotice directly and retains its strict window type.
func readTokenUsage(raw json.RawMessage) *tokenUsage {
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(raw) != nil || hasConfigAlias(fields, "threadId", "turnId", "tokenUsage") {
		return nil
	}
	usage, _ := fields["tokenUsage"].(providerconfig.Fields)
	if hasConfigAlias(usage, "total", "last", "modelContextWindow") {
		return nil
	}
	for _, key := range []string{"total", "last"} {
		counts, _ := usage[key].(providerconfig.Fields)
		if hasConfigAlias(counts, "totalTokens", "inputTokens", "cachedInputTokens", "cacheWriteInputTokens", "outputTokens", "reasoningOutputTokens") {
			return nil
		}
	}
	var notice struct {
		TokenUsage struct {
			Total *tokenBreakdown `json:"total"`
			Last  *tokenBreakdown `json:"last"`
		} `json:"tokenUsage"`
	}
	if json.Unmarshal(raw, &notice) != nil {
		return nil
	}
	u := &tokenUsage{Total: notice.TokenUsage.Total, Last: notice.TokenUsage.Last}
	window, _ := usage["modelContextWindow"].(json.Number)
	if n, err := window.Int64(); err == nil && n > 0 {
		u.ModelContextWindow = providerapi.TokenCount(n)
	}
	return u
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
	if !validItemID(owner.TurnID) {
		return invalidUsage()
	}
	delta, _, err := h.usageBase.advance(readTokenUsage(message.Params))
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
		p.contextRoom = new(int64(notice.ModelContextWindow - used))
		p.emit(driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{
			UsedTokens: used, WindowTokens: notice.ModelContextWindow,
		}})
	} else if p.contextRoom != nil {
		p.contextRoom = nil
		p.emit(driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{Cleared: true}})
	}
	return nil
}
