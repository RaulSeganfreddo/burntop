package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

// View is what is currently known about one provider.
type View struct {
	Subscription *Subscription // nil if never read
	Quotas       []Quota       // by source and window
	Balances     []Balance     // by currency
	Reads        []ReadStatus  // by source and label
	Keys         []KeyStatus   // by label, for the providers that report spend per key
}

// Subscription is the last known state of a subscription.
type Subscription struct {
	provider.Subscription
	ObservedAt time.Time
}

// Quota is how much of one window is used. UsedPercent is nil if unknown, as
// it is once the window has been reset.
type Quota struct {
	provider.Quota
	ObservedAt time.Time
}

// Balance is the credit left in one currency.
type Balance struct {
	provider.Balance
	ObservedAt time.Time
}

// ReadStatus tells how reading one source went.
type ReadStatus struct {
	Source, Label string
	TriedAt       time.Time
	OKAt          time.Time // zero if it never succeeded
	Problem       string    // empty if the last try succeeded
}

// KeyStatus tells when the spend of a key was last read, even if the key is no
// longer in the configuration.
type KeyStatus struct {
	Key, Label string
	ReadAt     time.Time
}

// KeySpend is what one key spent, as reported by the provider.
type KeySpend struct {
	Key, Label, Currency string
	Net                  money.Micros // cost minus refunds
	Requests             int64
}

// DaySpend is what one key spent on one UTC day, as reported by the provider.
type DaySpend struct {
	Day, Label, Currency string
	Net                  money.Micros // cost minus refunds, not below zero
}

// ModelSpend is what one key spent on one model, as reported by the provider.
type ModelSpend struct {
	Key, Label, Model, Currency string
	Net                         money.Micros // cost minus refunds; it can be negative
	Requests                    int64
	// Tokens adds up the known input and output tokens. Reasoning and cached
	// tokens are parts of those, so they are not added again.
	Tokens        int64
	TokensKnown   bool // if false, Tokens means nothing
	TokensPartial bool // some counts are unknown
}

// QuotaRead is one read of one window of a quota.
type QuotaRead struct {
	At          time.Time
	UsedPercent *float64  // nil is unknown
	ResetsAt    time.Time // zero if unknown
}

// QuotaStep sums up the reads of a window in one step of time.
type QuotaStep struct {
	Start       time.Time
	First, Last QuotaRead
	Peak        *float64 // the highest use, nil if unknown in all of them
}

// DayEstimate is the spend deduced for one UTC day.
type DayEstimate struct {
	Day     string
	Partial bool // more can have been spent on it, before or after the samples
	Estimate
}

// Estimate is the spend deduced from the changes of a balance.
type Estimate struct {
	Currency string
	Spent    money.Micros
	// Since is set if the balance was first read inside the range: the spend
	// before that time is unknown.
	Since time.Time
}

// Latest returns the current values of a provider. Quotas and balances are
// those of the last successful read of their source: one that is missing from
// it no longer applies.
func (s *Store) Latest(ctx context.Context, providerID string, now time.Time) (View, error) {
	// One transaction, so that a concurrent Save is seen entirely or not at all.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return View{}, err
	}
	defer tx.Rollback()
	return readView(ctx, tx, providerID, now)
}

