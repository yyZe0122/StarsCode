package core

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestChunkedImagesBatchAndStartupCleanup(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	// Let the store create the private spool with the platform's ACLs.
	prev := startTestCore(t, config, newTestListener(), nil, nil)
	if _, err := prev.MediaUploadBegin(localipc.MediaUploadBeginParams{Workspace: dir, MIME: "image/png", Bytes: 8, SHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if err := prev.Close(); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(config, "platform", "v2", "media-staging", "orphan")
	writeWorktreeFixture(t, orphan, "unfinished")
	l := newTestListener()
	c := startTestCore(t, config, l, nil, nil)
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan still present: %v", err)
	}
	peer := versionedPeer(t, l, 7, localipc.MediaAttachments, localipc.MediaImageChunked)
	_, _, id, err := resolveWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := workspaceKey(id)
	var items []localipc.MediaAttachment
	images := [][]byte{[]byte("\x89PNG\r\n\x1a\nfirst"), []byte("\x89PNG\r\n\x1a\nsecond")}
	for i, data := range images {
		p := localipc.MediaUploadBeginParams{Workspace: dir, MIME: "image/png", Bytes: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
		id := fmt.Sprintf("begin%d", i)
		begin := resultWire[localipc.MediaUploadBeginResult](t, callWire(t, peer, id, localipc.MediaUploadBegin, p), id)
		chunk := localipc.MediaUploadChunkParams{Workspace: dir, MIME: p.MIME, UploadID: begin.UploadID}
		for j, part := range [][]byte{data[:4], data[4:]} {
			id := fmt.Sprintf("chunk%d-%d", i, j)
			chunk.Data = part
			got := resultWire[localipc.MediaUploadChunkResult](t, callWire(t, peer, id, localipc.MediaUploadChunk, chunk), id)
			chunk.Offset += len(part)
			if got.NextOffset != chunk.Offset {
				t.Fatal("wrong next offset")
			}
		}
		id = fmt.Sprintf("commit%d", i)
		commit := localipc.MediaUploadCommitParams{Workspace: dir, MIME: p.MIME, UploadID: begin.UploadID}
		up := resultWire[localipc.MediaUploadCommitResult](t, callWire(t, peer, id, localipc.MediaUploadCommit, commit), id)
		if up.SHA256 != p.SHA256 || up.UploadID != begin.UploadID || up.MIME != p.MIME || up.Bytes != len(data) {
			t.Fatalf("wrong image receipt: %+v", up)
		}
		items = append(items, localipc.MediaAttachment{MediaID: up.MediaID})
	}
	for _, seal := range []bool{false, true} {
		var m rootMediaAdmission
		if err := m.inspect(c, key, "", items, nil, false, ""); err != nil {
			t.Fatal(err)
		}
		bad := rootMediaAdmission{staged: slices.Clone(m.staged)}
		bad.staged[1].SHA256 = m.staged[0].SHA256
		requireCode(t, bad.reserve(c, key, ""), errMediaNotFound)
		if err := m.reserve(c, key, ""); err != nil {
			t.Fatal(err)
		}
		competing := rootMediaAdmission{staged: m.staged}
		requireCode(t, competing.reserve(c, key, ""), errMediaNotFound)
		tree := session.NewID()
		var started startRecord
		if err := m.publish(tree, &started); err != nil {
			t.Fatal(err)
		}
		if len(started.Attachments) != len(items) || started.Media != nil {
			t.Fatalf("wrong batch: %+v", started.Attachments)
		}
		m.finish(seal)
		for i, ref := range started.Attachments {
			if ref.MediaID != items[i].MediaID || ref.TreeID != tree {
				t.Fatalf("wrong order or tree: %+v", ref)
			}
			data, readErr := c.media.Read(key, tree, ref)
			_, stageErr := c.media.Staged(key, "", ref.MediaID)
			if seal && (readErr != nil || !bytes.Equal(data, images[i]) || !errors.Is(stageErr, session.ErrMediaNotFound)) ||
				!seal && (readErr == nil || stageErr != nil) {
				t.Fatalf("seal=%t image=%d read=%v stage=%v", seal, i, readErr, stageErr)
			}
		}
	}
}

// Only metadata is available during preflight. Reaching reservation would
// require a real *session.MediaStore and return a storage error.
type budgetImages struct{ mediaStore }

func (budgetImages) Staged(key, tree, id string) (providerapi.MediaRef, error) {
	return providerapi.MediaRef{WorkspaceKey: key, TreeID: tree, MediaID: id, MIME: "image/png", SHA256: strings.Repeat("a", 64), Bytes: 8 << 20}, nil
}

func TestGeminiImageBudgetBeforeReservation(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(raw, []byte("rejected-input")) || bytes.Contains(raw, []byte("inlineData")) {
			t.Error("rejected turn entered replay")
		}
		fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer server.Close()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"g/vision","provider":{"g":{"protocol":"gemini-generate-content","options":{"baseURL":%q},"models":{"vision":{"imageInput":true}}}},"chat":{"compaction":{"enabled":false}}}`, server.URL))
	log := historyDiskLog(t, config)
	c := startTestCore(t, config, newTestListener(), log, openNative)
	first := drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, Input: "hello"}, completed)
	before := len(readTree(t, log, first.TreeID))
	p := localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "rejected-input"}
	if err := p.SetAttachments([]localipc.MediaAttachment{{MediaID: session.NewID()}, {MediaID: session.NewID()}}); err != nil {
		t.Fatal(err)
	}
	store := c.media
	c.media = budgetImages{store}
	got, err := c.StartTurn(p)
	c.media = store
	requireCode(t, err, "invalid_input")
	if f := providerapi.FailureOf(err); f == nil || f.Code != "invalid_request" || got != (localipc.StartTurnResult{}) || len(readTree(t, log, first.TreeID)) != before || calls.Load() != 1 {
		t.Fatalf("over-budget admission = %+v, %+v", got, f)
	}
	drawingTurn(t, c, localipc.StartTurnParams{Workspace: dir, SessionID: &first.TreeID, Input: "continue"}, completed)
	if calls.Load() != 2 {
		t.Fatal("unexpected Gemini dispatch count")
	}
}
