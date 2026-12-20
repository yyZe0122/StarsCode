package main

import (
	"bytes"
	"context"
	"io"
	"time"
)

const turnDiagnosticTimeout = 200 * time.Millisecond

// turnOutput waits for each write in order until cancellation. A blocked
// system write may outlive the command, so it owns its bytes until it returns.
type turnOutput struct {
	ctx       context.Context
	writer    io.Writer
	pending   <-chan turnWriteResult
	abandoned bool
}

type turnWriteResult struct {
	n   int
	err error
}

func newTurnOutput(ctx context.Context, writer io.Writer) *turnOutput {
	if output, ok := writer.(*turnOutput); ok {
		return output
	}
	return &turnOutput{ctx: ctx, writer: writer}
}

func (o *turnOutput) Write(p []byte) (int, error) {
	return o.write(o.ctx, p)
}

func (o *turnOutput) write(ctx context.Context, p []byte) (int, error) {
	// A reader can see the receipt before the interrupted writer returns.
	// Wait for that write to finish before reusing the same stream.
	if o.pending != nil {
		select {
		case <-o.pending:
			o.pending = nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	done := make(chan turnWriteResult, 1)
	data := bytes.Clone(p)
	go func() {
		n, err := o.writer.Write(data)
		done <- turnWriteResult{n, err}
	}()
	select {
	case written := <-done:
		return written.n, written.err
	case <-ctx.Done():
		select {
		case written := <-done:
			return written.n, written.err
		default:
			o.pending = done
			return 0, ctx.Err()
		}
	}
}

// Waiting for an interrupted write and printing the diagnostic share one
// deadline. Once it expires, later reports must not wait again.
func (o *turnOutput) report(message string) {
	if o.abandoned {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), turnDiagnosticTimeout)
	defer cancel()
	_, _ = o.write(ctx, []byte(message))
	o.abandoned = ctx.Err() != nil
}
