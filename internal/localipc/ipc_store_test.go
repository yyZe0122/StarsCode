package localipc

import (
	"context"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"testing"
)

func ipcTestStore(t *testing.T) *session.SQLiteStore {
	t.Helper()
	db, err := session.OpenSQLite(context.Background(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func storedWrite(t *testing.T, s *Server, id string) *receipt {
	t.Helper()
	for method, spec := range Methods {
		if spec.Access != "write" {
			continue
		}
		result, err := s.db.GetCommandReceipt(context.Background(), s.instanceID, id, method)
		if err != nil {
			continue
		}
		if result.State != "done" {
			t.Fatalf("command %s has state %s", id, result.State)
		}
		r := &receipt{bytes: framedPayload(result.Reply), done: make(chan struct{})}
		close(r.done)
		return r
	}
	t.Fatalf("missing command receipt %s", id)
	return nil
}
