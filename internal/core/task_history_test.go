package core

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func taskPage(t *testing.T, c *Core, p localipc.TaskHistoryParams) localipc.TaskHistoryPage {
	t.Helper()
	result, err := c.TaskHistory(t.Context(), p)
	if err != nil || !result.Matches(p) || result.TaskHistory.Records == nil {
		t.Fatalf("task history failed or returned the wrong interval for %+v: %v", p, err)
	}
	return result.TaskHistory
}

func taskHistoryTypes(records []localipc.TaskHistoryRecord) []string {
	types := make([]string, len(records))
	for i, r := range records {
		types[i] = r.Type
	}
	return types
}

func TestTaskHistoryInvocationsAcrossPagesAndRuns(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 8, 0))
	log := session.NewMemoryTreeLog()
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	spec := taskSpec(driver.NativeID, driver.Agent)
	first, stop := startHostedCall(t, root.ctx, root.tasks, spec)
	first.opts.Emit(driver.Event{Type: "thinking", Text: "first"})
	leaf, stopLeaf := startHostedCall(t, first.ctx, first.opts.Tasks, spec)
	for range 130 {
		leaf.opts.Emit(driver.Event{Type: "delta", Text: "grandchild"})
	}
	stopLeaf()
	first.opts.Emit(driver.Event{Type: "assistant_end", Text: "done"})
	stop()
	sibling, stopSibling := startHostedCall(t, root.ctx, root.tasks, spec)
	sibling.opts.Emit(driver.Event{Type: "delta", Text: "sibling"})
	stopSibling()
	spec.TaskID = first.node.TaskID
	resume := func(parent driverCall, prompt, text string) ParentRef {
		t.Helper()
		work := driver.TaskWork{Spec: spec, Prompt: prompt, Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
			if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
				return "", err
			}
			opts.Emit(driver.Event{Type: "delta", Text: text})
			return "", nil
		}}
		results, err := parent.tasks.Dispatch(parent.ctx, []driver.TaskWork{work})
		if err != nil || len(results) != 1 || results[0].Err != nil || results[0].Node.TaskID != spec.TaskID {
			t.Fatalf("resume failed: %+v, %v", results, err)
		}
		return results[0].Node.ParentRef
	}
	second := resume(root, "委派二", "second")
	finish()
	waitTaskLease(t, c, run)
	p := localipc.TaskHistoryParams{Workspace: dir, TreeID: run.TreeID, TaskID: spec.TaskID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
	last := taskPage(t, c, p)
	run2, next, finishNext := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SessionID: &run.TreeID})
	third := resume(next, "Authorization: Bearer private", "third")
	only, err := c.AdmitChild(next.tasks.Parent, taskSpec(driver.NativeID, driver.Agent))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CancelTask(taskCancelParams(dir, only.ParentRef)); err != nil {
		t.Fatal(err)
	}
	finishNext()
	waitTaskLease(t, c, run2)
	newHead := taskTreeView(t, c, run.TreeID).Seq
	if again := taskPage(t, c, p); !reflect.DeepEqual(last, again) {
		t.Fatal("a later run changed the first page under the fixed head")
	}

	collect := func(p localipc.TaskHistoryParams) []localipc.TaskHistoryRecord {
		t.Helper()
		var want []localipc.TaskHistoryRecord
		for _, backward := range []bool{true, false} {
			p := p
			if !backward {
				p.AfterSeq = new(int64(0))
			}
			var got []localipc.TaskHistoryRecord
			var empty bool
			for {
				page := taskPage(t, c, p)
				if page.HasMore && page.NextAfterSeq-page.NextBeforeSeq != 63 {
					t.Fatalf("short physical window: %+v", page)
				}
				empty = empty || len(page.Records) == 0 && page.HasMore
				if backward {
					got = append(page.Records, got...)
					p.BeforeSeq = &page.NextBeforeSeq
				} else {
					got = append(got, page.Records...)
					p.AfterSeq = &page.NextAfterSeq
				}
				if !page.HasMore {
					break
				}
			}
			if end := taskPage(t, c, p); len(end.Records) != 0 || end.HasMore || end.NextBeforeSeq != 0 || end.NextAfterSeq != 0 {
				t.Fatal("exhausted cursor returned a window")
			}
			if !empty || !backward && !reflect.DeepEqual(got, want) {
				t.Fatal("missing empty window or inconsistent traversal")
			}
			want = got
		}
		return want
	}
	old := collect(p)
	want := []string{taskAdmitted, "task_start", "thinking", "child.admitted", taskState, taskState, "assistant_end", "task_end",
		taskAdmitted, "task_start", "delta", "task_end"}
	if !slices.Equal(taskHistoryTypes(old), want) || old[0].Input.State != inputUnrecorded || old[2].Text != "first" ||
		*old[3].Child != (localipc.LineageEntry{TaskID: leaf.node.TaskID, AdmissionSeq: leaf.node.Seq}) ||
		old[4].State != waiting || old[5].State != running || old[6].Text != "done" || old[7].State != completed ||
		old[8].Input.Text != "委派二" || old[10].Text != "second" {
		t.Fatalf("wrong node, link or invocation: %+v", old)
	}
	p.HeadSeq = newHead
	all := collect(p)
	if len(all) != len(old)+4 || !reflect.DeepEqual(all[:len(old)], old) || all[12].Input.State != inputWithheld || all[14].Text != "third" {
		t.Fatal("newer invocation is missing, leaked private input or changed older invocations")
	}
	for _, ref := range []ParentRef{first.node.ParentRef, second, third} {
		p.AdmissionSeq = &ref.Seq
		got := collect(p)
		expected := slices.DeleteFunc(slices.Clone(all), func(r localipc.TaskHistoryRecord) bool {
			return r.AdmissionSeq != ref.Seq || r.RunID != ref.RunID
		})
		if len(got) == 0 || got[0].Seq != ref.Seq || !reflect.DeepEqual(got, expected) {
			t.Fatalf("wrong admission %d: %+v", ref.Seq, got)
		}
	}
	p.TaskID, p.AdmissionSeq = run.TreeID, &root.tasks.Parent.Seq
	var links []localipc.LineageEntry
	for _, r := range collect(p) {
		if r.RunID != run.RunID || r.AdmissionSeq != 1 {
			t.Fatal("root crossed a run boundary")
		}
		if r.Child != nil {
			links = append(links, *r.Child)
		}
	}
	if !slices.Equal(links, []localipc.LineageEntry{
		{TaskID: first.node.TaskID, AdmissionSeq: first.node.Seq},
		{TaskID: sibling.node.TaskID, AdmissionSeq: sibling.node.Seq},
		{TaskID: second.TaskID, AdmissionSeq: second.Seq},
	}) {
		t.Fatalf("wrong direct children for the old root: %+v", links)
	}
	p.TaskID, p.AdmissionSeq = only.TaskID, nil
	pre := taskPage(t, c, p).Records
	if !slices.Equal(taskHistoryTypes(pre), []string{taskAdmitted, taskCancel, taskState}) ||
		pre[0].Input.State != inputUnrecorded || pre[1].Reason != string(cancelSubtree) || pre[2].State != cancelled {
		t.Fatalf("unstarted child: %+v", pre)
	}
	p.HeadSeq = only.Seq
	if got := taskPage(t, c, p).Records; len(got) != 1 || got[0].Seq != only.Seq {
		t.Fatal("a start was required for a committed admission")
	}
	p.HeadSeq--
	if _, err := c.TaskHistory(t.Context(), p); err != errNotFound {
		t.Fatalf("future node reachable under earlier head: %v", err)
	}
}

