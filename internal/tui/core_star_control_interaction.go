package tui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

var controlConflict = localipc.Error{Code: localipc.CodeWorkflowDecisionConflict}

func (p *starControl) readRoot(ctx context.Context, c *coreclient.Client) (localipc.RootViewSnapshot, error) {
	result, err := c.RootView(ctx, localipc.RootViewParams{Workspace: p.row.Workspace, TreeID: p.row.TreeID})
	if err != nil {
		return localipc.RootViewSnapshot{}, err
	}
	root := result.RootView
	if root.TreeID != p.row.TreeID || root.TreeKind != localipc.TreeKindWorkflow || root.RunID != p.runID() ||
		root.StartSeq != p.star().AdmissionSeq || root.HeadSeq < p.snapshot.HeadSeq || root.ArchivedAt != "" ||
		(root.State == "running") != p.active() {
		return localipc.RootViewSnapshot{}, controlConflict
	}
	return root, nil
}

func (p *starControl) interactions(m *coreModel) tea.Cmd {
	if !p.active() || !m.client.Negotiated().Allows(localipc.GetInteraction) {
		p.note = "当前没有可核实的活动审批或提问"
		return nil
	}
	p.show("interaction")
	return p.fetchCard(nil)
}

// A root read is scoped to the graph's workspace. A graph delta alone cannot
// identify an ordinary approval, a strict acceptance request or a question.
func (p *starControl) fetchCard(want *localipc.Pending) tea.Cmd {
	if p.card != nil && p.card.key.Kind == localipc.QuestionKind {
		if p.answers == nil {
			p.answers = make(map[localipc.Pending]*coreInteractionCard)
		}
		p.answers[p.card.key.Pending] = p.card
	}
	p.card, p.gate, p.editor, p.preview = nil, nil, nil, nil
	p.input, p.scroll = 0, 0
	frozen := *p
	return p.query("读取当前轮待处理项", func(ctx context.Context, c *coreclient.Client) starControlReadMsg {
		root, err := frozen.readRoot(ctx, c)
		if err != nil {
			return starControlReadMsg{err: err}
		}
		list := root.Pending
		if want == nil && len(list) == 0 {
			return starControlReadMsg{apply: func(m *coreModel, p *starControl) tea.Cmd {
				p.note = "本轮暂无待处理项"
				return nil
			}}
		}
		i := 0
		if want != nil {
			list = frozen.pending
			i = slices.Index(list, *want)
			if i < 0 {
				return starControlReadMsg{err: controlConflict}
			}
		} else {
			i = slices.IndexFunc(list, func(item localipc.Pending) bool {
				return item.TaskID == frozen.selected.TaskID && (frozen.selected.InteractionID == "" || item.ID == frozen.selected.InteractionID)
			})
			if i < 0 && frozen.selected.Status == workflow.NodeWaiting && frozen.selected.InteractionID != "" {
				return starControlReadMsg{err: localipc.Error{Code: localipc.CodeInteractionNotPending}}
			}
			i = max(i, 0)
		}
		card, gate, err := frozen.readCard(ctx, c, root, list[i])
		return starControlReadMsg{err: err, apply: func(m *coreModel, p *starControl) tea.Cmd {
			if saved := p.answers[list[i]]; saved != nil && reflect.DeepEqual(saved.detail, card.detail) {
				card = saved
			}
			p.pending, p.index, p.card, p.gate = list, i, card, gate
			return nil
		}}
	})
}

