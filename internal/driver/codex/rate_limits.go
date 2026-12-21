package codex

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// AccountRateLimits contains only quota data. A reset credit's expiry is
// unrelated to the subscription and is deliberately not part of this view.
type AccountRateLimits struct {
	RateLimits          *RateLimitSnapshot           `json:"rateLimits"`
	RateLimitsByLimitID map[string]RateLimitSnapshot `json:"rateLimitsByLimitId"`
}

type RateLimitSnapshot struct {
	LimitID         string                     `json:"limitId"`
	LimitName       string                     `json:"limitName"`
	PlanType        string                     `json:"planType"`
	Primary         *RateLimitWindow           `json:"primary"`
	Secondary       *RateLimitWindow           `json:"secondary"`
	Credits         *CreditsSnapshot           `json:"credits"`
	IndividualLimit *SpendControlLimitSnapshot `json:"individualLimit"`
}

// Nil means unknown. ResetsAt is Unix seconds, not a duration.
type RateLimitWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	RemainingPercent   *float64 `json:"-"`
	WindowDurationMins *int64   `json:"windowDurationMins"`
	ResetsAt           *int64   `json:"resetsAt"`
}

type CreditsSnapshot struct {
	HasCredits *bool  `json:"hasCredits"`
	Unlimited  *bool  `json:"unlimited"`
	Balance    string `json:"balance"`
}

type SpendControlLimitSnapshot struct {
	Unit             string `json:"unit"`
	Limit            string `json:"limit"` // Decimal amount or "unlimited".
	Used             string `json:"used"`
	RemainingPercent *int64 `json:"remainingPercent"`
	ResetsAt         *int64 `json:"resetsAt"` // Unix seconds.
}

var ErrAccountChanged = errors.New("account changed")

func checkAccountChange(m rpcMessage) error {
	if m.Method == "account/updated" && !routeBackground(m) {
		return ErrAccountChanged
	}
	return nil
}

func accountOwner(a providerconfig.Fields) [32]byte {
	userID, _ := a["userId"].(string)
	if a["type"] != "chatgpt" || strings.TrimSpace(userID) == "" {
		return [32]byte{}
	}
	accountID, _ := a["accountId"].(string)
	plan, _ := a["planType"].(string)
	key, _ := json.Marshal([]string{userID, accountID, plan})
	return sha256.Sum256(key)
}

// ReadRateLimits uses a dedicated discovery process, without opening a thread.
func ReadRateLimits(ctx context.Context, launch agentenv.Launch, reuse func([32]byte) bool) (result AccountRateLimits, err error) {
	launch.CodexDiscovery = true
	rpc, err := startAppServer(ctx, launch, nil)
	if err != nil {
		return result, err
	}
	defer func() {
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if e := rpc.shutdown(cleanup).Err; e != nil {
			result, err = AccountRateLimits{}, errors.Join(err, providerapi.WithFailure(e, providerapi.OfficialFailure(ID, "process_exit")))
		}
	}()
	identity := func() (agentenv.Account, error) {
		raw, err := rpc.call(ctx, "account/read", map[string]bool{"refreshToken": false}, checkAccountChange, nil)
		if err != nil {
			return agentenv.Account{}, err
		}
		var response providerconfig.Fields
		if response.UnmarshalJSON(raw) != nil {
			return agentenv.Account{}, discoveryError(errors.New("invalid Codex account response"))
		}
		if account, present := response["account"]; present && account == nil {
			return agentenv.Account{}, providerapi.WithFailure(errors.New("sign in to Codex to read rate limits"), providerapi.OfficialFailure(ID, "not_authenticated"))
		}
		a, ok := response["account"].(providerconfig.Fields)
		if !ok {
			return agentenv.Account{}, discoveryError(errors.New("invalid Codex account"))
		}
		account := accountSummary(a)
		return agentenv.Account{AuthType: account.AuthType, Owner: account.Owner}, nil
	}
	first, err := identity()
	if err != nil {
		return result, err
	}
	// The login type can disprove continuity even if the quota RPC fails.
	// Only a verified owner can authorize reuse.
	if launch.DiscoveryAccount != nil {
		*launch.DiscoveryAccount = first
	}
	if first.Owner != ([32]byte{}) && reuse(first.Owner) {
		return result, nil
	}
	rpc.rateLimits = AccountRateLimits{}
	raw, err := rpc.call(ctx, "account/rateLimits/read", struct{}{}, checkAccountChange, nil)
	if err != nil {
		return AccountRateLimits{}, err
	}
	var reply AccountRateLimits
	if json.Unmarshal(raw, &reply) != nil || reply.RateLimits == nil {
		return AccountRateLimits{}, discoveryError(errors.New("invalid Codex rate limits response"))
	}
	// Notifications received before the reply fill only omitted fields.
	// Give the unkeyed default the same identity as its categorized view.
	id := cmp.Or(reply.RateLimits.LimitID, "codex")
	base := RateLimitSnapshot{LimitID: id}
	if prior := rpc.rateLimits.RateLimits; prior != nil {
		base = base.merged(*prior)
	}
	base = base.merged(rpc.rateLimits.RateLimitsByLimitID[id])
	rpc.rateLimits.RateLimits = new(base.merged(*reply.RateLimits))
	for key, group := range reply.RateLimitsByLimitID {
		if key == "" || group.LimitID != "" && group.LimitID != key {
			return AccountRateLimits{}, discoveryError(errors.New("invalid Codex rate limit group"))
		}
		group.LimitID = key
		rpc.rateLimits.Merge(group)
	}
	current, err := identity()
	if err != nil {
		return AccountRateLimits{}, err
	}
	if current != first {
		return AccountRateLimits{}, ErrAccountChanged
	}
	return rpc.rateLimits, nil
}

