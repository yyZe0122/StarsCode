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
	return dynamicToolsFor(host, workflowStar, false, lang)
}

func dynamicToolsFor(host driver.HostTools, workflowStar, retained bool, lang promptlang.Language) []json.RawMessage {
	tools := []json.RawMessage{}
	for _, name := range host.Names("") {
		description, schema := driver.HostToolTextFor(lang, name, workflowStar, retained)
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
	return ToolsSHA256For(host, false, lang)
}

// ToolsSHA256For hashes the exact tool array for this root and registration language.
func ToolsSHA256For(host driver.HostTools, workflowStar bool, lang promptlang.Language) string {
	if workflowStar && (!host.TaskRegistered || host.ListModelsRegistered || host.TaskBatchRegistered ||
		host.RecallRegistered || host.GenerateImageRegistered) {
		return ""
	}
	return toolsDigest(dynamicTools(host, workflowStar, lang))
}

func toolsDigest(tools []json.RawMessage) string {
	raw, err := json.Marshal(tools)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (h *Handle) RegistrationSHA256() string {
	if h.resuming {
		return ""
	}
	return h.toolsSHA256
}

// RetainedTaskRegistration recognizes the exact tools registered by existing
// v2 UUIDs before project planets were listed. Resume loads the server's saved
// schema. It cannot register new tools or change the original receipt.
func RetainedTaskRegistration(host driver.HostTools, lang promptlang.Language, digest string) bool {
	if lang != "" && lang != promptlang.EN && lang != promptlang.ZH {
		return false
	}
	switch host {
	case driver.HostTools{TaskRegistered: true}:
		return digest == lang.Text("f9431974db585989a339329819b029d05ebbed4c273c647f0a7d2cf5d888585d", "ba0bb2f6354e3f5a84cff7cd97b21bfdf3f0e1a95f5a28c2a07351c42e03e936")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true}:
		return digest == lang.Text("c444158f2ffad9fe30d5938ef161d506b8ffa1c6f493ce92d6c9412dffd020c1", "25e0f7469b6344fbbd44a8ef549d3d24515acd5be4cdf9c9b3c8f4a13a6c85bd")
	case driver.HostTools{TaskRegistered: true, GenerateImageRegistered: true}:
		return digest == lang.Text("3cd0f2f962dc2fdd71757a85ecf6fc5677143ffa9c9d14887da8cb4eeced41ff", "39b4be0b4fe373161a082c381563fc189dc01b5fbd46e58fc3e3e9d41d5176a3")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true}:
		return digest == lang.Text("b941d90dc48802a5d8fbd679f427ae96eadae0d5b947278e741edb609bedb61a", "0348444c9f5d3a5ac1f63b96ca5ac4efb45efb81b41688afddc121cd703c5918")
	case driver.HostTools{TaskRegistered: true, RecallRegistered: true}:
		return digest == lang.Text("4cc2d295a1b26b67e18d703a376c588737ea5688c9ab44fb8000c62cb93e7ce0", "8212e1b98b7bb5056f2f3085ba9fd01ac93a4b769835df55dadd7b73e63a50d7")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, RecallRegistered: true}:
		return digest == lang.Text("104f325a30b7a98a1d3b6b26a6a2524bf8684ee3a2a104f072892b24b4eaa975", "40ccdec75dfde479d85a4de7a946e1ad4b80b41f1e48436867616d7220138729")
	case driver.HostTools{TaskRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}:
		return digest == lang.Text("4ddb01a4788fbf0d7389fb0d3ed7d0d7ea01970305ef0ef94fae5d2d6a0af877", "e93ad6aceb1af5b38b263610faba419f047f66a5e740d09615c4bf3c9d1d48cb")
	case driver.HostTools{TaskRegistered: true, ListModelsRegistered: true, GenerateImageRegistered: true, RecallRegistered: true}:
		return digest == lang.Text("4fdcb3c415dd9c62387764c149d7b8573d07aed9a07f99e29ea60364b14ffda7", "87e1621fe33bde78d1d8dcb2e357e055ce12cf75c2505a2c5f74a5b852ffa751")
	}
	return false
}

