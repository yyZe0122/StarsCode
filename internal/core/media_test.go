package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestMediaCoreOwnership(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	id, sibling := session.NewID(), session.NewID()
	log, listener := historyDiskLog(t, config), newTestListener()
	for _, tree := range []string{id, sibling} {
		appendRootViewRun(t, log, tree, 0, rootViewRecordedStart(t, dir, tree), "ready")
	}
	c := startTestCore(t, config, listener, log, nil)
	peer := versionedPeer(t, listener, localipc.GroupMedia)
	p := localipc.MediaUploadParams{Workspace: other, TreeID: id, MIME: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}
	sessionWireError(t, peer, "foreign", localipc.MediaUpload, p, "media_not_found")
	p.Workspace = dir
	free, err := c.MediaUpload(localipc.MediaUploadParams{Workspace: dir, MIME: p.MIME, Data: p.Data})
	if err != nil {
		t.Fatal(err)
	}
	unscoped := localipc.MediaStatParams{Workspace: dir, MediaID: free.MediaID}
	if got, err := c.MediaStat(t.Context(), unscoped); err != nil || got.State != "staged" || got.TreeID != "" {
		t.Fatalf("unrestricted upload = %+v, %v", got, err)
	}
	unscoped.TreeID = session.NewID()
	sessionWireError(t, peer, "missing", localipc.MediaStat, unscoped, "media_not_found")
	up := resultWire[localipc.MediaUploadResult](t, callWire(t, peer, "upload", localipc.MediaUpload, p), "upload")
	q := localipc.MediaStatParams{Workspace: dir, TreeID: id, MediaID: up.MediaID}
	stat := resultWire[localipc.MediaStatResult](t, callWire(t, peer, "stat", localipc.MediaStat, q), "stat")
	if stat.State != "staged" || stat.TreeID != id || stat.SHA256 != up.SHA256 {
		t.Fatal("upload was not restricted to its tree")
	}
	checkScope := func() {
		t.Helper()
		for _, bad := range []localipc.MediaStatParams{
			{Workspace: dir, MediaID: up.MediaID}, {Workspace: other, TreeID: id, MediaID: up.MediaID},
			{Workspace: dir, TreeID: sibling, MediaID: up.MediaID}, {Workspace: dir, TreeID: id, MediaID: session.NewID()},
		} {
			_, err := c.MediaStat(t.Context(), bad)
			requireCode(t, err, errMediaNotFound)
		}
	}
	checkScope()
	claim, err := c.media.Reserve(stat.WorkspaceKey, id, up.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := claim.Publish(id)
	if err != nil {
		t.Fatal(err)
	}
	claim.Seal()
	// The immutable file is present but still has no committed owner.
	sessionWireError(t, peer, "orphan", localipc.MediaStat, q, "media_not_found")
	root := rootViewRecordedStart(t, dir, id)
	root.InputVersion, root.Input, root.Media = inputVersion, &inputRecord{Kind: inputUser, State: inputUnrecorded}, &ref
	tree := c.tree(id)
	tree.mu.Lock()
	err = c.commit(t.Context(), tree, runStarted, root)
	tree.mu.Unlock()
	c.releaseTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	checkScope()
	stat.State = "bound"
	if got, err := c.MediaStat(t.Context(), q); err != nil || got != stat {
		t.Fatalf("committed media = %+v, %v", got, err)
	}
	old := versionedPeer(t, listener, localipc.GroupCore)
	subscribeWire(t, old, "old", id, 3)
	if e := readWire(t, old).(localipc.Event).Event; e.Seq != 4 || bytes.Contains(e.Payload, []byte("media")) || bytes.Contains(e.Payload, []byte(up.MediaID)) {
		t.Fatal("private media in replay")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(config, "platform", "v2", "media", stat.WorkspaceKey, id, up.MediaID)); err != nil {
		t.Fatal(err)
	}
	cold := startTestCore(t, config, newTestListener(), nil, nil)
	if got, err := cold.MediaStat(t.Context(), q); err != nil || got != stat || cold.snapshot != nil || len(cold.workspaces) != 0 {
		t.Fatalf("cold metadata without file = %+v, %v", got, err)
	}
}

func TestMediaCoreEphemeralDelete(t *testing.T) {
	config, dir, id := t.TempDir(), t.TempDir(), session.NewID()
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupMedia}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	log := c.log.(*session.SQLiteStore)
	root := acpJournalStart(t, config, dir, id, "acp")
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	appendSelectionTestRow(t, log, id, 1, runFinished, finishRecord{RunID: root.RunID, State: failed, ReclaimScope: proctree.Tree})
	p := localipc.MediaUploadParams{Workspace: dir, TreeID: id, MIME: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}}
	up := resultWire[localipc.MediaUploadResult](t, callWire(t, peer, "upload", localipc.MediaUpload, p), "upload")
	deletion := archiveForDelete(t, c, localipc.DeleteRootParams{Workspace: dir, TreeID: id, BaseHeadSeq: 2})
	if err := c.DeleteRoot(t.Context(), deletion); err != nil {
		t.Fatal(err)
	}
	if _, err := c.media.Staged(workspaceKey(root.WorkspaceID), id, up.MediaID); err != session.ErrMediaNotFound {
		t.Fatal("deleted tree retained staged bytes")
	}
	sessionWireError(t, peer, "removed", localipc.MediaUpload, p, "media_not_found")
	if len(indexFiles(t, config)) != 1 {
		t.Fatal("ephemeral media wrote files")
	}
}

