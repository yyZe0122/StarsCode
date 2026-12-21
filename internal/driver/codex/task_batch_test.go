package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestCodexIndependentQueueStopsAtEachBarrier(t *testing.T) {
	newTask := func(prompt string) serverInteraction {
		return serverInteraction{message: rpcMessage{Method: taskCall}, task: &driver.TaskWork{Prompt: prompt, Independent: true}, verify: func() bool { return true }}
	}
	resume := newTask("resume")
	resume.task.Spec.TaskID = "same-child"
	serial := newTask("serial")
	serial.task.Independent = false
	workflow := newTask("supervise")
	workflow.task.Workflow = &driver.WorkflowAction{Action: "state"}
	for _, barrier := range []serverInteraction{
		resume, serial, workflow, {message: rpcMessage{Method: taskCall}, taskError: driver.InvalidSelection},
		{message: rpcMessage{Method: commandApproval}}, {message: rpcMessage{Method: userInput}},
		{task: &driver.TaskWork{}, models: &driver.ListModelsArguments{}},
		{task: &driver.TaskWork{}, image: &driver.ImageArguments{}},
		{task: &driver.TaskWork{}, recall: &driver.RecallArgs{}},
	} {
		state := turnInteractions{pending: []serverInteraction{
			newTask("a"), newTask("b"), barrier, barrier, newTask("c"), newTask("d"),
		}}
		for _, want := range []int{2, 1, 1, 2} {
			job, invalid := state.nextJob()
			if invalid != nil || max(1, len(job.batch)) != want {
				t.Fatalf("queue crossed barrier %+v", barrier)
			}
			// Simulate successful delivery of all requests selected by nextJob.
			state.pending, state.active = state.pending[want-1:], nil
		}
	}
}

func TestCodexIndependentRequestsKeepReceiptDeadlines(t *testing.T) {
	for _, mode := range []string{"short first", "short last", "parent failed", "wrong count", "withdraw follower"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reader, writer := io.Pipe()
				defer reader.Close()
				rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer},
					incoming: make(chan rpcRead, 3), writeSlot: make(chan struct{}, 1)}
				h := Handle{ref: "12345678-1234-4abc-8234-123456789abc", taskRegistered: true, permission: driver.Task, rpc: &rpc}
				turn := turnProjection{threadID: h.ref, turnID: "turn", items: make(map[string]*projectedItem), emit: func(driver.Event) {}}
				now := time.Now()
				short := 1
				if mode == "short last" {
					short = 2
				}
				var early []rpcMessage
				for i := 1; i <= 2; i++ {
					id := fmt.Sprint(i)
					if err := turn.lifecycle(itemNotice{ID: id, Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task"}}, false); err != nil {
						t.Fatal(err)
					}
					received := now
					if i == short {
						received = now.Add(-9 * time.Second)
					}
					early = append(early, rpcMessage{Method: taskCall, ID: json.RawMessage(id), receivedAt: received,
						Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"turnId":"turn","tool":"task","callId":%q,"arguments":{"prompt":%q,"independent":true}}`, h.ref, id, id))})
				}
				started := make(chan struct{})
				calls := 0
				opts := driver.TurnOptions{}
				opts.Tasks.ToolTimeout = 10 * time.Second
				opts.Tasks.Dispatch = func(parent context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
					calls++
					if len(work) != 2 || work[0].Prompt != "1" || work[1].Prompt != "2" ||
						!work[short-1].Deadline.Equal(now.Add(time.Second)) || !work[2-short].Deadline.Equal(now.Add(10*time.Second)) {
						t.Errorf("wrong dispatch or receipt deadlines: %+v", work)
						return nil, driver.InvalidSelection
					}
					close(started)
					results := []driver.TaskResult{{Text: "one"}, {Text: "two"}}
					switch mode {
					case "parent failed":
						return results, errors.New("private parent failure")
					case "wrong count":
						return results[:1], nil
					case "withdraw follower":
						<-parent.Done()
						return nil, context.Cause(parent)
					}
					time.Sleep(2 * time.Second)
					return results, parent.Err()
				}
				jobs, answers, _ := startInteractionWorker(ctx, opts)
				done := make(chan error, 1)
				go func() {
					done <- h.receiveTurn(ctx, &turn, early, jobs, answers, opts.Tasks)
					writer.Close()
				}()
				if mode == "withdraw follower" {
					<-started
					rpc.incoming <- rpcRead{message: rpcMessage{Method: requestResolved, Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"requestId":2}`, h.ref))}}
				}
				lines := bufio.NewReader(reader)
				if !strings.HasPrefix(mode, "short") {
					line, _ := lines.ReadBytes('\n')
					err := <-done
					if err == nil || len(line) != 0 || strings.Contains(err.Error(), "private") || calls != 1 {
						t.Fatal("failed handoff or withdrawal produced output", calls, err)
					}
					return
				}
				for i := 1; i <= 2; i++ {
					var reply struct {
						ID     int
						Result taskResponse
					}
					line, err := lines.ReadBytes('\n')
					var data map[string]string
					if err != nil || json.Unmarshal(line, &reply) != nil || reply.ID != i || reply.Result.Success == (i == short) ||
						len(reply.Result.Content) != 1 || json.Unmarshal([]byte(reply.Result.Content[0].Text), &data) != nil ||
						i == short && (data["error"] != "deadline_exceeded" || data["result"] != "") ||
						i != short && data["result"] != []string{"one", "two"}[i-1] {
						t.Fatalf("response %d lost its identity or deadline: %s %v", i, line, err)
					}
					rpc.incoming <- rpcRead{message: rpcMessage{Method: requestResolved, Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"requestId":%d}`, h.ref, i))}}
				}
				rpc.incoming <- rpcRead{message: rpcMessage{Method: "turn/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"turn":{"id":"turn","status":"completed"}}`, h.ref))}}
				if err := <-done; err != nil || calls != 1 {
					t.Fatalf("resolved delivery stopped its sibling: %d, %v", calls, err)
				}
			})
		})
	}
}