func TestTaskHistoryV2NativeLeaves(t *testing.T) {
	id := session.NewID()
	root, child := treeInputFixture(t, id, 1)
	root.InputVersion, root.Input, child.Input = 0, nil, nil
	root.SchedulerVersion, root.WorktreeVersion, root.InteractionVersion = 0, 0, 0
	child.WorktreeMode, child.Source = "", nativeTask
	for _, explicit := range []bool{false, true} {
		log := session.NewMemoryTreeLog()
		start := root
		if !explicit {
			start.Limits, start.Budget = nil, nil
		}
		appendSelectionTestRow(t, log, id, 0, runStarted, start)
		seq := int64(1)
		for _, text := range []string{"one", "two"} {
			out := outputRecord{RunID: root.RunID, Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role},
				Selection: child.Selection, Rules: root.Rules}
			if explicit {
				child.Op = "create"
				if seq > 1 {
					child.Op = "resume"
				}
				appendSelectionTestRow(t, log, id, seq, taskAdmitted, child)
				seq++
				out.AdmissionSeq = new(seq)
			}
			appendSelectionTestRow(t, log, id, seq, driverOutput, out)
			seq++
			for _, e := range []driver.Event{
				{Type: "tool_start", Tool: "task", Text: `{"prompt":"Authorization: Bearer private"}`},
				{Type: "delta", Text: text}, {Type: "tool_progress", Tool: "ask_user", Text: "private"},
				{Type: "task_end", Text: "private failure"},
			} {
				e.TaskID = child.TaskID
				appendSelectionTestRow(t, log, id, seq, driverOutput, outputRecord{RunID: start.RunID, Event: e})
				seq++
			}
		}
		const oldArgs = `{"prompt":"Authorization: Bearer private"}`
		appendSelectionTestRow(t, log, id, seq, driverOutput, outputRecord{RunID: start.RunID,
			Event: driver.Event{Type: "tool_start", Tool: "task", Text: oldArgs}})
		seq++
		appendSelectionTestRow(t, log, id, seq, runFinished, finishRecord{RunID: start.RunID, State: completed})
		c := startTestCore(t, t.TempDir(), newTestListener(), log, nil)
		p := localipc.TaskHistoryParams{Workspace: root.Workspace, TreeID: id, TaskID: id, HeadSeq: seq + 1}
		links := taskPage(t, c, p).Records
		if len(links) != 5 || links[0].Input.State != inputUnrecorded || links[1].Child == nil || links[2].Child == nil ||
			links[3].Tool != "task" || links[3].Text != "" {
			t.Fatalf("v2 root history: %+v", links)
		}
		for _, enhanced := range []bool{false, true} {
			page, err := c.RootHistory(t.Context(), localipc.RootHistoryParams{
				Workspace: p.Workspace, TreeID: id, HeadSeq: p.HeadSeq, IncludeInput: enhanced})
			got := page.RootHistory.Records
			if err != nil || len(got) != 3 || got[1].Tool != "task" ||
				enhanced && got[1].Text != "" || !enhanced && got[1].Text != oldArgs {
				t.Fatalf("unexpected root tool display with include_input=%t: %v", enhanced, err)
			}
		}
		p.TaskID = child.TaskID
		for i, text := range []string{"one", "two"} {
			p.AdmissionSeq = &links[i+1].Child.AdmissionSeq
			got := taskPage(t, c, p).Records
			n := len(got)
			if n < 5 || got[0].Input.State != inputUnrecorded || got[n-4].Tool != "task" || got[n-4].Text != "" ||
				got[n-3].Text != text || got[n-2].Tool != "ask_user" ||
				got[n-2].Text != "" || got[n-1].State != failed || got[n-1].Text != "" {
				t.Fatalf("wrong v2 invocation: %+v", got)
			}
		}
	}
}

