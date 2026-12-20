package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

const turnTestReceipt = "tree_id=" + fixtureTree + " run_id=" + fixtureRun + "\n"

type gatedTurnWriter struct {
	text    string
	release chan struct{}
}

func (w *gatedTurnWriter) Write(p []byte) (int, error) {
	w.text += string(p)
	<-w.release
	return len(p), nil
}

func interruptTurnReceipt(t *testing.T) (*turnOutput, *gatedTurnWriter) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	dst := &gatedTurnWriter{release: make(chan struct{})}
	out := newTurnOutput(ctx, dst)
	done := make(chan error, 1)
	go func() {
		_, err := out.Write([]byte(turnTestReceipt))
		done <- err
	}()
	synctest.Wait()
	if dst.text != turnTestReceipt {
		t.Errorf("visible receipt = %q", dst.text)
	}
	cancel()
	if err := waitForTurnExit(t, done); err != context.Canceled {
		t.Errorf("interrupted write = %v", err)
	}
	return out, dst
}

func TestTurnOutputReportsAfterInterruptedReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out, dst := interruptTurnReceipt(t)
		const hints = "To follow: starscode attach " + fixtureTree + " " + fixtureRun + "\n" +
			"To request cancellation: starscode cancel " + fixtureTree + " " + fixtureRun + "\n"

		go out.report(hints)
		synctest.Wait()
		if dst.text != turnTestReceipt {
			t.Errorf("concurrent diagnostic write: %q", dst.text)
		}
		close(dst.release)
		synctest.Wait()
		if dst.text != turnTestReceipt+hints {
			t.Fatalf("diagnostics after releasing receipt = %q", dst.text)
		}
	})
}

func TestTurnOutputSharesDiagnosticDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out, dst := interruptTurnReceipt(t)
		defer close(dst.release)
		// Release only the receipt halfway through the virtual deadline.
		start := time.Now()
		timer := time.AfterFunc(turnDiagnosticTimeout/2, func() { dst.release <- struct{}{} })
		defer timer.Stop()
		out.report("hints\n")
		out.report("later error\n")
		synctest.Wait()
		if elapsed := time.Since(start); elapsed != turnDiagnosticTimeout || dst.text != turnTestReceipt+"hints\n" {
			t.Fatalf("diagnostics after %v = %q", elapsed, dst.text)
		}
	})
}
