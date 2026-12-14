package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) ModelRuleGet(ctx context.Context, p localipc.ModelRuleTarget) (localipc.ModelRuleGetResult, error) {
	result, _, err := query[localipc.ModelRuleGetResult](ctx, c, localipc.ModelRuleGet, p)
	return result, err
}

func (c *Client) ModelRulePreview(ctx context.Context, p localipc.ModelRuleDraft) (localipc.ModelRulePreviewResult, error) {
	result, _, err := query[localipc.ModelRulePreviewResult](ctx, c, localipc.ModelRulePreview, p)
	return result, err
}

// Do not resend plaintext after a lost acknowledgement. Read the target
// again before accepting another edit.
func (c *Client) ModelRuleSave(ctx context.Context, p localipc.ModelRuleSaveParams) (localipc.ModelRuleSaveResult, error) {
	id := newID()
	p.Draft.ProfileRef = copyOptional(p.Draft.ProfileRef)
	reply := c.exchange(ctx, id, localipc.ModelRuleSave, p)
	if reply.unknown {
		return localipc.ModelRuleSaveResult{}, localipc.Error{RequestID: id, Code: "run_unresolved"}
	}
	return commandResult[localipc.ModelRuleSaveResult](localipc.ModelRuleSave, reply)
}