func (p *starControl) readCard(ctx context.Context, c *coreclient.Client, root localipc.RootViewSnapshot, item localipc.Pending) (*coreInteractionCard, *localipc.WorkflowNode, error) {
	if !slices.Contains(root.Pending, item) {
		return nil, nil, localipc.Error{Code: localipc.CodeInteractionNotPending}
	}
	turn := coreRunView{RunParams: localipc.RunParams{TreeID: root.TreeID, RunID: root.RunID}}
	card := &coreInteractionCard{key: coreInteractionKey{turn, item}, coreAnswerDraft: &coreAnswerDraft{choice: -1, chosen: -1}}
	result, err := c.GetInteraction(ctx, card.key.params())
	if err != nil {
		return nil, nil, err
	}
	d := result.Interaction
	// Reuse the task-path and form checks against this read only. The Agent
	// may be attached to a different tree or time slice.
	isolated := coreModel{root: root, questionGroups: make(map[coreQuestionGroupKey]*coreQuestionGroup)}
	isolated.tasks.reindex(root.TreeState)
	isolated.tasks.admitted = map[int64]string{root.StartSeq: root.TreeID}
	flight := p.node(p.state().InFlight)
	if flight != nil && flight.TaskID != root.TreeID {
		isolated.tasks.admitted[flight.AdmissionSeq] = flight.TaskID
	}
	req, err := strconv.ParseInt(item.ID, 10, 64)
	if err != nil || req > root.HeadSeq || req <= root.StartSeq || !isolated.matchesInteraction(card, d) ||
		item.Kind == localipc.QuestionKind && !isolated.bindQuestions(card, d, p.snapshot.InstanceID) {
		return nil, nil, controlConflict
	}
	card.detail, card.lineage = &d, d.Lineage
	if flight != nil && flight.Status == workflow.NodeWaiting && item.TaskID == root.TreeID {
		if !p.matchesGate(flight, d, c.Negotiated().Supports(localipc.GroupMedia)) {
			return nil, nil, controlConflict
		}
		return card, flight, nil
	}
	if len(d.Media) > 0 {
		return nil, nil, controlConflict
	}
	return card, nil, nil
}

func (p *starControl) matchesGate(gate *localipc.WorkflowNode, d localipc.InteractionDetail, media bool) bool {
	def, _ := p.graph().Node(gate.NodeID)
	if def.Kind != workflow.HumanGate || gate.NodeID != p.state().InFlight || gate.Status != workflow.NodeWaiting ||
		gate.TaskID != p.row.TreeID || gate.RunID != p.runID() || gate.AdmissionSeq != p.star().AdmissionSeq ||
		d.Kind != localipc.ApprovalKind || d.TaskID != gate.TaskID || d.ID != gate.InteractionID ||
		d.Effects == nil || *d.Effects != 0 || len(def.Inputs) != len(gate.Inputs) {
		return false
	}
	inputs := slices.Clone(gate.Inputs)
	slices.SortFunc(inputs, func(a, b workflow.Input) int { return strings.Compare(a.InputPort, b.InputPort) })
	approvalSeq, _ := strconv.ParseInt(gate.InteractionID, 10, 64)
	count := 0
	for i, in := range inputs {
		producer := p.node(in.NodeID)
		out := workflow.Output{PortID: in.OutputPort, Modality: in.Modality, TypeID: in.TypeID, Bytes: in.Bytes, SHA256: in.SHA256}
		if producer == nil || !producer.Valid || producer.OutputAttemptNo != in.AttemptNo || !slices.Contains(producer.Outputs, out) ||
			i > 0 && inputs[i-1].InputPort == in.InputPort || !slices.ContainsFunc(p.graph().Edges, func(e workflow.Edge) bool {
			return e.Kind == workflow.Artifact && e.To == gate.NodeID && e.From == in.NodeID && e.InputPort == in.InputPort && e.OutputPort == in.OutputPort
		}) {
			return false
		}
		if in.Modality == agentprofile.Text {
			continue
		}
		source, _ := p.graph().Node(in.NodeID)
		if approvalSeq > p.snapshot.StateSeq || producer.AdmissionSeq <= 0 || producer.AdmissionSeq >= approvalSeq ||
			source.Kind != workflow.Planet && source.Kind != workflow.Star ||
			!slices.Contains(def.Inputs, workflow.Port{PortID: in.InputPort, TypeID: in.TypeID, Modality: in.Modality}) ||
			!slices.Contains(source.Outputs, workflow.Port{PortID: in.OutputPort, TypeID: in.TypeID, Modality: in.Modality}) ||
			source.Kind == workflow.Planet && (producer.Status != workflow.NodeCompleted || producer.AttemptNo != in.AttemptNo ||
				producer.RunID == "" || producer.TaskID == "" || producer.TaskID == gate.TaskID) {
			return false
		}
		if !media {
			continue
		}
		if count >= len(d.Media) {
			return false
		}
		ref := d.Media[count]
		if ref.TreeID != p.row.TreeID || p.row.WorkspaceKey != "" && ref.WorkspaceKey != p.row.WorkspaceKey ||
			ref.SHA256 != in.SHA256 || ref.Bytes != in.Bytes || (in.Modality == agentprofile.Video) != ref.IsVideo() {
			return false
		}
		count++
	}
	return count == len(d.Media)
}

func (p *starControl) feedbackKey() controlDraftKey {
	key := p.draftKey()
	key.run, key.pending, key.node = p.runID(), p.gate.InteractionID, p.gate.NodeID
	data, _ := json.Marshal([]any{p.card.detail, p.gate.Inputs})
	key.evidence = sha256.Sum256(data)
	return key
}

