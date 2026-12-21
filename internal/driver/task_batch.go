package driver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func taskBatchDescription(lang promptlang.Language) string {
	return lang.Text("一次委派 2 至 8 个互不依赖、修改范围不重叠的新子任务。每项按 task 提供 prompt 和 independent=true。禁止续接、嵌套、工作流或把写操作说成只读。按原序逐项核对结果，禁止自动重发。",
		"Delegate 2 to 8 independent new tasks with non-overlapping writes. Use task arguments with prompt and independent=true for each. No resumes, nesting or workflows. Never describe writes as read-only. Check each result in input order. Do not automatically resubmit.")
}

const taskDenied SelectionError = "permission_denied"

// TaskBatch belongs to one queue entry. Only the interaction worker decides
// and consumes it. The host still admits each child independently.
type TaskBatch struct {
	work     []TaskWork
	results  []TaskResult
	approved bool
	consumed bool
}

// Deadline is the original transport deadline, including any SDK preflight.
func (b *TaskBatch) Deadline() time.Time { return b.work[0].Deadline }

func ParseTaskBatch(raw json.RawMessage, deadline time.Time, withdraw context.Context) (*TaskBatch, error) {
	var tasks []json.RawMessage
	if decodeTaskFields(raw, map[string]any{"tasks": &tasks}) != nil || len(tasks) < 2 || len(tasks) > 8 {
		return nil, InvalidSelection
	}
	b := &TaskBatch{work: make([]TaskWork, len(tasks)), results: make([]TaskResult, len(tasks))}
	for i, item := range tasks {
		work, err := ParseHostedTask(item, false)
		if err != nil || !work.IndependentNew() {
			return nil, InvalidSelection
		}
		work.Deadline, work.Withdraw = deadline, withdraw
		b.work[i] = work
	}
	return b, nil
}

// A decision stays attached to this parsed request. Only the live approval
// detail contains the preview. The ledger records the effect and decision.
func (b *TaskBatch) Approve(ctx context.Context, opts TurnOptions, request string) error {
	if b.approved || b.consumed || opts.Approve == nil || request == "" {
		return ApprovalUnavailable
	}
	for i, w := range b.work {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if !time.Now().Before(w.Deadline) {
			b.results[i].Err = context.DeadlineExceeded
			continue
		}
		raw, _ := json.Marshal([]any{opts.Tasks.Parent, request, i, w.Spec, w.Prompt})
		fingerprint := sha256.Sum256(raw)
		preview := fmt.Sprintf("%q", batchPrefix(w.Prompt, 512))
		summary := fmt.Sprintf(opts.PromptLanguage.Text("分派子任务 %d/%d [%x] %s", "Delegate task %d/%d [%x] %s"),
			i+1, len(b.work), fingerprint[:8], preview)
		decision, err := opts.Approve(ctx, ApprovalRequest{Effects: Task, Summary: summary, TaskDeadline: w.Deadline})
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case errors.Is(err, context.DeadlineExceeded):
			b.results[i].Err = context.DeadlineExceeded
		case err != nil:
			return err
		case decision == Deny:
			b.results[i].Err = taskDenied
		case decision != Allow:
			return ApprovalUnavailable
		}
	}
	b.approved = true
	return nil
}

func (b *TaskBatch) Dispatch(ctx context.Context, host MCPTaskHost) (TaskResult, error) {
	if b.consumed {
		return TaskResult{}, BindingMismatch
	}
	b.consumed = true
	var work []TaskWork
	var indices []int
	for i, item := range b.work {
		switch {
		case b.results[i].Err != nil:
			continue
		case item.Withdraw != nil && item.Withdraw.Err() != nil:
			b.results[i].Err = context.Canceled
		case !time.Now().Before(item.Deadline):
			b.results[i].Err = context.DeadlineExceeded
		default:
			work = append(work, item)
			indices = append(indices, i)
		}
	}
	if len(work) != 0 && ctx.Err() == nil {
		results, err := host.DispatchTasks(ctx, work)
		if err != nil {
			return TaskResult{}, err
		}
		if len(results) != len(indices) {
			return TaskResult{}, InvalidSelection
		}
		for j, i := range indices {
			b.results[i] = results[j]
		}
	}
	if ctx.Err() != nil {
		return TaskResult{}, context.Cause(ctx)
	}
	return TaskResult{Batch: b}, nil
}

func batchPrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// All three transports send one JSON string inside a 1 MiB JSONL frame.
// Charge the escaped ID and text, reserving space for the fixed envelope,
// Claude's bounded control ID and the delimiter. Only reduce child text.
func (b *TaskBatch) Text(lang promptlang.Language, id json.RawMessage) string {
	wireID, _ := json.Marshal(id)
	available := (1 << 20) - len(wireID) - 2048
	rows := make([]map[string]any, len(b.results))
	now := time.Now()
	for i, result := range b.results {
		if !now.Before(b.work[i].Deadline) {
			// Preserve the receipt, never a stale body or startup diagnostic.
			result = TaskResult{Node: result.Node, Err: context.DeadlineExceeded}
		}
		out := result.ForToolIn(lang)
		data := make(map[string]string)
		out.Node.AddReceipt(data)
		out.AddToolError(data, "task_failed")
		status := "completed"
		switch {
		case out.Err == taskDenied:
			status = "denied"
		case errors.Is(out.Err, context.Canceled):
			status = "cancelled"
		case out.Err != nil:
			status = "failed"
		}
		row := map[string]any{"index": i, "status": status}
		for k, v := range data {
			row[k] = v
		}
		text := strings.ToValidUTF8(out.Text, "")
		row["result"] = batchPrefix(text, MaxTaskResultBytes)
		if row["result"] != out.Text {
			row["truncated"] = true
		}
		rows[i] = row
	}
	for limit := MaxTaskResultBytes; ; {
		raw, _ := json.Marshal(map[string]any{"results": rows})
		quoted, _ := json.Marshal(string(raw))
		if len(quoted) <= available || limit == 0 {
			return string(raw)
		}
		limit /= 2
		for _, row := range rows {
			if s := row["result"].(string); len(s) > limit {
				row["result"], row["truncated"] = batchPrefix(s, limit), true
			}
		}
	}
}
