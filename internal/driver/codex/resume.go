package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Both registration and its proof use this ordered array, including [] for
// a thread without host tools. The server loads registrations on resume.
func dynamicTools(host driver.HostTools, workflowStar bool, lang promptlang.Language) []json.RawMessage {
	tools := []json.RawMessage{}
	for _, name := range host.Names("") {
		description, schema := driver.HostToolText(lang, name, workflowStar)
		quoted, _ := json.Marshal(description)
		// Keep the original key order and formatting. The English registration
		// is part of the persisted proof for existing threads.
		tools = append(tools, json.RawMessage(`{"type":"function","name":"`+name+`","deferLoading":false,
"description":`+string(quoted)+`,"inputSchema":`+schema+`}`))
	}
	return tools
}

// ToolsSHA256 returns the registration digest for an ordinary root.
func ToolsSHA256(host driver.HostTools, lang promptlang.Language) string {
	return toolsDigest(dynamicTools(host, false, lang))
}

func toolsDigest(tools []json.RawMessage) string {
	raw, err := json.Marshal(tools)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func registrationDigest(ref string, spec driver.TurnSpec, tools []json.RawMessage) (string, error) {
	if spec.ResumeHandoff != nil {
		p := *spec.ResumeHandoff
		if ref == "" || spec.Child || spec.WorkflowPlanet || spec.WorkflowStar {
			return "", driver.InvalidHandoff
		}
		if !p.ValidFor(ID) || p.ToolsSHA256 != toolsDigest(tools) || spec.PriorToolsSHA256 != "" && p.ToolsSHA256 != spec.PriorToolsSHA256 {
			return "", driver.HandoffResumeUnverified
		}
		return p.ToolsSHA256, nil
	}
	if ref != "" && spec.RecallRegistered && spec.PriorToolsSHA256 == "" {
		return "", driver.BindingMismatch
	}
	if spec.Child || spec.WorkflowPlanet || spec.WorkflowStar || ref != "" && spec.PriorToolsSHA256 == "" {
		// An ordinary continuation cannot retroactively prove registration.
		return "", nil
	}
	digest := toolsDigest(tools)
	if spec.PriorToolsSHA256 != "" && (ref == "" || spec.PriorToolsSHA256 != digest) {
		return "", driver.BindingMismatch
	}
	return digest, nil
}

func (h *Handle) observeBeforeTurn(message rpcMessage) error {
	if h.resumeTurn != "" && unexpectedTurn(message, h.ref, "") {
		return driver.HandoffResumeUnverified
	}
	return h.observeResumeUsage(message)
}

// Allow another thread to run, but never adopt work started on our thread.
func unexpectedTurn(m rpcMessage, thread, active string) bool {
	switch m.Method {
	case "turn/started", "turn/completed", "thread/rolledBack", "thread/rollback", "thread/status/changed":
	default:
		return false
	}
	var n struct {
		ThreadID string    `json:"threadId"`
		Turn     turnState `json:"turn"`
		Status   struct {
			Type string `json:"type"`
		} `json:"status"`
	}
	if json.Unmarshal(m.Params, &n) != nil || n.ThreadID == "" {
		return true
	}
	if n.ThreadID != thread {
		return false
	}
	switch m.Method {
	case "thread/status/changed":
		return n.Status.Type != "idle" && !(active != "" && n.Status.Type == "active")
	case "turn/started":
		return active == "" || n.Turn.ID != active || n.Turn.Status != "inProgress"
	case "turn/completed":
		return active == "" || n.Turn.ID != active
	default:
		return true
	}
}

// Before sending the user message only the old head may be present. After
// delivery the new turn must be its immediate successor. Failure then cannot
// be reported as an unsent handoff.
func (h *Handle) verifyTurns(ctx context.Context, current string) error {
	if h.resumeTurn == "" {
		return nil
	}
	want := []string{h.resumeTurn}
	if current != "" {
		want = []string{current, h.resumeTurn}
	}
	check, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	raw, err := h.rpc.call(check, "thread/turns/list", map[string]any{
		"threadId": h.ref, "sortDirection": "desc", "limit": len(want), "itemsView": "notLoaded",
	}, h.observeBeforeTurn, nil)
	if errors.Is(err, driver.OfficialPermissionUnavailable) || errors.Is(err, driver.BindingMismatch) {
		return err
	}
	if cause := workError(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	if err == nil && workError(check) == nil && matchesTurns(raw, want) {
		return nil
	}
	if current != "" {
		return errors.New("Codex handoff was delivered but the thread history changed")
	}
	return driver.HandoffResumeUnverified
}

func matchesTurns(raw json.RawMessage, want []string) bool {
	// Require exact keys, unique fields, and an actual empty items array.
	var page providerconfig.Fields
	if page.UnmarshalJSON(raw) != nil {
		return false
	}
	rows, ok := page["data"].([]any)
	if !ok || len(rows) != len(want) {
		return false
	}
	for i, row := range rows {
		turn, ok := row.(providerconfig.Fields)
		if !ok || turn["id"] != want[i] || turn["status"] != "completed" || turn["error"] != nil || turn["itemsView"] != "notLoaded" {
			return false
		}
		if items, ok := turn["items"].([]any); !ok || len(items) != 0 {
			return false
		}
	}
	return true
}
