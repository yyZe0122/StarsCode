package agent

import (
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func privateNotebook(name string) bool {
	return name == "task_notebook" || name == "mcp__starscode__task_notebook"
}

// The durable transcript retains tool pairing but no notebook arguments,
// provider copies of them, or private pages. Only the current inference loop
// replays the original signed blocks, keyed by the leased append's message ID.
type notebookView map[int64]providerapi.Message

// Pack counts only actual user turns, excluding its synthetic continuation.
// A steer must not displace the still-unanswered request in a narrow window.
func (v notebookView) droppedInput(records []session.Record, dropped int) bool {
	for _, r := range records {
		if dropped == 0 {
			break
		}
		if r.Message.Role == providerapi.RoleUser {
			if _, pinned := v[r.ID]; pinned {
				return true
			}
			dropped--
		}
	}
	return false
}

// A Core admission owns the pinned inputs and publication for one attempt.
func (o RunOptions) privatePlanet() bool {
	return o.WorkflowPlanet && o.Tasks.Parent.Seq > 0
}

func (o RunOptions) notebookArchive(message providerapi.Message) (providerapi.Message, bool) {
	if o.privatePlanet() {
		// A call or reasoning block can quote the same one-use feedback as
		// the final answer. Keep only tool pairing across attempts.
		stored := providerapi.Message{Role: message.Role, Content: `{"private":true}`, ToolCalls: slices.Clone(message.ToolCalls)}
		for i := range stored.ToolCalls {
			stored.ToolCalls[i].Arguments = "{}"
		}
		return stored, len(stored.ToolCalls) != 0
	}
	changed := false
	for i, call := range message.ToolCalls {
		if privateNotebook(call.Name) || o.Tasks.WorkflowStar && call.Name == "task" {
			if !changed {
				message.ToolCalls = slices.Clone(message.ToolCalls)
				message.Replay = nil
				changed = true
			}
			message.ToolCalls[i].Arguments = "{}"
		}
	}
	return message, changed
}

// Never let a summary consume a newly returned private page before the
// receiving model has had a chance to see it. Both compactors see placeholders.
func (v notebookView) compactable(records []session.Record) []session.Record {
	if len(v) != 0 {
		// Keep a pending first request intact. A planet's private user
		// frame stays pinned for the entire attempt, including any review.
		for i, record := range records {
			if msg, ok := v[record.ID]; ok && msg.Role == providerapi.RoleUser {
				return records[:i]
			}
		}
		for i := len(records) - 1; i >= 0; i-- {
			if records[i].Message.Role == providerapi.RoleAssistant {
				if _, private := v[records[i].ID]; private {
					return records[:i]
				}
				break
			}
		}
	}
	return records
}

func notebookPages(calls []providerapi.ToolCall, results []tools.Result) map[string]*driver.NotebookResult {
	var pages map[string]*driver.NotebookResult
	for i, call := range calls {
		if page := results[i].Recall; (call.Name == "task_notebook" || call.Name == "task") && page != nil && page.Received != nil && !results[i].Failed {
			if pages == nil {
				pages = make(map[string]*driver.NotebookResult)
			}
			pages[call.ID] = page
		}
	}
	return pages
}

// Only the first accepted stream event for a request containing the exact,
// untrimmed page proves delivery. An overflow or failed request proves nothing.
func notebookReceipt(messages []providerapi.Message, pages map[string]*driver.NotebookResult) error {
	start := len(messages)
	for start > 0 && messages[start-1].Role != providerapi.RoleAssistant {
		start--
	}
	for _, m := range messages[start:] {
		if page := pages[m.ToolCallID]; m.Role == providerapi.RoleTool && page != nil && m.Content == page.JSON {
			if page.Received() != nil {
				return driver.NotebookFailed
			}
			delete(pages, m.ToolCallID)
		}
	}
	return nil
}

// Add the untrusted data only to the packed view. A separate user message
// before the latest input preserves media and assistant/tool adjacency.
func (o RunOptions) restoreNotebook(ctx context.Context, packed *contextpack.PackResult, window contextpack.Budget) error {
	room := int64(driver.MaxNotebookContextBytes)
	if window.Known {
		remaining := window.Tokens - packed.EstimateTokens - contextpack.PerMessageOverhead
		if remaining <= 0 {
			return nil
		}
		if remaining < room/contextpack.CharsPerToken {
			room = remaining * contextpack.CharsPerToken
		}
	}
	data, err := o.NotebookContext.Pack(ctx, o.PromptLanguage, int(room), func(block string) bool {
		return !window.Known || packed.EstimateTokens+contextpack.PerMessageOverhead+contextpack.EstimateText(block) <= window.Tokens
	})
	if err != nil || data == "" {
		return err
	}
	// A native summary may consume the last user input. Keep the canonical
	// replay first and the remaining assistant/tool batches together after it.
	index := 0
	for index < len(packed.Messages) {
		m := packed.Messages[index]
		if m.Role != providerapi.RoleSystem && (m.Replay == nil || !m.Replay.Canonical) {
			break
		}
		index++
	}
	for i := len(packed.Messages) - 1; i >= 0; i-- {
		if packed.Messages[i].Role == providerapi.RoleUser {
			index = i
			break
		}
	}
	m := providerapi.Message{Role: providerapi.RoleUser, Content: data}
	packed.Messages = slices.Insert(packed.Messages, index, m)
	packed.EstimateTokens += contextpack.EstimateMessage(m)
	return nil
}
