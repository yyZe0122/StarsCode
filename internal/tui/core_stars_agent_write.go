package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A workflow opened with just the core group still allows ordinary answers
// and cancellation. Keep its receipt if a later connection gains workflows.
type agentControlReceipt struct {
	query localipc.GetCommandReceiptParams
	mode  localipc.Mode
}

func (w *starControlWrite) receiptQuery() localipc.GetCommandReceiptParams {
	if w.agent != nil {
		return w.agent.query
	}
	return w.key()
}

func (m *coreModel) agentControlInFlight(tree string) bool {
	w := m.work
	return w != nil && w.starWrite != nil && w.starWrite.tree == tree
}

func (m *coreModel) resetAgentCards() {
	m.stopInteractionQuery()
	if m.panelMode == coreInteractionPanel {
		m.closePanel()
	}
	q := &m.interactions
	q.cards, q.focus, q.hidden = nil, 0, true
	m.replacePending(m.root.Pending)
}

func (m *coreModel) beginAgentControl(w *coreWork, send func(context.Context, *coreclient.Client) (*coreclient.Client, error)) tea.Cmd {
	c, dial := m.client, m.cfg.Redial
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		ack := c.Negotiated()
		r := &agentControlReceipt{mode: ack.Mode, query: localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, Method: "cancel_run"}}
		w.starWrite = &starControlWrite{agent: r, workspace: m.cfg.Workspace, tree: m.root.TreeID, run: m.root.RunID, label: "取消整轮"}
		if w.kind == coreAnswer {
			r.query.Method = "answer_" + w.answer.Kind
			w.starWrite.label = interactionName(w.answer.Pending)
			w.starWrite.target = "任务 " + w.answer.TaskID
			w.starWrite.pending = w.answer.ID
		}
	}
	return m.begin(w, func(ctx context.Context) coreWorkResult {
		if w.starWrite == nil {
			next, err := send(ctx, c)
			return coreWorkResult{client: next, err: err}
		}
		r := w.starWrite.agent
		if !c.Negotiated().Allows(r.query.Method) {
			return coreWorkResult{err: localipc.Error{Code: localipc.CodeUnsupportedCommand}}
		}
		if dial == nil || w.group != nil || r.mode == localipc.ModeEphemeral {
			_, err := send(ctx, c)
			return coreWorkResult{err: err}
		}
		// Simple core writes normally redial and retry. A persistent core-only
		// workflow must send once, without changing the live Agent connection.
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		rejected := coreWorkResult{err: localipc.Error{Code: localipc.CodeCancelled}}
		conn, err := dial(ctx)
		if err != nil {
			return rejected
		}
		once, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: []string{localipc.GroupCore}}, nil)
		if err != nil {
			return rejected
		}
		defer once.Close()
		ack := once.Negotiated()
		if c.Disconnected() || ack.InstanceID != r.query.OriginInstance || ack.Mode != r.mode || !ack.Allows(r.query.Method) {
			return rejected
		}
		_, err = send(ctx, once)
		return coreWorkResult{err: err}
	})
}

func (r *agentControlReceipt) uncertain(code string) bool {
	switch code {
	case localipc.CodeRunUnresolved, localipc.CodeCommandFailed, localipc.CodeInvalidResult, localipc.CodeInstanceChanged,
		localipc.CodeProtocolError, localipc.CodeRequestIdConflict, localipc.CodeReceiptTooLarge, localipc.CodeStorageError:
		return true
	}
	// Like QuestionResult, never use a missing question as a receipt.
	return r.query.Method == "answer_question" && code == localipc.CodeNotFound ||
		!slices.Contains(localipc.Methods[r.query.Method].Errors, code)
}

func (m *coreModel) holdAgentWrite(work *coreWork, err error) bool {
	w := work.starWrite
	if err == nil || !w.agent.uncertain(coreErrorCode(err)) {
		return false
	}
	var problem localipc.Error
	if errors.As(err, &problem) {
		w.agent.query.RequestID = problem.RequestID
	}
	m.stars.controls.pending = append(m.stars.controls.pending, w)
	if m.root.TreeID == w.tree {
		m.resetAgentCards()
		if m.root.RunID == w.run && work.kind == coreCancel {
			m.cancelSent = false
		}
		m.selectionNotice("结果未知，按 F6 核实原请求，勿重复提交")
	}
	return true
}

func (r *agentControlReceipt) check(ctx context.Context, c *coreclient.Client) error {
	ack, key := c.Negotiated(), r.query
	unknown := localipc.Error{Code: localipc.CodeRunUnresolved}
	if key.RequestID == "" || !ack.Allows(key.Method) || !ack.Allows(localipc.GetCommandReceipt) || ack.Mode != r.mode ||
		ack.Mode == localipc.ModeEphemeral && ack.InstanceID != key.OriginInstance {
		return unknown
	}
	result, err := c.GetCommandReceipt(ctx, key)
	receipt := result.CommandReceipt
	if err != nil || receipt.State != "done" {
		return unknown
	}
	// GetCommandReceipt validates the original ID. All three writes must
	// return an empty result or a definite error for their own method.
	header := binary.BigEndian.AppendUint32(nil, uint32(len(receipt.Reply)))
	frame, err := localipc.ReadFrame(bytes.NewReader(append(header, receipt.Reply...)))
	if err != nil {
		return unknown
	}
	switch f := frame.(type) {
	case localipc.Result:
		if _, ok := f.Value.(localipc.Empty); ok {
			return nil
		}
	case localipc.Error:
		if !r.uncertain(f.Code) {
			return f
		}
	}
	return unknown
}
