package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

const (
	TurnSteering  = "turn_steering"
	SteerTurn     = "steer_turn"
	WithdrawSteer = "withdraw_steer"
	GetTurnSteers = "get_turn_steers"
	SteerApplied  = "steer.applied"
	MaxSteers     = 16
)

type SteerTurnParams struct {
	Workspace  string `json:"workspace"`
	TreeID     string `json:"tree_id"`
	RunID      string `json:"run_id"`
	StartSeq   int64  `json:"start_seq,string"`
	BindingSeq int64  `json:"binding_seq,string"`
	Input      string `json:"input"`

	// Granted by this connection for a possible follow-up, never decoded from the request.
	Grants StartTurnParams `json:"-"`
}

type SteerTurnResult struct {
	SteerID   string `json:"steer_id"`
	QueuedSeq int64  `json:"queued_seq,string"`
}

type WithdrawSteerParams struct {
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id"`
	RunID     string `json:"run_id"`
	SteerID   string `json:"steer_id"`
}

type GetTurnSteersParams struct {
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id"`
	RunID     string `json:"run_id,omitempty"`
	SteerID   string `json:"steer_id,omitempty"`
}

type TurnSteersResult struct {
	HeadSeq    int64       `json:"head_seq,string"`
	RunID      string      `json:"run_id"`
	StartSeq   int64       `json:"start_seq,string"`
	BindingSeq int64       `json:"binding_seq,string"`
	Mode       string      `json:"mode"`
	Items      []SteerItem `json:"items"`
}

type SteerItem struct {
	SteerID     string        `json:"steer_id"`
	QueuedSeq   int64         `json:"queued_seq,string"`
	UpdatedSeq  int64         `json:"updated_seq,string"`
	State       string        `json:"state"`
	TargetRunID string        `json:"target_run_id,omitempty"`
	Input       *HistoryInput `json:"input,omitempty"`
}

type steeringHost interface {
	SteerTurn(string, SteerTurnParams) (SteerTurnResult, error)
	WithdrawSteer(WithdrawSteerParams) error
	GetTurnSteers(context.Context, GetTurnSteersParams) (TurnSteersResult, error)
}

func ValidSteerID(id string) bool { return validRequestID(id) }

func steeringMethod(m string) bool { return m == SteerTurn || m == WithdrawSteer || m == GetTurnSteers }

func allowsSteering(caps []string) bool {
	return slices.Contains(caps, TurnSteering) && slices.Contains(caps, RootHistory) && slices.Contains(caps, TaskHistory)
}

func (h HelloAck) SupportsTurnSteering() bool { return h.Minor >= 7 && allowsSteering(h.Capabilities) }

var errSteering = errors.New("localipc: invalid turn steering message")

func decodeSteeringParams(m string, o object) (any, error) {
	var q GetTurnSteersParams
	fields := map[string]any{"workspace": (*unicodeText)(&q.Workspace), "tree_id": &q.TreeID}
	filter := map[string]any{"run_id": &q.RunID, "steer_id": &q.SteerID}
	var p SteerTurnParams
	switch m {
	case SteerTurn:
		fields["run_id"] = &q.RunID
		fields["start_seq"] = (*wireSequence)(&p.StartSeq)
		fields["binding_seq"] = (*wireSequence)(&p.BindingSeq)
		fields["input"] = (*unicodeText)(&p.Input)
		filter = nil
	case WithdrawSteer:
		fields["run_id"] = &q.RunID
		fields["steer_id"] = &q.SteerID
		filter = nil
	}
	if o.decode(fields, filter) != nil || q.Workspace == "" || !hexIDPattern.MatchString(q.TreeID) ||
		(m != GetTurnSteers || o["run_id"] != nil) && !hexIDPattern.MatchString(q.RunID) || (m == WithdrawSteer || o["steer_id"] != nil) && !validRequestID(q.SteerID) {
		return nil, errSteering
	}
	switch m {
	case SteerTurn:
		p.Workspace, p.TreeID, p.RunID = q.Workspace, q.TreeID, q.RunID
		return p, nil
	case WithdrawSteer:
		return WithdrawSteerParams(q), nil
	}
	return q, nil
}

