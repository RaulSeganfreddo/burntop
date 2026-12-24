package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/apitest"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// private stands for what /usage says besides the limits.
const private = "PRIVATE-made-up-habit"

var (
	claudeOnly  = config.Config{Providers: []config.Provider{{ID: "claude", Name: "Claude Code", Enabled: true}}}
	withClaude  = config.Config{Providers: []config.Provider{claudeOnly.Providers[0], settings.Providers[1]}}
	resetOf5h   = start.Add(3 * time.Hour) // 8 Jan 13:00
	resetOf7d   = start.Add(72 * time.Hour)
	runFinished = errors.New("Claude Code failed: exit status 1")
)

// says is what /usage answers with these percentages.
func says(five, seven, cost string) []byte {
	text := "Current session: " + five + "% used · 2h of 5h · resets Jan 8, 1pm (UTC)\n" +
		"Current week (all models): " + seven + "% used · day 4 of 7 · resets Jan 11, 10am (UTC)\n\n" + private
	data, _ := json.Marshal(text)
	return []byte(`{"is_error":false,"total_cost_usd":` + cost + `,"result":` + string(data) + `}`)
}

// machine is the outside world of a collect: a fake Claude Code that counts its
// runs, and the variables that are set.
type machine struct {
	out    []byte
	err    error
	runs   int
	inside string // CLAUDECODE
}

