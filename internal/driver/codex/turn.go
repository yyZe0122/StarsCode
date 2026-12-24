package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

type turnRef struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type turnState struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type inputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type turnStartParams struct {
	ThreadID  string       `json:"threadId"`
	Input     [1]inputText `json:"input"`
	Effort    string       `json:"effort,omitempty"`
	handoff   bool
	requestID string
}

type echoedItem struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

func (item echoedItem) matches(input string, size int) bool {
	var content []struct {
		Type string          `json:"type"`
		Text json.RawMessage `json:"text"`
	}
	if item.Type != "userMessage" || json.Unmarshal(item.Content, &content) != nil ||
		len(content) != 1 || content[0].Type != "text" {
		return false
	}
	var text string
	body := content[0].Text
	return size-len(body) <= maxRPCLine && json.Unmarshal(body, &text) == nil && text == input &&
		(!strings.ContainsRune(text, utf8.RuneError) || driver.ValidJSONUnicode(body))
}

// Only the echoed text may use the extra space. Keep turn ownership so the
// normal start-response and early-notice checks still run before the receipt.
func (start *turnStartParams) compactEcho(m *rpcMessage, size int) bool {
	raw := &m.Params
	switch m.Method {
	case "":
		if string(m.ID) != start.requestID || m.Error != nil {
			return false
		}
		raw = &m.Result
	case "item/started", "item/completed", "turn/started", "turn/completed":
		if m.ID != nil {
			return false
		}
	default:
		return false
	}
	var notice struct {
		turnRef
		Item echoedItem `json:"item"`
		Turn struct {
			turnState
			Items []echoedItem `json:"items"`
		} `json:"turn"`
	}
	if json.Unmarshal(*raw, &notice) != nil || (m.Method != "" || notice.ThreadID != "") && notice.ThreadID != start.ThreadID {
		return false
	}
	if m.Method == "item/started" || m.Method == "item/completed" {
		if !validItemID(notice.TurnID) || !notice.Item.matches(start.Input[0].Text, size) {
			return false
		}
		*raw, _ = json.Marshal(notice.turnRef)
		return true
	}
	if !validItemID(notice.Turn.ID) {
		return false
	}
	for _, entry := range notice.Turn.Items {
		if entry.matches(start.Input[0].Text, size) {
			*raw, _ = json.Marshal(struct {
				ThreadID string    `json:"threadId,omitempty"`
				Turn     turnState `json:"turn"`
			}{notice.ThreadID, notice.Turn.turnState})
			return true
		}
	}
	return false
}

type injectedMessage struct {
	Type    string      `json:"type"`
	Role    string      `json:"role"`
	Content []inputText `json:"content"`
}

const (
	rulesReplace = "StarsCode rules for the immediately following turn only. These rules supersede all previous StarsCode rules."
	rulesClear   = "For the immediately following turn, clear all previous StarsCode rules. There are no StarsCode rules for this turn."
)

func (h *Handle) injectRules(ctx context.Context, opts driver.TurnOptions) error {
	content := []inputText{{Type: "input_text", Text: h.promptLanguage.Text("仅对紧接的这一轮清空此前所有 StarsCode 规则。本轮没有 StarsCode 规则。", rulesClear)}}
	if h.rules.Text != "" {
		if opts.RulesApplied == nil {
			return errors.New("Codex requires a rule receipt callback")
		}
		content = []inputText{{"input_text", h.promptLanguage.Text("以下 StarsCode 规则仅适用于紧接的这一轮，取代此前所有 StarsCode 规则。", rulesReplace)}, {"input_text", h.rules.Text}}
	}
	// Keep the rules in their own input_text. The turn header is refreshed
	// even when clearing rules on a resumed thread with a frozen tool list.
	if h.workflowStar && h.resuming {
		// A resumed thread keeps the original tool description, even after
		// the user switches languages for a new supervision turn.
		guidance, _ := driver.HostToolTextFor(h.promptLanguage, "task", true, h.retainedWorkflowTools)
		content[0].Text = guidance + "\n\n" + content[0].Text
	} else if h.delegation != "" && !opts.Tasks.WorkflowStar && !opts.WorkflowPlanet {
		content[0].Text = h.delegation + "\n\n" + content[0].Text
	}
	receipt, err := h.rpc.call(ctx, "thread/inject_items", map[string]any{
		"threadId": h.ref, "items": []injectedMessage{{Type: "message", Role: "developer", Content: content}},
	}, h.observeBeforeTurn, nil)
	if err != nil {
		return err
	}
	var confirmed map[string]json.RawMessage
	if !bytes.HasPrefix(bytes.TrimSpace(receipt), []byte("{")) || json.Unmarshal(receipt, &confirmed) != nil || len(confirmed) != 0 {
		return driver.RuntimeIssue{Reason: "receipt", Cause: errors.New("Codex thread/inject_items did not acknowledge the rules")}
	}
	if h.rules.Text != "" {
		if err := opts.RulesApplied(h.rules.SHA256()); err != nil {
			return driver.RuntimeIssue{Reason: "receipt", Cause: fmt.Errorf("Codex rules receipt commit: %w", err)}
		}
	}
	return nil
}

