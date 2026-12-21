package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/tui"
)

const turnStatusInterval = 5 * time.Second

var errIncompleteTurnStream = errors.New("JSON event stream incomplete: missing turn history or run.finished")

type turnStream struct {
	target      localipc.RunParams
	out         io.Writer
	diagnostics *turnOutput
	json        *json.Encoder
	wroteText   bool
	finished    bool
	observed    map[localipc.InteractionParams]struct{}
}

type turnEnd struct {
	state     string
	detail    string
	streamErr error
	candidate *localipc.CandidateNotice
}

type turnStatus struct {
	state   string
	head    int64
	receipt coreclient.Receipt
	err     error
}

func (s *turnStream) follow(ctx context.Context, c *coreclient.Client, attach, ephemeral bool, statusInterval time.Duration) (err error) {
	var rejectedTarget bool
	if !ephemeral {
		defer func() {
			if err != nil && !s.finished && !rejectedTarget {
				_ = c.Close()
				s.diagnostics.report(fmt.Sprintf("To follow: starscode attach %s %s\nTo request cancellation: starscode cancel %s %s\n",
					s.target.TreeID, s.target.RunID, s.target.TreeID, s.target.RunID))
			}
		}()
	}
	state := "running"
	if attach {
		status := s.status(ctx, c)
		state = status.state
		err = status.err
		if err != nil {
			var reply localipc.Error
			if errors.As(err, &reply) {
				switch reply.Code {
				case "not_found", "tree_not_found", "invalid_request":
					rejectedTarget = true
				}
			}
			return err
		}
	} else {
		if _, err := fmt.Fprintf(s.diagnostics, "tree_id=%s run_id=%s\n", s.target.TreeID, s.target.RunID); err != nil {
			return err
		}
	}
	if s.json != nil {
		if err := s.json.Encode(map[string]string{"type": "session", "id": s.target.TreeID}); err != nil {
			return err
		}
	}
	if state != "running" {
		return s.finish(turnEnd{state: state}, true)
	}

	rules, err := c.TurnRules(ctx, localipc.TurnRulesParams{
		TreeID: s.target.TreeID, RunID: s.target.RunID, AfterSeq: 0,
	})
	if err != nil {
		return err
	}
	if len(rules) != 1 || rules[0].TaskID != s.target.TreeID {
		return fmt.Errorf("turn_rules did not identify the root start for tree %s run %s", s.target.TreeID, s.target.RunID)
	}
	after := rules[0].StartSeq
	if c.Negotiated().Supports(localipc.GroupProfiles) {
		// The initial decision is on the admission itself.
		after--
	}
	sub, err := c.Subscribe(ctx, localipc.SubscribeParams{TreeID: s.target.TreeID, AfterSeq: after})
	if err != nil {
		return err
	}
	idle := time.NewTimer(statusInterval)
	defer idle.Stop()
	var fallback *turnStatus
	var end *turnEnd
	var snapshotSkipped bool
	var streamErr error
	var applyErr error
	apply := func(frame localipc.Frame) error {
		switch f := frame.(type) {
		case localipc.Event:
			end, applyErr = s.event(ctx, c, f.Event, fallback == nil)
			return applyErr
		case localipc.Snapshot:
			// A snapshot has no run ID. A post-snapshot running status
			// verifies that its projection belongs to the accepted turn.
			if fallback == nil {
				status := s.status(ctx, c)
				if status.err == nil && status.state == "running" {
					applyErr = s.snapshot(ctx, c, f.View)
					return applyErr
				}
				fallback = &status
			}
			snapshotSkipped = true
			if s.json != nil {
				streamErr = errIncompleteTurnStream
			}
		}
		return nil
	}
	finishStatus := func() error {
		// A terminal state alone cannot certify a complete JSON stream.
		if s.json != nil {
			streamErr = errIncompleteTurnStream
		}
		return s.finish(turnEnd{state: fallback.state, streamErr: streamErr}, true)
	}
	for {
		if fallback != nil && fallback.err != nil {
			// A failed status query has no published boundary. Preserve the
			// received prefix, including a racing run.finished, before failing.
			applied, err := sub.ApplyBefore(ctx, fallback.receipt, apply)
			if err != nil {
				return err
			}
			if !applied {
				if s.json != nil {
					return errors.Join(errIncompleteTurnStream, fallback.err)
				}
				return fallback.err
			}
		} else {
			var tick <-chan time.Time
			if fallback == nil {
				idle.Reset(statusInterval)
				tick = idle.C
			} else if fallback.head > 0 && sub.LastApplied() >= fallback.head {
				return finishStatus()
			}
			// Control replies can overtake batches blocked on application
			// confirmations. Keep consuming until the target ends or we reach
			// the published head sampled after the terminal status.
			applied, err := sub.Next(ctx, tick, apply)
			if err != nil {
				if applyErr != nil || ctx.Err() != nil {
					return err
				}
				if fallback != nil {
					return finishStatus()
				}
				if s.json != nil {
					return errors.Join(errIncompleteTurnStream, err)
				}
				return err
			}
			if !applied {
				status := s.status(ctx, c)
				if status.err != nil || status.state != "running" {
					fallback = &status
				}
			}
		}
		if end != nil {
			end.streamErr = streamErr
			return s.finish(*end, attach || snapshotSkipped)
		}
	}
}

