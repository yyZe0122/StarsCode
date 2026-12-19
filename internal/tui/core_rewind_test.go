package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestCoreTUIRewindLocalPreviewAndConfirmation(t *testing.T) {
	for _, scope := range []string{"code", "conversation", "both", "cancel"} {
		t.Run(scope, func(t *testing.T) {
			root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 4)
			w, page := tuiOpenHistoryFixture(t, root, 100, 40, localipc.RootTurns, localipc.RewindPreview, localipc.RewindApply, localipc.TurnDiff)
			m := w.m
			turn := tuiTurn(tuiRun1, 1, 4)
			w.turnPage(page, 4, 0, turn)
			m.input.SetValue("/rewind")
			cmd := tuiPress(m, tea.KeyEnter)
			if m.rewind == nil || m.input.Value() != "" || m.work != nil {
				t.Fatal("command reached the composer")
			}
			w.turnPage(cmd, 4, 0, turn)
			p := localipc.CheckpointParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 4}
			read := w.turnRead(tuiPress(m, tea.KeyEnter), localipc.RewindPreview, p)
			plan := localipc.CheckpointReply{Method: localipc.RewindPreview, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 4, TurnCount: 1, NativeOnly: true, Status: "ready", Token: strings.Repeat("a", 64)}
			read(localipc.CheckpointResult{Checkpoint: plan})
			if !strings.Contains(m.panelText(), "Shell") || tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
				t.Fatal("preview must wait for explicit scope and confirmation")
			}
			if scope == "cancel" {
				old := m.rewind
				tuiPress(m, tea.KeyEscape)
				if m.rewind != nil || m.work != nil || old.ctx.Err() == nil {
					t.Fatal("cancel did not discard preview")
				}
				return
			}
			key := map[string]string{"code": "1", "conversation": "2", "both": "3"}[scope]
			if m.rewindKey(key) != nil || m.work != nil {
				t.Fatal("scope submitted without confirmation")
			}
			p.Token, p.Scope = plan.Token, scope
			send := w.turnRead(tuiPress(m, tea.KeyEnter), localipc.RewindApply, p)
			if tuiPress(m, tea.KeyEnter) != nil {
				t.Fatal("duplicate confirmation")
			}
			send(localipc.CheckpointResult{Checkpoint: localipc.CheckpointReply{Method: localipc.RewindApply, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 4, Scope: scope, Status: "applied"}})
			if m.rewind != nil || !strings.Contains(m.notice, rewindScopeName(scope)) {
				t.Fatalf("receipt: %q", m.notice)
			}
		})
	}
}
