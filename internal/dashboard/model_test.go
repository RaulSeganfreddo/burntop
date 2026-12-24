package dashboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

func TestKeys(t *testing.T) {
	m := shown(80, 24, madeUp())
	send := func(k tea.KeyPressMsg) tea.Cmd {
		_, cmd := m.Update(k)
		return cmd
	}
	char := func(c rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: c, Text: string(c)} }
	for _, k := range []tea.KeyPressMsg{char('q'), {Code: 'c', Mod: tea.ModCtrl}} {
		if cmd := send(k); cmd == nil || cmd() != (tea.QuitMsg{}) {
			t.Errorf("%v does not quit", k)
		}
	}
	for _, step := range []struct {
		key                    tea.KeyPressMsg
		screen, cursor, period int
	}{
		{tea.KeyPressMsg{Code: tea.KeyDown}, listScreen, 1, 0},
		{char('j'), listScreen, 2, 0},
		{tea.KeyPressMsg{Code: tea.KeyUp}, listScreen, 1, 0},
		{char('k'), listScreen, 0, 0},
		{tea.KeyPressMsg{Code: tea.KeyTab}, listScreen, 0, 1},
		{char('3'), listScreen, 0, 2},
		{char('1'), listScreen, 0, 0},
		{char('2'), listScreen, 0, 1},
		{tea.KeyPressMsg{Code: tea.KeyEnter}, detailScreen, 0, 1},
		{char('j'), detailScreen, 0, 1}, // scrolls, the selection stays
		{tea.KeyPressMsg{Code: tea.KeyEscape}, listScreen, 0, 1},
		{char('?'), helpScreen, 0, 1},
		{char('?'), listScreen, 0, 1},
		{char('?'), helpScreen, 0, 1},
		{tea.KeyPressMsg{Code: tea.KeyEscape}, listScreen, 0, 1},
		{char('x'), listScreen, 0, 1},
	} {
		send(step.key)
		screenText(t, m)
		if m.screen != step.screen || m.cursor != step.cursor || m.period != step.period {
			t.Errorf("after %v: screen %d, cursor %d, period %d", step.key, m.screen, m.cursor, m.period)
		}
	}
	// Loading again leaves the screen, also with nothing to show.
	for _, providers := range [][]status.Provider{nil, madeUp()} {
		m := shown(80, 24, providers)
		press(m, "?")
		m.Update(loadedMsg{providers: providers})
		if m.screen != helpScreen {
			t.Errorf("%d providers: screen %d", len(providers), m.screen)
		}
	}
	// Nothing to show the details of.
	empty := shown(80, 24, nil)
	press(empty, "enter", "down", "up")
	if empty.screen != listScreen || empty.cursor != 0 {
		t.Errorf("screen %d, cursor %d", empty.screen, empty.cursor)
	}
}

type answer struct {
	note string
	err  error
}

// refresher is a refresh that the test answers.
type refresher struct {
	t       *testing.T
	m       *model
	clock   *clock
	asked   chan bool // whether each refresh that started is automatic
	answers chan answer
}

func newRefresher(t *testing.T) *refresher {
	r := &refresher{t: t, clock: &clock{now: testNow}, asked: make(chan bool, 1), answers: make(chan answer)}
	r.m = shown(80, 24, madeUp())
	r.m.opts.now = r.clock.Now
	r.m.loadedAt = testNow
	r.m.nextRefresh = testNow.Add(refreshEvery)
	r.m.opts.Refresh = func(_ context.Context, auto bool) (string, error) {
		r.asked <- auto
		a := <-r.answers
		return a.note, a.err
	}
	return r
}

// finish ends the refresh that cmd waits for.
func (r *refresher) finish(cmd tea.Cmd, a answer) {
	r.answers <- a
	r.m.Update(cmd())
	r.m.Update(loadedMsg{providers: madeUp()})
}