func (p *starControl) gateParams() localipc.CheckpointParams {
	return localipc.CheckpointParams{Workspace: p.row.Workspace, TreeID: p.row.TreeID, RunID: p.runID(), GateID: p.gate.NodeID, ApprovalID: p.gate.InteractionID}
}

func (p *starControl) previewInput(offset int, entry string) tea.Cmd {
	params := p.gateParams()
	params.Input = new(p.gate.Inputs[p.input])
	params.Offset, params.EntryID = offset, entry
	return p.query("核实待审产物和文件差异", func(ctx context.Context, c *coreclient.Client) starControlReadMsg {
		v, err := readStarGatePreview(ctx, c, params)
		return starControlReadMsg{err: err, apply: func(m *coreModel, p *starControl) tea.Cmd {
			p.preview, p.scroll, p.focus = &v, 0, 0
			return nil
		}}
	})
}

func readStarGatePreview(ctx context.Context, c *coreclient.Client, params localipc.CheckpointParams) (localipc.CheckpointReply, error) {
	result, err := c.WorkflowGatePreview(ctx, params)
	v := result.Checkpoint
	if err == nil && (v.Input == nil || *v.Input != *params.Input || v.Diff == nil || v.Diff.Offset != params.Offset ||
		v.GateID != params.GateID || v.ApprovalID != params.ApprovalID || v.TreeID != params.TreeID || v.RunID != params.RunID ||
		v.Text != nil && fmt.Sprintf("%x", sha256.Sum256([]byte(*v.Text))) != v.Input.SHA256) {
		err = controlConflict
	}
	return v, err
}

func (p *starControl) approve(m *coreModel) {
	card := p.card
	if card.choice < 0 {
		p.note = "请先选择允许本次或拒绝"
		return
	}
	decision, label := driver.Allow, "允许本次"
	if card.choice == 1 {
		decision, label = driver.Deny, "拒绝"
	}
	r := controlReview{label: label + " · " + interactionName(card.key.Pending)}
	if p.gate != nil {
		params := p.gateParams()
		params.Decision = decision
		if decision == driver.Deny {
			r.draft = p.feedbackKey()
			params.Feedback = m.stars.controls.draft(r.draft).text
			if params.Feedback != "" {
				if !controlText(params.Feedback, 8<<10) {
					p.note = "核对返工意见，不能含凭据或仅有空白"
					return
				}
				r.detail = append(r.detail, "返工意见", params.Feedback)
			} else {
				r.detail = append(r.detail, "不附返工意见")
			}
		}
		r.params = params
	} else {
		r.params = localipc.ApprovalParams{TreeID: p.row.TreeID, TaskID: card.key.TaskID, ApprovalID: card.key.ID, Decision: string(decision)}
	}
	p.confirm(r)
}

func (p *starControl) answer() {
	card := p.card
	params := localipc.QuestionParams{TreeID: p.row.TreeID, TaskID: card.key.TaskID, QuestionID: card.key.ID}
	r := controlReview{label: "提交回答 · " + interactionName(card.key.Pending)}
	if !driver.ValidQuestionAnswer(card.answer(card.question())) {
		p.note = "请选择或填写有效答案（最多 8192 字节）"
		return
	}
	if group := card.group; group != nil {
		if group.index+1 < len(group.drafts) {
			card.showQuestion(group.index + 1)
			p.scroll = 0
			return
		}
		for i, q := range card.detail.Questions {
			text := group.drafts[i].answer(q)
			if !driver.ValidQuestionAnswer(text) || starSensitive(text) {
				card.showQuestion(i)
				p.note = "核对答案和敏感内容"
				return
			}
			params.Answers = append(params.Answers, localipc.QuestionAnswer{Key: q.Key, Answer: text})
			r.detail = append(r.detail, q.Question, text)
		}
	} else {
		params.Answer = card.answer(card.question())
		if starSensitive(params.Answer) {
			p.note = "请移除疑似凭据"
			return
		}
		r.detail = []string{card.question().Question, params.Answer}
	}
	r.params = params
	p.confirm(r)
}

func (p *starControl) verifyInteraction(ctx context.Context, c *coreclient.Client, root localipc.RootViewSnapshot) error {
	card, gate, err := p.readCard(ctx, c, root, p.card.key.Pending)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(card.detail, p.card.detail) || !reflect.DeepEqual(gate, p.gate) {
		return controlConflict
	}
	return nil
}
