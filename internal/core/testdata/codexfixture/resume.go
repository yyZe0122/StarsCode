package codexfixture

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type storedTurn struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"`
	Items     []string `json:"items"`
	ItemsView string   `json:"itemsView"`
}

func (f *fakeCodexServer) selectThread(id string) {
	if (f.setup.HostTurns != nil || f.setup.UniqueThreads) && len(id) == 36 && filepath.Base(id) == id {
		f.ref = id
	}
}

func (f *fakeCodexServer) readTurns() ([]storedTurn, error) {
	raw, err := os.ReadFile(f.threadPath() + ".turns")
	if err != nil {
		return nil, err
	}
	var turns []storedTurn
	err = json.Unmarshal(raw, &turns)
	return turns, err
}

func (f *fakeCodexServer) saveTurns(turns []storedTurn) error {
	raw, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	return os.WriteFile(f.threadPath()+".turns", raw, 0600)
}

func (f *fakeCodexServer) updateTurn(state string) error {
	turns, err := f.readTurns()
	if err != nil {
		return err
	}
	if state == "inProgress" {
		turns = append([]storedTurn{{f.turnID, state, []string{}, "notLoaded"}}, turns...)
	} else {
		turns[0].Status = state
	}
	return f.saveTurns(turns)
}

func (f *fakeCodexServer) listTurns(msg fakeCodexRPC, thread string) error {
	f.selectThread(thread)
	f.listCount++
	var params map[string]any
	limit := 1
	if f.listCount == 4 {
		limit = 2
	}
	if json.Unmarshal(msg.Params, &params) != nil || len(params) != 4 || thread != f.ref || params["limit"] != float64(limit) ||
		params["itemsView"] != "notLoaded" || params["sortDirection"] != "desc" {
		return errors.New("invalid thread/turns/list parameters or order")
	}
	if _, err := os.Stat(f.threadPath()); err != nil {
		return f.reject(msg)
	}
	turns, err := f.readTurns()
	if err != nil {
		return f.reject(msg)
	}
	other := storedTurn{newFixtureThread(), "completed", []string{}, "notLoaded"}
	switch f.setup.Behavior {
	case "resume-external", "resume-queued", "resume-injected":
		if f.listCount == map[string]int{"resume-external": 1, "resume-queued": 2, "resume-injected": 3}[f.setup.Behavior] {
			turns = append([]storedTurn{other}, turns...)
		}
	case "resume-tail-rpc":
		if f.listCount == 4 {
			return f.reject(msg)
		}
	case "resume-tail-request":
		if f.listCount == 4 {
			return f.output.Encode(map[string]any{"id": "late", "method": "fixture/unexpected", "params": struct{}{}})
		}
	case "resume-interleaved", "resume-interleaved-gate":
		if f.listCount == 4 {
			if f.setup.Behavior == "resume-interleaved-gate" {
				if err := fakeCodexAwaitFile(".allow-verification"); err != nil {
					return err
				}
			}
			turns = append([]storedTurn{turns[0], other}, turns[1:]...)
		}
	case "resume-rollback":
		if len(turns) > 0 {
			turns = turns[1:]
		}
	case "resume-wrong-rpc":
		msg.ID = json.RawMessage(`"unrelated"`)
	case "resume-started":
		if err := f.announce("turn/started", map[string]any{"turn": other}); err != nil {
			return err
		}
	case "resume-reverted", "other-reverted":
		if f.setup.Behavior == "other-reverted" {
			thread = AltThread
		}
		if err := f.reverted(thread); err != nil {
			return err
		}
	}
	if err := f.saveTurns(turns); err != nil {
		return err
	}
	return f.reply(msg, map[string]any{"data": turns[:min(limit, len(turns))]})
}

func (f *fakeCodexServer) reverted(thread string) error {
	return f.output.Encode(map[string]any{"method": "thread/reverted", "params": map[string]string{"threadId": thread}})
}
