package core

import (
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

// The caller holds the tree lock through the admission commit. Check the
// entire original text before shortening only the private copy of a prompt.
func (c *Core) admissionInput(r *turn, taskID, text string) (*inputRecord, error) {
	kind := inputDelegation
	if taskID == r.tree.id {
		kind = inputUser
	}
	if text == "" {
		return &inputRecord{Kind: kind, State: inputUnrecorded}, nil
	}
	if c.shouldWithholdInput(text) {
		return &inputRecord{Kind: kind, State: inputWithheld}, nil
	}
	state := inputRecorded
	if kind == inputDelegation && len(text) > session.MaxTreeInputBytes {
		end := session.MaxTreeInputBytes
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = strings.Clone(text[:end])
		state = inputTruncated
	}
	body, err := session.NewTreeInput(r.tree.id, r.id, taskID, r.tree.state.view.Seq+1, text)
	if err != nil {
		return nil, commandError(errStorage, err)
	}
	in := inputWithBody(kind, state, body)
	in.SharedPrefix = kind == inputUser && r.workflowProfiles == nil && r.tree.state.rootProfile == (profileRecord{}) &&
		len(text) > sharedPartBytes && rawSharedOutput.MatchString(text)
	return in, nil
}
