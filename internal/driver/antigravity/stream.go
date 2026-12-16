package antigravity

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	maxFrame    = 1 << 20
	maxStream   = 16 << 20
	maxResponse = 240 << 10 // Escaped text must fit a single 256 KiB tree record.
)

var errStream = errors.New("invalid or incomplete Antigravity stream")

type reply struct {
	id, text string
	err      error
}

// The init ID is on the envelope. Step and result IDs are in the payload.
// Never project tool details, deltas, errors or cumulative session counters.
func readStream(stdout io.Reader, workspace, model, resume, permissionMode string) reply {
	bad := reply{err: errStream}
	reader := bufio.NewReaderSize(stdout, maxFrame)
	var result reply
	remaining := maxStream
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 && result.text != "" {
			return result
		}
		remaining -= len(line)
		if err != nil || remaining < 0 || result.text != "" {
			return bad
		}
		// Fields rejects malformed UTF-8, duplicate keys and trailing JSON.
		var frame providerconfig.Fields
		if frame.UnmarshalJSON(line) != nil {
			return bad
		}
		event, _ := frame["event"].(string)
		payload, ok := frame[event].(providerconfig.Fields)
		if !ok || (event == "init") != (result.id == "") {
			return bad
		}
		for _, key := range []string{"init", "step_update", "result"} {
			if _, present := frame[key]; present && event != key {
				return bad
			}
		}
		if event == "init" {
			result.id, _ = frame["conversation_id"].(string)
			cwd, _ := payload["cwd"].(string)
			rel, err := filepath.Rel(workspace, cwd)
			if !conversationPattern.MatchString(result.id) || resume != "" && result.id != resume ||
				!filepath.IsAbs(cwd) || err != nil || rel != "." ||
				payload["model"] != model || payload["agent"] != nil || payload["json_schema"] != nil {
				return bad
			}
			if payload["permission_mode"] != permissionMode {
				return reply{err: driver.OfficialPermissionUnavailable}
			}
		} else if payload["conversation_id"] != result.id {
			return bad
		}
		for _, fields := range []providerconfig.Fields{frame, payload} {
			if mode, present := fields["permission_mode"]; present && mode != permissionMode {
				return reply{err: driver.OfficialPermissionUnavailable}
			}
			for key, expected := range map[string]string{"conversation_id": result.id, "model": model} {
				if value, present := fields[key]; present && value != expected {
					return bad
				}
			}
			if _, present := fields["error"]; present {
				return reply{err: errExit}
			}
		}
		switch event {
		case "init", "step_update":
			continue
		case "result":
			if payload["status"] != "SUCCESS" {
				return reply{err: errExit}
			}
			text, _ := payload["response"].(string)
			if len(text) > maxResponse || strings.TrimSpace(text) == "" {
				return bad
			}
			encoded, _ := json.Marshal(text)
			if len(encoded) > maxResponse {
				return bad
			}
			result.text = text
		default:
			return bad
		}
	}
}
