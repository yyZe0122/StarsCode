package claude

import (
	"context"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestClaudeTaskProfileRef(t *testing.T) {
	ref := driver.ProfileRef{Scope: driver.WorkspaceScope, ProfileID: "review", Revision: strings.Repeat("c", 64)}
	for _, mode := range []string{"approved", "changed revision"} {
		t.Run(mode, func(t *testing.T) {
			args := wireObject{"prompt": wireSentinel, "profile_ref": ref}
			called := ref
			if mode == "changed revision" {
				called.Revision = strings.Repeat("d", 64)
			}
			f := scriptedFixture(t, initPolicy(), toolUse("tool", hostTaskTool, args), approveTask("approve", "tool", args),
				fixtureAction{Reply: "approve"}, callTask("call", 2, "tool", wireObject{"prompt": wireSentinel, "profile_ref": called}),
				fixtureAction{Reply: "call"}, toolResult("tool"), finishTurn("completed"))
			h := openTaskFixture(t, f, "", driver.RuleBundle{})
			var approved bool
			var batch []driver.TaskWork
			opts := noInteractions(t)
			opts.Approve = func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
				approved = req.Effects == driver.Task
				return driver.Allow, nil
			}
			opts.Tasks.Dispatch = func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
				if !approved {
					t.Error("task dispatched before approval")
				}
				batch = work
				return []driver.TaskResult{{Err: driver.ProfileConflict}}, nil
			}
			_, err := runWithBridge(h, t.Context(), turnInput, opts)
			if !approved {
				t.Fatal("host task did not request Task approval")
			}
			if called != ref {
				checkTurnError(t, err, errToolOwnership)
				checkNoNativeResponses(t, f, "call")
				if len(batch) != 0 {
					t.Fatal("dispatched a different profile than the approved reference")
				}
				return
			}
			if err != nil || len(batch) != 1 || batch[0].Prompt != wireSentinel || batch[0].Spec.ProfileRef == nil ||
				*batch[0].Spec.ProfileRef != ref || batch[0].Spec.Selection != (driver.Selection{}) {
				t.Fatalf("incorrect Claude dispatch: %+v, %v", batch, err)
			}
			f.taskReply(t, "call", "2", "profile_conflict")
		})
	}
}
