package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowFeedbackPrivateRecoveryAndDelete(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *SQLiteStore) {
		ctx := t.Context()
		const feedback = "只修改订单导出\nPRIVATE"
		if _, err := log.StageWorkflowFeedback(ctx, testTreeID, 1, feedback); err == nil {
			t.Fatal("feedback created a tree")
		}
		in := testTreeInput(t, "ordinary input")
		if _, err := appendTestInput(t, log, ctx, in); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"", "  ", "\xff", strings.Repeat("x", MaxWorkflowFeedbackBytes+1)} {
			if _, err := log.StageWorkflowFeedback(ctx, testTreeID, 2, text); !errors.Is(err, ErrInvalidTreeInput) {
				t.Fatal("accepted invalid feedback")
			}
		}
		if _, err := log.StageWorkflowFeedback(ctx, testTreeID, 3, feedback); err == nil {
			t.Fatal("accepted the wrong answer sequence")
		}
		discard, err := log.StageWorkflowFeedback(ctx, testTreeID, 2, "uncommitted")
		if err != nil || discard() != nil {
			t.Fatal("failed to discard uncommitted feedback")
		}
		read := func(seq int64, want string) {
			t.Helper()
			if got, err := log.ReadWorkflowFeedback(ctx, testTreeID, seq); err != nil || got != want {
				t.Fatalf("review %d returned %d bytes: %v", seq, len(got), err)
			}
		}
		read(2, "")
		if _, err := log.StageWorkflowFeedback(ctx, testTreeID, 2, feedback); err != nil {
			t.Fatal(err)
		}
		if _, err := log.StageWorkflowFeedback(ctx, testTreeID, 2, "replacement"); err == nil {
			t.Fatal("replaced a staged version")
		}
		appendTestTree(t, log, testTreeID, 1, `{}`)
		read(2, feedback)
		read(3, "")
		if text, err := log.ReadTreeInput(ctx, in.Ref()); err != nil || text != in.text {
			t.Fatal("feedback changed ordinary input")
		}
		if log.Persistent() {
			dir := filepath.Join(log.dir, testTreeID, "inputs")
			path := filepath.Join(dir, workflowFeedbackName(testTreeID, 2))
			checkPrivateTreeInput(t, dir, true)
			checkPrivateTreeInput(t, path, false)
			log = openObjectStore(t, filepath.Dir(filepath.Dir(filepath.Dir(log.dir))))
			read(2, feedback)
			if err := os.Rename(path, filepath.Join(dir, workflowFeedbackName(testTreeID, 3))); err != nil {
				t.Fatal(err)
			}
			if got, err := log.ReadWorkflowFeedback(ctx, testTreeID, 3); !errors.Is(err, ErrTreeCorrupt) || got != "" {
				t.Fatal("read another review's body")
			}

		}
		purgeObjectTree(t, log, 2)
		if got, _ := log.ReadWorkflowFeedback(ctx, testTreeID, 2); got != "" {
			t.Fatal("feedback survived tree deletion")
		}
	})
}
