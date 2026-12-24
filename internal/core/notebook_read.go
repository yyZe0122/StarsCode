package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Offset counts visible UTF-8 fragments, including multiple fragments of
// the same item. An omitted next_offset means that the last item is complete.
type notebookPage struct {
	Section    string         `json:"section"`
	Version    int64          `json:"version"`
	Items      []notebookItem `json:"items"`
	NextOffset int            `json:"next_offset,omitempty"`
	through    int64          // last complete item on this particular page
}

type notebookItem struct {
	Seq     int64  `json:"seq"`
	Kind    string `json:"kind"`
	Author  string `json:"author"`
	Text    string `json:"text"`
	Version int64  `json:"version"`
}

type notebookReader struct {
	sharedReader
	target    notebookTarget
	visible   map[workflowArtifactKey]bool // filtered during this walk, never inferred from a receipt
	copies    map[session.TreeArtifactRef]workflowArtifactCopy
	rendering bool
}

func (c *Core) notebookReader(ctx context.Context, s *treeState) notebookReader {
	q := notebookReader{
		sharedReader: sharedReader{c, ctx, s, s.selection.Permission, make(map[string]bool), s.promptLanguage},
		target:       s.notebookTarget(), visible: make(map[workflowArtifactKey]bool),
	}
	if s.workflow != nil {
		q.copies = make(map[session.TreeArtifactRef]workflowArtifactCopy)
	}
	return q
}

func (q notebookReader) restrictedRun(id string) (bool, error) {
	if q.s.conversation.hidden[id] != 0 {
		return true, nil
	}
	run := q.s.notebook.runs[id].dependencies
	if q.s.allowsShared() {
		run = q.s.shared.runs[id]
	}
	return q.restricts(id, run)
}

