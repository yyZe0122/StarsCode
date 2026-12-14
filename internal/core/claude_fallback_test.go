package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestClaudeModelFallbackWorkflowPrivacy(t *testing.T) {
	state := emptyTree("root")
	e := driver.Event{Type: driver.ModelFallback, TaskID: "planet", Text: "local"}
	if state.workflowEvent(e) != e {
		t.Fatal("workflow lost a public scope marker")
	}
	e.Text = "private"
	if state.workflowEvent(e).Text != "" || state.checkTaskOutput(outputRecord{Event: e}, nil) == nil {
		t.Fatal("a malformed scope could publish private workflow text")
	}
}

func TestClaudeModelFallbackLiveAndColdHistory(t *testing.T) {
	f := newClaudeCase(t, nil)
	writeSelectionConfig(t, f.config, fmt.Sprintf(`{"model":%q,"models":{"subagent":%q},
		"provider":{%q:{"driver":"claude","executable":%q,"model_ids":["alpha"],"model_efforts":{"alpha":"high"}}},
		"chat":%s}`, claudeModel, claudeModel, claudeInstance, f.executable, schedulerChat(1, 2, 12, 0)))
	const secret = "private-fallback-data"
	notice := func(scope string) claudeAction {
		return claudeAction{Frame: claudeFrame{
			"type": "system", "subtype": "model_refusal_fallback", "uuid": "40ac5154-50fc-47fc-896d-dd5c92cf097b",
			"session_id": "$root", "scope": scope, "trigger": "refusal", "direction": "sticky",
			"original_model": secret, "fallback_model": secret + "-other", "classification": secret, "message": secret,
		}}
	}
	root := []claudeAction{{Init: "default"}, {Signal: "start-child"}, {Wait: "start-child"}, notice("session"), notice("session")}
	root = append(root, claudeTask("dispatch", "worker", 1, claudeFrame{"prompt": "delegate"})...)
	f.script(t, append(root, claudeAction{Reply: "dispatch"}, claudeText("answer"), claudeResult("completed"))...)
	hot := f.open(t, f.log)
	caller := claudePeer(t, hot)
	first := handoffStart(t, caller, "start", f.params("first", nil))
	watch, _ := dialClaudePeer(t, hot, 7, "tree")
	subscribeWire(t, watch, "watch", first.TreeID, 0)
	f.scriptNextProcess(t, "start-child", claudeAction{Init: "default"}, notice("local"), claudeText("child answer"), claudeResult("completed"))
	requireClaudeReclaimed(t, finishClaudeCase(t, hot, caller, first, completed))
	var live []localipc.TreeEvent
	for {
		row := readWire(t, watch).(localipc.Event).Event
		if bytes.Contains(row.Payload, []byte(secret)) {
			t.Fatal("private model or message reached a subscriber")
		}
		if row.Type == runFinished {
			break
		}
		if row.Type == driverOutput {
			var out outputRecord
			if err := json.Unmarshal(row.Payload, &out); err != nil {
				t.Fatal(err)
			}
			if out.Event.Type == driver.ModelFallback {
				live = append(live, row)
			}
		}
	}
	child := claudeTaskReply(t, f.decisions(t)[0], "dispatch", "1", false)
	if len(live) != 2 || child["result"] != "child answer" || child["task_id"] == "" {
		t.Fatalf("unexpected notices or child result: %+v, %+v", live, child)
	}
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	cold := f.open(t, f.log)
	caps := []string{localipc.RootHistory, localipc.TaskHistory, localipc.RootView}
	old, _ := dialClaudePeer(t, cold, 7, caps...)
	current, _ := dialClaudePeer(t, cold, 7, append(caps, localipc.ModelFallbackNotice)...)
	view := localipc.RootViewParams{Workspace: f.work, TreeID: first.TreeID}
	one := rootViewWire(t, current, view)
	if one.RootReply.Text != "answer" || one.Selection.Model != claudeModel || len(f.events(t, "session")) != 2 {
		t.Fatalf("cold replay changed reply or binding, or started a process: %+v", one)
	}
	requireClaudeBackendUsage(t, cold, first.TreeID, 18)
	next := []claudeAction{{Init: "default"}}
	for range localipc.RootHistoryPageEvents {
		next = append(next, claudeText("x"))
	}
	f.script(t, append(next, notice("local"), claudeResult("completed"))...)
	caller = claudePeer(t, cold)
	second := handoffStart(t, caller, "resume", localipc.StartTurnParams{Workspace: f.work, SessionID: &first.TreeID, Input: "next"})
	requireClaudeReclaimed(t, finishClaudeCase(t, cold, caller, second, completed))
	two := rootViewWire(t, current, view)
	claudeLaunchProfile(t, f, 2, "resume", one.Selection.BackendRef, true)
	sessions := f.events(t, "session")
	if two.Selection != one.Selection || two.RootReply.Text != strings.Repeat("x", localipc.RootHistoryPageEvents) ||
		len(sessions) != 3 || len(f.events(t, "input:user")) != 3 {
		t.Fatal("fallback altered the binding, the reply or the number of turns")
	}
	for _, session := range sessions {
		for option, value := range map[string]string{"--model": "alpha", "--effort": "high"} {
			i := slices.Index(session.Args, option)
			if i < 0 || i+1 >= len(session.Args) || session.Args[i+1] != value {
				t.Fatalf("wrong %s after fallback: %v", option, session.Args)
			}
		}
	}
	requireClaudeBackendUsage(t, cold, first.TreeID, 36)
	rows := readTree(t, f.log, first.TreeID)
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte(secret)) {
			t.Fatal("private model or message reached the tree log")
		}
	}
	for i, want := range []driver.Event{
		{Type: driver.ModelFallback, Text: "session"},
		{Type: driver.ModelFallback, Text: "local", TaskID: child["task_id"]},
	} {
		row := rows[live[i].Seq-1]
		if !bytes.Equal(row.Payload, live[i].Payload) || claudeRecord[outputRecord](t, row).Event != want {
			t.Fatalf("live and committed notices differ for %s", want.Text)
		}
	}
	for _, client := range []*localipc.Client{old, current} {
		p := localipc.RootHistoryParams{Workspace: f.work, TreeID: first.TreeID, HeadSeq: two.HeadSeq, IncludeInput: true}
		last := historyPage(t, client, p)
		p.BeforeSeq = &last.NextBeforeSeq
		earlier := historyPage(t, client, p)
		if !last.HasMore || earlier.HasMore || last.NextBeforeSeq != two.HeadSeq-63 || earlier.NextAfterSeq != last.NextBeforeSeq-1 {
			t.Fatal("filtering notices changed physical pagination")
		}
		var rootNotices []localipc.RootHistoryRecord
		for _, r := range append(earlier.Records, last.Records...) {
			if r.Type == driver.ModelFallback {
				rootNotices = append(rootNotices, r)
			}
		}
		q := localipc.TaskHistoryParams{Workspace: f.work, TreeID: first.TreeID, TaskID: child["task_id"], HeadSeq: two.HeadSeq, AfterSeq: new(int64)}
		page := resultWire[localipc.TaskHistoryResult](t, callWire(t, client, "child", localipc.TaskHistory, q), "child").TaskHistory
		var childNotices []localipc.TaskHistoryRecord
		for _, r := range page.Records {
			if r.Type == driver.ModelFallback {
				childNotices = append(childNotices, r)
			}
		}
		if client == old {
			if len(rootNotices)+len(childNotices) != 0 {
				t.Fatal("history exposed notices without the capability")
			}
		} else if len(rootNotices) != 2 || rootNotices[0].Seq != live[0].Seq || rootNotices[0].Text != "session" ||
			rootNotices[1].RunID != second.RunID || rootNotices[1].Text != "local" ||
			len(childNotices) != 1 || childNotices[0].Seq != live[1].Seq || childNotices[0].Text != "local" {
			t.Fatalf("history notices differ: %+v / %+v", rootNotices, childNotices)
		}
	}
}
