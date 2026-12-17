package localipc

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const OfficialQuotaRead = "official_quota_read"

type officialQuotaHost interface {
	OfficialQuotaRead(context.Context, OfficialQuotaReadParams) (OfficialQuotaReadResult, error)
}
type OfficialQuotaReadParams struct {
	ProviderID       string `json:"provider_id"`
	ExpectedRevision string `json:"expected_revision"`
	Refresh          bool   `json:"refresh"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
}
type OfficialQuotaReadResult struct {
	OfficialQuotaRead OfficialQuotaReport `json:"official_quota_read"`
}

func (p OfficialQuotaReadParams) matches(value any) bool {
	result, ok := value.(OfficialQuotaReadResult)
	r := result.OfficialQuotaRead
	return ok && r.ProviderID == p.ProviderID && r.SavedRevision == p.ExpectedRevision && r.Valid()
}

type OfficialQuotaReport struct {
	InspectionSource
	Product string       `json:"product"`
	State   string       `json:"state"`
	Groups  []QuotaGroup `json:"groups"`
}
type QuotaGroup struct {
	GroupName string        `json:"group_name"`
	Buckets   []QuotaBucket `json:"buckets"`
}
type QuotaBucket struct {
	BucketID           string   `json:"bucket_id"`
	Label              string   `json:"label"`
	Window             string   `json:"window"`
	RemainingPercent   *float64 `json:"remaining_percent"`
	WindowDurationMins int64    `json:"window_duration_mins,omitempty"`
	ResetTime          *string  `json:"reset_time,omitempty"`
	ResetsAt           *string  `json:"resets_at,omitempty"`
}

var quotaKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
var quotaLabel = regexp.MustCompile(`^[\pL\pN][\pL\pN ._()&+/-]{0,127}$`)

func (b *QuotaBucket) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || !takeNullable(o, "remaining_percent", &b.RemainingPercent) ||
		o.decode(map[string]any{"bucket_id": &b.BucketID, "label": &b.Label, "window": &b.Window}, map[string]any{"window_duration_mins": &b.WindowDurationMins, "reset_time": &b.ResetTime, "resets_at": &b.ResetsAt}) != nil ||
		o["window_duration_mins"] != nil && b.WindowDurationMins <= 0 {
		return errInspectionResult
	}
	return nil
}
func (g *QuotaGroup) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"group_name": &g.GroupName, "buckets": &g.Buckets}, nil) != nil {
		return errInspectionResult
	}
	return nil
}
func (r OfficialQuotaReport) Valid() bool {
	if !validTimestamp(r.CheckedAt) || !driver.ValidMachineID(r.ProviderID) || !officialDigest.MatchString(r.SavedRevision) ||
		r.Groups == nil || len(r.Groups) > 256 {
		return false
	}
	if r.Product != "codex" && r.Product != "antigravity" {
		return (managementProduct(r.Product) || r.Product == "http") && r.State == "unsupported" && len(r.Groups) == 0
	}
	if r.State != "ok" {
		return false
	}
	seen := make(map[[2]string]bool)
	for _, g := range r.Groups {
		if !quotaLabel.MatchString(g.GroupName) || g.Buckets == nil || len(g.Buckets) > 256 {
			return false
		}
		for _, b := range g.Buckets {
			if !quotaKey.MatchString(b.BucketID) || !quotaLabel.MatchString(b.Label) || !quotaKey.MatchString(b.Window) ||
				b.WindowDurationMins < 0 || b.WindowDurationMins > 2147483647 ||
				b.RemainingPercent != nil && !(*b.RemainingPercent >= 0 && *b.RemainingPercent <= 100) {
				return false
			}
			reset := b.ResetTime
			if r.Product == "codex" {
				if b.ResetTime != nil {
					return false
				}
				reset = b.ResetsAt
			} else if b.ResetsAt != nil {
				return false
			}
			if reset != nil {
				t, err := time.Parse(time.RFC3339Nano, *reset)
				if err != nil || t.Unix() <= 0 || !strings.HasSuffix(*reset, "Z") || !validTimestamp(*reset) {
					return false
				}
			}
			if r.Product == "codex" {
				key := [2]string{b.BucketID, b.Window}
				if seen[key] || b.Window != "primary" && b.Window != "secondary" {
					return false
				}
				seen[key] = true
			}
		}
	}
	return true
}
