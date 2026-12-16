package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// receiveTurn is the only reader. A successful pipe write is not an
// acknowledgement. A peer response can also race the writer's return.
type steerRPC struct {
	id      string
	item    *driver.Steer
	write   *pipeWrite
	timeout <-chan time.Time
}

func (s *steerRPC) written() <-chan error {
	if s.write != nil {
		return s.write.result
	}
	return nil
}

func (s *steerRPC) start(ctx context.Context, t *transport, turn *turnProjection) error {
	item, err := turn.steering.Claim()
	if err != nil || item == nil {
		return err
	}
	id := t.nextID.Add(1)
	params := map[string]any{"threadId": turn.threadID, "expectedTurnId": turn.turnID, "input": []inputText{{Type: "text", Text: item.Text}}}
	write, err := t.beginSend(ctx, rpcRequest{ID: id, Method: "turn/steer", Params: params}, true)
	if err != nil {
		return item.Settle(driver.SteerDeferred)
	}
	*s = steerRPC{id: strconv.FormatInt(id, 10), item: item, write: write, timeout: time.After(startupWait)}
	return nil
}

func (s *steerRPC) settle(outcome driver.SteerOutcome) error {
	item := s.item
	s.item = nil
	if s.write == nil {
		s.timeout = nil
	}
	return item.Settle(outcome)
}

func (s *steerRPC) response(turnID string, m rpcMessage) error {
	outcome := driver.SteerUnknown
	var fields providerconfig.Fields
	if m.Error != nil {
		if fields.UnmarshalJSON(m.Error) == nil && fields["code"] == json.Number("-32601") {
			outcome = driver.SteerDeferred
		}
	} else {
		if fields.UnmarshalJSON(m.Result) == nil && fields["turnId"] == turnID {
			outcome = driver.SteerApplied
		}
	}
	return s.settle(outcome)
}

func (s *steerRPC) end() error {
	if s.item == nil {
		return nil
	}
	if s.write != nil && s.write.state.CompareAndSwap(writeReady, writeWithdrawn) {
		return s.settle(driver.SteerDeferred)
	}
	return s.settle(driver.SteerUnknown)
}

func (s *steerRPC) finishWrite(err error) error {
	if err != nil {
		if settleErr := s.end(); settleErr != nil {
			return settleErr
		}
		return errors.New("Codex steering write failed")
	}
	s.write = nil
	if s.item == nil {
		s.timeout = nil
	}
	return nil
}
