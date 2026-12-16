package acp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
)

// ProbeResult contains only optional display metadata and the capabilities of
// this connection. A subsequent turn negotiates its own session from scratch.
type ProbeResult struct {
	AgentName       string         `json:"agent_name,omitempty"`
	AgentVersion    string         `json:"agent_version,omitempty"`
	ProtocolVersion int            `json:"protocol_version"`
	ResumeMethod    string         `json:"resume_method,omitempty"`
	Options         []SelectOption `json:"options"`
}

type SelectOption struct {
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
	h := Handle{transport: t, priorTools: make(map[string]struct{})}
	fields, err := h.openSession(ctx, "session/new", sessionParams{Cwd: launch.Dir})
	if err != nil {
		return ProbeResult{}, err
	}
	options, err := readOptions(fields["configOptions"])
	if err != nil {
		return ProbeResult{}, err
	}
	return ProbeResult{AgentName: caps.name, AgentVersion: caps.version, ProtocolVersion: 1,
		ResumeMethod: caps.resumeMethod, Options: options}, nil
}

type localSelection struct {
	instance, mode, effort string
	options                []SelectOption
	selected               map[string]modelSelector
}

func findOption(options []SelectOption, category string) (SelectOption, bool) {
	var found SelectOption
	for _, option := range options {
		if option.Category == category || option.Category == "" && option.ID == category {
			if found.ID != "" {
				return SelectOption{}, false
			}
			found = option
		}
	}
	return found, found.ID != ""
}

// A setter can change the choices available for the next setting. Resolve
// against the latest full snapshot and pin every choice already requested.
func (h *Handle) confirmLocalOptions(ctx context.Context) error {
	s := h.local
	s.selected = make(map[string]modelSelector)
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
		s.selected[choice.category] = modelSelector{id: option.ID, current: choice.value}
		if err := h.setOption(ctx, option.ID, choice.value); err != nil {
			return err
		}
	}
	return nil
}

func (s *localSelection) observe(raw json.RawMessage) error {
	options, err := readOptions(raw)
	if err != nil {
		return err
	}
	for category, want := range s.selected {
		option, ok := findOption(options, category)
		if !ok || option.ID != want.id || option.CurrentValue != want.current {
			return errModelDrift
		}
	}
	s.options = options
	return nil
}
