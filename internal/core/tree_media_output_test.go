package core

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestTreeMediaOutputRoot(t *testing.T) {
	id, log, listener := session.NewID(), memorySQLite(t), newTestListener()
	root, _ := treeInputFixture(t, id, 1)
	root.OutputModality = "image"
	ref := providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
		MIME: "image/webp", Bytes: 512, SHA256: strings.Repeat("a", 64)}
	s := emptyTree(id)
	confirmed := false
	hook := logHook{SQLiteStore: log, append: func(ctx context.Context, key string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
		row, err := appendFixtureEvent(log, ctx, key, seq, typ, raw)
		if typ == runFinished && err == nil {
			return row, session.ErrTreeCommitUnknown
		}
		return row, err
	}, confirm: func(ctx context.Context, key string, row session.TreeEvent) (session.TreeEvent, error) {
		if _, ok := s.generatedImage(ref.MediaID); ok || len(s.media) != 0 || confirmed {
			t.Fatal("image published before confirmation or confirmed twice")
		}
		confirmed = true
		return log.ConfirmEvent(ctx, key, row)
	}}
	c := startTestCore(t, t.TempDir(), listener, hook, noACPBackend(t))
	tree := c.tree(id)
	defer c.releaseTree(tree)
	tree.state = s
	commit := func(typ string, row any) {
		t.Helper()
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if err := c.commit(t.Context(), tree, typ, row); err != nil {
			t.Fatal(err)
		}
	}
	bad := root
	bad.OutputModality = "video"
	projectProfileRow(t, s, runStarted, bad, false)
	raw := claudeRow(t, runStarted, root)
	raw.Payload = bytes.Replace(raw.Payload, []byte(`"output_modality":"image"`), []byte(`"output_modality":""`), 1)
	if _, err := decodeTreeRecord(raw); err == nil {
		t.Fatal("explicit empty output modality accepted")
	}
	commit(runStarted, root)
	commit(taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
	end := finishRecord{RunID: root.RunID, State: completed}
	projectProfileRow(t, s, runFinished, end, false)
	end.Media = new(ref)
	end.Media.MIME = "image/png"
	projectProfileRow(t, s, runFinished, end, false)
	end.Media = new(ref)
	end.Media.TreeID = session.NewID()
	projectProfileRow(t, s, runFinished, end, false)
	end.Media = new(ref)
	end.State = failed
	projectProfileRow(t, s, runFinished, end, false)
	end.State = completed
	commit(runFinished, end)
	end.Media.Bytes++
	cold := startTestCore(t, t.TempDir(), newTestListener(), log, noACPBackend(t))
	requireStatus(t, cold, localipc.RunParams{TreeID: id, RunID: root.RunID}, completed)
	for _, state := range []*treeState{s, cold.trees[id].state} {
		if got, ok := state.generatedImage(ref.MediaID); !confirmed || !ok || got != ref || len(state.rootMedia(state.selection)) != 0 {
			t.Fatal("lost image binding or implicitly authorized assistant image")
		}
	}
	peer := versionedPeer(t, listener, localipc.GroupCore)
	subscribeWire(t, peer, "public", id, 0)
	for range 3 {
		p := readWire(t, peer).(localipc.Event).Event.Payload
		if bytes.Contains(p, []byte("media")) || bytes.Contains(p, []byte("output_modality")) {
			t.Fatal("private image fields in ordinary subscription")
		}
	}
}

func TestTreeMediaVideoUser(t *testing.T) {
	id := session.NewID()
	s := emptyTree(id)
	root, _ := treeInputFixture(t, id, 1)
	root.Media = &providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
		MIME: "video/webm", Bytes: 1024, SHA256: strings.Repeat("c", 64)}
	projectProfileRow(t, s, runStarted, root, false)
	root.Media.DurationMS = 1000
	projectProfileRow(t, s, runStarted, root, true)
	if got := s.rootMedia(s.selection); len(got) != 1 || got[0] != *root.Media {
		t.Fatal("missing user video on Native replay")
	}
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}, true)
	projectProfileRow(t, s, runFinished, finishRecord{RunID: root.RunID, State: completed, Media: root.Media}, false)
	projectProfileRow(t, s, runFinished, finishRecord{RunID: root.RunID, State: completed}, true)
}

