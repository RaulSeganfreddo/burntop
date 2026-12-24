package store

import (
	"database/sql"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

func ptr[T any](v T) *T { return &v }

// dump returns every row of every table, to check that nothing changed.
func dump(t *testing.T, s *Store) []string {
	t.Helper()
	var all []string
	for _, table := range []string{"reads", "subscriptions", "quota_samples", "balance_samples", "keys", "daily_spend", "sessions"} {
		all = append(all, dumpTable(t, s, table)...)
	}
	return all
}

func dumpTable(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := list(t.Context(), s.db, func(rows *sql.Rows, line *string) error {
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(sql.NullString)
		}
		err = rows.Scan(values...)
		*line = table
		for _, v := range values {
			n := v.(*sql.NullString)
			if n.Valid {
				*line += "|" + n.String
			} else {
				*line += "|NULL"
			}
		}
		return err
	}, "SELECT * FROM "+table)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(rows)
	return rows
}

func quotas(at time.Time, q ...provider.Quota) provider.Read {
	return provider.Read{
		Source:       provider.SourceQuota,
		At:           at,
		Subscription: &provider.Subscription{State: provider.SubActive, Plan: "made-up"},
		Quotas:       q,
	}
}

func spend(at time.Time, label, key, from, to string, rows ...provider.SpendRow) provider.Read {
	return provider.Read{
		Source: provider.SourceSpend,
		Label:  label,
		At:     at,
		Spend:  &provider.Spend{Key: key, From: from, To: to, Rows: rows},
	}
}

func row(day, model string, cost, refunded money.Micros) provider.SpendRow {
	return provider.SpendRow{Day: day, Model: model, Currency: "USD", Cost: cost, Refunded: refunded, Requests: 1}
}