// Merge applies a sparse notification to the matching group only. An
// unkeyed update targets the single view, whose ID may be known from a read.
func (r *AccountRateLimits) Merge(update RateLimitSnapshot) {
	id := update.LimitID
	if id == "" || r.RateLimits != nil && id == r.RateLimits.LimitID {
		prev := cmp.Or(r.RateLimits, &RateLimitSnapshot{})
		r.RateLimits = new(prev.merged(update))
		id = r.RateLimits.LimitID
	}
	if id != "" {
		if r.RateLimitsByLimitID == nil {
			r.RateLimitsByLimitID = make(map[string]RateLimitSnapshot)
		}
		prev := r.RateLimitsByLimitID[id]
		if r.RateLimits != nil && r.RateLimits.LimitID == id {
			prev = *r.RateLimits
		}
		update.LimitID = id
		r.RateLimitsByLimitID[id] = prev.merged(update)
	}
}

func (s RateLimitSnapshot) merged(update RateLimitSnapshot) RateLimitSnapshot {
	s.LimitID = cmp.Or(update.LimitID, s.LimitID)
	s.LimitName = cmp.Or(update.LimitName, s.LimitName)
	s.PlanType = cmp.Or(update.PlanType, s.PlanType)
	s.Primary = mergeWindow(s.Primary, update.Primary)
	s.Secondary = mergeWindow(s.Secondary, update.Secondary)
	if c := update.Credits; c != nil {
		prev := cmp.Or(s.Credits, &CreditsSnapshot{})
		s.Credits = &CreditsSnapshot{
			HasCredits: cmp.Or(c.HasCredits, prev.HasCredits), Unlimited: cmp.Or(c.Unlimited, prev.Unlimited),
			Balance: cmp.Or(c.Balance, prev.Balance),
		}
	}
	if l := update.IndividualLimit; l != nil {
		prev := cmp.Or(s.IndividualLimit, &SpendControlLimitSnapshot{})
		s.IndividualLimit = &SpendControlLimitSnapshot{
			Unit: cmp.Or(l.Unit, prev.Unit), Limit: cmp.Or(l.Limit, prev.Limit), Used: cmp.Or(l.Used, prev.Used),
			RemainingPercent: cmp.Or(l.RemainingPercent, prev.RemainingPercent), ResetsAt: cmp.Or(l.ResetsAt, prev.ResetsAt),
		}
	}
	return s
}

func mergeWindow(prev, update *RateLimitWindow) *RateLimitWindow {
	if update == nil {
		return prev
	}
	prev = cmp.Or(prev, &RateLimitWindow{})
	w := &RateLimitWindow{
		UsedPercent:        cmp.Or(update.UsedPercent, prev.UsedPercent),
		WindowDurationMins: cmp.Or(update.WindowDurationMins, prev.WindowDurationMins),
		ResetsAt:           cmp.Or(update.ResetsAt, prev.ResetsAt),
	}
	if w.UsedPercent != nil && *w.UsedPercent >= 0 && *w.UsedPercent <= 100 {
		w.RemainingPercent = new(100 - *w.UsedPercent)
	}
	return w
}
