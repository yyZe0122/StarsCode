package localipc

import (
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
)

const (
	DiagnosticsLogs = "diagnostics_logs"
	LogsQuery       = "logs_query"
	LogsSubscribe   = "logs_subscribe"
	LogsUnsubscribe = "logs_unsubscribe"

	LogsDefaultLimit = 64
	LogsMaxLimit     = 256
	LogsFrameBytes   = MaxPayloadBytes // complete frame, including the four-byte header
)

type LogsFilter struct {
	Level     diagnostics.Level `json:"level,omitempty"`
	Component string            `json:"component,omitempty"`
	TreeID    string            `json:"tree_id,omitempty"`
}

// A nil sequence is absent. Zero is an explicit bound or cursor. Limit zero
// on send omits the field, and decoding supplies the effective limit.
type LogsQueryParams struct {
	LogsFilter
	HeadSeq   *diagnostics.Sequence `json:"head_seq,omitempty"`
	AfterSeq  *diagnostics.Sequence `json:"after_seq,omitempty"`
	BeforeSeq *diagnostics.Sequence `json:"before_seq,omitempty"`
	Limit     int                   `json:"limit,omitempty"`
}

type LogsSubscribeParams struct{ LogsFilter }

type LogsUnsubscribeParams struct {
	SubscriptionID string `json:"subscription_id"`
}

func logsMethod(method string) bool {
	return method == LogsQuery || method == LogsSubscribe || method == LogsUnsubscribe
}

func (f LogsFilter) checkText() error {
	return checkFrameStrings(string(f.Level), f.Component, f.TreeID)
}

var errLogsParams = errors.New("localipc: invalid logs parameters")

func decodeLogsParams(method string, raw json.RawMessage) (any, error) {
	o, err := parseObject(raw)
	if err != nil {
		return nil, errLogsParams
	}
	if method == LogsUnsubscribe {
		var p LogsUnsubscribeParams
		if o.decode(map[string]any{"subscription_id": &p.SubscriptionID}, nil) != nil || !validRequestID(p.SubscriptionID) {
			return nil, errLogsParams
		}
		return p, nil
	}
	p := LogsQueryParams{Limit: LogsDefaultLimit}
	fields := map[string]any{"level": &p.Level, "component": &p.Component, "tree_id": &p.TreeID}
	if method == LogsQuery {
		fields["head_seq"], fields["after_seq"], fields["before_seq"] = &p.HeadSeq, &p.AfterSeq, &p.BeforeSeq
		fields["limit"] = &p.Limit
	}
	if o.decode(nil, fields) != nil || o["level"] != nil && !p.Level.Valid() ||
		o["tree_id"] != nil && !hexIDPattern.MatchString(p.TreeID) {
		return nil, errLogsParams
	}
	if o["component"] != nil {
		switch p.Component {
		case "core", "worktree", "proctree", "modelcatalog", "injectscan", "config", "inspection":
		default:
			return nil, errLogsParams
		}
	}
	if method == LogsSubscribe {
		return LogsSubscribeParams{p.LogsFilter}, nil
	}
	if method != LogsQuery || p.AfterSeq != nil && p.BeforeSeq != nil || p.Limit < 1 || p.Limit > LogsMaxLimit {
		return nil, errLogsParams
	}
	return p, nil
}

type LogsQueryResult struct {
	LogsPage LogsPage `json:"logs_page"`
}

type LogsPage struct {
	HeadSeq        diagnostics.Sequence  `json:"head_seq"`
	FloorSeq       diagnostics.Sequence  `json:"floor_seq"`
	Entries        []diagnostics.Entry   `json:"entries"`
	HasMore        bool                  `json:"has_more"`
	NextAfterSeq   *diagnostics.Sequence `json:"next_after_seq,omitempty"`
	NextBeforeSeq  *diagnostics.Sequence `json:"next_before_seq,omitempty"`
	Gap            *LogGapRange          `json:"gap,omitempty"`
	IngressDropped uint64                `json:"ingress_dropped"`
}

type LogsSubscribeResult struct {
	LogsSubscription LogsSubscription `json:"logs_subscription"`
}

type LogsSubscription struct {
	SubscriptionID string               `json:"subscription_id"`
	HeadSeq        diagnostics.Sequence `json:"head_seq"`
}

