package acp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func (p mcpPeer) batchTasks(id any) {
	p.send("tools/call", id, wireObject{"name": "task_batch", "arguments": wireObject{"tasks": []wireObject{
		{"prompt": "first", "independent": true}, {"prompt": "second", "independent": true},
	}}})
}

func TestMCPTaskBatchBoundaryAndWithdrawal(t *testing.T) {
	f, h, p := mcpFixtureWithBatch(t, true)
	dispatch := make(chan []driver.TaskWork, 8)
	release := make(chan struct{}, 8)
	var cancellations atomic.Int32
	done := runMCP(t, t.Context(), h, driver.TurnOptions{Tasks: driver.TaskHooks{
		Cancel: func(driver.Cancellation) { cancellations.Add(1) },
		Dispatch: func(ctx context.Context, items []driver.TaskWork) ([]driver.TaskResult, error) {
			dispatch <- items
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
			results := make([]driver.TaskResult, len(items))
			for i, item := range items {
				results[i].Text = item.Prompt
				if item.Prompt == "second" {
					results[i].Err = errors.New(wireSecret)
				}
			}
			return results, nil
		},
	}})
	p.send("tools/list", "tools", wireObject{})
	var defs struct{ Tools []struct{ Name string } }
	if json.Unmarshal(p.receive("tools", false), &defs) != nil || len(defs.Tools) != 3 || defs.Tools[2].Name != "task_batch" {
		t.Fatal("missing registered batch")
	}
	check := func(want ...string) []driver.TaskWork {
		t.Helper()
		items := waitForResult(t, dispatch)
		if !reflect.DeepEqual(mcpPrompts(items), want) {
			t.Fatalf("queued order = %v, want %v", mcpPrompts(items), want)
		}
		return items
	}
	p.independent(1, "before")
	check("before")
	p.independent(2, "left")
	sent := time.Now()
	p.batchTasks(3)
	p.independent(4, "right")
	p.batchTasks(5)
	p.withdraw(5)
	p.batchTasks("3")
	p.send("tools/call", 6, wireObject{"name": "task_batch", "arguments": wireObject{"tasks": []wireObject{
		{"prompt": "never", "independent": true}, {"prompt": "never", "independent": true, "task_id": "old"},
	}}})
	p.ping("queued")
	release <- struct{}{}
	p.result(1, "")
	check("left")
	release <- struct{}{}
	p.result(2, "")
	work := check("first", "second")
	if !work[0].IndependentNew() || !work[1].IndependentNew() || work[0].Deadline.Before(sent.Add(driver.TaskToolTimeout)) ||
		!work[0].Deadline.Equal(work[1].Deadline) {
		t.Fatal("lost receipt deadline")
	}
	p.withdraw(3)
	p.ping("withdrawn")
	waitForResult(t, work[0].Withdraw.Done())
	waitForResult(t, work[1].Withdraw.Done())
	release <- struct{}{}
	sibling := check("right")
	if sibling[0].Withdraw.Err() != nil {
		t.Fatal("cancelled sibling")
	}
	release <- struct{}{}
	p.result(4, "")
	next := check("first", "second")
	if next[0].Withdraw.Err() != nil || next[1].Withdraw.Err() != nil {
		t.Fatal("cancelled unrelated batch")
	}
	release <- struct{}{}
	var out struct {
		Content []struct{ Text string }
		IsError bool
	}
	var body struct {
		Results []struct {
			Index                 int
			Status, Result, Error string
		}
	}
	if json.Unmarshal(p.receive("3", false), &out) != nil || out.IsError || len(out.Content) != 1 || json.Unmarshal([]byte(out.Content[0].Text), &body) != nil ||
		len(body.Results) != 2 || body.Results[0].Result != "first" || body.Results[1].Status != "failed" || body.Results[1].Index != 1 {
		t.Fatal("lost mixed batch result")
	}
	p.receive(6, true)
	finishMCP(t, f, h, done)
	if cancellations.Load() != 0 || len(dispatch) != 0 {
		t.Fatal("unexpected parent cancellation or retry")
	}
}

func TestMCPTaskBatchNoReplyAfterUnknownWrite(t *testing.T) {
	_, h, p := mcpFixtureWithBatch(t, true, permissionStep{Read: 1, Action: "cancelled"})
	b := h.bridge
	var writes atomic.Int32
	b.writeMu.Lock()
	b.conn = heldMCPWrite{b.conn, func(line []byte) (int, error) {
		writes.Add(1)
		return len(line), errors.New(wireSecret)
	}}
	b.writeMu.Unlock()
	done := runMCP(t, t.Context(), h, driver.TurnOptions{Tasks: driver.TaskHooks{
		Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
			return []driver.TaskResult{{Text: "a"}, {Text: "b"}}, nil
		},
	}})
	p.batchTasks(7)
	result := waitForResult(t, done)
	if !errors.Is(result.err, errMCPWrite) || strings.Contains(result.err.Error(), wireSecret) || result.text != "" || writes.Load() != 1 {
		t.Fatalf("unknown result or retry %v %d", result.err, writes.Load())
	}
	requireTreeClose(t, h)
}
