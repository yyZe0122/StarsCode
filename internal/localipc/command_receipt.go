package localipc

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

func (p GetCommandReceiptParams) validate() error {
	if checkInstanceID(p.OriginInstance) != nil || !validRequestID(p.RequestID) || Methods[p.Method].Access != "write" {
		return errors.New("localipc: invalid command receipt key")
	}
	return nil
}

func decodeReceiptParams(o object) (GetCommandReceiptParams, error) {
	var p GetCommandReceiptParams
	if err := o.decode(map[string]any{"origin_instance": &p.OriginInstance, "request_id": &p.RequestID, "method": &p.Method}, nil); err != nil {
		return p, err
	}
	return p, p.validate()
}

func (r CommandReceipt) validate() error { return r.ValidateFor("") }

// ValidateFor checks the bounded base frame and, when available, the original
// request ID. A diagnostic detail is valid only on a live reply.
func (r CommandReceipt) ValidateFor(requestID string) error {
	switch r.State {
	case "pending", "unknown":
		if r.Reply == "" {
			return nil
		}
	case "done":
		size := len(r.Reply) + frameHeaderSize
		if size > maxReceiptBytes {
			break
		}
		o, err := parseObject([]byte(r.Reply))
		var kind string
		if err != nil || o.take("kind", &kind) != nil {
			break
		}
		var id string
		switch kind {
		case "result":
			if frame, err := decodeResult(o, size); err == nil {
				reply := frame.(Result)
				switch reply.Value.(type) {
				case GetCommandReceiptResult, HandoffCapabilitiesResult, ToolCallCapabilitiesResult, PrepareHandoffResult, ConfigCatalogResult,
					RootHistoryResult, TaskHistoryResult, RootTurnItemsResult, OfficialModelsDiscoverResult:
					// A read-only reply cannot settle a write.
				default:
					id = reply.RequestID
				}
			}
		case "error":
			if frame, err := decodeError(o, size); err == nil && frame.(Error).Detail == "" && !frame.(Error).hasModelCheck() {
				failure := frame.(Error)
				if failure.Code != CodeResumeUnavailable || failure == (Error{RequestID: failure.RequestID, Code: CodeResumeUnavailable}) {
					id = failure.RequestID
				}
			}
		}
		if id != "" && (requestID == "" || id == requestID) {
			return nil
		}
	}
	return errors.New("localipc: invalid command receipt")
}

// The order is the persistent grant bit assignment. Store only authorizations
// used by the original operation, separately from the typed parameter hash.
func commandGrants(video, media, recall, antigravity, profiles bool, config configGrants, continuity bool) int64 {
	var grants int64
	for bit, on := range []bool{video, media, recall, antigravity, profiles, config.local, config.official, config.efforts, continuity} {
		if on {
			grants |= 1 << bit
		}
	}
	return grants
}

func (c *serverConn) commandReceipt(ctx context.Context, p GetCommandReceiptParams, continuity bool) (GetCommandReceiptResult, error) {
	var v GetCommandReceiptResult
	if !c.ack.Allows(p.Method) {
		return v, CommandError("unsupported_command")
	}
	r, err := c.server.db.GetCommandReceipt(ctx, p.OriginInstance, p.RequestID, p.Method)
	if errors.Is(err, sql.ErrNoRows) {
		return v, CommandError("not_found")
	}
	if err != nil {
		return v, CommandError("storage_error")
	}
	config := availableConfigGrants(c.capabilities, p.Method)
	available := commandGrants(c.videoInput, c.mediaOutput, c.allowRecall, c.ack.SupportsAntigravity(), c.profileCandidates, config, continuity)
	if r.Grants&^available != 0 {
		return v, CommandError("unsupported_command")
	}
	v.CommandReceipt = CommandReceipt{State: r.State, Reply: string(r.Reply)}
	return v, v.CommandReceipt.ValidateFor(p.RequestID)
}

type commandContextKey struct{}
type commandAttempt struct {
	key       session.CommandKey
	staged    bool
	uncertain bool
	reply     any
}

// WithCommand transfers only the registered write identity onto Core's own
// lifetime/deadline. Neither a disconnect nor the execution inherits a waiter.
func WithCommand(base, from context.Context) context.Context {
	if a, ok := from.Value(commandContextKey{}).(*commandAttempt); ok {
		return context.WithValue(base, commandContextKey{}, a)
	}
	return base
}

