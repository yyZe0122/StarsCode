package coreclient_test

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
