package acp

import (
	"encoding/json"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func (p *turnProjection) notify(level, message string) error {
	return p.publish(driver.Event{Type: driver.EventNotification,
		Notification: &driver.Notification{Level: level, Message: message}})
}

func (p *turnProjection) content(kind string, raw json.RawMessage) (bool, error) {
	content, ok := decodeObject(raw)
	format, typed := readString(content["type"])
	if !ok || !typed || format == "" {
		return false, errInvalidUpdate
	}
	if kind == "user_message_chunk" {
		// session/load never reaches this projection. A live echo must not
		// replay user text (possibly a handoff), or confirm a handoff.
		if format == "image" && !matchesImage(content, p.images) || format == "text" && !hasToken(content["text"], '"') {
			return false, errInvalidUpdate
		}
		if p.echoed {
			return false, nil
		}
		p.echoed = true
		return false, p.notify("info", "ACP user message echoed")
	}
	var text string
	switch format {
	case "text":
		text, ok = readString(content["text"])
		if !ok {
			return false, errInvalidUpdate
		}
	case "resource_link":
		// URI, titles, the resource body and binary data may be private.
		// Never dereference a path, emit a data URL or fetch a remote link.
		text = "[ACP resource link]"
		if mime, _ := readString(content["mimeType"]); safeResourceMIME(mime) {
			text = "[ACP resource link · " + mime + "]"
		}
	case "resource":
		if !p.caps.EmbeddedContext {
			return false, errInvalidUpdate
		}
		text = "[ACP embedded resource]"
	case "image", "audio":
		text = "[ACP " + format + "]"
	default:
		text = "[Unsupported ACP content]"
	}
	if kind == "agent_thought_chunk" {
		return false, p.text("thinking", text)
	}
	// Placeholders are display deltas, never evidence of a reply.
	return format == "text" && strings.TrimSpace(text) != "", p.text("delta", text)
}

func safeResourceMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "audio/wav", "audio/mpeg", "text/plain", "text/markdown", "application/pdf", "application/json":
		return true
	}
	return false
}

func (p *turnProjection) snapshot(kind string, fields map[string]json.RawMessage) error {
	switch kind {
	case "plan":
		var rows []struct{ Content, Status, Priority string }
		if json.Unmarshal(fields["entries"], &rows) != nil || rows == nil || len(rows) > 128 {
			return errInvalidUpdate
		}
		plan := &driver.PlanSnapshot{Entries: make([]driver.PlanEntry, len(rows))}
		for i, row := range rows {
			plan.Entries[i] = driver.PlanEntry{Content: row.Content, Status: row.Status, Priority: row.Priority}
		}
		return p.publish(driver.Event{Type: driver.EventPlan, Plan: plan})
	case "available_commands_update":
		var rows []struct {
			Name, Description string
			Input             struct{ Hint string }
		}
		if json.Unmarshal(fields["availableCommands"], &rows) != nil || rows == nil {
			return errInvalidUpdate
		}
		const limit = 128
		commands := &driver.CommandsSnapshot{Commands: make([]driver.CommandInfo, 0, min(len(rows), limit))}
		event := driver.Event{Type: driver.EventCommands, Commands: commands}
		// Validate oversized lists in bounded batches, then clear the old
		// snapshot. A prefix would look like a complete list.
		seen := make(map[string]bool)
		size := 0
		for i, row := range rows {
			commands.Commands = append(commands.Commands, driver.CommandInfo{Name: row.Name, Description: row.Description, InputHint: row.Input.Hint})
			if len(rows) <= limit {
				continue
			}
			size += len(row.Name) + len(row.Description) + len(row.Input.Hint)
			if seen[row.Name] || size > 64<<10 {
				return errInvalidUpdate
			}
			seen[row.Name] = true
			if len(commands.Commands) == limit || i == len(rows)-1 {
				if !event.ValidSnapshot((Driver{}).Describe()) {
					return errInvalidUpdate
				}
				commands.Commands = commands.Commands[:0]
			}
		}
		if len(rows) > limit {
			commands.Commands = []driver.CommandInfo{}
		}
		return p.publish(event)
	case "notice":
		title, ok := readString(fields["title"])
		level, valid := readString(fields["severity"])
		if !ok || strings.TrimSpace(title) == "" || !valid || !optionalString(fields["description"]) {
			return errInvalidUpdate
		}
		if level != "warning" && level != "error" {
			level = "info"
		}
		if desc, _ := readString(fields["description"]); desc != "" {
			title += "\n" + desc
		}
		return p.notify(level, title)
	case "current_mode_update":
		mode := displayString(fields["currentModeId"])
		if mode == "" {
			return errInvalidUpdate
		}
		return p.notify("info", "ACP mode · "+mode)
	case "config_option_update":
		return p.notify("info", "ACP configuration updated")
	case "session_info_update":
		if !optionalString(fields["title"]) || !optionalString(fields["updatedAt"]) {
			return errInvalidUpdate
		}
		if title := displayString(fields["title"]); title != "" && safeFormText(title) && !strings.ContainsAny(title, "/\\") {
			return p.notify("info", "ACP session title · "+title)
		}
		return p.notify("info", "ACP session information updated")
	}
	return nil
}

// Agents often send the first command list during session/new. Keep only
// bounded, live display updates until RunTurn provides an output sink.
func (h *Handle) beforePrompt(update map[string]json.RawMessage) error {
	if err := h.checkSelectionUpdate(update); err != nil {
		return err
	}
	kind, _ := readString(update["sessionUpdate"])
	switch kind {
	case "usage_update":
		return nil // A pre-prompt reading can belong to the restored turn.
	case "plan", "available_commands_update", "notice", "session_info_update", "current_mode_update", "config_option_update":
		raw, err := json.Marshal(update)
		if err != nil || h.initialBytes+len(raw) > maxStagedOutput || len(h.initial) >= eventQueueSize {
			return errEventBacklog
		}
		h.initialBytes += len(raw)
		h.initial = append(h.initial, update)
	}
	return nil
}
