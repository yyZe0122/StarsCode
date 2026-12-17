package core

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// An omitted digest is an isolated instance. An explicitly empty digest is
// never evidence of a binding. Replay uses the record, not the local profile.
type officialScope string

func (o *officialScope) UnmarshalJSON(data []byte) error {
	var value string
	if json.Unmarshal(data, &value) != nil || !ruleHashPattern.MatchString(value) {
		return errors.New("invalid official authentication scope")
	}
	*o = officialScope(value)
	return nil
}

func (s *treeState) checkOfficialStart(row startRecord, rule v2DriverRule) error {
	if row.OfficialScope != "" && (!rule.official || !ruleHashPattern.MatchString(string(row.OfficialScope))) {
		return errors.New("unexpected official authentication scope")
	}
	selected := driver.Selection(row.Selection)
	bound, known := s.rootBackends[identityOf(selected)]
	if known && bound.scope != row.OfficialScope {
		return errors.New("committed root changed its authentication scope")
	}
	if selected.Driver == v2Antigravity {
		_, model, _ := driver.SplitModelRef(selected.Model)
		if row.OfficialScope == "" || row.Rules == nil || row.Rules.Bytes != 0 ||
			row.hasWorkflowHeader() || row.WorkflowAttempt != nil ||
			strings.HasPrefix(model, "-") || strings.ContainsFunc(model, unicode.IsControl) ||
			known && bound.agyConversationID == "" {
			return errors.New("invalid Antigravity root binding or missing conversation")
		}
	}
	return nil
}

func validAntigravityOutput(e driver.Event) bool {
	if e.Purpose != "" || e.Usage != nil || e.IsSnapshot() || e.State != "" {
		return false
	}
	switch e.Type {
	case "delta":
		// A whitespace-only fragment can separate two words or code lines.
		return e.Tool == "" && e.Text != "" && !sensitiveInputFormat.MatchString(e.Text)
	case "tool_start", "tool_progress", "tool_end":
		return e.Tool == "Antigravity tool" && e.Text == ""
	}
	return false
}

func (s *treeState) bindConversation(selected driver.Selection, id string) {
	key := identityOf(selected)
	bound := s.rootBackends[key]
	bound.agyConversationID = id
	s.rootBackends[key] = bound
}

func (s *treeState) checkConversation(row finishRecord) error {
	root := s.calls[s.view.TreeID].selection
	if root.Driver != v2Antigravity || row.State != completed {
		if row.AgyConversationID != "" {
			return errors.New("unexpected Antigravity conversation")
		}
		return nil
	}
	prior := s.rootBackends[identityOf(root)].agyConversationID
	if !v2OfficialRef.MatchString(row.AgyConversationID) || prior != "" && prior != row.AgyConversationID ||
		len(s.view.PartialText) != 1 {
		return errors.New("missing or conflicting Antigravity reply or conversation")
	}
	return nil
}
