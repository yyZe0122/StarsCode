package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestACPTaskProjection(t *testing.T) {
	b := taskBridge{}
	const models = `{ "models": [] }`
	prefix := strings.Repeat("x", driver.MaxTaskResultBytes-1)
	child := driver.TaskResult{Text: prefix + "界"}
	child.Node.TaskID = "child"
	for _, tc := range []struct {
		out    driver.TaskResult
		failed bool
		want   string
	}{
		{child, false, `{"result":"` + prefix + `","task_id":"child"}`},
		{driver.TaskResult{Models: models}, false, models},
		{driver.TaskResult{Models: models, Err: errors.New("PRIVATE")}, true, `{"error":"task_failed","result":""}`},
		{driver.TaskResult{Recall: &driver.RecallResult{JSON: "PRIVATE"}}, false, `{"result":""}`},
	} {
		var data struct {
			IsError *bool
			Content []struct{ Type, Text string }
		}
		if json.Unmarshal(asJSON(b.response(tc.out, nil)), &data) != nil || data.IsError == nil || *data.IsError != tc.failed ||
			len(data.Content) != 1 || data.Content[0].Type != "text" || data.Content[0].Text != tc.want {
			t.Fatalf("unexpected MCP reply, expected failure=%t and %d bytes", tc.failed, len(tc.want))
		}
	}
}

func TestACPTaskProjectionAfterDispatch(t *testing.T) {
	for _, mode := range []string{"withdraw", "write failure"} {
		t.Run(mode, func(t *testing.T) {
			server, peer := net.Pipe()
			defer server.Close()
			defer peer.Close()
			var dispatches, writes int
			b := taskBridge{ctx: t.Context(), tools: driver.HostTools{TaskRegistered: true}}
			b.conn = heldMCPWrite{server, func([]byte) (int, error) {
				writes++
				return 0, io.ErrClosedPipe
			}}
			b.open(time.Minute)
			if !b.enqueue(asJSON(1), "one", map[string]json.RawMessage{
				"name": asJSON("task"), "arguments": asJSON(wireObject{"prompt": "one"}),
			}, time.Now(), 32) {
				t.Fatal("request not queued")
			}
			calls, err := b.take(true)
			if err != nil || len(calls) != 1 {
				t.Fatal("request not admitted", err)
			}
			defer calls[0].cancel()
			results, err := dispatchMCP(t.Context(), calls, driver.TaskHooks{Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
				dispatches++
				return []driver.TaskResult{{Text: "done"}}, nil
			}})
			if err != nil || len(results) != 1 {
				t.Fatal("missing host result", err)
			}
			if mode == "withdraw" {
				b.withdraw("one")
			}
			err = b.writeCall(t.Context(), calls[0], results[0])
			next, fault := b.take(true)
			if dispatches != 1 || len(next) != 0 || mode == "withdraw" && (writes != 0 || err != nil || fault != nil) ||
				mode == "write failure" && (writes != 1 || !errors.Is(err, errMCPWrite) || !errors.Is(fault, errMCPWrite)) {
				t.Fatalf("dispatches=%d writes=%d queued=%d error=%v fault=%v", dispatches, writes, len(next), err, fault)
			}
		})
	}
}
