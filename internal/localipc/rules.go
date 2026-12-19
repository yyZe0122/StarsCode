package localipc

import (
	"errors"
)

const RulesUnrecorded = "unrecorded"

type turnRulesHost interface {
	TurnRules(TurnRulesParams) (TurnRulesResult, error)
}

func (r *TurnRuleRecord) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if err := o.decode(map[string]any{
		"task_id": &r.TaskID, "start_seq": (*wireSequence)(&r.StartSeq), "state": &r.State,
	}, map[string]any{"rules": &r.Rules}); err != nil {
		return err
	}
	if !validLabel(r.TaskID) || r.StartSeq == 0 {
		return errors.New("localipc: invalid turn rules start")
	}
	switch r.State {
	case RulesUnrecorded:
		if len(r.Rules) == 0 {
			return nil
		}
	case "empty", "prepared", "applied":
		_, err := parseObject(r.Rules)
		return err
	}
	return errors.New("localipc: invalid turn rules state")
}
