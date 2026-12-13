package coreclient

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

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

func (c *Client) ConfigApply(ctx context.Context, p localipc.ConfigApplyParams) (localipc.ConfigWriteResult, *Client, error) {
	p.Ops = slices.Clone(p.Ops)
	for i, op := range p.Ops {
		if err := freezeFields(&p.Ops[i].Fields); err != nil {
			return localipc.ConfigWriteResult{}, nil, err
		}
		p.Ops[i].Ref = copyOptional(op.Ref)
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