func readView(ctx context.Context, tx *sql.Tx, providerID string, now time.Time) (View, error) {
	var v View
	var sub Subscription
	var state string
	var at int64
	err := tx.QueryRowContext(ctx,
		`SELECT state, plan, observed_at FROM subscriptions WHERE provider = ?`,
		providerID).Scan(&state, &sub.Plan, &at)
	switch {
	case err == nil:
		sub.State, sub.ObservedAt = provider.SubState(state), fromMillis(at)
		v.Subscription = &sub
	case !errors.Is(err, sql.ErrNoRows):
		return View{}, err
	}

	v.Quotas, err = list(ctx, tx, func(rows *sql.Rows, q *Quota) error {
		var resetsAt sql.NullInt64
		var observedAt int64
		if err := rows.Scan(&q.Window, &q.UsedPercent, &resetsAt, &observedAt); err != nil {
			return err
		}
		q.ObservedAt = fromMillis(observedAt)
		if resetsAt.Valid {
			q.ResetsAt = fromMillis(resetsAt.Int64)
			if !now.Before(q.ResetsAt) {
				q.UsedPercent = nil
			}
		}
		return nil
	}, `
		-- Each window is looked up, not each sample: there are very many of them.
		WITH RECURSIVE windows(name) AS (
			SELECT min(quota_window) FROM quota_samples WHERE provider = ?1
			UNION ALL
			SELECT (SELECT min(quota_window) FROM quota_samples WHERE provider = ?1 AND quota_window > name)
			FROM windows WHERE name IS NOT NULL
		)
		SELECT q.quota_window, q.used_percent, q.resets_at, q.observed_at
		FROM windows AS w
		CROSS JOIN (SELECT source, max(ok_at) AS at FROM reads WHERE provider = ?1 GROUP BY source) AS r
		CROSS JOIN quota_samples AS q ON q.provider = ?1 AND q.quota_window = w.name AND q.observed_at = r.at
		WHERE q.source = r.source
		ORDER BY q.source, q.quota_window`, providerID)
	if err != nil {
		return View{}, err
	}

	v.Balances, err = list(ctx, tx, func(rows *sql.Rows, b *Balance) error {
		var observedAt int64
		err := rows.Scan(&b.Currency, &b.Total, &b.Granted, &b.ToppedUp, &observedAt)
		b.ObservedAt = fromMillis(observedAt)
		return err
	}, `
		SELECT currency, total, granted, topped_up, observed_at FROM balance_samples AS b
		WHERE provider = ? AND observed_at =
			(SELECT max(ok_at) FROM reads WHERE provider = b.provider AND source = b.source)
		ORDER BY currency`, providerID)
	if err != nil {
		return View{}, err
	}

	v.Reads, err = list(ctx, tx, func(rows *sql.Rows, r *ReadStatus) error {
		var triedAt int64
		var okAt sql.NullInt64
		err := rows.Scan(&r.Source, &r.Label, &triedAt, &okAt, &r.Problem)
		r.TriedAt = fromMillis(triedAt)
		if okAt.Valid {
			r.OKAt = fromMillis(okAt.Int64)
		}
		return err
	}, `SELECT source, label, tried_at, ok_at, problem FROM reads WHERE provider = ? ORDER BY source, label`, providerID)
	if err != nil {
		return View{}, err
	}

	v.Keys, err = list(ctx, tx, func(rows *sql.Rows, k *KeyStatus) error {
		var readAt int64
		err := rows.Scan(&k.Key, &k.Label, &readAt)
		k.ReadAt = fromMillis(readAt)
		return err
	}, `SELECT key, label, observed_at FROM keys WHERE provider = ? ORDER BY label, key`, providerID)
	if err != nil {
		return View{}, err
	}
	return v, nil
}

// Spend returns the spend of each key from fromDay to toDay, both included.
func (s *Store) Spend(ctx context.Context, providerID, fromDay, toDay string) ([]KeySpend, error) {
	// Refunds are subtracted from the total of the range, as the providers do:
	// a refund can be larger than the cost of its own day.
	return list(ctx, s.db, func(rows *sql.Rows, k *KeySpend) error {
		return rows.Scan(&k.Key, &k.Label, &k.Currency, &k.Net, &k.Requests)
	}, `
		SELECT d.key, coalesce(k.label, '') AS label, d.currency,
			max(sum(d.cost) - sum(d.refunded), 0), sum(d.requests)
		FROM daily_spend AS d LEFT JOIN keys AS k ON k.provider = d.provider AND k.key = d.key
		WHERE d.provider = ? AND d.day BETWEEN ? AND ? AND d.origin = ?
		GROUP BY d.key, d.currency
		ORDER BY label, d.key, d.currency`, providerID, fromDay, toDay, official)
}

