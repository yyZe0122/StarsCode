package coreclient

import (
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A prompt can be sent once. Only the key and preview revision are needed
// for a later receipt lookup, never the prompt or its draft.
type ModelRuleAttempt struct {
	write   *AgentControlAttempt
	preview string
}

func (c *Client) PrepareModelRuleSave(p localipc.ModelRuleSaveParams) (*ModelRuleAttempt, error) {
	ack := c.Negotiated()
	if !ack.Allows(localipc.ModelRuleSave) || !ack.Allows(localipc.GetCommandReceipt) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	p.Draft.ProfileRef = copyOptional(p.Draft.ProfileRef)
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, Method: localipc.ModelRuleSave, RequestID: newID()}
	if _, err := localipc.EncodeFrame(localipc.Request{InstanceID: key.OriginInstance, RequestID: key.RequestID, Method: key.Method, Params: p}); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	write := &AgentControlAttempt{client: c, params: p, receipt: AgentControlReceipt{mode: ack.Mode, key: key, profiles: true}}
	return &ModelRuleAttempt{write: write, preview: p.PreviewRevision}, nil
}

func (a *ModelRuleAttempt) Query() localipc.GetCommandReceiptParams { return a.write.receipt.key }

func (a *ModelRuleAttempt) WriteOnce(ctx context.Context) error {
	return modelRuleOutcome(a.Query(), a.preview, a.write.writeFrameOnce(ctx))
}

func (c *Client) CheckModelRuleSave(ctx context.Context, key localipc.GetCommandReceiptParams, preview string) error {
	ack := c.Negotiated()
	if key.Method != localipc.ModelRuleSave || !ack.Allows(key.Method) || !ack.Allows(localipc.GetCommandReceipt) ||
		key.RequestID == "" || key.OriginInstance == "" || !driver.ValidProfileRevision(preview) {
		return localipc.Error{RequestID: key.RequestID, Code: localipc.CodeRunUnresolved}
	}
	return modelRuleOutcome(key, preview, c.receiptFrame(ctx, key))
}

func modelRuleOutcome(key localipc.GetCommandReceiptParams, preview string, frame localipc.Frame) error {
	switch f := frame.(type) {
	case localipc.Result:
		if value, ok := f.Value.(localipc.ModelRuleSaveResult); ok && f.RequestID == key.RequestID &&
			value.Receipt.PreviewRevision == preview && driver.ValidProfileRevision(value.Receipt.Revision) {
			return nil
		}
	case localipc.Error:
		if f.RequestID == key.RequestID && f.Diagnostic == nil && !uncertainHandoff(f.Code) && f.Code != localipc.CodeCommandFailed &&
			f.Code != localipc.CodeDeadlineExceeded && slices.Contains(localipc.Methods[localipc.ModelRuleSave].Errors, f.Code) {
			return localipc.Error{RequestID: key.RequestID, Code: f.Code}
		}
	}
	return localipc.Error{RequestID: key.RequestID, Code: localipc.CodeRunUnresolved}
}
