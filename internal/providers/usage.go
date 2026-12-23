package providers

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// ReportedUsage returns only this dispatch's latest confirmed receipt.
// It never implies a completed response or authorizes another request.
func ReportedUsage(ctx context.Context) providerapi.Usage {
	return providerhttp.ReportedUsage(ctx)
}

// CompleteMeasured keeps a receipt even if the adapter subsequently rejected
// the output. The caller still handles the original error and discards output.
func CompleteMeasured(ctx context.Context, provider providerapi.Provider, request providerapi.CompletionRequest) (providerapi.CompletionResponse, error) {
	result, err := provider.Complete(ctx, request)
	if err != nil && result.Usage == (providerapi.Usage{}) {
		result.Usage = ReportedUsage(ctx)
	}
	return result, err
}