func (i *SteerItem) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	*i = SteerItem{}
	if o.decode(map[string]any{"steer_id": &i.SteerID, "state": &i.State,
		"queued_seq": (*wireSequence)(&i.QueuedSeq), "updated_seq": (*wireSequence)(&i.UpdatedSeq)},
		map[string]any{"target_run_id": &i.TargetRunID, "input": &i.Input}) != nil || o["target_run_id"] != nil && i.TargetRunID == "" {
		return errSteering
	}
	return nil
}

func (v SteerTurnResult) validate() error {
	if !validRequestID(v.SteerID) || v.QueuedSeq < 2 {
		return errSteering
	}
	return nil
}

func (v TurnSteersResult) validate() error {
	if !hexIDPattern.MatchString(v.RunID) || v.StartSeq < 1 || v.StartSeq > v.HeadSeq || v.BindingSeq < 1 || v.BindingSeq > v.HeadSeq ||
		v.Mode != "live" && v.Mode != "queue" && v.Mode != "disabled" || v.Items == nil || len(v.Items) > MaxSteers {
		return errSteering
	}
	prev := v.StartSeq
	seen := map[string]bool{}
	for _, i := range v.Items {
		if !validRequestID(i.SteerID) || seen[i.SteerID] || i.QueuedSeq <= prev || i.UpdatedSeq < i.QueuedSeq || i.UpdatedSeq > v.HeadSeq ||
			i.Input != nil && (i.Input.Kind != "user" || i.Input.Bytes > HistoryInputInlineBytes || i.Input.validate() != nil) {
			return errSteering
		}
		switch i.State {
		case "continued":
			if !hexIDPattern.MatchString(i.TargetRunID) || i.TargetRunID == v.RunID {
				return errSteering
			}
		case "queued", "deferred", "sending", "applied", "unknown", "withdrawn", "held":
			if i.TargetRunID != "" {
				return errSteering
			}
		default:
			return errSteering
		}
		seen[i.SteerID] = true
		prev = i.QueuedSeq
	}
	return nil
}

type steeringReply struct {
	method, id, run string
	after           int64
}

func (w steeringReply) matches(value any) bool {
	switch v := value.(type) {
	case Empty:
		return w.method == WithdrawSteer
	case SteerTurnResult:
		return w.method == SteerTurn && v.SteerID == w.id && v.QueuedSeq > w.after
	case TurnSteersResult:
		return w.method == GetTurnSteers && (w.run == "" || v.RunID == w.run) &&
			(w.id == "" || len(v.Items) == 0 || len(v.Items) == 1 && v.Items[0].SteerID == w.id)
	}
	return false
}

func steeringError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	errors.As(err, &code)
	switch code {
	case "steer_stale", "steer_full", "steer_not_withdrawable", "request_id_conflict", "invalid_input":
		return code
	}
	return historyCode(code)
}

func (c *serverConn) dispatchSteering(ctx context.Context, req Request) error {
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return errSteering
	}
	params, err := decodeSteeringParams(req.Method, o)
	if err != nil {
		return err
	}
	switch p := params.(type) {
	case GetTurnSteersParams:
		c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
			v, err := c.server.host.(steeringHost).GetTurnSteers(ctx, p)
			if err == nil && !(steeringReply{method: req.Method, id: p.SteerID, run: p.RunID}).matches(v) {
				return nil, CommandError("invalid_result")
			}
			return v, steeringError(err)
		})
		return nil
	case SteerTurnParams:
		p.Grants = StartTurnParams{VideoInput: c.videoInput, MediaOutput: c.mediaOutput, AllowRecall: c.allowRecall, NoProfileCandidates: !c.profileCandidates,
			NoAntigravity: !c.selection || !slices.Contains(c.capabilities, OfficialLocalAuth)}
		params = p
	}
	req.Params = params
	r, code := c.server.registerWrite(req)
	if code != "" {
		c.reply(errorReply(req.RequestID, code))
	} else {
		c.waitReply(r)
	}
	return nil
}
