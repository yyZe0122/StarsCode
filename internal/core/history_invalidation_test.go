package core

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestHistoryInvalidationQueuedReplies(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		moved      bool
	}{
		{"before move", "storage_error", false},
		{"success", "", true},
		{"after move", "delete_incomplete", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				log := historyDiskLog(t, config)
				_, p, run := archivedDeleteFixture(t, config, dir, log)
				id, other := p.TreeID, session.NewID()
				appendRootViewRun(t, log, other, 0, rootViewRecordedStart(t, dir, other), "other reply")
				var storage treeLog = log
				switch tc.code {
				case "storage_error":
					path := filepath.Join(config, "platform", "v2", "trees", id, "unexpected")
					if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
						t.Fatal(err)
					}
				case "delete_incomplete":
					resume := make(chan struct{})
					close(resume)
					storage = interruptedDeleteLog{log, make(chan struct{}), resume}
				}
				l := newTestListener()
				c := startTestCore(t, config, l, storage, nil)
				manager := versionedPeer(t, l, localipc.GroupCore)
				server, peer := net.Pipe()
				l.incoming <- server
				reader, err := localipc.NewClient(peer, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor,
					Capabilities: []string{localipc.GroupCore}})
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				// Leave the first write blocked on the synchronous pipe. Let each
				// read finish and queue in order, starting with a cold tree.
				queue := func(key, method string, params any) {
					t.Helper()
					if err := reader.Send(key, method, params); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
				}
				queue("first", "ping", localipc.Empty{})
				queue("input", localipc.HistoryInputRead, localipc.HistoryInputReadParams{
					Workspace: dir, TreeID: id, TaskID: id, RunID: run, AdmissionSeq: 1, HeadSeq: 2})
				queue("task", localipc.TaskHistory, localipc.TaskHistoryParams{Workspace: dir, TreeID: id, TaskID: id, HeadSeq: 2})
				root := localipc.RootHistoryParams{Workspace: dir, TreeID: id, HeadSeq: 2, IncludeInput: true}
				queue("root", localipc.RootHistory, root)
				root.IncludeInput = false
				queue("plain", localipc.RootHistory, root)
				root.HeadSeq = p.BaseHeadSeq + 1
				queue("invalid", localipc.RootHistory, root)
				queue("other", localipc.RootHistory, localipc.RootHistoryParams{Workspace: dir, TreeID: other, HeadSeq: 3})
				queue("screen", localipc.RootView, localipc.RootViewParams{Workspace: dir, TreeID: id})
				queue("status", "status", localipc.RunParams{TreeID: id, RunID: run})
				// The queued replies must outlive eviction, never real deletion.
				fillIdleCache(t, c, log, dir)
				requireCold(t, c, id, p.BaseHeadSeq)
				if tc.code == "delete_incomplete" {
					queue("sub", "subscribe", localipc.SubscribeParams{TreeID: id, AfterSeq: 2})
				}
				queue("last", "ping", localipc.Empty{})

				if tc.code == "" {
					resultWire[localipc.Empty](t, callWire(t, manager, "delete", localipc.DeleteRoot, p), "delete")
				} else {
					sessionWireError(t, manager, "delete", localipc.DeleteRoot, p, tc.code)
				}
				// Inspect wire errors before Client.Read can redact their detail.
				if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				read := func() localipc.Frame {
					t.Helper()
					frame, err := localipc.ReadFrame(peer)
					if err != nil {
						t.Fatal(err)
					}
					return frame
				}
				resultWire[localipc.Empty](t, read(), "first")
				if tc.moved {
					for _, key := range []string{"input", "task", "root", "plain"} {
						if got := read(); got != (localipc.Error{RequestID: key, Code: "not_found"}) {
							t.Errorf("%s: got %T, want not_found with original ID and no detail", key, got)
						}
					}
				} else {
					chunk := resultWire[localipc.HistoryInputReadResult](t, read(), "input")
					task := resultWire[localipc.TaskHistoryResult](t, read(), "task").TaskHistory
					full := resultWire[localipc.RootHistoryResult](t, read(), "root").RootHistory
					plain := resultWire[localipc.RootHistoryResult](t, read(), "plain").RootHistory
					if chunk.Text != "private input" || task.Records[0].Input.Text != chunk.Text ||
						full.Records[0].Input.Text != chunk.Text || plain.Records[0].Input != nil {
						t.Fatal("failed move changed a queued history reply")
					}
				}
				if got := read(); !matchesCommandError(got, "invalid", "invalid_cursor") {
					t.Fatalf("changed history error: %#v", got)
				}
				if page := resultWire[localipc.RootHistoryResult](t, read(), "other").RootHistory; page.Records[1].Text != "other reply" {
					t.Fatal("lost the other tree's history")
				}
				if tc.moved {
					for _, key := range []string{"screen", "status"} {
						if got := read(); got != (localipc.Error{RequestID: key, Code: "not_found"}) {
							t.Fatal("sent a deleted generation", got)
						}
					}
				} else if resultWire[localipc.RootViewResult](t, read(), "screen").RootView.HeadSeq != p.BaseHeadSeq ||
					resultWire[localipc.StatusResult](t, read(), "status").HeadSeq != p.BaseHeadSeq {
					t.Fatal("failed deletion lost the confirmed head")
				}
				if tc.code == "delete_incomplete" {
					if got := read(); got != (localipc.Error{RequestID: "sub", Code: "tree_not_found"}) {
						t.Fatalf("changed subscription error: %#v", got)
					}
				}
				resultWire[localipc.Empty](t, read(), "last")
			})
		})
	}
}

func TestHistoryInvalidationColdReadAcrossReseed(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	log := historyDiskLog(t, config)
	_, p, run := archivedDeleteFixture(t, config, dir, log)
	l := newTestListener()
	hook := pausedDeleteHistory{log, make(chan struct{}, 1), make(chan struct{})}
	startTestCore(t, config, l, hook, nil)
	resume := sync.OnceFunc(func() { close(hook.resume) })
	defer resume()
	reader := versionedPeer(t, l, localipc.GroupCore)
	manager := versionedPeer(t, l, localipc.GroupCore)
	if err := reader.HistoryInputRead("old", localipc.HistoryInputReadParams{
		Workspace: dir, TreeID: p.TreeID, TaskID: p.TreeID, RunID: run, AdmissionSeq: 1, HeadSeq: 2,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hook.reading:
	case <-time.After(5 * time.Second):
		t.Fatal("cold read did not reach the input barrier")
	}
	resultWire[localipc.Empty](t, callWire(t, manager, "delete", localipc.DeleteRoot, p), "delete")
	// The reader still pins the Core lock. The same ID and lock can now
	// describe a different committed tree before checkHistoryRead runs.
	appendRootViewRun(t, log, p.TreeID, 0, rootViewRecordedStart(t, dir, p.TreeID), "new reply")
	page := historyPage(t, manager, localipc.RootHistoryParams{Workspace: dir, TreeID: p.TreeID, HeadSeq: 3})
	if page.Records[1].Text != "new reply" {
		t.Fatal("fresh history did not see the replacement")
	}
	resume()
	if got := readWire(t, reader); got != (localipc.Error{RequestID: "old", Code: "not_found"}) {
		t.Fatalf("reply from a replaced tree: %#v", got)
	}
}
