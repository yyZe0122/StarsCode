package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func memorySQLite(t *testing.T) *session.SQLiteStore {
	t.Helper()
	db, err := session.OpenSQLite(t.Context(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func diskSQLite(t *testing.T, dir string) (*session.SQLiteStore, error) {
	t.Helper()
	db, err := session.OpenSQLite(t.Context(), dir, false)
	if err == nil {
		t.Cleanup(func() { db.Close() })
	}
	return db, err
}

// Test journal builders can deliberately supply records that the live
// projector rejects. Preserve that payload for the cold-reader assertions.
func appendFixtureEvent(log treeLog, ctx context.Context, id string, head int64, kind string, raw json.RawMessage) (session.TreeEvent, error) {
	db := log.Database()
	if d, ok := ctx.Value(pendingDelta{}).(session.TreeDelta); ok && d.TreeID == id && d.ExpectedHead == head && d.Type == kind && bytes.Equal(d.Payload, raw) {
		return db.Append(ctx, d)
	}
	s := emptyTree(id)
	if head > 0 {
		err := db.WalkTreePrefix(ctx, id, head, func(row session.TreeEvent) error {
			rec, err := decodeVersionedTreeRecord(row, s.interactionVersion)
			if err != nil {
				return err
			}
			view, err := s.project(row.Seq, rec, publishedV2DriverRules)
			if err != nil {
				return err
			}
			s.applyCommitted(view, rec, publishedV2DriverRules, row.At)
			return nil
		})
		if err != nil {
			s = nil
		}
	}
	event := session.TreeEvent{Seq: head + 1, Type: kind, Payload: raw, At: time.Now().UTC().Format(time.RFC3339Nano)}
	if s != nil {
		if rec, err := decodeVersionedTreeRecord(event, s.interactionVersion); err == nil {
			if view, err := s.project(event.Seq, rec, publishedV2DriverRules); err == nil {
				d, err := s.treeDelta(ctx, db, view, kind, rec, raw)
				if err != nil {
					return session.TreeEvent{}, err
				}
				return db.Append(ctx, d)
			}
		}
	}
	d := session.TreeDelta{TreeID: id, ExpectedHead: head, Type: kind, Payload: raw}
	switch kind {
	case runStarted:
		// A deliberately broken nested record can stop Unmarshal before it
		// reaches the workspace or run IDs. Decode the projection fields
		// independently and leave the original event intact for replay.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return session.TreeEvent{}, err
		}
		var start startRecord
		for key, dst := range map[string]any{
			"run_id": &start.RunID, "instance_id": &start.InstanceID,
			"workspace": &start.Workspace, "workspace_id": &start.WorkspaceID,
			"selection": &start.Selection, "workflow_version": &start.WorkflowVersion,
			"input": &start.Input, "handoff": &start.Handoff, "acp_profile": &start.ACPProfile,
		} {
			if value, ok := fields[key]; ok {
				_ = json.Unmarshal(value, dst)
			}
		}
		if head == 0 {
			d.Create = &session.TreeWorkspace{WorkspaceID: start.WorkspaceID, Workspace: start.Workspace}
		}
		if !idPattern.MatchString(start.RunID) {
			start.RunID = session.NewID()
		}
		if !idPattern.MatchString(start.InstanceID) {
			start.InstanceID = session.NewID()
		}
		d.Run = &session.RunDelta{RunID: start.RunID, InstanceID: start.InstanceID, State: running, Source: inputUser, StartSeq: head + 1}
		base := emptyTree(id)
		if head > 0 {
			if row, err := db.GetTree(ctx, id); err == nil {
				_ = json.Unmarshal(row.Summary, &base.index)
			}
		}
		d.Summary, _ = json.Marshal(base.nextIndex(treeProjection{TreeView: localipc.TreeView{Seq: head + 1, TreeID: id}}, start))
	case runFinished:
		runs, err := db.ListRuns(ctx, id, 0, 1)
		if err != nil || len(runs) != 1 {
			return session.TreeEvent{}, session.ErrInvalidTreeInput
		}
		d.Run = &session.RunDelta{RunID: runs[0].RunID, StartSeq: runs[0].StartSeq, State: failed}
	case rootRenamed:
		var r renameRecord
		_ = json.Unmarshal(raw, &r)
		d.Title = &r.Title
	}
	return db.Append(ctx, d)
}

func (c *Core) indexSessions(ctx context.Context, workspace string) ([]indexedSession, bool, error) {
	return c.sessionPage(ctx, localipc.ListSessionsParams{Workspace: workspace}, 1000)
}

// Checkpoint unit tests address individual run slots, without a Driver or a
// live tree. Seed the owning rows with their exact synthetic start sequences.
func checkpointRun(t *testing.T, c *Core, dir string, k session.CheckpointKey) {
	t.Helper()
	if k.NodeID != "" || c.server != nil {
		return
	}
	if c.log == nil {
		c.log = historyDiskLog(t, c.configDir)
	}
	_, _, identity, err := resolveWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(c.configDir, "platform", "v2", "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("INSERT OR IGNORE INTO trees(tree_id,workspace_key,workspace_id,workspace,head_seq,updated_at,title)VALUES(?,?,?,?,1,'','')", k.TreeID, workspaceKey(identity), identity, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT OR IGNORE INTO runs(tree_id,run_id,instance_id,start_seq,started_at,end_seq,ended_at,source,state) VALUES(?,?,?,?,?,?,'','user','completed')", k.TreeID, k.RunID, session.NewID(), k.StartSeq, "", k.StartSeq+1)
	if err != nil {
		t.Fatal(err)
	}
}

func fixtureFiles(t *testing.T, db *session.SQLiteStore, id string) []byte {
	t.Helper()
	raw, err := json.Marshal(readTree(t, db, id))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func requireNoObjectTree(t *testing.T, config string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(config, "platform", "v2", "trees")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected object directory: %v", err)
	}
}

func damageEvent(t *testing.T, config, id string, seq int64, missing bool) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(config, "platform", "v2", "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q := "UPDATE events SET payload=x'ff' WHERE tree_id=? AND seq=?"
	if missing {
		q = "DELETE FROM events WHERE tree_id=? AND seq=?"
	}
	if _, err := db.Exec(q, id, seq); err != nil {
		t.Fatal(err)
	}
}

func rejectNonRoot(t *testing.T, db *session.SQLiteStore, id, kind string) {
	t.Helper()
	if _, err := db.Append(t.Context(), session.TreeDelta{TreeID: id, Type: kind, Payload: []byte("{}")}); !errors.Is(err, session.ErrInvalidTreeInput) {
		t.Fatalf("non-root %s: %v", kind, err)
	}
}