// CheckRegistration is also used by the host's side-effect-free handoff preview.
func CheckRegistration(host driver.HostTools, lang promptlang.Language, prior string) error {
	if host.NotebookRegistered && lang != "" && lang != promptlang.EN && lang != promptlang.ZH ||
		(prior != "" || host.RecallRegistered || host.TaskBatchRegistered || host.NotebookRegistered) && prior != ToolsSHA256(host, lang) && !RetainedTaskRegistration(host, lang, prior) {
		return driver.BindingMismatch
	}
	return nil
}

func (b Binding) registrationDigest(ref string, spec driver.TurnSpec, tools []json.RawMessage) (string, error) {
	if spec.WorkflowStar && !spec.NotebookRegistered && b.PriorToolsSHA256 != "" {
		return "", driver.BindingMismatch
	}
	if spec.NotebookRegistered {
		lang := spec.PromptLanguage
		if ref != "" {
			lang = b.RegistrationLanguage
		}
		if lang != "" && lang != promptlang.EN && lang != promptlang.ZH || ref != "" && b.PriorToolsSHA256 == "" {
			return "", driver.BindingMismatch
		}
	}
	if b.ResumeHandoff != nil {
		p := *b.ResumeHandoff
		if ref == "" || spec.Child || spec.WorkflowPlanet || spec.WorkflowStar {
			return "", driver.InvalidHandoff
		}
		if !(driver.ResumePoint{TurnID: p.TurnID, ToolsSHA256: p.ToolsSHA256}).CodexEvidence() || p.ToolsSHA256 != toolsDigest(tools) && !RetainedTaskRegistration(spec.HostTools, b.RegistrationLanguage, p.ToolsSHA256) ||
			b.PriorToolsSHA256 != "" && p.ToolsSHA256 != b.PriorToolsSHA256 {
			return "", driver.HandoffResumeUnverified
		}
		return p.ToolsSHA256, nil
	}
	if ref != "" && (spec.RecallRegistered || spec.TaskBatchRegistered && !spec.Child && !spec.Rules.HasProfile()) && b.PriorToolsSHA256 == "" {
		return "", driver.BindingMismatch
	}
	if spec.Child || spec.WorkflowPlanet || spec.WorkflowStar && !spec.NotebookRegistered || ref != "" && b.PriorToolsSHA256 == "" {
		// An ordinary continuation cannot retroactively prove registration.
		return "", nil
	}
	digest := toolsDigest(tools)
	if b.PriorToolsSHA256 == "" {
		return digest, nil
	}
	if ref == "" || b.PriorToolsSHA256 != digest && (spec.WorkflowStar || !RetainedTaskRegistration(spec.HostTools, b.RegistrationLanguage, b.PriorToolsSHA256)) {
		return "", driver.BindingMismatch
	}
	return b.PriorToolsSHA256, nil
}

func (h *Handle) observeBeforeTurn(message rpcMessage) error {
	if h.resumeTurn != "" && unexpectedTurn(message, h.ref, "") {
		return driver.HandoffResumeUnverified
	}
	return h.observeResumeUsage(message)
}

func historyChanged(method string) bool {
	return method == "thread/rollback" || method == "thread/rolledBack" || method == "thread/reverted"
}

// Allow another thread to run, but never adopt work started on our thread.
func unexpectedTurn(m rpcMessage, thread, active string) bool {
	switch m.Method {
	case "turn/started", "turn/completed", "thread/status/changed":
	default:
		if !historyChanged(m.Method) {
			return false
		}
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
	if err == nil && workError(check) == nil && matchesTurns(raw, want) {
		return nil
	}
	if errors.Is(err, errConfigFallback) {
		if current != "" {
			return errors.Join(driver.HandoffHistoryUnverified, err, workError(ctx))
		}
		return err
	}
	if current != "" {
		// Rejecting an unexpected RPC can already have sealed the turn.
		// Keep its cancellation signal together with the failed history check.
		return errors.Join(driver.HandoffHistoryUnverified, workError(ctx))
	}
	if errors.Is(err, driver.OfficialPermissionUnavailable) || errors.Is(err, driver.BindingMismatch) {
		return err
	}
	if cause := workError(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) {
		return cause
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