func (m *machine) collect(t *testing.T, cfg config.Config, st *store.Store, at time.Time) (string, bool) {
	t.Helper()
	var out strings.Builder
	done, err := Run(t.Context(), &out, cfg, st, Options{
		Transport: apitest.New(t, replies()),
		Getenv: func(name string) string {
			if name == "CLAUDECODE" {
				return m.inside
			}
			return keys[name]
		},
		Now: func() time.Time { return at },
		Usage: func(context.Context) ([]byte, error) {
			m.runs++
			return m.out, m.err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "PRIVATE") {
		t.Errorf("the output has the answer: %s", out.String())
	}
	return out.String(), done
}

// statusLine saves what the status line of a session would.
func statusLine(t *testing.T, st *store.Store, session, apiTime string, at time.Time, five float64) {
	t.Helper()
	err := st.SaveSession(t.Context(), "claude", session, apiTime, at, []provider.Read{{
		Source:       provider.SourceLimit5h,
		At:           at,
		Subscription: &provider.Subscription{State: provider.SubActive},
		// To the second, unlike /usage.
		Quotas: []provider.Quota{{Window: "5h", UsedPercent: &five, ResetsAt: resetOf5h.Add(-31 * time.Second)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
}

func openFile(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.db")
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, path
}

func noPrivate(t *testing.T, path string) {
	t.Helper()
	files, err := filepath.Glob(path + "*")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("PRIVATE")) {
			t.Errorf("%s holds the answer", filepath.Base(name))
		}
	}
}

func TestCollectAsksClaude(t *testing.T) {
	st, path := openFile(t)
	m := &machine{out: says("12", "34", "0")}
	out, done := m.collect(t, withClaude, st, start)
	// Last, so that it delays no other provider.
	want(t, out, "DeepSeek: ok\nClaude Code: ok\n")
	if !done || m.runs != 1 {
		t.Errorf("done %v, runs %d", done, m.runs)
	}
	shown := show(t, claudeOnly, st, start.Add(2*time.Minute))
	want(t, shown, `
Claude Code  active
  5h  12%  resets in 2h 58m  2m ago
  7d  34%  resets in 2d 23h  2m ago
`)

	out, done = m.collect(t, withClaude, st, start.Add(5*time.Minute))
	want(t, out, "DeepSeek: ok\nClaude Code: not asked: the limits were saved less than 5 minutes ago\n")
	if !done || m.runs != 1 {
		t.Errorf("done %v, runs %d", done, m.runs)
	}
	m.collect(t, withClaude, st, start.Add(5*time.Minute+time.Second))
	if m.runs != 2 {
		t.Errorf("runs %d", m.runs)
	}
	noPrivate(t, path)
}

func TestCollectDoesNotAskClaude(t *testing.T) {
	off := claudeOnly.Providers[0]
	off.Enabled = false
	noCommand := claudeOnly.Providers[0]
	noCommand.NoUsageCommand = true
	nothing := "Nothing to read: no provider with an API key is turned on, or no key is set.\n"
	for _, c := range []struct {
		name   string
		cfg    config.Config
		inside string
		saved  bool // by the status line, just before
		want   string
	}{
		{name: "without a file", cfg: config.Config{Default: true, Providers: claudeOnly.Providers}, want: nothing},
		{name: "turned off", cfg: config.Config{Providers: []config.Provider{off}}, want: nothing},
		{name: "usage_command is false", cfg: config.Config{Providers: []config.Provider{noCommand}}, want: nothing},
		{name: "usage_command is false inside", cfg: config.Config{Providers: []config.Provider{noCommand}}, inside: "1", want: nothing},
		{name: "inside Claude Code", cfg: claudeOnly, inside: "1",
			want: "Claude Code: not asked: this runs inside Claude Code, where the status line gives the limits\n"},
		{name: "the status line just saved", cfg: claudeOnly, saved: true,
			want: "Claude Code: not asked: the limits were saved less than 5 minutes ago\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := open(t)
			if c.saved {
				statusLine(t, st, "made-up", "1", start.Add(-time.Minute), 10)
			}
			m := &machine{out: says("12", "34", "0"), inside: c.inside}
			out, done := m.collect(t, c.cfg, st, start)
			want(t, out, c.want)
			if !done || m.runs != 0 {
				t.Errorf("done %v, runs %d", done, m.runs)
			}
		})
	}
}

func TestAFailureToAskClaude(t *testing.T) {
	st, path := openFile(t)
	m := &machine{out: says("12", "34", "0")}
	m.collect(t, claudeOnly, st, start)

	m.out, m.err = []byte(private), runFinished
	out, done := m.collect(t, claudeOnly, st, start.Add(time.Hour))
	want(t, out, "Claude Code:\n  usage command: Claude Code failed: exit status 1\n")
	if done {
		t.Error("a failure reported as a success")
	}
	want(t, show(t, claudeOnly, st, start.Add(time.Hour)), `
Claude Code  active
  5h  12%  resets in 2h  1h ago
  7d  34%  resets in 2d 23h  1h ago
  ! usage command: Claude Code failed: exit status 1 (last read 1h ago)
`)
	// No retry: the last attempt counts, although it failed.
	out, done = m.collect(t, claudeOnly, st, start.Add(time.Hour+time.Minute))
	want(t, out, "Claude Code: not asked: the last time gave no answer, so not again before 8 Jan 12:00\n")
	if !done || m.runs != 2 {
		t.Errorf("done %v, runs %d", done, m.runs)
	}

	// Newer limits make the failure old news.
	statusLine(t, st, "made-up", "1", start.Add(2*time.Hour), 20)
	want(t, show(t, claudeOnly, st, start.Add(2*time.Hour)), `
Claude Code  active
  5h  20%  resets in 59m  just now
  7d  34%  resets in 2d 22h  2h ago
`)
	noPrivate(t, path)
}

func TestAFailureWithNothingReadYet(t *testing.T) {
	st := open(t)
	m := &machine{err: errors.New("claude was not found in PATH")}
	m.collect(t, claudeOnly, st, start)
	want(t, show(t, claudeOnly, st, start), "Claude Code\n  ! usage command: claude was not found in PATH (never read)\n")

	// Turning it off removes the problem.
	off := claudeOnly.Providers[0]
	off.NoUsageCommand = true
	want(t, show(t, config.Config{Providers: []config.Provider{off}}, st, start),
		"Claude Code\n  no data yet: run burntop setup claude, then use Claude Code\n")
}

func TestACostStopsAskingForAWeek(t *testing.T) {
	st, path := openFile(t)
	m := &machine{out: says("12", "34", "0.002"), err: runFinished}
	out, done := m.collect(t, claudeOnly, st, start)
	want(t, out, "Claude Code:\n  usage command: /usage went to the model and had a cost\n")
	if done {
		t.Error("a cost reported as a success")
	}
	// It stays in sight, also with newer limits.
	statusLine(t, st, "made-up", "1", start.Add(time.Hour), 20)
	want(t, show(t, claudeOnly, st, start.Add(time.Hour)), `
Claude Code  active
  5h  20%  resets in 1h 59m  just now
  ! usage command: /usage went to the model and had a cost (never read)
`)

	m.out, m.err = says("12", "34", "0"), nil
	out, done = m.collect(t, claudeOnly, st, start.Add(7*24*time.Hour))
	// The time is shown in the zone of the computer, here the one of start.
	want(t, out, "Claude Code: not asked: the last time had a cost, so not again before 15 Jan 10:00\n")
	if !done || m.runs != 1 {
		t.Errorf("done %v, runs %d", done, m.runs)
	}
	m.collect(t, claudeOnly, st, start.Add(7*24*time.Hour+time.Second))
	if m.runs != 2 {
		t.Errorf("runs %d", m.runs)
	}
	noPrivate(t, path)
}

func TestTheAttemptIsSavedBeforeItRuns(t *testing.T) {
	st := open(t)
	var during []store.ReadStatus
	_, err := Run(t.Context(), &strings.Builder{}, claudeOnly, st, Options{
		Getenv: func(string) string { return "" },
		Now:    func() time.Time { return start },
		Usage: func(ctx context.Context) ([]byte, error) {
			view, err := st.Latest(ctx, "claude", start)
			during = view.Reads
			return says("1", "2", "0"), err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is wrong while it is running, but it is if it stays so.
	if got := show(t, claudeOnly, st, start); strings.Contains(got, "!") {
		t.Errorf("after the end: %s", got)
	}
	if err := st.Save(t.Context(), "claude", provider.Read{
		Source: provider.SourceUsage, At: start.Add(time.Hour), Problem: provider.ProblemUnfinished}); err != nil {
		t.Fatal(err)
	}
	if got := show(t, claudeOnly, st, start.Add(time.Hour+30*time.Second)); strings.Contains(got, "!") {
		t.Errorf("while it is running: %s", got)
	}
	if got := show(t, claudeOnly, st, start.Add(time.Hour+time.Minute)); !strings.Contains(got, "! usage command: did not finish") {
		t.Errorf("when it was stopped: %s", got)
	}
	if len(during) != 1 || during[0].Source != provider.SourceUsage || during[0].Problem != "did not finish" {
		t.Errorf("reads while running: %+v", during)
	}
}

// Several that start together are one timer and one person, or a mistake: only
// one can go on.
func TestSeveralAtOnceAskClaudeOnce(t *testing.T) {
	_, path := openFile(t)
	var runs atomic.Int32
	var all sync.WaitGroup
	begin := make(chan struct{})
	for range 10 {
		st, err := store.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		all.Go(func() {
			<-begin
			_, err := Run(t.Context(), io.Discard, claudeOnly, st, Options{
				Getenv: func(string) string { return "" },
				Usage: func(context.Context) ([]byte, error) {
					runs.Add(1)
					return nil, runFinished
				},
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	close(begin)
	all.Wait()
	if n := runs.Load(); n != 1 {
		t.Errorf("%d runs", n)
	}
}

// The clock can go back, when it is set right.
func TestTheClockGoingBackKeepsThePauses(t *testing.T) {
	st := open(t)
	m := &machine{err: errors.New("claude was not found in PATH")}
	m.collect(t, claudeOnly, st, start.Add(2*time.Hour))
	// Nothing was asked then, so there is no pause.
	m.out, m.err = says("12", "34", "0.01"), nil
	for i := range 4 {
		m.collect(t, claudeOnly, st, start.Add(time.Duration(i)*10*time.Minute))
	}
	if m.runs != 2 {
		t.Errorf("runs %d", m.runs)
	}
	want(t, show(t, claudeOnly, st, start), "Claude Code\n  ! usage command: /usage went to the model and had a cost (never read)\n")
}

// roundTrip is a function that answers the requests.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// We can be stopped while another provider is slow: a cost must be known by
// then, or it would be asked again too soon.
func TestTheOutcomeIsSavedAtOnce(t *testing.T) {
	st := open(t)
	saved := false
	_, err := Run(t.Context(), io.Discard, withClaude, st, Options{
		Getenv: func(name string) string { return keys[name] },
		Now:    func() time.Time { return start },
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			for deadline := time.Now().Add(5 * time.Second); !saved && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				view, err := st.Latest(r.Context(), "claude", start)
				if err != nil {
					return nil, err
				}
				saved = len(view.Reads) == 1 && view.Reads[0].Problem == provider.ProblemCost
			}
			return nil, errors.New("made-up network error")
		}),
		Usage: func(context.Context) ([]byte, error) { return says("1", "2", "0.01"), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved {
		t.Error("the cost was not saved while the other provider was running")
	}
}

func TestClaudeDoesNotHoldUpTheOthers(t *testing.T) {
	st := open(t)
	var out strings.Builder
	_, err := Run(t.Context(), &out, withClaude, st, Options{
		Transport: apitest.New(t, replies()),
		Getenv:    func(name string) string { return keys[name] },
		Now:       func() time.Time { return start },
		// It ends only after the balance of the other provider was saved.
		Usage: func(ctx context.Context) ([]byte, error) {
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				view, err := st.Latest(ctx, "deepseek", start)
				if err != nil || len(view.Balances) > 0 {
					return says("1", "2", "0"), err
				}
			}
			return nil, errors.New("the other provider was held up")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want(t, out.String(), "DeepSeek: ok\nClaude Code: ok\n")
}

func TestTheStatusLineAndUsageDoNotBringBackOldData(t *testing.T) {
	st := open(t)
	m := &machine{}
	minute := func(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }
	five := func(n int, used float64, at time.Time) {
		t.Helper()
		view, err := st.Latest(t.Context(), "claude", minute(n))
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range view.Quotas {
			if q.Window == "5h" {
				if *q.UsedPercent != used || !q.ObservedAt.Equal(at) {
					t.Errorf("minute %d: %v%% of %v, want %v%% of %v", n, *q.UsedPercent, q.ObservedAt, used, at)
				}
				return
			}
		}
		t.Errorf("minute %d: no 5h", n)
	}

	statusLine(t, st, "idle", "100", minute(0), 23.5)
	m.out = says("30", "34", "0")
	m.collect(t, claudeOnly, st, minute(10))
	five(10, 30, minute(10))

	// What it sent before, again, with a new time of the API, and from a
	// session that was never seen.
	statusLine(t, st, "idle", "100", minute(11), 23.5)
	statusLine(t, st, "idle", "200", minute(12), 23.5)
	statusLine(t, st, "unseen", "1", minute(13), 23.5)
	five(13, 30, minute(10))

	statusLine(t, st, "idle", "300", minute(14), 35.4)
	five(14, 35.4, minute(14))
	m.out = says("36", "34", "0")
	m.collect(t, claudeOnly, st, minute(20))
	five(20, 36, minute(20))
	statusLine(t, st, "idle", "400", minute(21), 35.4)
	five(21, 36, minute(20))
	// The whole percentage of /usage is not behind what the status line said.
	statusLine(t, st, "busy", "1", minute(22), 36.4)
	five(22, 36.4, minute(22))
}