// started tells that a refresh started, and whether it is automatic.
func (r *refresher) started(auto bool) {
	r.t.Helper()
	if !r.m.refreshing {
		r.t.Fatal("no refresh started")
	}
	if got := <-r.asked; got != auto {
		r.t.Errorf("automatic %v, want %v", got, auto)
	}
}

func TestOneRefreshAtATime(t *testing.T) {
	r := newRefresher(t)
	cmd := r.m.refresh(true)
	r.started(true)
	contains(t, screenText(t, r.m), "refreshing…", "q quit", "74%")
	// While it runs, neither r nor the time starts another, and the keys work.
	if press(r.m, "r", "r") != nil {
		t.Error("r started another refresh")
	}
	r.clock.add(time.Hour)
	r.m.Update(tickMsg{})
	press(r.m, "j", "enter")
	contains(t, screenText(t, r.m), "esc back", "refreshing…")
	select {
	case <-r.asked:
		t.Error("another refresh started")
	default:
	}
	// An automatic one does not read everything: r waits for its end.
	r.answers <- answer{}
	r.m.Update(cmd())
	r.started(false)
	contains(t, screenText(t, r.m), "refreshing…")
	// One that was asked for does: r during it starts nothing later.
	press(r.m, "r")
	r.answers <- answer{}
	r.m.Update(refreshedMsg{asked: true})
	if r.m.refreshing {
		t.Error("r started one more refresh")
	}
	lacks(t, screenText(t, r.m), "refreshing")
}

func TestAutomaticRefreshEveryFiveMinutes(t *testing.T) {
	r := newRefresher(t)
	r.m.nextRefresh = time.Time{}
	cmd := r.m.refresh(true) // what Init does
	r.started(true)
	// The time counts from the end, not from the start.
	r.clock.add(time.Minute)
	r.finish(cmd, answer{})
	r.clock.add(refreshEvery - time.Second)
	r.m.Update(tickMsg{})
	if r.m.refreshing {
		t.Fatal("too soon")
	}
	r.clock.add(time.Second)
	r.m.Update(tickMsg{})
	r.started(true)
	r.answers <- answer{}
}

func TestInitStartsARefresh(t *testing.T) {
	r := newRefresher(t)
	r.m.opts.Load = func(context.Context) ([]status.Provider, error) { return nil, nil }
	r.m.loading = false
	if r.m.Init() == nil {
		t.Fatal("no command")
	}
	r.started(true)
	if !r.m.loading {
		t.Error("nothing is being loaded")
	}
	r.answers <- answer{}
}

func TestR(t *testing.T) {
	const why = "Claude Code: not asked: made-up reason"
	r := newRefresher(t)
	// The answer to an automatic refresh is not shown, and does not hold r.
	cmd := r.m.refresh(true)
	r.started(true)
	r.finish(cmd, answer{note: why})
	lacks(t, screenText(t, r.m), why)

	cmd = press(r.m, "r")
	r.started(false)
	r.finish(cmd, answer{note: why})
	contains(t, screenText(t, r.m), why, "74%")
	r.clock.add(noteFor)
	lacks(t, screenText(t, r.m), why)
	contains(t, screenText(t, r.m), "r refresh")

	r.clock.add(askAgain - noteFor - time.Second)
	if press(r.m, "r") != nil || r.m.refreshing {
		t.Fatal("r was not ignored")
	}
	r.clock.add(time.Second)
	cmd = press(r.m, "r")
	r.started(false)
	r.finish(cmd, answer{})
}

// The reason is not cut short where there is room for more lines.
func TestALongReasonTakesMoreLines(t *testing.T) {
	const why = "Claude Code: not asked: made-up reason that is long, so not again before 10 Jan 13:00"
	for _, size := range [][2]int{{80, 24}, {40, 24}} {
		m := shown(size[0], size[1], madeUp())
		m.note, m.noteUntil = why, testNow.Add(time.Second)
		text := strings.Join(strings.Fields(screenText(t, m)), " ")
		contains(t, text, why)
	}
	m := shown(10, 8, madeUp())
	m.note, m.noteUntil = why, testNow.Add(time.Second)
	contains(t, screenText(t, m), "Claude", "…")
}