// A thread may have seen material without acknowledging it. Such a source
// constrains derivatives but never authorizes recovery of the source itself.
// Recheck the complete originals against today's credential filter.
func (q notebookReader) safeBasis(before int64) (bool, error) {
	s := q.s
	for _, id := range s.notebook.order {
		run := s.notebook.runs[id]
		if run.start >= before {
			break
		}
		if run.owner.backend == q.target.backend {
			if blocked, err := q.restrictedRun(id); err != nil || blocked {
				return false, err
			}
		}
	}
	for _, seq := range s.shared.order {
		if seq >= before {
			break
		}
		src := s.shared.sources[seq]
		if !s.notebookDependency(src, q.target.backend) {
			continue
		}
		if src.withdrawn || src.requires&^q.permission != 0 {
			return false, nil
		}
		for part := 1; part <= src.partCount(); part++ {
			if s.sharedState(src, int64(part), s.selection) == "excluded" {
				return false, nil
			}
		}
		if blocked, err := q.restrictedRun(src.run); err != nil || blocked {
			return false, err
		}
		if src.kind == "reply" && !src.corrected {
			if safe, err := q.safeReply(s.sharedView(src)); err != nil || !safe {
				return false, err
			}
		} else if src.ref.Bytes > 0 && (src.corrected || src.kind != "input" && src.kind != "steer") {
			text, err := q.c.log.ReadTreeInput(q.ctx, src.ref)
			if err != nil {
				return false, errStorage
			}
			if !q.c.safeSharedText(text) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (q notebookReader) entry(section string) (notebookItem, error) {
	s := q.s
	entry, ok := s.notebook.entries[notebookKey{q.target, section}]
	if !ok {
		return notebookItem{}, nil
	}
	superseded, allowed := entry.access(s)
	if !allowed {
		return notebookItem{}, nil
	}
	if safe, err := q.safeBasis(entry.ref.AdmissionSeq); err != nil || !safe {
		return notebookItem{}, err
	}
	text, err := q.c.log.ReadTreeInput(q.ctx, entry.ref)
	if err != nil {
		return notebookItem{}, errStorage
	}
	if !q.c.safeSharedText(text) {
		return notebookItem{}, nil
	}
	if superseded {
		// Keep the real CAS version, but never return the retired body.
		return notebookItem{Version: entry.version}, nil
	}
	return notebookItem{entry.ref.AdmissionSeq, section, "model", text, entry.version}, nil
}

func (q notebookReader) known(src sharedSource, part int64) bool {
	s := q.s
	if src.withdrawn || src.requires&^q.permission != 0 || s.conversation.hidden[src.run] != 0 {
		return false
	}
	run := s.notebook.runs[src.run]
	if !s.allowsShared() {
		if run.owner != q.target {
			return false
		}
		if src.run == s.active || s.runs[src.run] == completed || s.handoffs[src.run].appliedSeq > 0 || src.kind == "steer" {
			return true
		}
		return src.kind == "input" && run.dependencies.received && s.supplementRecipient() &&
			s.firstRoot.CheckPermissionCeiling(s.selection) == nil
	}
	state := s.sharedState(src, part, s.selection)
	if state == "excluded" {
		return false
	}
	// sharedReader.readable intentionally excludes the live turn. Only
	// this owner's original request and applied steering are live inputs.
	own := run.owner == q.target && src.version == src.seq && (src.kind == "input" || src.kind == "steer")
	if src.run == s.active {
		return own
	}
	return state == "known" && q.readable(src) && (own || s.notebook.known[notebookReceipt{q.target, src.reference(part)}])
}

// Select authorized parts only after checking the original in full. Keep
// authorship separate even when a user confirms a historical statement.
func (q notebookReader) source(src sharedSource, visit func(notebookItem) bool) (bool, error) {
	count, known := src.partCount(), 0
	for i := 1; i <= count; i++ {
		if q.known(src, int64(i)) {
			known++
		}
	}
	if known == 0 {
		return true, nil
	}
	view := q.s.sharedView(src)
	text, _, err := q.readView(view)
	if err != nil || text == "" {
		return true, err
	}
	kind, author := src.kind, "user"
	switch {
	case src.confirmed:
		kind = "decision"
	case kind == "child":
		// A child's prose is not an authoritative completion receipt.
		text, author = src.statusText(q.lang), "core"
	case kind == "tool":
		author = "core"
	}
	if known == count {
		return visit(notebookItem{src.seq, kind, author, text, src.version}), nil
	}
	// The desktop joins adjacent fragments of the same source. Mark each
	// gap on the next visible part, including when it starts a new page.
	gap := q.lang.Text("[已省略部分内容]", "[Content omitted]")
	next := 0
	for i, part := range sharedParts(text) {
		if !q.known(src, int64(i+1)) {
			continue
		}
		if i > next {
			part = gap + "\n" + part
			if next > 0 {
				part = "\n" + part
			}
		}
		next = i + 1
		known--
		if known == 0 && next < count {
			part += "\n" + gap
		}
		if !visit(notebookItem{src.seq, kind, author, part, src.version}) {
			return false, nil
		}
	}
	return true, nil
}

func (q notebookReader) walk(section string, visit func(notebookItem) bool) error {
	s := q.s
	if !s.rootEvidence().HostTools.NotebookRegistered || s.sharedWithdrawn(s.selection) {
		return nil
	}
	requirements := section == "requirements" || section == "overview"
	progress := section == "progress" || section == "overview"
	if requirements || progress {
		for _, seq := range s.shared.order {
			src := s.shared.sources[seq]
			isInput := src.kind == "input" || src.kind == "steer"
			if isInput && !requirements || !isInput && (!progress || src.kind == "reply" && !src.confirmed) {
				continue
			}
			if more, err := q.source(src, visit); err != nil || !more {
				return err
			}
		}
		for _, id := range s.notebook.order {
			run := s.notebook.runs[id]
			if run.owner != q.target || s.conversation.hidden[id] != 0 {
				continue
			}
			if progress && run.decision.ref.AdmissionSeq != 0 {
				if more, err := q.walkWorkflowDecision(run.decision, visit); !more || err != nil {
					return err
				}
			}
			if requirements {
				for _, src := range run.local {
					if src.kind == "supplement" {
						// The user owns this input even if the originating run
						// failed. Never skip a hidden pending item and certify
						// a later one as a contiguous prefix.
						if !s.supplementRecipient() {
							return nil
						}
						text, err := q.c.log.ReadTreeInput(q.ctx, src.ref)
						if err != nil {
							return errStorage
						}
						if !q.c.safeSharedText(text) {
							if s.workflow.IsPendingRequirement(src.seq) {
								return nil
							}
							continue
						}
						if !visit(notebookItem{src.seq, src.kind, "user", text, src.version}) {
							return nil
						}
						continue
					}
					if more, err := q.source(src, visit); err != nil || !more {
						return err
					}
				}
			}
			if end := s.runEnds[id]; progress && end != 0 && s.workflow == nil {
				if s.allowsShared() && (!s.shared.runs[id].received || !q.known(s.shared.sources[run.start], 1)) {
					continue
				}
				blocked, err := q.restrictedRun(id)
				if err != nil {
					return err
				}
				if !blocked && !visit(notebookItem{end, "run", "core", fmt.Sprintf("run #%d %s", run.start, s.runs[id]), end}) {
					return nil
				}
			}
		}
		if w := s.workflow; progress && w != nil {
			for _, node := range w.Graph.Nodes {
				state := w.Nodes[node.NodeID]
				if state.AdmissionSeq == 0 || node.NodeID == w.Graph.StarID() || q.c.shouldWithholdInput(node.NodeID) {
					continue
				}
				resultSeq := w.ResultSeq(node.NodeID)
				if !state.Valid && resultSeq == 0 {
					continue
				}
				report, pages, err := q.planetDelivery(node.NodeID)
				if err != nil {
					if q.rendering {
						// An optional report cannot block context reconstruction.
						// The summary checks each remaining reference independently.
						continue
					}
					return err
				}
				q.notePlanetPorts(node.NodeID, report, pages)
				var text strings.Builder
				fmt.Fprintf(&text, "%s #%d %s", node.NodeID, state.AttemptNo, state.Status)
				if state.Review != "" {
					fmt.Fprintf(&text, " review=%s", state.Review)
				}
				if s.workflowFindingFailed(node.NodeID) {
					text.WriteString(" finding_failed=true")
				}
				if resultSeq != 0 {
					fmt.Fprintf(&text, " task_end=%d", resultSeq)
					if report == nil || report.Evidence == "" {
						text.WriteString(q.lang.Text(" · 暂无可见的证据说明", " · no visible evidence statement"))
					}
				}
				for _, o := range state.Outputs {
					if !state.Valid || q.c.shouldWithholdInput(o.PortID) || q.c.shouldWithholdInput(o.SHA256) {
						continue
					}
					port := q.notebookPort(node.NodeID, o)
					fmt.Fprintf(&text, "\n%s %s %d B sha256=%s %s", o.PortID, o.Modality, o.Bytes, o.SHA256, port.Delivery)
					if port.Offset > 0 {
						fmt.Fprintf(&text, " offset=%d", port.Offset)
					}
					if f, ok := s.notebook.followups[workflowArtifactKey{resultSeq, o.PortID}]; ok && f.input.Bytes == 0 && port.Delivery == "delivered" {
						text.WriteString(q.lang.Text(" · 暂无补查答复，保留缺口，勿重发", " · no follow-up reply recorded, keep the gap and do not resend"))
					}
				}
				seq := max(state.AdmissionSeq, resultSeq)
				if !visit(notebookItem{seq, "node", "core", text.String(), seq}) {
					return nil
				}
				if report != nil && !visit(report.item()) {
					return nil
				}
				for _, page := range pages {
					item, err := q.followupItem(page)
					if err != nil || item.Seq != 0 && !visit(item) {
						return err
					}
				}
			}
			if more, err := q.walkAcceptance(visit); err != nil || !more {
				return err
			}
		}
	}
	for _, kind := range []string{"plan", "notes", "data"} {
		if section == "overview" || section == kind {
			item, err := q.entry(kind)
			if err != nil || (item.Text != "" || section == kind) && !visit(item) {
				return err
			}
		}
	}
	return nil
}

// The caller holds the tree lock and has authorized this tree. Desktop
// reads use this same projection without registering a model receipt.
func (c *Core) readNotebook(ctx context.Context, s *treeState, section string, offset int) (notebookPage, error) {
	if offset < 0 || !notebookWritable(section) && section != "requirements" && section != "progress" && section != "overview" {
		return notebookPage{}, driver.InvalidSelection
	}
	q := c.notebookReader(ctx, s)
	p := notebookPage{Section: section, Items: []notebookItem{}}
	writable := notebookWritable(section)
	if !writable {
		p.Version = s.view.Seq
	}
	index := 0
	err := q.walk(section, func(item notebookItem) bool {
		if writable {
			p.Version = item.Version
		}
		for len(item.Text) > 0 {
			// A single fragment fits even when every byte expands sixfold.
			piece := item
			piece.Text = handoffExcerpt(item.Text, 1280, "")
			item.Text = item.Text[len(piece.Text):]
			index++
			if index <= offset {
				continue
			}
			p.Items = append(p.Items, piece)
			p.NextOffset = index
			raw, _ := json.Marshal(p)
			if len(raw) > driver.MaxNotebookResultBytes {
				p.Items = p.Items[:len(p.Items)-1]
				p.NextOffset = index - 1
				return false
			}
			p.NextOffset = 0
			if item.Text == "" {
				p.through = item.Seq
			}
		}
		return true
	})
	if err != nil {
		return notebookPage{}, err
	}
	if offset > index {
		return notebookPage{}, driver.InvalidSelection
	}
	return p, ctx.Err()
}
