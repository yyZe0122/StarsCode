package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

type sessionManageHost interface {
	RenameRoot(context.Context, RenameRootParams) error
	DeleteRoot(context.Context, DeleteRootParams) error
}

type sessionArchiveHost interface {
	SetRootArchived(context.Context, SetRootArchivedParams) error
}

type sessionPinHost interface {
	SetRootPinned(context.Context, SetRootPinnedParams) error
}

type sessionResolveHost interface {
	ResolveRootRun(context.Context, ResolveRootRunParams) error
}

func sessionManageMethod(method string) bool {
	switch method {
	case RenameRoot, DeleteRoot, SetRootArchived, SetRootPinned, ResolveRootRun:
		return true
	}
	return false
}

// ValidSessionTitle checks the exact text. Core also checks for sensitive content.
func ValidSessionTitle(title string) bool {
	return len(title) <= 256 && utf8.ValidString(title) && strings.TrimSpace(title) != "" &&
		utf8.RuneCountInString(title) <= 64 && strings.IndexFunc(title, unicode.IsControl) < 0 &&
		!strings.ContainsAny(title, "\u2028\u2029")
}

func decodeSessionManageParams(method string, raw json.RawMessage) (any, error) {
	var p DeleteRootParams
	var title, state string
	var flag bool
	required := map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID,
		"base_head_seq": (*wireSequence)(&p.BaseHeadSeq),
	}
	switch method {
	case RenameRoot:
		required["title"] = (*unicodeText)(&title)
	case SetRootArchived:
		required["archived"] = &flag
	case SetRootPinned:
		required["pinned"] = &flag
	case ResolveRootRun:
		required["state"], required["confirmed"] = &state, &flag
	}
	o, err := parseObject(raw)
	if err != nil || o.decode(required, nil) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) ||
		p.BaseHeadSeq <= 0 || method == RenameRoot && !ValidSessionTitle(title) ||
		method == ResolveRootRun && (!flag || state != "failed" && state != "cancelled") {
		return nil, errors.New("localipc: invalid session management parameters")
	}
	switch method {
	case RenameRoot:
		return RenameRootParams{p.Workspace, p.TreeID, p.BaseHeadSeq, title}, nil
	case SetRootArchived:
		return SetRootArchivedParams{p.Workspace, p.TreeID, p.BaseHeadSeq, flag}, nil
	case SetRootPinned:
		return SetRootPinnedParams{p.Workspace, p.TreeID, p.BaseHeadSeq, flag}, nil
	case ResolveRootRun:
		return ResolveRootRunParams{p.Workspace, p.TreeID, p.BaseHeadSeq, state, flag}, nil
	case DeleteRoot:
		return p, nil
	}
	return nil, errors.New("localipc: unknown session management method")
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
		errInvalidWorkspace, "storage_error", "core_closing", "invalid_title", "session_archived", "not_archived":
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
