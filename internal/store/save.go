package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

// Where a value comes from: everything a provider reports is official.
const official = "official"

// Save records the outcome of one read, all of it or nothing. A failed read
// keeps every older value.
func (s *Store) Save(ctx context.Context, providerID string, read provider.Read) error {
	err := func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := record(ctx, tx, providerID, read); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return fmt.Errorf("save the %s read of %s: %w", read.Source, providerID, err)
	}
	return nil
}

// Claim records that a read is about to start, unless refuse finds in what is
// stored a reason not to, which is returned. It all happens in one transaction:
// if several processes ask at the same time, each sees the ones before it.
func (s *Store) Claim(ctx context.Context, providerID string, started provider.Read, refuse func(View) string) (string, error) {
	reason, err := func() (string, error) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return "", err
		}
		defer tx.Rollback()
		view, err := readView(ctx, tx, providerID, started.At)
		if err != nil {
			return "", err
		}
		if reason := refuse(view); reason != "" {
			return reason, nil
		}
		// Whatever the time of the last attempt: if the clock went back, this
		// one is still the newest, and must not be forgotten.
		_, err = tx.ExecContext(ctx, `
			INSERT INTO reads (provider, source, label, tried_at, problem) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET tried_at = excluded.tried_at, problem = excluded.problem`,
			providerID, started.Source, started.Label, started.At.UnixMilli(), started.Problem)
		if err != nil {
			return "", err
		}
		return "", tx.Commit()
	}()
	if err != nil {
		return "", fmt.Errorf("save the %s read of %s: %w", started.Source, providerID, err)
	}
	return reason, nil
}

func record(ctx context.Context, tx *sql.Tx, providerID string, read provider.Read) error {
	at := read.At.UnixMilli()
	// Two processes can read at the same time and save in either order: an
	// older read must not replace what a newer one found.
	okAt := &at
	if read.Problem != "" {
		okAt = nil
	}
	// The max of a value and NULL is NULL, hence the coalesce.
	_, err := tx.ExecContext(ctx, `
		INSERT INTO reads (provider, source, label, tried_at, ok_at, problem) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET
			problem = iif(excluded.tried_at >= tried_at, excluded.problem, problem),
			tried_at = max(tried_at, excluded.tried_at),
			ok_at = max(coalesce(ok_at, excluded.ok_at), coalesce(excluded.ok_at, ok_at))`,
		providerID, read.Source, read.Label, at, okAt, read.Problem)
	if err != nil || read.Problem != "" {
		return err
	}

	if sub := read.Subscription; sub != nil {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO subscriptions (provider, state, plan, observed_at) VALUES (?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET state = excluded.state, plan = excluded.plan, observed_at = excluded.observed_at
			WHERE excluded.observed_at >= observed_at`,
			providerID, string(sub.State), sub.Plan, at)
		if err != nil {
			return err
		}
	}
	for _, q := range read.Quotas {
		_, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO quota_samples
				(provider, quota_window, observed_at, source, used_percent, resets_at, origin)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			providerID, q.Window, at, read.Source, q.UsedPercent, millis(q.ResetsAt), official)
		if err != nil {
			return err
		}
	}
	for _, b := range read.Balances {
		_, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO balance_samples
				(provider, currency, observed_at, source, total, granted, topped_up, origin)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			providerID, b.Currency, at, read.Source, b.Total, b.Granted, b.ToppedUp, official)
		if err != nil {
			return err
		}
	}
	if read.Spend != nil {
		return saveSpend(ctx, tx, providerID, read.Label, at, read.Spend)
	}
	return nil
}

// saveSpend replaces what is known about one key in a range of days.
func saveSpend(ctx context.Context, tx *sql.Tx, providerID, label string, at int64, spend *provider.Spend) error {
	// Days are compared as text, which works only for real dates. A row outside
	// the range would not be replaced the next time.
	if !isDay(spend.From) || !isDay(spend.To) {
		return errors.New("the range of the spend is not made of dates")
	}
	for _, row := range spend.Rows {
		if !isDay(row.Day) || row.Day < spend.From || row.Day > spend.To {
			return errors.New("a day of spend is outside its range")
		}
	}

	// The keys that this one replaced have its label too: a new label is for
	// all of them.
	_, err := tx.ExecContext(ctx, `
		UPDATE keys SET label = ?4 FROM
			(SELECT label AS old, observed_at AS seen FROM keys WHERE provider = ?1 AND key = ?2) AS this
		WHERE provider = ?1 AND label = this.old AND observed_at < this.seen AND this.seen <= ?3`,
		providerID, spend.Key, at, label)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO keys (provider, key, label, observed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET label = excluded.label, observed_at = excluded.observed_at
		WHERE excluded.observed_at >= observed_at`,
		providerID, spend.Key, label, at)
	if err != nil {
		return err
	}
	// No row changed: a newer read of this key was saved first.
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`DELETE FROM daily_spend WHERE provider = ? AND key = ? AND day BETWEEN ? AND ?`,
		providerID, spend.Key, spend.From, spend.To)
	if err != nil {
		return err
	}
	for _, row := range spend.Rows {
		t := row.Tokens
		_, err := tx.ExecContext(ctx, `
			INSERT INTO daily_spend
				(provider, key, day, model, currency, cost, refunded, requests,
				input_tokens, output_tokens, reasoning_tokens, cache_read, cache_write, origin)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			providerID, spend.Key, row.Day, row.Model, row.Currency, row.Cost, row.Refunded, row.Requests,
			t.Input, t.Output, t.Reasoning, t.CacheRead, t.CacheWrite, official)
		if err != nil {
			return err
		}
	}
	return nil
}

func isDay(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// millis stores a time that may be missing: the zero time becomes NULL.
func millis(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}