func (s *turnStream) status(ctx context.Context, c *coreclient.Client) turnStatus {
	status, receipt, err := c.Status(ctx, s.target)
	if err != nil {
		return turnStatus{receipt: receipt, err: err}
	}
	switch status.State {
	case "running", "completed", "failed", "cancelled":
		return turnStatus{state: status.State, head: status.HeadSeq, receipt: receipt}
	default:
		return turnStatus{receipt: receipt, err: fmt.Errorf("unexpected Core turn state %q", status.State)}
	}
}

func (s *turnStream) snapshot(ctx context.Context, c *coreclient.Client, view localipc.TreeView) error {
	if s.json == nil {
		if _, err := fmt.Fprintln(s.diagnostics, "Truncated: Core evicted event history; showing the retained turn text"); err != nil {
			return err
		}
		for _, text := range view.PartialText {
			if text.TaskID == s.target.TreeID {
				if err := s.text(text.Text); err != nil {
					return err
				}
				break
			}
		}
	}
	for _, pending := range view.Pending {
		if err := s.observe(ctx, c, pending); err != nil {
			return err
		}
	}
	if s.json != nil {
		return errIncompleteTurnStream
	}
	return nil
}

func (s *turnStream) event(ctx context.Context, c *coreclient.Client, event localipc.TreeEvent, observePending bool) (*turnEnd, error) {
	switch event.Type {
	case "driver.event", "run.finished", "interaction.requested":
	case "run.started", "task.admitted", localipc.CandidateSwitched:
		if event.Candidate == nil {
			return nil, nil
		}
	default:
		return nil, nil
	}
	var payload struct {
		RunID        string       `json:"run_id"`
		Event        driver.Event `json:"event"`
		State        string       `json:"state"`
		Error        string       `json:"error"`
		TaskID       string       `json:"task_id"`
		AdmissionSeq int64        `json:"admission_seq"`
		Kind         string       `json:"kind"`
		ID           string       `json:"id"`
	}
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return nil, err
	}
	if payload.RunID != s.target.RunID {
		return nil, nil
	}
	if event.Candidate != nil && s.json == nil {
		task := payload.TaskID
		if event.Type == "driver.event" {
			task = payload.Event.TaskID
		}
		if task == "" {
			task = s.target.TreeID
		}
		label := s.taskLabel(task, event.Candidate.AdmissionSeq)
		if event.Type == localipc.CandidateSwitched {
			label += fmt.Sprintf(" · Attempt start #%d", event.Seq)
		}
		if _, err := fmt.Fprintf(s.diagnostics, "%s · %s\n", label, tui.CandidateText(event.Candidate)); err != nil {
			return nil, err
		}
	}
	switch event.Type {
	case "run.started", "task.admitted", localipc.CandidateSwitched:
		if s.json != nil {
			return nil, s.json.Encode(struct {
				Type      string                    `json:"type"`
				TaskID    string                    `json:"task_id,omitempty"`
				Candidate *localipc.CandidateNotice `json:"candidate"`
			}{event.Type, payload.TaskID, event.Candidate})
		}
		return nil, nil
	case "driver.event":
		if event.Candidate != nil && s.json != nil {
			return nil, s.json.Encode(struct {
				driver.Event
				Candidate *localipc.CandidateNotice `json:"candidate"`
			}{payload.Event, event.Candidate})
		}
		return nil, s.driverEvent(payload.Event, payload.AdmissionSeq)
	case "interaction.requested":
		// Pending interactions are stale once the target has ended.
		if !observePending {
			return nil, nil
		}
		return nil, s.observe(ctx, c, localipc.Pending{TaskID: payload.TaskID, Kind: payload.Kind, ID: payload.ID})
	default:
		return &turnEnd{state: payload.State, detail: payload.Error, candidate: event.Candidate}, nil
	}
}

func (s *turnStream) taskLabel(task string, admission int64) string {
	label, number := "Main task", "Turn start"
	if task != s.target.TreeID {
		label, number = fmt.Sprintf("Subtask %.8s…", task), "Execution"
	}
	if admission > 0 {
		label += fmt.Sprintf(" · %s #%d", number, admission)
	}
	return label + " · task_id=" + task
}

