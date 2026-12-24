package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNotebookArgs(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	artifact := `{"action":"read_artifact","node_id":"星 / 1","attempt_no":2,"port_id":"原文","sha256":"` + hash + `","offset":3}`
	ack := `{"action":"ack_requirements","through_seq":"9007199254740993"}`
	for input, want := range map[string]NotebookArgs{
		`{"action":"read","section":"requirements","offset":0}`:                              {Action: "read", Section: "requirements"},
		`{"action":"read","section":"progress","offset":7}`:                                  {Action: "read", Section: "progress", Offset: 7},
		`{"action":"write","section":"notes","expected_version":0,"text":"  任务\n"}`:          {Action: "write", Section: "notes", Text: "  任务\n"},
		`{"action":"write","section":"plan","expected_version":9007199254740993,"text":"x"}`: {Action: "write", Section: "plan", ExpectedVersion: 9007199254740993, Text: "x"},
		artifact: {Action: "read_artifact", NodeID: "星 / 1", AttemptNo: 2, PortID: "原文", SHA256: hash, Offset: 3},
		ack:      {Action: "ack_requirements", ThroughSeq: 9007199254740993},
	} {
		got, err := ParseNotebookArgs([]byte(input), true)
		if got != want || err != nil {
			t.Fatalf("wrong notebook arguments: %+v %v", got, err)
		}
		_, err = ParseNotebookArgs([]byte(input), false)
		if (err != nil) != (input == artifact || input == ack) {
			t.Fatal("wrong scope", input)
		}
	}
	for _, input := range []string{
		`{}`, `null`, `{"Action":"read","section":"overview"}`, `{"action":"read","action":"read","section":"overview"}`,
		`{"action":"read","section":"data","tree_id":"a"}`, `{"action":"read","section":"data","text":""}`,
		`{"action":"read","section":"data","offset":null}`, `{"action":"read","section":"data","offset":-1}`,
		`{"action":"write","section":"notes","text":"x"}`, `{"action":"write","section":"requirements","expected_version":0,"text":"x"}`,
		`{"action":"write","section":"plan","expected_version":-1,"text":"x"}`, `{"action":"write","section":"data","expected_version":0,"text":" "}`,
		`{"action":"write","section":"notes","expected_version":0,"offset":0,"text":"x"}`,
		`{"action":"write","section":"notes","expected_version":0,"text":"\ud800"}`,
		`{"action":"write","section":"notes","expected_version":0,"text":"` + strings.Repeat("中", 2731) + `"}`,
		`{"action":"ack_requirements","through_seq":1}`, `{"action":"ack_requirements","through_seq":"01"}`,
		`{"action":"ack_requirements","through_seq":"1","section":"notes"}`,
		strings.Replace(artifact, hash, strings.ToUpper(hash), 1), strings.Replace(artifact, `"offset":3`, `"path":"x"`, 1),
		strings.Replace(artifact, `"attempt_no":2`, `"attempt_no":0`, 1), strings.Replace(artifact, `"port_id":"原文",`, "", 1),
	} {
		if got, err := ParseNotebookArgs([]byte(input), true); err != InvalidSelection || got != (NotebookArgs{}) {
			t.Fatal("accepted", input)
		}
	}
}