// DailySpend returns the spend of each key on each day from fromDay to toDay,
// both included.
func (s *Store) DailySpend(ctx context.Context, providerID, fromDay, toDay string) ([]DaySpend, error) {
	return list(ctx, s.db, func(rows *sql.Rows, d *DaySpend) error {
		return rows.Scan(&d.Day, &d.Label, &d.Currency, &d.Net)
	}, `
		SELECT d.day, coalesce(k.label, '') AS label, d.currency, max(sum(d.cost) - sum(d.refunded), 0)
		FROM daily_spend AS d LEFT JOIN keys AS k ON k.provider = d.provider AND k.key = d.key
		WHERE d.provider = ? AND d.day BETWEEN ? AND ? AND d.origin = ?
		GROUP BY d.day, d.key, d.currency
		ORDER BY d.day, label, d.key, d.currency`, providerID, fromDay, toDay, official)
}

// ModelSpend returns what each key spent on each model from fromDay to toDay,
// both included.
func (s *Store) ModelSpend(ctx context.Context, providerID, fromDay, toDay string) ([]ModelSpend, error) {
	return list(ctx, s.db, func(rows *sql.Rows, m *ModelSpend) error {
		return rows.Scan(&m.Key, &m.Label, &m.Model, &m.Currency, &m.Net, &m.Requests,
			&m.Tokens, &m.TokensKnown, &m.TokensPartial)
	}, `
		SELECT d.key, coalesce(k.label, '') AS label, d.model, d.currency,
			sum(d.cost) - sum(d.refunded), sum(d.requests),
			coalesce(sum(d.input_tokens), 0) + coalesce(sum(d.output_tokens), 0),
			count(d.input_tokens) + count(d.output_tokens) > 0,
			count(d.input_tokens) + count(d.output_tokens) < 2 * count(*)
		FROM daily_spend AS d LEFT JOIN keys AS k ON k.provider = d.provider AND k.key = d.key
		WHERE d.provider = ? AND d.day BETWEEN ? AND ? AND d.origin = ?
		GROUP BY d.key, d.model, d.currency
		ORDER BY label, d.key, d.model, d.currency`, providerID, fromDay, toDay, official)
}

// QuotaHistory returns the reads of one window from from to to, summed up by
// steps of that length, oldest first: steps without reads are left out. The
// step that holds from is read whole. Before the others comes one for the last
// read before it, if any, with no Peak.
func (s *Store) QuotaHistory(ctx context.Context, providerID, window string, from, to time.Time, step time.Duration) ([]QuotaStep, error) {
	// Steps are counted from 1970.
	length := step.Milliseconds()
	start := from.UnixMilli() / length * length
	return list(ctx, s.db, func(rows *sql.Rows, q *QuotaStep) error {
		var first, last int64
		var firstReset, lastReset sql.NullInt64
		err := rows.Scan(&first, &q.First.UsedPercent, &firstReset, &last, &q.Last.UsedPercent, &lastReset, &q.Peak)
		q.Start = fromMillis(first / length * length)
		q.First.At, q.Last.At = fromMillis(first), fromMillis(last)
		if firstReset.Valid {
			q.First.ResetsAt = fromMillis(firstReset.Int64)
		}
		if lastReset.Valid {
			q.Last.ResetsAt = fromMillis(lastReset.Int64)
		}
		return err
	}, `
		WITH steps AS (
			SELECT min(observed_at) AS first, max(observed_at) AS last, max(used_percent) AS peak
			FROM quota_samples
			WHERE provider = ?1 AND quota_window = ?2 AND observed_at >= ?3 AND observed_at <= ?4
			GROUP BY observed_at / ?5
			UNION ALL
			SELECT * FROM (
				SELECT observed_at, observed_at, NULL FROM quota_samples
				WHERE provider = ?1 AND quota_window = ?2 AND observed_at < ?3
				ORDER BY observed_at DESC LIMIT 1
			)
		)
		SELECT f.observed_at, f.used_percent, f.resets_at, l.observed_at, l.used_percent, l.resets_at, s.peak
		FROM steps AS s
		JOIN quota_samples AS f ON f.provider = ?1 AND f.quota_window = ?2 AND f.observed_at = s.first
		JOIN quota_samples AS l ON l.provider = ?1 AND l.quota_window = ?2 AND l.observed_at = s.last
		ORDER BY s.first`, providerID, window, start, to.UnixMilli(), length)
}

