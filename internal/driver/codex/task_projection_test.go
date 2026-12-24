package codex

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestCodexTaskProjection(t *testing.T) {
	prefix := strings.Repeat("x", driver.MaxTaskResultBytes-1)
	child := driver.TaskResult{Text: prefix + "界"}
	child.Node.TaskID = "child"
	page := driver.TaskResult{Text: `{"artifact":"` + prefix + `"}`}
	page.TrackWorkflowDelivery(func() error { t.Fatal("premature receipt"); return nil })
	workflow := &driver.WorkflowAction{Action: "step"}
	const models = `{ "models": [] }`
	for _, tc := range []struct {
		req  serverInteraction
		out  driver.TaskResult
		ok   bool
		want string
	}{
		{serverInteraction{}, child, true, `{"result":"` + prefix + `","task_id":"child"}`},
		{serverInteraction{}, driver.TaskResult{Err: errors.New("PRIVATE")}, false, `{"error":"task_failed","result":""}`},
		{serverInteraction{models: &driver.ListModelsArguments{}}, driver.TaskResult{Models: models}, true, models},
		{serverInteraction{task: &driver.TaskWork{Workflow: workflow}}, page, true, page.Recall.JSON},
		{serverInteraction{task: &driver.TaskWork{Workflow: workflow, Deadline: time.Now().Add(-time.Minute)}}, page, false,
			`{"error":"deadline_exceeded","result":""}`},
	} {
		reply := tc.req.taskResponse(tc.out, "en")
		if reply.Success != tc.ok || len(reply.Content) != 1 || reply.Content[0] != (inputText{Type: "inputText", Text: tc.want}) {
			t.Fatalf("unexpected dynamic reply, expected success=%t and %d bytes", tc.ok, len(tc.want))
		}
	}
}

func TestCodexTaskProjectionFailedWrite(t *testing.T) {
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	rpc := transport{process: &proctree.InteractiveProcess{Process: &proctree.Process{}, Stdin: writer},
		incoming: make(chan rpcRead), writeSlot: make(chan struct{}, 1)}
	h := Handle{ref: "thread", recallRegistered: true, rpc: &rpc}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}, emit: func(driver.Event) {}}
	var calls, received int
	opts := driver.TurnOptions{RecallContext: func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
		calls++
		return driver.RecallResult{JSON: `{"items":["PRIVATE"]}`, Received: func() error { received++; return nil }}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	jobs, answers, done := startInteractionWorker(ctx, opts)
	early := []rpcMessage{recallNotice("one", false, ""), recallMessage("one", 1)}
	err := h.receiveTurn(ctx, &turn, early, jobs, answers, opts.Tasks)
	cancel()
	<-done
	if err == nil || !strings.Contains(err.Error(), "response write failed") || strings.Contains(err.Error(), "PRIVATE") || calls != 1 || received != 0 {
		t.Fatalf("calls=%d receipts=%d write error=%v", calls, received, err)
	}
}