func (h *Handle) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (text string, err error) {
	if !h.ran.CompareAndSwap(false, true) {
		return "", errors.New("Codex handle already ran a turn")
	}
	// Resume happens before Core admits the turn. Publish any recovered
	// baseline now, then track advances while verifying and injecting rules.
	if h.resuming && opts.CommitUsageBaseline != nil {
		h.commitBaseline = opts.CommitUsageBaseline
		if err := h.commitBaseline(h.ref, h.usageBase.usage(0)); err != nil {
			return "", err
		}
	}
	if opts.Approve == nil || opts.Ask == nil {
		return "", driver.ApprovalUnavailable
	}
	if h.workflowStar != opts.Tasks.WorkflowStar || h.retainedWorkflowTools != opts.Tasks.RetainedWorkflowTools || !h.hostTools().Ready(opts) {
		return "", driver.PermissionUnsupported
	}
	if opts.ResolveImport != nil || h.resumeTurn != "" && opts.Handoff == nil {
		return "", driver.InvalidHandoff
	}
	if opts.Handoff != nil {
		if h.resuming && h.resumeTurn == "" || opts.HandoffApplied == nil || opts.Handoff.Bytes() == 0 ||
			opts.Media != nil || len(opts.Attachments) != 0 || opts.WorkflowPlanet || opts.Tasks.WorkflowStar ||
			!driver.ValidHandoffInput(input) {
			return "", driver.InvalidHandoff
		}
		input = opts.Handoff.UserMessage(input)
	}
	refs, err := turnImages(opts)
	if err != nil {
		return "", err
	}
	var imageDir string
	if len(refs) != 0 {
		imageDir, err = os.MkdirTemp("", "starscode-codex-*")
		if err != nil {
			return "", errors.New("could not create private Codex image directory")
		}
		// Register before transport teardown so cancellation closes the
		// app-server before removing files it might still be reading.
		defer func() {
			if os.RemoveAll(imageDir) != nil {
				err = errors.Join(err, errors.New("could not remove temporary Codex images"))
			}
		}()
	}
	h.rpc.failTurn = opts.Tasks.Cancel
	h.rpc.bindTurnCleanup(ctx)
	work, cancelWork := context.WithCancelCause(ctx)
	var workerDone <-chan struct{}
	defer func() {
		if err != nil {
			err = h.rpc.sealTurn(ctx, err)
		}
		cancelWork(err)
		deadline := time.Now().Add(turnTeardownGrace)
		var trigger driver.Cancellation
		if errors.As(err, &trigger) {
			deadline = trigger.At.Add(turnTeardownGrace)
		}
		cleanup, cancel := proctree.TeardownContext(ctx, deadline)
		defer cancel()
		if err != nil {
			_ = h.Close(cleanup)
		}
		if workerDone != nil {
			select {
			case <-workerDone:
			case <-cleanup.Done():
				err = errors.Join(err, errors.New("Codex interaction worker did not return before teardown cutoff"))
			}
		}
		if opts.WorkflowPlanet && err != nil {
			text = ""
		}
	}()
	var params any = turnStartParams{
		ThreadID: h.ref, Input: [1]inputText{{Type: "text", Text: input}},
		Effort: h.effort, handoff: opts.Handoff != nil,
	}
	if len(refs) != 0 {
		items, err := imageInputs(ctx, imageDir, input, refs, opts.ReadMedia)
		if err != nil {
			return "", err
		}
		params = imageTurnStartParams{ThreadID: h.ref, Input: items, Effort: h.effort}
	}
	if opts.NotebookContext != nil && opts.Handoff == nil {
		params, err = withNotebookInput(ctx, opts, params)
		if err != nil {
			return "", err
		}
	}
	if err := h.verifyTurns(ctx, ""); err != nil {
		return "", err
	}
	if err := h.rpc.checkEffort(); err != nil {
		return "", err
	}
	if err := h.injectRules(ctx, opts); err != nil {
		return "", err
	}
	var pending []rpcMessage
	var pendingSize int
	var earlyTurn string
	buffer := func(message rpcMessage) error {
		pendingSize += message.size()
		if len(pending) == maxQueuedMessages || pendingSize > maxQueuedBytes {
			return errors.New("too many Codex messages before turn/start response")
		}
		pending = append(pending, message)
		return nil
	}
	startCtx := ctx
	if opts.Handoff != nil {
		var cancel context.CancelFunc
		startCtx, cancel = context.WithTimeout(ctx, startupWait)
		defer cancel()
		defer h.rpc.handoff.Store(nil)
	}
	if err := h.verifyTurns(startCtx, ""); err != nil {
		return "", err
	}
	h.commitBaseline = nil
	request := rpcRequest{Method: "turn/start", Params: params, dispatch: func() error {
		if err := h.rpc.checkEffort(); err != nil {
			return err
		}
		return opts.ModelCall.Start("", "", "", true)
	}}
	raw, err := h.rpc.callRequest(startCtx, request, func(message rpcMessage) error {
		earlyStart := message.Method == "turn/started"
		if h.resumeTurn != "" && historyChanged(message.Method) && unexpectedTurn(message, h.ref, "") {
			return errors.New("Codex thread rolled back during handoff")
		}
		if !earlyStart && !projectedMethod(message.Method) && message.Method != requestResolved {
			return nil
		}
		var owner struct {
			ThreadID string    `json:"threadId"`
			Turn     turnState `json:"turn"`
		}
		if json.Unmarshal(message.Params, &owner) != nil {
			return errors.New("invalid early Codex turn notification")
		}
		if owner.ThreadID != h.ref {
			return nil
		}
		if earlyStart {
			// A start notification on the bound, previously idle thread
			// supplies an interrupt target while its response is in flight.
			if !validItemID(owner.Turn.ID) || owner.Turn.ID == h.resumeTurn || owner.Turn.Status != "inProgress" ||
				(earlyTurn != "" && earlyTurn != owner.Turn.ID) {
				h.active.Store(nil)
				return errors.New("invalid early Codex turn identity")
			}
			earlyTurn = owner.Turn.ID
			h.active.Store(&owner.Turn.ID)
			return nil
		}
		return buffer(message)
	}, buffer)
	if err != nil {
		if opts.Handoff != nil {
			return "", fmt.Errorf("%w: %w", driver.HandoffUnconfirmed, err)
		}
		return "", err
	}
	var reply struct {
		Turn     turnState `json:"turn"`
		ThreadID string    `json:"threadId"`
	}
	if json.Unmarshal(raw, &reply) != nil || !validItemID(reply.Turn.ID) || reply.Turn.Status != "inProgress" ||
		reply.ThreadID != "" && reply.ThreadID != h.ref || reply.Turn.ID == h.resumeTurn {
		return "", turnStartFailure(opts.Handoff, "invalid Codex turn/start response")
	}
	if earlyTurn != "" && reply.Turn.ID != earlyTurn {
		h.active.Store(nil)
		return "", turnStartFailure(opts.Handoff, "Codex turn/start disagrees with its start notification")
	}
	h.active.Store(&reply.Turn.ID)
	if opts.Handoff != nil {
		ref := turnRef{h.ref, reply.Turn.ID}
		if !handoffNoticesMatch(pending, ref) {
			return "", turnStartFailure(opts.Handoff, "early Codex messages disagree with the started turn")
		}
		if err := opts.HandoffApplied(opts.Handoff.SHA256()); err != nil {
			return "", driver.RuntimeIssue{Reason: "receipt", Cause: fmt.Errorf("Codex handoff receipt commit: %w", err)}
		}
	}
	emit := opts.Emit
	if emit == nil {
		emit = func(driver.Event) {}
	}
	turn := turnProjection{
		steering: opts.Steering, workflowStar: h.workflowStar,
		threadID: h.ref, turnID: reply.Turn.ID, items: make(map[string]*projectedItem), workspace: h.workspace,
		total: h.usageBase, freshUsage: !h.resuming, emit: emit, workflowPlanet: opts.WorkflowPlanet, childFinal: opts.ChildFinal != nil && !opts.WorkflowPlanet,
	}
	jobs, answers, done := startInteractionWorker(work, opts)
	workerDone = done
	err = h.receiveTurn(work, &turn, pending, jobs, answers, opts.Tasks)
	if opts.WorkflowPlanet {
		return turn.final, err
	}
	if err == nil {
		h.rpc.handoff.Store(nil)
		err = h.verifyTurns(work, turn.turnID)
	}
	if err == nil && opts.CommitProgress != nil && h.toolsSHA256 != "" {
		err = opts.CommitProgress(driver.ResumePoint{TurnID: turn.turnID, ToolsSHA256: h.toolsSHA256})
	}
	if err == nil && turn.childFinal && turn.final != "" {
		opts.ChildFinal(turn.final)
	}
	return turn.text.String(), err
}

