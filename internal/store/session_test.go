package store

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

var reset5h, reset7d = t0.Add(3 * time.Hour), t0.Add(72 * time.Hour)

func limit(source, window string, used float64, resets, at time.Time) provider.Read {
	return provider.Read{
		Source:       source,
		At:           at,
		Subscription: &provider.Subscription{State: provider.SubActive},
		Quotas:       []provider.Quota{{Window: window, UsedPercent: ptr(used), ResetsAt: resets}},
	}
}

func five(used float64, resets, at time.Time) provider.Read {
	return limit(provider.SourceLimit5h, "5h", used, resets, at)
}

func seven(used float64, resets, at time.Time) provider.Read {
	return limit(provider.SourceLimit7d, "7d", used, resets, at)
}

// send saves what a session sends, at the time of its first read.
func send(t *testing.T, s *Store, session, apiTime string, now time.Time, reads ...provider.Read) {
	t.Helper()
	if err := s.SaveSession(t.Context(), "test", session, apiTime, now, reads); err != nil {
		t.Fatal(err)
	}
}

// shows checks the percentage and the age of every window.
func shows(t *testing.T, s *Store, now time.Time, want ...shown) {
	t.Helper()
	var got []shown
	for _, q := range latest(t, s, now).Quotas {
		used := -1.0 // unknown
		if q.UsedPercent != nil {
			used = *q.UsedPercent
		}
		got = append(got, shown{q.Window, used, q.ObservedAt})
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

type shown struct {
	window string
	used   float64
	at     time.Time
}

func later(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

func TestTheSameDataAgainChangesNothing(t *testing.T) {
	s := newStore(t)
	send(t, s, "a", "100", t0, five(10, reset5h, t0), seven(20, reset7d, t0))
	before := dump(t, s)
	send(t, s, "a", "100", later(30), five(10, reset5h, later(30)), seven(20, reset7d, later(30)))
	if after := dump(t, s); !slices.Equal(before, after) {
		t.Errorf("before %v\nafter  %v", before, after)
	}
	shows(t, s, later(30), shown{"5h", 10, t0}, shown{"7d", 20, t0})

	// A new answer makes the same values fresh.
	send(t, s, "a", "200", later(40), five(10, reset5h, later(40)), seven(20, reset7d, later(40)))
	shows(t, s, later(40), shown{"5h", 10, later(40)}, shown{"7d", 20, later(40)})
}

func TestAnIdleSessionDoesNotBringBackOldData(t *testing.T) {
	s := newStore(t)
	send(t, s, "idle", "100", t0, five(10, reset5h, t0), seven(20, reset7d, t0))
	send(t, s, "busy", "100", later(10), five(50, reset5h, later(10)), seven(30, reset7d, later(10)))
	want := []shown{{"5h", 50, later(10)}, {"7d", 30, later(10)}}

	// Known: it repeats what it sent.
	send(t, s, "idle", "100", later(20), five(10, reset5h, later(20)), seven(20, reset7d, later(20)))
	shows(t, s, later(20), want...)
	// Seen for the first time, with a lower percentage or an earlier reset.
	send(t, s, "unseen", "1", later(30), five(40, reset5h, later(30)), seven(99, reset7d.Add(-time.Hour), later(30)))
	shows(t, s, later(30), want...)
	// And it still counts as old when it repeats it.
	send(t, s, "unseen", "1", later(40), five(40, reset5h, later(40)), seven(99, reset7d.Add(-time.Hour), later(40)))
	shows(t, s, later(40), want...)
	// Also if only its time changes, as after a request that failed.
	send(t, s, "unseen", "2", later(50), five(40, reset5h, later(50)), seven(99, reset7d.Add(-time.Hour), later(50)))
	send(t, s, "idle", "200", later(60), five(10, reset5h, later(60)), seven(20, reset7d, later(60)))
	shows(t, s, later(60), want...)
}

func TestASessionSeenForTheFirstTimeCanGoForward(t *testing.T) {
	s := newStore(t)
	// Nothing is stored yet.
	send(t, s, "a", "1", t0, five(50, reset5h, t0))
	shows(t, s, t0, shown{"5h", 50, t0})
	// The same values may be as old as the stored ones. A higher percentage and
	// a later reset are new.
	send(t, s, "b", "1", later(1), five(50, reset5h, later(1)))
	shows(t, s, later(1), shown{"5h", 50, t0})
	send(t, s, "c", "1", later(2), five(60, reset5h, later(2)), seven(5, reset7d, later(2)))
	shows(t, s, later(2), shown{"5h", 60, later(2)}, shown{"7d", 5, later(2)})
	send(t, s, "d", "1", later(3), five(1, reset5h.Add(5*time.Hour), later(3)))
	shows(t, s, later(3), shown{"5h", 1, later(3)}, shown{"7d", 5, later(2)})
}

func TestAKnownSessionCanGoDown(t *testing.T) {
	s := newStore(t)
	send(t, s, "a", "100", t0, five(80, reset5h, t0))
	send(t, s, "a", "200", later(1), five(2, reset5h, later(1)))
	shows(t, s, later(1), shown{"5h", 2, later(1)})

	// A session that had sent nothing yet is known too: its data is new.
	send(t, s, "b", "0", later(2))
	send(t, s, "b", "300", later(3), five(1, reset5h, later(3)))
	shows(t, s, later(3), shown{"5h", 1, later(3)})
}

// One source gives a reset to the second, another only to the minute.
func TestResetsLessThanTwoMinutesApartAreTheSame(t *testing.T) {
	for _, apart := range []time.Duration{0, time.Minute, 2*time.Minute - time.Millisecond, -time.Minute, -2*time.Minute + time.Millisecond} {
		s := newStore(t)
		send(t, s, "a", "1", t0, five(50, reset5h, t0))
		// Not behind because its reset is earlier, nor ahead because it is later.
		send(t, s, "lower", "1", later(1), five(40, reset5h.Add(apart), later(1)))
		shows(t, s, later(1), shown{"5h", 50, t0})
		send(t, s, "higher", "1", later(2), five(60, reset5h.Add(apart), later(2)))
		shows(t, s, later(2), shown{"5h", 60, later(2)})
	}
	s := newStore(t)
	send(t, s, "a", "1", t0, five(50, reset5h, t0))
	send(t, s, "earlier", "1", later(1), five(99, reset5h.Add(-2*time.Minute), later(1)))
	shows(t, s, later(1), shown{"5h", 50, t0})
	send(t, s, "later", "1", later(2), five(1, reset5h.Add(2*time.Minute), later(2)))
	shows(t, s, later(2), shown{"5h", 1, later(2)})
}

// Claude Code drops a window when it is over, and runs the command again with
// the same old values of the other one.
func TestAWindowThatDisappearsIsNotNews(t *testing.T) {
	s := newStore(t)
	send(t, s, "idle", "100", t0, five(10, reset5h, t0), seven(20, reset7d, t0))
	send(t, s, "busy", "100", later(10), five(11, reset5h, later(10)), seven(30, reset7d, later(10)))

	after := reset5h.Add(time.Minute)
	send(t, s, "idle", "100", after, seven(20, reset7d, after))
	shows(t, s, after, shown{"5h", -1, later(10)}, shown{"7d", 30, later(10)})
}

func TestAMissingWindowKeepsItsValueUntilItsReset(t *testing.T) {
	s := newStore(t)
	send(t, s, "a", "100", t0, five(10, reset5h, t0), seven(20, reset7d, t0))
	send(t, s, "a", "200", later(1), seven(21, reset7d, later(1)))
	shows(t, s, later(1), shown{"5h", 10, t0}, shown{"7d", 21, later(1)})
	shows(t, s, reset5h, shown{"5h", -1, t0}, shown{"7d", 21, later(1)})
}

func TestOldSessionsAreForgotten(t *testing.T) {
	s := newStore(t)
	remembered := func() []string {
		names, err := list(t.Context(), s.db, func(rows *sql.Rows, name *string) error {
			return rows.Scan(name)
		}, `SELECT DISTINCT session FROM sessions ORDER BY session`)
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	day := func(n int) time.Time { return t0.Add(time.Duration(n) * 24 * time.Hour) }
	send(t, s, "old", "1", t0, five(10, reset5h, t0))
	send(t, s, "new", "1", day(29))
	if got := remembered(); !slices.Equal(got, []string{"new", "old"}) {
		t.Errorf("after 29 days: %v", got)
	}
	send(t, s, "new", "2", day(31), five(1, reset5h, day(31)))
	if got := remembered(); !slices.Equal(got, []string{"new"}) {
		t.Errorf("after 31 days: %v", got)
	}
}

func TestUpgradeFromVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	all := migrations
	t.Cleanup(func() { migrations = all })
	migrations = all[:1]
	s := open(t, path)
	save(t, s,
		balance(t0, 5),
		quotas(t0, provider.Quota{Window: "week", UsedPercent: ptr(10.0), ResetsAt: reset7d}),
		spend(t0, "a", "key", "2030-01-09", "2030-01-10", row("2030-01-10", "made-up", 100, 1)),
	)
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("version %d, %v", version, err)
	}
	before := dump1(t, s)
	view, spentBefore := latest(t, s, t0), spent(t, s, "2030-01-01", "2030-01-31")
	s.Close()

	migrations = all
	s = open(t, path)
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(all) {
		t.Fatalf("version %d, %v", version, err)
	}
	if got := dump1(t, s); !slices.Equal(got, before) {
		t.Errorf("got %v, want %v", got, before)
	}
	if got := latest(t, s, t0); !reflect.DeepEqual(got, view) {
		t.Errorf("got %+v, want %+v", got, view)
	}
	if got := spent(t, s, "2030-01-01", "2030-01-31"); !slices.Equal(got, spentBefore) {
		t.Errorf("got %+v, want %+v", got, spentBefore)
	}
	send(t, s, "a", "1", later(1), five(10, reset5h, later(1)))
}

// dump1 returns the rows of the tables of version 1.
func dump1(t *testing.T, s *Store) []string {
	t.Helper()
	var all []string
	for _, table := range []string{"reads", "subscriptions", "quota_samples", "balance_samples", "keys", "daily_spend"} {
		rows := dumpTable(t, s, table)
		if len(rows) == 0 {
			t.Errorf("%s is empty", table)
		}
		all = append(all, rows...)
	}
	return all
}