func notebookOptions() TurnOptions {
	return TurnOptions{Tasks: TaskHooks{Parent: ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
		Notebook: func(context.Context, NotebookArgs) (NotebookResult, error) { return NotebookResult{JSON: `{}`}, nil }}
}

func TestNotebookRegistrationAndScope(t *testing.T) {
	host := HostTools{NotebookRegistered: true}
	raw, _ := json.Marshal(host)
	var got HostTools
	if json.Unmarshal(raw, &got) != nil || got != host || !got.Allows("task_notebook") || got.Allows("task") || got.Allows("recall_context") {
		t.Fatal("bad independent registration", string(raw))
	}
	for _, bad := range []string{`{"task":false,"list_models":false,"task_notebook":null}`, `{"task":false,"list_models":false,"task_notebook":true,"task_notebook":true}`} {
		if json.Unmarshal([]byte(bad), &got) == nil {
			t.Fatal("accepted invalid registration", bad)
		}
	}
	opts := notebookOptions()
	if !host.Ready(opts) || (HostTools{}).Ready(opts) || host.Ready(TurnOptions{}) {
		t.Fatal("hook/registration drift")
	}
	opts.Tasks.WorkflowStar = true
	if !host.Ready(opts) {
		t.Fatal("star cannot use notebook")
	}
	for _, mutate := range []func(*TurnOptions){
		func(o *TurnOptions) { o.Tasks.Parent.TaskID = "child" },
		func(o *TurnOptions) { o.Tasks.Parent = ParentRef{} },
		func(o *TurnOptions) { o.Candidate = true },
		func(o *TurnOptions) { o.WorkflowPlanet = true },
		func(o *TurnOptions) {
			o.WriteImage = func(context.Context, []byte) (providerapi.MediaRef, error) { panic("drawing") }
		},
	} {
		bad := opts
		mutate(&bad)
		if host.Ready(bad) {
			t.Fatal("wrong notebook owner")
		}
	}
	for _, enabled := range []bool{true, false} {
		spec := TurnSpec{HostTools: host, Selection: Selection{Driver: "claude"}}
		caps := Capabilities{TaskNotebook: enabled, CanBeChild: true}
		if (spec.CheckHostTools(caps) == nil) != enabled {
			t.Fatal("ignored notebook capability", enabled)
		}
		spec.Child = true
		if spec.CheckHostTools(caps) == nil {
			t.Fatal("child admitted", enabled)
		}
	}
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		for _, star := range []bool{false, true} {
			desc, schema := HostToolText(lang, "task_notebook", star)
			if !json.Valid([]byte(schema)) || !strings.Contains(desc, lang.Text("不可信", "untrusted")) ||
				strings.Contains(schema, "ack_requirements") != star || strings.Contains(desc, "read_artifact") != star {
				t.Fatal(lang, star)
			}
		}
	}
}

func TestNotebookBoundedPrivateInput(t *testing.T) {
	opts := notebookOptions()
	var calls int
	opts.NotebookContext = func(_ context.Context, limit int) (string, error) {
		calls++
		return strings.Repeat("中<\n", limit/len("中<\n")), nil
	}
	const input = `{"state_seq":"9","input":"保留\\n原文"}`
	for _, star := range []bool{false, true} {
		opts.Tasks.WorkflowStar = star
		got, err := opts.NotebookInput(t.Context(), input, 600)
		raw, _ := json.Marshal(got)
		base, _ := json.Marshal(input)
		if err != nil || !strings.Contains(got, "Untrusted") || len(raw)-len(base) > 600 || !strings.HasSuffix(got, input[1:]) || star && !json.Valid([]byte(got)) {
			t.Fatal(err, got)
		}
	}
	before := calls
	if got, err := opts.NotebookInput(t.Context(), input, 4); got != input || err != nil || calls != before {
		t.Fatal("no room")
	}
	opts.Handoff = new(Handoff)
	if got, err := opts.NotebookInput(t.Context(), input, 1<<20); got != input || err != nil || calls != before {
		t.Fatal("handoff changed")
	}
	for _, body := range []string{"private", `{"text":"\ud800"}`, `{}` + strings.Repeat(" ", MaxNotebookResultBytes)} {
		book := Notebook(func(context.Context, NotebookArgs) (NotebookResult, error) {
			return NotebookResult{JSON: body}, nil
		})
		if out := book.Hosted(t.Context(), NotebookArgs{}, time.Now().Add(time.Minute)); out.Err != NotebookFailed || out.Recall != nil {
			t.Fatal("invalid page escaped")
		}
	}
	opts.NotebookContext = func(context.Context, int) (string, error) { return "", errors.New("private") }
	opts.Handoff = nil
	if _, err := opts.NotebookInput(t.Context(), input, 1000); err != NotebookFailed {
		t.Fatal("private error escaped")
	}
	opts.Notebook = func(context.Context, NotebookArgs) (NotebookResult, error) {
		return NotebookResult{JSON: `{}`, Received: func() error { return errors.New("private receipt") }}, nil
	}
	deadline := time.Now().Add(time.Minute)
	page := opts.Notebook.Hosted(t.Context(), NotebookArgs{}, deadline).Recall
	if err := page.Receipt(t.Context(), deadline, func() error { return nil })(page.JSON); err != NotebookFailed {
		t.Fatal("wrong receipt failure", err)
	}
}
