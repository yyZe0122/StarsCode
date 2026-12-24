package agent

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func TestNativeTaskProjection(t *testing.T) {
	text := strings.Repeat("界🌟", 4000)
	out := driver.TaskResult{Text: text, Err: driver.ContextOverflow}
	out.Node.TaskID, out.Node.WorktreeKey, out.Node.BaseCommit = "child", "key", "base"
	input, _ := json.Marshal(map[string]string{"error": "context_overflow", "reason": "context_overflow", "result": text})
	got := taskResult(promptlang.ZH, out)
	var fields map[string]string
	if !got.Failed || got.Digest != sha256.Sum256(input) || json.Unmarshal([]byte(got.Text), &fields) != nil ||
		fields["result"] != tools.BoundTextFor(promptlang.ZH, text, driver.MaxTaskResultBytes) ||
		fields["task_id"] != "child" || fields["worktree_key"] != "key" || fields["base_commit"] != "base" {
		t.Fatal("the repeat digest must include the full body and error, without the receipt")
	}

	page := driver.TaskResult{Text: `{"inline_artifacts":[{"text":"` + text + `"}]}`}
	page.TrackWorkflowDelivery(func() error { t.Fatal("premature receipt"); return nil })
	got = taskResult(promptlang.EN, page)
	if got.Failed || got.Recall != page.Recall || got.Text != page.Recall.JSON || got.Digest != sha256.Sum256([]byte(page.Recall.JSON)) {
		t.Fatal("changed the tracked workflow envelope")
	}
}