func WithCheckpointReceipt(base, from context.Context, r CheckpointReply) context.Context {
	if a, ok := from.Value(commandContextKey{}).(*commandAttempt); ok {
		a.reply = CheckpointResult{Checkpoint: r}
	}
	return WithCommand(base, from)
}

// CommitReceipt is called only at the write's actual business commit.
func CommitReceipt(ctx context.Context, value any) *session.CommandResult {
	a, ok := ctx.Value(commandContextKey{}).(*commandAttempt)
	if !ok {
		return nil
	}
	if a.key.Method == WorkflowDecide || a.key.Method == WorkflowSupplement {
		value = Empty{}
	}
	if a.reply != nil {
		value = a.reply
	}
	reply, _ := encodeReply(a.key.RequestID, value, nil, maxReceiptBytes)
	a.staged = true
	return &session.CommandResult{CommandKey: a.key, Reply: reply[frameHeaderSize:], CompletedAt: time.Now()}
}

func UncertainCommand(ctx context.Context) {
	if a, ok := ctx.Value(commandContextKey{}).(*commandAttempt); ok {
		a.uncertain = true
	}
}

func (s *Server) admitWrite(req Request, grants int64, handoffError string) (*receipt, string) {
	ctx := context.Background()
	// Invalid handoffs can exceed the signature budget. Check the ID directly.
	if handoffError != "" {
		if _, err := s.db.GetCommandReceipt(ctx, s.instanceID, req.RequestID, req.Method); err == nil {
			return nil, "request_id_conflict"
		}
		return nil, handoffError
	}
	sig := signature(req)
	key := session.CommandKey{OriginInstance: s.instanceID, RequestID: req.RequestID, Method: req.Method, Signature: sig.params[:], Grants: grants}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if r := s.writes[req.RequestID]; r != nil {
		if r.signature != sig {
			return nil, "request_id_conflict"
		}
		if r.grants != grants {
			return nil, "unsupported_command"
		}
		return r, ""
	}
	stored, fresh, err := s.db.RegisterCommand(ctx, key, time.Now())
	switch {
	case errors.Is(err, session.ErrCommandConflict):
		return nil, "request_id_conflict"
	case errors.Is(err, session.ErrCommandGrants):
		return nil, "unsupported_command"
	case err != nil:
		return nil, "storage_error"
	}
	r := &receipt{signature: sig, grants: grants, done: make(chan struct{})}
	if !fresh {
		if stored.State != "done" {
			return nil, "run_unresolved"
		}
		r.bytes = framedPayload(stored.Reply)
		close(r.done)
		return r, ""
	}
	s.writes[req.RequestID] = r
	go func() {
		a := &commandAttempt{key: key}
		value, err := executeWrite(context.WithValue(ctx, commandContextKey{}, a), s.host, req)
		r.bytes, r.detailedBytes = encodeReply(req.RequestID, value, err, maxReceiptBytes)
		if !a.staged || err != nil || a.reply != nil {
			if e := s.finishCommand(ctx, a, r.bytes); e != nil {
				r.bytes, r.detailedBytes = errorReply(req.RequestID, "storage_error"), nil
			}
		}
		s.writeMu.Lock()
		delete(s.writes, req.RequestID)
		close(r.done)
		s.writeMu.Unlock()
	}()
	return r, ""
}

// Persist only the bounded base reply. Details and diagnostic paths belong
// to the live response and never to an idempotency record.
func (s *Server) finishCommand(ctx context.Context, a *commandAttempt, frame []byte) error {
	k := a.key
	if a.staged {
		r, err := s.db.GetCommandReceipt(ctx, k.OriginInstance, k.RequestID, k.Method)
		if err != nil || r.State == "done" {
			return err
		}
		if a.uncertain {
			return s.db.MarkCommandUnknown(ctx, k)
		}
	}
	payload := frame[frameHeaderSize:]
	// encodeReply has already validated the typed base frame. In particular,
	// Failure.File is a fixed config filename enum, never an arbitrary path.
	return s.db.SettleCommand(ctx, session.CommandResult{CommandKey: k, Reply: payload, CompletedAt: time.Now()})
}