func withNotebookInput(ctx context.Context, opts driver.TurnOptions, params any) (any, error) {
	// Include paths, effort, an upper bound for the RPC ID, and the LF.
	raw, err := json.Marshal(rpcRequest{ID: math.MaxInt64, Method: "turn/start", Params: params})
	if err != nil {
		return nil, driver.InvalidSelection
	}
	room := maxRPCLine - len(raw) - 1
	switch p := params.(type) {
	case turnStartParams:
		p.Input[0].Text, err = opts.NotebookInput(ctx, p.Input[0].Text, room)
		return p, err
	case imageTurnStartParams:
		if p.Input[0].Type == "text" {
			p.Input[0].Text, err = opts.NotebookInput(ctx, p.Input[0].Text, room)
		} else {
			var text string
			text, err = opts.NotebookInput(ctx, "", room-len(`{"type":"text","text":""},`))
			if text != "" {
				p.Input = append([]turnInput{{Type: "text", Text: text}}, p.Input...)
			}
		}
		return p, err
	}
	return nil, driver.InvalidSelection
}

func turnStartFailure(handoff *driver.Handoff, detail string) error {
	if handoff != nil {
		return fmt.Errorf("%w: %s", driver.HandoffUnconfirmed, detail)
	}
	return errors.New(detail)
}