func TestTreeMediaOutputWorkflow(t *testing.T) {
	for _, modality := range []string{"image", "video"} {
		id := session.NewID()
		s := emptyTree(id)
		root, child, rules := workflowTreeFixture(t, id)
		for _, n := range root.WorkflowGraph.Nodes {
			for _, ports := range [][]workflow.Port{n.Inputs, n.Outputs} {
				if len(ports) != 0 {
					ports[0].Modality = modality
				}
			}
		}
		seed := providerapi.MediaRef{WorkspaceKey: workspaceKey(root.WorkspaceID), TreeID: id, MediaID: session.NewID(),
			MIME: "image/webp", Bytes: 512, SHA256: strings.Repeat("b", 64)}
		root.Media, root.SeedPortID = &seed, "doc"
		if modality == "video" {
			projectProfileRow(t, s, runStarted, root, false)
			seed.MIME, seed.DurationMS, seed.Bytes = "video/mp4", 60000, providerapi.MaxVideoBytes
		}
		projectProfileRow(t, s, runStarted, root, true)
		slot := taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running}
		projectProfileRow(t, s, taskState, slot, true)
		outputs := []workflow.Output{{PortID: "doc", TypeID: "draft", Modality: modality, SHA256: seed.SHA256, Bytes: seed.Bytes}}
		projectProfileRow(t, s, workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: outputs}, true)
		if _, ok := s.generatedImage(seed.MediaID); ok {
			t.Fatal("seed became exportable")
		}
		var old workflow.Input
		previous := seed
		for attempt := 1; attempt <= 2; attempt++ {
			a, err := s.workflow.NextAttempt("write")
			if err != nil {
				t.Fatal(err)
			}
			seq := s.view.Seq + 1
			child.WorkflowAttempt = recordWorkflowAttempt(ParentRef{TreeID: id, RunID: root.RunID, TaskID: child.TaskID, Seq: seq}, a)
			child.Media = &seed
			projectProfileRow(t, s, taskAdmitted, child, true)
			projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: waiting, Children: []int64{seq}}, true)
			projectProfileRow(t, s, driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Selection: child.Selection, Rules: rules,
				Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}}, true)
			end := outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Outputs: outputs,
				Event: driver.Event{Type: "task_end", TaskID: child.TaskID, State: driver.TaskCompleted, Text: completed}}
			projectProfileRow(t, s, driverOutput, end, false)
			fresh := seed
			fresh.MediaID = session.NewID()
			end.Media = &fresh
			if seed.IsVideo() {
				projectProfileRow(t, s, driverOutput, end, false)
				end.Media = &seed
			} else {
				end.Media = &previous
				projectProfileRow(t, s, driverOutput, end, false)
				end.Media = &fresh
			}
			projectProfileRow(t, s, driverOutput, end, true)
			public, _, err := checkedTreePayload(treeProjection{TreeView: s.view}, driverOutput, end, claudeRow(t, driverOutput, end).Payload)
			if err != nil || bytes.Contains(public, []byte("media")) || bytes.Contains(public, []byte(seed.SHA256)) {
				t.Fatal("private workflow output in ordinary subscription", err)
			}
			projectProfileRow(t, s, taskState, slot, true)
			gate, err := s.workflow.NextGate("gate")
			if err != nil {
				t.Fatal(err)
			}
			in := gate.Inputs[0]
			if got, ok := s.workflowInputMedia(in); !ok || got != *end.Media || in.AttemptNo != attempt {
				t.Fatal("incorrect media version at gate")
			}
			if seed.IsVideo() {
				break
			}
			if attempt == 2 {
				if got, ok := s.generatedImage(previous.MediaID); !ok || got != previous || s.checkWorkflowInputMedia(gate.Inputs, &previous) == nil {
					t.Fatal("old image lost from history or authorized by identical digest")
				}
				if _, ok := s.workflowInputMedia(old); ok {
					t.Fatal("invalidated version still authorized")
				}
				break
			}
			old, previous, child.Op = in, fresh, "resume"
			req := interactionRecord{RunID: root.RunID, TaskID: id, Kind: localipc.ApprovalKind, ID: strconv.FormatInt(s.view.Seq+1, 10),
				Lineage: []localipc.LineageEntry{{TaskID: id, AdmissionSeq: 1}}}
			projectProfileRow(t, s, interactionRequested, interactionRequestRecord{interactionRecord: req, Effects: new(driver.Permission), Gate: &gate}, true)
			projectProfileRow(t, s, interactionAnswered, interactionAnswerRecord{interactionRecord: req, Decision: new(driver.Deny)}, true)
			rework := workflowReworkRecord{Root: root.WorkflowAttempt.Call, EdgeID: "redo", ReviewSeq: s.view.Seq}
			projectProfileRow(t, s, taskState, slot, true)
			projectProfileRow(t, s, workflowReworked, rework, true)
			if _, ok := s.workflowInputMedia(old); ok {
				t.Fatal("rework left prior output active")
			}
		}
	}
}