// EstimatedSpend deduces the spend from the balance samples, for the times in
// [from, to). A drop counts when it is seen; a rise is a top-up and does not
// reduce the spend.
func (s *Store) EstimatedSpend(ctx context.Context, providerID string, from, to time.Time) ([]Estimate, error) {
	samples, err := s.balanceSamples(ctx, providerID, from, to)
	if err != nil {
		return nil, err
	}

	var estimates []Estimate
	var previous balanceSample
	for i, p := range samples {
		inRange := !fromMillis(p.at).Before(from)
		if i == 0 || p.currency != previous.currency {
			e := Estimate{Currency: p.currency}
			if inRange {
				e.Since = fromMillis(p.at)
			}
			estimates = append(estimates, e)
		} else if inRange && p.paid < previous.paid {
			estimates[len(estimates)-1].Spent += previous.paid - p.paid
		}
		previous = p
	}
	return estimates, nil
}

// EstimatedDailySpend is EstimatedSpend one UTC day at a time, in one pass over
// the samples. A day without samples is left out, as what was spent on it is
// seen later, if at all: unless the balance was the same before and after it.
func (s *Store) EstimatedDailySpend(ctx context.Context, providerID string, from, to time.Time) ([]DayEstimate, error) {
	samples, err := s.balanceSamples(ctx, providerID, from, to)
	if err != nil {
		return nil, err
	}

	var days []DayEstimate
	var previous balanceSample
	for i, p := range samples {
		first := i == 0 || p.currency != previous.currency
		if at := fromMillis(p.at); !at.Before(from) {
			day := at.Format(time.DateOnly)
			n := len(days)
			sameCurrency := n > 0 && days[n-1].Currency == p.currency
			if !sameCurrency || days[n-1].Day != day {
				if sameCurrency && p.paid != previous.paid {
					// It can have been spent on that day, after its last sample.
					days[n-1].Partial = true
				}
				if !first && p.paid == previous.paid {
					gap := fromMillis(previous.at).Truncate(24*time.Hour).AddDate(0, 0, 1)
					if gap.Before(from) {
						gap = from
					}
					for ; gap.Format(time.DateOnly) < day; gap = gap.AddDate(0, 0, 1) {
						days = append(days, DayEstimate{Day: gap.Format(time.DateOnly), Estimate: Estimate{Currency: p.currency}})
					}
				}
				e := DayEstimate{Day: day, Partial: first, Estimate: Estimate{Currency: p.currency}}
				if first {
					e.Since = at
				}
				days = append(days, e)
			}
			today := &days[len(days)-1]
			switch {
			case first:
			case p.paid < previous.paid:
				today.Spent += previous.paid - p.paid
			case p.paid > previous.paid:
				// A top-up hides what was spent since the last sample.
				today.Partial = true
			}
		}
		previous = p
	}
	return days, nil
}

type balanceSample struct {
	currency string
	// The balance without what was granted, if the provider tells it apart:
	// using a grant costs nothing, and it can expire.
	paid money.Micros
	at   int64
}

// balanceSamples returns the samples in [from, to), by currency and time, and
// the last one before them in each currency: the first drop in the range is
// measured from it. Older ones are left out, as years of them can pile up.
func (s *Store) balanceSamples(ctx context.Context, providerID string, from, to time.Time) ([]balanceSample, error) {
	return list(ctx, s.db, func(rows *sql.Rows, p *balanceSample) error {
		return rows.Scan(&p.currency, &p.paid, &p.at)
	}, `
		WITH before AS (
			SELECT currency, max(observed_at) AS at FROM balance_samples
			WHERE provider = ?1 AND observed_at < ?2
			GROUP BY currency
		)
		SELECT currency, total - coalesce(granted, 0), observed_at FROM balance_samples LEFT JOIN before USING (currency)
		WHERE provider = ?1 AND observed_at < ?3 AND (at IS NULL OR observed_at >= at)
		ORDER BY currency, observed_at`, providerID, from.UnixMilli(), to.UnixMilli())
}

// list runs a query and reads each of its rows with scan.
func list[T any](ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, scan func(*sql.Rows, *T) error, query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []T
	for rows.Next() {
		var item T
		if err := scan(rows, &item); err != nil {
			return nil, err
		}
		all = append(all, item)
	}
	return all, rows.Err()
}

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
