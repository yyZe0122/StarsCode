package localipc

import (
	"encoding/json"
	"errors"
)

const (
	TaskCancel = "task_cancel"
	CancelTask = "cancel_task"
)

type taskCancelHost interface {
	CancelTask(CancelTaskParams) error
}

// CancelTaskParams identifies one admission. Only the host can decide whether
// it belongs to an open, non-root invocation in this workspace.
type CancelTaskParams struct {
	Workspace    string `json:"workspace"`
	TreeID       string `json:"tree_id"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq,string"`
}

func decodeCancelTaskParams(raw json.RawMessage) (CancelTaskParams, error) {
	var p CancelTaskParams
	o, err := parseObject(raw)
	if err == nil {
		err = o.decode(map[string]any{
			"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "run_id": &p.RunID,
			"task_id": &p.TaskID, "admission_seq": (*wireSequence)(&p.AdmissionSeq),
		}, nil)
	}
	if err != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) ||
		!hexIDPattern.MatchString(p.RunID) || !hexIDPattern.MatchString(p.TaskID) || p.AdmissionSeq <= 0 {
		return CancelTaskParams{}, errors.New("localipc: invalid cancel_task parameters")
	}
	return p, nil
}

// Keep diagnostics out of the shared receipt, including on a turn_rules retry.
func cancelTaskError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	if errors.As(err, &code) {
		switch code {
		case "not_found", errInvalidWorkspace, "core_closing", "storage_error":
			return code
		}
	}
	return CommandError("command_failed")
}
