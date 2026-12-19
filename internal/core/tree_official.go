package core

import (
	"encoding/json"
	"errors"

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

func (s *treeState) bindConversation(selected driver.Selection, id string) {
	key := identityOf(selected)
	bound := s.rootBackends[key]
	bound.agyConversationID = id
	s.rootBackends[key] = bound
}
