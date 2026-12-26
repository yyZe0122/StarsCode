package tui

import (
	"context"
	"reflect"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreInteractionKey struct {
	turn coreRunView
	localipc.Pending
}

func (k coreInteractionKey) params() localipc.InteractionParams {
	return localipc.InteractionParams{TreeID: k.turn.TreeID, TaskID: k.TaskID, Kind: k.Kind, ID: k.ID}
}

type coreInteractionCard struct {
	key     coreInteractionKey
	lineage []localipc.LineageEntry
	detail  *localipc.InteractionDetail
	*coreAnswerDraft
	group     *coreQuestionGroup
	notice    string
	submitted bool
	unknown   bool
}

type coreAnswerDraft struct {
	editor   coreAnswerEditor
	selected []bool
	choice   int
	chosen   int
	scroll   int
}

type coreQuestionGroupKey struct {
	instance, run string
	localipc.InteractionParams
}

type coreQuestionGroup struct {
	key       coreQuestionGroupKey
	detail    localipc.InteractionDetail
	drafts    []coreAnswerDraft
	index     int
	requestID string // While delivery is unknown, only a receipt lookup is allowed.
}

func (c *coreInteractionCard) question() localipc.InteractionQuestion {
	if c.group != nil {
		return c.detail.Questions[c.group.index]
	}
	return c.detail.QuestionAt(0)
}

// On another connection the pending list alone does not authorize reuse
// of a draft. Wait for a matching detail, including its entire lineage.
func (m *coreModel) recheckQuestionGroups(instanceChanged bool) {
	if instanceChanged {
		clear(m.questionGroups)
	}
	for _, card := range m.interactions.cards {
		if card.group == nil && (!instanceChanged || m.root.TreeKind == localipc.TreeKindWorkflow) {
			continue
		}
		card.detail, card.notice = nil, ""
		if instanceChanged {
			*card = coreInteractionCard{key: card.key, coreAnswerDraft: &coreAnswerDraft{choice: -1, chosen: -1}}
		}
	}
}

func (c *coreInteractionCard) showQuestion(index int) {
	c.group.index = index
	c.coreAnswerDraft = &c.group.drafts[index]
	c.notice = ""
}

func (m *coreModel) bindQuestions(card *coreInteractionCard, d localipc.InteractionDetail, instance string) bool {
	key := coreQuestionGroupKey{instance, d.RunID, d.InteractionParams}
	group := m.questionGroups[key]
	if group != nil && !reflect.DeepEqual(group.detail, d) {
		return false
	}
	if len(d.Questions) == 0 {
		card.choice = 0
		if d.ChoiceOnly {
			card.choice = -1
		}
		card.selected = make([]bool, len(d.Options))
		return true
	}
	if group == nil {
		group = &coreQuestionGroup{key: key, detail: d, drafts: make([]coreAnswerDraft, len(d.Questions))}
		for i, q := range d.Questions {
			draft := &group.drafts[i]
			draft.selected = make([]bool, len(q.Options))
			draft.chosen = -1
			if len(q.Options) != 0 && !q.Multiple {
				draft.choice = -1
			}
		}
		m.questionGroups[key] = group
	}
	card.group = group
	card.showQuestion(group.index)
	return true
}

type coreInteractionQueue struct {
	turn    coreRunView
	cards   []*coreInteractionCard
	focus   int
	hidden  bool
	expired map[localipc.Pending]bool
	query   *coreInteractionQuery
}

func (q *coreInteractionQueue) index(p localipc.Pending) int {
	return slices.IndexFunc(q.cards, func(c *coreInteractionCard) bool { return c.key.Pending == p })
}

func (m *coreModel) replacePending(pending []localipc.Pending) {
	q := &m.interactions
	if turn := m.turnView(); q.turn != turn {
		m.stopInteractionQuery()
		*q = coreInteractionQueue{turn: turn, hidden: q.hidden}
		if m.panelMode == coreInteractionPanel {
			m.panelMode = coreNoPanel
		}
	}
	if len(q.expired) != 0 {
		pending = slices.DeleteFunc(slices.Clone(pending), func(p localipc.Pending) bool { return q.expired[p] })
	}
	m.root.Pending = pending
	m.tasks.pending = make(map[string]localipc.Pending, len(pending))
	prior, focus := q.cards, q.focus
	byPending := make(map[localipc.Pending]*coreInteractionCard, len(prior))
	for _, card := range prior {
		byPending[card.key.Pending] = card
		if card.group != nil && m.root.State != "run_unresolved" && m.root.State != "not_found" && !slices.Contains(pending, card.key.Pending) {
			delete(m.questionGroups, card.group.key)
		}
	}
	q.cards = make([]*coreInteractionCard, 0, len(pending))
	for _, p := range pending {
		m.tasks.pending[p.TaskID] = p
		card := byPending[p]
		if card == nil {
			card = &coreInteractionCard{key: coreInteractionKey{q.turn, p}, coreAnswerDraft: &coreAnswerDraft{choice: -1, chosen: -1}}
		}
		q.cards = append(q.cards, card)
	}
	q.focus = 0
	if len(prior) != 0 && prior[focus].group != nil && q.index(prior[focus].key.Pending) < 0 && m.panelMode == coreInteractionPanel {
		// A second Enter must not switch from a completed group into approval.
		m.closePanel()
	}
	if len(q.cards) == 0 {
		if m.panelMode == coreInteractionPanel {
			m.panelMode = coreNoPanel
		}
		return
	}
	if len(prior) != 0 {
		// Prefer the old focus, then a surviving successor, then a predecessor.
		for _, old := range prior[focus:] {
			if i := q.index(old.key.Pending); i >= 0 {
				q.focus = i
				return
			}
		}
		for i := focus - 1; i >= 0; i-- {
			if next := q.index(prior[i].key.Pending); next >= 0 {
				q.focus = next
				return
			}
		}
	} else if m.supportsInteractions() && !q.hidden && !m.hasPanel() && m.input.Value() == "" && m.confirm.gen == 0 {
		m.panelMode = coreInteractionPanel
	}
}

func (m *coreModel) removePending(match func(localipc.Pending) bool) {
	if slices.ContainsFunc(m.root.Pending, match) {
		m.replacePending(slices.DeleteFunc(slices.Clone(m.root.Pending), match))
	}
}

func (m *coreModel) requestInteraction(p localipc.Pending, lineage []localipc.LineageEntry) bool {
	q := &m.interactions
	if m.root.State != "running" || q.expired[p] || q.index(p) >= 0 || m.inCancelledScope(p.TaskID) {
		return false
	}
	m.replacePending(append(m.root.Pending, p))
	q.cards[len(q.cards)-1].lineage = lineage
	return !m.setNodeState(p.TaskID, "waiting")
}

func (m *coreModel) expireInteraction(p localipc.Pending) {
	if m.interactions.expired == nil {
		m.interactions.expired = make(map[localipc.Pending]bool)
	}
	// A root_view started before the rejection can still include the item.
	m.interactions.expired[p] = true
	m.removePending(func(item localipc.Pending) bool { return item == p })
	m.notice = m.ui().text("该项已失效", "This item has expired.")
}

func (m *coreModel) supportsInteractions() bool {
	return !m.agentStarControls() && slices.Contains(m.client.Negotiated().Capabilities, localipc.GroupCore)
}

func (m *coreModel) currentInteraction() *coreInteractionCard {
	if m.panelMode == coreInteractionPanel {
		return m.interactions.cards[m.interactions.focus]
	}
	return nil
}

const coreInteractionsUnsupported = "unsupported_command · 未协商 core 能力组"

func (m *coreModel) toggleInteractions() tea.Cmd {
	q := &m.interactions
	switch {
	case m.agentStarControls():
		return m.openAgentStarControl(true)
	case m.panelMode == coreInteractionPanel:
		m.closePanel()
		return nil
	case !m.supportsInteractions():
		m.notice = m.ui().unsupported()
	case len(q.cards) == 0:
		m.notice = m.ui().text("暂无待处理项", "No pending items")
	default:
		m.setPanel(coreInteractionPanel)
		q.hidden = false
		q.cards[q.focus].retryDetail()
	}
	m.refresh(false)
	return nil
}

func (c *coreInteractionCard) retryDetail() {
	if c.detail == nil && !c.unknown {
		c.notice = ""
	}
}

type coreInteractionQuery struct {
	card     *coreInteractionCard
	instance string
	stop     context.CancelFunc
}

type coreInteractionReply struct {
	query  *coreInteractionQuery
	detail localipc.InteractionDetail
	err    error
}

func (m *coreModel) stopInteractionQuery() {
	q := &m.interactions
	if q.query != nil {
		q.query.stop()
		q.query = nil
	}
}

func (m *coreModel) checkInteraction() tea.Cmd {
	q, card := &m.interactions, m.currentInteraction()
	if card == nil || m.phase != coreReady || m.root.State != "running" {
		m.stopInteractionQuery()
		return nil
	}
	if q.query != nil && q.query.card != card {
		m.stopInteractionQuery()
	}
	if q.query != nil || card.detail != nil || card.notice != "" || card.submitted || card.unknown ||
		!m.supportsInteractions() || len(m.interactionPath(card.key.TaskID)) == 0 {
		return nil
	}
	ctx, stop := context.WithCancel(m.ctx)
	client, stream, params := m.client, m.stream, card.key.params()
	query := &coreInteractionQuery{card: card, instance: client.Negotiated().InstanceID, stop: stop}
	q.query = query
	return func() tea.Msg {
		defer stop()
		if stream != nil {
			// Open the detail on the same stream after subscribe has been sent.
			select {
			case <-stream.subscribed:
			case <-ctx.Done():
				return coreInteractionReply{query: query, err: ctx.Err()}
			}
		}
		result, err := client.GetInteraction(ctx, params)
		return coreInteractionReply{query, result.Interaction, err}
	}
}

func (m *coreModel) applyInteractionReply(msg coreInteractionReply) {
	q, card := &m.interactions, msg.query.card
	if card.key.turn != m.turnView() {
		return
	}
	code := coreErrorCode(msg.err)
	if code == "interaction_not_pending" && msg.query.instance == m.client.Negotiated().InstanceID {
		// A negative reply can retire its own card after focus has moved.
		if i := q.index(card.key.Pending); i >= 0 && q.cards[i] == card {
			m.expireInteraction(card.key.Pending)
			m.refresh(false)
		}
		return
	}
	if msg.query != q.query || card != m.currentInteraction() || msg.query.instance != m.client.Negotiated().InstanceID {
		return
	}
	m.stopInteractionQuery()
	m.motion.openPanel()
	switch {
	case code == "run_unresolved":
		m.interactionUnknown(card)
	case msg.err != nil:
		card.notice = msg.err.Error()
	case !m.matchesInteraction(card, msg.detail) || card.key.Kind == localipc.QuestionKind && !m.bindQuestions(card, msg.detail, msg.query.instance):
		card.notice = m.ui().text("交互详情与当前待处理项的身份或任务路径不符", "Details do not match the pending item or task path.")
	default:
		card.detail, card.lineage = &msg.detail, msg.detail.Lineage
	}
	m.refresh(false)
}

func (m *coreModel) interactionPath(taskID string) []string {
	var path []string
	for id := taskID; id != ""; id = m.tasks.parent(m.root.TreeState, id) {
		path = append(path, id)
		if id == m.root.TreeID {
			slices.Reverse(path)
			return path
		}
	}
	return nil
}

func (m *coreModel) matchesInteraction(card *coreInteractionCard, detail localipc.InteractionDetail) bool {
	if detail.InteractionParams != card.key.params() || detail.RunID != card.key.turn.RunID ||
		(len(card.lineage) != 0 && !slices.Equal(card.lineage, detail.Lineage)) {
		return false
	}
	path := m.interactionPath(card.key.TaskID)
	if len(path) == 0 || len(detail.Lineage) != len(path) || detail.Lineage[0].AdmissionSeq != m.root.StartSeq {
		return false
	}
	requestSeq, _ := strconv.ParseInt(card.key.ID, 10, 64)
	var prev int64
	for i, entry := range detail.Lineage {
		if entry.TaskID != path[i] || entry.AdmissionSeq <= prev || entry.AdmissionSeq > m.root.HeadSeq ||
			(requestSeq > 0 && entry.AdmissionSeq >= requestSeq) {
			return false
		}
		// root_view carries task IDs and edges. Compare invocation sequences
		// wherever the live stream has also supplied their admissions.
		for seq, id := range m.tasks.admitted {
			if (id == entry.TaskID) != (seq == entry.AdmissionSeq) {
				return false
			}
		}
		prev = entry.AdmissionSeq
	}
	return true
}
