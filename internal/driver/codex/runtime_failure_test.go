package codex

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestRuntimeReceiptFailure(t *testing.T) {
	for _, echo := range []string{"PRIVATE", "mismatch"} {
		turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}}
		const prefix = `{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","tool":"task_notebook"`
		if _, err := turn.project(rpcMessage{Method: "item/started", Params: json.RawMessage(prefix + `}}`)}); err != nil {
			t.Fatal(err)
		}
		var received int
		result := driver.RecallResult{JSON: "PRIVATE", Received: func() error {
			received++
			return errors.New("PRIVATE callback")
		}}
		turn.items["one"].recall = result.Receipt(t.Context(), time.Now().Add(time.Minute), func() error { return nil })
		complete := rpcMessage{Method: "item/completed", Params: json.RawMessage(prefix +
			`,"status":"completed","success":true,"contentItems":[{"type":"inputText","text":"` + echo + `"}]}}`)}
		_, err := turn.project(complete)
		if echo == "mismatch" {
			if received != 0 || err != nil {
				t.Fatal("an incomplete echo must remain unacknowledged without ending the turn")
			}
			continue
		}
		issue, ok := errors.AsType[driver.RuntimeIssue](err)
		if received != 1 || !ok || issue.Reason != "receipt" || !errors.Is(err, driver.RecallFailed) || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("lost or exposed the receipt failure: %v", err)
		}
	}
}