func TestFailures(t *testing.T) {
	r := newRefresher(t)
	cmd := press(r.m, "r")
	r.started(false)
	r.finish(cmd, answer{err: errors.New("made-up refresh error")})
	contains(t, screenText(t, r.m), "! refresh failed: made-up refresh error", "74%")
	cmd = r.m.refresh(true)
	r.started(true)
	r.finish(cmd, answer{})
	lacks(t, screenText(t, r.m), "made-up refresh error")

	// The last state stays.
	r.m.Update(loadedMsg{err: errors.New("made-up load error")})
	contains(t, screenText(t, r.m), "! cannot read the saved state: made-up load error", "74%", "NanoGPT")
	r.m.Update(loadedMsg{providers: madeUp()})
	lacks(t, screenText(t, r.m), "made-up load error")

	// Also if nothing was ever loaded.
	m := newModel(t.Context(), Options{now: r.clock.Now}, r.m.jobs)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	contains(t, screenText(t, m), "loading…")
	m.Update(loadedMsg{err: errors.New("made-up load error")})
	text := screenText(t, m)
	contains(t, text, "made-up load error")
	lacks(t, text, "loading", "Nothing to show")
}

func TestLoadingEveryFiveSeconds(t *testing.T) {
	r := newRefresher(t)
	m := r.m
	loads := 0
	m.opts.Load = func(context.Context) ([]status.Provider, error) {
		loads++
		return madeUp()[:1], nil
	}
	r.clock.add(loadEvery - time.Second)
	m.Update(tickMsg{})
	if m.loading {
		t.Fatal("too soon")
	}
	r.clock.add(time.Second)
	m.Update(tickMsg{})
	if !m.loading {
		t.Fatal("not loading")
	}
	// One at a time: what changes meanwhile is loaded after.
	if m.load() != nil || !m.reload {
		t.Fatal("two loads at once")
	}
	m.loading = false
	cmd := m.load()
	if _, again := m.Update(cmd()); again == nil || loads != 1 || len(m.providers) != 1 {
		t.Errorf("%d loads, %d providers, another %v", loads, len(m.providers), again != nil)
	}
}

func TestAPanicOfTheRefreshHappensInItsCommand(t *testing.T) {
	m := shown(80, 24, nil)
	m.opts.Refresh = func(context.Context, bool) (string, error) { panic("made-up panic") }
	cmd := m.refresh(true)
	defer func() {
		if p, _ := recover().(string); !strings.Contains(p, "made-up panic") {
			t.Errorf("recovered %q", p)
		}
	}()
	cmd()
}

// The clock can be put right, also by a lot.
func TestTheClockGoesBack(t *testing.T) {
	r := newRefresher(t)
	cmd := press(r.m, "r")
	r.started(false)
	r.finish(cmd, answer{note: "made-up note"})
	r.clock.add(-time.Hour)
	lacks(t, screenText(t, r.m), "made-up note")
	r.m.loading = false
	r.m.Update(tickMsg{})
	if !r.m.loading {
		t.Error("nothing is being loaded")
	}
	r.started(true)
	r.answers <- answer{}
	r.m.Update(refreshedMsg{})
	if press(r.m, "r") == nil {
		t.Fatal("r was ignored")
	}
	r.started(false)
	r.answers <- answer{}
}

// If only the history cannot be read, the rest is there, with the error.
func TestAnErrorOfTheHistoryHidesNothing(t *testing.T) {
	m := shown(80, 24, nil)
	m.Update(loadedMsg{madeUp(), errors.New("made-up history error")})
	contains(t, screenText(t, m), "Claude Code Pro", "74%", "made-up history error")
}
