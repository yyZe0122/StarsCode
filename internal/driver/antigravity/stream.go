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
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxFrame    = 1 << 20
	maxStream   = 16 << 20
	maxResponse = 240 << 10 // Escaped text must fit a single 256 KiB tree record.
)

var errStream = providerapi.WithFailure(errors.New("invalid or incomplete Antigravity stream"), providerapi.OfficialFailure(ID, "protocol_invalid"))

type reply struct {
	id, text string
	sent     int
	usage    *providerapi.Usage
	point    driver.ResumePoint
	err      error
}

func resultFailure(fields providerconfig.Fields) error {
	status, _ := fields["status"].(string)
	if status == "" {
		return errStream
	}
	if _, failed := fields["error"]; !failed && status == "SUCCESS" {
		return nil
	}
	return commandFailure(fields)
}

// Classify only known diagnostics. Never forward the original error or
// response, which can contain credentials, command arguments or account data.
func commandFailure(fields providerconfig.Fields) error {
	status, _ := fields["status"].(string)
	message, _ := fields["error"].(string)
	for _, value := range []string{status, message} {
		code, _, _ := strings.Cut(value, ":")
		switch strings.ToLower(strings.TrimSpace(code)) {
		case "permission_denied", "permission denied":
			return providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
		case "not_authenticated", "not authenticated", "unauthenticated", "authentication required", "not logged in":
			return providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "not_authenticated"))
		}
	}
	return providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "turn_failed"))
}

// The init ID is on the envelope. Step and result IDs are in the payload.
// https://antigravity.google/docs/cli/headless/ documents text_delta on both
// ACTIVE and DONE. Session counters are cumulative, never a billable delta.
func (h *Handle) readStream(stdout io.Reader, onStep func(stepUpdate) bool) reply {
	bad := reply{err: errStream}
	reader := bufio.NewReaderSize(stdout, maxFrame)
	var result reply
	remaining := maxStream
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF {
			if len(line) == 0 && result.text != "" {
				return result
			}
			// Let the caller distinguish abnormal exit from clean truncation.
			return reply{err: io.EOF}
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
			if !conversationPattern.MatchString(result.id) || h.resume != "" && result.id != h.resume ||
				payload["cwd"] == nil || payload["model"] != h.model {
				return bad
			}
			if payload["permission_mode"] != h.permissionMode {
				return reply{err: providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))}
			}
		} else if payload["conversation_id"] != result.id {
			return bad
		}
		for _, fields := range []providerconfig.Fields{frame, payload} {
			if mode, present := fields["permission_mode"]; present && mode != h.permissionMode {
				return reply{err: providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))}
			}
			if id, present := fields["conversation_id"]; present && id != result.id {
				return bad
			}
			if model, present := fields["model"]; present && model != h.model {
				return bad
			}
			if fields["agent"] != nil || fields["json_schema"] != nil {
				return bad
			}
			if value, present := fields["cwd"]; present {
				cwd, _ := value.(string)
				rel, err := filepath.Rel(h.workspace, cwd)
				if !filepath.IsAbs(cwd) || err != nil || rel != "." {
					return bad
				}
			}
		}
		for _, fields := range []providerconfig.Fields{frame, payload} {
			if _, failed := fields["error"]; failed {
				return reply{err: commandFailure(fields)}
			}
		}
		switch event {
		case "init":
			continue
		case "step_update":
			step, ok := parseStep(result.id, payload)
			if !ok || !onStep(step) {
				return bad
			}
		case "result":
			if err := resultFailure(payload); err != nil {
				return reply{err: err}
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
