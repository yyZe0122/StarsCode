package core

import "github.com/yyZe0122/starscode/v2/internal/driver"

// Scoped to a single tree and run. A task may be admitted more than once.
// The pointer is always nil on replay, where only the committed link remains.
type openToolCall struct {
	task, tool string
	admission  int64
	attempt    int
	marker     *driver.ToolCallMarker
}

func (s *treeState) toolCall(e driver.Event) openToolCall {
	id := s.outputTaskID(e)
	call := s.calls[id]
	return openToolCall{id, e.Tool, call.seq, len(call.rejectedTargets), e.ToolCall}
}

func (s *treeState) validToolCall(e driver.Event) bool {
	if e.ToolCallSeq == 0 {
		return e.ToolCall == nil
	}
	call := s.toolCall(e)
	return s.schedulerVersion == schedulerVersion && s.interactionVersion != 0 && call.admission > 0 &&
		e.Purpose == "" && e.Usage == nil && e.State == "" && !e.IsSnapshot() &&
		driver.ValidToolCallSeq(e.Type, e.Tool, s.view.Seq+1, e.ToolCallSeq, call.admission) &&
		(e.Type == "tool_start" || s.openTools[e.ToolCallSeq] == call)
}

func (s *treeState) applyToolCall(e driver.Event) {
	if e.ToolCallSeq == 0 {
		return
	}
	switch e.Type {
	case "tool_start":
		if s.openTools == nil {
			s.openTools = make(map[int64]openToolCall)
		}
		s.openTools[e.ToolCallSeq] = s.toolCall(e)
	case "tool_end":
		delete(s.openTools, e.ToolCallSeq)
	}
}
