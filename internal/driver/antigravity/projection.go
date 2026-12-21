package antigravity

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type stepState struct {
	kind string
	done bool
	tool *driver.ToolCallMarker
}

type stepUpdate struct {
	stepState
	index    int64
	id, text string
	usage    *providerapi.Usage
}

// Project only the documented assistant field. Never carry tool names,
// arguments, output, subagent details or user input into the event stream.
func parseStep(id string, payload providerconfig.Fields) (stepUpdate, bool) {
	number, _ := payload["step_index"].(json.Number)
	index, err := number.Int64()
	kind, _ := payload["step_type"].(string)
	state, _ := payload["state"].(string)
	if err != nil || index < 0 || kind == "" || state != "ACTIVE" && state != "DONE" {
		return stepUpdate{}, false
	}
	step := stepUpdate{stepState: stepState{kind: kind, done: state == "DONE"}, index: index, id: id}
	if kind == "agent_response" && step.done {
		fields, _ := payload["usage"].(providerconfig.Fields)
		step.usage = responseUsage(fields)
	}
	if value, present := payload["text_delta"]; present && kind == "agent_response" {
		text, ok := value.(string)
		if !ok {
			return stepUpdate{}, false
		}
		step.text = text
	}
	return step, true
}

type streamProjection struct {
	emit     func(driver.Event)
	withhold func(string) bool
	steps    map[int64]stepState
	text     strings.Builder
	sent     int
	last     int // start of the most recent agent_response

	resumed, unowned, complex bool
	priorStep, current        int64
	responses                 int
	usage                     *providerapi.Usage
}

var errPrivate = providerapi.WithFailure(errors.New("Antigravity reply withheld because it contains private data"), providerapi.OfficialFailure(ID, "turn_failed"))

func (p *streamProjection) private(id, text string) bool {
	return strings.Contains(strings.ToLower(text), id) || p.withhold(text)
}

func (p *streamProjection) update(step stepUpdate) error {
	prev, seen := p.steps[step.index]
	if seen && (prev.kind != step.kind || prev.done) {
		return errStream
	}
	p.observe(step, seen)
	if step.kind == "tool" && p.emit != nil {
		step.tool = prev.tool
		if !seen {
			step.tool = new(driver.ToolCallMarker)
		}
	}
	p.steps[step.index] = step.stepState
	switch step.kind {
	case "agent_response":
		if !seen {
			p.last = p.sent
		}
		end := p.text.Len() + len(step.text)
		if end > maxResponse {
			if p.emit == nil {
				p.complex = true
				return nil
			}
			return errStream
		}
		p.text.WriteString(step.text)
		if p.emit == nil {
			return nil
		}
		// A frame can end in the middle of a token or UUID. Keep a trailing
		// ASCII word private until a boundary or the end of this step.
		if !step.done {
			complete := strings.TrimRightFunc(step.text, func(r rune) bool { return '!' <= r && r <= '~' })
			if complete == "" {
				return nil
			}
			end -= len(step.text) - len(complete)
		}
		if end == p.sent {
			return nil
		}
		// Inspect the complete prefix before each publication so a secret or
		// conversation ID split across frames cannot bypass the host filter.
		if p.private(step.id, p.text.String()) {
			return errPrivate
		}
		delta := p.text.String()[p.sent:end]
		encoded, _ := json.Marshal(delta)
		if len(encoded) > maxResponse {
			return errStream
		}
		p.emit(driver.Event{Type: "delta", Text: delta})
		p.sent = end
	case "tool":
		if p.emit == nil {
			return nil
		}
		const tool = "Antigravity tool"
		if !seen {
			p.emit(driver.Event{Type: "tool_start", Tool: tool, ToolCall: step.tool})
		} else if !step.done {
			p.emit(driver.Event{Type: "tool_progress", Tool: tool, ToolCall: step.tool})
		}
		if step.done {
			p.emit(driver.Event{Type: "tool_end", Tool: tool, ToolCall: step.tool})
		}
	}
	return nil
}

func (p *streamProjection) finish(answer reply, message string) (reply, error) {
	if p.private(answer.id, answer.text) {
		return reply{}, errPrivate
	}
	// Only an exact prefix can be completed on an append-only stream. A
	// result may cover just the final response after earlier tool steps.
	sent := p.text.String()[:p.sent]
	if !strings.HasPrefix(answer.text, sent) {
		if p.last == 0 || !strings.HasPrefix(answer.text, sent[p.last:]) {
			return reply{}, errStream
		}
		if p.private(answer.id, sent[:p.last]+answer.text) {
			return reply{}, errPrivate
		}
		sent = sent[p.last:]
	}
	answer.sent = len(sent)
	last := p.steps[p.current]
	if !p.unowned && last.kind == "agent_response" && last.done {
		answer.usage = p.usage
		if !p.complex && p.responses == 1 && p.text.String() == answer.text {
			// Headless adds a final LF that session/load omits. Preserve
			// every other byte, including a newline in the reply itself.
			answer.point = progress(answer.id, p.current, message, strings.TrimSuffix(answer.text, "\n"))
		}
	}
	return answer, nil
}