func TestTaskHistoryFrameLimit(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		log, listener := session.NewMemoryTreeLog(), newTestListener()
		startTestCore(t, config, listener, log, nil)
		client := versionedPeer(t, listener, 7, localipc.TaskHistory)
		requestID := strings.Repeat("x", 64)
		for _, extra := range []int{0, 1} {
			id := session.NewID()
			root := rootViewRecordedStart(t, dir, id)
			page := localipc.TaskHistoryPage{TreeID: id, TaskID: id, HeadSeq: 7, NextBeforeSeq: 1, NextAfterSeq: 7}
			for seq := int64(1); seq <= 7; seq++ {
				r := localipc.TaskHistoryRecord{Seq: seq, At: time.Now().UTC().Format(time.RFC3339Nano), RunID: root.RunID, AdmissionSeq: 1}
				switch seq {
				case 1:
					r.Type, r.Input = runStarted, &localipc.HistoryInput{Kind: inputUser, State: inputUnrecorded}
				case 7:
					r.Type, r.State = runFinished, completed
				default:
					r.Type, r.Text = "delta", strings.Repeat("界<&\x01", 9500)
				}
				page.Records = append(page.Records, r)
			}
			frame := localipc.Result{RequestID: requestID, Value: localipc.TaskHistoryResult{TaskHistory: page}}
			base, err := localipc.EncodeFrame(frame)
			if err != nil {
				t.Fatal(err)
			}
			page.Records[5].Text += strings.Repeat("x", (1<<20)+extra-len(base))
			full, err := localipc.EncodeFrame(frame)
			if extra == 0 && (err != nil || len(full) != 1<<20) || extra != 0 && !errors.Is(err, localipc.ErrFrameSize) {
				t.Fatalf("incorrect frame fixture: %d bytes, %v", len(full), err)
			}
			appendSelectionTestRow(t, log, id, 0, runStarted, root)
			for _, r := range page.Records[1:6] {
				appendSelectionTestRow(t, log, id, r.Seq-1, driverOutput, outputRecord{RunID: root.RunID, Event: driver.Event{Type: r.Type, Text: r.Text}})
			}
			appendSelectionTestRow(t, log, id, 6, runFinished, finishRecord{RunID: root.RunID, State: completed})
			for _, backward := range []bool{true, false} {
				p := localipc.TaskHistoryParams{Workspace: dir, TreeID: id, TaskID: id, HeadSeq: 7}
				if !backward {
					p.AfterSeq = new(int64(0))
				}
				query := func() localipc.TaskHistoryPage {
					return resultWire[localipc.TaskHistoryResult](t, callWire(t, client, requestID, localipc.TaskHistory, p), requestID).TaskHistory
				}
				got := query()
				if got.HasMore != (extra == 1) || len(got.Records) != 7-extra {
					t.Fatalf("extra=%d backward=%t count=%d more=%t", extra, backward, len(got.Records), got.HasMore)
				}
				records := got.Records
				if got.HasMore {
					if backward {
						p.BeforeSeq = &got.NextBeforeSeq
						records = append(query().Records, records...)
					} else {
						p.AfterSeq = &got.NextAfterSeq
						records = append(records, query().Records...)
					}
				}
				if !reflect.DeepEqual(records, page.Records) {
					t.Fatal("lost, duplicated or modified the first excluded record")
				}
			}
		}
	})
}
