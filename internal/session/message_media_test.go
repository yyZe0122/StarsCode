package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestMediaSessionRecords(t *testing.T) {
	bothStores(t, func(t *testing.T, store *Store) {
		item := createTestSession(t, store, Session{Workspace: "workspace"})
		token := acquireTestTurn(t, store, item.ID)
		ref := providerapi.MediaRef{
			WorkspaceKey: strings.Repeat("1", 64), TreeID: item.ID, MediaID: NewID(),
			MIME: "image/webp", Bytes: 100, SHA256: strings.Repeat("2", 64),
		}
		makeMessage := func(role providerapi.Role, text string) providerapi.Message {
			t.Helper()
			m, err := providerapi.NewMediaMessage(role, text, ref)
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		pure := makeMessage(providerapi.RoleUser, "")
		block := pure.Blocks[0]
		for _, bad := range []providerapi.Message{
			{Role: providerapi.RoleUser, Content: " "},
			{Role: providerapi.RoleUser, Blocks: []providerapi.MessageBlock{}},
			{Role: providerapi.RoleUser, Content: "twice", Blocks: pure.Blocks},
			{Role: providerapi.RoleUser, Blocks: []providerapi.MessageBlock{block, block}},
			{Role: providerapi.RoleUser, Blocks: []providerapi.MessageBlock{{Type: "text", Text: "only"}}},
			{Role: providerapi.RoleTool, Blocks: pure.Blocks},
			{Role: providerapi.RoleAssistant, Blocks: pure.Blocks, Replay: &providerapi.Replay{}},
		} {
			if _, err := store.AppendWithLease(t.Context(), item.ID, token, bad, providerapi.Usage{}); err == nil {
				t.Fatalf("accepted %+v", bad)
			}
		}
		appendTestRecord(t, store, item.ID, token, pure, providerapi.Usage{})
		appendTestRecord(t, store, item.ID, token, makeMessage(providerapi.RoleAssistant, "output"), providerapi.Usage{})
		if got := getTestSession(t, store, item.ID); got.Title != "" {
			t.Fatalf("unexpected title %q", got.Title)
		}
		caption := makeMessage(providerapi.RoleUser, strings.Repeat("图", 81))
		appendTestRecord(t, store, item.ID, token, caption, providerapi.Usage{})
		caption.Blocks[0].Text, pure.Blocks[0].Ref.MediaID = "changed", NewID()
		if store.dir != "" {
			store = openTestStore(t, store.dir)
		}
		if got := getTestSession(t, store, item.ID); got.Title != strings.Repeat("图", 80) {
			t.Fatalf("title = %q", got.Title)
		}
		for range 2 {
			rows, err := store.Records(t.Context(), item.ID, 0)
			if err != nil || len(rows) != 3 || rows[0].Message.Blocks[0].Ref != ref ||
				rows[1].Message.Text() != "output" || rows[2].Message.Text() != strings.Repeat("图", 81) {
				t.Fatalf("records = %+v, %v", rows, err)
			}
			rows[0].Message.Blocks[0].Ref.MediaID, rows[2].Message.Blocks[0].Text = NewID(), "changed"
		}
	})
}

func TestMediaSessionRejectsInvalidRecordWithValidCRC(t *testing.T) {
	event := logEvent{Message: &logMessage{ID: 1, CreatedAt: now(), Message: providerapi.Message{Role: providerapi.RoleUser, Content: "ok"}}}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{`"content":""`, `"content":"ok","blocks":[]`, `"content":"ok","data":"payload"`, `"content":"bad","content":"ok"`} {
		bad := []byte(strings.Replace(string(raw), `"content":"ok"`, replacement, 1))
		line, err := json.Marshal(logEnvelope{Version: formatVersion, CRC: checksum(bad), Event: bad})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := decodeEvent(line); err == nil || strings.Contains(err.Error(), "payload") {
			t.Errorf("invalid record %s gave %v", replacement, err)
		}
	}
}
