package session

import (
	"errors"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
	"testing"
)

func TestTailWithLease(t *testing.T) {
	bothStores(t, func(t *testing.T, s *Store) {
		id := createTestSession(t, s, Session{Workspace: t.TempDir()}).ID
		token := acquireTestTurn(t, s, id)
		if last, err := s.TailWithLease(t.Context(), id, token); err != nil || last.ID != 0 {
			t.Fatalf("empty: %+v %v", last, err)
		}
		appendTestRecord(t, s, id, token, providerapi.Message{Role: providerapi.RoleUser, Content: "question"}, providerapi.Usage{})
		appendTestRecord(t, s, id, token, providerapi.Message{Role: providerapi.RoleAssistant, Content: "answer", ToolCalls: []providerapi.ToolCall{{ID: "a", Name: "read", Arguments: "{}"}}}, providerapi.Usage{})
		if err := s.SetSummaryWithLease(t.Context(), id, token, "summary", 2, nil); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			last, err := s.TailWithLease(t.Context(), id, token)
			if err != nil || last.ID != 2 || len(last.Message.ToolCalls) != 1 || last.Message.ToolCalls[0].ID != "a" {
				t.Fatalf("summarized tail: %+v %v", last, err)
			}
			last.Message.ToolCalls[0].ID = "modified"
		}
		if _, err := s.TailWithLease(t.Context(), id, "wrong"); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		if err := s.Release(t.Context(), id, token); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TailWithLease(t.Context(), id, token); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
	})
}
