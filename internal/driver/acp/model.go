package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type modelSelector struct {
	id, current string
}

const kimiDefaultMode = "default"

var (
	errModelOptions   = fmt.Errorf("%w: ACP model selection is missing or invalid", driver.ModelUnavailable)
	errModelSet       = fmt.Errorf("%w: ACP model selection was not confirmed", driver.ModelUnavailable)
	errModelDrift     = fmt.Errorf("%w: ACP model selection changed", driver.ModelUnavailable)
	errPermissionMode = providerapi.WithFailure(driver.OfficialPermissionUnavailable, providerapi.OfficialFailure(ID, "permission_denied"))
)

func readModel(raw json.RawMessage, target string) (modelSelector, error) {
	options, err := readOptions(raw)
	if err != nil {
		return modelSelector{}, err
	}
	var model modelSelector
	for _, option := range options {
		if option.Category == "model" {
			if model.id != "" || option.Type != "select" || !option.contains(target) {
				return modelSelector{}, errModelOptions
			}
			model = modelSelector{id: option.ID, current: option.CurrentValue}
		}
	}
	if model.id == "" {
		return modelSelector{}, errModelOptions
	}
	return model, nil
}

func (o SelectOption) contains(target string) bool {
	return slices.ContainsFunc(o.Values, func(v SelectValue) bool { return v.Value == target })
}

func optionName(raw json.RawMessage, fallback string) string {
	name, ok := readString(raw)
	if !ok || !driver.ValidOfficialText(name) {
		return fallback
	}
	return name
}

func readOptions(raw json.RawMessage) ([]SelectOption, error) {
	options := []SelectOption{}
	if absentOrNull(raw) {
		return options, nil
	}
	var items []json.RawMessage
	if !hasToken(raw, '[') || json.Unmarshal(raw, &items) != nil {
		return nil, errModelOptions
	}
	ids := make(map[string]bool, len(items))
	for _, item := range items {
		fields, ok := capabilityObject(item)
		id, validID := readString(fields["id"])
		kind, validKind := readString(fields["type"])
		category, validCategory := readString(fields["category"])
		if !ok || !validID || id == "" || ids[id] || !validKind || kind == "" ||
			!validCategory && !absentOrNull(fields["category"]) {
			return nil, errModelOptions
		}
		ids[id] = true
		if kind != "select" && kind != "boolean" {
			if category == "model" || category == "mode" || category == "thought_level" ||
				id == "model" || id == "mode" || id == "thought_level" {
				return nil, errModelOptions
			}
			continue
		}
		name := optionName(fields["name"], id)
		if kind == "boolean" {
			current := string(fields["currentValue"])
			if current != "true" && current != "false" {
				return nil, errModelOptions
			}
			options = append(options, SelectOption{ID: id, Type: kind, Name: name, Category: category,
				CurrentValue: current, Values: []SelectValue{{"true", "true"}, {"false", "false"}}})
			continue
		}
		values, valid := selectValues(fields["options"])
		current, hasCurrent := readString(fields["currentValue"])
		option := SelectOption{ID: id, Type: kind, Name: name, Category: category, CurrentValue: current, Values: values}
		if !valid || !hasCurrent || !option.contains(current) {
			return nil, errModelOptions
		}
		options = append(options, option)
	}
	return options, nil
}

func selectValues(raw json.RawMessage) ([]SelectValue, bool) {
	var items []json.RawMessage
	if !hasToken(raw, '[') || json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil, false
	}
	var values []SelectValue
	seen, groups := make(map[string]bool), make(map[string]bool)
	add := func(fields map[string]json.RawMessage) bool {
		value, valid := readString(fields["value"])
		if !valid || seen[value] || fields["group"] != nil || fields["options"] != nil {
			return false
		}
		seen[value] = true
		values = append(values, SelectValue{Value: value, Name: optionName(fields["name"], value)})
		return true
	}
	var grouped bool
	for i, item := range items {
		fields, ok := capabilityObject(item)
		if !ok {
			return nil, false
		}
		isGroup := fields["group"] != nil || fields["options"] != nil
		if i == 0 {
			grouped = isGroup
		}
		if isGroup != grouped {
			return nil, false
		}
		if !grouped {
			if !add(fields) {
				return nil, false
			}
			continue
		}
		id, hasID := readString(fields["group"])
		var members []json.RawMessage
		if !hasID || id == "" || groups[id] || fields["value"] != nil ||
			!hasToken(fields["options"], '[') || json.Unmarshal(fields["options"], &members) != nil {
			return nil, false
		}
		groups[id] = true
		for _, raw := range members {
			member, ok := capabilityObject(raw)
			if !ok || !add(member) {
				return nil, false
			}
		}
	}
	return values, true
}

func absentOrNull(raw json.RawMessage) bool { return raw == nil || string(raw) == "null" }

func optionalString(raw json.RawMessage) bool { return absentOrNull(raw) || hasToken(raw, '"') }

