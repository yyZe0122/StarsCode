package tui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func tuiGroupKey(m *coreModel, code rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModCtrl})
	return cmd
}

func tuiGroupDetail(p localipc.Pending) localipc.InteractionDetail {
	d := tuiInteractionDetail(p)
	d.Question, d.Multiple = "", nil
	d.Questions = []localipc.InteractionQuestion{
		{Key: p.ID + ".1", Question: "Choose one", ChoiceOnly: true, Options: []string{" A; ", " B "}, Descriptions: []string{"explanation", ""}},
		{Key: p.ID + ".2", Question: "Check some", Multiple: true, AnswerSeparator: ", ", Options: []string{" A, B ", "C; D"}},
		{Key: p.ID + ".3", Question: "Explain"},
	}
	return d
}

func TestCoreTUIQuestionGroupEditsStayLocalUntilFinalAnswer(t *testing.T) {
	ctx := tuiTestContext(t)
	client, peer := tuiInteractionClient(t, ctx)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{TreeID: tuiTreeA}, nil))
	first := localipc.Pending{TaskID: tuiGrandA, Kind: localipc.QuestionKind, ID: "7"}
	second := localipc.Pending{TaskID: tuiGrandB, Kind: localipc.QuestionKind, ID: "8"}
	approval := localipc.Pending{TaskID: tuiHuman, Kind: localipc.ApprovalKind, ID: "9"}
	stream, ask := tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, m.Init(), tuiInteractionRoot(first, second, approval)))
	sub := tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	d, other := tuiGroupDetail(first), tuiGroupDetail(second)
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, d))
	card := m.currentInteraction()
	tuiViewContains(t, m, "提问 #"+d.ID, "第 1/3 题", "仅点选", "explanation")
	m.Update(tea.PasteMsg{Content: "ignore"})
	if card.editor.text != "" || strings.Contains(m.interactionText(), "手输") || tuiPress(m, tea.KeyEnter) != nil || card.group.index != 0 {
		t.Fatal("submitted or advanced a missing choice")
	}
	tuiGroupKey(m, 'n')
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeySpace)
	if tuiPress(m, tea.KeyEnter) != nil || card.group.index != 2 {
		t.Fatal("middle step did not remain local")
	}
	const text = "  lines,\n and; punctuation  "
	m.Update(tea.PasteMsg{Content: text})
	if tuiPress(m, tea.KeyEnter) != nil || card.group.index != 0 || m.work != nil {
		t.Fatal("final Enter failed to locate the first missing answer")
	}
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyUp)
	tuiPress(m, tea.KeySpace)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyDown)
	m.Update(tea.PasteMsg{Content: "X"})
	if card.answer(card.question()) != "X" {
		t.Fatal("manual text did not override the selection")
	}
	tuiPress(m, tea.KeyBackspace)
	m.Update(tuiInteractionReply(t, peer, tuiPress(m, tea.KeyRight), other.InteractionParams, other))
	if m.currentInteraction().choice != -1 || m.currentInteraction().group == card.group {
		t.Fatal("distinct groups shared their selection")
	}
	tuiPress(m, tea.KeyLeft)
	tuiPress(m, tea.KeyF6)
	tuiPress(m, tea.KeyF6)
	if m.currentInteraction() != card || card.group.index != 1 || card.answer(card.question()) != " A, B , C; D" {
		t.Fatal("closing the panel lost the ordered selection")
	}
	tuiGroupKey(m, 'p')
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEnter)
	if card.editor.text != text || !strings.Contains(m.interactionHints(), "回复 3 题") {
		t.Fatal("revisiting the final question lost its draft")
	}
	m.treeSync.needed = true
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
		t.Fatal("submitted while the task tree was stale")
	}
	m.treeSync.needed = false
	write := tuiPress(m, tea.KeyEnter)
	if write == nil || tuiPress(m, tea.KeyEnter) != nil || tuiGroupKey(m, 'p') != nil || card.group.index != 2 {
		t.Fatal("final submit was not frozen")
	}
	req := tuiRequest(t, peer, "answer_question")
	want := localipc.QuestionParams{TreeID: tuiTreeA, TaskID: first.TaskID, QuestionID: first.ID, Answers: []localipc.QuestionAnswer{
		{Key: "7.1", Answer: " B "}, {Key: "7.2", Answer: " A, B , C; D"}, {Key: "7.3", Answer: text},
	}}
	if !reflect.DeepEqual(req.Params, want) {
		t.Fatalf("group reply = %+v", req.Params)
	}
	tuiInteractionEvent(t, peer, sub, 10, "interaction.answered", first)
	tuiStep(t, m, stream)
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	tuiStep(t, m, write)
	if m.hasPanel() || len(m.questionGroups) != 1 || m.interactions.cards[0].key.Pending != second || m.interactions.cards[1].key.Pending != approval {
		t.Fatal("late receipt touched another group or opened another decision")
	}
}