func TestTreeMediaRootBinding(t *testing.T) {
	id := session.NewID()
	s := emptyTree(id)
	root, child := treeInputFixture(t, id, 1)
	ref := providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
		MIME: "image/png", Bytes: 8, SHA256: strings.Repeat("a", 64)}
	root.Media = new(ref)
	root.Media.TreeID = session.NewID()
	projectProfileRow(t, s, runStarted, root, false)
	root.Media = new(ref)
	root.Media.WorkspaceKey = strings.Repeat("b", 64)
	projectProfileRow(t, s, runStarted, root, false)
	root.Media, root.SeedPortID = new(ref), "doc"
	projectProfileRow(t, s, runStarted, root, false)
	root.SeedPortID = ""
	projectProfileRow(t, s, runStarted, root, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}, true)
	child.Media = &ref
	projectProfileRow(t, s, taskAdmitted, child, false)
	projectProfileRow(t, s, runFinished, finishRecord{RunID: root.RunID, State: completed}, true)
	root.RunID, root.Input = session.NewID(), &inputRecord{Kind: inputUser, State: inputUnrecorded}
	root.Media.Bytes++
	projectProfileRow(t, s, runStarted, root, false)
	next := s.selection
	next.Provider, next.Model = "changed", "changed/model"
	if got := s.rootMedia(next); len(got) != 1 || got[0] != ref {
		t.Fatal("model change lost the Native session media")
	}
	next.BackendRef = session.NewID()
	if len(s.rootMedia(next)) != 0 {
		t.Fatal("media escaped to a different Native binding")
	}
}

func TestTreeMediaWorkflowVersion(t *testing.T) {
	id := session.NewID()
	s := emptyTree(id)
	root, child, _ := workflowTreeFixture(t, id)
	star, _ := root.WorkflowGraph.Node("star")
	planet, _ := root.WorkflowGraph.Node("write")
	star.Outputs[0].Modality, planet.Inputs[0].Modality = "image", "image"
	ref := providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
		MIME: "image/png", Bytes: 200 << 10, SHA256: strings.Repeat("b", 64)}
	root.Media, root.SeedPortID = &ref, "other"
	projectProfileRow(t, s, runStarted, root, false)
	root.SeedPortID = "doc"
	projectProfileRow(t, s, runStarted, root, true)
	if s.media[ref.MediaID] != ref || len(s.rootMedia(s.selection)) != 0 {
		t.Fatal("seed must be bound without becoming a supervisor input")
	}
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}, true)
	seed := workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: []workflow.Output{{
		PortID: "doc", TypeID: "draft", Modality: "image", SHA256: ref.SHA256, Bytes: ref.Bytes - 1,
	}}}
	projectProfileRow(t, s, workflowSeeded, seed, false)
	seed.Outputs[0].Bytes++
	projectProfileRow(t, s, workflowSeeded, seed, true)
	a, err := s.workflow.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	child.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: 4}, a)
	projectProfileRow(t, s, taskAdmitted, child, false)
	child.Media = new(ref)
	child.Media.MediaID = session.NewID()
	projectProfileRow(t, s, taskAdmitted, child, false)
	child.Media = &ref
	a.Inputs[0].AttemptNo++
	projectProfileRow(t, s, taskAdmitted, child, false)
	a.Inputs[0].AttemptNo--
	projectProfileRow(t, s, taskAdmitted, child, true)
	for typ, record := range map[string]any{runStarted: root, taskAdmitted: child} {
		public, _, err := checkedTreePayload(treeProjection{TreeView: s.view}, typ, record, claudeRow(t, typ, record).Payload)
		if err != nil || bytes.Contains(public, []byte("seed_port_id")) || bytes.Contains(public, []byte("media")) || bytes.Contains(public, []byte(ref.SHA256)) {
			t.Fatalf("%s exposed private media or failed projection: %v", typ, err)
		}
	}
}
