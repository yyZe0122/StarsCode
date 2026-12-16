package claude

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestClaudeLargeHandoffEcho(t *testing.T) {
	for _, mode := range []string{"block-echo", "uuid", "session", "content", "replay-flag"} {
		t.Run(mode, func(t *testing.T) {
			body := strings.Repeat("x", maxProtocolLine)
			if mode == "block-echo" {
				body = strings.Repeat("<", 2<<20) + strings.Repeat("x", 3<<20)
			}
			history, err := driver.NewHandoff(body)
			if err != nil {
				t.Fatal(err)
			}
			f := newFixture(t, "turn-handoff-"+mode)
			h := f.open(t)
			count := 0
			text, err := runWithBridge(h, t.Context(), strings.Repeat("q", 1<<20), driver.TurnOptions{
				Handoff: &history, HandoffApplied: func(hash string) error {
					count++
					if history.SHA256() != hash {
						t.Error("wrong handoff digest")
					}
					return nil
				},
			})
			if mode == "block-echo" {
				if err != nil || text != "收到" || count != 1 {
					t.Fatal(err, count)
				}
				closeTree(t, h)
			} else if !errors.Is(err, driver.HandoffUnconfirmed) || count != 0 || text != "" {
				t.Fatal(err, count)
			}
		})
	}
}

func TestClaudeHistoryOnlyAllowsLargeText(t *testing.T) {
	frame := streamFrame{Type: "user", IsReplay: true}
	for _, raw := range []string{
		`{"role":"user","content":"short","padding":"` + strings.Repeat("x", maxProtocolLine) + `"}`,
		`{"role":"user","content":[{"type":"tool_result","text":"` + strings.Repeat("x", maxProtocolLine) + `"}]}`,
		`{"role":"user","content":"\ud800"}`,
	} {
		frame.Message = json.RawMessage(raw)
		if _, ok := frame.replayText(len(raw)); ok {
			t.Fatal("accepted malformed or oversized non-text history")
		}
	}
}