func TestCoreTUIQuestionGroupReceiptLock(t *testing.T) {
	ctx := tuiTestContext(t)
	client, peer := tuiInteractionClient(t, ctx)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{TreeID: tuiTreeA}, nil))
	p := localipc.Pending{TaskID: tuiGrandA, Kind: localipc.QuestionKind, ID: "9"}
	_, ask := tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, m.Init(), tuiInteractionRoot(p)))
	tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	d := tuiGroupDetail(p)
	d.Questions = d.Questions[:2]
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, d))
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeySpace)
	write := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, peer, "answer_question")
	tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: "invalid_answer"})
	recheck := tuiStep(t, m, write)
	if m.canEditInteraction(m.currentInteraction()) || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("rejection unlocked without checking the pending item")
	}
	m.Update(tuiInteractionReply(t, peer, recheck, d.InteractionParams, d))
	write = tuiPress(m, tea.KeyEnter)
	second := tuiRequest(t, peer, "answer_question")
	if !reflect.DeepEqual(req.Params, second.Params) || req.RequestID == second.RequestID {
		t.Fatal("explicit retry lost drafts or reused a rejected request")
	}
	tuiSend(t, peer, localipc.Error{RequestID: second.RequestID, Code: "run_unresolved"})
	tuiStep(t, m, write)
	for _, state := range []string{"pending", "unknown", "not_found", "done"} {
		if tuiPress(m, tea.KeyEnter) != nil || m.currentInteraction().group.requestID != second.RequestID || m.canEditInteraction(m.currentInteraction()) {
			t.Fatal("uncertain reply was allowed to retry")
		}
		verify := tuiGroupKey(m, 'r')
		read := tuiRequest(t, peer, localipc.GetCommandReceipt)
		raw, _ := json.Marshal(read.Params)
		var key localipc.GetCommandReceiptParams
		if json.Unmarshal(raw, &key) != nil || key.RequestID != second.RequestID || key.OriginInstance != tuiInstance || key.Method != "answer_question" {
			t.Fatalf("wrong receipt key %s", raw)
		}
		receipt := localipc.CommandReceipt{State: state}
		if state == "done" {
			receipt.Reply = `{"kind":"result","request_id":"` + second.RequestID + `","value":{}}`
		}
		if state == "not_found" {
			tuiSend(t, peer, localipc.Error{RequestID: read.RequestID, Code: "not_found"})
		} else {
			tuiSend(t, peer, localipc.Result{RequestID: read.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
		}
		tuiStep(t, m, verify)
	}
	if m.hasPanel() || len(m.root.Pending) != 0 || len(m.questionGroups) != 0 {
		t.Fatal("verified original receipt did not retire the group")
	}
}

func TestCoreTUIQuestionGroupRestoresOnlyMatchingDraft(t *testing.T) {
	ctx := tuiTestContext(t)
	client, peer := tuiInteractionClient(t, ctx)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{TreeID: tuiTreeA}, nil))
	p := localipc.Pending{TaskID: tuiGrandA, Kind: localipc.QuestionKind, ID: "9"}
	root := tuiInteractionRoot(p)
	d := tuiGroupDetail(p)
	_, ask := tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, m.Init(), root))
	tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, d))
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeySpace)
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "group draft"})
	original := m.currentInteraction().group
	tuiPress(m, tea.KeyEscape)
	m.input.SetValue("/resume " + tuiTreeB)
	other := tuiRoot(tuiTreeB, tuiRun2, "completed", "", 1, 4)
	_ = tuiReplyRoot(t, m, peer, tuiPress(m, tea.KeyEnter), other)
	tuiSubscribe(t, peer, tuiTreeB, 4, 4)
	if strings.Contains(m.View().Content, "group draft") || m.input.Value() != "" {
		t.Fatal("private draft left its tree")
	}
	m.input.SetValue("/resume " + tuiTreeA)
	_, ask = tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, tuiPress(m, tea.KeyEnter), root))
	tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	wrong := d
	wrong.Lineage = append([]localipc.LineageEntry(nil), d.Lineage...)
	wrong.Lineage[2].AdmissionSeq = 6
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, wrong))
	if m.currentInteraction().detail != nil || strings.Contains(m.View().Content, "group draft") || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("a different admission recovered the draft")
	}
	tuiPress(m, tea.KeyF6)
	m.Update(tuiInteractionReply(t, peer, tuiPress(m, tea.KeyF6), d.InteractionParams, d))
	if card := m.currentInteraction(); card.group != original || card.editor.text != "group draft" || !card.group.drafts[1].selected[0] {
		t.Fatal("valid lineage did not restore each answer")
	}
	m.recheckQuestionGroups(false)
	if m.canEditInteraction(m.currentInteraction()) || strings.Contains(m.interactionText(), "group draft") {
		t.Fatal("reconnect reused an unverified group")
	}
	m.Update(tuiInteractionReply(t, peer, m.checkInteraction(), d.InteractionParams, d))
	if m.currentInteraction().group != original || m.currentInteraction().editor.text != "group draft" {
		t.Fatal("same instance lost the verified draft")
	}
	m.recheckQuestionGroups(true)
	if len(m.questionGroups) != 0 || m.currentInteraction().group != nil || m.currentInteraction().editor.text != "" {
		t.Fatal("instance change kept the former draft")
	}
}