type LogGapRange struct {
	Code    string               `json:"code"`
	FromSeq diagnostics.Sequence `json:"from_seq"`
	ToSeq   diagnostics.Sequence `json:"to_seq"`
}

type LogEntry struct {
	SubscriptionID string            `json:"subscription_id"`
	Entry          diagnostics.Entry `json:"entry"`
}

type LogGap struct {
	SubscriptionID string `json:"subscription_id"`
	LogGapRange
}

func (LogEntry) frameKind() string { return "log_entry" }
func (LogGap) frameKind() string   { return "log_gap" }

func (p LogsPage) MarshalJSON() ([]byte, error) {
	if p.Entries == nil {
		p.Entries = []diagnostics.Entry{}
	}
	type page LogsPage
	return json.Marshal(page(p))
}

var errLogsFrame = errors.New("localipc: invalid logs frame")

func decodeLogsResult(value object, requestID string) (any, error) {
	if len(value) != 1 {
		return nil, errLogsFrame
	}
	if raw := value["logs_subscription"]; raw != nil {
		var s LogsSubscription
		o, err := parseObject(raw)
		if err != nil || o.decode(map[string]any{"subscription_id": &s.SubscriptionID, "head_seq": &s.HeadSeq}, nil) != nil ||
			s.SubscriptionID != requestID {
			return nil, errLogsFrame
		}
		return LogsSubscribeResult{s}, nil
	}
	var p LogsPage
	var gap json.RawMessage
	o, err := parseObject(value["logs_page"])
	if err != nil || o.decode(map[string]any{
		"head_seq": &p.HeadSeq, "floor_seq": &p.FloorSeq, "entries": &p.Entries,
		"has_more": &p.HasMore, "ingress_dropped": &p.IngressDropped,
	}, map[string]any{
		"next_after_seq": &p.NextAfterSeq, "next_before_seq": &p.NextBeforeSeq, "gap": &gap,
	}) != nil || !p.validRange() {
		return nil, errLogsFrame
	}
	if gap != nil {
		fields, err := parseObject(gap)
		var g LogGapRange
		if err != nil || !g.decode(fields, "cursor_expired") || g.ToSeq > p.FloorSeq {
			return nil, errLogsFrame
		}
		p.Gap = &g
	}
	return LogsQueryResult{p}, nil
}

func (p LogsPage) validRange() bool {
	if p.FloorSeq > p.HeadSeq || len(p.Entries) > LogsMaxLimit || p.NextAfterSeq != nil && p.NextBeforeSeq != nil {
		return false
	}
	previous := p.FloorSeq
	for _, entry := range p.Entries {
		if entry.Seq <= previous || entry.Seq > p.HeadSeq {
			return false
		}
		previous = entry.Seq
	}
	// Cursors describe the physical scan, even when every entry was filtered.
	if next := p.NextAfterSeq; next != nil {
		return *next > p.FloorSeq && *next >= previous && *next <= p.HeadSeq && p.HasMore == (*next < p.HeadSeq)
	}
	if next := p.NextBeforeSeq; next != nil {
		return *next > p.FloorSeq && *next <= p.HeadSeq && (len(p.Entries) == 0 || *next <= p.Entries[0].Seq) &&
			p.HasMore == (*next-p.FloorSeq > 1)
	}
	return !p.HasMore
}

func (g *LogGapRange) decode(o object, code string) bool {
	return o.decode(map[string]any{"code": &g.Code, "from_seq": &g.FromSeq, "to_seq": &g.ToSeq}, nil) == nil &&
		g.Code == code && g.FromSeq > 0 && g.FromSeq <= g.ToSeq
}

func decodeLogFrame(kind string, o object) (Frame, error) {
	var id string
	if o.take("subscription_id", &id) != nil || !validRequestID(id) {
		return nil, errLogsFrame
	}
	if kind == "log_entry" {
		var entry diagnostics.Entry
		if o.decode(map[string]any{"entry": &entry}, nil) != nil {
			return nil, errLogsFrame
		}
		return LogEntry{SubscriptionID: id, Entry: entry}, nil
	}
	var gap LogGapRange
	if !gap.decode(o, "slow_consumer") {
		return nil, errLogsFrame
	}
	return LogGap{SubscriptionID: id, LogGapRange: gap}, nil
}