func (s *turnStream) driverEvent(event driver.Event, admission int64) error {
	if event.Type == driver.ModelFallback && !event.IsModelFallback() {
		return nil
	}
	if s.json != nil {
		return s.json.Encode(event)
	}
	prefix := ""
	if event.TaskID != "" && event.TaskID != s.target.TreeID && (event.Type == "tool_start" || event.Type == "info" || event.Type == driver.ModelFallback) {
		prefix = s.taskLabel(event.TaskID, admission) + " · "
	}
	switch event.Type {
	case driver.EventMessagePreview:
		if event.TaskID == "" && event.Text != "" {
			_, err := fmt.Fprintf(s.diagnostics, "[preview] %q\n", event.Text)
			return err
		}
	case "delta":
		if event.TaskID == "" || event.TaskID == s.target.TreeID {
			return s.text(event.Text)
		}
	case "tool_start":
		if event.ToolCallSeq > 0 {
			prefix += fmt.Sprintf("Tool call #%d · ", event.ToolCallSeq)
		} else {
			prefix += "Tool call · Association uncertain · "
		}
		label := "[" + event.Tool + "]"
		switch event.Tool {
		case "task", "mcp__starscode__task":
			label = "[task] Delegate subtask"
		case "task_batch", "mcp__starscode__task_batch":
			label = "[task_batch] Delegate subtasks in a batch"
		}
		_, err := fmt.Fprintln(s.diagnostics, prefix+label)
		return err
	case driver.ModelFallback:
		scope := "the session"
		if event.Text == "local" {
			scope = "a local response"
		}
		_, err := fmt.Fprintf(s.diagnostics, "%sClaude Code reported a model fallback for %s. StarsCode kept the original model selection.\n", prefix, scope)
		return err
	case "info":
		_, err := fmt.Fprintln(s.diagnostics, prefix+event.Text)
		return err
	}
	return nil
}

func (s *turnStream) text(text string) error {
	if text == "" {
		return nil
	}
	_, err := io.WriteString(s.out, text)
	s.wroteText = true
	return err
}

func (s *turnStream) observe(ctx context.Context, c *coreclient.Client, pending localipc.Pending) error {
	params := localipc.InteractionParams{TreeID: s.target.TreeID, TaskID: pending.TaskID, Kind: pending.Kind, ID: pending.ID}
	if _, warned := s.observed[params]; warned {
		return nil
	}
	result, err := c.GetInteraction(ctx, params)
	if err != nil {
		var reply localipc.Error
		if errors.As(err, &reply) && reply.Code == "interaction_not_pending" {
			return nil
		}
		return err
	}
	detail := result.Interaction
	if detail.RunID != s.target.RunID || detail.InteractionParams != params {
		return nil
	}
	message := detail.Summary
	if detail.Kind == localipc.QuestionKind {
		var prompt strings.Builder
		for i := range max(1, len(detail.Questions)) {
			q := detail.QuestionAt(i)
			if len(detail.Questions) != 0 {
				fmt.Fprintf(&prompt, "\n  %d/%d ", i+1, len(detail.Questions))
			}
			prompt.WriteString(q.Question)
			if q.ChoiceOnly {
				prompt.WriteString(" (choice only)")
			} else if q.Multiple {
				prompt.WriteString(" (multiple)")
			}
			for j, label := range q.Options {
				fmt.Fprintf(&prompt, "\n    %d. %s", j+1, label)
				if len(q.Descriptions) != 0 && q.Descriptions[j] != "" {
					fmt.Fprintf(&prompt, " — %s", q.Descriptions[j])
				}
			}
		}
		message = prompt.String()
	}
	label := "Pending " + detail.Kind + " " + detail.ID
	if s.json == nil {
		entry := detail.Lineage[len(detail.Lineage)-1]
		label = "Pending " + detail.Kind + " #" + detail.ID + " · " + s.taskLabel(entry.TaskID, entry.AdmissionSeq)
	}
	if _, err := fmt.Fprintf(s.diagnostics, "%s: %s\n", label, message); err != nil {
		return err
	}
	if s.observed == nil {
		s.observed = make(map[localipc.InteractionParams]struct{})
	}
	s.observed[params] = struct{}{}
	return nil
}

func (s *turnStream) finish(end turnEnd, reportState bool) error {
	var turnErr error
	switch end.state {
	case "completed":
	case "failed":
		if end.candidate != nil {
			end.detail = "profile_candidates_exhausted"
		} else if end.detail == "" {
			end.detail = "turn failed (Core supplied no error details)"
		}
		turnErr = errors.New(end.detail)
	case "cancelled":
		if end.detail == "" {
			end.detail = "turn cancelled"
		}
		turnErr = errors.New(end.detail)
	default:
		return fmt.Errorf("unexpected Core terminal state %q", end.state)
	}
	err := errors.Join(end.streamErr, turnErr)
	if s.json != nil {
		final := map[string]any{"type": "done", "session_id": s.target.TreeID}
		if end.candidate != nil {
			final["candidate"] = end.candidate
		}
		if err != nil {
			final["error"] = err.Error()
		}
		if writeErr := s.json.Encode(final); writeErr != nil {
			return writeErr
		}
	} else {
		if s.wroteText {
			if _, writeErr := fmt.Fprintln(s.out); writeErr != nil {
				return writeErr
			}
		}
		if reportState {
			if _, writeErr := fmt.Fprintf(s.diagnostics, "tree_id=%s run_id=%s state=%s\n", s.target.TreeID, s.target.RunID, end.state); writeErr != nil {
				return writeErr
			}
		}
	}
	s.finished = true
	return err
}
