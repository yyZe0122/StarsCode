package driver

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	EventContextUsage = "context_usage"
	EventPlan         = "plan"
	EventCommands     = "commands"
	EventNotification = "notification"
)

// ContextUsage is an instantaneous window reading, never a billable delta.
type ContextUsage struct {
	Cleared      bool                   `json:"-"`
	UsedTokens   providerapi.TokenCount `json:"used_tokens,string"`
	WindowTokens providerapi.TokenCount `json:"window_tokens,string"`
	Estimated    bool                   `json:"estimated"`
}

func (u ContextUsage) valid() bool {
	if u.Cleared {
		return u == (ContextUsage{Cleared: true})
	}
	return !u.Estimated && u.UsedTokens >= 0 && u.WindowTokens > 0
}

func (u ContextUsage) MarshalJSON() ([]byte, error) {
	if !u.valid() {
		return nil, InvalidSelection
	}
	if u.Cleared {
		return []byte(`{"cleared":true}`), nil
	}
	type reading ContextUsage
	return json.Marshal(reading(u))
}

type PlanSnapshot struct {
	Entries []PlanEntry `json:"entries"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

type CommandsSnapshot struct {
	Commands []CommandInfo `json:"commands"`
}

// CommandInfo describes a command for display, without granting execution.
type CommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
}

type Notification struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

func (e Event) IsSnapshot() bool {
	switch e.Type {
	case EventContextUsage, EventPlan, EventCommands, EventNotification:
		return true
	}
	return e.ContextUsage != nil || e.Plan != nil || e.Commands != nil || e.Notification != nil
}

func snapshotText(s string) bool {
	return len(s) <= 4096 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// ValidSnapshot requires exactly one matching payload. Empty lists clear
// earlier snapshots. Bound the combined text independently of list length.
func (e Event) ValidSnapshot(caps Capabilities) bool {
	if e.Purpose != "" || e.Text != "" || e.Tool != "" || e.Usage != nil || e.State != "" || e.ToolEvidence != nil {
		return false
	}
	switch e.Type {
	case EventContextUsage:
		u := e.ContextUsage
		return caps.ContextUsage && e.Plan == nil && e.Commands == nil && e.Notification == nil &&
			u != nil && u.valid()
	case EventPlan:
		if !caps.PlanUpdates || e.ContextUsage != nil || e.Commands != nil || e.Notification != nil ||
			e.Plan == nil || e.Plan.Entries == nil || len(e.Plan.Entries) > 128 {
			return false
		}
		size := 0
		for _, entry := range e.Plan.Entries {
			if !snapshotText(entry.Content) || strings.TrimSpace(entry.Content) == "" ||
				entry.Status != "pending" && entry.Status != "in_progress" && entry.Status != "completed" ||
				entry.Priority != "" && entry.Priority != "high" && entry.Priority != "medium" && entry.Priority != "low" {
				return false
			}
			size += len(entry.Content)
		}
		return size <= 64<<10
	case EventCommands:
		if !caps.CommandUpdates || e.ContextUsage != nil || e.Plan != nil || e.Notification != nil ||
			e.Commands == nil || e.Commands.Commands == nil || len(e.Commands.Commands) > 128 {
			return false
		}
		size := 0
		seen := make(map[string]bool)
		for _, cmd := range e.Commands.Commands {
			if cmd.Name == "" || len(cmd.Name) > 128 || !snapshotText(cmd.Name) || seen[cmd.Name] ||
				strings.ContainsFunc(cmd.Name, unicode.IsControl) || strings.ContainsFunc(cmd.Name, unicode.IsSpace) ||
				!snapshotText(cmd.Description) || !snapshotText(cmd.InputHint) {
				return false
			}
			seen[cmd.Name] = true
			size += len(cmd.Name) + len(cmd.Description) + len(cmd.InputHint)
		}
		return size <= 64<<10
	case EventNotification:
		n := e.Notification
		return caps.Notifications && e.ContextUsage == nil && e.Plan == nil && e.Commands == nil && n != nil &&
			(n.Level == "info" || n.Level == "warning" || n.Level == "error") &&
			snapshotText(n.Message) && strings.TrimSpace(n.Message) != ""
	}
	return false
}

// Keep nested fields exact on replay, including mandatory zero readings.
func (u *ContextUsage) UnmarshalJSON(data []byte) error {
	var used, window string
	var cleared, estimated bool
	fields := map[string]any{"cleared": &cleared, "used_tokens": &used, "window_tokens": &window, "estimated": &estimated}
	if decodeTaskFields(data, fields) != nil {
		return InvalidSelection
	}
	if _, missing := fields["cleared"]; !missing {
		if !cleared || len(fields) != 3 {
			return InvalidSelection
		}
		*u = ContextUsage{Cleared: true}
		return nil
	}
	if len(fields) != 1 || estimated {
		return InvalidSelection
	}
	n, err := strconv.ParseInt(used, 10, 64)
	w, e := strconv.ParseInt(window, 10, 64)
	if err != nil || e != nil || n < 0 || w <= 0 || strconv.FormatInt(n, 10) != used || strconv.FormatInt(w, 10) != window {
		return InvalidSelection
	}
	*u = ContextUsage{UsedTokens: providerapi.TokenCount(n), WindowTokens: providerapi.TokenCount(w)}
	return nil
}

func (p *PlanSnapshot) UnmarshalJSON(data []byte) error {
	return decodeTaskFields(data, map[string]any{"entries": &p.Entries})
}

func (e *PlanEntry) UnmarshalJSON(data []byte) error {
	return decodeTaskFields(data, map[string]any{"content": &e.Content, "status": &e.Status, "priority": &e.Priority})
}

func (c *CommandsSnapshot) UnmarshalJSON(data []byte) error {
	return decodeTaskFields(data, map[string]any{"commands": &c.Commands})
}

func (c *CommandInfo) UnmarshalJSON(data []byte) error {
	return decodeTaskFields(data, map[string]any{"name": &c.Name, "description": &c.Description, "input_hint": &c.InputHint})
}

func (n *Notification) UnmarshalJSON(data []byte) error {
	return decodeTaskFields(data, map[string]any{"level": &n.Level, "message": &n.Message})
}
