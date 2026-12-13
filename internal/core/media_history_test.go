package core

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestMediaHistoryRoot(t *testing.T) {
	id, log, listener := session.NewID(), session.NewMemoryTreeLog(), newTestListener()
	root, _ := treeInputFixture(t, id, 1)
	root.OutputModality = "image"
	root.Input = &inputRecord{Kind: inputUser, State: inputWithheld}
	// Cold history must work without a media copy.
	ref := providerapi.MediaRef{TreeID: id, WorkspaceKey: workspaceKey(root.WorkspaceID), MediaID: session.NewID(),
		MIME: "image/webp", SHA256: strings.Repeat("a", 64), Bytes: 512}
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	appendSelectionTestRow(t, log, id, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
	appendSelectionTestRow(t, log, id, 2, driverOutput, outputRecord{RunID: root.RunID,
		Event: driver.Event{Type: "tool_start", Tool: "task", Text: "PRIVATE"}})
	appendSelectionTestRow(t, log, id, 3, runFinished, finishRecord{RunID: root.RunID, State: completed, Media: &ref})
	c := startTestCore(t, t.TempDir(), listener, log, noACPBackend(t))
	peer := versionedPeer(t, listener, 7, localipc.RootHistory, localipc.TaskHistory, localipc.MediaRead)
	p := localipc.RootHistoryParams{Workspace: root.Workspace, TreeID: id, HeadSeq: 3, IncludeMedia: true}
	if rows := historyPage(t, peer, p).Records; len(rows) != 2 || rows[0].Media != nil || rows[1].Text != "" {
		t.Fatal("enhanced history crossed the fixed head or exposed task arguments")
	}
	p.HeadSeq = 4
	for _, input := range []bool{false, true} {
		for _, media := range []bool{false, true} {
			p.IncludeInput, p.IncludeMedia = input, media
			rows := historyPage(t, peer, p).Records
			if len(rows) != 3 || rows[0].Type != runStarted || (rows[0].Input != nil) != input ||
				(rows[1].Text == "") != (input || media) || rows[2].Type != runFinished ||
				(rows[2].Media != nil) != media || media && *rows[2].Media != ref {
				t.Fatalf("wrong root projection for input=%t media=%t", input, media)
			}
		}
	}
	p.IncludeInput, p.Workspace = false, ""
	if _, err := c.RootHistory(t.Context(), p); err != errInvalidWorkspace {
		t.Fatalf("media history returned workspace detail: %v", err)
	}
}

func TestMediaHistoryGate(t *testing.T) {
	id := session.NewID()
	root, _, _ := workflowTreeFixture(t, id)
	s := emptyTree(id)
	projectProfileRow(t, s, runStarted, root, true)
	// Two producers and a superseded attempt share the same digest.
	bind := func(node string, attempt int) providerapi.MediaRef {
		ref := providerapi.MediaRef{TreeID: id, WorkspaceKey: workspaceKey(root.WorkspaceID), MediaID: session.NewID(),
			MIME: "image/webp", SHA256: strings.Repeat("b", 64), Bytes: 512}
		s.workflow.Nodes[node] = workflow.NodeState{Valid: true, OutputAttemptNo: attempt, Outputs: []workflow.Output{
			{PortID: "doc", TypeID: "draft", Modality: "image", SHA256: ref.SHA256, Bytes: ref.Bytes},
		}}
		s.media[ref.MediaID] = ref
		s.bindWorkflowMedia(node, ref)
		return ref
	}
	seed := bind("star", 1)
	bind("write", 1)
	current := bind("write", 2)
	in := workflow.Input{NodeID: "write", AttemptNo: 2, OutputPort: "doc", InputPort: "revision",
		TypeID: "draft", Modality: "image", SHA256: current.SHA256, Bytes: current.Bytes}
	original := in
	original.NodeID, original.AttemptNo, original.InputPort = "star", 1, "original"
	gate := workflow.Gate{NodeID: "gate", Inputs: []workflow.Input{in, {InputPort: "notes", Modality: "text"}, original}}
	detail, err := s.workflowGateDetail(gate)
	if err != nil || !slices.Equal(detail.Media, []providerapi.MediaRef{seed, current}) || gate.Inputs[0] != in ||
		strings.Contains(detail.Summary, current.MediaID) {
		t.Fatal("gate lost port order, changed the ledger or exposed a media ID in the summary", err)
	}
	row := interactionRequestRecord{Gate: &gate, Effects: new(driver.Permission)}
	public, _, err := checkedTreePayload(treeProjection{TreeView: s.view}, interactionRequested, row, claudeRow(t, interactionRequested, row).Payload)
	if err != nil || bytes.Contains(public, []byte("media")) || bytes.Contains(public, []byte(current.SHA256)) {
		t.Fatal("gate input leaked into a public event", err)
	}
	gate.Inputs[0].AttemptNo = 1
	if _, err := s.workflowGateDetail(gate); err != errStorage {
		t.Fatal("superseded attempt accepted")
	}
	gate.Inputs[0] = in
	delete(s.media, current.MediaID)
	if _, err := s.workflowGateDetail(gate); err != errStorage {
		t.Fatal("missing reference replaced by another image with the same digest")
	}
}
