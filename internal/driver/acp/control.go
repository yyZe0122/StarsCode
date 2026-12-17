package acp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
)

// Operation is an explicit user action on a prepared instance. Nothing on
// the inspection or ordinary turn paths accepts an action from an Agent.
type Operation struct {
	Method       string
	SessionID    string
	Title        string
	Cursor       string
	AuthMethodID string
}

type SessionInfo struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	Cwd       string `json:"cwd"`
	UpdatedAt string `json:"updatedAt"`
}

type OperationResult struct {
	Sessions   []SessionInfo
	Options    []SelectOption
	NextCursor string
	Title      string
}

func (t *transport) control(ctx context.Context, method string, params map[string]string) (map[string]json.RawMessage, error) {
	raw, err := t.call(ctx, method, params, func(m rpcMessage) error {
		if m.method == "session/update" {
			if method == "session/options" || params["sessionId"] == "" {
				return errInvalidUpdate
			}
			_, err := checkUpdateSession(m, params["sessionId"])
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	fields, ok := decodeObject(raw)
	if !ok {
		return nil, errInvalidFrame
	}
	if raw := fields["sessionId"]; raw != nil {
		if id, valid := readSessionID(raw); !valid || id != params["sessionId"] {
			return nil, errSessionUpdateID
		}
	}
	return fields, nil
}

// Manage uses a fresh non-prompting connection, with neither MCP nor
// authentication fallback. The caller owns the prepared installation lease.
func Manage(ctx context.Context, launch agentenv.Launch, op Operation) (result OperationResult, err error) {
	if err := verifyLaunch(launch.Dir, launch); err != nil {
		return result, err
	}
	if err := contextError(ctx); err != nil {
		return result, err
	}
	t, err := startTransport(ctx, launch)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, t.reclaimAfter(ctx, err)) }()
	startup, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	caps, err := t.initialize(startup, false)
	if err != nil {
		return result, err
	}
	params := make(map[string]string)
	allowed := false
	switch op.Method {
	case "authenticate":
		for _, m := range caps.authMethods {
			if m.ID == op.AuthMethodID && m.Type == "agent" {
				allowed = true
				params["methodId"] = m.ID
			}
		}
	case "logout":
		allowed = caps.Logout
	case "session/options":
		allowed = caps.Options
		params["cwd"] = launch.Dir
		if op.SessionID != "" {
			allowed = allowed && (caps.Load || caps.Resume) && ValidSessionID(op.SessionID)
			params["sessionId"] = op.SessionID
		}
	case "session/list":
		allowed = caps.List
		params["cwd"] = launch.Dir
		if op.Cursor != "" {
			params["cursor"] = op.Cursor
		}
	case "session/close", "session/delete", "session/set_title":
		if !ValidSessionID(op.SessionID) {
			return result, driver.InvalidSelection
		}
		params["sessionId"] = op.SessionID
		switch op.Method {
		case "session/close":
			allowed = caps.Close
		case "session/delete":
			allowed = caps.Delete
		case "session/set_title":
			if !utf8.ValidString(op.Title) || strings.TrimSpace(op.Title) == "" {
				return result, driver.InvalidSelection
			}
			allowed = caps.Title
			params["title"] = op.Title
		}
	}
	if !allowed {
		return result, driver.PermissionUnsupported
	}
	fields, err := t.control(ctx, op.Method, params)
	if err != nil {
		return result, err
	}
	switch op.Method {
	case "session/options":
		result.Options, err = sessionOptions(fields)
		if err != nil {
			return OperationResult{}, err
		}
	case "session/list":
		if !hasToken(fields["sessions"], '[') || json.Unmarshal(fields["sessions"], &result.Sessions) != nil ||
			!optionalString(fields["nextCursor"]) {
			return OperationResult{}, errInvalidFrame
		}
		for _, s := range result.Sessions {
			if !ValidSessionID(s.SessionID) || s.Cwd != launch.Dir {
				return OperationResult{}, errInvalidFrame
			}
		}
		result.NextCursor, _ = readString(fields["nextCursor"])
	case "session/set_title":
		title, ok := readString(fields["title"])
		if !ok {
			return result, errInvalidFrame
		}
		result.Title = title
	}
	return result, nil
}
