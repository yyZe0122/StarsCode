package localipc

import (
	"context"
	"strings"
	"testing"
)

func notebookFixture() (ReadTaskNotebookParams, ReadTaskNotebookResult) {
	q := ReadTaskNotebookParams{Workspace: "/work", TreeID: testTree, HeadSeq: 9, Section: "plan", Offset: 1}
	page := TaskNotebookPage{Workspace: q.Workspace, TreeID: q.TreeID, HeadSeq: q.HeadSeq, Section: q.Section, Offset: q.Offset,
		Version: 2, Items: []TaskNotebookItem{{Seq: 7, Kind: "plan", Author: "model", Version: 2, Text: "执行"}}, NextOffset: 2}
	return q, ReadTaskNotebookResult{TaskNotebook: page}
}

func TestTaskNotebookStrictFrames(t *testing.T) {
	q, v := notebookFixture()
	request, reply := Request{testInstance, "q", ReadTaskNotebook, q}, Result{"q", v}
	requireFrameRoundTrip(t, request, request)
	requireFrameRoundTrip(t, reply, reply)
	check := func(f Frame, mutations [][2]string) {
		t.Helper()
		body := string(mustEncode(t, f)[frameHeaderSize:])
		for _, m := range mutations {
			bad := strings.Replace(body, m[0], m[1], 1)
			if _, err := decodeFrame([]byte(bad)); err == nil || bad == body {
				t.Fatalf("accepted mutation %s", m[1])
			}
		}
	}
	check(request, [][2]string{
		{`"head_seq":"9"`, `"head_seq":9`}, {`"head_seq":"9"`, `"head_seq":"09"`},
		{`"section":"plan"`, `"section":"all"`}, {`"offset":1`, `"offset":-1`},
		{`"offset":1`, `"offset":1,"offset":2`}, {`,"offset":1`, ""}, {`"offset":1`, `"offset":null`},
		{`"offset":1`, `"offset":1,"target":"other"`}, {`"offset":1`, `"offset":1,"allow_workflows":true`},
	})
	check(reply, [][2]string{
		{`"version":"2"`, `"version":"3"`}, {`"version":"2"`, `"version":"02"`},
		{`"author":"model"`, `"author":"core"`}, {`"kind":"plan"`, `"kind":"notes"`},
		{`"seq":"7"`, `"seq":"10"`}, {`"seq":"7"`, `"seq":"7","seq":"8"`},
		{`"执行"`, `"\ud800"`}, {`"执行"`, `"执行","path":"private"`},
		{`"next_offset":2`, `"next_offset":0`}, {`"next_offset":2`, `"next_offset":3`},
	})
}

func TestTaskNotebookReplyScope(t *testing.T) {
	q, v := notebookFixture()
	want := notebookReply(signature(Request{Method: ReadTaskNotebook, Params: q}))
	if !want.matches(v) || !v.Matches(q) || want.matches(Empty{}) {
		t.Fatal("invalid expectation")
	}
	for _, change := range []func(*TaskNotebookPage){
		func(p *TaskNotebookPage) { p.Workspace = "/other" },
		func(p *TaskNotebookPage) { p.TreeID = otherTree },
		func(p *TaskNotebookPage) { p.HeadSeq++ },
		func(p *TaskNotebookPage) { p.Section = "notes" },
		func(p *TaskNotebookPage) { p.Offset++ },
	} {
		bad := v
		change(&bad.TaskNotebook)
		if want.matches(bad) || bad.Matches(q) {
			t.Fatal("accepted unrelated notebook page")
		}
	}
}

type notebookTestHost struct {
	fakeHost
	read func(context.Context) (ReadTaskNotebookResult, error)
}

func (h *notebookTestHost) ReadTaskNotebook(ctx context.Context, _ ReadTaskNotebookParams) (ReadTaskNotebookResult, error) {
	return h.read(ctx)
}

func TestTaskNotebookRejectsWorkflowRowsWithoutGrant(t *testing.T) {
	for kind, author := range map[string]string{"report": "model", "acceptance": "core", "followup": "model", "decision_request": "model"} {
		t.Run(kind, func(t *testing.T) {
			q, v := notebookFixture()
			q.Section, v.TaskNotebook.Section, v.TaskNotebook.Version = "overview", "overview", q.HeadSeq
			row := &v.TaskNotebook.Items[0]
			row.Kind, row.Author = kind, author
			if !row.belongs("progress") || row.belongs("requirements") || !v.TaskNotebook.needsWorkflows() {
				t.Fatal("wrong notebook scope")
			}
			requireFrameRoundTrip(t, Result{"q", v}, Result{"q", v})
			s := testServer(t, &notebookTestHost{read: func(context.Context) (ReadTaskNotebookResult, error) {
				return v, nil
			}}, GroupCore)
			seedAt(t, s, q.HeadSeq)
			c, _ := inspectionClient(t, s, GroupCore)
			sendClient(t, c, "q", ReadTaskNotebook, q)
			mustError(t, mustClientRead(t, c), "q", "invalid_result")
		})
	}
}

func TestTaskNotebookInvalidation(t *testing.T) {
	for _, change := range []string{"withdraw", "replace", "disconnect"} {
		t.Run(change, func(t *testing.T) {
			q, v := notebookFixture()
			entered, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
			s := testServer(t, &notebookTestHost{read: func(ctx context.Context) (ReadTaskNotebookResult, error) {
				close(entered)
				defer close(stopped)
				select {
				case <-ctx.Done():
					return ReadTaskNotebookResult{}, ctx.Err()
				case <-release:
					return v, nil
				}
			}}, GroupCore)
			seedAt(t, s, q.HeadSeq)
			c, _ := inspectionClient(t, s, GroupCore)
			sendClient(t, c, "q", ReadTaskNotebook, q)
			awaitValue(t, entered)
			switch change {
			case "withdraw":
				if err := s.Publish(q.TreeID, eventAt(q.HeadSeq+1), viewAt(q.HeadSeq+1)); err != nil {
					t.Fatal(err)
				}
			case "replace":
				if _, err := s.InvalidateTree(q.TreeID, func() (bool, error) { return true, nil }); err != nil {
					t.Fatal(err)
				}
				seedAt(t, s, q.HeadSeq)
			case "disconnect":
				_ = c.Close()
				awaitValue(t, stopped)
				return
			}
			close(release)
			mustError(t, mustClientRead(t, c), "q", "head_conflict")
		})
	}
}
