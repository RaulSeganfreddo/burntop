package status

import (
	"reflect"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// All values below are made up.

func TestWhatTheReadsOfAQuotaTell(t *testing.T) {
	now := today.Add(12 * time.Hour)
	at := func(minutes int) time.Time { return today.Add(time.Duration(minutes) * time.Minute) }
	percent := func(v float64) *float64 { return &v }
	// step is one read, in its quarter of an hour.
	step := func(minutes int, used *float64, resets time.Time) store.QuotaStep {
		read := store.QuotaRead{At: at(minutes), UsedPercent: used, ResetsAt: resets}
		return store.QuotaStep{Start: at(minutes / 15 * 15), First: read, Last: read, Peak: used}
	}
	read := func(minutes int, percent float64) Use {
		return Use{From: at(minutes), To: at(minutes + 15), Percent: percent}
	}
	held := func(from, to int, percent float64) Use {
		return Use{From: at(from), To: at(to), Percent: percent, Held: true}
	}
	reset := at(600)

	for name, c := range map[string]struct {
		steps []store.QuotaStep
		want  []Use
	}{
		"nothing": {},
		"between two reads of a window, and after the newest until now": {
			[]store.QuotaStep{step(0, percent(10), at(900)), step(60, percent(10), at(900))},
			[]Use{read(0, 10), held(15, 60, 10), read(60, 10), held(75, 720, 10)},
		},
		"after the newest until its reset": {
			[]store.QuotaStep{step(0, percent(10), reset)},
			[]Use{read(0, 10), held(15, 600, 10)},
		},
		"lower: not the same window": {
			[]store.QuotaStep{step(0, percent(10), reset), step(60, percent(9), at(60))},
			[]Use{read(0, 10), read(60, 9)},
		},
		"the same, told without its fraction": {
			[]store.QuotaStep{step(0, percent(23.5), reset), step(60, percent(23), at(75))},
			[]Use{read(0, 23.5), held(15, 60, 23.5), read(60, 23)},
		},
		"after the reset: not the same window": {
			[]store.QuotaStep{step(0, percent(10), at(45)), step(45, percent(20), at(45))},
			[]Use{read(0, 10), held(15, 45, 10), read(45, 20)},
		},
		"until its reset, whenever the next window is read": {
			[]store.QuotaStep{step(0, percent(10), at(100)), step(300, percent(5), at(315))},
			[]Use{read(0, 10), held(15, 100, 10), read(300, 5)},
		},
		"no reset time is never held": {
			[]store.QuotaStep{step(0, percent(10), time.Time{}), step(60, percent(20), time.Time{})},
			[]Use{read(0, 10), read(60, 20)},
		},
		"unknown use is never held, nor up to": {
			[]store.QuotaStep{step(0, percent(10), reset), step(60, nil, reset), step(120, percent(20), at(135))},
			[]Use{read(0, 10), read(120, 20)},
		},
	} {
		if got := uses(c.steps, now); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestLoadHistory(t *testing.T) {
	st := newStore(t)
	p := config.Provider{ID: "test", Enabled: true, Keys: []config.Key{{Label: "work"}, {Label: "home"}}}
	at := today.Add(11 * time.Hour)
	n := func(v int64) *int64 { return &v }
	row := func(ago int, model, currency string, c, refunded money.Micros, requests int64, tokens *int64) provider.SpendRow {
		r := cost(ago, model, currency, c, refunded)
		r.Requests, r.Tokens = requests, provider.Tokens{Input: tokens, Output: tokens}
		return r
	}
	save(t, st, "test", spendRead(at, "work", "1",
		row(0, "small", "USD", 100, 0, 5, n(10)),
		row(0, "large", "USD", 500, 0, 1, n(100)),
		// A refund larger than the cost of its model comes off the others.
		row(0, "refunded", "USD", 10, 210, 1, nil),
		row(0, "euro", "EUR", 7, 0, 1, n(1)),
		row(3, "large", "USD", 1000, 0, 2, nil),
		row(40, "large", "USD", 9999, 0, 2, n(1)),
	))
	// A key that was replaced and one of another label, with the same model.
	save(t, st, "test", spendRead(at.Add(-48*time.Hour), "home", "2", row(3, "large", "USD", 40, 0, 4, n(3))))
	quota := func(at time.Time, used float64) {
		save(t, st, "test", provider.Read{Source: provider.SourceQuota, At: at,
			Quotas: []provider.Quota{{Window: "week", UsedPercent: &used, ResetsAt: today.AddDate(0, 0, 3)}}})
	}
	quota(today.AddDate(0, 0, -40), 1)
	quota(at, 20)

	cfg := config.Config{Providers: []config.Provider{p}}
	now := today.Add(12 * time.Hour)
	providers, err := Load(t.Context(), cfg, st, now)
	if err != nil || len(providers) != 1 {
		t.Fatal(providers, err)
	}
	if providers[0].History != nil || providers[0].Models[0] != nil {
		t.Fatal("Load read the history")
	}
	if err := LoadHistory(t.Context(), st, providers, now); err != nil {
		t.Fatal(err)
	}
	got := providers[0]

	want := []Use{
		// Held from a read before the range, of the same window.
		{From: today.AddDate(0, 0, -40).Add(15 * time.Minute), To: at, Percent: 1, Held: true},
		{From: at, To: at.Add(15 * time.Minute), Percent: 20},
		{From: at.Add(15 * time.Minute), To: now, Percent: 20, Held: true},
	}
	if len(got.History) != 1 || !reflect.DeepEqual(got.History[0], want) {
		t.Errorf("history %v", got.History)
	}

	known := func(v money.Micros) Amount { return Amount{Value: v, Known: true} }
	full := func(v int64) Count { return Count{Value: v, Known: true} }
	today := []Model{
		{Name: "large", Key: "work", Currency: "USD", Spent: known(300), Requests: 1, Tokens: full(200)},
		{Name: "small", Key: "work", Currency: "USD", Spent: known(100), Requests: 5, Tokens: full(20)},
		{Name: "euro", Key: "work", Currency: "EUR", Spent: known(7), Requests: 1, Tokens: full(2)},
		{Name: "refunded", Key: "work", Currency: "USD", Spent: known(0), Requests: 1, Tokens: Count{Partial: true}},
	}
	if !reflect.DeepEqual(got.Models[0], today) {
		t.Errorf("today: %+v", got.Models[0])
	}
	month := got.Models[2]
	if len(month) != 5 || month[0].Name != "large" || month[0].Key != "work" || month[0].Spent != known(1300) ||
		month[0].Tokens != (Count{Value: 200, Known: true, Partial: true}) {
		t.Errorf("30 days: %+v", month)
	}
	// The key that was not read today: what it spent may be incomplete.
	if month[2].Key != "home" || month[2].Spent != (Amount{Value: 40, Known: true, Partial: true}) {
		t.Errorf("30 days: %+v", month[2])
	}
	// Each period adds up to the total of the details.
	for _, s := range got.Spend {
		for i := range Periods {
			var sum money.Micros
			for _, m := range got.Models[i] {
				if m.Currency == s.Currency {
					sum += m.Spent.Value
				}
			}
			if sum != s.Total[i].Value {
				t.Errorf("%s, %d days: models %d, total %d", s.Currency, Periods[i], sum, s.Total[i].Value)
			}
		}
	}
}
