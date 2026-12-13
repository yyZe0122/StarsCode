package core

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestMediaReadExportCommitted(t *testing.T) {
	id := session.NewID()
	root, _ := treeInputFixture(t, id, 1)
	root.OutputModality = "image"
	root.Selection.Mode, root.Selection.RequestedMode, root.Selection.Permission = driver.Plan, driver.Plan, 0
	root.Input = &inputRecord{Kind: inputUser, State: inputUnrecorded}
	dir := root.Workspace
	config := filepath.Join(dir, "private-host")
	for _, name := range []string{"private-host", "out", ".git", ".starscode"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	linkDirectory(t, filepath.Join(dir, "out"), filepath.Join(dir, "inside"))
	linkDirectory(t, t.TempDir(), filepath.Join(dir, "outside"))
	log, listener := historyDiskLog(t, config), newTestListener()
	c := startTestCore(t, config, listener, log, nil)
	peer := versionedPeer(t, listener, 7, localipc.MediaRead, localipc.MediaExport, localipc.MediaOutput)
	data := bytes.Repeat([]byte{0x7f}, localipc.MaxMediaReadBytes+7)
	copy(data, "RIFF....WEBP")
	claim, err := c.media.ReserveGeneratedImage(workspaceKey(root.WorkspaceID), id, data)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := claim.Publish(id)
	if err != nil {
		t.Fatal(err)
	}
	read := localipc.MediaReadParams{Workspace: dir, TreeID: id, MediaID: ref.MediaID, Length: localipc.MaxMediaReadBytes}
	save := localipc.MediaExportParams{Workspace: dir, TreeID: id, MediaID: ref.MediaID, RelativePath: "out/image.webp"}
	// A committed input with the same digest is still not generated output.
	input, err := c.media.StageImage(ref.WorkspaceKey, id, ref.MIME, data)
	if err != nil {
		t.Fatal(err)
	}
	upload, err := c.media.Reserve(ref.WorkspaceKey, id, input.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := upload.Publish(id); err != nil {
		t.Fatal(err)
	}
	root.Media = &input
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	upload.Seal()
	appendSelectionTestRow(t, log, id, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
	preview, denied := read, save
	preview.MediaID, denied.MediaID = input.MediaID, input.MediaID
	first := resultWire[localipc.MediaReadResult](t, callWire(t, peer, "cold", localipc.MediaRead, preview), "cold")
	if !bytes.Equal(first.Data, data[:preview.Length]) {
		t.Fatal("cold read lost committed input")
	}
	sessionWireError(t, peer, "input", localipc.MediaExport, denied, "media_not_found")
	sessionWireError(t, peer, "hidden", localipc.MediaRead, read, "media_not_found")
	sessionWireError(t, peer, "orphan", localipc.MediaExport, save, "media_not_found")
	appendSelectionTestRow(t, log, id, 2, runFinished, finishRecord{RunID: root.RunID, State: completed, Media: &ref})
	claim.Seal()
	var got []byte
	for _, offset := range []int{0, read.Length, len(data)} {
		read.Offset = offset
		part := resultWire[localipc.MediaReadResult](t, callWire(t, peer, "part", localipc.MediaRead, read), "part")
		end := min(offset+read.Length, len(data))
		if part.Offset != offset || part.NextOffset != end || part.EOF != (end == len(data)) || part.Data == nil ||
			part.SHA256 != ref.SHA256 || part.MIME != ref.MIME || part.Bytes != len(data) {
			t.Fatalf("wrong preview at %d", offset)
		}
		got = append(got, part.Data...)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("preview differs from committed image")
	}
	read.Offset++
	sessionWireError(t, peer, "past", localipc.MediaRead, read, "invalid_offset")
	read.Offset = 0
	other := session.NewID()
	appendRootViewRun(t, log, other, 0, rootViewRecordedStart(t, dir, other), "other")
	read.TreeID, save.TreeID = other, other
	sessionWireError(t, peer, "other", localipc.MediaRead, read, "media_not_found")
	sessionWireError(t, peer, "wrong", localipc.MediaExport, save, "media_not_found")
	read.TreeID, save.TreeID = id, id
	bad := []string{filepath.Join(dir, "abs"), "../escape", "out/../escape", "missing/image", ".GIT/image",
		".starscode/image", "private-host/image", "inside/image", "outside/image"}
	if runtime.GOOS == "windows" {
		bad = append(bad, "out/CON.webp", "out/Lpt1 .part.webp", "out/img:stream", "out./image")
	}
	for _, path := range bad {
		p := save
		p.RelativePath = path
		request := session.NewID()
		if reply := callWire(t, peer, request, localipc.MediaExport, p); reply != (localipc.Error{RequestID: request, Code: "invalid_path"}) {
			t.Fatalf("export to %q = %#v", path, reply)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatal("export created a missing directory")
	}
	if err := os.Chmod(filepath.Join(dir, "out"), 0555); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, peer, "readonly", localipc.MediaExport, save, "permission_denied")
	if err := os.Chmod(filepath.Join(dir, "out"), 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		v := resultWire[localipc.MediaExportResult](t, callWire(t, peer, "save", localipc.MediaExport, save), "save")
		if v.MediaID != ref.MediaID || v.SHA256 != ref.SHA256 || v.Bytes != len(data) {
			t.Fatal("incorrect export receipt")
		}
	}
	sessionWireError(t, peer, "again", localipc.MediaExport, save, "export_conflict")
	if b, err := os.ReadFile(filepath.Join(dir, save.RelativePath)); err != nil || !bytes.Equal(b, data) {
		t.Fatal("export differs from committed image")
	}
	path := filepath.Join(config, "platform", "v2", "media", ref.WorkspaceKey, id, ref.MediaID)
	data[len(data)-1]++
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sessionWireError(t, peer, "damaged", localipc.MediaRead, read, "storage_error")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	read.Offset, save.RelativePath = len(data), "out/missing.webp"
	sessionWireError(t, peer, "eof", localipc.MediaRead, read, "storage_error")
	sessionWireError(t, peer, "missing", localipc.MediaExport, save, "storage_error")
	if items, err := os.ReadDir(filepath.Join(dir, "out")); err != nil || len(items) != 1 {
		t.Fatal("failed export left files")
	}
}

func TestMediaExportEphemeral(t *testing.T) {
	dir, config := t.TempDir(), t.TempDir()
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: 1, Minor: 7,
		Capabilities: []string{localipc.MediaRead, localipc.MediaOutput, localipc.MediaExport}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	caps := peer.Negotiated().Capabilities
	if !slices.Contains(caps, localipc.MediaRead) || !slices.Contains(caps, localipc.MediaOutput) || slices.Contains(caps, localipc.MediaExport) {
		t.Fatalf("ephemeral capabilities = %v", caps)
	}
	_, err = c.MediaExport(localipc.MediaExportParams{Workspace: dir, TreeID: session.NewID(), MediaID: session.NewID(), RelativePath: "image.webp"})
	requireCode(t, err, "unsupported_command")
	if len(indexFiles(t, config)) != 1 || len(indexFiles(t, dir)) != 1 {
		t.Fatal("ephemeral export touched disk")
	}
}
