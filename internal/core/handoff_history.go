package core

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// Keep only committed root input references and the existing bounded root
// reply projection. The value array also isolates tentative replay copies.
type handoffHistory struct {
	first        inputRecord
	recent       [16]handoffTurn // newest first
	count        int
	image, video bool
}

type handoffTurn struct {
	input  inputRecord
	steers []string // applied steer IDs, in delivery order
	end    int64
	reply  localipc.RootReply
}

func (h *handoffHistory) start(row startRecord) {
	if row.WorkflowAttempt != nil {
		return
	}
	var in inputRecord
	if row.Input != nil {
		// Never retain the admission body, expanded prompt or a prior handoff.
		in = *row.Input
		in.body = nil
	}
	if h.count == 0 {
		h.first = in
	}
	copy(h.recent[1:], h.recent[:])
	h.recent[0] = handoffTurn{input: in}
	h.count++
	for _, ref := range row.inputMedia() {
		if ref.IsVideo() {
			h.video = true
		} else {
			h.image = true
		}
	}
}

func (h *handoffHistory) finish(view localipc.TreeView, row finishRecord) {
	if h.count == 0 {
		return
	}
	h.image = h.image || row.Media != nil
	h.recent[0].end = view.Seq
	for _, text := range view.PartialText {
		if text.TaskID == view.TreeID {
			h.recent[0].reply = localipc.RootReply{Text: text.Text, Truncated: text.Truncated}
			break
		}
	}
}

func handoffExcerpt(text string, limit int, marker string) string {
	if len(text) <= limit {
		return text
	}
	end := limit - len(marker)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + marker
}

// Quote each history line so even a pasted role heading or request delimiter
// stays inside its original message. Check secrets before taking any excerpt.
func handoffQuote(text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return "> " + strings.ReplaceAll(text, "\n", "\n> ")
}

func (r sharedReader) handoffInput(seq int64) (string, error) {
	src := r.s.shared.sources[seq]
	if src.kind != "input" && src.kind != "steer" {
		return r.lang.Text("[输入已隐去]", "[input withheld]"), nil
	}
	text, _, err := r.read(src)
	if err != nil {
		return "", err
	}
	if text == "" {
		return r.lang.Text("[输入已隐去]", "[input withheld]"), nil
	}
	return handoffQuote(handoffExcerpt(text, driver.MaxHandoffBytes, inputCutFor(r.lang))), nil
}

const replyCut = "\n[Reply excerpt truncated]"

func inputCutFor(lang promptlang.Language) string {
	return lang.Text("\n[输入已截断]", "\n[Input truncated]")
}

func replyCutFor(lang promptlang.Language) string {
	return lang.Text("\n[回复摘录已截断]", replyCut)
}

func (r sharedReader) handoffReply(turn handoffTurn) (string, error) {
	reply := turn.reply
	if reply.Text == "" {
		return r.lang.Text("（无可见回复）", "(no visible reply)"), nil
	}
	withheld := r.lang.Text("[回复已隐去]", "[reply withheld]")
	if r.s.rootProfile == (profileRecord{}) {
		// A restricted run has no reply source. Never fall back to the
		// visible projection when the source or its full text is unavailable.
		src := r.s.shared.sources[turn.end]
		if src.kind != "reply" {
			return withheld, nil
		}
		text, _, err := r.read(src)
		if err != nil {
			return "", err
		}
		if text == "" {
			return withheld, nil
		}
		reply.Text = text
	} else {
		// Frozen roles have no shared sources.
		for _, id := range turn.steers {
			if r.s.steers[id].Input.State == inputWithheld {
				return withheld, nil
			}
		}
		if turn.input.State == inputWithheld || r.c.shouldWithholdInput(reply.Text) {
			return withheld, nil
		}
	}
	text := handoffQuote(reply.Text)
	if reply.Truncated {
		text += replyCutFor(r.lang)
	}
	return text, nil
}

