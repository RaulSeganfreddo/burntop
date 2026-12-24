// Package status describes the current state of every provider that is on. It
// reads only the store.
package status

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// Periods are how many UTC days each amount of spend covers, today included.
var Periods = [...]int{1, 7, 30}

// ChartDays is how many UTC days have an amount of their own, today included.
const ChartDays = 30

// Provider is the state of one provider.
type Provider struct {
	ID, Name string
	Plan     string // from the configuration, if the store has none
	Hint     string // how to get the first values
	store.View
	Spend []Spend // by currency; empty if nothing is known about the spend

	// Only LoadHistory sets these.
	History [][]Use               // one for each of Quotas, oldest first
	Models  [len(Periods)][]Model // by spend, the highest first
}

// Spend is what was spent in one currency.
type Spend struct {
	Currency  string
	Estimated bool // deduced from the balance, not reported by the provider
	ReadAt    time.Time
	Total     Amounts
	Keys      []KeySpend // only for the providers that report spend per key
	// Daily has one amount for each of the last ChartDays days, oldest first.
	Daily [ChartDays]Amount
}

// KeySpend is what the keys with one label spent.
type KeySpend struct {
	Label  string
	ReadAt time.Time
	Amounts
}

// Amounts has one amount for each of Periods.
type Amounts [len(Periods)]Amount

// Amount is the spend of one period.
type Amount struct {
	Value money.Micros
	Known bool // if false, Value means nothing
	// Partial is set if some of the spend may be missing.
	Partial bool
	// Since is set if the spend before that time is not known.
	Since time.Time
}

// Load returns the state of the providers that are on. Without a
// configuration file, those that were never read are left out.
func Load(ctx context.Context, cfg config.Config, st *store.Store, now time.Time) ([]Provider, error) {
	var all []Provider
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		view, err := st.Latest(ctx, p.ID, now)
		if err != nil {
			return nil, err
		}
		perKey := len(view.Keys) > 0 || slices.ContainsFunc(view.Reads, isSpend)
		// A label that is no longer in the configuration is not read any
		// more: its last problem would stay forever.
		saved := limitsSaved(view.Reads)
		view.Reads = slices.DeleteFunc(view.Reads, func(r store.ReadStatus) bool {
			return isSpend(r) && !configured(p, r.Label) || irrelevant(r, p, saved, now)
		})
		if cfg.Default && len(view.Reads) == 0 {
			continue
		}

		current := Provider{ID: p.ID, Name: p.Name, Plan: p.Plan, Hint: p.Hint(), View: view}
		if perKey {
			current.Spend, err = reported(ctx, st, p, view, now)
		} else {
			current.Spend, err = estimated(ctx, st, p.ID, view, now)
		}
		if err != nil {
			return nil, err
		}
		all = append(all, current)
	}
	return all, nil
}

func isSpend(r store.ReadStatus) bool { return r.Source == provider.SourceSpend }

// irrelevant tells whether a read says nothing to the user. That is so for the
// start of a run, and for asking for the limits if it was turned off,
// it is probably still running, or the limits have arrived another way since it
// failed. A cost stays in sight.
func irrelevant(r store.ReadStatus, p config.Provider, saved, now time.Time) bool {
	if r.Source == provider.SourceRefresh {
		return true
	}
	if r.Source != provider.SourceUsage {
		return false
	}
	running := r.Problem == provider.ProblemUnfinished && now.Sub(r.TriedAt) < time.Minute
	return p.NoUsageCommand || running || r.Problem != provider.ProblemCost && saved.After(r.TriedAt)
}

// limitsSaved returns when a limit of a window was last saved, or the zero time.
func limitsSaved(reads []store.ReadStatus) time.Time {
	var last time.Time
	for _, r := range reads {
		if (r.Source == provider.SourceLimit5h || r.Source == provider.SourceLimit7d) && r.OKAt.After(last) {
			last = r.OKAt
		}
	}
	return last
}

func configured(p config.Provider, label string) bool {
	return slices.ContainsFunc(p.Keys, func(k config.Key) bool { return k.Label == label })
}

// firstDay is when a period of that many UTC days started.
func firstDay(now time.Time, days int) time.Time {
	return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-days)
}

