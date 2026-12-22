package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRecallNativeRegistrationAndPrivateResult(t *testing.T) {
	const source = "archived phrase\nsecond line"
	f := newHandoffCase(t, func(w http.ResponseWriter, _ string, last providerapi.Message) {
		if last.Content == "search now" {
			writeSelectionReply(w, "", worktreeTool("recall_context", "find", `{"keyword":"ArCHiVeD"}`))
			return
		}
		writeSelectionReply(w, "visible answer")
	})
	f.configure(t, schedulerChat(1, 0, 12, 0))
	c, l, _ := f.open(t, f.log)
	peer := sharedHandoffPeer(t, l)
	first := handoffStart(t, peer, "native", f.nativeParams(source, nil))
	handoffFinish(t, c, l, first, completed)
	next := f.nativeParams("search now", &first.TreeID)
	next.Model, next.Mode = new("test/vendor/new"), new("plan")
	_, err := c.StartTurn(next)
	requireCode(t, err, "permission_unsupported")
	run := handoffStart(t, peer, "next", next)
	handoffFinish(t, c, l, run, completed)
	requests := f.requestsSeen()
	if len(requests) != 3 || !hasSchedulerTool(requests[1], "recall_context") || hasSchedulerTool(requests[1], "task") {
		t.Fatal("unexpected Native tools or request count", len(requests))
	}
	last := requests[2].Messages[len(requests[2].Messages)-1]
	var page recallPage
	if last.Role != providerapi.RoleTool || last.ToolCallID != "find" || json.Unmarshal([]byte(last.Content), &page) != nil ||
		len(page.Items) != 1 || page.Items[0].Excerpt != sharedHeader+handoffQuote(source) {
		t.Fatal("missing paired full tool result")
	}
	rows := readTree(t, f.log, first.TreeID)
	kinds := eventKinds(rows)
	if countMethod(kinds, contextRecall) != 1 || countMethod(kinds, contextReceived) != 1 ||
		slices.Index(kinds, contextReceived) <= slices.Index(kinds, contextRecall) || countMethod(kinds, backendProgress) != 2 {
		t.Fatal(kinds)
	}
	sub := sharedHandoffPeer(t, l)
	subscribeWire(t, sub, "private", first.TreeID, 0)
	for _, row := range rows {
		e := readWire(t, sub).(localipc.Event).Event
		if bytes.Contains(row.Payload, []byte("ArCHiVeD")) || bytes.Contains(row.Payload, []byte("archived phrase")) ||
			bytes.Contains(e.Payload, []byte("ArCHiVeD")) || bytes.Contains(e.Payload, []byte("archived phrase")) ||
			(row.Type == contextRecall || row.Type == contextReceived) && string(e.Payload) != "{}" {
			t.Fatal("query or excerpt leaked at", row.Seq)
		}
	}
	legacy, err := c.StartTurn(f.nativeParams("old registration", nil))
	if err != nil {
		t.Fatal(err)
	}
	handoffFinish(t, c, l, legacy, completed)
	upgrade := f.nativeParams("no upgrade", &legacy.TreeID)
	upgrade.Model = new("test/vendor/new")
	handoffFinish(t, c, l, handoffStart(t, peer, "upgrade", upgrade), completed)
	if hasSchedulerTool(f.requestsSeen()[4], "recall_context") {
		t.Fatal("Native model change upgraded an old session")
	}
}

