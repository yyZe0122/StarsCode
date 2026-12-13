package claude

import (
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestWorkflowFinalClaude(t *testing.T) {
	assistant := func(text string) fixtureAction {
		return rootFrame("assistant", wireObject{"message": wireObject{
			"role": "assistant", "content": []wireObject{{"type": "text", "text": text}},
		}})
	}
	const misleading = `{"review":"approved"}`
	const prefix = " 前缀"
	const lastBlock = " {\"outputs\":[]}\n"
	const answer = prefix + lastBlock
	stale := finishTurn("completed")
	stale.Frame["user_message_uuid"] = unknownUUID
	result := finishTurn("completed")
	result.Frame["result"] = answer
	for _, planet := range []bool{true, false} {
		f := scriptedFixture(t, initPolicy(), assistant(misleading), toolUse("read", "Read", wireObject{}),
			toolResult("read"), deltaFrame(prefix), stream(wireObject{"type": "content_block_stop", "index": 0}),
			assistant(prefix), stream(wireObject{"type": "content_block_stop", "index": 1}), assistant(lastBlock), stale, result)
		h := f.open(t)
		var visible strings.Builder
		got, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{WorkflowPlanet: planet, Emit: func(e driver.Event) {
			if e.Type == "delta" {
				visible.WriteString(e.Text)
			}
		}})
		want := misleading + answer
		if planet {
			want = answer
		}
		if err != nil || got != want || visible.String() != misleading+answer {
			t.Fatalf("planet=%v: reply=%q, visible=%q, err=%v", planet, got, visible.String(), err)
		}
		closeTree(t, h)
	}

	missing := finishTurn("completed")
	delete(missing.Frame, "result")
	for name, frames := range map[string][]fixtureAction{
		"no final": {assistant(misleading), deltaFrame(misleading), missing},
		"prefix":   {deltaFrame(misleading), assistant(answer), result},
		"failed":   {assistant(misleading), finishTurn("failed")},
	} {
		h := scriptedFixture(t, append([]fixtureAction{initPolicy()}, frames...)...).open(t)
		got, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{WorkflowPlanet: true})
		if err == nil || got != "" {
			t.Fatalf("%s: got %q, %v", name, got, err)
		}
	}
}
