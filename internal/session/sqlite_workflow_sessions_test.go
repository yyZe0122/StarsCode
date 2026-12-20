package session

import "testing"

func TestWorkflowRunWindowsFixedHeads(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	first, other := testStart(NewID()), testStart(NewID())
	id := first.TreeID
	appendSQLite(t, s, first)
	appendSQLite(t, s, other)
	appendSQLite(t, s, testDelta(id, 1, "driver.event"))
	appendSQLite(t, s, testDelta(id, 2, "workflow.complete_requested"))
	appendSQLite(t, s, testEnd(first, 3))
	second := testStart(id)
	second.ExpectedHead, second.Run.StartSeq, second.Create = 4, 5, nil
	appendSQLite(t, s, second)
	appendSQLite(t, s, testEnd(second, 5))
	appendSQLite(t, s, testDelta(id, 6, "workflow.resume_rejected"))
	appendSQLite(t, s, testDelta(id, 7, "workflow.terminated"))
	read := func(start TreeDelta, seq int64) WorkflowRunWindow {
		t.Helper()
		got, err := s.WorkflowRunWindows(ctx, []WorkflowRunHead{
			{id, start.Run.RunID, seq}, {other.TreeID, other.Run.RunID, 1},
		})
		if err != nil || got[other.TreeID].State != "running" || len(got[other.TreeID].Events) != 0 {
			t.Fatalf("wrong batch: %+v %v", got, err)
		}
		return got[id]
	}
	if w := read(first, 3); w.StartSeq != 1 || w.EndSeq != 0 || w.State != "running" || len(w.Events) != 1 ||
		w.Events[0].Seq != 3 || w.Events[0].Type != "workflow.complete_requested" {
		t.Fatalf("read past head or included output: %+v", w)
	}
	if w := read(first, 4); w.EndSeq != 4 || w.State != "completed" || len(w.Events) != 2 || w.Events[1].Seq != 4 {
		t.Fatalf("lost settlement: %+v", w)
	}
	if read(first, 5).StartSeq != 0 || read(second, 4).StartSeq != 0 || read(second, 9).StartSeq != 0 {
		t.Fatal("accepted a run outside its indexed prefix")
	}
	if w := read(second, 8); w.StartSeq != 5 || w.EndSeq != 6 || len(w.Events) != 3 ||
		w.Events[0].Seq != 6 || w.Events[1].Seq != 7 || w.Events[2].Seq != 8 {
		t.Fatalf("mixed turns or lost post-settlement markers: %+v", w)
	}
	appendSQLite(t, s, testDelta(id, 8, RootArchived))
	if err := s.MarkTreeDeleting(ctx, PendingDelete{TreeID: id, WorkspaceID: first.Create.WorkspaceID, HeadSeq: 9}, sqliteEpoch, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	visible, err := s.VisibleTrees(ctx, []string{id, other.TreeID})
	if err != nil || visible[id] || !visible[other.TreeID] || read(second, 8).StartSeq != 0 {
		t.Fatalf("deleting tree visible: %+v %v", visible, err)
	}
}