func (r sharedReader) handoffTurnInput(turn handoffTurn) (string, error) {
	text := r.lang.Text("[未记录输入]", "[input not recorded]")
	switch turn.input.State {
	case inputWithheld:
		text = r.lang.Text("[输入已隐去]", "[input withheld]")
	case inputRecorded:
		var err error
		text, err = r.handoffInput(turn.input.Ref.AdmissionSeq)
		if err != nil {
			return "", err
		}
	}
	var body strings.Builder
	body.WriteString(text)
	for _, id := range turn.steers {
		if body.Len() >= driver.MaxHandoffBytes {
			break
		}
		// The shared source is the delivery event, not the queued input.
		part, err := r.handoffInput(r.s.steers[id].updated)
		if err != nil {
			return "", err
		}
		body.WriteString(r.lang.Text("\n用户：\n", "\nUser:\n"))
		body.WriteString(part)
	}
	return body.String(), nil
}

func (c *Core) handoffDraft(s *treeState, lang promptlang.Language, permission driver.Permission, includeInput bool) (string, error) {
	h := &s.handoffHistory
	latest := h.recent[0]
	header := fmt.Sprintf(lang.Text("上轮状态：%s\n", "Previous turn status: %s\n"), s.runs[s.lastRun])
	r := sharedReader{c, c.life, s, permission, make(map[string]bool), lang}
	replyCut := replyCutFor(lang)
	reply, err := r.handoffReply(latest)
	if err != nil {
		return "", err
	}
	if !includeInput {
		model := handoffExcerpt(s.calls[s.view.TreeID].selection.Model, 1024, lang.Text(" [已截断]", " [truncated]"))
		header += lang.Text("上轮模型：", "Previous turn model: ") + model + "\n"
		return header + lang.Text("\n可见回复摘录：\n", "\nVisible reply excerpt:\n") + handoffExcerpt(reply, 4<<10, replyCut), nil
	}

	first := handoffTurn{input: h.first}
	if h.count <= len(h.recent) {
		first = h.recent[h.count-1]
	}
	goal, err := r.handoffTurnInput(first)
	if err != nil {
		return "", err
	}
	header += lang.Text("\n用户的首条消息：\n", "\nInitial user message:\n")
	budget := driver.MaxHandoffBytes - len(s.handoffMediaNotice(lang)) - len(header)
	inputCut := inputCutFor(lang)
	userLabel := lang.Text("\n用户：\n", "\nUser:\n")
	replyLabel := lang.Text("\n助手：\n", "\nAssistant:\n")
	// Keep both sides of an exchange, giving unused space to the longer side.
	handoffPair := func(user, reply string, budget int) string {
		budget -= len(replyLabel)
		user = handoffExcerpt(user, max(budget/2, budget-len(reply)), inputCut)
		return user + replyLabel + handoffExcerpt(reply, budget-len(user), replyCut)
	}
	if h.count == 1 {
		return header + handoffPair(goal, reply, budget), nil
	}

	// Prioritize the goal and latest exchange. Then prepend older exchanges
	// until the excerpt fills, or rejoin the goal with its original reply.
	gap := lang.Text("\n[已省略较早的消息]\n", "\n[Earlier messages omitted]\n")
	budget -= len(gap)
	user, err := r.handoffTurnInput(latest)
	if err != nil {
		return "", err
	}
	user = userLabel + user
	goal = handoffExcerpt(goal, max(budget/4, budget-len(user)-len(replyLabel)-len(reply)), inputCut)
	budget -= len(goal)
	tail := handoffPair(user, reply, budget)
	for i := 1; i < min(h.count, len(h.recent)); i++ {
		remaining := budget - len(tail)
		turn := h.recent[i]
		if i != h.count-1 && remaining < 128 { // Leave room for both labels, excerpts and markers.
			break
		}
		reply, err := r.handoffReply(turn)
		if err != nil {
			return "", err
		}
		if i == h.count-1 {
			available := remaining + len(gap) - len(replyLabel)
			if available >= len(reply) || available >= len(replyCut)+utf8.UTFMax {
				return header + goal + replyLabel + handoffExcerpt(reply, available, replyCut) + tail, nil
			}
			break
		}
		user, err := r.handoffTurnInput(turn)
		if err != nil {
			return "", err
		}
		tail = handoffPair(userLabel+user, reply, remaining) + tail
	}
	return header + goal + gap + tail, nil
}
