package coreclient

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func (c *Client) ConfigCatalog(ctx context.Context, p localipc.ConfigCatalogParams) (localipc.ConfigCatalogResult, error) {
	result, _, err := query[localipc.ConfigCatalogResult](ctx, c, localipc.ConfigCatalog, p)
	return result, err
}

func (c *Client) ConfigGet(ctx context.Context, p localipc.ConfigGetParams) (localipc.ConfigGetResult, error) {
	result, _, err := query[localipc.ConfigGetResult](ctx, c, localipc.ConfigGet, p)
	return result, err
}

// Freeze each value as wire JSON so retries never re-read caller-owned data.
func freezeFields(fields *providerconfig.Fields) error {
	frozen := maps.Clone(*fields)
	for key, value := range frozen {
		raw, err := json.Marshal(value)
		if err != nil {
			return providerconfig.ErrInvalid
		}
		frozen[key] = json.RawMessage(raw)
	}
	*fields = frozen
	return nil
}

func freezeConfigApply(p *localipc.ConfigApplyParams) error {
	p.Ops = slices.Clone(p.Ops)
	for i, op := range p.Ops {
		if err := freezeFields(&p.Ops[i].Fields); err != nil {
			return err
		}
		p.Ops[i].Ref = copyOptional(op.Ref)
	}
	return nil
}

func (c *Client) ConfigApply(ctx context.Context, p localipc.ConfigApplyParams) (localipc.ConfigWriteResult, *Client, error) {
	if err := freezeConfigApply(&p); err != nil {
		return localipc.ConfigWriteResult{}, nil, err
	}
	return write[localipc.ConfigWriteResult](ctx, c, localipc.ConfigApply, p)
}

func (c *Client) ConfigInit(ctx context.Context, p localipc.ConfigInitParams) (localipc.ConfigWriteResult, *Client, error) {
	if err := freezeFields(&p.Provider.Fields); err != nil {
		return localipc.ConfigWriteResult{}, nil, err
	}
	return write[localipc.ConfigWriteResult](ctx, c, localipc.ConfigInit, p)
}

func (c *Client) CredentialSet(ctx context.Context, p localipc.CredentialSetParams) (localipc.ConfigWriteResult, *Client, error) {
	return write[localipc.ConfigWriteResult](ctx, c, localipc.CredentialSet, p)
}

func (c *Client) CredentialDelete(ctx context.Context, p localipc.CredentialDeleteParams) (localipc.ConfigWriteResult, *Client, error) {
	return write[localipc.ConfigWriteResult](ctx, c, localipc.CredentialDelete, p)
}

// The TUI keeps the original instance, method and request ID for a read-only
// check. Never reconnect and replay the edit or its credentials here.
func (c *Client) ConfigInitOnce(ctx context.Context, p localipc.ConfigInitParams) (localipc.ConfigWriteResult, error) {
	if err := freezeFields(&p.Provider.Fields); err != nil {
		return localipc.ConfigWriteResult{}, err
	}
	return c.configWriteOnce(ctx, localipc.ConfigInit, p)
}

func (c *Client) ConfigApplyOnce(ctx context.Context, p localipc.ConfigApplyParams) (localipc.ConfigWriteResult, error) {
	if err := freezeConfigApply(&p); err != nil {
		return localipc.ConfigWriteResult{}, err
	}
	return c.configWriteOnce(ctx, localipc.ConfigApply, p)
}

func (c *Client) CredentialSetOnce(ctx context.Context, p localipc.CredentialSetParams) (localipc.ConfigWriteResult, error) {
	return c.configWriteOnce(ctx, localipc.CredentialSet, p)
}

func (c *Client) CredentialDeleteOnce(ctx context.Context, p localipc.CredentialDeleteParams) (localipc.ConfigWriteResult, error) {
	return c.configWriteOnce(ctx, localipc.CredentialDelete, p)
}

func (c *Client) configWriteOnce(ctx context.Context, method string, params any) (localipc.ConfigWriteResult, error) {
	id := newID()
	reply := c.exchange(ctx, id, method, params)
	if reply.err != nil && !reply.unknown {
		// A queued cancellation, closed client or local capability gate
		// can reject the operation before it reaches the transport.
		if reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded ||
			reply.err == (localipc.Error{RequestID: id, Code: localipc.CodeUnsupportedCommand}) {
			return localipc.ConfigWriteResult{}, inspectionError(reply.err)
		}
		// Send may return an untyped write error even after delivering all
		// bytes. Only a local encoding failure proves the frame was not sent.
		request := localipc.Request{InstanceID: c.Negotiated().InstanceID, RequestID: id, Method: method, Params: params}
		if _, err := localipc.EncodeFrame(request); err != nil {
			return localipc.ConfigWriteResult{}, localipc.Error{RequestID: id, Code: localipc.CodeConfigInvalid}
		}
	}
	result, _, err := configWriteOutcome(method, id, reply.frame)
	return result, err
}

// CheckConfigWrite may run on a replacement Core. The lookup key always
// identifies the original write, independent of the current connection.
func (c *Client) CheckConfigWrite(ctx context.Context, p localipc.GetCommandReceiptParams) (localipc.ConfigWriteResult, bool, error) {
	var frame localipc.Frame
	switch p.Method {
	case localipc.ConfigInit, localipc.ConfigApply, localipc.CredentialSet, localipc.CredentialDelete:
		if c.Negotiated().Allows(p.Method) {
			frame = c.receiptFrame(ctx, p)
		}
	}
	return configWriteOutcome(p.Method, p.RequestID, frame)
}

// Only a well-formed revision or a definite refusal settles a write. Keep
// diagnostic details and unrecognized peer tokens out of the TUI.
func configWriteOutcome(method, id string, frame localipc.Frame) (localipc.ConfigWriteResult, bool, error) {
	var zero localipc.ConfigWriteResult
	switch f := frame.(type) {
	case localipc.Result:
		if v, ok := f.Value.(localipc.ConfigWriteResult); ok && driver.ValidProfileRevision(v.ConfigWrite.SavedRevision) {
			return v, true, nil
		}
	case localipc.Error:
		switch f.Code {
		case "config_conflict", "config_error", "config_exists", "config_in_use", "config_invalid", "config_io_error", "config_unsafe",
			"credential_in_use", "credential_invalid", "credential_unavailable", "core_closing", "idempotency_full",
			"invalid_selection", "invalid_workspace", "rules_error", "unknown_model", "unknown_provider":
			if slices.Contains(localipc.Methods[method].Errors, f.Code) {
				return zero, true, localipc.Error{RequestID: id, Code: f.Code}
			}
		}
	}
	return zero, false, localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
}
