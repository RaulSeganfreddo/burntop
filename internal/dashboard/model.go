package dashboard

import (
	"cmp"
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// Often enough to show what the status line of Claude Code saves.
	loadEvery = 5 * time.Second
	// Counted from the end of a refresh, so that what it tried is old enough
	// to be tried again.
	refreshEvery = 5 * time.Minute
	// How long r is ignored after a refresh that it asked for.
	askAgain = 10 * time.Second
	// How long the answer to r stays in sight.
	noteFor = 8 * time.Second
)

// The screens.
const (
	listScreen = iota
	detailScreen
	helpScreen
)

type model struct {
	ctx  context.Context
	opts Options
	jobs *sync.WaitGroup

	width, height int

	providers []status.Provider // in the order of the list
	loaded    bool
	loadErr   error
	loading   bool
	reload    bool // the state changed while it was being loaded
	loadedAt  time.Time

	// The selection stays on the same provider when the order changes. cursor
	// is where it was, if the provider is gone.
	selected string
	cursor   int
	period   int // index in status.Periods
	screen   int
	scroll   int // of the details and the help

	refreshing  bool
	asked       bool // the refresh that is running was asked for
	again       bool // r was pressed during one that was not
	refreshErr  error
	nextRefresh time.Time
	askedUntil  time.Time // r is ignored until then
	note        string
	noteUntil   time.Time
}

type (
	tickMsg   struct{}
	loadedMsg struct {
		providers []status.Provider
		err       error
	}
	refreshedMsg struct {
		asked    bool
		note     string
		err      error
		panicked string
	}
)

func newModel(ctx context.Context, opts Options, jobs *sync.WaitGroup) *model {
	if opts.now == nil {
		// Without the monotonic clock, which stops while the computer sleeps.
		opts.now = func() time.Time { return time.Now().Round(0) }
	}
	return &model{ctx: ctx, opts: opts, jobs: jobs}
}

// Init implements tea.Model.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.load(), m.refresh(true), tick())
}

// due tells whether it is time, which was set to be within that long. If it is
// further away, the clock went back.
func due(now, at time.Time, within time.Duration) bool {
	return !now.Before(at) || at.Sub(now) > within
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// load reads the state again, one reading at a time.
func (m *model) load() tea.Cmd {
	if m.loading {
		m.reload = true
		return nil
	}
	m.loading, m.loadedAt = true, m.opts.now()
	return func() tea.Msg {
		providers, err := m.opts.Load(m.ctx)
		return loadedMsg{providers, err}
	}
}

// refresh starts reading the providers, unless it is already being done.
func (m *model) refresh(auto bool) tea.Cmd {
	if m.refreshing {
		return nil
	}
	m.refreshing, m.asked = true, !auto
	if !auto {
		m.note = ""
	}
	done := make(chan refreshedMsg, 1)
	// Started here and not in the command, which might never run: Run waits
	// for all that was started.
	m.jobs.Go(func() {
		msg := refreshedMsg{asked: !auto}
		defer func() {
			if p := recover(); p != nil {
				msg.panicked = fmt.Sprintf("%v\n%s", p, debug.Stack())
			}
			done <- msg
		}()
		msg.note, msg.err = m.opts.Refresh(m.ctx, auto)
	})
	return func() tea.Msg {
		msg := <-done
		// In a command, Bubble Tea restores the terminal.
		if msg.panicked != "" {
			panic(msg.panicked)
		}
		return msg
	}
}

// Update implements tea.Model.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	case tickMsg:
		now := m.opts.now()
		var load, refresh tea.Cmd
		if due(now, m.loadedAt.Add(loadEvery), loadEvery) {
			load = m.load()
		}
		if due(now, m.nextRefresh, refreshEvery) {
			refresh = m.refresh(true)
		}
		return m, tea.Batch(load, refresh, tick())
	case loadedMsg:
		m.loading = false
		m.loadErr = msg.err
		if msg.err == nil {
			m.providers, m.loaded = order(msg.providers), true
			m.reselect()
		}
		if m.reload {
			m.reload = false
			return m, m.load()
		}
	case refreshedMsg:
		now := m.opts.now()
		m.refreshing, m.refreshErr = false, msg.err
		m.nextRefresh = now.Add(refreshEvery)
		if msg.asked {
			m.askedUntil = now.Add(askAgain)
			m.note, m.noteUntil = msg.note, now.Add(noteFor)
		}
		if m.again {
			m.again = false
			return m, tea.Batch(m.load(), m.refresh(false))
		}
		return m, m.load()
	}
	return m, nil
}

func (m *model) key(key string) tea.Cmd {
	switch key {
	case "q", "ctrl+c":
		return tea.Quit
	case "r":
		switch {
		case m.refreshing:
			// An automatic one does not read everything.
			m.again = !m.asked
		case due(m.opts.now(), m.askedUntil, askAgain):
			return m.refresh(false)
		}
	case "?":
		if m.screen == helpScreen {
			m.screen, m.scroll = listScreen, 0
		} else {
			m.screen, m.scroll = helpScreen, 0
		}
	case "esc":
		m.screen, m.scroll = listScreen, 0
	case "enter":
		if m.screen == listScreen && len(m.providers) > 0 {
			m.screen, m.scroll = detailScreen, 0
		}
	case "tab":
		m.period = (m.period + 1) % len(status.Periods)
	case "1", "2", "3":
		m.period = int(key[0] - '1')
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	}
	return nil
}

// move goes to the provider above or below, or scrolls the other screens.
func (m *model) move(by int) {
	if m.screen != listScreen {
		m.scroll = max(m.scroll+by, 0) // the view knows where it ends
		return
	}
	if len(m.providers) > 0 {
		m.cursor = min(max(m.cursor+by, 0), len(m.providers)-1)
		m.selected = m.providers[m.cursor].ID
	}
}

// reselect finds the selected provider again after a load.
func (m *model) reselect() {
	i := slices.IndexFunc(m.providers, func(p status.Provider) bool { return p.ID == m.selected })
	if i < 0 {
		// The details of another provider would be a surprise.
		if m.screen == detailScreen {
			m.screen, m.scroll = listScreen, 0
		}
		if len(m.providers) == 0 {
			return
		}
		i = min(m.cursor, len(m.providers)-1)
	}
	m.cursor, m.selected = i, m.providers[i].ID
}

// The groups of the list, in their order.
const (
	subscriptionOnly = iota
	subscriptionAndPayg
	paygOnly
	noData
)

func group(p status.Provider) int {
	sub := len(p.Quotas) > 0 || p.Subscription != nil && p.Subscription.State == provider.SubActive
	payg := len(p.Balances) > 0 || len(p.Spend) > 0
	switch {
	case sub && payg:
		return subscriptionAndPayg
	case sub:
		return subscriptionOnly
	case payg:
		return paygOnly
	}
	return noData
}

// order puts the providers in groups by how they are paid for now.
func order(providers []status.Provider) []status.Provider {
	ordered := slices.Clone(providers)
	slices.SortStableFunc(ordered, func(a, b status.Provider) int { return cmp.Compare(group(a), group(b)) })
	return ordered
}
