package claude

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestChildFinalRequiresSuccessfulClaudeResult(t *testing.T) {
	for _, mode := range []string{"completed", "missing", "failed"} {
		t.Run(mode, func(t *testing.T) {
			end := finishTurn("completed")
			end.Frame["result"] = "terminal answer"
			if mode == "missing" {
				delete(end.Frame, "result")
			}
			if mode == "failed" {
				end.Frame["is_error"] = true
			}
			f := scriptedFixture(t, initPolicy(), deltaFrame("progress"), end)
			h := f.open(t)
			var answers []string
			text, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{ChildFinal: func(s string) { answers = append(answers, s) }})
			if (err != nil) != (mode == "failed") || text == "terminal answer" || mode == "completed" && !slices.Equal(answers, []string{"terminal answer"}) || mode != "completed" && len(answers) != 0 {
				t.Fatal(text, answers, err)
			}
			closeTree(t, h)
		})
	}
}

func TestClaudeToolResultOwnershipAndPrivacy(t *testing.T) {
	success := func(id string) fixtureAction {
		return rootFrame("user", wireObject{"message": wireObject{
			"role": "user", "content": []wireObject{{"type": "tool_result", "tool_use_id": id, "is_error": false, "content": wireSentinel}},
		}})
	}
	f := scriptedFixture(t, initPolicy(), toolUse("a", "Read", wireObject{"file_path": "a"}), toolUse("b", "Read", wireObject{"file_path": "b"}),
		success("b"), success("a"), success("b"), toolUse("c", "Read", wireObject{"file_path": "../outside"}), success("c"), finishTurn("completed"))
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(f.workspace, name), []byte(wireSentinel), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := f.open(t)
	var got []driver.ToolEvidence
	_, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{Emit: func(e driver.Event) {
		if e.ToolEvidence != nil {
			if e.Type != "tool_end" || e.Text != "completed" {
				t.Error("unexpected evidence", e)
			}
			got = append(got, *e.ToolEvidence)
		}
	}})
	if err != nil || !slices.Equal(got, []driver.ToolEvidence{{Kind: "read", State: "completed", Path: "b"}, {Kind: "read", State: "completed", Path: "a"}, {Kind: "read", State: "completed"}}) {
		t.Fatal(got, err)
	}
	closeTree(t, h)
	if (Driver{}).Describe().ProgressProof {
		t.Fatal("unverified handoff resume advertised")
	}
}
