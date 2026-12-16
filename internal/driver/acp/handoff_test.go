package acp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestACPLargeHandoffEcho(t *testing.T) {
	for _, mode := range []string{"script", "rpc-error"} {
		t.Run(mode, func(t *testing.T) {
			s := turnScenario(mode)
			s.Updates = []json.RawMessage{messageChunk("user_message_chunk", strings.Repeat("x", maxProtocolLine+1))}
			body := "history"
			if mode == "script" {
				body = strings.Repeat("\x01", 2<<20) + strings.Repeat("x", 3<<20)
				s.Updates = append(s.Updates, messageChunk("agent_message_chunk", "done"))
			}
			history, err := driver.NewHandoff(body)
			if err != nil {
				t.Fatal(err)
			}
			f := newFixture(t, s)
			h := f.open(t, t.Context())
			count := 0
			got, err := h.RunTurn(t.Context(), strings.Repeat("q", 1<<20), driver.TurnOptions{
				Approve: unexpectedFixtureApproval,
				Handoff: &history, HandoffApplied: func(hash string) error {
					count++
					if history.SHA256() != hash {
						t.Error("wrong handoff digest")
					}
					return nil
				},
			})
			if mode == "script" {
				if err != nil || got != "done" || count != 1 {
					t.Fatal(err, len(got), count)
				}
			} else if !errors.Is(err, driver.HandoffUnconfirmed) || count != 0 || got != "" {
				t.Fatal("user replay alone confirmed delivery", err, count)
			}
		})
	}
}

func TestACPReplayOnlyAllowsMatchingUserText(t *testing.T) {
	replay := userReplay{ref: "session"}
	long := strings.Repeat("x", maxProtocolLine)
	frame := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"` + long + `"}}}}`
	for i, raw := range []string{frame, strings.Replace(frame, `"session"`, `"other"`, 1),
		strings.Replace(frame, "user_message_chunk", "agent_message_chunk", 1),
		strings.Replace(frame, long, `short","data":"`+long, 1),
		strings.Replace(frame, long, long+`\ud800`, 1)} {
		msg, ok := decodeMessage([]byte(raw))
		if !ok || replay.matches(msg, len(raw)+1) != (i == 0) {
			t.Fatal("wrong replay decision", i)
		}
	}
}

func TestACPLargeHandoffHistoryOnlyDuringLoad(t *testing.T) {
	for _, init := range []string{loadOnly, resumeOnly} {
		s := turnScenario("script")
		s.InitializeResult = json.RawMessage(init)
		s.HistoryUpdates = []json.RawMessage{messageChunk("user_message_chunk", strings.Repeat("h", maxProtocolLine+10))}
		f := newFixture(t, s)
		h, err := f.backend().Resume(t.Context(), opaqueRef, f.spec(opaqueRef))
		if init == resumeOnly {
			if err == nil {
				requireTreeClose(t, h.(*Handle))
				t.Fatal("accepted large history outside session/load")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		requireTreeClose(t, h.(*Handle))
		f.requests(t, "initialize", "session/load")
	}
}
