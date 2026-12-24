package status

// How the limits changed and what each model cost: only the dashboard shows
// them, so Load does not read them.

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// historyStep is the finest time that the history of a quota tells apart.
const historyStep = 15 * time.Minute

// rounding is how much lower the same use can be in another source: one tells
// fractions of a percent, another drops them.
const rounding = 1

// Use is what is known of how much of a quota was used in a stretch of time.
type Use struct {
	From, To time.Time
	Percent  float64
	// Held is set for a time without reads, after one and before the reset: at
	// least this was used.
	Held bool
}

// Model is what one key spent on one model in a period.
type Model struct {
	Name, Key, Currency string
	Spent               Amount
	Requests            int64
	Tokens              Count // input and output
}

// Count is a number that can be unknown, as a whole or in part.
type Count struct {
	Value   int64
	Known   bool // if false, Value means nothing
	Partial bool // some of it may be missing
}

// LoadHistory adds to the providers that Load returned how their limits changed
// in the longest period and what their models cost in each period.
func LoadHistory(ctx context.Context, st *store.Store, providers []Provider, now time.Time) error {
	from := now.AddDate(0, 0, -Periods[len(Periods)-1])
	for i := range providers {
		p := &providers[i]
		p.History = make([][]Use, len(p.Quotas))
		for j, q := range p.Quotas {
			steps, err := st.QuotaHistory(ctx, p.ID, q.Window, from, now, historyStep)
			if err != nil {
				return err
			}
			p.History[j] = uses(steps, now)
		}
		// Only the providers that report their spend have models.
		if !slices.ContainsFunc(p.Spend, func(s Spend) bool { return !s.Estimated }) {
			continue
		}
		for j, days := range Periods {
			rows, err := st.ModelSpend(ctx, p.ID, firstDay(now, days).Format(time.DateOnly), now.UTC().Format(time.DateOnly))
			if err != nil {
				return err
			}
			p.Models[j] = models(rows, p.Spend, j)
		}
	}
	return nil
}

// uses turns the reads of a window into what they tell. A read stands for its
// step. Until a window is reset its use can only grow, so after a read it is at
// least that value, up to the next read, the reset or now. A lower or unknown
// value that comes before the reset denies it. Nothing else is known.
func uses(steps []store.QuotaStep, now time.Time) []Use {
	var all []Use
	for i, s := range steps {
		if s.Peak != nil {
			all = append(all, Use{From: s.Start, To: s.Start.Add(historyStep), Percent: *s.Peak})
		}
		last := s.Last
		if last.UsedPercent == nil || last.ResetsAt.IsZero() {
			continue
		}
		var until time.Time
		if i+1 < len(steps) {
			next := steps[i+1].First
			until = steps[i+1].Start
			switch {
			case !next.At.Before(last.ResetsAt):
				if last.ResetsAt.Before(until) {
					until = last.ResetsAt
				}
			case next.UsedPercent == nil || *next.UsedPercent <= *last.UsedPercent-rounding:
				continue
			}
		} else {
			until = last.ResetsAt
			if now.Before(until) {
				until = now
			}
		}
		if from := s.Start.Add(historyStep); until.After(from) {
			all = append(all, Use{From: from, To: until, Percent: *last.UsedPercent, Held: true})
		}
	}
	return all
}

// models adds up by label and model the rows of one period, so that each key
// and currency totals what spend says it does.
func models(rows []store.ModelSpend, spend []Spend, period int) []Model {
	// Refunds are subtracted from the total of a key, not below zero, and one
	// can belong to another model than its cost: what a model cannot take
	// comes off the most expensive ones.
	type total struct{ key, currency string }
	excess := map[total]money.Micros{}
	for _, r := range rows {
		if r.Net < 0 {
			excess[total{r.Key, r.Currency}] -= r.Net
		}
	}
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b store.ModelSpend) int { return cmp.Compare(b.Net, a.Net) })

	type name struct{ label, model, currency string }
	at := map[name]int{}
	var all []Model
	for _, r := range rows {
		k := total{r.Key, r.Currency}
		net := max(r.Net, 0)
		taken := min(net, excess[k])
		net -= taken
		excess[k] -= taken

		n := name{r.Label, r.Model, r.Currency}
		i, found := at[n]
		if !found {
			i = len(all)
			at[n] = i
			all = append(all, Model{Name: r.Model, Key: r.Label, Currency: r.Currency,
				Spent: Amount{Known: true, Partial: partialKey(spend, r.Currency, r.Label, period)}})
		}
		m := &all[i]
		m.Spent.Value += net
		m.Requests += r.Requests
		// Two keys can share a label: what one does not know is missing.
		m.Tokens.Partial = m.Tokens.Partial || r.TokensPartial || !r.TokensKnown
		if r.TokensKnown {
			m.Tokens.Value += r.Tokens
			m.Tokens.Known = true
		}
	}
	slices.SortStableFunc(all, func(a, b Model) int {
		return cmp.Or(cmp.Compare(b.Spent.Value, a.Spent.Value), cmp.Compare(b.Requests, a.Requests),
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key, b.Key))
	})
	return all
}

// partialKey tells whether some of the spend of the keys with a label may be
// missing from a period.
func partialKey(spend []Spend, currency, label string, period int) bool {
	for _, s := range spend {
		for _, k := range s.Keys {
			if s.Currency == currency && k.Label == label {
				return k.Amounts[period].Partial
			}
		}
	}
	return false
}