func spent(t *testing.T, s *Store, from, to string) []KeySpend {
	t.Helper()
	got, err := s.Spend(t.Context(), "test", from, to)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func estimated(t *testing.T, s *Store, from, to time.Time) []Estimate {
	t.Helper()
	got, err := s.EstimatedSpend(t.Context(), "test", from, to)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestNothingRead(t *testing.T) {
	s := newStore(t)
	equal(t, latest(t, s, t0), View{})
	equal(t, spent(t, s, "2030-01-01", "2030-01-31"), []KeySpend(nil))
	equal(t, estimated(t, s, t0, t0.Add(time.Hour)), []Estimate(nil))
}

func TestSaveTwice(t *testing.T) {
	s := newStore(t)
	bal := balance(t0, 5*money.Unit)
	bal.Balances[0].Granted = ptr(money.Micros(2))
	reads := []provider.Read{
		bal,
		quotas(t0, provider.Quota{Window: "5h", UsedPercent: ptr(10.5), ResetsAt: t0.Add(time.Hour)}),
		spend(t0, "coding", "k1", "2030-01-09", "2030-01-10", row("2030-01-10", "m", 100, 0)),
		{Source: provider.SourceSubscription, At: t0, Problem: "made-up problem"},
	}
	save(t, s, reads...)
	before := dump(t, s)
	save(t, s, reads...)
	equal(t, dump(t, s), before)
	equal(t, spent(t, s, "2030-01-01", "2030-01-31"),
		[]KeySpend{{Key: "k1", Label: "coding", Currency: "USD", Net: 100, Requests: 1}})
}

func TestLatest(t *testing.T) {
	s := newStore(t)
	bal := balance(t0, 5*money.Unit)
	bal.Balances = []provider.Balance{
		{Currency: "USD", Total: 7, Granted: ptr(money.Micros(3)), ToppedUp: ptr(money.Micros(4))},
		{Currency: "CNY", Total: 9},
	}
	week := provider.Quota{Window: "week", ResetsAt: t0.Add(time.Hour)}
	hours := provider.Quota{Window: "5h", UsedPercent: ptr(120.0)}
	save(t, s, bal, quotas(t0, week, hours))

	equal(t, latest(t, s, t0), View{
		Subscription: &Subscription{provider.Subscription{State: provider.SubActive, Plan: "made-up"}, t0},
		Quotas:       []Quota{{hours, t0}, {week, t0}},
		Balances:     []Balance{{bal.Balances[1], t0}, {bal.Balances[0], t0}},
		Reads: []ReadStatus{
			{Source: provider.SourceBalance, TriedAt: t0, OKAt: t0},
			{Source: provider.SourceQuota, TriedAt: t0, OKAt: t0},
		},
	})
}

func TestFailedReadKeepsValues(t *testing.T) {
	s := newStore(t)
	q := provider.Quota{Window: "5h", UsedPercent: ptr(40.0)}
	save(t, s, balance(t0, 7), quotas(t0, q),
		spend(t0, "coding", "k1", "2030-01-10", "2030-01-10", row("2030-01-10", "m", 100, 0)))
	good := latest(t, s, t0)

	later := t0.Add(time.Hour)
	for _, source := range []string{provider.SourceBalance, provider.SourceQuota, provider.SourceSpend} {
		label := ""
		if source == provider.SourceSpend {
			label = "coding"
		}
		save(t, s, provider.Read{Source: source, Label: label, At: later, Problem: "made-up problem"})
	}

	got := latest(t, s, later)
	equal(t, got.Quotas, good.Quotas)
	equal(t, got.Balances, good.Balances)
	equal(t, got.Subscription, good.Subscription)
	equal(t, got.Reads, []ReadStatus{
		{Source: provider.SourceBalance, TriedAt: later, OKAt: t0, Problem: "made-up problem"},
		{Source: provider.SourceQuota, TriedAt: later, OKAt: t0, Problem: "made-up problem"},
		{Source: provider.SourceSpend, Label: "coding", TriedAt: later, OKAt: t0, Problem: "made-up problem"},
	})
	equal(t, len(spent(t, s, "2030-01-10", "2030-01-10")), 1)

	// The next success clears the problem.
	save(t, s, balance(later.Add(time.Hour), 6))
	equal(t, latest(t, s, later).Reads[0],
		ReadStatus{Source: provider.SourceBalance, TriedAt: later.Add(time.Hour), OKAt: later.Add(time.Hour)})
}

func TestNeverSucceeded(t *testing.T) {
	s := newStore(t)
	save(t, s, provider.Read{Source: provider.SourceBalance, At: t0, Problem: "made-up problem"})
	save(t, s, provider.Read{Source: provider.SourceBalance, At: t0.Add(time.Hour), Problem: "other problem"})
	equal(t, latest(t, s, t0), View{Reads: []ReadStatus{
		{Source: provider.SourceBalance, TriedAt: t0.Add(time.Hour), Problem: "other problem"},
	}})
}

func TestReadWithoutData(t *testing.T) {
	s := newStore(t)
	save(t, s, provider.Read{Source: provider.SourceBalance, At: t0})
	equal(t, latest(t, s, t0), View{Reads: []ReadStatus{
		{Source: provider.SourceBalance, TriedAt: t0, OKAt: t0},
	}})
}

// Two processes can save their reads in the other order.
func TestOlderReadSavedLast(t *testing.T) {
	s := newStore(t)
	later := t0.Add(time.Hour)
	save(t, s, balance(later, 6), quotas(later, provider.Quota{Window: "5h", UsedPercent: ptr(2.0)}),
		spend(later, "coding", "k1", "2030-01-10", "2030-01-10", row("2030-01-10", "m", 200, 0)))
	want := latest(t, s, t0)

	older := quotas(t0, provider.Quota{Window: "week"})
	older.Subscription = &provider.Subscription{State: provider.SubInactive}
	save(t, s, balance(t0, 9), older,
		spend(t0, "old", "k1", "2030-01-10", "2030-01-10", row("2030-01-10", "m", 100, 0)))
	// Only the label that was not known yet has its own status.
	want.Reads = append(want.Reads, ReadStatus{Source: provider.SourceSpend, Label: "old", TriedAt: t0, OKAt: t0})
	equal(t, latest(t, s, t0), want)
	equal(t, spent(t, s, "2030-01-10", "2030-01-10"),
		[]KeySpend{{Key: "k1", Label: "coding", Currency: "USD", Net: 200, Requests: 1}})
	// The older balance is still part of the history.
	equal(t, estimated(t, s, t0, later.Add(time.Hour)), []Estimate{{Currency: "USD", Spent: 3, Since: t0}})

	// An older success saved after a newer failure still counts as a success.
	s = newStore(t)
	save(t, s, provider.Read{Source: provider.SourceBalance, At: later, Problem: "made-up problem"}, balance(t0, 9))
	got := latest(t, s, later)
	equal(t, got.Reads, []ReadStatus{{Source: provider.SourceBalance, TriedAt: later, OKAt: t0, Problem: "made-up problem"}})
	equal(t, len(got.Balances), 1)
}

func TestQuotaWindowDisappears(t *testing.T) {
	s := newStore(t)
	week := provider.Quota{Window: "week", UsedPercent: ptr(1.0)}
	month := provider.Quota{Window: "month", UsedPercent: ptr(2.0)}
	save(t, s, quotas(t0, week, month))
	// Another source has its own last read.
	other := provider.Read{Source: provider.SourceSubscription, At: t0,
		Quotas: []provider.Quota{{Window: "day"}}}
	save(t, s, other, quotas(t0.Add(time.Hour), month))
	equal(t, latest(t, s, t0).Quotas, []Quota{{month, t0.Add(time.Hour)}, {other.Quotas[0], t0}})

	save(t, s, quotas(t0.Add(2*time.Hour)))
	equal(t, latest(t, s, t0).Quotas, []Quota{{other.Quotas[0], t0}})
}

func TestExpiredQuota(t *testing.T) {
	s := newStore(t)
	reset := t0.Add(time.Hour)
	save(t, s, quotas(t0, provider.Quota{Window: "5h", UsedPercent: ptr(80.0), ResetsAt: reset}))
	equal(t, *latest(t, s, reset.Add(-time.Second)).Quotas[0].UsedPercent, 80.0)
	for _, now := range []time.Time{reset, reset.Add(time.Hour)} {
		equal(t, latest(t, s, now).Quotas, []Quota{{provider.Quota{Window: "5h", ResetsAt: reset}, t0}})
	}
}

func TestSaveIsAllOrNothing(t *testing.T) {
	s := newStore(t)
	save(t, s, spend(t0, "coding", "k1", "2030-01-10", "2030-01-10", row("2030-01-10", "m", 100, 0)))
	before := dump(t, s)
	later := t0.Add(time.Hour)
	for name, read := range map[string]provider.Read{
		"negative percent": quotas(later, provider.Quota{Window: "5h", UsedPercent: ptr(-1.0)}),
		"day out of range": spend(later, "coding", "k1", "2030-01-10", "2030-01-10", row("2030-01-11", "m", 1, 0)),
		"not a day":        spend(later, "coding", "k1", "2030-01-01", "2030-01-31", row("2030-01-1x", "m", 1, 0)),
		"not a range":      spend(later, "coding", "k1", "", "2030-01-31"),
		"repeated row": spend(later, "coding", "k1", "2030-01-10", "2030-01-10",
			row("2030-01-10", "m", 1, 0), row("2030-01-10", "m", 2, 0)),
	} {
		if err := s.Save(t.Context(), "test", read); err == nil {
			t.Errorf("%s: saved", name)
		}
		equal(t, dump(t, s), before)
	}
}

func TestSpendReplacesItsRange(t *testing.T) {
	s := newStore(t)
	save(t, s,
		spend(t0, "coding", "k1", "2030-01-08", "2030-01-10",
			row("2030-01-08", "m", 1, 0), row("2030-01-09", "m", 10, 0), row("2030-01-10", "m", 100, 0)),
		spend(t0, "chat", "k2", "2030-01-08", "2030-01-10", row("2030-01-09", "m", 5, 0)))
	// The ninth is gone from the new answer, and the eighth is outside it.
	save(t, s, spend(t0.Add(time.Hour), "coding", "k1", "2030-01-09", "2030-01-10", row("2030-01-10", "m", 200, 0)))

	equal(t, spent(t, s, "2030-01-08", "2030-01-10"), []KeySpend{
		{Key: "k2", Label: "chat", Currency: "USD", Net: 5, Requests: 1},
		{Key: "k1", Label: "coding", Currency: "USD", Net: 201, Requests: 2},
	})
	equal(t, spent(t, s, "2030-01-10", "2030-01-10"),
		[]KeySpend{{Key: "k1", Label: "coding", Currency: "USD", Net: 200, Requests: 1}})
}

func TestRenamedLabelAndReplacedKey(t *testing.T) {
	s := newStore(t)
	save(t, s, spend(t0, "coding", "k1", "2030-01-09", "2030-01-09", row("2030-01-09", "m", 10, 0)))
	save(t, s, spend(t0, "work", "k1", "2030-01-10", "2030-01-10", row("2030-01-10", "m", 1, 0)))
	equal(t, spent(t, s, "2030-01-01", "2030-01-31"),
		[]KeySpend{{Key: "k1", Label: "work", Currency: "USD", Net: 11, Requests: 2}})

	save(t, s, spend(t0.Add(time.Hour), "work", "k2", "2030-01-09", "2030-01-10", row("2030-01-10", "m", 7, 0)))
	equal(t, spent(t, s, "2030-01-01", "2030-01-31"), []KeySpend{
		{Key: "k1", Label: "work", Currency: "USD", Net: 11, Requests: 2},
		{Key: "k2", Label: "work", Currency: "USD", Net: 7, Requests: 1},
	})
	equal(t, latest(t, s, t0).Keys, []KeyStatus{
		{Key: "k1", Label: "work", ReadAt: t0},
		{Key: "k2", Label: "work", ReadAt: t0.Add(time.Hour)},
	})

	// The replaced key follows the new label, another key does not.
	later := t0.Add(2 * time.Hour)
	save(t, s,
		spend(later, "other", "k3", "2030-01-10", "2030-01-10"),
		spend(later, "office", "k2", "2030-01-10", "2030-01-10"))
	equal(t, latest(t, s, t0).Keys, []KeyStatus{
		{Key: "k1", Label: "office", ReadAt: t0},
		{Key: "k2", Label: "office", ReadAt: later},
		{Key: "k3", Label: "other", ReadAt: later},
	})
}

func TestTheReplacedKeyComesBack(t *testing.T) {
	s := newStore(t)
	const day = "2030-01-10"
	save(t, s, spend(t0, "work", "k1", day, day), spend(t0.Add(time.Hour), "work", "k2", day, day))
	// Its new label is not for the key that had replaced it.
	save(t, s, spend(t0.Add(2*time.Hour), "old", "k1", day, day))
	equal(t, latest(t, s, t0).Keys, []KeyStatus{
		{Key: "k1", Label: "old", ReadAt: t0.Add(2 * time.Hour)},
		{Key: "k2", Label: "work", ReadAt: t0.Add(time.Hour)},
	})
}

func TestTwoLabelsSwapped(t *testing.T) {
	s := newStore(t)
	const day = "2030-01-10"
	save(t, s, spend(t0, "a", "k1", day, day), spend(t0, "b", "k2", day, day))
	later := t0.Add(time.Hour)
	save(t, s, spend(later, "b", "k1", day, day), spend(later, "a", "k2", day, day))
	equal(t, latest(t, s, t0).Keys, []KeyStatus{
		{Key: "k2", Label: "a", ReadAt: later},
		{Key: "k1", Label: "b", ReadAt: later},
	})
}

func TestRefundsAndCurrencies(t *testing.T) {
	s := newStore(t)
	other := row("2030-01-10", "m", 4, 9)
	other.Currency = "CNY"
	save(t, s, spend(t0, "coding", "k1", "2030-01-09", "2030-01-10",
		row("2030-01-09", "m", 100, 0), row("2030-01-10", "m", 10, 30), other))

	// The refund is larger than the cost of its row, not than the total.
	equal(t, spent(t, s, "2030-01-09", "2030-01-10"), []KeySpend{
		{Key: "k1", Label: "coding", Currency: "CNY", Net: 0, Requests: 1},
		{Key: "k1", Label: "coding", Currency: "USD", Net: 80, Requests: 2},
	})
	equal(t, spent(t, s, "2030-01-10", "2030-01-10")[1].Net, money.Micros(0))
}

func TestUnknownTokensStayNull(t *testing.T) {
	s := newStore(t)
	r := row("2030-01-10", "m", 1, 0)
	r.Tokens = provider.Tokens{Input: ptr(int64(12)), Output: ptr(int64(0))}
	save(t, s, spend(t0, "coding", "k1", "2030-01-10", "2030-01-10", r))

	var input, output, reasoning, cacheRead, cacheWrite *int64
	var origin string
	err := s.db.QueryRow(`SELECT input_tokens, output_tokens, reasoning_tokens, cache_read, cache_write, origin FROM daily_spend`).
		Scan(&input, &output, &reasoning, &cacheRead, &cacheWrite, &origin)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, []*int64{input, output, reasoning, cacheRead, cacheWrite}, []*int64{ptr(int64(12)), ptr(int64(0)), nil, nil, nil})
	equal(t, origin, "official")
}

func TestEstimatedSpend(t *testing.T) {
	s := newStore(t)
	hour := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	// Down 10, topped up by 50, down 5, then unchanged.
	for i, total := range []money.Micros{100, 90, 140, 135, 135} {
		read := balance(hour(i), total)
		if i >= 2 {
			read.Balances = append(read.Balances, provider.Balance{Currency: "CNY", Total: money.Micros(1000 - i)})
		}
		save(t, s, read)
	}

	// Both currencies were first read inside the range.
	equal(t, estimated(t, s, hour(0), hour(10)), []Estimate{
		{Currency: "CNY", Spent: 2, Since: hour(2)},
		{Currency: "USD", Spent: 15, Since: hour(0)},
	})
	// The drop at the start counts, the one at the end does not.
	equal(t, estimated(t, s, hour(1), hour(3)), []Estimate{
		{Currency: "CNY", Spent: 0, Since: hour(2)},
		{Currency: "USD", Spent: 10},
	})
	equal(t, estimated(t, s, hour(3), hour(4)), []Estimate{
		{Currency: "CNY", Spent: 1},
		{Currency: "USD", Spent: 5},
	})
	equal(t, estimated(t, s, hour(-2), hour(0)), []Estimate(nil))
}

// Credit that was granted costs nothing, whether it is used or it expires.
func TestEstimatedSpendWithoutGrants(t *testing.T) {
	s := newStore(t)
	for i, b := range []struct{ total, granted money.Micros }{
		{150, 100},
		{120, 70},  // some of the grant was used
		{50, 0},    // it expired
		{42, 0},    // now it is the money of the user
		{240, 200}, // a new grant does not hide what was spent
		{37, 0},    // it expires, and something is spent
		{-3, 0},    // more than there was
	} {
		read := balance(t0.Add(time.Duration(i)*time.Hour), b.total)
		read.Balances[0].Granted, read.Balances[0].ToppedUp = &b.granted, ptr(max(b.total-b.granted, 0))
		save(t, s, read)
	}
	equal(t, estimated(t, s, t0, t0.Add(10*time.Hour)), []Estimate{{Currency: "USD", Spent: 53, Since: t0}})

	// From the second sample, as the first day that was read is always partial.
	days, err := s.EstimatedDailySpend(t.Context(), "test", t0.Add(time.Hour), t0.Add(10*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, days, []DayEstimate{{Day: "2030-01-10", Estimate: Estimate{Currency: "USD", Spent: 53}}})
}

func TestCurrencyDisappears(t *testing.T) {
	s := newStore(t)
	read := balance(t0, 5)
	read.Balances = append(read.Balances, provider.Balance{Currency: "CNY", Total: 3})
	save(t, s, read, balance(t0.Add(time.Hour), 4))
	equal(t, latest(t, s, t0).Balances,
		[]Balance{{provider.Balance{Currency: "USD", Total: 4}, t0.Add(time.Hour)}})
}

func TestQuotaHistory(t *testing.T) {
	s := newStore(t)
	start := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	reset := start.Add(5 * time.Hour)
	read := func(at time.Duration, used *float64, resets time.Time) {
		t.Helper()
		err := s.Save(t.Context(), "test", provider.Read{Source: provider.SourceQuota, At: start.Add(at),
			Quotas: []provider.Quota{{Window: "5h", UsedPercent: used, ResetsAt: resets}, {Window: "other", UsedPercent: ptr(99.0), ResetsAt: resets}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	read(-3*time.Hour, ptr(5.0), reset)
	read(-time.Hour, ptr(7.0), reset) // the last before the range
	read(time.Minute, ptr(10.0), reset)
	read(5*time.Minute, ptr(30.0), reset)
	read(14*time.Minute, ptr(20.0), time.Time{})
	read(15*time.Minute, nil, reset) // the next step
	read(time.Hour, ptr(40.0), reset)
	read(2*time.Hour, ptr(50.0), reset) // after the range

	got, err := s.QuotaHistory(t.Context(), "test", "5h", start.Add(2*time.Minute), start.Add(time.Hour), 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	one := func(at time.Duration, used *float64, resets time.Time) QuotaRead {
		return QuotaRead{At: start.Add(at), UsedPercent: used, ResetsAt: resets}
	}
	before := one(-time.Hour, ptr(7.0), reset)
	equal(t, got, []QuotaStep{
		{Start: start.Add(-time.Hour), First: before, Last: before},
		// The step of the start is read whole.
		{Start: start, First: one(time.Minute, ptr(10.0), reset), Last: one(14*time.Minute, ptr(20.0), time.Time{}), Peak: ptr(30.0)},
		{Start: start.Add(15 * time.Minute), First: one(15*time.Minute, nil, reset), Last: one(15*time.Minute, nil, reset)},
		{Start: start.Add(time.Hour), First: one(time.Hour, ptr(40.0), reset), Last: one(time.Hour, ptr(40.0), reset), Peak: ptr(40.0)},
	})
	got, err = s.QuotaHistory(t.Context(), "test", "none", start, start.Add(time.Hour), 15*time.Minute)
	if err != nil || len(got) != 0 {
		t.Errorf("no window: %v, %v", got, err)
	}
}

func TestModelSpend(t *testing.T) {
	s := newStore(t)
	at := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	row := func(day, model, currency string, cost, refunded money.Micros, requests int64, input, output *int64) provider.SpendRow {
		return provider.SpendRow{Day: day, Model: model, Currency: currency, Cost: cost, Refunded: refunded, Requests: requests,
			// Reasoning and cached tokens are in the other two.
			Tokens: provider.Tokens{Input: input, Output: output, Reasoning: ptr(int64(1000)), CacheRead: ptr(int64(1000))}}
	}
	err := s.Save(t.Context(), "test", provider.Read{Source: provider.SourceSpend, Label: "work", At: at, Spend: &provider.Spend{
		Key: "1", From: "2030-01-01", To: "2030-01-10", Rows: []provider.SpendRow{
			row("2030-01-01", "a", "USD", 1000, 0, 100, ptr(int64(1)), ptr(int64(1))), // before the range
			row("2030-01-09", "a", "USD", 10, 1, 2, ptr(int64(100)), ptr(int64(20))),
			row("2030-01-10", "a", "USD", 5, 0, 3, ptr(int64(10)), ptr(int64(2))),
			row("2030-01-09", "b", "USD", 0, 8, 0, nil, ptr(int64(7))),
			row("2030-01-10", "c", "EUR", 4, 0, 1, nil, nil),
		}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ModelSpend(t.Context(), "test", "2030-01-09", "2030-01-10")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, []ModelSpend{
		{Key: "1", Label: "work", Model: "a", Currency: "USD", Net: 14, Requests: 5, Tokens: 132, TokensKnown: true},
		{Key: "1", Label: "work", Model: "b", Currency: "USD", Net: -8, Tokens: 7, TokensKnown: true, TokensPartial: true},
		{Key: "1", Label: "work", Model: "c", Currency: "EUR", Net: 4, Requests: 1, TokensPartial: true},
	})
}