func TestRecallCodexDeltaAndWithdrawal(t *testing.T) {
	f := newHandoffCase(t, nil)
	f.configure(t, schedulerChat(1, 0, 12, 0))
	c, l, _ := f.open(t, f.log)
	peer := sharedHandoffPeer(t, l)
	first, err := c.StartTurn(f.nativeParams("first goal", nil))
	if err != nil {
		t.Fatal(err)
	}
	handoffFinish(t, c, l, first, completed)
	tree := first.TreeID
	var refs []string
	for i := 1; i <= 18; i++ {
		seq := taskTreeView(t, c, tree).Seq + 1
		refs = append(refs, fmt.Sprintf("%d:%d:1", seq, seq))
		question := fmt.Sprintf("archive entry %02d", i)
		if i == 4 {
			question = strings.Repeat("<", sharedPartBytes)
		}
		run := handoffStart(t, peer, fmt.Sprint(i), f.nativeParams(question, &tree))
		handoffFinish(t, c, l, run, completed)
	}
	to := f.switchParams(tree, codex.ID, "work/vendor/model", nil)
	to.Context = contextQuestion("review")
	to.Context.Exclude = []string{refs[2]}
	v := sharedPreview(t, peer, to, "open", "")
	if strings.Contains(v.Body, "archive entry 01") || strings.Contains(v.Body, "archive entry 02") || !slices.Contains(v.Plan.Skipped, refs[2]) {
		t.Fatal("fixture did not leave old entries out of the handoff")
	}
	query := func(id, ref, fault string) codexfixture.HostCall {
		call := fixtureTask(id, fmt.Sprintf(`{"ref":%q}`, ref))
		call.Tool, call.Fault = "recall_context", fault
		return call
	}
	oversize := query("105", refs[3], "")
	oversize.Expect = "failure"
	f.setup.HostTurns = map[string]codexfixture.HostTurn{
		handoffMessage(v.Body, "review"): {Calls: []codexfixture.HostCall{
			query("101", refs[0], ""), query("102", refs[1], "no-echo"), query("103", refs[2], ""), oversize,
		}},
	}
	f.setBehavior(t, "")
	b := handoffStart(t, peer, "review", sharedConfirmation(to, v, "review"))
	handoffFinish(t, c, l, b, completed)
	rows := readTree(t, f.log, tree)
	start := claudeRecord[startRecord](t, rows[v.BaseSeq])
	if start.Binding.HostTools != (driver.HostTools{RecallRegistered: true, NotebookRegistered: true}) || start.CodexToolsSHA256 != codex.ToolsSHA256(start.Binding.HostTools, start.PromptLanguage) {
		t.Fatal("missing initial standalone registration")
	}
	var recalled []string
	var firstSeq int64
	for _, row := range rows {
		switch row.Type {
		case contextRecall:
			if firstSeq == 0 {
				firstSeq = row.Seq
			}
			recalled = append(recalled, claudeRecord[recallRecord](t, row).Refs...)
		case contextReceived:
			if claudeRecord[receivedRecord](t, row).RecallSeq != firstSeq {
				t.Fatal("receipt for a missing echo")
			}
		}
	}
	if !slices.Equal(recalled, refs[:2]) || countMethod(eventKinds(rows), contextReceived) != 1 {
		t.Fatal("wrong exposures or receipt count", recalled, eventKinds(rows[v.BaseSeq:]))
	}
	check := func() {
		t.Helper()
		target := &localipc.SharedContextTarget{Driver: to.Driver, Model: to.Model, Action: "resume", Mode: v.Target.RequestedMode}
		q := localipc.ReadSharedContextParams{Workspace: f.work, TreeID: tree, HeadSeq: taskTreeView(t, c, tree).Seq, Target: target}
		p := resultWire[localipc.ReadSharedContextResult](t, callWire(t, peer, "read", localipc.ReadSharedContext, q), "read")
		for i, state := range []string{"known", "eligible", "excluded"} {
			if !slices.ContainsFunc(p.SharedContext.Items, func(item localipc.SharedContextItem) bool {
				return item.Ref == refs[i] && item.State == state && (state != "excluded" || item.Excerpt == "")
			}) {
				t.Fatal("wrong receipt state", i, state)
			}
		}
	}
	check()
	func() {
		projection := c.tree(tree)
		defer c.releaseTree(projection)
		projection.mu.Lock()
		defer projection.mu.Unlock()
		found := map[string]bool{}
		for offset := 0; ; {
			page, err := c.readNotebook(t.Context(), projection.state, "requirements", offset)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range page.Items {
				found[item.Text] = true
			}
			if page.NextOffset == 0 {
				break
			}
			offset = page.NextOffset
		}
		if !found["archive entry 01"] || found["archive entry 02"] || found["archive entry 03"] || !found["review"] {
			t.Fatal("notebook confuses signed, unacknowledged and excluded sources", found["archive entry 01"], found["archive entry 02"], found["archive entry 03"], found["review"])
		}
	}()
	back := f.switchParams(tree, driver.NativeID, "test/vendor/native", nil)
	back.Context = contextQuestion("back")
	a := sharedPreview(t, peer, back, "resume", "")
	handoffFinish(t, c, l, handoffStart(t, peer, "back", sharedConfirmation(back, a, "back")), completed)
	last := f.requestsSeen()
	if hasSchedulerTool(last[len(last)-1], "recall_context") {
		t.Fatal("handoff installed the source's tool on an older target")
	}
	pin := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: tree, BaseHeadSeq: taskTreeView(t, c, tree).Seq, Ref: refs[0], Op: "pin"}
	resultWire[localipc.Empty](t, callWire(t, peer, "pin", localipc.UpdateSharedContext, pin), "pin")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	check()
	to.Context = contextQuestion("again")
	to.Context.Include = []string{refs[2]}
	v = sharedPreview(t, peer, to, "resume", "")
	if v.Target.BackendRef != start.Selection.BackendRef || !slices.Contains(v.Plan.Sent, refs[2]) || slices.Contains(v.Plan.Sent, refs[0]) {
		t.Fatal("incorrect resume delta")
	}
	f.setup.HostTurns = map[string]codexfixture.HostTurn{
		handoffMessage(v.Body, "again"): {Calls: []codexfixture.HostCall{query("104", refs[2], "")}},
	}
	f.setBehavior(t, "")
	handoffFinish(t, c, l, handoffStart(t, peer, "again", sharedConfirmation(to, v, "again")), completed)
	if countMethod(eventKinds(readTree(t, f.log, tree)), contextReceived) != 2 {
		t.Fatal("explicit restoration did not make the excerpt readable")
	}
	// The unacknowledged excerpt was never in a handoff. Exposure alone
	// must prevent reuse of the original UUID, including after restart.
	change := localipc.UpdateSharedContextParams{Workspace: f.work, TreeID: tree, BaseHeadSeq: taskTreeView(t, c, tree).Seq, Ref: refs[1], Op: "withdraw"}
	resultWire[localipc.Empty](t, callWire(t, peer, "withdraw", localipc.UpdateSharedContext, change), "withdraw")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	handoffWireError(t, callWire(t, peer, "blocked", "start_turn", f.nativeParams("forbidden", &tree)), "blocked", string(errContextWithdrawn))
	to.Context = contextQuestion("new")
	sharedPreview(t, peer, to, "replace", string(errContextWithdrawn))
}

