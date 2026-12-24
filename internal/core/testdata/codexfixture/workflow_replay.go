package codexfixture

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Captured from codex-cli 0.179.0 app-server (Windows x64) with synthetic
// Responses SSE and inputText replies. Only dynamic tool triples are retained.
// UUIDs are fixture IDs and timestamps are relative. Bind the state sequence
// and the echoed text to this run without rebuilding the agent's envelopes.
//
//go:embed workflow-0.179.0.ndjson
var workflowFrames string

func (f *fakeCodexServer) replayWorkflow() error {
	lines := strings.Split(strings.TrimSpace(workflowFrames), "\n")
	if len(lines) != 5*3 || !f.registered["task"] || !f.registered["task_notebook"] {
		return errors.New("incomplete Codex workflow recording or registration")
	}
	var seq string
	for i := range 5 {
		start, call, end := lines[3*i], lines[3*i+1], lines[3*i+2]
		for _, frame := range []string{start, call} {
			if err := f.output.Encode(json.RawMessage(strings.ReplaceAll(frame, "{{state_seq}}", seq))); err != nil {
				return err
			}
		}
		reply, err := f.receive()
		if err != nil {
			return err
		}
		var result struct {
			Success      bool
			ContentItems []struct{ Type, Text string }
		}
		if string(reply.ID) != strconv.Itoa(i) || reply.Method != "" || reply.Error != nil ||
			json.Unmarshal(reply.Result, &result) != nil || !result.Success || len(result.ContentItems) != 1 || result.ContentItems[0].Type != "inputText" {
			return errors.New("missing successful reply for recorded Codex request " + strconv.Itoa(i))
		}
		if err := f.record(Record{Method: "server-reply", ID: string(reply.ID), Text: string(reply.Result)}); err != nil {
			return err
		}
		text := result.ContentItems[0].Text
		quoted, _ := json.Marshal(text)
		end = strings.ReplaceAll(end, "{{state_seq}}", seq)
		end = strings.Replace(end, `"{{reply}}"`, string(quoted), 1)
		if err := f.output.Encode(json.RawMessage(end)); err != nil {
			return err
		}
		if i != 1 { // task_notebook.read does not replace the last workflow page.
			var body struct{ Result string }
			var page struct {
				StateSeq string `json:"state_seq"`
			}
			if json.Unmarshal([]byte(text), &body) != nil || json.Unmarshal([]byte(body.Result), &page) != nil || page.StateSeq == "" {
				return errors.New("missing workflow page in recorded Codex exchange")
			}
			seq = page.StateSeq
		}
	}
	return f.terminal("completed")
}
