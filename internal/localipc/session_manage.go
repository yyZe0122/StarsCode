package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	SessionManage = "session_manage"
	RenameRoot    = "rename_root"
	DeleteRoot    = "delete_root"
)

type sessionManageHost interface {
	RenameRoot(context.Context, RenameRootParams) error
	DeleteRoot(context.Context, DeleteRootParams) error
}

type RenameRootParams struct {
	Workspace   string `json:"workspace"`
	TreeID      string `json:"tree_id"`
	BaseHeadSeq int64  `json:"base_head_seq,string"`
	Title       string `json:"title"`
}

type DeleteRootParams struct {
	Workspace   string `json:"workspace"`
	TreeID      string `json:"tree_id"`
	BaseHeadSeq int64  `json:"base_head_seq,string"`
}

func sessionManageMethod(method string) bool {
	return method == RenameRoot || method == DeleteRoot
}

// ValidSessionTitle checks the exact text. Core also checks for sensitive content.
func ValidSessionTitle(title string) bool {
	return len(title) <= 256 && utf8.ValidString(title) && strings.TrimSpace(title) != "" &&
		utf8.RuneCountInString(title) <= 64 && strings.IndexFunc(title, unicode.IsControl) < 0 &&
		!strings.ContainsAny(title, "\u2028\u2029")
}

func decodeSessionManageParams(method string, raw json.RawMessage) (any, error) {
	var p RenameRootParams
	required := map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID,
		"base_head_seq": (*wireSequence)(&p.BaseHeadSeq),
	}
	if method == RenameRoot {
		required["title"] = (*unicodeText)(&p.Title)
	}
	o, err := parseObject(raw)
	if err != nil || o.decode(required, nil) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) ||
		p.BaseHeadSeq <= 0 || method == RenameRoot && !ValidSessionTitle(p.Title) {
		return nil, errors.New("localipc: invalid session management parameters")
	}
	if method == RenameRoot {
		return p, nil
	}
	return DeleteRootParams{Workspace: p.Workspace, TreeID: p.TreeID, BaseHeadSeq: p.BaseHeadSeq}, nil
}

// Strip host diagnostics before the receipt can be retained or replayed.
func sessionManageError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	errors.As(err, &code)
	return sessionManageCode(code)
}

func sessionManageCode(code CommandError) CommandError {
	switch code {
	case "run_busy", "run_unresolved", "head_conflict", "delete_incomplete", "not_found",
		errInvalidWorkspace, "storage_error", "core_closing", "invalid_title":
		return code
	}
	return CommandError("command_failed")
}

// SafeSessionManageError keeps only the request ID and known command or protocol codes.
func SafeSessionManageError(e Error) Error {
	switch e.Code {
	case "protocol_error", "unsupported_command", "instance_changed", "request_id_conflict",
		"idempotency_full", "receipt_too_large", "invalid_result":
	default:
		e.Code = string(sessionManageCode(CommandError(e.Code)))
	}
	return Error{RequestID: e.RequestID, Code: e.Code}
}
