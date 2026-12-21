package acp

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
)

// ProbeResult contains only optional display metadata and the capabilities of
// this connection. A subsequent turn negotiates its own session from scratch.
type ProbeResult struct {
	AgentName       string `json:"agent_name,omitempty"`
	AgentVersion    string `json:"agent_version,omitempty"`
	ProtocolVersion int    `json:"protocol_version"`
	ResumeMethod    string `json:"resume_method,omitempty"`
	Capabilities    Capabilities
	AuthMethods     []AuthMethod
	Options         []SelectOption `json:"options"`
}

type SelectOption struct {
	Type         string        `json:"type"`
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Category     string        `json:"category,omitempty"`
	CurrentValue string        `json:"current_value"`
	Values       []SelectValue `json:"values"`
}

type SelectValue struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

// Probe is for an explicit check of a prepared local-command instance. The
// temporary connection does not offer any client operations or send a prompt.
func Probe(ctx context.Context, launch agentenv.Launch) (result ProbeResult, err error) {
	ctx, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	if err := verifyLaunch(launch.Dir, launch); err != nil {
		return ProbeResult{}, err
	}
	if err := contextError(ctx); err != nil {
		return ProbeResult{}, err
	}
	t, err := startTransport(ctx, launch)
	if err != nil {
		return ProbeResult{}, err
	}
	defer func() {
		if cleanup := t.reclaimAfter(ctx, err); cleanup != nil {
			result, err = ProbeResult{}, errors.Join(err, cleanup)
		}
	}()
	caps, err := t.initialize(ctx, false)
	if err != nil {
		return ProbeResult{}, err
	}
	result = ProbeResult{AgentName: caps.name, AgentVersion: caps.version, ProtocolVersion: 1,
		ResumeMethod: caps.resumeMethod, Capabilities: caps.Capabilities, AuthMethods: caps.authMethods}
	var fields map[string]json.RawMessage
	if caps.Options {
		fields, err = t.control(ctx, "session/options", map[string]string{"cwd": launch.Dir})
	} else {
		h := Handle{transport: t, priorTools: make(map[string]struct{})}
		fields, err = h.openSession(ctx, "session/new", sessionParams{Cwd: launch.Dir})
		if err == nil && caps.Close {
			_, err = t.control(ctx, "session/close", map[string]string{"sessionId": h.ref})
		}
	}
	if err != nil {
		return result, err
	}
	result.Options, err = sessionOptions(fields)
	return result, err
}

type localSelection struct {
	instance, mode, effort string
	options                []SelectOption
	selected               map[string]SelectOption
	setting                SelectOption // target of the one outstanding setter
	refreshLevel           bool         // the new model's first full snapshot may arrive after its setter
}

func (o SelectOption) matches(category string) bool {
	return o.Category == category || o.Category == "" && o.ID == category
}

func findOption(options []SelectOption, category string) (SelectOption, bool) {
	var found SelectOption
	for _, option := range options {
		if option.matches(category) {
			if found.ID != "" {
				return SelectOption{}, false
			}
			found = option
		}
	}
	return found, found.ID != ""
}

// Pin the session's own defaults before even the first idle drain. Setters
// may refresh available choices. Only a model switch can also change the
// selector (and default value) for the model's reasoning level.
func (s *localSelection) bindOptions(fields map[string]json.RawMessage) error {
	options, err := sessionOptions(fields)
	if err != nil {
		return err
	}
	s.selected = make(map[string]SelectOption, len(options))
	for _, o := range options {
		s.selected[o.ID] = o
	}
	s.options = options
	return s.checkCurrent(fields)
}

func (h *Handle) confirmLocalOptions(ctx context.Context) error {
	s := h.local
	for _, choice := range []struct{ category, value string }{
		{"model", h.modelID}, {"mode", s.mode}, {"thought_level", s.effort},
	} {
		if choice.value == "" || choice.category == "model" && choice.value == "@default" {
			continue
		}
		option, ok := findOption(s.options, choice.category)
		if !ok || !option.contains(choice.value) {
			return errModelOptions
		}
		if option.CurrentValue == choice.value {
			continue
		}
		option.CurrentValue = choice.value
		s.setting = option
		if choice.category == "model" {
			// Require the requested model before accepting any related levels.
			s.selected[option.ID] = option
			s.refreshLevel = true
		}
		err := h.setLocalOption(ctx, option, choice.value)
		s.setting = SelectOption{}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *localSelection) accept(options []SelectOption) error {
	pins := s.selected
	if s.refreshLevel {
		pins = maps.Clone(pins)
		if old, ok := findOption(s.options, "thought_level"); ok {
			delete(pins, old.ID)
		}
		if level, ok := findOption(options, "thought_level"); ok {
			if _, collision := pins[level.ID]; collision {
				return errModelDrift
			}
			pins[level.ID] = level
		}
	}
	if len(options) != len(pins) {
		return errModelDrift
	}
	for _, option := range options {
		want, ok := pins[option.ID]
		if !ok || option.Category != want.Category || option.Type != want.Type || option.CurrentValue != want.CurrentValue {
			return errModelDrift
		}
	}
	s.selected = pins
	s.options = options
	return nil
}
