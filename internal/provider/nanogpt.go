package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	nanoGPTAPI = "https://api.nano-gpt.com"
	// How many UTC days of spend are read, today included.
	spendDays = 31
)

// nanoGPT reads one account through one or more keys. The balance and the
// subscription belong to the account, the spend to each key.
type nanoGPT struct{ adapter }

func (nanoGPT) ID() string { return "nanogpt" }

func (n nanoGPT) Collect(ctx context.Context) []Read {
	today := n.now().UTC()
	spend := n.spend(today.AddDate(0, 0, 1-spendDays).Format(time.DateOnly), today.Format(time.DateOnly))

	reads := make([]Read, 2+len(n.credentials))
	perKey := reads[2:]
	tasks := []func(){
		func() { reads[0] = n.account(ctx, n.balance()) },
		func() { reads[1] = n.account(ctx, n.subscription()) },
	}
	for i, c := range n.credentials {
		if n.skip(SourceSpend, c.Label) {
			continue
		}
		tasks = append(tasks, func() {
			perKey[i] = n.read(ctx, spend, c)
			perKey[i].Label = c.Label
			// Not when the answer came: past midnight it would seem to cover
			// a day that was not asked for.
			perKey[i].At = today
		})
	}
	atOnce(tasks...)

	// The same key under two labels must count once.
	seen := map[string]bool{}
	for i := range perKey {
		if s := perKey[i].Spend; s != nil {
			if seen[s.Key] {
				perKey[i].Spend = nil
			}
			seen[s.Key] = true
		}
	}
	return tried(reads)
}

func (n nanoGPT) balance() source {
	return source{
		name:   SourceBalance,
		method: http.MethodPost,
		url:    nanoGPTAPI + "/api/check-balance",
		header: func(key string) http.Header { return http.Header{"X-Api-Key": {key}} },
		parse: func(body []byte, r *Read) bool {
			var answer struct {
				USD string `json:"usd_balance"`
			}
			if json.Unmarshal(body, &answer) != nil {
				return false
			}
			total, ok := amount(answer.USD)
			if !ok {
				return false
			}
			r.Balances = []Balance{{Currency: "USD", Total: total}}
			return true
		},
	}
}

type nanoQuota struct {
	PercentUsed json.Number `json:"percentUsed"` // a fraction
	ResetAt     json.Number `json:"resetAt"`     // Unix milliseconds
	Degraded    bool        `json:"degraded"`
}

func (n nanoGPT) subscription() source {
	return source{
		name:   SourceSubscription,
		method: http.MethodGet,
		url:    nanoGPTAPI + "/api/subscription/v1/usage",
		header: bearer,
		parse: func(body []byte, r *Read) bool {
			var answer struct {
				Active *bool      `json:"active"`
				State  string     `json:"state"`
				Day    *nanoQuota `json:"dailyInputTokens"`
				Week   *nanoQuota `json:"weeklyInputTokens"`
				Images *nanoQuota `json:"dailyImages"`
			}
			if json.Unmarshal(body, &answer) != nil {
				return false
			}

			state := SubUnknown
			switch {
			case answer.Active == nil:
			case *answer.Active && (answer.State == "active" || answer.State == "grace"):
				state = SubActive
			case !*answer.Active && answer.State == "inactive":
				state = SubInactive
			}
			r.Subscription = &Subscription{State: state}
			// Without a subscription the quotas are still filled in: ignore them.
			if state != SubActive {
				return true
			}

			for _, q := range []struct {
				window string
				quota  *nanoQuota
			}{{"day", answer.Day}, {"week", answer.Week}, {"images", answer.Images}} {
				if q.quota == nil {
					continue // not applicable
				}
				used, ok := percent(q.quota.PercentUsed, 100)
				if !ok {
					return false
				}
				if q.quota.Degraded {
					used = nil
				}
				resets, ok := unixMillis(q.quota.ResetAt)
				if !ok {
					return false
				}
				r.Quotas = append(r.Quotas, Quota{Window: q.window, UsedPercent: used, ResetsAt: resets})
			}
			return true
		},
	}
}

// unixMillis reads a time that can be unknown.
func unixMillis(n json.Number) (time.Time, bool) {
	if n == "" {
		return time.Time{}, true
	}
	ms, ok := whole(n)
	t := time.UnixMilli(ms).UTC()
	// Later years cannot be written as a timestamp.
	if !ok || ms == 0 || t.Year() > 9999 {
		return time.Time{}, false
	}
	return t, true
}

// spend asks for the days from from to to, both included.
func (n nanoGPT) spend(from, to string) source {
	return source{
		name:   SourceSpend,
		method: http.MethodGet,
		url:    nanoGPTAPI + "/api/v1/usage",
		query:  url.Values{"from": {from}, "to": {to}, "group_by": {"day,model"}},
		header: bearer,
		parse: func(body []byte, r *Read) bool {
			var answer struct {
				APIKey struct {
					ID json.Number `json:"id"`
				} `json:"apiKey"`
				From string `json:"from"`
				To   string `json:"to"`
				// Decoded one at a time, after counting them: a small body can
				// have a great many empty rows.
				ByDayModel []json.RawMessage `json:"byDayModel"`
			}
			if json.Unmarshal(body, &answer) != nil {
				return false
			}
			id, ok := whole(answer.APIKey.ID)
			if !ok || answer.From != from || answer.To != to ||
				answer.ByDayModel == nil || len(answer.ByDayModel) > maxRows {
				return false
			}

			spend := &Spend{Key: strconv.FormatInt(id, 10), From: from, To: to}
			seen := map[[2]string]bool{}
			for _, raw := range answer.ByDayModel {
				var row struct {
					Date        string      `json:"date"`
					Model       string      `json:"model"`
					CostUSD     json.Number `json:"costUsd"`
					RefundedUSD json.Number `json:"refundedUsd"`
					Requests    json.Number `json:"requests"`
					Input       json.Number `json:"inputTokens"`
					Output      json.Number `json:"outputTokens"`
					Reasoning   json.Number `json:"reasoningTokens"`
					CacheRead   json.Number `json:"cacheReadInputTokens"`
					CacheWrite  json.Number `json:"cacheCreationInputTokens"`
				}
				if json.Unmarshal(raw, &row) != nil {
					return false
				}
				// Dates in this format sort like the days they stand for.
				if _, err := time.Parse(time.DateOnly, row.Date); err != nil || row.Date < from || row.Date > to {
					return false
				}
				model, ok := n.text(row.Model)
				if !ok || seen[[2]string{row.Date, model}] {
					return false
				}
				seen[[2]string{row.Date, model}] = true

				out := SpendRow{Day: row.Date, Model: model, Currency: "USD"}
				var valid [8]bool
				out.Cost, valid[0] = cost(row.CostUSD)
				out.Refunded, valid[1] = cost(row.RefundedUSD)
				out.Requests, valid[2] = count(row.Requests)
				out.Tokens.Input, valid[3] = optionalCount(row.Input)
				out.Tokens.Output, valid[4] = optionalCount(row.Output)
				out.Tokens.Reasoning, valid[5] = optionalCount(row.Reasoning)
				out.Tokens.CacheRead, valid[6] = optionalCount(row.CacheRead)
				out.Tokens.CacheWrite, valid[7] = optionalCount(row.CacheWrite)
				if valid != [8]bool{true, true, true, true, true, true, true, true} {
					return false
				}
				spend.Rows = append(spend.Rows, out)
			}
			r.Spend = spend
			return true
		},
	}
}
