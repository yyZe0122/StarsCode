package antigravity

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// QuotaReport contains only displayable quota windows, never session usage.
type QuotaReport struct {
	Groups []QuotaGroup
}

type QuotaGroup struct {
	Name    string
	Buckets []QuotaBucket
}

// Missing or invalid readings are nil. A zero percentage is a real reading.
type QuotaBucket struct {
	ID, Name, Window string
	RemainingPercent *float64
	ResetTime        *time.Time
}

// ReadUsage borrows a launch from agentenv.PrepareAccount. The caller owns
// cleanup and must hold the installation lock until this function returns.
func ReadUsage(ctx context.Context, launch agentenv.Launch) (QuotaReport, error) {
	raw, err := runQuery(ctx, launch, "usage", "--json")
	if err != nil {
		return QuotaReport{}, err
	}
	return parseUsage(raw)
}

var (
	quotaKey   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	quotaLabel = regexp.MustCompile(`^[\pL\pN][\pL\pN ._()&+/-]{0,127}$`)
	quotaTime  = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)
)

func parseUsage(raw []byte) (QuotaReport, error) {
	var envelope providerconfig.Fields
	if envelope.UnmarshalJSON(raw) != nil {
		return QuotaReport{}, errStream
	}
	if err := resultFailure(envelope); err != nil {
		return QuotaReport{}, err
	}
	command, _ := envelope["command"].(providerconfig.Fields)
	data, _ := command["data"].(providerconfig.Fields)
	rows, ok := data["groups"].([]any)
	if command["name"] != "usage" || !ok {
		return QuotaReport{}, errStream
	}
	report := QuotaReport{Groups: make([]QuotaGroup, 0, len(rows))}
	for _, row := range rows {
		fields, _ := row.(providerconfig.Fields)
		name, _ := fields["name"].(string)
		buckets, ok := fields["buckets"].([]any)
		if !ok || !quotaLabel.MatchString(name) {
			return QuotaReport{}, errStream
		}
		group := QuotaGroup{Name: name, Buckets: make([]QuotaBucket, 0, len(buckets))}
		for _, item := range buckets {
			b, _ := item.(providerconfig.Fields)
			var bucket QuotaBucket
			bucket.ID, _ = b["id"].(string)
			bucket.Name, _ = b["name"].(string)
			bucket.Window, _ = b["window"].(string)
			if !quotaKey.MatchString(bucket.ID) || !quotaLabel.MatchString(bucket.Name) || !quotaKey.MatchString(bucket.Window) {
				return QuotaReport{}, errStream
			}
			// Preserve precision for near-empty windows. Never clamp malformed
			// fractions to a plausible-looking zero or full allowance.
			fraction, _ := b["remaining_fraction"].(json.Number)
			if f, err := fraction.Float64(); err == nil && f >= 0 && f <= 1 {
				bucket.RemainingPercent = new(f * 100)
			}
			reset, _ := b["reset_time"].(string)
			if quotaTime.MatchString(reset) {
				if t, err := time.Parse(time.RFC3339, reset); err == nil && t.Unix() > 0 && t.UTC().Year() <= 9999 {
					bucket.ResetTime = new(t.UTC())
				}
			}
			group.Buckets = append(group.Buckets, bucket)
		}
		report.Groups = append(report.Groups, group)
	}
	return report, nil
}
