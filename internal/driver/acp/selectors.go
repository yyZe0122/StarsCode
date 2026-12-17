package acp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

func (h *Handle) setLocalOption(ctx context.Context, option SelectOption, value string) error {
	method := "session/set_config_option"
	params := map[string]any{"sessionId": h.ref, "configId": option.ID, "value": value}
	switch option.Type {
	case "legacy":
		switch option.Category {
		case "model":
			method, params = "session/set_model", map[string]any{"sessionId": h.ref, "modelId": value}
		case "mode":
			method, params = "session/set_mode", map[string]any{"sessionId": h.ref, "modeId": value}
		default:
			return errModelOptions
		}
	case "boolean":
		params["type"], params["value"] = "boolean", value == "true"
	}
	raw, err := h.transport.call(ctx, method, params, func(m rpcMessage) error { return h.idleMessage(m, true) })
	if err != nil {
		return errors.Join(errModelSet, err)
	}
	if _, err := sessionResult(raw, h.ref); err != nil {
		return err
	}
	fields, _ := decodeObject(raw)
	if err := h.local.setterResult(fields, option.ID, value); err != nil {
		return errors.Join(errModelSet, err)
	}
	return nil
}

// Keep one selector per axis. Only a missing config option may be supplied
// by the corresponding legacy declaration, never a rejected setter.
func sessionOptions(fields map[string]json.RawMessage) ([]SelectOption, error) {
	options, err := readOptions(fields["configOptions"])
	if err != nil {
		return nil, err
	}
	for _, axis := range []string{"model", "mode", "thought_level"} {
		count := 0
		for _, o := range options {
			if o.Category == axis || o.Category == "" && o.ID == axis {
				count++
			}
		}
		if count > 1 {
			return nil, errModelOptions
		}
	}
	for _, axis := range []string{"model", "mode"} {
		raw := fields[axis+"s"]
		if absentOrNull(raw) {
			continue
		}
		group, valid := capabilityObject(raw)
		label, key := "Model", "modelId"
		if axis == "mode" {
			label, key = "Mode", "id"
		}
		current, ok := readString(group["current"+label+"Id"])
		if !valid || !ok || !permissionToken(current) {
			return nil, errModelOptions
		}
		if modern, found := findOption(options, axis); found {
			if modern.CurrentValue != current {
				return nil, errModelDrift
			}
			continue
		}
		if slices.ContainsFunc(options, func(o SelectOption) bool { return o.ID == axis }) {
			return nil, errModelOptions
		}
		var items []json.RawMessage
		if json.Unmarshal(group["available"+label+"s"], &items) != nil {
			return nil, errModelOptions
		}
		legacy := SelectOption{Type: "legacy", Category: axis, ID: axis, Name: label, CurrentValue: current}
		seen := make(map[string]bool)
		for _, item := range items {
			fields, ok := capabilityObject(item)
			id, _ := readString(fields[key])
			name, _ := readString(fields["name"])
			if !ok || !permissionToken(id) || seen[id] {
				return nil, errModelOptions
			}
			if name == "" {
				name = id
			}
			seen[id] = true
			legacy.Values = append(legacy.Values, SelectValue{id, name})
		}
		if !seen[current] {
			return nil, errModelOptions
		}
		options = append(options, legacy)
	}
	return options, nil
}

// A config_option_update replaces the complete modern snapshot. Older
// selectors are independent and can coexist with e.g. a thought-level option.
func (s *localSelection) replace(raw json.RawMessage) error {
	if !hasToken(raw, '[') {
		return errModelOptions
	}
	next, err := sessionOptions(map[string]json.RawMessage{"configOptions": raw})
	if err != nil {
		return err
	}
	return s.replaceOptions(next)
}

func (s *localSelection) replaceOptions(next []SelectOption) error {
	for _, old := range s.options {
		if old.Type == "legacy" {
			if _, found := findOption(next, old.Category); !found {
				if slices.ContainsFunc(next, func(o SelectOption) bool { return o.ID == old.ID }) {
					return errModelDrift
				}
				next = append(next, old)
			}
		}
	}
	return s.accept(next)
}

// Some adapters acknowledge with {} or echo only the changed option. Merge
// that single acknowledgement, but check a complete snapshot as a replacement.
func (s *localSelection) setterResult(fields map[string]json.RawMessage, id, value string) error {
	if fields["success"] != nil && string(fields["success"]) != "true" || fields["error"] != nil && !absentOrNull(fields["error"]) {
		return errModelSet
	}
	if raw := fields["configId"]; raw != nil {
		if got, ok := readString(raw); !ok || got != id {
			return errModelDrift
		}
	}
	index := slices.IndexFunc(s.options, func(o SelectOption) bool { return o.ID == id })
	if index < 0 || !s.options[index].contains(value) {
		return errModelDrift
	}
	target := s.options[index]
	for _, key := range []string{"value", "currentValue"} {
		if raw := fields[key]; raw != nil {
			got, ok := readString(raw)
			if target.Type == "boolean" {
				got, ok = string(raw), true
			}
			if !ok || got != value {
				return errModelDrift
			}
		}
	}
	s.options[index].CurrentValue = value
	if raw := fields["configOptions"]; !absentOrNull(raw) {
		next, err := sessionOptions(fields)
		if err != nil {
			return err
		}
		if len(next) == 1 && next[0].ID == id && next[0].Type == target.Type {
			s.options[index] = next[0]
		} else if err := s.replaceOptions(next); err != nil {
			return err
		}
	}
	if err := s.checkCurrent(fields); err != nil {
		return err
	}
	return s.accept(s.options)
}

func (s *localSelection) checkCurrent(fields map[string]json.RawMessage) error {
	for axis, key := range map[string]string{"model": "currentModelId", "mode": "currentModeId"} {
		option, found := findOption(s.options, axis)
		want := s.selected[option.ID].CurrentValue
		raw := fields[key]
		if group := fields[axis+"s"]; !absentOrNull(group) {
			legacy, ok := capabilityObject(group)
			if current, valid := readString(legacy[key]); !found || !ok || !valid || current != want {
				return errModelDrift
			}
		}
		if raw != nil {
			if current, valid := readString(raw); !found || !valid || current != want {
				return errModelDrift
			}
		}
	}
	return nil
}
