package status

import (
	"cmp"
	"encoding/json"
	"io"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
)

// The document of WriteJSON is read by other programs. Adding a field is fine;
// removing one or changing its meaning needs a new version.
//
// What is not known is null, never zero and never missing. Times are in UTC.
type document struct {
	Version     int            `json:"version"`
	GeneratedAt *time.Time     `json:"generated_at"`
	Providers   []jsonProvider `json:"providers"`
}

const documentVersion = 1

type jsonProvider struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Plan         *string           `json:"plan"`
	Subscription *jsonSubscription `json:"subscription"`
	Quotas       []jsonQuota       `json:"quotas"`
	Balances     []jsonBalance     `json:"balances"`
	Spend        []jsonSpend       `json:"spend"`
	Problems     []jsonProblem     `json:"problems"`
	// Hint says how to get the first values, if nothing was ever read.
	Hint *string `json:"hint"`
}

type jsonSubscription struct {
	State      string     `json:"state"` // active, inactive or unknown
	ObservedAt *time.Time `json:"observed_at"`
}

type jsonQuota struct {
	Window      string     `json:"window"`
	UsedPercent *float64   `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at"`
	ObservedAt  *time.Time `json:"observed_at"`
}

// Amounts are whole millionths of the currency, so that they stay exact.
type jsonBalance struct {
	Currency    string       `json:"currency"`
	TotalMicros money.Micros `json:"total_micros"`
	ObservedAt  *time.Time   `json:"observed_at"`
}

type jsonSpend struct {
	Currency  string       `json:"currency"`
	Estimated bool         `json:"estimated"` // deduced from the balance
	ReadAt    *time.Time   `json:"read_at"`
	Periods   []jsonPeriod `json:"periods"`
	Keys      []jsonKey    `json:"keys"`
}

type jsonKey struct {
	Label   string       `json:"label"`
	ReadAt  *time.Time   `json:"read_at"`
	Periods []jsonPeriod `json:"periods"`
}

type jsonPeriod struct {
	Days         int           `json:"days"` // UTC days, today included
	AmountMicros *money.Micros `json:"amount_micros"`
	Partial      bool          `json:"partial"` // some of the spend may be missing
	Since        *time.Time    `json:"since"`   // if so, what is missing is before this
}

type jsonProblem struct {
	Source  string     `json:"source"`
	Label   string     `json:"label"`
	Problem string     `json:"problem"` // for people: the text can change
	TriedAt *time.Time `json:"tried_at"`
	OKAt    *time.Time `json:"ok_at"`
}

// WriteJSON prints the state for other programs to read.
func WriteJSON(w io.Writer, providers []Provider, now time.Time) error {
	// Lists are made, so that an empty one is [] and not null.
	doc := document{Version: documentVersion, GeneratedAt: utc(now), Providers: make([]jsonProvider, 0, len(providers))}
	for _, p := range providers {
		out := jsonProvider{
			ID: p.ID, Name: p.Name,
			Quotas:   make([]jsonQuota, 0, len(p.Quotas)),
			Balances: make([]jsonBalance, 0, len(p.Balances)),
			Spend:    make([]jsonSpend, 0, len(p.Spend)),
			Problems: []jsonProblem{},
		}
		plan := p.Plan
		if sub := p.Subscription; sub != nil {
			plan = cmp.Or(sub.Plan, plan)
			out.Subscription = &jsonSubscription{State: string(sub.State), ObservedAt: utc(sub.ObservedAt)}
		}
		if plan != "" {
			out.Plan = &plan
		}
		if len(p.Reads) == 0 {
			out.Hint = &p.Hint
		}
		for _, q := range p.Quotas {
			out.Quotas = append(out.Quotas, jsonQuota{q.Window, q.UsedPercent, utc(q.ResetsAt), utc(q.ObservedAt)})
		}
		for _, b := range p.Balances {
			out.Balances = append(out.Balances, jsonBalance{b.Currency, b.Total, utc(b.ObservedAt)})
		}
		for _, s := range p.Spend {
			spend := jsonSpend{
				Currency: s.Currency, Estimated: s.Estimated, ReadAt: utc(s.ReadAt),
				Periods: periods(s.Total), Keys: make([]jsonKey, 0, len(s.Keys)),
			}
			for _, k := range s.Keys {
				spend.Keys = append(spend.Keys, jsonKey{k.Label, utc(k.ReadAt), periods(k.Amounts)})
			}
			out.Spend = append(out.Spend, spend)
		}
		for _, r := range p.Reads {
			if r.Problem != "" {
				out.Problems = append(out.Problems, jsonProblem{r.Source, r.Label, r.Problem, utc(r.TriedAt), utc(r.OKAt)})
			}
		}
		doc.Providers = append(doc.Providers, out)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func periods(all Amounts) []jsonPeriod {
	out := make([]jsonPeriod, 0, len(all))
	for i, a := range all {
		p := jsonPeriod{Days: Periods[i], Partial: a.Partial || !a.Since.IsZero(), Since: utc(a.Since)}
		if a.Known {
			p.AmountMicros = &a.Value
		}
		out = append(out, p)
	}
	return out
}

// utc returns the time in whole seconds, or nil for the zero time.
func utc(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}