func handoffNoticesMatch(pending []rpcMessage, ref turnRef) bool {
	for _, message := range pending {
		if message.Method == requestResolved {
			continue // Resolution notices identify a request, not a turn.
		}
		var owner struct {
			turnRef
			Turn turnState `json:"turn"`
		}
		if json.Unmarshal(message.Params, &owner) != nil {
			return false
		}
		if message.Method == "turn/completed" {
			owner.TurnID = owner.Turn.ID
		}
		if owner.turnRef != ref {
			return false
		}
	}
	return true
}

func validItemID(id string) bool { return len(id) <= 128 && driver.SelectionValue(id) }

func projectedMethod(method string) bool {
	switch method {
	case "turn/completed", "item/started", "item/completed", "item/agentMessage/delta",
		"item/reasoning/summaryTextDelta", "item/commandExecution/outputDelta",
		"item/fileChange/outputDelta", "item/mcpToolCall/progress", "thread/tokenUsage/updated":
		return true
	default:
		return false
	}
}

type turnProjection struct {
	steering         *driver.Steering
	threadID, turnID string
	workspace        string
	items            map[string]*projectedItem
	total            tokenCounts
	freshUsage       bool
	contextRoom      *int64
	emit             func(driver.Event)
	text             strings.Builder
	messages         []*projectedItem
	preview          *projectedItem
	hasAnswer        bool
	ended            bool
	workflowPlanet   bool
	workflowStar     bool
	childFinal       bool
	finalItem        *projectedItem
	final            string
}