// Kimi 2.9.1 publishes a full configOptions list at binding, on each
// setter response and in config_option_update. Only that selector proves
// that the requested option is available.
func (h *Handle) checkKimiMode(fields map[string]json.RawMessage) error {
	var items []json.RawMessage
	if json.Unmarshal(fields["configOptions"], &items) != nil {
		return errPermissionMode
	}
	var selected string
	for _, item := range items {
		option, ok := capabilityObject(item)
		id, _ := readString(option["id"])
		category, _ := readString(option["category"])
		if category == "model" && !absentOrNull(fields["models"]) {
			legacy, ok := capabilityObject(fields["models"])
			model, valid := readString(legacy["currentModelId"])
			if current, has := readString(option["currentValue"]); !ok || !valid || !has || current != model {
				return errModelDrift
			}
		}
		if id != "mode" && category != "mode" {
			continue
		}
		kind, _ := readString(option["type"])
		current, valid := readString(option["currentValue"])
		values, selectable := selectValues(option["options"])
		choices := SelectOption{Values: values}
		if !ok || selected != "" || id != "mode" || category != "mode" || kind != "select" ||
			!valid || current == "" || !selectable || !choices.contains(current) || !choices.contains(h.modeID) {
			return errPermissionMode
		}
		selected = current
	}
	if raw := fields["modes"]; !absentOrNull(raw) {
		var modes struct {
			Current   string `json:"currentModeId"`
			Available []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		}
		if json.Unmarshal(raw, &modes) != nil || modes.Current != selected {
			return errPermissionMode
		}
		var current, target bool
		for _, mode := range modes.Available {
			current = current || mode.ID == selected
			target = target || mode.ID == h.modeID
		}
		if modes.Available != nil && (!current || !target) {
			return errPermissionMode
		}
	}
	return h.observeMode(selected)
}

func (h *Handle) observeMode(current string) error {
	switch current {
	case kimiDefaultMode, "plan", "auto", "yolo":
	default:
		return errPermissionMode
	}
	if h.mode != "" && current != h.mode {
		return errPermissionMode
	}
	h.mode = current
	return nil
}

func (h *Handle) confirmSelection(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	if h.local != nil {
		return h.confirmLocalOptions(ctx)
	}
	if h.model.current != h.modelID {
		h.model.current = h.modelID
		if err := h.setOption(ctx, h.model.id, h.modelID); err != nil {
			return err
		}
	}
	if h.kimi && h.mode != h.modeID {
		// During this one transition both live notifications and the
		// response must name the new mode. A failed setter ends the turn.
		h.mode = h.modeID
		return h.setOption(ctx, "mode", h.modeID)
	}
	return nil
}

func (h *Handle) setOption(ctx context.Context, id, value string) error {
	raw, err := h.transport.call(ctx, "session/set_config_option", map[string]string{
		"sessionId": h.ref, "configId": id, "value": value,
	}, func(m rpcMessage) error {
		return h.idleMessage(m, true)
	})
	if err != nil {
		if h.kimi && id == "mode" {
			if errors.Is(err, errAgentRejected) {
				return errPermissionMode
			}
			return err
		}
		if errors.Is(err, errPermissionMode) {
			return err
		}
		return errors.Join(errModelSet, err)
	}
	if _, err := sessionResult(raw, h.ref); err != nil {
		return err
	}
	fields, _ := decodeObject(raw)
	if h.kimi {
		if err := h.checkKimiMode(fields); err != nil {
			return err
		}
	}
	model, err := readModel(fields["configOptions"], h.modelID)
	if err != nil || model != h.model {
		return errModelSet
	}
	return nil
}

func (h *Handle) checkSelectionUpdate(update map[string]json.RawMessage) error {
	kind, _ := readString(update["sessionUpdate"])
	if h.local != nil {
		if h.local.selected == nil {
			// Session creation can send a snapshot before the binding result.
			// Check those buffered updates against the declared baseline later.
			return nil
		}
		switch kind {
		case "current_mode_update":
			current := displayString(update["currentModeId"])
			if current == "" {
				return errModelDrift
			}
			if pending := h.local.setting; pending.matches("mode") && current == pending.CurrentValue {
				h.local.selected[pending.ID] = pending
			}
			return h.local.checkCurrent(update)
		case "config_option_update":
			return h.local.replace(update)
		}
		return nil
	}
	if h.kimi {
		switch kind {
		case "current_mode_update":
			current, ok := readString(update["currentModeId"])
			if !ok {
				return errPermissionMode
			}
			return h.observeMode(current)
		case "config_option_update":
			if err := h.checkKimiMode(update); err != nil {
				return err
			}
		}
	}
	if kind != "config_option_update" || h.modelErr != nil || h.model.id == "" {
		return nil
	}
	model, err := readModel(update["configOptions"], h.modelID)
	if err != nil || model != h.model {
		return errModelDrift
	}
	return nil
}
