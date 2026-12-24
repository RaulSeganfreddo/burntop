package status

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// All values below are made up. today is the last day with an amount of its
// own.
var today = time.Date(2030, 1, 31, 0, 0, 0, 0, time.UTC)

const last = ChartDays - 1 // the index of today

func save(t *testing.T, st *store.Store, id string, read provider.Read) {
	t.Helper()
	if err := st.Save(t.Context(), id, read); err != nil {
		t.Fatal(err)
	}
}

// loadOne returns the spend of the only provider of cfg at noon today.
func loadOne(t *testing.T, st *store.Store, p config.Provider) []Spend {
	t.Helper()
	got, err := Load(t.Context(), config.Config{Providers: []config.Provider{p}}, st, today.Add(12*time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	return got[0].Spend
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// total adds the days of a period, and tells if any of them is unknown.
func total(days [ChartDays]Amount, n int) (sum money.Micros, unknown int) {
	for _, d := range days[ChartDays-n:] {
		if d.Known {
			sum += d.Value
		} else {
			unknown++
		}
	}
	return sum, unknown
}

func day(ago int) string { return today.AddDate(0, 0, -ago).Format(time.DateOnly) }

func spendRead(at time.Time, label, key string, rows ...provider.SpendRow) provider.Read {
	return provider.Read{Source: provider.SourceSpend, Label: label, At: at, Spend: &provider.Spend{
		Key: key, From: day(40), To: at.UTC().Format(time.DateOnly), Rows: rows,
	}}
}

func cost(ago int, model, currency string, cost, refunded money.Micros) provider.SpendRow {
	return provider.SpendRow{Day: day(ago), Model: model, Currency: currency, Cost: cost, Refunded: refunded}
}

func TestDailyReportedSpend(t *testing.T) {
	st := newStore(t)
	p := config.Provider{ID: "test", Enabled: true, Keys: []config.Key{{Label: "work"}, {Label: "home"}}}
	at := today.Add(11 * time.Hour)
	save(t, st, "test", spendRead(at, "work", "1",
		cost(0, "a", "USD", 100, 0),
		cost(0, "b", "USD", 20, 50), // a refund of another model of the day
		cost(0, "a", "EUR", 7, 0),
		cost(6, "a", "USD", 1000, 0),
		cost(29, "a", "USD", 5000, 0),
		cost(30, "a", "USD", 90000, 0), // before the chart
	))
	// The other key was last read four days ago, during that day.
	save(t, st, "test", spendRead(today.AddDate(0, 0, -4).Add(time.Hour), "home", "2", cost(5, "a", "USD", 300, 0)))
	// A key that was removed counts as long as it was read.
	save(t, st, "test", spendRead(today.AddDate(0, 0, -10).Add(time.Hour), "old", "3", cost(12, "a", "USD", 40, 0)))

	spend := loadOne(t, st, p)
	if len(spend) != 2 || spend[0].Currency != "EUR" || spend[1].Currency != "USD" {
		t.Fatalf("spend: %+v", spend)
	}
	if got := spend[0].Daily[last]; got.Value != 7 || !got.Known {
		t.Errorf("EUR today: %+v", got)
	}
	usd := spend[1]
	for ago, want := range map[int]Amount{
		0:  {Value: 70, Known: true, Partial: true}, // home was not read
		3:  {Known: true, Partial: true},
		4:  {Known: true, Partial: true}, // home was read before the day ended
		5:  {Value: 300, Known: true},
		12: {Value: 40, Known: true},
		29: {Value: 5000, Known: true},
	} {
		if got := usd.Daily[last-ago]; got != want {
			t.Errorf("%d days ago: %+v, want %+v", ago, got, want)
		}
	}
	for i, days := range Periods {
		if sum, unknown := total(usd.Daily, days); sum != usd.Total[i].Value || unknown != 0 {
			t.Errorf("%d days: the days add up to %d with %d unknown, the total is %d", days, sum, unknown, usd.Total[i].Value)
		}
	}
}

func TestDaysAfterTheLastReadAreUnknown(t *testing.T) {
	st := newStore(t)
	p := config.Provider{ID: "test", Enabled: true, Keys: []config.Key{{Label: "work"}}}
	save(t, st, "test", spendRead(today.AddDate(0, 0, -2).Add(time.Hour), "work", "1", cost(2, "a", "USD", 100, 0)))
	usd := loadOne(t, st, p)[0]
	if usd.Daily[last].Known || usd.Daily[last-1].Known || !usd.Daily[last-2].Known || !usd.Daily[last-3].Known {
		t.Errorf("days: %+v", usd.Daily[last-3:])
	}
	if !usd.Daily[last-2].Partial || usd.Daily[last-3].Partial {
		t.Errorf("only the day of the read is partial: %+v", usd.Daily[last-3:])
	}
}

// A refund can be larger than the cost of its day: the total of a period takes
// it off the other days, the day itself cannot go below zero.
func TestARefundLargerThanItsDay(t *testing.T) {
	st := newStore(t)
	p := config.Provider{ID: "test", Enabled: true, Keys: []config.Key{{Label: "work"}}}
	save(t, st, "test", spendRead(today.Add(time.Hour), "work", "1",
		cost(0, "a", "USD", 0, 30), cost(1, "a", "USD", 100, 0)))
	usd := loadOne(t, st, p)[0]
	if usd.Daily[last].Value != 0 || usd.Daily[last-1].Value != 100 || usd.Total[1].Value != 70 {
		t.Errorf("days %+v, total %+v", usd.Daily[last-1:], usd.Total)
	}
}

func TestDailyEstimatedSpend(t *testing.T) {
	st := newStore(t)
	sample := func(ago int, hour time.Duration, usd, eur money.Micros) {
		at := today.AddDate(0, 0, -ago).Add(hour * time.Hour)
		save(t, st, "test", provider.Read{Source: provider.SourceBalance, At: at, Balances: []provider.Balance{
			{Currency: "USD", Total: usd}, {Currency: "EUR", Total: eur},
		}})
	}
	sample(35, 1, 9000, 500) // before the chart: the first drop is measured from it
	sample(20, 1, 8000, 500)
	sample(20, 2, 7900, 500)
	sample(3, 1, 7000, 450)
	sample(3, 2, 9000, 450) // a top-up
	sample(1, 1, 8500, 450)
	sample(0, 1, 8400, 440)

	spend := loadOne(t, st, config.Provider{ID: "test", Enabled: true})
	if len(spend) != 2 {
		t.Fatalf("spend: %+v", spend)
	}
	eur, usd := spend[0], spend[1]
	// The balance was lower the next time after most of the days, so more can
	// have been spent on them after their last sample.
	for ago, want := range map[int]Amount{
		0:  {Value: 100, Known: true},
		1:  {Value: 500, Known: true, Partial: true},
		2:  {}, // no sample: unknown, not zero
		3:  {Value: 900, Known: true, Partial: true},
		20: {Value: 1100, Known: true, Partial: true},
		21: {},
	} {
		if got := usd.Daily[last-ago]; got != want {
			t.Errorf("USD, %d days ago: %+v, want %+v", ago, got, want)
		}
	}
	for ago, want := range map[int]Amount{
		0: {Value: 10, Known: true},
		// Nothing was spent, but the balance is lower the next time.
		1: {Known: true, Partial: true},
		// No sample, but the balance was the same before and after.
		2:  {Known: true},
		3:  {Value: 50, Known: true},
		4:  {},
		20: {Known: true, Partial: true},
		21: {Known: true},
		29: {Known: true},
	} {
		if got := eur.Daily[last-ago]; got != want {
			t.Errorf("EUR, %d days ago: %+v, want %+v", ago, got, want)
		}
	}
	for _, s := range []Spend{usd, eur} {
		for i, days := range Periods {
			if sum, _ := total(s.Daily, days); sum != s.Total[i].Value {
				t.Errorf("%s, %d days: the days add up to %d, the total is %d", s.Currency, days, sum, s.Total[i].Value)
			}
		}
	}
}

// A top-up hides what was spent since the last sample.
func TestDaysAroundATopUp(t *testing.T) {
	st := newStore(t)
	for _, s := range []struct {
		ago   int
		hour  time.Duration
		total money.Micros
	}{{6, 1, 100}, {5, 1, 100}, {4, 1, 100}, {4, 2, 900}, {3, 1, 900}, {2, 1, 900}, {1, 1, 1000}, {0, 1, 1000}} {
		at := today.AddDate(0, 0, -s.ago).Add(s.hour * time.Hour)
		save(t, st, "test", provider.Read{Source: provider.SourceBalance, At: at, Balances: []provider.Balance{{Currency: "USD", Total: s.total}}})
	}
	usd := loadOne(t, st, config.Provider{ID: "test", Enabled: true})[0]
	for ago, partial := range map[int]bool{5: false, 4: true, 3: false, 2: true, 1: true, 0: false} {
		if got, want := usd.Daily[last-ago], (Amount{Known: true, Partial: partial}); got != want {
			t.Errorf("%d days ago: %+v, want %+v", ago, got, want)
		}
	}
}

func TestDailyEstimateFromTheFirstSample(t *testing.T) {
	st := newStore(t)
	first := today.AddDate(0, 0, -2).Add(5 * time.Hour)
	for _, s := range []struct {
		at    time.Time
		total money.Micros
	}{{first, 100}, {first.Add(time.Hour), 90}} {
		save(t, st, "test", provider.Read{Source: provider.SourceBalance, At: s.at, Balances: []provider.Balance{{Currency: "USD", Total: s.total}}})
	}
	usd := loadOne(t, st, config.Provider{ID: "test", Enabled: true})[0]
	// The last day that was read can have more spend than was seen.
	want := Amount{Value: 10, Known: true, Partial: true, Since: first}
	if got := usd.Daily[last-2]; got != want {
		t.Errorf("first day: %+v, want %+v", got, want)
	}
	for _, i := range []int{last - 3, last - 1, last} {
		if usd.Daily[i].Known {
			t.Errorf("day %d is known: %+v", i, usd.Daily[i])
		}
	}
}
