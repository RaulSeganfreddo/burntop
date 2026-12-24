package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

const (
	// How long a session that sends nothing new is remembered.
	sessionMemory = 30 * 24 * time.Hour
	// Two resets closer than this are the same one: a source can give it to the
	// second and another only to the minute.
	sameReset = 2 * time.Minute
)

// SaveSession saves the quotas that a session of a program sends, all of them
// or nothing.
//
// A session repeats what it received last, perhaps hours ago, and that must not
// replace newer values or make them look fresh. apiTime is a text that changes
// when the session gets a new answer. A read is new if it or apiTime differs
// from what the session sent last for its source: a source that is missing is
// not news, and does not make the others new.
//
// Two reads may still be old, and are compared with what is stored. One from a
// session that was never seen is saved only if it goes forward. One with the
// same values as before, where only apiTime differs, is saved if it does not go
// back. So a real drop that a new session reports first is seen only when its
// values change again.
func (s *Store) SaveSession(ctx context.Context, providerID, session, apiTime string, now time.Time, reads []provider.Read) error {
	if err := s.saveSession(ctx, providerID, session, apiTime, now, reads); err != nil {
		return fmt.Errorf("save the session of %s: %w", providerID, err)
	}
	return nil
}

func (s *Store) saveSession(ctx context.Context, providerID, session, apiTime string, now time.Time, reads []provider.Read) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type mark struct{ source, marker string }
	stored, err := list(ctx, tx, func(rows *sql.Rows, m *mark) error {
		return rows.Scan(&m.source, &m.marker)
	}, `SELECT source, marker FROM sessions WHERE provider = ? AND session = ?`, providerID, session)
	if err != nil {
		return err
	}
	known := len(stored) > 0
	last := map[string]string{}
	for _, m := range stored {
		last[m.source] = m.marker
	}

	marks := []mark{{}}
	for _, read := range reads {
		m := mark{read.Source, marker(apiTime, read)}
		previous, sent := last[m.source]
		if previous == m.marker {
			continue
		}
		marks = append(marks, m)
		if !known || sent && values(previous) == values(m.marker) {
			order, err := compare(ctx, tx, providerID, read)
			if err != nil {
				return err
			}
			if order < 0 || order == 0 && !known {
				continue
			}
		}
		if err := record(ctx, tx, providerID, read); err != nil {
			return err
		}
	}
	if known && len(marks) == 1 {
		return nil
	}

	for _, m := range marks {
		_, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO sessions (provider, session, source, marker, seen_at) VALUES (?, ?, ?, ?, ?)`,
			providerID, session, m.source, m.marker, now.UnixMilli())
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE seen_at < ?`, now.Add(-sessionMemory).UnixMilli())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// marker is a short text of what a session sent for one source: apiTime, a
// space and the values.
func marker(apiTime string, read provider.Read) string {
	text := apiTime
	for _, q := range read.Quotas {
		used := "?"
		if q.UsedPercent != nil {
			used = fmt.Sprint(*q.UsedPercent)
		}
		text += fmt.Sprintf(" %s %d", used, q.ResetsAt.UnixMilli())
	}
	return text
}

// values is the part of a marker without apiTime.
func values(marker string) string {
	_, after, _ := strings.Cut(marker, " ")
	return after
}

// compare tells whether the read is ahead of what is stored (1), the same (0)
// or behind (-1). Ahead is a later reset, or more usage before the same one. If
// its quotas differ in this, the one that is furthest behind counts.
func compare(ctx context.Context, tx *sql.Tx, providerID string, read provider.Read) (int, error) {
	order := 1
	for _, q := range read.Quotas {
		var used sql.NullFloat64
		var resetsAt sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT used_percent, resets_at FROM quota_samples
			WHERE provider = ? AND quota_window = ?
			ORDER BY observed_at DESC LIMIT 1`,
			providerID, q.Window).Scan(&used, &resetsAt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		o := 0
		if apart := q.ResetsAt.Sub(fromMillis(resetsAt.Int64)); apart.Abs() >= sameReset {
			o = cmp.Compare(apart, 0)
		}
		if o == 0 {
			switch {
			case q.UsedPercent == nil:
				o = -1
			case !used.Valid:
				o = 1
			default:
				o = cmp.Compare(*q.UsedPercent, used.Float64)
			}
		}
		order = min(order, o)
	}
	return order, nil
}