// reported adds up the spend that the provider reports for each key.
func reported(ctx context.Context, st *store.Store, p config.Provider, view store.View, now time.Time) ([]Spend, error) {
	var rows [len(Periods)][]store.KeySpend
	var currencies []string
	for i, days := range Periods {
		var err error
		rows[i], err = st.Spend(ctx, p.ID, firstDay(now, days).Format(time.DateOnly), now.UTC().Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		for _, row := range rows[i] {
			currencies = append(currencies, row.Currency)
		}
	}
	if len(currencies) == 0 {
		// Nothing was spent: the balance tells in which currency.
		for _, b := range view.Balances {
			currencies = append(currencies, b.Currency)
		}
	}

	daily, err := st.DailySpend(ctx, p.ID, firstDay(now, ChartDays).Format(time.DateOnly), now.UTC().Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	readAt := lastReads(p, view)
	var all []Spend
	for _, currency := range distinct(currencies) {
		spend := Spend{Currency: currency}
		for _, label := range slices.Sorted(maps.Keys(readAt)) {
			key := KeySpend{Label: label, ReadAt: readAt[label]}
			spent := false
			for i, days := range Periods {
				a := &key.Amounts[i]
				a.Known = !key.ReadAt.Before(firstDay(now, days))
				a.Partial = key.ReadAt.Before(firstDay(now, 1))
				for _, row := range rows[i] {
					if row.Label == label && row.Currency == currency {
						a.Value += row.Net
						spent = true
					}
				}
			}
			// A key that was removed stays only as long as its spend does.
			if spent || configured(p, label) {
				spend.Keys = append(spend.Keys, key)
			}
		}
		spend.addUp(p)
		spend.addUpDays(p, daily, now)
		all = append(all, spend)
	}
	return all, nil
}

// lastReads returns when the spend of each label was last read, or the zero
// time if it never was. Two keys have the same label if one replaced the other.
func lastReads(p config.Provider, view store.View) map[string]time.Time {
	readAt := map[string]time.Time{}
	for _, k := range view.Keys {
		if k.ReadAt.After(readAt[k.Label]) {
			readAt[k.Label] = k.ReadAt
		}
	}
	for _, k := range p.Keys {
		_, found := readAt[k.Label]
		// A label that was read but has no key of its own repeats the key of
		// another label, and counts there. Both were read at the same time: an
		// older read is of a key that has moved to another label since.
		repeated := slices.ContainsFunc(view.Reads, func(r store.ReadStatus) bool {
			return isSpend(r) && r.Label == k.Label && r.Problem == "" &&
				slices.ContainsFunc(view.Keys, func(key store.KeyStatus) bool { return key.ReadAt.Equal(r.OKAt) })
		})
		if !found && !repeated {
			readAt[k.Label] = time.Time{}
		}
	}
	return readAt
}

// addUp sets the total. The keys that are no longer in the configuration add
// what they are known to have spent, but do not make the total partial or old:
// the user chose to stop counting them.
func (s *Spend) addUp(p config.Provider) {
	for _, key := range s.Keys {
		counts := configured(p, key.Label)
		if counts && !key.ReadAt.IsZero() && (s.ReadAt.IsZero() || key.ReadAt.Before(s.ReadAt)) {
			s.ReadAt = key.ReadAt
		}
		for i, a := range key.Amounts {
			total := &s.Total[i]
			if a.Known {
				total.Value += a.Value
			}
			total.Known = total.Known || a.Known
			total.Partial = total.Partial || counts && (a.Partial || !a.Known)
		}
	}
	if s.ReadAt.IsZero() {
		// No current key was read yet: what is known comes from the old ones.
		for _, key := range s.Keys {
			if key.ReadAt.After(s.ReadAt) {
				s.ReadAt = key.ReadAt
			}
		}
	}
}

// addUpDays sets the amount of each day, with the rules of addUp: a day is
// known if the spend was read on it or later, and may be incomplete if that was
// not after it ended. Refunds larger than the cost of their day are lost here,
// so the days can add up to more than the total of a period.
func (s *Spend) addUpDays(p config.Provider, rows []store.DaySpend, now time.Time) {
	for i := range s.Daily {
		start := firstDay(now, ChartDays-i)
		day := &s.Daily[i]
		for _, key := range s.Keys {
			known := !key.ReadAt.Before(start)
			ended := i < ChartDays-1
			day.Partial = day.Partial || configured(p, key.Label) &&
				(!known || ended && key.ReadAt.Before(start.AddDate(0, 0, 1)))
			if !known {
				continue
			}
			day.Known = true
			for _, row := range rows {
				if row.Day == start.Format(time.DateOnly) && row.Label == key.Label && row.Currency == s.Currency {
					day.Value += row.Net
				}
			}
		}
	}
}

// estimated deduces the spend from the changes of the balance.
func estimated(ctx context.Context, st *store.Store, id string, view store.View, now time.Time) ([]Spend, error) {
	var all []Spend
	for _, b := range view.Balances {
		all = append(all, Spend{Currency: b.Currency, Estimated: true, ReadAt: b.ObservedAt})
	}
	for i, days := range Periods {
		from := firstDay(now, days)
		// The end is not included: go past the last sample.
		estimates, err := st.EstimatedSpend(ctx, id, from, now.Add(time.Millisecond))
		if err != nil {
			return nil, err
		}
		for j := range all {
			for _, e := range estimates {
				if e.Currency == all[j].Currency {
					all[j].Total[i] = Amount{
						Value:   e.Spent,
						Known:   !all[j].ReadAt.Before(from),
						Partial: all[j].ReadAt.Before(firstDay(now, 1)),
						Since:   e.Since,
					}
				}
			}
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	days, err := st.EstimatedDailySpend(ctx, id, firstDay(now, ChartDays), now.Add(time.Millisecond))
	if err != nil {
		return nil, err
	}
	for j := range all {
		for i := range all[j].Daily {
			start := firstDay(now, ChartDays-i)
			for _, e := range days {
				if e.Day != start.Format(time.DateOnly) || e.Currency != all[j].Currency {
					continue
				}
				// The day of the last read can have more, unless it goes on.
				last := i < ChartDays-1 && all[j].ReadAt.Before(start.AddDate(0, 0, 1))
				all[j].Daily[i] = Amount{Value: e.Spent, Known: true, Partial: e.Partial || last, Since: e.Since}
			}
		}
	}
	return all, nil
}

// distinct sorts the names and drops the repeated ones.
func distinct(names []string) []string {
	names = slices.Clone(names)
	slices.Sort(names)
	return slices.Compact(names)
}