func TestRecallClaudeExactEcho(t *testing.T) {
	f := newClaudeCase(t, nil)
	f.configure(t, schedulerChat(1, 0, 12, 0), true)
	c, l, _ := f.handoffCase.open(t, f.log)
	peer := sharedHandoffPeer(t, l)
	const input = "older article"
	first := handoffStart(t, peer, "first", f.params(input, nil))
	handoffFinish(t, c, l, first, completed)
	page, _ := json.Marshal(recallPage{Items: []recallItem{{Ref: "1:1:1", Kind: "input", RunID: first.RunID, Excerpt: sharedHeader + handoffQuote(input)}}})
	actions := []claudeAction{{Init: "default"}}
	for i, body := range []string{string(page), ""} {
		id := fmt.Sprint(i + 1)
		actions = append(actions, claudeHostCall("recall_context", "lookup"+id, "tool"+id, i+1, claudeFrame{"keyword": "oLdEr"})...)
		result := claudeFrame{"type": "tool_result", "tool_use_id": "tool" + id, "is_error": false}
		if body != "" {
			result["content"] = body
		}
		actions = append(actions, claudeAction{Reply: "lookup" + id}, claudeAction{Frame: claudeFrame{
			"type": "user", "session_id": "$root", "message": claudeFrame{"role": "user", "content": []claudeFrame{result}},
		}})
	}
	f.script(t, append(actions, claudeResult("completed"))...)
	run := handoffStart(t, peer, "lookup", f.params("check", &first.TreeID))
	handoffFinish(t, c, l, run, completed)
	rows := readTree(t, f.log, first.TreeID)
	initial := claudeRecord[startRecord](t, rows[0])
	if initial.Selection.Driver != claude.ID || initial.Binding.HostTools != (driver.HostTools{RecallRegistered: true, NotebookRegistered: true}) ||
		countMethod(eventKinds(rows), contextRecall) != 2 || countMethod(eventKinds(rows), contextReceived) != 1 {
		t.Fatal("incorrect Claude registration or acknowledgment", eventKinds(rows))
	}
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte("oLdEr")) || bytes.Contains(row.Payload, []byte(input)) {
			t.Fatal("Claude raw payload reached tree", row.Seq)
		}
	}
}

func TestRecallCodexMissingInitialProof(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	p := f.nativeParams("first", nil)
	p.Driver, p.Model = new(codex.ID), new("work/vendor/model")
	run := handoffStart(t, peer, "start", p)
	handoffFinish(t, c, l, run, completed)
	start := claudeRecord[startRecord](t, readTree(t, f.log, run.TreeID)[0])
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	start.CodexToolsSHA256 = ""
	log := cloneClaudeTree(t, run.TreeID, []session.TreeEvent{claudeRow(t, runStarted, start)})
	c, _, _ = f.open(t, log)
	_, err := c.Status(localipc.RunParams(run))
	requireCode(t, err, errStorage)
}
