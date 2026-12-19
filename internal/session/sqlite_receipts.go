package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"time"
)

var (
	ErrCommandConflict   = errors.New("request ID already registered with a different signature or method")
	ErrCommandGrants     = errors.New("command grants do not match the original request")
	ErrCommandNotPending = errors.New("no matching pending command")
	receiptID            = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
)

// Signature is the SHA-256 of the canonical parameters produced by IPC.
// Grants are checked separately because they are connection-local authority.
type CommandKey struct {
	OriginInstance string
	RequestID      string
	Method         string
	Signature      []byte
	Grants         int64
}

type CommandReceipt struct {
	CommandKey
	State     string
	Reply     []byte
	CreatedAt string
	RetireAt  string
}

type CommandResult struct {
	CommandKey
	Reply       []byte
	CompletedAt time.Time
}

const receiptSQL = `SELECT origin_instance,request_id,method,signature,grants,state,reply,created_at,coalesce(retire_at,'')
	FROM command_receipts WHERE origin_instance=? AND request_id=?`

func scanReceipt(row sqliteScanner) (CommandReceipt, error) {
	var r CommandReceipt
	err := row.Scan(&r.OriginInstance, &r.RequestID, &r.Method, &r.Signature, &r.Grants, &r.State, &r.Reply, &r.CreatedAt, &r.RetireAt)
	return r, err
}

// RegisterCommand returns fresh=true only to the writer allowed to execute.
// A retry can read its original receipt, including an unknown outcome, but
// never starts a second attempt.
func (s *SQLiteStore) RegisterCommand(ctx context.Context, key CommandKey, at time.Time) (receipt CommandReceipt, fresh bool, err error) {
	if !treeIDPattern.MatchString(key.OriginInstance) || !receiptID.MatchString(key.RequestID) ||
		!treeTypePattern.MatchString(key.Method) || len(key.Signature) != sha256.Size || key.Grants < 0 || at.IsZero() {
		return CommandReceipt{}, false, ErrInvalidTreeInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CommandReceipt{}, false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO command_receipts
		(origin_instance,request_id,method,signature,grants,state,created_at) VALUES(?,?,?,?,?,'pending',?)
		ON CONFLICT(origin_instance,request_id) DO NOTHING`,
		key.OriginInstance, key.RequestID, key.Method, key.Signature, key.Grants, sqliteTime(at))
	if err != nil {
		return CommandReceipt{}, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return CommandReceipt{}, false, err
	}
	receipt, err = scanReceipt(tx.QueryRowContext(ctx, receiptSQL, key.OriginInstance, key.RequestID))
	if err != nil {
		return CommandReceipt{}, false, err
	}
	if receipt.Method != key.Method || !bytes.Equal(receipt.Signature, key.Signature) {
		return CommandReceipt{}, false, ErrCommandConflict
	}
	if receipt.Grants != key.Grants {
		return CommandReceipt{}, false, ErrCommandGrants
	}
	if err := tx.Commit(); err != nil {
		return CommandReceipt{}, false, err
	}
	return receipt, n == 1, nil
}

// GetCommandReceipt performs a read-only lookup in the original instance.
// The IPC caller enforces access to the stored grants before exposing a reply.
func (s *SQLiteStore) GetCommandReceipt(ctx context.Context, origin, requestID, method string) (CommandReceipt, error) {
	return scanReceipt(s.db.QueryRowContext(ctx, receiptSQL+" AND method=?", origin, requestID, method))
}

// SettleCommand is for commands without a tree event. A command that commits
// an event supplies TreeDelta.Receipt instead.
func (s *SQLiteStore) SettleCommand(ctx context.Context, result CommandResult) error {
	return settleCommand(ctx, s.db, result)
}

func settleCommand(ctx context.Context, db sqliteWriter, r CommandResult) error {
	if len(r.Signature) != sha256.Size || len(r.Reply) == 0 || len(r.Reply) > 1024 || r.CompletedAt.IsZero() {
		return ErrInvalidTreeInput
	}
	result, err := db.ExecContext(ctx, `UPDATE command_receipts SET state='done',reply=?,retire_at=?
		WHERE origin_instance=? AND request_id=? AND method=? AND signature=? AND grants=? AND state='pending'`,
		r.Reply, sqliteTime(r.CompletedAt.Add(sqliteRetention)), r.OriginInstance, r.RequestID, r.Method, r.Signature, r.Grants)
	return sqliteChanged(result, err, ErrCommandNotPending)
}

// RecoverCommands is called after acquiring the Core instance lock. Unknown
// outcomes are never rewritten as failures or made eligible for execution.
func (s *SQLiteStore) RecoverCommands(ctx context.Context, currentInstance string) (int64, error) {
	if !treeIDPattern.MatchString(currentInstance) {
		return 0, ErrInvalidTreeInput
	}
	result, err := s.db.ExecContext(ctx, `UPDATE command_receipts SET state='unknown'
		WHERE state='pending' AND origin_instance<>?`, currentInstance)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const retireCommandSQL = `DELETE FROM command_receipts
	WHERE state='done' AND retire_at<=? AND origin_instance<>?`

// RetireCommands only retires completed commands of earlier instances, at
// least fourteen days after settlement. An unknown attempt stays frozen.
func (s *SQLiteStore) RetireCommands(ctx context.Context, currentInstance string, now time.Time) (int64, error) {
	if !treeIDPattern.MatchString(currentInstance) || now.IsZero() {
		return 0, ErrInvalidTreeInput
	}
	result, err := s.db.ExecContext(ctx, retireCommandSQL, sqliteTime(now), currentInstance)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *SQLiteStore) MarkCommandUnknown(ctx context.Context, k CommandKey) error {
	result, err := s.db.ExecContext(ctx, "UPDATE command_receipts SET state='unknown' WHERE origin_instance=? AND request_id=? AND method=? AND signature=? AND grants=? AND state='pending'", k.OriginInstance, k.RequestID, k.Method, k.Signature, k.Grants)
	return sqliteChanged(result, err, ErrCommandNotPending)
}
